package reminders

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon/dataport"
)

// todo is a file of one VTODO made of lines.
func todo(lines ...string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VTODO\r\n" + strings.Join(lines, "\r\n") + "\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
}

func readOne(t *testing.T, body string, now time.Time, fallback *time.Location) *incoming {
	t.Helper()
	f, err := readICS(strings.NewReader(body), 100, now, fallback)
	if err != nil || len(f.items) != 1 {
		t.Fatalf("read: %v, %+v", err, f)
	}
	return f.items[0]
}

// A due date without a time, in a file without X-WR-TIMEZONE (Apple's
// to-dos), is 9:00 in the zone the browser sends (?tz=), else in UTC; a
// zone no one knows is ignored.
func TestDateOnlyDueInBrowserZone(t *testing.T) {
	b, err := fs.ReadFile(os.DirFS("../../addon/ical/testdata"), "apple.ics")
	if err != nil {
		t.Fatal(err)
	}
	apple := strings.Replace(string(b), "X-WR-TIMEZONE:Europe/Paris\r\n", "", 1)
	if apple == string(b) {
		t.Fatal("apple.ics has no X-WR-TIMEZONE to remove")
	}
	paris, _ := time.LoadLocation("Europe/Paris")
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	f, err := readICS(strings.NewReader(apple), 100, now, paris)
	if err != nil || len(f.items) != 1 {
		t.Fatalf("read: %v", err)
	}
	if bread := f.items[0]; bread.due.String() != "2026-12-05T09:00" || bread.tz != "Europe/Paris" {
		t.Errorf("bread in Paris: %s %s", bread.due, bread.tz)
	}
	f, _ = readICS(strings.NewReader(apple), 100, now, time.UTC)
	if bread := f.items[0]; bread.due.String() != "2026-12-05T09:00" || bread.tz != "UTC" {
		t.Errorf("bread without a zone: %s %s", bread.due, bread.tz)
	}

	e := newImportEnv(t)
	if res := e.importICS(alex, "merge?tz=Europe/Paris", apple); res.Added != 1 {
		t.Fatalf("import = %+v", res)
	}
	if out := e.exportICS(alex); !strings.Contains(out, "DUE;TZID=Europe/Paris:20261205T090000") {
		t.Errorf("not 9:00 in Paris:\n%s", out)
	}
	for _, q := range []string{"", "?tz=Mars/Base", "?tz=Local", "?tz=../../etc/passwd"} {
		if got := dataport.Zone(httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/import/merge"+q, nil)); got != time.UTC {
			t.Errorf("zone of %q = %v, want UTC", q, got)
		}
	}
}

// A monthly repeat on the 29th to the 31st that skips the short months
// (written without the last-day parts) is kept monthly, listed as
// simplified: Orrby's falls on the last day of those months.
func TestMonthlyOn31Simplified(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	rent := readOne(t, todo("UID:rent", "SUMMARY:Loyer", "DTSTART;TZID=Europe/Paris:20270131T090000",
		"DUE;TZID=Europe/Paris:20270131T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=31"), now, time.UTC)
	if rent.repeat != Monthly || !slices.Equal(rent.lost, []string{dataport.LostRepeat}) {
		t.Errorf("rent %+v", rent)
	}
	own := readOne(t, todo("UID:own", "SUMMARY:Loyer", "DUE;TZID=Europe/Paris:20270131T090000",
		"RRULE:FREQ=MONTHLY;BYMONTHDAY=-1"), now, time.UTC)
	if own.repeat != Monthly || len(own.lost) != 0 {
		t.Errorf("Orrby's own monthly on the 31st %+v", own)
	}
}

