package reminders

import (
	"bytes"
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addon/recur"
)

// corpus is the directory of the texts of devices (#68).
const corpus = "../../addon/ical/testdata/caldav"

// assertConsistent reads every reminder of owner back and compares its
// columns with deriveTodo of its text: the kept one, or the one generated
// from the columns (derive(generate(c)) == c).
func assertConsistent(t *testing.T, db *sql.DB, owner addon.UserID) {
	t.Helper()
	ctx := t.Context()
	list, err := ownedAll(ctx, db, owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range list {
		text, err := textOf(ctx, db, r)
		if err != nil {
			t.Fatal(err)
		}
		res, err := calobj.Parse(ctx, text, kind)
		if err != nil {
			t.Fatalf("%s: the text does not parse: %v", r.href, err)
		}
		d, err := deriveTodo(res, columnsDerived(r).loc)
		if err != nil {
			t.Fatalf("%s: derive: %v", r.href, err)
		}
		var bytesCol int64
		if err := db.QueryRowContext(ctx, `SELECT text_bytes FROM a_reminders_reminders WHERE id = ?`, r.id).Scan(&bytesCol); err != nil {
			t.Fatal(err)
		}
		wantBytes := textBytes(r.title, r.note)
		if r.hasText {
			wantBytes = int64(len(text))
		}
		sec := func(ms int64) int64 { return ms / 1000 }
		rule := r.rule
		if !r.hasText {
			rule = r.effectiveRule()
		}
		var problems []string
		check := func(ok bool, what string) {
			if !ok {
				problems = append(problems, what)
			}
		}
		check(d.title == r.title && d.note == r.note && d.uid == r.uid, "title, note or uid")
		check((d.due == nil) == (r.due == nil) && (d.due == nil || *d.due == *r.due && d.tz == r.tz && d.dueAt == r.dueAt), "due")
		check(d.repeat == r.repeat && d.ruleForeign == r.ruleForeign, "repeat")
		check(d.due == nil || sameRule(d.rule, rule, *d.due), "rule")
		check(d.doneAt.Valid == r.doneAt.Valid && (d.doneAt.Int64 == 0 || sec(d.doneAt.Int64) == sec(r.doneAt.Int64)), "done")
		check(d.created == 0 || sec(d.created) == sec(r.created), "created")
		check(d.updated == 0 || sec(d.updated) == sec(r.updated), "updated")
		check(reflect.DeepEqual(d.shape, r.shape), "shape")
		check(bytesCol == wantBytes, "text_bytes")
		if len(problems) > 0 {
			t.Errorf("%s (kept text %v): columns differ from the text on %v\ncolumns %+v\nderived %+v", r.href, r.hasText,
				problems, r, d.reminder)
		}
	}
}

// readCorpus reads a file of the corpus.
func readCorpus(t *testing.T, name string) []byte {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS(corpus), name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// todoCorpus lists the VTODO texts of the corpus a PUT accepts.
func todoCorpus(t *testing.T) []string {
	t.Helper()
	dir := os.DirFS(corpus)
	names, err := fs.Glob(dir, "*.ics")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, n := range names {
		b, _ := fs.ReadFile(dir, n)
		if bytes.Contains(b, []byte("BEGIN:VTODO")) && !strings.HasPrefix(n, "refused-") {
			out = append(out, n)
		}
	}
	if len(out) < 5 {
		t.Fatalf("only %d to-dos in the corpus", len(out))
	}
	return out
}

func paris(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// TestCorpusMergeKeepsEverything: on every to-do of the corpus, derive then
// merge without a change gives the same bytes; each change made in the
// web reads back as asked (derive(merge(t, c)) == apply(c, derive(t))) and
// keeps VALARM, PRIORITY, RELATED-TO and the X- lines as written.
func TestCorpusMergeKeepsEverything(t *testing.T) {
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	title, note, undone, done := "Autre titre", "Une note", false, true
	changes := map[string]input{
		"title": {Title: &title},
		"note":  {Note: &note},
		"due":   {Due: optDue{set: true, v: &dueJSON{Date: "2026-12-20", Time: clockOf("10:30"), TZ: "Europe/Paris"}}},
		"done":  {Done: &done},
		"undo":  {Done: &undone},
	}
	for _, name := range todoCorpus(t) {
		body := readCorpus(t, name)
		res, err := calobj.Parse(t.Context(), body, kind)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		d, err := deriveTodo(res, paris(t))
		if err != nil {
			t.Fatalf("%s: derive: %v", name, err)
		}
		if got := mergeTodo(res, d, d, now, false).Encode(); !bytes.Equal(got, body) {
			t.Errorf("%s: merge without a change rewrote the text:\n%s", name, got)
		}
		for what, in := range changes {
			res, _ := calobj.Parse(t.Context(), body, kind)
			before, _ := deriveTodo(res, paris(t))
			after := before
			var p parsed
			if in.Due.v != nil {
				c, _ := ParseCivil(in.Due.v.Date, *in.Due.v.Time)
				p = parsed{due: &c, loc: paris(t)}
			}
			advanced, err := in.apply(&after, p, now)
			if err != nil {
				t.Fatalf("%s %s: apply: %v", name, what, err)
			}
			merged := mergeTodo(res, before, after, now, advanced).Encode()
			res2, err := calobj.Parse(t.Context(), merged, kind)
			if err != nil {
				t.Fatalf("%s %s: the merged text does not parse: %v\n%s", name, what, err, merged)
			}
			got, err := deriveTodo(res2, paris(t))
			if err != nil || !sameRequested(after, got) {
				t.Errorf("%s %s: derive(merge) = %+v (%v), want %+v", name, what, got.reminder, err, after.reminder)
			}
			for _, line := range strings.Split(string(body), "\n") {
				line = strings.TrimRight(line, "\r")
				keep := strings.HasPrefix(line, "PRIORITY") || strings.HasPrefix(line, "RELATED-TO") ||
					strings.HasPrefix(line, "X-") || strings.HasPrefix(line, "TRIGGER") || line == "BEGIN:VALARM"
				if keep && !bytes.Contains(merged, []byte(line)) {
					t.Errorf("%s %s: lost %q", name, what, line)
				}
			}
		}
	}
}

// TestMergeKeepsPriority: a title changed in the web rewrites SUMMARY,
// DTSTAMP and LAST-MODIFIED only.
func TestMergeKeepsPriority(t *testing.T) {
	body := readCorpus(t, "thunderbird-todo-subtask.ics")
	res, _ := calobj.Parse(t.Context(), body, kind)
	before, _ := deriveTodo(res, time.UTC)
	after := before
	after.title = "Faire la valise"
	merged := string(mergeTodo(res, before, after, time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC), false).Encode())
	want := strings.NewReplacer("SUMMARY:Préparer la valise", "SUMMARY:Faire la valise",
		"LAST-MODIFIED:20260110T081000Z", "LAST-MODIFIED:20260301T080000Z",
		"DTSTAMP:20260110T081000Z", "DTSTAMP:20260301T080000Z").Replace(string(body))
	if merged != want {
		t.Errorf("merged:\n%s\nwant:\n%s", merged, want)
	}
}

// openV3 is a database with the Reminders migrations up to 1.5.0.
func openV3(t *testing.T) (*sql.DB, *goose.Provider) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:remv3"+strconv.FormatInt(dbSeq.Add(1), 10)+"?mode=memory&cache=shared&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL);
		INSERT INTO users (username) VALUES ('alex'), ('camille'), ('leo')`); err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(t.Context(), 3); err != nil {
		t.Fatal(err)
	}
	return db, p
}

// TestMigrationFillsNames: a 1.5.0 base gets a uid and a name for each
// reminder and a collection per account; the export gives the same
// reminders after the migration as the 1.5.0 export did, and importing it
// back changes nothing.
func TestMigrationFillsNames(t *testing.T) {
	db, p := openV3(t)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO a_reminders_reminders
		(id, owner_id, title, title_key, note, text_bytes, due_local, tz, due_at, repeat, anchor_day, anchor_month,
		 done_at, created_at, updated_at, uid) VALUES
		(11, 1, 'Loyer', 'loyer', 'virement', 13, '2027-01-31T09:00', 'Europe/Paris', 1801382400000, 'monthly', 31, 1,
		 NULL, 1763370000000, 1763370000000, NULL),
		(12, 1, 'Importé', 'importé', '', 8, NULL, '', NULL, 'none', 0, 0, 1763380000000, 1763370000000,
		 1763380000000, 'a uid with spaces'),
		(13, 2, 'Pain', 'pain', '', 4, '2026-11-20T08:00', 'UTC', 1795161600000, 'daily', 20, 11, NULL,
		 1763370000000, 1763370000000, 'pain@device')`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows := map[int64][2]string{}
	q, err := db.QueryContext(t.Context(), `SELECT id, uid, href FROM a_reminders_reminders`)
	if err != nil {
		t.Fatal(err)
	}
	for q.Next() {
		var id int64
		var uid, href string
		if err := q.Scan(&id, &uid, &href); err != nil {
			t.Fatal(err)
		}
		rows[id] = [2]string{uid, href}
	}
	_ = q.Close()
	want := map[int64][2]string{11: {"11@orrby", "11@orrby.ics"}, 12: {"a uid with spaces", "orrby-12.ics"},
		13: {"pain@device", "pain@device.ics"}}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("uid and href = %v, want %v", rows, want)
	}
	var n int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM a_reminders_lists WHERE legacy = 1 AND length(epoch) = 8`).Scan(&n); err != nil || n != 2 {
		t.Errorf("%d collections (%v), want 2", n, err)
	}
	e := envOn(t, db)
	var log strings.Builder
	e.h.Log = &log
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(log.String())
		}
	})
	assertConsistent(t, db, alex)
	assertConsistent(t, db, camille)
	out := e.exportICS(alex)
	for _, line := range []string{"UID:11@orrby", "SUMMARY:Loyer", "DESCRIPTION:virement",
		"DUE;TZID=Europe/Paris:20270131T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=-1", "UID:a uid with spaces",
		"STATUS:COMPLETED", "COMPLETED:20251117T114640Z"} {
		if !strings.Contains(out, line+"\r\n") {
			t.Errorf("export without %q:\n%s", line, out)
		}
	}
	if res := e.importICS(alex, "merge", out); res.Unchanged != 2 || res.Added+res.Updated != 0 {
		t.Errorf("the export imported back = %+v", res)
	}
}

// envOn starts Reminders on db.
func envOn(t *testing.T, db *sql.DB) *env {
	t.Helper()
	e := newImportEnv(t)
	e.db, e.h.Database = db, db
	return e
}

func (e *env) put(who addon.UserID, href string, body []byte, ifMatch []string, ifNoneMatch bool) (addon.SyncPutResult, error) {
	e.t.Helper()
	return e.a.Put(e.t.Context(), who, "reminders", addon.SyncPut{Href: href, Body: body, IfMatch: ifMatch, IfNoneMatch: ifNoneMatch})
}

func (e *env) mustPut(who addon.UserID, href string, body []byte) addon.SyncPutResult {
	e.t.Helper()
	res, err := e.put(who, href, body, nil, false)
	if err != nil {
		e.t.Fatalf("PUT %s: %v", href, err)
	}
	return res
}

func (e *env) get(who addon.UserID, href string) (addon.SyncItem, bool) {
	e.t.Helper()
	var out addon.SyncItem
	found := false
	if err := e.a.Get(e.t.Context(), who, "reminders", []string{href}, true, func(it addon.SyncItem) error {
		out, found = it, true
		return nil
	}); err != nil {
		e.t.Fatal(err)
	}
	return out, found
}

func (e *env) changes(who addon.UserID, token string) (items, gone []string, next string, err error) {
	e.t.Helper()
	next, err = e.a.Changes(e.t.Context(), who, "reminders", token, false, func(c addon.SyncChange) error {
		if c.Gone {
			gone = append(gone, c.Href)
		} else {
			items = append(items, c.Href)
		}
		return nil
	})
	return items, gone, next, err
}

func (e *env) jsonOf(who addon.UserID, href string) reminderJSON {
	e.t.Helper()
	r, err := byHref(e.t.Context(), e.db, legacyID(e.t, e.db, who), href)
	if err != nil || r == nil {
		e.t.Fatalf("%s: %v", href, err)
	}
	return toJSON(*r, true)
}

func syncCode(err error) string {
	var se *addon.SyncError
	if errors.As(err, &se) {
		return strconv.Itoa(se.Status) + " " + se.Code + " " + se.Element + " " + se.Href
	}
	if err == nil {
		return "nil"
	}
	return err.Error()
}

// TestPutConditionsAndUID: a PUT keeps the bytes and gives its ETag; the
// same text writes nothing; If-None-Match, If-Match, another reminder's
// UID, a changed UID and a date before 1900 are refused with their codes.
func TestPutConditionsAndUID(t *testing.T) {
	e := newEnv(t)
	body := readCorpus(t, "apple-reminder-advanced.ics")
	first := e.mustPut(alex, "plantes.ics", body)
	if !first.Created || !strings.HasPrefix(first.ETag, `"00000000.`) {
		t.Fatalf("PUT = %+v", first)
	}
	if it, ok := e.get(alex, "plantes.ics"); !ok || !bytes.Equal(it.Data, body) || it.ETag != first.ETag {
		t.Errorf("GET = %v %q", ok, it.ETag)
	}
	if again := e.mustPut(alex, "plantes.ics", body); again.ETag != first.ETag || again.Created {
		t.Errorf("the same text again = %+v", again)
	}
	_, err := e.put(alex, "plantes.ics", body, nil, true)
	if got := syncCode(err); got != "412 caldav_precondition_failed  " {
		t.Errorf("If-None-Match * = %s", got)
	}
	changed := bytes.Replace(body, []byte("SUMMARY:Arroser les "), []byte("SUMMARY:Arroser des "), 1)
	if _, err := e.put(alex, "plantes.ics", changed, []string{`"00000000.x.1"`}, false); syncCode(err) != "412 caldav_precondition_failed  " {
		t.Errorf("If-Match of another = %s", syncCode(err))
	}
	second, err := e.put(alex, "plantes.ics", changed, []string{first.ETag}, false)
	if err != nil || second.ETag == first.ETag || second.Created {
		t.Errorf("If-Match of its own = %+v %v", second, err)
	}
	_, err = e.put(alex, "copy.ics", body, nil, false)
	if got := syncCode(err); got != "403 caldav_uid_conflict {urn:ietf:params:xml:ns:caldav}no-uid-conflict plantes.ics" {
		t.Errorf("another's UID = %s", got)
	}
	other := bytes.Replace(body, []byte("UID:9F8E7D6C"), []byte("UID:0000"), 1)
	if _, err := e.put(alex, "plantes.ics", other, nil, false); !strings.HasPrefix(syncCode(err), "403 caldav_uid_changed") {
		t.Errorf("a changed UID = %s", syncCode(err))
	}
	if _, err := e.put(alex, "old.ics", readCorpus(t, "refused-1899.ics"), nil, false); !strings.HasPrefix(syncCode(err),
		"403 caldav_date_out_of_range {urn:ietf:params:xml:ns:caldav}min-date-time") && !strings.HasPrefix(syncCode(err), "403 caldav_wrong_component") {
		t.Errorf("1899 = %s", syncCode(err))
	}
	old := bytes.Replace(body, []byte("DUE;TZID=Europe/Paris:20261214T090000"), []byte("DUE;TZID=Europe/Paris:18991214T090000"), 1)
	old = bytes.Replace(old, []byte("UID:9F8E7D6C"), []byte("UID:1899"), 1)
	if _, err := e.put(alex, "old.ics", old, nil, false); !strings.HasPrefix(syncCode(err),
		"403 caldav_date_out_of_range {urn:ietf:params:xml:ns:caldav}min-date-time") {
		t.Errorf("a due date in 1899 = %s", syncCode(err))
	}
	if _, err := e.put(alex, "event.ics", readCorpus(t, "refused-vevent-in-todo.ics"), nil, false); !strings.HasPrefix(syncCode(err), "403 caldav_wrong_component") {
		t.Errorf("a VEVENT = %s", syncCode(err))
	}
	if _, found := e.get(camille, "plantes.ics"); found {
		t.Error("Camille reads Alex's reminder")
	}
	assertConsistent(t, e.db, alex)
}

