package reminders

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// todoText is a to-do of the tests with this UID.
func todoText(uid string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\nBEGIN:VTODO\r\nUID:" + uid +
		"\r\nDTSTAMP:20261201T080000Z\r\nDUE:20261209T090000Z\r\nSUMMARY:" + uid + "\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
}

// An import whose UID names a resource a device already took for another
// reminder (rdv.ics) takes a name of its id: the import goes through.
func TestImportNameTakenByADevice(t *testing.T) {
	e := newImportEnv(t)
	e.mustPut(alex, "rdv.ics", []byte(todoText("device-uid")))
	rec := e.do(alex, http.MethodPost, "/import/merge", todoText("rdv"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"added":1`) {
		t.Fatalf("import = %d %s", rec.Code, rec.Body.String())
	}
	var href, kind string
	if err := e.db.QueryRowContext(t.Context(), `SELECT href, typeof(ical) FROM a_reminders_reminders WHERE uid = 'rdv'`).
		Scan(&href, &kind); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(href, "orrby-") || !strings.HasSuffix(href, ".ics") {
		t.Errorf("href = %q, want orrby-<id>.ics", href)
	}
	if kind != "text" {
		t.Errorf("ical is kept as %s, want text as the Calendar keeps it", kind)
	}
	assertConsistent(t, e.db, alex)
}

// uniqueRefusal knows a refusal of a unique index by SQLite's extended
// code, not by its words: an error that only says them stays as it is.
func TestUniqueRefusalByCode(t *testing.T) {
	err := errors.New("UNIQUE constraint failed: a_reminders_reminders.owner_id, a_reminders_reminders.uid")
	if got := uniqueRefusal(err); !errors.Is(got, err) {
		t.Errorf("an error without a code = %v", got)
	}
}

// A PUT under a name with the UID of another reminder, and a PUT under an
// invalid name: the answers of the Calendar (its TestPutAnswersAsTheReminders).
func TestPutAnswersAsTheCalendar(t *testing.T) {
	e := newEnv(t)
	e.mustPut(alex, "a.ics", []byte(todoText("a")))
	e.mustPut(alex, "b.ics", []byte(todoText("b")))
	for href, want := range map[string]string{
		"b.ics":     "403 caldav_uid_conflict {urn:ietf:params:xml:ns:caldav}no-uid-conflict a.ics",
		"a/b.ics":   "403 caldav_invalid_object {urn:ietf:params:xml:ns:caldav}valid-calendar-object-resource ",
		"other.ics": "403 caldav_uid_conflict {urn:ietf:params:xml:ns:caldav}no-uid-conflict a.ics",
	} {
		if _, err := e.put(alex, href, []byte(todoText("a")), nil, false); syncCode(err) != want {
			t.Errorf("PUT %s = %q, want %q", href, syncCode(err), want)
		}
	}
}
