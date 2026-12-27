package reminders

import (
	"bytes"
	"embed"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// webPayloads are the bodies the web sends (testdata/webutc, written by the web
// tests of web/src/lib/addons/reminders/utc-series.dom.test.ts).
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
	timeLines = regexp.MustCompile(`(?m)^(DTSTART|DUE|RRULE|EXDATE|RECURRENCE-ID)[^\r\n]*`)
	untilInZ  = regexp.MustCompile(`RRULE:[^\r\n]*UNTIL=\d{8}T\d{6}Z`)
)

// TestWebPayloadsOfAUTCSeries (#135): what the detail of a reminder sends
// for a weekly series a device wrote in UTC (Monday 23:30Z, until 1 March),
// on the real route. Nothing of the time changed, or the title alone: 200,
// the text keeps its time lines byte for byte, in UTC. A time changed: 200,
// the series is written in the browser's zone (TZID), its UNTIL still in UTC
// (RFC 5545, 3.3.10), and the columns agree with the text. Never a 500.
func TestWebPayloadsOfAUTCSeries(t *testing.T) {
	const rule = "RRULE:FREQ=WEEKLY;BYDAY=MO;UNTIL=20270301T233000Z\r\n"
	for _, c := range []struct {
		name  string
		stays bool
		lines []string
	}{
		{"untouched", true, nil},
		{"title_only", true, []string{"SUMMARY:Poubelles"}},
		{"time_changed", false, []string{"DUE;TZID=Europe/Paris:20270105T070000",
			"DTSTART;TZID=Europe/Paris:20270105T070000", "BYDAY=TU"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := parisEnv(t)
			e.mustPut(alex, "p.ics", seriesText("web-utc@example.com", utcDue, rule, ""))
			before, _ := e.get(alex, "p.ics")
			j := e.jsonOf(alex, "p.ics")
			var out reminderJSON
			e.must(alex, http.MethodPatch, "/reminders/"+j.ID, webPayload(t, c.name), http.StatusOK, &out)
			after, _ := e.get(alex, "p.ics")
			text := string(after.Data)
			if c.stays {
				if a, b := strings.Join(timeLines.FindAllString(text, -1), "|"),
					strings.Join(timeLines.FindAllString(string(before.Data), -1), "|"); a != b {
					t.Errorf("the time lines changed:\n%s\nwant\n%s", a, b)
				}
				if bytes.Contains(after.Data, []byte("TZID")) || !containsLine(after.Data, "DUE:20270104T233000Z") {
					t.Errorf("the series left UTC:\n%s", text)
				}
			} else if !untilInZ.MatchString(text) || containsLine(after.Data, "DUE:20270104T233000Z") {
				t.Errorf("the series did not move to the zone with an UNTIL in UTC:\n%s", text)
			}
			for _, line := range c.lines {
				if !strings.Contains(text, line) {
					t.Errorf("no %q in\n%s", line, text)
				}
			}
			e.must(alex, http.MethodGet, "/reminders/"+j.ID, "", http.StatusOK, nil)
			assertConsistent(t, e.db, alex)
		})
	}
}

// TestWebPayloadOfAUTCSeriesThatStaysInUTC (#135): the first Friday at
// 23:30Z, whose days do not read on the browser's clock, stays in UTC when
// the web changes its time alone: its due date in UTC, its RRULE byte for
// byte, and the columns agree with the text.
func TestWebPayloadOfAUTCSeriesThatStaysInUTC(t *testing.T) {
	e := parisEnv(t)
	e.mustPut(alex, "p.ics", seriesText("web-utc@example.com", "DTSTART:20270101T233000Z\r\nDUE:20270101T233000Z\r\n",
		"RRULE:FREQ=MONTHLY;BYDAY=1FR\r\n", ""))
	j := e.jsonOf(alex, "p.ics")
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, webPayload(t, "first_friday_time"), http.StatusOK, nil)
	after, _ := e.get(alex, "p.ics")
	text := string(after.Data)
	for _, line := range []string{"DUE:20270101T234500Z", "DTSTART:20270101T234500Z", "RRULE:FREQ=MONTHLY;BYDAY=1FR\r\n"} {
		if !strings.Contains(text, line) {
			t.Errorf("no %q in\n%s", line, text)
		}
	}
	if strings.Contains(text, "TZID") {
		t.Errorf("the series left UTC:\n%s", text)
	}
	assertConsistent(t, e.db, alex)
}
