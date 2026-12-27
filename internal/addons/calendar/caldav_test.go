package calendar

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addon/recur"
)

// corpusDir holds the resources written as the devices write them (#68).
const corpusDir = "../../addon/ical/testdata/caldav"

var paris = func() *time.Location { l, _ := recur.LoadZone("Europe/Paris"); return l }()

// corpus reads every resource of the corpus a PUT to events/ takes.
func corpus(t *testing.T) map[string][]byte {
	t.Helper()
	dir := os.DirFS(corpusDir)
	names, err := fs.Glob(dir, "*.ics")
	if err != nil || len(names) == 0 {
		t.Fatalf("no corpus: %v", err)
	}
	out := map[string][]byte{}
	for _, n := range names {
		b, err := fs.ReadFile(dir, n)
		if err != nil {
			t.Fatal(err)
		}
		res, err := calobj.Parse(t.Context(), b, "events")
		if err != nil {
			continue
		}
		if _, err := deriveEvent(res, paris); err != nil {
			continue
		}
		out[n] = b
	}
	if len(out) < 12 {
		t.Fatalf("only %d events in the corpus", len(out))
	}
	return out
}

func parse(t *testing.T, b []byte) *calobj.Resource {
	t.Helper()
	res, err := calobj.Parse(t.Context(), b, "events")
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, b)
	}
	return res
}

func mustDerive(t *testing.T, b []byte) derived {
	t.Helper()
	d, err := deriveEvent(parse(t, b), paris)
	if err != nil {
		t.Fatalf("derive: %v\n%s", err, b)
	}
	return d
}

var mergeNow = time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

// A merge without change gives the text back byte for byte.
func TestMergeNothingKeepsTheText(t *testing.T) {
	for name, b := range corpus(t) {
		d := mustDerive(t, b)
		res, err := mergeEvent(parse(t, b), d, d, paris, mergeNow)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := res.Encode(); !bytes.Equal(got, b) {
			t.Errorf("%s: merge of nothing changed the text:\n%s", name, got)
		}
	}
}

// Every web change of every resource of the corpus reads back as asked:
// derive(merge(t, c)) == apply(c, derive(t)), and what Orrby does not show
// stays (VALARM, ATTENDEE, X-*).
func TestMergeReadsBack(t *testing.T) {
	changes := map[string]func(d *derived){
		"title": func(d *derived) { d.f.title = "Nouveau titre" },
		"place": func(d *derived) { d.f.place = "Salle 4" },
		"description": func(d *derived) {
			d.f.description = "Nouvelle description\nsur deux lignes"
		},
		"colour": func(d *derived) { d.f.colour = "violet" },
		"date": func(d *derived) {
			d.f.start, d.f.end = d.f.start.AddDays(1), d.f.end.AddDays(1)
		},
		"zone": func(d *derived) {
			if !d.f.allDay {
				d.f.tz = "America/New_York"
			}
		},
		"all day": func(d *derived) {
			d.f.allDay = !d.f.allDay
			d.f.start.Hour, d.f.start.Minute, d.f.end = 0, 0, recur.Civil{Year: d.f.start.Year, Month: d.f.start.Month, Day: d.f.start.Day}
			if !d.f.allDay {
				d.f.start.Hour, d.f.end.Hour = 9, 10
			}
		},
		"rule": func(d *derived) {
			d.foreign, d.foreignUntil = "", recur.Civil{}
			d.rule, d.hasRule = recur.Rule{Freq: recur.Weekly, Interval: 2, Count: 6, WeekStart: time.Monday}, true
		},
		"no rule": func(d *derived) {
			d.foreign, d.hasRule, d.rule = "", false, recur.Rule{}
		},
		"this one": func(d *derived) {
			if !d.hasRule {
				return
			}
			c, _ := d.series().rs().Next(d.f.start)
			x := exception{occurrence: c.String(), fields: d.f}
			x.times = d.f.at(c)
			x.title, x.start, x.end = "Déplacée", x.start.AddDays(1), x.end.AddDays(1)
			d.xs = withException(d.xs, x)
		},
		"cancel one": func(d *derived) {
			if !d.hasRule {
				return
			}
			c, _ := d.series().rs().Next(d.f.start)
			d.xs = withException(d.xs, exception{occurrence: c.String(), cancelled: true, fields: fields{colour: Colours[0]}})
		},
	}
	for name, b := range corpus(t) {
		for what, change := range changes {
			before := mustDerive(t, b)
			after := before
			after.xs = append([]exception(nil), before.xs...)
			change(&after)
			if err := finishRule(&after); err != nil {
				t.Fatalf("%s, %s: %v", name, what, err)
			}
			if !keepsExceptions(before.series(), after.series()) {
				after.xs = nil
			}
			// As save does: a series written in UTC that no longer is one is
			// asked on the collection's clock (#135).
			after = offUTC(parse(t, b).Master, after, paris)
			res, err := mergeEvent(parse(t, b), before, after, paris, mergeNow)
			if err != nil {
				t.Fatalf("%s, %s: %v", name, what, err)
			}
			text := res.Encode()
			got := mustDerive(t, text)
			if got.f != after.f || !sameRepeat(got, after) || !sameExceptions(got.xs, after.xs) {
				t.Errorf("%s, %s: reads back\n%+v %+v %d %v\nwant\n%+v %+v %d %v", name, what, got.f, got.rule,
					len(got.xs), got.until, after.f, after.rule, len(after.xs), after.until)
				continue
			}
			for _, line := range strings.Split(string(b), "\n") {
				line = strings.TrimRight(line, "\r")
				kept := strings.HasPrefix(line, "BEGIN:VALARM") || strings.HasPrefix(line, "ATTENDEE") ||
					strings.HasPrefix(line, "X-") && !strings.HasPrefix(line, "X-ALT-DESC") && !strings.HasPrefix(line, zoneProp)
				if kept && !strings.Contains(string(text), line) {
					t.Errorf("%s, %s: lost %q", name, what, line)
				}
			}
			if what == "description" && (strings.Contains(string(text), "X-ALT-DESC") || strings.Contains(string(text), "ALTREP")) {
				t.Errorf("%s: X-ALT-DESC or ALTREP left:\n%s", name, text)
			}
		}
	}
}

