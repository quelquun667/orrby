package reminders

import (
	"net/http"
	"regexp"
	"testing"
	"time"
)

var untilOfText = regexp.MustCompile(`UNTIL=(\d{8}T\d{6}Z)`)

// lastDaily is the last occurrence of a daily series that starts at start,
// at or before the UNTIL named by raw (UTC, as written).
func lastDaily(t *testing.T, start time.Time, raw string) time.Time {
	t.Helper()
	until, err := time.Parse("20060102T150405Z", raw)
	if err != nil {
		t.Fatal(err)
	}
	last := start
	for next := start; !next.After(until); next = next.AddDate(0, 0, 1) {
		last = next
	}
	return last
}

// TestUTCUntilOfASeriesLeavingUTC (#135): a series written in UTC that
// leaves UTC's clock keeps the moment of its UNTIL, in UTC with its Z (RFC
// 5545, 3.3.10) when the last day sent is the one it had, or the one that
// moment falls on in the new zone (what the web sends): its occurrences are
// the same, the last one included (23:30Z on 10 January). Any other last
// day is the end of that day in the new zone.
func TestUTCUntilOfASeriesLeavingUTC(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, body string
		start      time.Time // the first occurrence, in Paris
		until      string    // the UNTIL written
		last       string    // the last occurrence, in UTC
	}{
		{"same instants, no last day sent", `{"due":{"date":"2027-01-05","time":"00:30","tz":"Europe/Paris"}}`,
			time.Date(2027, 1, 5, 0, 30, 0, 0, paris), "20270110T235959Z", "2027-01-10T23:30:00Z"},
		{"same instants, the last day the UTC clock gave", `{"due":{"date":"2027-01-05","time":"00:30","tz":"Europe/Paris"},` +
			`"rule":{"freq":"daily","interval":1,"until":"2027-01-10"},"replaceRule":true}`,
			time.Date(2027, 1, 5, 0, 30, 0, 0, paris), "20270110T235959Z", "2027-01-10T23:30:00Z"},
		{"same instants, the last day converted by the web", `{"due":{"date":"2027-01-05","time":"00:30","tz":"Europe/Paris"},` +
			`"rule":{"freq":"daily","interval":1,"until":"2027-01-11"},"replaceRule":true}`,
			time.Date(2027, 1, 5, 0, 30, 0, 0, paris), "20270110T235959Z", "2027-01-10T23:30:00Z"},
		{"time changed, no last day sent", `{"due":{"date":"2027-01-05","time":"02:00","tz":"Europe/Paris"}}`,
			time.Date(2027, 1, 5, 2, 0, 0, 0, paris), "20270110T235959Z", "2027-01-10T01:00:00Z"},
		{"last day changed", `{"due":{"date":"2027-01-05","time":"00:30","tz":"Europe/Paris"},` +
			`"rule":{"freq":"daily","interval":1,"until":"2027-01-08"},"replaceRule":true}`,
			time.Date(2027, 1, 5, 0, 30, 0, 0, paris), "20270108T225959Z", "2027-01-07T23:30:00Z"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := parisEnv(t)
			e.mustPut(alex, "p.ics", seriesText("u@example.com", utcDue, "RRULE:FREQ=DAILY;UNTIL=20270110T235959Z\r\n", ""))
			var out reminderJSON
			e.must(alex, http.MethodPatch, "/reminders/"+e.jsonOf(alex, "p.ics").ID, c.body, http.StatusOK, &out)
			it, _ := e.get(alex, "p.ics")
			m := untilOfText.FindSubmatch(it.Data)
			if m == nil || string(m[1]) != c.until {
				t.Fatalf("UNTIL %q, want %s in\n%s", m, c.until, it.Data)
			}
			if !containsLine(it.Data, "DTSTART;TZID=Europe/Paris:"+c.start.Format("20060102T150405")) {
				t.Errorf("DTSTART is not in the TZID of Paris:\n%s", it.Data)
			}
			if got := lastDaily(t, c.start, string(m[1])).UTC().Format(time.RFC3339); got != c.last {
				t.Errorf("last occurrence %s, want %s", got, c.last)
			}
		})
	}
}
