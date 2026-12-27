package calendar

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

var untilOfText = regexp.MustCompile(`UNTIL=(\d{8}T\d{6}Z)`)

// TestUTCUntilOfASeriesLeavingUTC (#135): a series written in UTC that
// leaves UTC's clock keeps the moment of its UNTIL, in UTC with its Z (RFC
// 5545, 3.3.10) when the last day sent is the one it had, or the one that
// moment falls on in the new zone (what the web sends): its occurrences are
// the same, the last one included (23:30Z on 10 January). Any other last
// day is the end of that day in the new zone.
func TestUTCUntilOfASeriesLeavingUTC(t *testing.T) {
	for _, c := range []struct {
		name, body string
		start      string // DTSTART written
		until      string // the UNTIL written
		lastEnd    string // the end of the last occurrence, in UTC
	}{
		{"same instants, no last day sent",
			`{"start":{"date":"2027-01-05","time":"00:30"},"end":{"date":"2027-01-05","time":"01:30"},"tz":"Europe/Paris"}`,
			"20270105T003000", "20270110T235959Z", "2027-01-11T00:30:00Z"},
		{"same instants, the last day the UTC clock gave",
			`{"start":{"date":"2027-01-05","time":"00:30"},"end":{"date":"2027-01-05","time":"01:30"},"tz":"Europe/Paris","until":"2027-01-10"}`,
			"20270105T003000", "20270110T235959Z", "2027-01-11T00:30:00Z"},
		{"same instants, the last day converted by the web",
			`{"start":{"date":"2027-01-05","time":"00:30"},"end":{"date":"2027-01-05","time":"01:30"},"tz":"Europe/Paris","until":"2027-01-11"}`,
			"20270105T003000", "20270110T235959Z", "2027-01-11T00:30:00Z"},
		// The moment of the start changes: the UNTIL is not kept, the last day
		// is the one the form showed (11, the 23:30Z of 10 January read in
		// Paris) and the UNTIL is the end of that day in Paris.
		{"time changed, no last day sent",
			`{"start":{"date":"2027-01-05","time":"02:00"},"end":{"date":"2027-01-05","time":"03:00"},"tz":"Europe/Paris"}`,
			"20270105T020000", "20270111T225959Z", "2027-01-11T02:00:00Z"},
		{"time changed, the last day converted by the web (11)",
			`{"start":{"date":"2027-01-05","time":"02:00"},"end":{"date":"2027-01-05","time":"03:00"},"tz":"Europe/Paris","until":"2027-01-11"}`,
			"20270105T020000", "20270111T225959Z", "2027-01-11T02:00:00Z"},
		{"time changed, the last day the UTC clock gave (10)",
			`{"start":{"date":"2027-01-05","time":"02:00"},"end":{"date":"2027-01-05","time":"03:00"},"tz":"Europe/Paris","until":"2027-01-10"}`,
			"20270105T020000", "20270111T225959Z", "2027-01-11T02:00:00Z"},
		{"last day changed",
			`{"start":{"date":"2027-01-05","time":"00:30"},"end":{"date":"2027-01-05","time":"01:30"},"tz":"Europe/Paris","until":"2027-01-08"}`,
			"20270105T003000", "20270108T225959Z", "2027-01-08T00:30:00Z"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := parisEnv(t)
			if _, err := e.put("p.ics", eventText("p@example.com", "DTSTART:20270104T233000Z\r\nDTEND:20270105T003000Z\r\n"+
				"RRULE:FREQ=DAILY;UNTIL=20270110T235959Z\r\n", "SUMMARY:Arrosage\r\n", ""), addon.SyncPut{}); err != nil {
				t.Fatal(err)
			}
			var got eventJSON
			e.must(alex, http.MethodPatch, "/events/"+e.idOf("p.ics"), c.body, http.StatusOK, &got)
			text := e.textAt("p.ics")
			m := untilOfText.FindStringSubmatch(text)
			if m == nil || m[1] != c.until {
				t.Fatalf("UNTIL %q, want %s in\n%s", m, c.until, text)
			}
			if !strings.Contains(text, "\r\nDTSTART;TZID=Europe/Paris:"+c.start+"\r\n") {
				t.Errorf("DTSTART is not in the TZID of Paris:\n%s", text)
			}
			want, err := time.Parse(time.RFC3339, c.lastEnd)
			if err != nil {
				t.Fatal(err)
			}
			wantColumns(t, e.columns("p.ics", "last_end_at"), map[string]string{"last_end_at": strconv.FormatInt(want.UnixMilli(), 10)})
		})
	}
}

// TestUTCUntilOfASeriesLeavingUTCInNewYork (#135): in New York a series at
// 02:00Z is at 21:00 the day before, so its UNTIL of 10 January 23:59:59Z
// names 9 January there (the last occurrence is 10 January 02:00Z). When
// the moment of the start changes (22:00), the last day stays the 9th and
// the UNTIL is the end of that day in New York, not of the 10th.
func TestUTCUntilOfASeriesLeavingUTCInNewYork(t *testing.T) {
	const times = `"start":{"date":"2027-01-03","time":"22:00"},"end":{"date":"2027-01-03","time":"23:00"},"tz":"America/New_York"`
	for _, c := range []struct{ name, body string }{
		{"no last day sent", `{` + times + `}`},
		{"the last day the UTC clock gave", `{` + times + `,"until":"2027-01-10"}`},
		{"the last day converted by the web", `{` + times + `,"until":"2027-01-09"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := parisEnv(t)
			if _, err := e.put("p.ics", eventText("p@example.com", "DTSTART:20270104T020000Z\r\nDTEND:20270104T030000Z\r\n"+
				"RRULE:FREQ=DAILY;UNTIL=20270110T235959Z\r\n", "SUMMARY:Arrosage\r\n", ""), addon.SyncPut{}); err != nil {
				t.Fatal(err)
			}
			var got eventJSON
			e.must(alex, http.MethodPatch, "/events/"+e.idOf("p.ics"), c.body, http.StatusOK, &got)
			text := e.textAt("p.ics")
			m := untilOfText.FindStringSubmatch(text)
			if m == nil || m[1] != "20270110T045959Z" {
				t.Fatalf("UNTIL %q, want 20270110T045959Z (the end of 9 January in New York) in\n%s", m, text)
			}
			// 9 January 23:00 in New York is 10 January 04:00Z.
			want := time.Date(2027, 1, 10, 4, 0, 0, 0, time.UTC)
			wantColumns(t, e.columns("p.ics", "last_end_at"), map[string]string{"last_end_at": strconv.FormatInt(want.UnixMilli(), 10)})
		})
	}
}
