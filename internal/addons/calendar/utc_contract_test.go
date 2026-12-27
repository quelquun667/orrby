package calendar

import (
	"embed"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// webPayloads are the bodies the web sends (testdata/webutc, written by the web
// tests of web/src/lib/addons/calendar/utc-series.dom.test.ts).
//
//go:embed testdata/webutc/*.json
var webPayloads embed.FS

// webPayload is one of them, by name.
func webPayload(t *testing.T, name string) string {
	t.Helper()
	b, err := webPayloads.ReadFile("testdata/webutc/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var (
	timeLines = regexp.MustCompile(`(?m)^(DTSTART|DTEND|RRULE|EXDATE|RECURRENCE-ID)[^\r\n]*`)
	untilInZ  = regexp.MustCompile(`RRULE:[^\r\n]*UNTIL=\d{8}T\d{6}Z`)
)

// TestWebPayloadsOfAUTCSeries (#135): what the event box sends for a weekly
// series a device wrote in UTC (Monday 23:30Z, until 1 March), on the real
// route. Nothing of the time changed, or the title alone: 200, the text keeps
// its time lines byte for byte, in UTC. A time changed: 200, the series is
// written in the browser's zone (TZID), its UNTIL still in UTC (RFC 5545,
// 3.3.10), and it reads back. Never a 500.
func TestWebPayloadsOfAUTCSeries(t *testing.T) {
	const when = "DTSTART:20270104T233000Z\r\nDTEND:20270105T003000Z\r\n" +
		"RRULE:FREQ=WEEKLY;BYDAY=MO;UNTIL=20270301T233000Z\r\n"
	for _, c := range []struct {
		name  string
		stays bool
		lines []string
	}{
		{"untouched", true, nil},
		{"title_only", true, []string{"SUMMARY:Arrosage du soir"}},
		{"time_changed", false, []string{"DTSTART;TZID=Europe/Paris:20270105T070000",
			"DTEND;TZID=Europe/Paris:20270105T080000", "BYDAY=TU"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newImportEnv(t)
			if _, err := e.put("autre.ics", eventText("autre@example.com", when, "", ""), addon.SyncPut{}); err != nil {
				t.Fatal(err)
			}
			if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_calendars SET home_tz = 'Europe/Paris'
				WHERE owner_id = ? AND legacy = 1`, int64(alex)); err != nil {
				t.Fatal(err)
			}
			if err := e.a.Delete(t.Context(), alex, "events", "autre.ics", nil); err != nil {
				t.Fatal(err)
			}
			if _, err := e.put("serie.ics", eventText("web-utc@example.com", when, "", ""), addon.SyncPut{}); err != nil {
				t.Fatal(err)
			}
			before := e.textAt("serie.ics")
			target := "/events/" + e.idOf("serie.ics")
			e.must(alex, http.MethodPatch, target, webPayload(t, c.name), http.StatusOK, nil)
			e.must(alex, http.MethodGet, target, "", http.StatusOK, nil)
			after := e.textAt("serie.ics")
			if c.stays {
				if a, b := strings.Join(timeLines.FindAllString(after, -1), "|"),
					strings.Join(timeLines.FindAllString(before, -1), "|"); a != b {
					t.Errorf("the time lines changed:\n%s\nwant\n%s", a, b)
				}
				if !strings.Contains(after, "DTSTART:20270104T233000Z") || strings.Contains(after, "TZID") {
					t.Errorf("the series left UTC:\n%s", after)
				}
			} else if !untilInZ.MatchString(after) || strings.Contains(after, "DTSTART:20270104T233000Z") {
				t.Errorf("the series did not move to the zone with an UNTIL in UTC:\n%s", after)
			}
			for _, line := range c.lines {
				if !strings.Contains(after, line) {
					t.Errorf("no %q in\n%s", line, after)
				}
			}
			if got := e.window(alex, "2027-01-01T00:00:00Z", "2027-03-20T00:00:00Z"); len(got) == 0 {
				t.Error("the series reads back with no occurrence")
			}
		})
	}
}