// A title changed on Outlook's text rewrites SUMMARY, DTSTAMP and
// LAST-MODIFIED only: its Windows TZID, its folds and its SEQUENCE stay.
func TestMergeTitleTouchesOnlyItsLines(t *testing.T) {
	b := corpusFile(t, "outlook-windows-tz.ics")
	before := mustDerive(t, b)
	after := before
	after.f.title = "Revue"
	res, err := mergeEvent(parse(t, b), before, after, paris, mergeNow)
	if err != nil {
		t.Fatal(err)
	}
	old, got := strings.Split(string(b), "\r\n"), strings.Split(string(res.Encode()), "\r\n")
	changed := map[string]bool{}
	for _, l := range got {
		if !strings.Contains(string(b), l+"\r\n") {
			changed[strings.SplitN(strings.SplitN(l, ":", 2)[0], ";", 2)[0]] = true
		}
	}
	for k := range changed {
		if k != "SUMMARY" && k != "DTSTAMP" && k != "LAST-MODIFIED" {
			t.Errorf("line %s changed:\n%s", k, res.Encode())
		}
	}
	if len(got) != len(old) || !strings.Contains(string(res.Encode()), "SEQUENCE:0\r\n") {
		t.Errorf("lines added or SEQUENCE moved:\n%s", res.Encode())
	}
}

// generate is read back as the columns it was written from.
func TestGenerateReadsBack(t *testing.T) {
	e := newEnv(t)
	for _, body := range []string{
		`{"title":"Seul","start":{"date":"2026-12-01","time":"09:00"},"end":{"date":"2026-12-01","time":"10:00"},"tz":"Europe/Paris"}`,
		`{"title":"Jours","allDay":true,"start":{"date":"2026-12-01"},"end":{"date":"2026-12-03"},"tz":"Asia/Tokyo"}`,
		`{"title":"Hebdo","start":{"date":"2026-12-03","time":"09:00"},"end":{"date":"2026-12-03","time":"10:00"},"tz":"Europe/Paris","repeat":"weekly","until":"2027-03-01"}`,
		`{"title":"Dernier vendredi","start":{"date":"2026-12-25","time":"18:00"},"end":{"date":"2026-12-25","time":"19:00"},"tz":"Europe/Paris","rule":{"freq":"monthly","interval":1,"days":[],"monthly":{"nth":-1,"weekday":"FR"},"until":null,"count":10}}`,
		`{"title":"Le 31","start":{"date":"2027-01-31","time":"08:00"},"end":{"date":"2027-01-31","time":"08:30"},"tz":"Europe/Paris","rule":{"freq":"monthly","interval":1,"days":[],"monthly":{"day":31,"clamp":false},"until":null,"count":null}}`,
	} {
		e.must(alex, "POST", "/events", body, http.StatusCreated, nil)
	}
	assertConsistent(t, e.db, alex)
}

