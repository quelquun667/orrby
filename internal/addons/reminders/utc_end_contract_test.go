package reminders

import (
	"net/http"
	"strings"
	"testing"
)

// TestWebPayloadsOfAUTCSeriesWhoseEndAloneChanges (#135): a weekly reminder
// a device wrote in UTC (Monday 23:30Z, until 1 March) gets what the detail
// sends when only its last day or its count changes. On the real route it
// stays in UTC: its start and due lines byte for byte, so every occurrence is
// the same moment, summer included; the new end in UTC, no TZID, and the
// columns agree with the text.
func TestWebPayloadsOfAUTCSeriesWhoseEndAloneChanges(t *testing.T) {
	const rule = "RRULE:FREQ=WEEKLY;BYDAY=MO;UNTIL=20270301T233000Z\r\n"
	for _, c := range []struct {
		name string
		line string
	}{
		{"last_day_changed", "RRULE:FREQ=WEEKLY;BYDAY=MO;UNTIL=20270405T"},
		{"count_changed", "RRULE:FREQ=WEEKLY;BYDAY=MO;COUNT=9\r\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := parisEnv(t)
			e.mustPut(alex, "p.ics", seriesText("web-utc@example.com", utcDue, rule, ""))
			j := e.jsonOf(alex, "p.ics")
			var out reminderJSON
			e.must(alex, http.MethodPatch, "/reminders/"+j.ID, webPayload(t, c.name), http.StatusOK, &out)
			after, _ := e.get(alex, "p.ics")
			text := string(after.Data)
			for _, line := range []string{"DTSTART:20270104T233000Z\r\n", "DUE:20270104T233000Z\r\n", c.line} {
				if !strings.Contains(text, line) {
					t.Errorf("no %q in\n%s", line, text)
				}
			}
			if strings.Contains(text, "TZID") {
				t.Errorf("the series left UTC:\n%s", text)
			}
			e.must(alex, http.MethodGet, "/reminders/"+j.ID, "", http.StatusOK, nil)
			assertConsistent(t, e.db, alex)
		})
	}
}
