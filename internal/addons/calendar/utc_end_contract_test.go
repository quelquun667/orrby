package calendar

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// TestWebPayloadsOfAUTCSeriesWhoseEndAloneChanges (#135): a year of Mondays
// at 23:30Z (00:30 in Paris in winter, 01:30 in summer), with an EXDATE in
// winter and one in summer and an occurrence moved on its own in summer, gets
// what the web sends when only its last day, its end time or its count
// changes. On the real route the series stays in UTC: every occurrence of the
// year is the same moment, summer included, and the exceptions are written
// as they were. Moved to the browser's zone at 00:30 all year, the summer
// occurrences would have moved an hour earlier.
func TestWebPayloadsOfAUTCSeriesWhoseEndAloneChanges(t *testing.T) {
	const winter = "DTSTART:20270104T233000Z\r\nDTEND:20270105T003000Z\r\n" +
		"RRULE:FREQ=WEEKLY;BYDAY=MO;UNTIL=20271227T233000Z\r\n"
	const summer = "DTSTART:20270705T233000Z\r\nDTEND:20270706T003000Z\r\n" +
		"RRULE:FREQ=WEEKLY;BYDAY=MO;UNTIL=20271227T233000Z\r\n"
	const exdates = "EXDATE:20270111T233000Z\r\nEXDATE:20270802T233000Z\r\n"
	const moved = "BEGIN:VEVENT\r\nUID:%s\r\nDTSTAMP:20261101T080000Z\r\nRECURRENCE-ID:20270712T233000Z\r\n" +
		"SUMMARY:Arrosage\r\nDTSTART:20270712T200000Z\r\nDTEND:20270712T210000Z\r\nEND:VEVENT\r\n"
	type occ struct{ start, end string }
	read := func(e *env) []occ {
		var out []occ
		from := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
		for from.Year() < 2029 {
			to := from.AddDate(0, 0, 50)
			for _, o := range e.window(alex, from.Format(time.RFC3339), to.Format(time.RFC3339)) {
				out = append(out, occ{o.StartAt, o.EndAt})
			}
			from = to
		}
		return out
	}
	for _, c := range []struct {
		name, when string
		lines      []string
		// The occurrences after the year: the new last day's, or none.
		extra []string
		// The new end of each occurrence of the year, as a duration.
		long time.Duration
	}{
		{"end_last_day", winter, []string{"BYDAY=MO;UNTIL=20280110T"},
			[]string{"2028-01-03T23:30:00.000Z", "2028-01-10T23:30:00.000Z"}, time.Hour},
		{"end_time", winter, []string{"DTEND:20270105T010000Z", "BYDAY=MO;UNTIL=20271227T"}, nil, 90 * time.Minute},
		{"end_count", winter, []string{"RRULE:FREQ=WEEKLY;BYDAY=MO;COUNT=52\r\n"}, nil, time.Hour},
		{"end_summer_last_day", summer, []string{"DTSTART:20270705T233000Z", "BYDAY=MO;UNTIL=20271220T"}, nil, time.Hour},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newImportEnv(t)
			if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_calendars SET home_tz = 'Europe/Paris'
				WHERE owner_id = ? AND legacy = 1`, int64(alex)); err != nil {
				t.Fatal(err)
			}
			if _, err := e.put("serie.ics", eventText("web-utc@example.com", c.when, exdates, moved), addon.SyncPut{}); err != nil {
				t.Fatal(err)
			}
			was := read(e)
			if len(was) < 20 || slices.Contains(was, occ{"2027-08-02T23:30:00.000Z", "2027-08-03T00:30:00.000Z"}) ||
				!slices.Contains(was, occ{"2027-07-12T20:00:00.000Z", "2027-07-12T21:00:00.000Z"}) {
				t.Fatalf("the seed reads wrong: %v", was)
			}
			target := "/events/" + e.idOf("serie.ics")
			e.must(alex, http.MethodPatch, target, webPayload(t, c.name), http.StatusOK, nil)
			var got struct {
				Exceptions *int `json:"exceptions"`
			}
			e.must(alex, http.MethodGet, target, "", http.StatusOK, &got)
			// The EXDATE of 11 January is before the start of the summer series.
			exceptions := 3
			if c.name == "end_summer_last_day" {
				exceptions = 2
			}
			if got.Exceptions == nil || *got.Exceptions != exceptions {
				t.Fatalf("exceptions = %v, want %d", got.Exceptions, exceptions)
			}
			after := e.textAt("serie.ics")
			if strings.Contains(after, "TZID") {
				t.Errorf("the series left UTC:\n%s", after)
			}
			for _, line := range append([]string{"EXDATE:20270111T233000Z", "EXDATE:20270802T233000Z",
				"RECURRENCE-ID:20270712T233000Z", "DTSTART:20270712T200000Z"}, c.lines...) {
				if !strings.Contains(after, line) {
					t.Errorf("no %q in\n%s", line, after)
				}
			}
			// Up to the old last day: the same moments; the summer ones too.
			var want []occ
			for _, o := range was {
				if o.start == "2027-07-12T20:00:00.000Z" {
					want = append(want, o)
					continue
				}
				if c.name == "end_summer_last_day" && o.start > "2027-12-21" {
					continue
				}
				at, err := time.Parse(time.RFC3339, o.start)
				if err != nil {
					t.Fatal(err)
				}
				want = append(want, occ{o.start, at.Add(c.long).UTC().Format("2006-01-02T15:04:05.000Z")})
			}
			for _, s := range c.extra {
				at, _ := time.Parse(time.RFC3339, s)
				want = append(want, occ{s, at.Add(c.long).UTC().Format("2006-01-02T15:04:05.000Z")})
			}
			if now := read(e); !slices.Equal(now, want) {
				t.Errorf("the occurrences moved:\n%v\nwant\n%v", now, want)
			}
		})
	}
}