// assertConsistent reads every event of owner and compares its columns
// with what its text gives: kept, or generated from them.
func assertConsistent(t *testing.T, db *sql.DB, owner addon.UserID) {
	t.Helper()
	ctx := t.Context()
	s, err := readSync(ctx, db, defaultCal(t, db, owner).id)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, `SELECT `+columns+`, ical FROM a_calendar_events WHERE owner_id = ?`, int64(owner))
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		e    event
		text sql.NullString
	}
	var list []row
	for rows.Next() {
		var r row
		if r.e, err = scanEvent(rows, &r.text); err != nil {
			t.Fatal(err)
		}
		list = append(list, r)
	}
	_ = rows.Close()
	for _, r := range list {
		xs, err := exceptionsOf(ctx, db, r.e.id)
		if err != nil {
			t.Fatal(err)
		}
		text := []byte(r.text.String)
		if !r.text.Valid {
			text = generate(r.e, xs)
		}
		home := s.home()
		if r.text.Valid {
			home = r.e.readZone() // the zone its columns were drawn in
		}
		d, err := deriveEvent(parse(t, text), home)
		if err != nil {
			t.Fatalf("event %d: %v\n%s", r.e.id, err, text)
		}
		want, cols := rowOf(d), derivedOf(r.e, xs)
		wantXs := d.xs
		gotXs := xs
		if !r.text.Valid {
			gotXs = liveExceptions(cols)
		}
		bad := r.e.fields != want.fields || r.e.repeat != want.repeat || r.e.until != want.until ||
			r.e.startAt != want.startAt || r.e.endAt != want.endAt || r.e.foreign != want.foreign ||
			shapeColumn(r.e.shape) != shapeColumn(want.shape) || !sameRepeat(cols, d) || !sameExceptions(gotXs, wantXs) ||
			r.e.uid != d.uid
		if r.text.Valid && (r.e.lastEnd == nil) != (want.lastEnd == nil) ||
			r.e.lastEnd != nil && want.lastEnd != nil && *r.e.lastEnd != *want.lastEnd {
			bad = true
		}
		if bad {
			t.Errorf("event %d: columns\n%+v %v %v %v %v %d\ndo not read from its text\n%+v %v %v %v %v %d", r.e.id,
				r.e.fields, r.e.repeat, r.e.until, r.e.rule, r.e.foreign, len(gotXs), want.fields, want.repeat, want.until,
				d.rule, want.foreign, len(wantXs))
		}
	}
}

// putText puts a resource of the corpus (or any text) as a device does.
func (e *env) put(href string, body []byte, p addon.SyncPut) (addon.SyncPutResult, error) {
	p.Href, p.Body = href, body
	return e.a.Put(e.t.Context(), alex, "events", p)
}

func corpusFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS(corpusDir), name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func syncCode(err error) string {
	var se *addon.SyncError
	if errors.As(err, &se) {
		return strconv.Itoa(se.Status) + " " + se.Code + " " + se.Href
	}
	if err == nil {
		return "ok"
	}
	return err.Error()
}