// TestChangesAndTraces: the token moves with each write of the web or of a
// device, a deletion leaves a trace, a name set by a device does not move
// it, and a trace past 90 days raises floor: an older token is refused.
func TestChangesAndTraces(t *testing.T) {
	e := newEnv(t)
	_, _, tok0, err := e.changes(alex, "")
	if err != nil {
		t.Fatal(err)
	}
	var web reminderJSON
	e.must(alex, http.MethodPost, "/reminders", `{"title":"Pain"}`, http.StatusCreated, &web)
	e.mustPut(alex, "valise.ics", readCorpus(t, "thunderbird-todo-subtask.ics"))
	items, gone, tok1, err := e.changes(alex, tok0)
	if err != nil || len(items) != 2 || len(gone) != 0 || tok1 == tok0 {
		t.Fatalf("changes = %v %v %q %v", items, gone, tok1, err)
	}
	name := "Courses"
	if err := e.a.SetProps(t.Context(), alex, "reminders", addon.SyncProps{Name: &name}); err != nil {
		t.Fatal(err)
	}
	col, _ := e.a.Collection(t.Context(), alex, "reminders")
	if col.Token != tok1 || col.Name != "Courses" {
		t.Errorf("collection after SetProps = %+v, token %q", col, tok1)
	}
	e.tick()
	e.must(alex, http.MethodPatch, "/reminders/"+web.ID, `{"title":"Pain complet"}`, http.StatusOK, nil)
	if err := e.a.Delete(t.Context(), alex, "reminders", "valise.ics", nil); err != nil {
		t.Fatal(err)
	}
	items, gone, _, err = e.changes(alex, tok1)
	if err != nil || len(items) != 1 || !slices.Equal(gone, []string{"valise.ics"}) {
		t.Fatalf("changes = %v %v %v", items, gone, err)
	}
	e.must(alex, http.MethodPatch, "/reminders/"+web.ID, `{"note":"au levain"}`, http.StatusOK, nil)
	_, _, tok2, _ := e.changes(alex, tok1)
	if err := e.a.Delete(t.Context(), alex, "reminders", "valise.ics", nil); !errors.Is(err, addon.ErrSyncNotFound) {
		t.Errorf("deleting it again = %v", err)
	}
	e.h.Clock = e.h.Clock.Add(91 * 24 * time.Hour)
	e.must(alex, http.MethodPatch, "/reminders/"+web.ID, `{"title":"Pain de mie"}`, http.StatusOK, nil)
	if n := e.countRows(`SELECT count(*) FROM a_reminders_removed`); n != 0 {
		t.Errorf("%d traces past 90 days", n)
	}
	if _, _, _, err := e.changes(alex, tok1); !errors.Is(err, addon.ErrSyncTokenInvalid) {
		t.Errorf("a token older than floor = %v", err)
	}
	if _, _, _, err := e.changes(alex, tok2); err != nil {
		t.Errorf("a token taken after the trace = %v", err)
	}
	e.h.SetGeneration("0000beef")
	if _, _, _, err := e.changes(alex, tok2); !errors.Is(err, addon.ErrSyncTokenInvalid) {
		t.Errorf("a token of another generation = %v", err)
	}
	assertConsistent(t, e.db, alex)
}

