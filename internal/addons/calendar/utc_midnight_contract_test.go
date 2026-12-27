package calendar

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// TestWebPayloadOfAUTCSeriesMovedAcrossMidnight (#135): the first Friday at
// 23:30Z (Saturday 00:30 in Paris) whose start the web moves to Friday 22:00
// on the browser's clock: the series moves to the browser's zone, on the
// first Friday there, at 22:00 in Paris all year (21:00Z in winter, 20:00Z
// in summer), the occurrences the form showed.
func TestWebPayloadOfAUTCSeriesMovedAcrossMidnight(t *testing.T) {
	e := newImportEnv(t)
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_calendars SET home_tz = 'Europe/Paris'
		WHERE owner_id = ? AND legacy = 1`, int64(alex)); err != nil {
		t.Fatal(err)
	}
	const when = "DTSTART:20270101T233000Z\r\nDTEND:20270102T003000Z\r\nRRULE:FREQ=MONTHLY;BYDAY=1FR\r\n"
	if _, err := e.put("serie.ics", eventText("web-utc@example.com", when, "", ""), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	target := "/events/" + e.idOf("serie.ics")
	e.must(alex, http.MethodPatch, target, webPayload(t, "first_friday_other_side"), http.StatusOK, nil)
	after := e.textAt("serie.ics")
	for _, line := range []string{"DTSTART;TZID=Europe/Paris:20270101T220000", "DTEND;TZID=Europe/Paris:20270101T230000",
		"RRULE:FREQ=MONTHLY;BYDAY=1FR"} {
		if !strings.Contains(after, line) {
			t.Errorf("no %q in\n%s", line, after)
		}
	}
	var got []string
	for _, o := range e.window(alex, "2027-01-01T00:00:00Z", "2027-02-20T00:00:00Z") {
		got = append(got, o.StartAt)
	}
	for _, o := range e.window(alex, "2027-02-20T00:00:00Z", "2027-05-10T00:00:00Z") {
		got = append(got, o.StartAt)
	}
	want := []string{"2027-01-01T21:00:00.000Z", "2027-02-05T21:00:00.000Z", "2027-03-05T21:00:00.000Z",
		"2027-04-02T20:00:00.000Z", "2027-05-07T20:00:00.000Z"}
	if !slices.Equal(got, want) {
		t.Errorf("occurrences %v, want %v", got, want)
	}
}

// TestWebPayloadOfAUTCSeriesWhoseTimeAloneCrossesMidnight (#135): the same
// series whose time alone the web moves to 23:00 on the Saturday the form
// shows (22:00Z, a Saturday on UTC's clock too): it moves to the browser's
// zone, on the first Saturday at 23:00 in Paris, as the form showed it, not
// on the first Friday at 22:00Z.
func TestWebPayloadOfAUTCSeriesWhoseTimeAloneCrossesMidnight(t *testing.T) {
	e := newImportEnv(t)
	const when = "DTSTART:20270101T233000Z\r\nDTEND:20270102T003000Z\r\nRRULE:FREQ=MONTHLY;BYDAY=1FR\r\n"
	if _, err := e.put("serie.ics", eventText("web-utc@example.com", when, "", ""), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	target := "/events/" + e.idOf("serie.ics")
	e.must(alex, http.MethodPatch, target, webPayload(t, "first_friday_late"), http.StatusOK, nil)
	after := e.textAt("serie.ics")
	for _, line := range []string{"DTSTART;TZID=Europe/Paris:20270102T230000", "RRULE:FREQ=MONTHLY;BYDAY=1SA"} {
		if !strings.Contains(after, line) {
			t.Errorf("no %q in\n%s", line, after)
		}
	}
	var got []string
	for _, o := range e.window(alex, "2027-01-01T00:00:00Z", "2027-02-10T00:00:00Z") {
		got = append(got, o.StartAt)
	}
	if want := []string{"2027-01-02T22:00:00.000Z", "2027-02-06T22:00:00.000Z"}; !slices.Equal(got, want) {
		t.Errorf("occurrences %v, want %v", got, want)
	}
}
