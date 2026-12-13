package calendar

import (
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon/calobj"
)

// generatedEvent holds, for each calobj.GeneratorVersion, the text Orrby
// generates for the event of TestGeneratedTextIsFrozen.
var generatedEvent = map[int]string{
	1: "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Orrby//Calendar//EN\r\nCALSCALE:GREGORIAN\r\n" +
		"BEGIN:VTIMEZONE\r\nTZID:Europe/Paris\r\n" +
		"BEGIN:STANDARD\r\nDTSTART:20260101T000000\r\nTZOFFSETFROM:+0100\r\nTZOFFSETTO:+0100\r\nTZNAME:CET\r\nEND:STANDARD\r\n" +
		"BEGIN:DAYLIGHT\r\nDTSTART:20260329T020000\r\nTZOFFSETFROM:+0100\r\nTZOFFSETTO:+0200\r\nTZNAME:CEST\r\nEND:DAYLIGHT\r\n" +
		"BEGIN:STANDARD\r\nDTSTART:20261025T030000\r\nTZOFFSETFROM:+0200\r\nTZOFFSETTO:+0100\r\nTZNAME:CET\r\nEND:STANDARD\r\n" +
		"END:VTIMEZONE\r\nBEGIN:VEVENT\r\nUID:frozen@orrby\r\nDTSTAMP:20261201T080000Z\r\nCREATED:20261201T080000Z\r\n" +
		"LAST-MODIFIED:20261201T080000Z\r\nDTSTART;TZID=Europe/Paris:20261210T090000\r\nDTEND;TZID=Europe/Paris:20261210T100000\r\n" +
		"SUMMARY:Dentist\r\nCOLOR:teal\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n",
}

// TestGeneratedTextIsFrozen: the text of an event written in the web app is
// generated from its row, and its ETag does not see the generator. A
// change of the text without a new calobj.GeneratorVersion would leave
// every device on the old one (#68).
func TestGeneratedTextIsFrozen(t *testing.T) {
	e := newEnv(t)
	e.create(alex, `{"title":"Dentist","colour":"teal","start":{"date":"2026-12-10","time":"09:00"},"end":{"date":"2026-12-10","time":"10:00"},"tz":"Europe/Paris"}`)
	ev, err := scanEvent(e.db.QueryRowContext(t.Context(), `SELECT `+columns+` FROM a_calendar_events WHERE owner_id = ?`, int64(alex)))
	if err != nil {
		t.Fatal(err)
	}
	fixed := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC).UnixMilli()
	ev.created, ev.updated, ev.uid = fixed, fixed, "frozen@orrby"
	got := string(generate(ev, nil))
	want, ok := generatedEvent[calobj.GeneratorVersion]
	if !ok || got != want {
		t.Fatalf("the generated text of an event changed: raise calobj.GeneratorVersion, then add its text "+
			"to generatedEvent (never change the text of a past version)\ngot %q", got)
	}
}
