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
		// The moment of the start changes: the UNTIL is not kept, the last day
		// is the one the form showed (11, the 23:30Z of 10 January read in
		// Paris) and the UNTIL is the end of that day in Paris.
		{"time changed, no last day sent", `{"due":{"date":"2027-01-05","time":"02:00","tz":"Europe/Paris"}}`,
			time.Date(2027, 1, 5, 2, 0, 0, 0, paris), "20270111T225959Z", "2027-01-11T01:00:00Z"},
		{"time changed, the last day converted by the web (11)", `{"due":{"date":"2027-01-05","time":"02:00","tz":"Europe/Paris"},` +
			`"rule":{"freq":"daily","interval":1,"until":"2027-01-11"},"replaceRule":true}`,
			time.Date(2027, 1, 5, 2, 0, 0, 0, paris), "20270111T225959Z", "2027-01-11T01:00:00Z"},
		{"time changed, the last day the UTC clock gave (10)", `{"due":{"date":"2027-01-05","time":"02:00","tz":"Europe/Paris"},` +
			`"rule":{"freq":"daily","interval":1,"until":"2027-01-10"},"replaceRule":true}`,
			time.Date(2027, 1, 5, 2, 0, 0, 0, paris), "20270111T225959Z", "2027-01-11T01:00:00Z"},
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

// TestUTCUntilOfASeriesLeavingUTCInNewYork (#135): in New York a series at
// 02:00Z is at 21:00 the day before, so its UNTIL of 10 January 23:59:59Z
// names 9 January there (the last occurrence is 10 January 02:00Z). When
// the moment of the start changes (22:00), the last day stays the 9th and
// the UNTIL is the end of that day in New York, not of the 10th.
func TestUTCUntilOfASeriesLeavingUTCInNewYork(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, body string }{
		{"no last day sent", `{"due":{"date":"2027-01-03","time":"22:00","tz":"America/New_York"}}`},
		{"the last day the UTC clock gave", `{"due":{"date":"2027-01-03","time":"22:00","tz":"America/New_York"},` +
			`"rule":{"freq":"daily","interval":1,"until":"2027-01-10"},"replaceRule":true}`},
		{"the last day converted by the web", `{"due":{"date":"2027-01-03","time":"22:00","tz":"America/New_York"},` +
			`"rule":{"freq":"daily","interval":1,"until":"2027-01-09"},"replaceRule":true}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := parisEnv(t)
			e.mustPut(alex, "p.ics", seriesText("u@example.com", "DTSTART:20270104T020000Z\r\nDUE:20270104T020000Z\r\n",
				"RRULE:FREQ=DAILY;UNTIL=20270110T235959Z\r\n", ""))
			var out reminderJSON
			e.must(alex, http.MethodPatch, "/reminders/"+e.jsonOf(alex, "p.ics").ID, c.body, http.StatusOK, &out)
			it, _ := e.get(alex, "p.ics")
			m := untilOfText.FindSubmatch(it.Data)
			if m == nil || string(m[1]) != "20270110T045959Z" {
				t.Fatalf("UNTIL %q, want 20270110T045959Z (the end of 9 January in New York) in\n%s", m, it.Data)
			}
			start := time.Date(2027, 1, 3, 22, 0, 0, 0, ny)
			if got := lastDaily(t, start, string(m[1])).UTC().Format(time.RFC3339); got != "2027-01-10T03:00:00Z" {
				t.Errorf("last occurrence %s, want 2027-01-10T03:00:00Z (9 January 22:00 in New York)", got)
			}
		})
	}
}