// The conditions and the UID are read in the transaction of the write.
func TestSyncPutConditionsAndUID(t *testing.T) {
	e := newEnv(t)
	body := corpusFile(t, "apple-weekly-alarm.ics")
	res, err := e.put("a.ics", body, addon.SyncPut{IfNoneMatch: true})
	if err != nil || !res.Created || res.ETag == "" {
		t.Fatalf("create = %+v %v", res, err)
	}
	if _, err := e.put("a.ics", body, addon.SyncPut{IfNoneMatch: true}); syncCode(err) != "412 caldav_precondition_failed " {
		t.Errorf("If-None-Match on an existing one = %s", syncCode(err))
	}
	if _, err := e.put("a.ics", body, addon.SyncPut{IfMatch: []string{`W/` + res.ETag}}); syncCode(err) != "412 caldav_precondition_failed " {
		t.Errorf("a weak If-Match = %s", syncCode(err))
	}
	if _, err := e.put("b.ics", body, addon.SyncPut{IfMatch: []string{"*"}}); syncCode(err) != "412 caldav_precondition_failed " {
		t.Errorf("If-Match * on a missing one = %s", syncCode(err))
	}
	same, err := e.put("a.ics", body, addon.SyncPut{IfMatch: []string{res.ETag}})
	if err != nil || same.ETag != res.ETag || same.Created {
		t.Errorf("the same text = %+v %v, want the same ETag", same, err)
	}
	changed := bytes.Replace(body, []byte("SUMMARY:"), []byte("SUMMARY:Vu "), 1)
	next, err := e.put("a.ics", changed, addon.SyncPut{IfMatch: []string{res.ETag}})
	if err != nil || next.ETag == res.ETag {
		t.Fatalf("a change = %+v %v", next, err)
	}
	if _, err := e.put("a.ics", body, addon.SyncPut{IfMatch: []string{res.ETag}}); syncCode(err) != "412 caldav_precondition_failed " {
		t.Errorf("the second PUT with the same If-Match = %s", syncCode(err))
	}
	if _, err := e.put("other.ics", body, addon.SyncPut{}); syncCode(err) != "403 caldav_uid_conflict a.ics" {
		t.Errorf("the same UID under another name = %s", syncCode(err))
	}
	other := bytes.ReplaceAll(changed, []byte("UID:"), []byte("UID:x"))
	if _, err := e.put("a.ics", other, addon.SyncPut{}); syncCode(err) != "403 caldav_uid_changed " {
		t.Errorf("a UID changed = %s", syncCode(err))
	}
	if _, err := e.put("old.ics", corpusFile(t, "refused-1899.ics"), addon.SyncPut{}); !strings.HasPrefix(syncCode(err), "403 caldav_") {
		t.Errorf("1899 = %s", syncCode(err))
	}
	var got []addon.SyncItem
	if err := e.a.Get(t.Context(), alex, "events", []string{"a.ics", "none.ics"}, true, func(it addon.SyncItem) error {
		got = append(got, it)
		return nil
	}); err != nil || len(got) != 1 || !bytes.Equal(got[0].Data, changed) || got[0].ETag != next.ETag {
		t.Fatalf("GET = %v %v", got, err)
	}
	assertConsistent(t, e.db, alex)
}

// changes lists what Changes sends since tok.
func (e *env) changes(tok string) (map[string]bool, string, error) {
	out := map[string]bool{}
	next, err := e.a.Changes(e.t.Context(), alex, "events", tok, false, func(c addon.SyncChange) error {
		out[c.Href] = c.Gone
		return nil
	})
	return out, next, err
}

