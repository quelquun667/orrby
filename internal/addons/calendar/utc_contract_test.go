package calendar

import (
	"embed"
	"net/http"
	"regexp"
	"slices"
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

// TestWebPayloadsKeepTheExceptionsOfAUTCSeries (#135): the same series with
// an EXDATE (11 January) and an occurrence moved on its own (18 January, at
// 20:00Z), sent what the web sends. Its last day alone changed: the start is
// the same moment, so both stay, written in the browser's zone at the same
// occurrences, and the occurrences up to the old last day are the same
// moments. Its time changed: both go (the web warned of 2 lost), as for a
// series written in a zone.
func TestWebPayloadsKeepTheExceptionsOfAUTCSeries(t *testing.T) {
	const when = "DTSTART:20270104T233000Z\r\nDTEND:20270105T003000Z\r\n" +
		"RRULE:FREQ=WEEKLY;BYDAY=MO;UNTIL=20270301T233000Z\r\n"
	const moved = "BEGIN:VEVENT\r\nUID:%s\r\nDTSTAMP:20261101T080000Z\r\nRECURRENCE-ID:20270118T233000Z\r\n" +
		"SUMMARY:Arrosage\r\nDTSTART:20270118T200000Z\r\nDTEND:20270118T210000Z\r\nEND:VEVENT\r\n"
	starts := func(e *env) []string {
		var out []string
		for _, o := range e.window(alex, "2027-01-01T00:00:00Z", "2027-03-03T00:00:00Z") {
			out = append(out, o.StartAt)
		}
		return out
	}
	for _, c := range []struct {
		name       string
		keeps      bool
		exceptions int
		lines      []string
	}{
		{"last_day_changed", true, 2, []string{"EXDATE;TZID=Europe/Paris:20270112T003000",
			"RECURRENCE-ID;TZID=Europe/Paris:20270119T003000", "BYDAY=TU"}},
		{"time_changed", false, 0, []string{"DTSTART;TZID=Europe/Paris:20270105T070000"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newImportEnv(t)
			if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_calendars SET home_tz = 'Europe/Paris'
				WHERE owner_id = ? AND legacy = 1`, int64(alex)); err != nil {
				t.Fatal(err)
			}
			if _, err := e.put("serie.ics", eventText("web-utc@example.com", when, "EXDATE:20270111T233000Z\r\n", moved),
				addon.SyncPut{}); err != nil {
				t.Fatal(err)
			}
			was := starts(e)
			if slices.Contains(was, "2027-01-11T23:30:00.000Z") || !slices.Contains(was, "2027-01-18T20:00:00.000Z") {
				t.Fatalf("the seed reads wrong: %v", was)
			}
			target := "/events/" + e.idOf("serie.ics")
			e.must(alex, http.MethodPatch, target, webPayload(t, c.name), http.StatusOK, nil)
			var got struct {
				Exceptions *int `json:"exceptions"`
			}
			e.must(alex, http.MethodGet, target, "", http.StatusOK, &got)
			if got.Exceptions == nil || *got.Exceptions != c.exceptions {
				t.Errorf("exceptions = %v, want %d", got.Exceptions, c.exceptions)
			}
			after := e.textAt("serie.ics")
			for _, line := range c.lines {
				if !strings.Contains(after, line) {
					t.Errorf("no %q in\n%s", line, after)
				}
			}
			now := starts(e)
			if c.keeps {
				if !slices.Equal(now, was) {
					t.Errorf("the occurrences moved:\n%v\nwant\n%v", now, was)
				}
				return
			}
			if strings.Contains(after, "EXDATE") || strings.Contains(after, "RECURRENCE-ID") {
				t.Errorf("the exceptions stayed:\n%s", after)
			}
			if !slices.Contains(now, "2027-01-12T06:00:00.000Z") || slices.Contains(now, "2027-01-18T20:00:00.000Z") {
				t.Errorf("the occurrences are not those of the new time: %v", now)
			}
		})
	}
}
