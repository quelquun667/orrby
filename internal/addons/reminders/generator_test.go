package reminders

import (
	"net/http"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon/calobj"
)

// generatedReminder holds, for each calobj.GeneratorVersion, the text Orrby
// generates for the reminder of TestGeneratedTextIsFrozen.
var generatedReminder = map[int]string{
	1: "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Orrby//Reminders//EN\r\nCALSCALE:GREGORIAN\r\nBEGIN:VTODO\r\n" +
		"UID:frozen@orrby\r\nDTSTAMP:20261201T080000Z\r\nCREATED:20261201T080000Z\r\nLAST-MODIFIED:20261201T080000Z\r\n" +
		"SUMMARY:Call the plumber\r\nDESCRIPTION:Before noon\r\nSTATUS:NEEDS-ACTION\r\nEND:VTODO\r\nEND:VCALENDAR\r\n",
}

// TestGeneratedTextIsFrozen: the text of a reminder written in the web app
// is generated from its row, and its ETag does not see the generator. A
// change of the text without a new calobj.GeneratorVersion would leave
// every device on the old one (#68).
func TestGeneratedTextIsFrozen(t *testing.T) {
	e := newEnv(t)
	var web reminderJSON
	e.must(alex, http.MethodPost, "/reminders", `{"title":"Call the plumber","note":"Before noon"}`, http.StatusCreated, &web)
	r, err := byHref(t.Context(), e.db, legacyID(t, e.db, alex), web.ID+"@orrby.ics")
	if err != nil || r == nil {
		t.Fatalf("byHref = %v %v", r, err)
	}
	fixed := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC).UnixMilli()
	r.created, r.updated, r.uid = fixed, fixed, "frozen@orrby"
	got := string(generate(*r))
	want, ok := generatedReminder[calobj.GeneratorVersion]
	if !ok || got != want {
		t.Fatalf("the generated text of a reminder changed: raise calobj.GeneratorVersion, then add its text "+
			"to generatedReminder (never change the text of a past version)\ngot %q", got)
	}
}
