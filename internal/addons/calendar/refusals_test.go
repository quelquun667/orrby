package calendar

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// An import whose UID names a resource a device already took for another
// event (rdv.ics) takes a name of its id: the import goes through.
func TestImportNameTakenByADevice(t *testing.T) {
	e := newImportEnv(t)
	event := func(uid string) string {
		return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\nBEGIN:VEVENT\r\nUID:" + uid +
			"\r\nDTSTAMP:20261201T080000Z\r\nDTSTART:20261209T090000Z\r\nDTEND:20261209T100000Z\r\nSUMMARY:" + uid +
			"\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	}
	if _, err := e.put("rdv.ics", []byte(event("device-uid")), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	rec := e.do(alex, http.MethodPost, "/import/merge", event("rdv"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"added":1`) {
		t.Fatalf("import = %d %s", rec.Code, rec.Body.String())
	}
	var href string
	if err := e.db.QueryRowContext(t.Context(), `SELECT href FROM a_calendar_events WHERE uid = 'rdv'`).Scan(&href); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(href, "orrby-") || !strings.HasSuffix(href, ".ics") {
		t.Errorf("href = %q, want orrby-<id>.ics", href)
	}
	assertConsistent(t, e.db, alex)
}

// uniqueRefusal knows a refusal of a unique index by SQLite's extended
// code, not by its words: an error that only says them stays as it is.
func TestUniqueRefusalByCode(t *testing.T) {
	err := errors.New("UNIQUE constraint failed: a_calendar_events.owner_id, a_calendar_events.uid")
	if got := uniqueRefusal(err); !errors.Is(got, err) {
		t.Errorf("an error without a code = %v", got)
	}
}

// A PUT under a name with the UID of another event, and a PUT under an
// invalid name: the answers the Reminders give too (their TestPutAnswersAsTheCalendar).
func TestPutAnswersAsTheReminders(t *testing.T) {
	e := newEnv(t)
	text := func(uid string) []byte {
		return []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\nBEGIN:VEVENT\r\nUID:" + uid +
			"\r\nDTSTAMP:20261201T080000Z\r\nDTSTART:20261209T090000Z\r\nSUMMARY:x\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
	}
	for _, href := range []string{"a.ics", "b.ics"} {
		if _, err := e.put(href, text(strings.TrimSuffix(href, ".ics")), addon.SyncPut{}); err != nil {
			t.Fatal(err)
		}
	}
	for href, want := range map[string]string{
		"b.ics":     "403 caldav_uid_conflict a.ics",
		"a/b.ics":   "403 caldav_invalid_object ",
		"other.ics": "403 caldav_uid_conflict a.ics",
	} {
		if _, err := e.put(href, text("a"), addon.SyncPut{}); syncCode(err) != want {
			t.Errorf("PUT %s = %q, want %q", href, syncCode(err), want)
		}
	}
}
