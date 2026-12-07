package calendar

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon/dataport"
	"github.com/quelquun667/orrby/internal/addon/recur"
)

// An event without a zone, in a file without X-WR-TIMEZONE, is read in the
// zone the browser sends (?tz=); without it, in UTC.
func TestFloatingEventInBrowserZone(t *testing.T) {
	floating := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:float\r\nSUMMARY:Marché\r\n" +
		"DTSTART:20261210T090000\r\nDTEND:20261210T100000\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	e := newImportEnv(t)
	if res := e.importFile(alex, "merge?tz=Europe/Paris", floating, http.StatusOK); res.Added != 1 {
		t.Fatalf("import = %+v", res)
	}
	// Adapted (#68): the export gives the text back as written; the
	// event reads 9:00 in Paris.
	if out := e.export(alex); !strings.Contains(out, "DTSTART:20261210T090000") {
		t.Errorf("the text is not given back:\n%s", out)
	}
	if n := e.countRows(`SELECT count(*) FROM a_calendar_events WHERE tz = 'Europe/Paris'
		AND start_local = '2026-12-10T09:00'`); n != 1 {
		t.Errorf("not 9:00 in Paris: %d", n)
	}
	e = newImportEnv(t)
	e.importFile(alex, "merge?tz=Mars/Base", floating, http.StatusOK)
	if out := e.export(alex); strings.Contains(out, "TZID=Europe/Paris") || !strings.Contains(out, "20261210T090000") {
		t.Errorf("an unknown zone is not UTC:\n%s", out)
	}
}

// A monthly series on the 29th to the 31st that skips the short months
// (Google's "Loyer", Apple's "Bibliothèque") is kept monthly and listed as
// simplified; Orrby's own, written with the last-day parts, is not.
func TestMonthlyOn31Simplified(t *testing.T) {
	rent := "BEGIN:VCALENDAR\r\nPRODID:-//Google Inc//Google Calendar 70.9054//EN\r\nVERSION:2.0\r\n" +
		"X-WR-TIMEZONE:Europe/Paris\r\nBEGIN:VEVENT\r\nDTSTART;TZID=Europe/Paris:20270131T090000\r\n" +
		"DTEND;TZID=Europe/Paris:20270131T093000\r\nRRULE:FREQ=MONTHLY;BYMONTHDAY=31\r\n" +
		"UID:loyer123@google.com\r\nSUMMARY:Loyer\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	file, err := readICS(strings.NewReader(rent), 100)
	if err != nil {
		t.Fatal(err)
	}
	if in := byTitle(t, file, "Loyer"); in.repeat != recur.Monthly || !slices.Equal(in.lost, []string{dataport.LostRepeat}) {
		t.Errorf("rent: repeat %q lost %v", in.repeat, in.lost)
	}
	if lib := byTitle(t, readFixture(t, "apple.ics"), "Bibliothèque"); lib.repeat != recur.Monthly ||
		!slices.Contains(lib.lost, dataport.LostRepeat) {
		t.Errorf("library: repeat %q lost %v", lib.repeat, lib.lost)
	}
	own := strings.Replace(rent, "BYMONTHDAY=31", "BYMONTHDAY=-1", 1)
	file, _ = readICS(strings.NewReader(own), 100)
	if in := byTitle(t, file, "Loyer"); in.repeat != recur.Monthly || len(in.lost) != 0 {
		t.Errorf("Orrby's own: repeat %q lost %v", in.repeat, in.lost)
	}
}

// An update that makes the text longer counts against the bytes of the
// account (422, nothing written) and asks the disk for its room.
func TestImportUpdateThatGrows(t *testing.T) {
	e := newImportEnv(t)
	e.newEvent(alex, `{"title":"Relire","description":"court","start":{"date":"2026-12-01","time":"09:00"},"end":{"date":"2026-12-01","time":"10:00"},"tz":"UTC"}`)
	body := e.export(alex)
	longer := strings.Replace(body, "DESCRIPTION:court", "DESCRIPTION:"+strings.Repeat("x", 300), 1)
	if longer == body {
		t.Fatalf("no description in\n%s", body)
	}

	room := int64(100)
	e.h.FreeRoom = &room
	if rec := e.do(alex, http.MethodPost, "/import/merge", longer); rec.Code != http.StatusInsufficientStorage {
		t.Errorf("a longer description on a full disk = %d %s", rec.Code, rec.Body)
	}
	e.h.FreeRoom = nil

	other := e.newEvent(alex, `{"title":"Autre","start":{"date":"2026-12-02","time":"09:00"},"end":{"date":"2026-12-02","time":"10:00"},"tz":"UTC"}`)
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_events SET text_bytes = ? WHERE id = ?`, MaxBytesPerAccount-100, other); err != nil {
		t.Fatal(err)
	}
	rec := e.do(alex, http.MethodPost, "/import/merge", longer)
	var out struct {
		Error struct {
			Code string `json:"code"`
			Unit string `json:"unit"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusUnprocessableEntity || out.Error.Code != "import_over_limit" || out.Error.Unit != dataport.UnitBytes {
		t.Errorf("a longer description over the bytes = %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(e.export(alex), "DESCRIPTION:court") {
		t.Error("the refused update was written")
	}
}

// An UNTIL past the years Orrby takes on a rule that also skips short
// months loses the repeat once, not twice.
func TestRepeatLostOnceWhenCumulated(t *testing.T) {
	data := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:rent\r\nSUMMARY:Rent\r\n" +
		"DTSTART:20270131T090000Z\r\nRRULE:FREQ=MONTHLY;BYMONTHDAY=31;UNTIL=99991231T235959Z\r\n" +
		"END:VEVENT\r\nEND:VCALENDAR\r\n"
	file, err := readICS(strings.NewReader(data), 100)
	if err != nil {
		t.Fatal(err)
	}
	if in := byTitle(t, file, "Rent"); !slices.Equal(in.lost, []string{dataport.LostRepeat}) {
		t.Errorf("lost %v, want [repeat] once", in.lost)
	}
}
