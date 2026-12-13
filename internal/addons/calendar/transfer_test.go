package calendar

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/dataport"
)

// newImportEnv is newEnv with a spool, as the core gives one.
func newImportEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	dir := t.TempDir()
	e.h.Spooler = func() (*os.File, error) { return os.CreateTemp(dir, "spool-*") }
	return e
}

// newEvent adds an event as who and returns its id.
func (e *env) newEvent(who addon.UserID, body string) string {
	e.t.Helper()
	var out eventJSON
	e.must(who, http.MethodPost, "/events", body, http.StatusCreated, &out)
	return out.ID
}

func (e *env) export(who addon.UserID) string {
	e.t.Helper()
	rec := e.do(who, http.MethodGet, "/export", "")
	if rec.Code != http.StatusOK {
		e.t.Fatalf("GET /export = %d %s", rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func (e *env) importFile(who addon.UserID, mode, body string, want int) dataport.Result {
	e.t.Helper()
	var out dataport.Result
	if want != http.StatusOK {
		rec := e.do(who, http.MethodPost, "/import/"+mode, body)
		if rec.Code != want {
			e.t.Fatalf("POST /import/%s = %d %s, want %d", mode, rec.Code, rec.Body, want)
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	e.must(who, http.MethodPost, "/import/"+mode, body, http.StatusOK, &out)
	return out
}

func (e *env) events(who addon.UserID) int {
	return e.countRows(`SELECT count(*) FROM a_calendar_events WHERE owner_id = ?`, int64(who))
}

// seed gives alex a weekly series with one occurrence moved and one
// deleted, linked to a file, and an event over whole days.
func (e *env) seed() (series, days string) {
	series = e.newEvent(alex, `{"title":"Point d'équipe","place":"Salle 2","description":"Ordre du jour, budget; planning",
		"start":{"date":"2026-11-19","time":"09:00"},"end":{"date":"2026-11-19","time":"10:00"},"tz":"Europe/Paris",
		"repeat":"weekly","until":"2026-12-31","colour":"amber"}`)
	e.must(alex, http.MethodPatch, "/events/"+series+"?occurrence=2026-11-26T09:00",
		`{"title":"Point décalé","start":{"date":"2026-11-26","time":"14:00"},"end":{"date":"2026-11-26","time":"15:00"}}`,
		http.StatusOK, nil)
	e.must(alex, http.MethodDelete, "/events/"+series+"?occurrence=2026-12-03T09:00", "", http.StatusNoContent, nil)
	e.must(alex, http.MethodPut, "/events/"+series+"/links/doc", "", http.StatusNoContent, nil)
	days = e.newEvent(alex, `{"title":"Marché","allDay":true,"start":{"date":"2026-12-24","time":"00:00"},
		"end":{"date":"2026-12-25","time":"00:00"},"tz":"Europe/Paris"}`)
	return series, days
}

func TestExportEmpty(t *testing.T) {
	e := newImportEnv(t)
	rec := e.do(alex, http.MethodGet, "/export", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/calendar; charset=utf-8" ||
		rec.Header().Get("Content-Disposition") != `attachment; filename="orrby-calendar-2026-11-17.ics"` {
		t.Fatalf("GET /export = %d %v", rec.Code, rec.Header())
	}
	body := rec.Body.String()
	if !strings.HasPrefix(body, "BEGIN:VCALENDAR\r\n") || !strings.HasSuffix(body, "END:VCALENDAR\r\n") ||
		strings.Contains(body, "VEVENT") {
		t.Errorf("empty export:\n%s", body)
	}
	// An empty file imports as nothing.
	if res := e.importFile(alex, "merge", body, http.StatusOK); res.Added+res.Updated+res.Unchanged != 0 {
		t.Errorf("imported %+v", res)
	}
}

// TestExportImportMerge: the export imported again changes nothing and
// doubles nothing; an event changed in the file is updated.
func TestExportImportMerge(t *testing.T) {
	e := newImportEnv(t)
	series, _ := e.seed()
	body := e.export(alex)
	for _, want := range []string{"UID:" + series + "@orrby", "EXDATE;TZID=Europe/Paris:20261203T090000",
		"RECURRENCE-ID;TZID=Europe/Paris:20261126T090000", "SUMMARY:Point décalé", "COLOR:orange",
		"DTSTART;VALUE=DATE:20261224", "DTEND;VALUE=DATE:20261226"} {
		if !strings.Contains(body, want) {
			t.Errorf("export misses %q", want)
		}
	}
	res := e.importFile(alex, "merge", body, http.StatusOK)
	if res.Added != 0 || res.Updated != 0 || res.Unchanged != 2 || len(res.Skipped) != 0 || len(res.Simplified) != 0 {
		t.Errorf("merge of the export = %+v", res)
	}
	if n := e.events(alex); n != 2 {
		t.Errorf("%d events after the merge, want 2", n)
	}
	if n := e.countRows(`SELECT count(*) FROM a_calendar_exceptions WHERE owner_id = ?`, int64(alex)); n != 2 {
		t.Errorf("%d exceptions, want 2", n)
	}
	if again := e.export(alex); stripStamps(again) != stripStamps(body) {
		t.Errorf("the export changed after the merge:\n%s\nvs\n%s", again, body)
	}

	changed := strings.Replace(body, "SUMMARY:Marché", "SUMMARY:Marché couvert", 1)
	res = e.importFile(alex, "merge", changed, http.StatusOK)
	if res.Added != 0 || res.Updated != 1 || res.Unchanged != 1 {
		t.Errorf("merge of a changed event = %+v", res)
	}
	if n := e.countRows(`SELECT count(*) FROM a_calendar_events WHERE owner_id = ? AND title = 'Marché couvert'`, int64(alex)); n != 1 {
		t.Errorf("the title was not updated")
	}
	if n := e.events(alex); n != 2 {
		t.Errorf("%d events after the update, want 2", n)
	}
}

// stripStamps drops the lines that tell when a file was written.
func stripStamps(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\r\n") {
		if !strings.HasPrefix(l, "DTSTAMP:") && !strings.HasPrefix(l, "LAST-MODIFIED:") {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// TestImportReplace: replace deletes the person's events and their links,
// then imports; the others' events stay.
func TestImportReplace(t *testing.T) {
	e := newImportEnv(t)
	series, _ := e.seed()
	e.newEvent(camille, `{"title":"À Camille","start":{"date":"2026-12-01","time":"09:00"},
		"end":{"date":"2026-12-01","time":"10:00"},"tz":"Europe/Paris"}`)
	file := "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:new-1@example.com\r\nSUMMARY:Seul\r\nDTSTART:20261210T090000Z\r\n" +
		"END:VEVENT\r\nEND:VCALENDAR\r\n"
	res := e.importFile(alex, "replace", file, http.StatusOK)
	if res.Added != 1 || res.Updated != 0 || res.Unchanged != 0 {
		t.Errorf("replace = %+v", res)
	}
	if n := e.events(alex); n != 1 {
		t.Errorf("%d events after replace, want 1", n)
	}
	if n := e.countRows(`SELECT count(*) FROM a_calendar_exceptions WHERE owner_id = ?`, int64(alex)); n != 0 {
		t.Errorf("%d exceptions left", n)
	}
	if nodes, _ := e.h.Links().OfObject(t.Context(), alex, series); len(nodes) != 0 {
		t.Errorf("the links of a replaced event stay: %+v", nodes)
	}
	if n := e.events(camille); n != 1 {
		t.Errorf("camille has %d events, want 1", n)
	}
	// A failure of the links leaves everything as it was.
	e.h.UnlinkErr = os.ErrPermission
	if rec := e.do(alex, http.MethodPost, "/import/replace", "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n"); rec.Code != http.StatusInternalServerError {
		t.Errorf("replace with a failing unlink = %d", rec.Code)
	}
	if n := e.events(alex); n != 1 {
		t.Errorf("%d events after a failed replace, want 1", n)
	}
}

// TestImportCeilings: past the ceilings of the account, 422 and nothing is
// written; at the ceiling exactly, the import goes through.
func TestImportCeilings(t *testing.T) {
	e := newImportEnv(t)
	if _, err := e.db.ExecContext(t.Context(), `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO a_calendar_events (id, owner_id, title, title_key, start_local, end_local, tz, start_at, end_at,
			created_at, updated_at, calendar_id) SELECT i, 1, 't', 't', '2026-01-01T00:00', '2026-01-01T00:00', 'UTC', 0, 0, 0, 0, ?
			FROM n`, MaxEventsPerAccount-1, defaultCal(t, e.db, 1).id); err != nil {
		t.Fatal(err)
	}
	two := "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:a\r\nSUMMARY:a\r\nDTSTART:20261210\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nUID:b\r\nSUMMARY:b\r\nDTSTART:20261210\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	rec := e.do(alex, http.MethodPost, "/import/merge", two)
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
		out.Error.Unit != dataport.UnitEvents || out.Error.Existing != int64(MaxEventsPerAccount-1) || out.Error.Adding != 2 ||
		out.Error.Limit != MaxEventsPerAccount {
		t.Fatalf("over the count = %d %s", rec.Code, rec.Body)
	}
	if n := e.events(alex); n != MaxEventsPerAccount-1 {
		t.Errorf("%d events after a refused import", n)
	}
	one := strings.Replace(two, "BEGIN:VEVENT\r\nUID:b\r\nSUMMARY:b\r\nDTSTART:20261210\r\nEND:VEVENT\r\n", "", 1)
	if res := e.importFile(alex, "merge", one, http.StatusOK); res.Added != 1 {
		t.Errorf("at the ceiling = %+v", res)
	}

	// The text.
	e = newImportEnv(t)
	e.newEvent(alex, `{"title":"x","start":{"date":"2026-12-01","time":"09:00"},"end":{"date":"2026-12-01","time":"10:00"},"tz":"UTC"}`)
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_events SET text_bytes = ?`, MaxBytesPerAccount); err != nil {
		t.Fatal(err)
	}
	rec = e.do(alex, http.MethodPost, "/import/merge", one)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"unit":"bytes"`) {
		t.Errorf("over the text = %d %s", rec.Code, rec.Body)
	}
	if n := e.events(alex); n != 1 {
		t.Errorf("%d events after a refused import", n)
	}
}

func TestImportRefusals(t *testing.T) {
	e := newImportEnv(t)
	rec := e.do(alex, http.MethodPost, "/import/merge", strings.Repeat("a", maxImport+1))
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), `"import_too_large"`) {
		t.Errorf("too large = %d %s", rec.Code, rec.Body)
	}
	for _, body := range []string{"hello", "PK\x03\x04\x14\x00\x08\x00", "", "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\n"} {
		rec := e.do(alex, http.MethodPost, "/import/merge", body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"import_invalid"`) {
			t.Errorf("%q = %d %s", body, rec.Code, rec.Body)
		}
	}
	if n := e.events(alex); n != 0 {
		t.Errorf("%d events written", n)
	}
	// One import at a time for a person; another person goes on.
	end, ok := e.a.imports.Begin(alex)
	if !ok {
		t.Fatal("Begin")
	}
	empty := "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n"
	rec = e.do(alex, http.MethodPost, "/import/replace", empty)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"import_running"`) {
		t.Errorf("a second import = %d %s", rec.Code, rec.Body)
	}
	e.importFile(camille, "merge", empty, http.StatusOK)
	end()
	e.importFile(alex, "merge", empty, http.StatusOK)
}

// TestExportImportOtherAccount: each exports only their own events, an
// administrator included; importing someone else's file adds copies to the
// importer only.
func TestExportImportOtherAccount(t *testing.T) {
	e := newImportEnv(t)
	e.seed()
	e.newEvent(camille, `{"title":"À Camille","start":{"date":"2026-12-01","time":"09:00"},
		"end":{"date":"2026-12-01","time":"10:00"},"tz":"Europe/Paris"}`)
	alexFile := e.export(alex)
	for who, mine := range map[addon.UserID]string{camille: "À Camille", leo: ""} {
		body := e.export(who)
		if strings.Contains(body, "Point d'équipe") || strings.Contains(body, "Marché") ||
			mine != "" && !strings.Contains(body, mine) {
			t.Errorf("export of %d:\n%s", who, body)
		}
	}
	if res := e.importFile(camille, "merge", alexFile, http.StatusOK); res.Added != 2 || res.Unchanged != 0 {
		t.Errorf("camille's import = %+v", res)
	}
	if res := e.importFile(camille, "merge", alexFile, http.StatusOK); res.Added != 0 || res.Unchanged != 2 {
		t.Errorf("camille's second import = %+v", res)
	}
	if e.events(alex) != 2 || e.events(camille) != 3 {
		t.Errorf("alex %d, camille %d events", e.events(alex), e.events(camille))
	}
	if !strings.Contains(e.export(camille), "SUMMARY:Point décalé") {
		t.Error("the moved occurrence did not come with the copy")
	}
}

// TestImportReadsTheCalendarZone: a file written as Google writes it
// names its zone in X-WR-TIMEZONE; its UTC, floating and whole-day times
// are read there, as the import of 1.5.0 read them, not in the zone of
// the collection.
func TestImportReadsTheCalendarZone(t *testing.T) {
	e := newImportEnv(t)
	file := "BEGIN:VCALENDAR\r\nPRODID:-//Google Inc//Google Calendar 70.9054//EN\r\nVERSION:2.0\r\n" +
		"CALSCALE:GREGORIAN\r\nMETHOD:PUBLISH\r\nX-WR-CALNAME:Alex\r\nX-WR-TIMEZONE:America/New_York\r\n" +
		"BEGIN:VEVENT\r\nDTSTART:20261210T150000Z\r\nDTEND:20261210T160000Z\r\nDTSTAMP:20261201T000000Z\r\n" +
		"UID:utc-1@google.com\r\nSUMMARY:En UTC\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nDTSTART:20261211T090000\r\nDTEND:20261211T100000\r\nDTSTAMP:20261201T000000Z\r\n" +
		"UID:floating-1@google.com\r\nSUMMARY:Flottant\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nDTSTART;VALUE=DATE:20261212\r\nDTEND;VALUE=DATE:20261213\r\nDTSTAMP:20261201T000000Z\r\n" +
		"UID:day-1@google.com\r\nSUMMARY:Journée\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	if res := e.importFile(alex, "merge", file, http.StatusOK); res.Added != 3 {
		t.Fatalf("import = %+v", res)
	}
	for title, want := range map[string]string{"En UTC": "2026-12-10T10:00", "Flottant": "2026-12-11T09:00",
		"Journée": "2026-12-12T00:00"} {
		var tz, start string
		if err := e.db.QueryRowContext(t.Context(), `SELECT tz, start_local FROM a_calendar_events
			WHERE owner_id = ? AND title = ?`, int64(alex), title).Scan(&tz, &start); err != nil {
			t.Fatal(err)
		}
		if tz != "America/New_York" || start != want {
			t.Errorf("%s: tz %q start %q, want America/New_York %s", title, tz, start, want)
		}
	}
	assertConsistent(t, e.db, alex)
}

// TestImportWithoutUID: an event written without a UID is imported, not
// skipped, under a UID drawn for it; the same file imported again is
// already there, and so is an event made in Orrby with the same title,
// times and zone (the match of 1.5.0).
func TestImportWithoutUID(t *testing.T) {
	e := newImportEnv(t)
	file := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nSUMMARY:Sans identifiant\r\n" +
		"DTSTART;TZID=Europe/Paris:20261210T090000\r\nDTEND;TZID=Europe/Paris:20261210T100000\r\n" +
		"END:VEVENT\r\nEND:VCALENDAR\r\n"
	if res := e.importFile(alex, "merge", file, http.StatusOK); res.Added != 1 || len(res.Skipped) != 0 {
		t.Fatalf("first import = %+v", res)
	}
	if res := e.importFile(alex, "merge", file, http.StatusOK); res.Added != 0 || res.Unchanged != 1 || len(res.Skipped) != 0 {
		t.Errorf("second import = %+v, want already there", res)
	}
	e.newEvent(alex, `{"title":"Fait ici","start":{"date":"2026-12-11","time":"09:00"},
		"end":{"date":"2026-12-11","time":"10:00"},"tz":"Europe/Paris"}`)
	same := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nSUMMARY:Fait ici\r\n" +
		"DTSTART;TZID=Europe/Paris:20261211T090000\r\nDTEND;TZID=Europe/Paris:20261211T100000\r\n" +
		"END:VEVENT\r\nEND:VCALENDAR\r\n"
	if res := e.importFile(alex, "merge", same, http.StatusOK); res.Added != 0 || res.Unchanged != 1 {
		t.Errorf("import of an event made in Orrby = %+v, want already there", res)
	}
	if n := e.events(alex); n != 2 {
		t.Errorf("%d events, want 2", n)
	}
	assertConsistent(t, e.db, alex)
}

// TestImportSkipsOutOfRange: an event dated before 1900 is skipped with
// the reason dataport.OutOfRange, which the import summary says in words.
func TestImportSkipsOutOfRange(t *testing.T) {
	e := newImportEnv(t)
	file := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:old-1@example.com\r\nSUMMARY:Ancien\r\n" +
		"DTSTART;VALUE=DATE:18991231\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	res := e.importFile(alex, "merge", file, http.StatusOK)
	if res.Added != 0 || len(res.Skipped) != 1 || res.Skipped[0].Reason != dataport.OutOfRange {
		t.Errorf("import = %+v, want skipped %s", res, dataport.OutOfRange)
	}
}