// TestLinksAcrossPutAndDelete: a PUT keeps the reminder's links (an
// update, never a delete and a create); a DELETE drops them as the web does.
func TestLinksAcrossPutAndDelete(t *testing.T) {
	e := newEnv(t)
	var web reminderJSON
	e.must(alex, http.MethodPost, "/reminders", `{"title":"Relire"}`, http.StatusCreated, &web)
	e.must(alex, http.MethodPut, "/reminders/"+web.ID+"/links/doc", "", http.StatusNoContent, nil)
	r, _ := byHref(t.Context(), e.db, legacyID(t, e.db, alex), web.ID+"@orrby.ics")
	text := bytes.Replace(generate(*r), []byte("SUMMARY:Relire"), []byte("SUMMARY:Relire le plan"), 1)
	if res := e.mustPut(alex, r.href, text); res.Created {
		t.Fatal("the PUT created a reminder")
	}
	var links struct {
		Links []linkJSON `json:"links"`
	}
	e.must(alex, http.MethodGet, "/reminders/"+web.ID+"/links", "", http.StatusOK, &links)
	if len(links.Links) != 1 {
		t.Errorf("%d links after a PUT", len(links.Links))
	}
	assertConsistent(t, e.db, alex)
	if err := e.a.Delete(t.Context(), alex, "reminders", r.href, nil); err != nil {
		t.Fatal(err)
	}
	if ids, _ := e.h.Links().OfNode(t.Context(), alex, "doc"); len(ids) != 0 {
		t.Errorf("links left after a DELETE: %v", ids)
	}
}