// A repeat whose UNTIL or COUNT is over by its due date, or by now, is a
// single reminder; one still running keeps its frequency, without its end.
func TestEndedRepeatIsOnce(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name  string
		lines []string
		want  Repeat
	}{
		{"until passed", []string{"DUE:20200101T080000Z", "RRULE:FREQ=DAILY;UNTIL=20201231T000000Z"}, Once},
		{"until before the due date", []string{"DUE:20270301T080000Z", "RRULE:FREQ=WEEKLY;UNTIL=20270201T000000Z"}, Once},
		{"count spent", []string{"DTSTART:20200101T080000Z", "DUE:20200101T080000Z", "RRULE:FREQ=DAILY;COUNT=3"}, Once},
		{"count spent by the due date", []string{"DTSTART:20261210T080000Z", "DUE:20261220T080000Z", "RRULE:FREQ=DAILY;COUNT=3"}, Once},
		{"Trois fois", []string{"DUE:20261210T080000Z", "RRULE:FREQ=DAILY;COUNT=3"}, Daily},
		{"until to come", []string{"DUE:20261210T080000Z", "RRULE:FREQ=WEEKLY;UNTIL=20271231T000000Z"}, Weekly},
	} {
		in := readOne(t, todo(append([]string{"UID:" + c.name, "SUMMARY:" + c.name}, c.lines...)...), now, time.UTC)
		if in.repeat != c.want || !slices.Equal(in.lost, []string{dataport.LostRepeat}) {
			t.Errorf("%s: repeat %q lost %v, want %q [repeat]", c.name, in.repeat, in.lost, c.want)
		}
	}
}

// A to-do done without COMPLETED takes its last change, else the stamp of
// the file: importing the same file twice finds it unchanged.
func TestDoneWithoutCompletedIsStable(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	lm := readOne(t, todo("UID:a", "SUMMARY:a", "STATUS:COMPLETED", "DTSTAMP:20261203T100000Z", "LAST-MODIFIED:20261202T100000Z"), now, time.UTC)
	if lm.doneAt.Int64 != time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC).UnixMilli() {
		t.Errorf("done at %d, want LAST-MODIFIED", lm.doneAt.Int64)
	}
	st := readOne(t, todo("UID:a", "SUMMARY:a", "STATUS:COMPLETED", "DTSTAMP:20261203T100000Z"), now, time.UTC)
	if st.doneAt.Int64 != time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC).UnixMilli() {
		t.Errorf("done at %d, want DTSTAMP", st.doneAt.Int64)
	}

	e := newImportEnv(t)
	file := todo("UID:done-once", "SUMMARY:Rendre les clés", "STATUS:COMPLETED", "DTSTAMP:20261203T100000Z")
	if res := e.importICS(alex, "merge", file); res.Added != 1 {
		t.Fatalf("first import %+v", res)
	}
	e.tick()
	if res := e.importICS(alex, "merge", file); res.Unchanged != 1 || res.Updated != 0 {
		t.Errorf("second import %+v", res)
	}
}

// An update that makes the text longer counts against the bytes of the
// account (422, nothing written) and asks the disk for its room.
func TestImportUpdateThatGrows(t *testing.T) {
	e := newImportEnv(t)
	e.create(alex, `{"title":"Relire","note":"court"}`)
	body := e.exportICS(alex)
	longer := strings.Replace(body, "DESCRIPTION:court", "DESCRIPTION:"+strings.Repeat("x", 300), 1)
	if longer == body {
		t.Fatalf("no note in\n%s", body)
	}

	room := int64(100)
	e.h.FreeRoom = &room
	rec := e.do(alex, http.MethodPost, "/import/merge", longer)
	if rec.Code != http.StatusInsufficientStorage {
		t.Errorf("a longer note on a full disk = %d %s", rec.Code, rec.Body)
	}
	e.h.FreeRoom = nil

	other := e.create(alex, `{"title":"Autre"}`)
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_reminders_reminders SET text_bytes = ? WHERE id = ?`,
		MaxBytesPerAccount-int64(len("Relire")+len("court")+len("Autre"))-100, other.ID); err != nil {
		t.Fatal(err)
	}
	rec = e.do(alex, http.MethodPost, "/import/merge", longer)
	var out struct {
		Error struct {
			Code string `json:"code"`
			Unit string `json:"unit"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusUnprocessableEntity || out.Error.Code != "import_over_limit" || out.Error.Unit != dataport.UnitBytes {
		t.Errorf("a longer note over the bytes = %d %s", rec.Code, rec.Body)
	}
	if !bytes.Contains([]byte(e.exportICS(alex)), []byte("DESCRIPTION:court")) {
		t.Error("the refused update was written")
	}
}