// A deletion leaves a trace; the floor refuses a token that no longer
// lists every deletion; another generation or epoch refuses every token.
func TestSyncTracesAndTokens(t *testing.T) {
	e := newEnv(t)
	for _, n := range []string{"apple-birthday.ics", "floating.ics"} {
		if _, err := e.put(n, corpusFile(t, n), addon.SyncPut{}); err != nil {
			t.Fatal(err)
		}
	}
	all, t0, err := e.changes("")
	if err != nil || len(all) != 2 {
		t.Fatalf("first round = %v %v", all, err)
	}
	if err := e.a.Delete(t.Context(), alex, "events", "floating.ics", []string{`"nope"`}); syncCode(err) != "412 caldav_precondition_failed " {
		t.Errorf("DELETE with a wrong If-Match = %s", syncCode(err))
	}
	if err := e.a.Delete(t.Context(), alex, "events", "floating.ics", nil); err != nil {
		t.Fatal(err)
	}
	if err := e.a.Delete(t.Context(), alex, "events", "floating.ics", nil); !errors.Is(err, addon.ErrSyncNotFound) {
		t.Errorf("DELETE again = %v", err)
	}
	got, t1, err := e.changes(t0)
	if err != nil || len(got) != 1 || !got["floating.ics"] {
		t.Fatalf("after a delete = %v %v", got, err)
	}
	if got, _, _ := e.changes(t1); len(got) != 0 {
		t.Errorf("nothing changed, yet %v", got)
	}
	if _, err := e.put("floating.ics", corpusFile(t, "floating.ics"), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	if n := e.countRows(`SELECT count(*) FROM a_calendar_removed WHERE href = 'floating.ics'`); n != 0 {
		t.Errorf("a new event at the name left its trace")
	}
	if got, _, _ := e.changes(t1); len(got) != 1 || got["floating.ics"] {
		t.Errorf("a new event at the name = %v", got)
	}
	coll, err := e.a.Collection(t.Context(), alex, "events")
	if err != nil {
		t.Fatal(err)
	}
	k, g, ep, seq, _ := calobj.ParseToken(coll.Token)
	for name, tok := range map[string]string{
		"future": calobj.Token(k, g, ep, seq+1), "epoch": calobj.Token(k, g, "ffffffff", seq),
		"kind": calobj.Token("reminders", g, ep, seq), "garbage": "urn:nope",
	} {
		if _, _, err := e.changes(tok); !errors.Is(err, addon.ErrSyncTokenInvalid) {
			t.Errorf("%s token = %v", name, err)
		}
	}
	e.h.SetGeneration("abcdef01")
	if _, _, err := e.changes(t1); !errors.Is(err, addon.ErrSyncTokenInvalid) {
		t.Errorf("a token from before a restore = %v", err)
	}
	e.h.SetGeneration("")
	// Traces older than 90 days go at the next write, and the floor rises
	// past them: a token from before no longer lists every deletion.
	if err := e.a.Delete(t.Context(), alex, "events", "apple-birthday.ics", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.changes(t1); err != nil {
		t.Errorf("a token before any purge = %v", err)
	}
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_removed SET gone_at = ?`,
		e.h.Clock.Add(-91*24*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.put("floating.ics", bytes.Replace(corpusFile(t, "floating.ics"), []byte("SUMMARY:"), []byte("SUMMARY:x"), 1),
		addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	if n := e.countRows(`SELECT count(*) FROM a_calendar_removed`); n != 0 {
		t.Errorf("%d old traces left", n)
	}
	if _, _, err := e.changes(t1); !errors.Is(err, addon.ErrSyncTokenInvalid) {
		t.Errorf("a token from before the floor = %v", err)
	}
	now, _ := e.a.Collection(t.Context(), alex, "events")
	if _, _, err := e.changes(now.Token); err != nil {
		t.Errorf("a token past the floor = %v", err)
	}
	// SetProps keeps a device's name and colour, without moving the token.
	before, _ := e.a.Collection(t.Context(), alex, "events")
	name, colour, order := "Perso", "#FF0000FF", 3
	if err := e.a.SetProps(t.Context(), alex, "events", addon.SyncProps{Name: &name, Colour: &colour, Order: &order}); err != nil {
		t.Fatal(err)
	}
	after, _ := e.a.Collection(t.Context(), alex, "events")
	if after.Token != before.Token || after.Name != name || after.Colour != colour || after.Order != order {
		t.Errorf("SetProps = %+v (token was %s)", after, before.Token)
	}
	assertConsistent(t, e.db, alex)
}

// A PUT keeps the links of the event it replaces; a DELETE takes them
// away, as the web does. A change in the web keeps the device's lines.
func TestSyncLinksAndWebChange(t *testing.T) {
	e := newEnv(t)
	if _, err := e.put("a.ics", corpusFile(t, "apple-weekly-alarm.ics"), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := e.db.QueryRowContext(t.Context(), `SELECT id FROM a_calendar_events WHERE href = 'a.ics'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	path := "/events/" + strconv.FormatInt(id, 10)
	e.must(alex, "PUT", path+"/links/doc", "", http.StatusNoContent, nil)
	e.tick()
	e.must(alex, "PATCH", path, `{"title":"Point d'équipe"}`, http.StatusOK, nil)
	var got []byte
	_ = e.a.Get(t.Context(), alex, "events", []string{"a.ics"}, true, func(it addon.SyncItem) error { got = it.Data; return nil })
	for _, want := range []string{"SUMMARY:Point d'équipe", "BEGIN:VALARM", "ATTENDEE", "X-APPLE-TRAVEL-ADVISORY-BEHAVIOR"} {
		if !bytes.Contains(got, []byte(want)) {
			t.Errorf("the web change lost %q:\n%s", want, got)
		}
	}
	changed := bytes.Replace(got, []byte("Point d'équipe"), []byte("Point"), 1)
	if _, err := e.put("a.ics", changed, addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	links := func() int {
		var out struct{ Links []linkJSON }
		e.must(alex, "GET", path+"/links", "", http.StatusOK, &out)
		return len(out.Links)
	}
	if links() != 1 {
		t.Errorf("a PUT lost the links")
	}
	assertConsistent(t, e.db, alex)
	if err := e.a.Delete(t.Context(), alex, "events", "a.ics", nil); err != nil {
		t.Fatal(err)
	}
	if list, err := e.h.Links().OfObject(t.Context(), alex, strconv.FormatInt(id, 10)); err != nil || len(list) != 0 {
		t.Errorf("a DELETE left links: %v %v", list, err)
	}
}

// An import keeps VALARM and the guests; the export gives the text back.
func TestImportKeepsTheText(t *testing.T) {
	e := newImportEnv(t)
	body := corpusFile(t, "apple-weekly-alarm.ics")
	if res := e.importFile(alex, "merge", string(body), http.StatusOK); res.Added != 1 {
		t.Fatalf("import = %+v", res)
	}
	out := e.export(alex)
	for _, want := range []string{"BEGIN:VALARM", "ATTENDEE", "X-APPLE-TRAVEL-ADVISORY-BEHAVIOR"} {
		if !strings.Contains(out, want) {
			t.Errorf("the export lost %q:\n%s", want, out)
		}
	}
	if res := e.importFile(alex, "merge", string(body), http.StatusOK); res.Unchanged != 1 {
		t.Errorf("the same file again = %+v", res)
	}
	assertConsistent(t, e.db, alex)
}

// The migration fills every uid and href of a 1.5.0 base; its export says
// the same events before and after.
func TestMigrationFrom150(t *testing.T) {
	db, err := sql.Open("sqlite", "file:calmig"+strconv.FormatInt(dbSeq.Add(1), 10)+
		"?mode=memory&cache=shared&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT NOT NULL);
		INSERT INTO users (id, username) VALUES (1, 'alex')`); err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 3); err != nil {
		t.Fatal(err)
	}
	ms := func(c recur.Civil) int64 { return recur.Instant(c, paris).UnixMilli() }
	at := func(d string, h int) recur.Civil { c, _ := recur.ParseCivil(d, "00:00"); c.Hour = h; return c }
	ins := `INSERT INTO a_calendar_events (id, owner_id, title, title_key, colour, all_day, start_local, end_local, tz,
		start_at, end_at, repeat, anchor_day, anchor_month, created_at, updated_at, repeat_until, uid)
		VALUES (?, 1, ?, ?, 'teal', ?, ?, ?, 'Europe/Paris', ?, ?, ?, ?, ?, 0, 0, ?, ?)`
	for _, r := range [][]any{
		{11, "Hebdo", "hebdo", 0, "2026-11-05T09:00", "2026-11-05T10:00", ms(at("2026-11-05", 9)), ms(at("2026-11-05", 10)), "weekly", 5, 11, "2026-12-31", nil},
		{12, "Jour", "jour", 1, "2026-11-20T00:00", "2026-11-20T00:00", ms(at("2026-11-20", 0)), ms(at("2026-11-21", 0)), "none", 20, 11, "", "abc@example.com"},
		{13, "Mensuel", "mensuel", 0, "2026-01-31T08:00", "2026-01-31T08:30", ms(at("2026-01-31", 8)), ms(at("2026-01-31", 8)) + 1800000, "monthly", 31, 1, "", "a b/c"},
	} {
		if _, err := db.ExecContext(ctx, ins, r...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO a_calendar_exceptions (event_id, owner_id, occurrence, cancelled,
		start_at, end_at, updated_at) VALUES (11, 1, '2026-11-12T09:00', 1, NULL, NULL, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int]string{11: "11@orrby 11@orrby.ics", 12: "abc@example.com abc@example.com.ics", 13: "a b/c orrby-13.ics"} {
		var uid, href string
		if err := db.QueryRowContext(ctx, `SELECT uid, href FROM a_calendar_events WHERE id = ?`, id).Scan(&uid, &href); err != nil {
			t.Fatal(err)
		}
		if uid+" "+href != want {
			t.Errorf("event %d: %s %s, want %s", id, uid, href, want)
		}
	}
	list, err := owned(ctx, db, byOwner, int64(alex))
	if err != nil {
		t.Fatal(err)
	}
	var old, now bytes.Buffer
	if err := writeICS(&old, list, mergeNow); err != nil {
		t.Fatal(err)
	}
	texts, err := exportTexts(ctx, db, list)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeExport(ctx, &now, texts); err != nil {
		t.Fatal(err)
	}
	a, err1 := readICS(&old, 100)
	b, err2 := readICS(&now, 100)
	if err1 != nil || err2 != nil || len(a.items) != 3 || len(b.items) != 3 {
		t.Fatalf("read back: %v %v", err1, err2)
	}
	for i := range a.items {
		x, y := a.items[i], b.items[i]
		if x.uid != y.uid || x.f != y.f || x.repeat != y.repeat || x.until != y.until || len(x.xs) != len(y.xs) {
			t.Errorf("event %s: before %+v, after %+v", x.uid, x, y)
		}
	}
	assertConsistent(t, db, alex)
}

// Query on 10 000 repeating series over a year (#68, "Coût"): the time
// and the memory are written in the log.
func TestQueryTenThousandSeries(t *testing.T) {
	if testing.Short() {
		t.Skip("10 000 series")
	}
	e := newEnv(t)
	ctx := context.Background()
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range MaxEventsPerAccount {
		start := recur.Civil{Year: 2026, Month: time.January, Day: 1 + i%28, Hour: 8 + i%10}
		d := derived{f: fields{title: "Série " + strconv.Itoa(i), colour: "teal",
			times: times{start: start, end: civilOf(naive(start).Add(time.Hour)), tz: "Europe/Paris"}},
			rule: recur.Rule{Freq: recur.Weekly, Interval: 1 + i%3, WeekStart: time.Monday}, hasRule: true}
		if err := finishRule(&d); err != nil {
			t.Fatal(err)
		}
		if _, err := writeItem(ctx, tx, e.h, defaultCal(t, tx, alex), nil, d, writeOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	began := time.Now()
	n := 0
	r := addon.SyncRange{Start: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), End: time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)}
	if err := e.a.Query(ctx, alex, "events", addon.SyncQuery{Range: &r}, false, func(addon.SyncItem) error { n++; return nil }); err != nil {
		t.Fatal(err)
	}
	took := time.Since(began)
	runtime.ReadMemStats(&m1)
	t.Logf("Query over a year of 10 000 series: %d found in %v, %.1f MiB allocated, heap %.1f -> %.1f MiB",
		n, took, float64(m1.TotalAlloc-m0.TotalAlloc)/(1<<20), float64(m0.HeapInuse)/(1<<20), float64(m1.HeapInuse)/(1<<20))
	if n != MaxEventsPerAccount {
		t.Errorf("found %d series, want all", n)
	}
	// Under the race detector the time is only logged: 1.5 s without it,
	// 33 s with it on the same runner.
	if took > 10*time.Second && !raceEnabled {
		t.Errorf("Query took %v", took)
	}
}

// TestUniqueIndexAnswersAsTheCheck: two PUTs of one UID at once meet the
// unique index instead of the check before it; the second gets the answer
// the check gives (403 uid conflict, 412 for a name just taken), never a
// 500.
func TestUniqueIndexAnswersAsTheCheck(t *testing.T) {
	e := newEnv(t)
	body := corpusFile(t, "apple-weekly-alarm.ics")
	if _, err := e.put("rendez-vous.ics", body, addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	res, err := calobj.Parse(t.Context(), body, string(addon.SyncEvents))
	if err != nil {
		t.Fatal(err)
	}
	d, err := deriveEvent(res, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ href, uid, want string }{
		{"autre.ics", d.uid, "403 caldav_uid_conflict"},
		{"rendez-vous.ics", "another", "412 caldav_precondition_failed"},
	} {
		d.uid = c.uid
		tx, err := e.db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = writeItem(t.Context(), tx, e.h, defaultCal(t, tx, alex), nil, d, writeOpts{href: c.href, text: body})
		_ = tx.Rollback()
		if got := syncCode(syncError(err)); !strings.HasPrefix(got, c.want) {
			t.Errorf("%s = %s, want %s", c.href, got, c.want)
		}
	}
}