// TestTickRepeatingFourWays: a repeating reminder ticked in the web moves
// to its next time (a COUNT becomes the UNTIL of the same last day, the
// end of the series makes it done); Apple advances it and adds a done copy;
// tasks.org advances it; Thunderbird closes one occurrence (openDue), and
// the web ticks it on from there.
func TestTickRepeatingFourWays(t *testing.T) {
	e := newEnv(t)
	// The web: weekly, 3 times, from Wednesday 18 November 2026.
	var web reminderJSON
	e.must(alex, http.MethodPost, "/reminders", `{"title":"Arroser","due":{"date":"2026-11-18","time":"09:00","tz":"Europe/Paris"},
		"rule":{"freq":"weekly","interval":1,"days":["WE"],"monthly":null,"until":null,"count":3}}`, http.StatusCreated, &web)
	if web.Rule == nil || web.Rule.Count != 3 || web.Repeat != Weekly {
		t.Fatalf("created %+v", web)
	}
	for _, want := range []string{"2026-11-25", "2026-12-02"} {
		e.must(alex, http.MethodPatch, "/reminders/"+web.ID, `{"done":true}`, http.StatusOK, &web)
		if web.Done || web.Due.Date != want || web.Rule.Count != 0 || web.Rule.Until.Date() != "2026-12-02" {
			t.Errorf("ticked: due %+v rule %+v done %v, want %s", web.Due, web.Rule, web.Done, want)
		}
	}
	e.must(alex, http.MethodPatch, "/reminders/"+web.ID, `{"done":true}`, http.StatusOK, &web)
	if !web.Done || web.Due.Date != "2026-12-02" {
		t.Errorf("the last time: %+v", web)
	}

	// Apple: the reminder advanced, and a done copy.
	e.mustPut(alex, "plantes.ics", readCorpus(t, "apple-reminder-advanced.ics"))
	e.mustPut(alex, "plantes-fait.ics", readCorpus(t, "apple-reminder-done-copy.ics"))
	if j := e.jsonOf(alex, "plantes.ics"); j.Done || j.Due.Date != "2026-12-14" || j.Due.Time == nil || *j.Due.Time != "09:00" {
		t.Errorf("Apple's: %+v", j)
	}
	if j := e.jsonOf(alex, "plantes-fait.ics"); !j.Done {
		t.Errorf("Apple's copy: %+v", j)
	}

	// tasks.org: the DUE moved on.
	tasks := readCorpus(t, "tasksorg-recurring-todo.ics")
	e.mustPut(alex, "poubelles.ics", tasks)
	e.mustPut(alex, "poubelles.ics", bytes.Replace(tasks, []byte("DUE;VALUE=DATE:20260307"), []byte("DUE;VALUE=DATE:20260314"), 1))
	if j := e.jsonOf(alex, "poubelles.ics"); j.Done || j.Due.Date != "2026-03-14" || j.Rule == nil || j.Rule.Freq != Weekly {
		t.Errorf("tasks.org's: %+v", j)
	}

	// Thunderbird: 2 February done as an occurrence; the 3rd shows.
	e.mustPut(alex, "vitamines.ics", readCorpus(t, "thunderbird-todo-done-occurrence.ics"))
	j := e.jsonOf(alex, "vitamines.ics")
	if j.Done || j.Due.Date != "2026-02-03" {
		t.Errorf("Thunderbird's: %+v", j)
	}
	e.h.Clock = time.Date(2026, 2, 3, 7, 0, 0, 0, time.UTC)
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"done":true}`, http.StatusOK, &j)
	if j.Done || j.Due.Date != "2026-02-04" {
		t.Errorf("Thunderbird's ticked in the web: %+v", j)
	}
	it, _ := e.get(alex, "vitamines.ics")
	text := string(it.Data)
	for _, want := range []string{"DUE;VALUE=DATE:20260204\r\n", "DTSTART;VALUE=DATE:20260204\r\n",
		"RRULE:FREQ=DAILY;UNTIL=20260206\r\n", "X-MOZ-GENERATION:4\r\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("ticked text without %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "RECURRENCE-ID") {
		t.Errorf("the occurrence done before the new due date stays:\n%s", text)
	}
	assertConsistent(t, e.db, alex)
}

// TestDueFromStart: a to-do with DTSTART and no DUE (Thunderbird) shows
// its start as its due date; a change in the web writes DTSTART, adds no
// DUE, and keeps the rest.
func TestDueFromStart(t *testing.T) {
	e := newEnv(t)
	e.mustPut(alex, "valise.ics", readCorpus(t, "thunderbird-todo-subtask.ics"))
	j := e.jsonOf(alex, "valise.ics")
	if j.Due == nil || j.Due.Date != "2026-03-20" || j.Due.Time != nil || !slices.Contains(j.Kept, "other") {
		t.Fatalf("due %+v kept %v", j.Due, j.Kept)
	}
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"due":{"date":"2026-03-21","time":null,"tz":"`+j.Due.TZ+`"}}`, http.StatusOK, &j)
	it, _ := e.get(alex, "valise.ics")
	text := string(it.Data)
	if !strings.Contains(text, "DTSTART;VALUE=DATE:20260321\r\n") || strings.Contains(text, "DUE") ||
		!strings.Contains(text, "PRIORITY:1\r\n") || !strings.Contains(text, "RELATED-TO;RELTYPE=PARENT:") {
		t.Errorf("text:\n%s", text)
	}
	assertConsistent(t, e.db, alex)
}

