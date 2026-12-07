package reminders

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addon/dataport"
)

func newImportEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	dir := t.TempDir()
	e.h.Spooler = func() (*os.File, error) { return os.CreateTemp(dir, "spool-*") }
	return e
}

func (e *env) exportICS(who addon.UserID) string {
	e.t.Helper()
	rec := e.do(who, http.MethodGet, "/export", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/calendar; charset=utf-8" ||
		rec.Header().Get("Content-Disposition") != `attachment; filename="orrby-reminders-2026-11-17.ics"` {
		e.t.Fatalf("GET /export = %d %v", rec.Code, rec.Header())
	}
	return rec.Body.String()
}

func (e *env) importICS(who addon.UserID, mode, body string) dataport.Result {
	e.t.Helper()
	var out dataport.Result
	e.must(who, http.MethodPost, "/import/"+mode, body, http.StatusOK, &out)
	return out
}

func (e *env) owned(who addon.UserID) int {
	return e.countRows(`SELECT count(*) FROM a_reminders_reminders WHERE owner_id = ?`, int64(who))
}

// seedICS gives alex a repeating reminder, a done one linked to a file, and
// one without a date.
func (e *env) seedICS() {
	e.create(alex, `{"title":"Sortir les poubelles","note":"bac jaune, bac vert; mardi","due":`+due("2026-11-24", "20:00")+`,"repeat":"weekly"}`)
	done := e.create(alex, `{"title":"Rendre le dossier","due":`+due("2026-11-20", "17:00")+`}`)
	e.tick()
	e.must(alex, http.MethodPatch, "/reminders/"+done.ID, `{"done":true}`, http.StatusOK, nil)
	e.must(alex, http.MethodPut, "/reminders/"+done.ID+"/links/doc", "", http.StatusNoContent, nil)
	e.create(alex, `{"title":"Acheter du pain"}`)
}

// TestRemindersICSRoundTrip: the export imported again changes nothing and
// doubles nothing; a change in the file is an update.
func TestRemindersICSRoundTrip(t *testing.T) {
	e := newImportEnv(t)
	empty := e.exportICS(alex)
	if strings.Contains(empty, "VTODO") || !strings.HasSuffix(empty, "END:VCALENDAR\r\n") {
		t.Errorf("empty export:\n%s", empty)
	}
	e.seedICS()
	body := e.exportICS(alex)
	for _, want := range []string{"BEGIN:VTODO", "SUMMARY:Sortir les poubelles", "DESCRIPTION:bac jaune\\, bac vert\\; mardi",
		"DTSTART;TZID=Europe/Paris:20261124T200000", "RRULE:FREQ=WEEKLY", "DUE;TZID=Europe/Paris:20261124T200000",
		"STATUS:COMPLETED", "COMPLETED:20261117T090001Z", "STATUS:NEEDS-ACTION", "BEGIN:VTIMEZONE\r\nTZID:Europe/Paris"} {
		if !strings.Contains(body, want) {
			t.Errorf("export misses %q in\n%s", want, body)
		}
	}
	res := e.importICS(alex, "merge", body)
	if res.Added != 0 || res.Updated != 0 || res.Unchanged != 3 || len(res.Simplified) != 0 {
		t.Errorf("merge of the export = %+v", res)
	}
	if n := e.owned(alex); n != 3 {
		t.Errorf("%d reminders, want 3", n)
	}
	res = e.importICS(alex, "merge", strings.Replace(body, "SUMMARY:Acheter du pain", "SUMMARY:Acheter du pain complet", 1))
	if res.Updated != 1 || res.Unchanged != 2 || res.Added != 0 {
		t.Errorf("merge of a change = %+v", res)
	}

	// Another account: its own export is empty, an administrator's too;
	// importing alex's file adds copies to camille only.
	for _, who := range []addon.UserID{camille, leo} {
		if strings.Contains(e.exportICS(who), "VTODO") {
			t.Errorf("%d exports someone else's reminders", who)
		}
	}
	if res := e.importICS(camille, "merge", body); res.Added != 3 {
		t.Errorf("camille's import = %+v", res)
	}
	if res := e.importICS(camille, "merge", body); res.Unchanged != 3 || res.Added != 0 {
		t.Errorf("camille's second import = %+v", res)
	}
	if e.owned(alex) != 3 || e.owned(camille) != 3 {
		t.Errorf("alex %d camille %d", e.owned(alex), e.owned(camille))
	}
}

func TestRemindersImportReplaceAndRefusals(t *testing.T) {
	e := newImportEnv(t)
	e.seedICS()
	e.create(camille, `{"title":"À Camille"}`)
	file := "BEGIN:VCALENDAR\r\nBEGIN:VTODO\r\nUID:x1\r\nSUMMARY:Seul\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
	if res := e.importICS(alex, "replace", file); res.Added != 1 {
		t.Errorf("replace = %+v", res)
	}
	if e.owned(alex) != 1 || e.owned(camille) != 1 {
		t.Errorf("alex %d camille %d", e.owned(alex), e.owned(camille))
	}
	if ids, _ := e.h.Links().OfNode(t.Context(), alex, "doc"); len(ids) != 0 {
		t.Errorf("links left after replace: %v", ids)
	}

	rec := e.do(alex, http.MethodPost, "/import/merge", strings.Repeat("a", maxImport+1))
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), `"import_too_large"`) {
		t.Errorf("too large = %d %s", rec.Code, rec.Body)
	}
	if rec := e.do(alex, http.MethodPost, "/import/merge", "PK\x03\x04"); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), `"import_invalid"`) {
		t.Errorf("not ical = %d %s", rec.Code, rec.Body)
	}
	end, _ := e.a.imports.Begin(alex)
	if rec := e.do(alex, http.MethodPost, "/import/merge", file); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), `"import_running"`) {
		t.Errorf("a second import = %d %s", rec.Code, rec.Body)
	}
	end()

	// Over the ceiling: 422 with the figures, nothing written.
	e.seed(alex, MaxRemindersPerAccount-1, 0)
	two := "BEGIN:VCALENDAR\r\nBEGIN:VTODO\r\nUID:y1\r\nSUMMARY:a\r\nEND:VTODO\r\nBEGIN:VTODO\r\nUID:y2\r\nSUMMARY:b\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
	rec = e.do(alex, http.MethodPost, "/import/merge", two)
	var out struct {
		Error struct {
			Code     string `json:"code"`
			Unit     string `json:"unit"`
			Existing int64  `json:"existing"`
			Adding   int64  `json:"adding"`
			Limit    int64  `json:"limit"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusUnprocessableEntity || out.Error.Code != "import_over_limit" ||
		out.Error.Unit != dataport.UnitReminders || out.Error.Existing != int64(MaxRemindersPerAccount) || out.Error.Adding != 2 ||
		out.Error.Limit != MaxRemindersPerAccount {
		t.Errorf("over the ceiling = %d %s", rec.Code, rec.Body)
	}
	if n := e.owned(alex); n != MaxRemindersPerAccount {
		t.Errorf("%d reminders after a refused import", n)
	}
}

// TestRemindersFromOtherApps reads the to-dos of Apple and Thunderbird
// through the path of a PUT: what Orrby does not show (a priority,
// sub-tasks, a list) is kept in the text, no longer listed as lost (#68).
func TestRemindersFromOtherApps(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	read := func(name string) []*incoming {
		b, err := fs.ReadFile(os.DirFS("../../addon/ical/testdata"), name)
		if err != nil {
			t.Fatal(err)
		}
		var out []*incoming
		err = calobj.Split(t.Context(), bytes.NewReader(b), kind, func(r *calobj.Resource) error {
			out = append(out, readOne(t, string(r.Encode()), now, time.UTC))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	apple := read("apple.ics")
	if len(apple) != 1 {
		t.Fatalf("apple: %d", len(apple))
	}
	bread := apple[0]
	if bread.title != "Acheter du pain" || bread.due == nil || !bread.dateOnly || bread.due.String() != "2026-12-05T00:00" ||
		bread.tz != "Europe/Paris" || len(bread.lost) != 0 || !slices.Contains(bread.shape.Kept, "priority") || bread.doneAt.Valid {
		t.Errorf("bread %+v", bread)
	}
	tb := read("thunderbird.ics")
	if len(tb) != 2 {
		t.Fatalf("thunderbird: %d", len(tb))
	}
	done, bins := tb[0], tb[1]
	if !done.doneAt.Valid || done.doneAt.Int64 != time.Date(2026, 12, 2, 9, 59, 0, 0, time.UTC).UnixMilli() ||
		done.due.String() != "2026-12-03T17:00" || len(done.lost) != 0 {
		t.Errorf("done %+v", done)
	}
	if bins.repeat != Weekly || len(bins.lost) != 0 || !slices.Contains(bins.shape.Kept, "subtasks") {
		t.Errorf("bins %+v", bins)
	}
}

// TestImportReadsTheCalendarZone: a file that names its zone in
// X-WR-TIMEZONE, as Google writes it, has its floating due times read
// there, as the import of 1.5.0 read them.
func TestImportReadsTheCalendarZone(t *testing.T) {
	e := newImportEnv(t)
	file := "BEGIN:VCALENDAR\r\nPRODID:-//Google Inc//Google Calendar 70.9054//EN\r\nVERSION:2.0\r\n" +
		"X-WR-CALNAME:Alex\r\nX-WR-TIMEZONE:America/New_York\r\nBEGIN:VTODO\r\nUID:todo-1@google.com\r\n" +
		"DTSTAMP:20261201T000000Z\r\nSUMMARY:Appeler\r\nDUE:20261210T090000\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
	if res := e.importICS(alex, "merge", file); res.Added != 1 {
		t.Fatalf("import = %+v", res)
	}
	var tz, due string
	if err := e.db.QueryRowContext(t.Context(), `SELECT tz, due_local FROM a_reminders_reminders
		WHERE owner_id = ? AND title = 'Appeler'`, int64(alex)).Scan(&tz, &due); err != nil {
		t.Fatal(err)
	}
	if tz != "America/New_York" || due != "2026-12-10T09:00" {
		t.Errorf("tz %q due %q, want America/New_York 2026-12-10T09:00", tz, due)
	}
	assertConsistent(t, e.db, alex)
}

// TestImportWithoutUID: a to-do written without a UID is imported, not
// skipped, under a UID drawn for it; the same file imported again is
// already there, and so is a reminder made in Orrby with the same title
// and note (the match of 1.5.0). Occurrences without their to-do are
// skipped as a PUT refuses them.
func TestImportWithoutUID(t *testing.T) {
	e := newImportEnv(t)
	file := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VTODO\r\nSUMMARY:Sans identifiant\r\nDESCRIPTION:une note\r\n" +
		"END:VTODO\r\nEND:VCALENDAR\r\n"
	if res := e.importICS(alex, "merge", file); res.Added != 1 || len(res.Skipped) != 0 {
		t.Fatalf("first import = %+v", res)
	}
	if res := e.importICS(alex, "merge", file); res.Added != 0 || res.Unchanged != 1 || len(res.Skipped) != 0 {
		t.Errorf("second import = %+v, want already there", res)
	}
	e.create(alex, `{"title":"Fait ici"}`)
	same := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VTODO\r\nSUMMARY:Fait ici\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
	if res := e.importICS(alex, "merge", same); res.Added != 0 || res.Unchanged != 1 {
		t.Errorf("import of a reminder made in Orrby = %+v, want already there", res)
	}
	orphan := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VTODO\r\nUID:only-one@example.com\r\n" +
		"RECURRENCE-ID:20261210T090000Z\r\nSUMMARY:Seule\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
	if res := e.importICS(alex, "merge", orphan); res.Added != 0 || len(res.Skipped) != 1 {
		t.Errorf("import of occurrences without their to-do = %+v, want skipped", res)
	}
	if n := e.owned(alex); n != 2 {
		t.Errorf("%d reminders, want 2", n)
	}
	assertConsistent(t, e.db, alex)
}

// TestImportSkipsOutOfRange: a to-do due before 1900 is skipped with the
// reason dataport.OutOfRange, which the import summary says in words.
func TestImportSkipsOutOfRange(t *testing.T) {
	e := newImportEnv(t)
	file := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VTODO\r\nUID:old-1@example.com\r\nSUMMARY:Ancien\r\n" +
		"DUE;VALUE=DATE:18991231\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
	res := e.importICS(alex, "merge", file)
	if res.Added != 0 || len(res.Skipped) != 1 || res.Skipped[0].Reason != dataport.OutOfRange {
		t.Errorf("import = %+v, want skipped %s", res, dataport.OutOfRange)
	}
}
