package reminders

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addon/dataport"
)

// todo is a file of one VTODO made of lines.
func todo(lines ...string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VTODO\r\n" + strings.Join(lines, "\r\n") + "\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
}

// incoming is what an import reads of a to-do: its columns and what the
// summary lists as simplified.
type incoming struct {
	derived
	lost []string
}

// readOne reads a file of one to-do through the path of a PUT and of an
// import (calobj.Parse, deriveTodo), with home the zone of its floating
// times and dates.
func readOne(t *testing.T, body string, _ time.Time, home *time.Location) *incoming {
	t.Helper()
	var res *calobj.Resource
	err := calobj.Split(t.Context(), strings.NewReader(body), kind, func(r *calobj.Resource) error {
		if res == nil {
			var err error
			res, err = calobj.Parse(t.Context(), r.Encode(), kind)
			return err
		}
		return nil
	})
	if err != nil || res == nil {
		t.Fatalf("parse: %v", err)
	}
	d, err := deriveTodo(res, home)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	in := &incoming{derived: d}
	if d.ruleForeign != "" {
		in.lost = append(in.lost, dataport.LostRepeat)
	}
	if d.shape.Zone != "" {
		in.lost = append(in.lost, dataport.LostTimezone)
	}
	return in
}

// A due date without a time, in a file without X-WR-TIMEZONE (Apple's
// to-dos), stays a date without a time, at the start of its day in the zone
// the browser sends (?tz=), else in UTC; a zone no one knows is ignored.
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
	if bread := readOne(t, apple, now, paris); !bread.dateOnly || bread.due.String() != "2026-12-05T00:00" || bread.tz != "Europe/Paris" {
		t.Errorf("bread in Paris: %s %s", bread.due, bread.tz)
	}
	if bread := readOne(t, apple, now, time.UTC); !bread.dateOnly || bread.due.String() != "2026-12-05T00:00" || bread.tz != "UTC" {
		t.Errorf("bread without a zone: %s %s", bread.due, bread.tz)
	}

	e := newImportEnv(t)
	if res := e.importICS(alex, "merge?tz=Europe/Paris", apple); res.Added != 1 {
		t.Fatalf("import = %+v", res)
	}
	var list struct {
		Reminders []reminderJSON `json:"reminders"`
	}
	e.must(alex, http.MethodGet, "/reminders", "", http.StatusOK, &list)
	if len(list.Reminders) != 1 || list.Reminders[0].Due == nil || list.Reminders[0].Due.Time != nil ||
		list.Reminders[0].Due.TZ != "Europe/Paris" {
		t.Errorf("not a date without a time in Paris: %+v", list.Reminders)
	}
	if out := e.exportICS(alex); !strings.Contains(out, "DUE;VALUE=DATE:20261205") {
		t.Errorf("the date as Apple wrote it is not given back:\n%s", out)
	}
	for _, q := range []string{"", "?tz=Mars/Base", "?tz=Local", "?tz=../../etc/passwd"} {
		if got := dataport.Zone(httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/import/merge"+q, nil)); got != time.UTC {
			t.Errorf("zone of %q = %v, want UTC", q, got)
		}
	}
}

// A monthly repeat on the 31st that skips the short months (RFC 5545) and
// Orrby's own on the last day are both understood (#68): nothing listed as
// simplified, and the first skips the short months.
func TestMonthlyOn31Simplified(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	rent := readOne(t, todo("UID:rent", "SUMMARY:Loyer", "DTSTART;TZID=Europe/Paris:20270131T090000",
		"DUE;TZID=Europe/Paris:20270131T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=31"), now, time.UTC)
	if rent.repeat != Monthly || len(rent.lost) != 0 || rent.rule == nil || rent.rule.MonthDay != 31 || rent.rule.Clamp {
		t.Errorf("rent %+v", rent)
	}
	own := readOne(t, todo("UID:own", "SUMMARY:Loyer", "DUE;TZID=Europe/Paris:20270131T090000",
		"RRULE:FREQ=MONTHLY;BYMONTHDAY=-1"), now, time.UTC)
	if own.repeat != Monthly || len(own.lost) != 0 {
		t.Errorf("Orrby's own monthly on the 31st %+v", own)
	}
}

// A repeat with an UNTIL or a COUNT keeps its end (#68): the text and the
// rule hold it, nothing is listed as simplified. (Before 1.6 Orrby kept no
// end and imported such a to-do as once.)
func TestEndedRepeatKeepsItsEnd(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name  string
		lines []string
		want  Repeat
		until string
		count int
	}{
		{"until passed", []string{"DUE:20200101T080000Z", "RRULE:FREQ=DAILY;UNTIL=20201231T235959Z"}, Daily, "2020-12-31", 0},
		{"Trois fois", []string{"DUE:20261210T080000Z", "RRULE:FREQ=DAILY;COUNT=3"}, Daily, "", 3},
		{"until to come", []string{"DUE:20261210T080000Z", "RRULE:FREQ=WEEKLY;UNTIL=20271231T235959Z"}, Weekly, "2027-12-31", 0},
		// A day alone as UNTIL, on a series with a time (some devices write it
		// so): that day is the last one, not the day before.
		{"until by day", []string{"DUE:20261210T080000Z", "RRULE:FREQ=WEEKLY;UNTIL=20271231"}, Weekly, "2027-12-31", 0},
		// An UNTIL before the due date: once in the columns, the text keeps
		// its rule (the web refuses such a rule, before_start).
		{"until before the due date", []string{"DUE:20270301T080000Z", "RRULE:FREQ=WEEKLY;UNTIL=20270201T000000Z"}, Once, "", 0},
	} {
		in := readOne(t, todo(append([]string{"UID:" + c.name, "SUMMARY:" + c.name}, c.lines...)...), now, time.UTC)
		if c.want == Once {
			if in.repeat != Once || in.rule != nil || in.ruleForeign != "" || len(in.lost) != 0 {
				t.Errorf("%s: repeat %q rule %+v foreign %q lost %v", c.name, in.repeat, in.rule, in.ruleForeign, in.lost)
			}
			continue
		}
		if in.repeat != c.want || len(in.lost) != 0 || in.rule == nil || in.rule.Count != c.count ||
			c.until != "" && in.rule.Until.Date() != c.until {
			t.Errorf("%s: repeat %q rule %+v lost %v", c.name, in.repeat, in.rule, in.lost)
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