// TestDeviceRuleAndCutFields: a rule outside the common set is shown by
// its first date, and changed only with replaceRule; a field cut to its
// column is read-only; repeat and rule together are refused.
func TestDeviceRuleAndCutFields(t *testing.T) {
	e := newEnv(t)
	tasks := string(readCorpus(t, "tasksorg-recurring-todo.ics"))
	foreign := strings.Replace(tasks, "RRULE:FREQ=WEEKLY;BYDAY=SA", "RRULE:FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1", 1)
	e.mustPut(alex, "f.ics", []byte(foreign))
	j := e.jsonOf(alex, "f.ics")
	if j.RuleForeign == nil || *j.RuleForeign != "FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1" || j.Rule != nil || j.Repeat != Once {
		t.Fatalf("foreign %+v", j)
	}
	rec := e.do(alex, http.MethodPatch, "/reminders/"+j.ID, `{"repeat":"daily"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "reminders_foreign_rule") {
		t.Errorf("a device's rule changed = %d %s", rec.Code, rec.Body)
	}
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"repeat":"none","rule":null}`, http.StatusUnprocessableEntity, nil)
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"repeat":"none","title":"Poubelles"}`, http.StatusOK, &j)
	if j.RuleForeign == nil {
		t.Error("an older page sending repeat none dropped the device's rule")
	}
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"rule":{"freq":"weekly","interval":1,"days":["SA"],"monthly":null,"until":null,"count":null},"replaceRule":true}`, http.StatusOK, &j)
	if j.RuleForeign != nil || j.Rule == nil || j.Repeat != Weekly {
		t.Errorf("replaced: %+v", j)
	}
	long := strings.Replace(tasks, "SUMMARY:Sortir les poubelles", "SUMMARY:"+strings.Repeat("é", 400), 1)
	long = strings.Replace(long, "UID:6153486517236781523", "UID:long", 1)
	e.mustPut(alex, "long.ics", []byte(long))
	j = e.jsonOf(alex, "long.ics")
	if !slices.Equal(j.Truncated, []string{"title"}) {
		t.Fatalf("truncated %v", j.Truncated)
	}
	rec = e.do(alex, http.MethodPatch, "/reminders/"+j.ID, `{"title":"court"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"field":"title"`) {
		t.Errorf("a cut title changed = %d %s", rec.Code, rec.Body)
	}
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"title":`+strconv.Quote(j.Title)+`,"note":"x"}`, http.StatusOK, nil)
	e.must(alex, http.MethodPost, "/reminders", `{"title":"x","repeat":"daily","rule":null}`, http.StatusUnprocessableEntity, nil)
	rec = e.do(alex, http.MethodPost, "/reminders", `{"title":"x","due":{"date":"2026-11-18","time":"09:00","tz":"UTC"},
		"rule":{"freq":"weekly","interval":1,"days":["MO"],"monthly":null,"until":null,"count":null}}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"rule":"start_not_occurrence"`) {
		t.Errorf("a start off the rule = %d %s", rec.Code, rec.Body)
	}
	assertConsistent(t, e.db, alex)
}

// TestQueryByUIDAndRange: a calendar-query by UID and by time-range.
func TestQueryByUIDAndRange(t *testing.T) {
	e := newEnv(t)
	e.mustPut(alex, "valise.ics", readCorpus(t, "thunderbird-todo-subtask.ics"))
	e.mustPut(alex, "plantes.ics", readCorpus(t, "apple-reminder-advanced.ics"))
	e.must(alex, http.MethodPost, "/reminders", `{"title":"Pain","due":{"date":"2027-06-01","time":"09:00","tz":"UTC"}}`, http.StatusCreated, nil)
	query := func(q addon.SyncQuery) []string {
		var out []string
		if err := e.a.Query(t.Context(), alex, "reminders", q, false, func(it addon.SyncItem) error {
			out = append(out, it.Href)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := query(addon.SyncQuery{UID: "8a7b6c5d-4e3f-4a1b-9c8d-7e6f5a4b3c2d"}); !slices.Equal(got, []string{"valise.ics"}) {
		t.Errorf("by UID = %v", got)
	}
	march := &addon.SyncRange{Start: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)}
	if got := query(addon.SyncQuery{Range: march}); !slices.Equal(got, []string{"valise.ics"}) {
		t.Errorf("March 2026 = %v", got)
	}
	later := &addon.SyncRange{Start: time.Date(2027, 5, 1, 0, 0, 0, 0, time.UTC), End: time.Date(2027, 7, 1, 0, 0, 0, 0, time.UTC)}
	if got := query(addon.SyncQuery{Range: later}); len(got) != 2 || slices.Contains(got, "valise.ics") {
		t.Errorf("May and June 2027 (the weekly one by excess) = %v", got)
	}
}

// TestRuleColumnRoundTrip: the column keeps WeekStart and the yearly
// Clamp, which the JSON of the routes does not hold.
func TestRuleColumnRoundTrip(t *testing.T) {
	for _, r := range []recur.Rule{
		{Freq: recur.Weekly, Interval: 2, Days: []time.Weekday{time.Monday, time.Thursday}, WeekStart: time.Sunday, Count: 10},
		{Freq: recur.Yearly, Interval: 1, Clamp: true, Until: recur.Civil{Year: 2030, Month: 2, Day: 28}, WeekStart: time.Monday},
		{Freq: recur.Monthly, Interval: 1, Nth: -1, NthDay: time.Friday, WeekStart: time.Monday},
	} {
		got, err := decodeRule(encodeRule(&r))
		if err != nil || !reflect.DeepEqual(*got, r) {
			t.Errorf("%+v -> %q -> %+v %v", r, encodeRule(&r), got, err)
		}
	}
}

// TestUniqueIndexAnswersAsTheCheck: a second write of the same UID or name
// that passed its check before the first one wrote (two PUTs at once)
// meets the unique index, answered as the check would have.
func TestUniqueIndexAnswersAsTheCheck(t *testing.T) {
	e := newEnv(t)
	body := readCorpus(t, "apple-reminder-advanced.ics")
	e.mustPut(alex, "plantes.ics", body)
	res, _ := calobj.Parse(t.Context(), body, kind)
	d, _ := deriveTodo(res, time.UTC)
	for _, c := range []struct{ href, uid, want string }{
		{"autre.ics", d.uid, "403 caldav_uid_conflict"},
		{"plantes.ics", "another", "412 caldav_precondition_failed"},
	} {
		href, want := c.href, c.want
		d.href, d.uid = c.href, c.uid
		l := legacyList(t, e.db, alex)
		tx, err := e.db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = writeItem(t.Context(), tx, e.h, l, nil, body, d.reminder)
		_ = tx.Rollback()
		if got := syncCode(syncError(err)); !strings.HasPrefix(got, want) {
			t.Errorf("%s = %s, want %s", href, got, want)
		}
	}
}

// TestNoteLineBreaks: a note's line breaks are kept as iCalendar has them
// ("\r\n" becomes "\n"), and another control character, which would
// break the text a device reads, is refused.
func TestNoteLineBreaks(t *testing.T) {
	e := newEnv(t)
	var j reminderJSON
	e.must(alex, http.MethodPost, "/reminders", `{"title":"a","note":"un\r\ndeux\rtrois"}`, http.StatusCreated, &j)
	if *j.Note != "un\ndeux\ntrois" {
		t.Errorf("note %q", *j.Note)
	}
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"note":"a\u0007b"}`, http.StatusUnprocessableEntity, nil)
	assertConsistent(t, e.db, alex)
}
