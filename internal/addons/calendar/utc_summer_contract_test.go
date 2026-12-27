package calendar

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// TestWebPayloadsFromASummerOccurrenceOfAUTCSeries (#135): a year of Mondays
// at 23:30Z (00:30 in Paris in winter, 01:30 in summer), with an EXDATE in
// winter and one in summer and an occurrence moved on its own, gets what the
// web sends from the box opened on the occurrence of 28 June, which shows its
// own summer time. On the real route, every occurrence of 2027 and after is
// where it was, except the one each gesture meant to change.
func TestWebPayloadsFromASummerOccurrenceOfAUTCSeries(t *testing.T) {
	const when = "DTSTART:20270104T233000Z\r\nDTEND:20270105T003000Z\r\n" +
		"RRULE:FREQ=WEEKLY;BYDAY=MO;UNTIL=20271227T233000Z\r\n"
	const exdates = "EXDATE:20270111T233000Z\r\nEXDATE:20270802T233000Z\r\n"
	const moved = "BEGIN:VEVENT\r\nUID:%s\r\nDTSTAMP:20261101T080000Z\r\nRECURRENCE-ID:20270712T233000Z\r\n" +
		"SUMMARY:Arrosage\r\nDTSTART:20270712T200000Z\r\nDTEND:20270712T210000Z\r\nEND:VEVENT\r\n"
	const stamp = "2006-01-02T15:04:05.000Z"
	type occ struct{ start, end string }
	read := func(e *env) []occ {
		var out []occ
		from := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
		for from.Year() < 2029 {
			to := from.AddDate(0, 0, 50)
			for _, o := range e.window(alex, from.Format(time.RFC3339), to.Format(time.RFC3339)) {
				// An occurrence across the edge of two windows comes in both.
				if o := (occ{o.StartAt, o.EndAt}); !slices.Contains(out, o) {
					out = append(out, o)
				}
			}
			from = to
		}
		return out
	}
	const summer = "2027-06-28T23:30:00.000Z"
	// was with the summer occurrence put at start-end (zero values: left out).
	replace := func(was []occ, start, end string) []occ {
		var out []occ
		for _, o := range was {
			if o.start != summer {
				out = append(out, o)
			} else if start != "" {
				out = append(out, occ{start, end})
			}
		}
		return out
	}
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		one  bool
		// The occurrences expected after, from those before.
		want func(was []occ) []occ
		// Lines of the text after; utc: no TZID in it.
		lines []string
		utc   bool
	}{
		{"summer_one_untouched", true, func(was []occ) []occ { return was }, nil, true},
		{"summer_one_title", true, func(was []occ) []occ { return was }, []string{"SUMMARY:Arrosage long"}, true},
		// 02:00 to 03:00 in Paris on 29 June: 00:00Z to 01:00Z.
		{"summer_one_time", true, func(was []occ) []occ {
			return replace(was, "2027-06-29T00:00:00.000Z", "2027-06-29T01:00:00.000Z")
		}, []string{"RECURRENCE-ID:20270628T233000Z"}, false},
		{"summer_one_end", true, func(was []occ) []occ {
			return replace(was, summer, "2027-06-29T01:00:00.000Z")
		}, []string{"RECURRENCE-ID:20270628T233000Z"}, true},
		{"summer_all_title", false, func(was []occ) []occ { return was },
			[]string{"DTSTART:20270104T233000Z", "EXDATE:20270111T233000Z", "RECURRENCE-ID:20270712T233000Z"}, true},
		{"summer_all_end", false, func(was []occ) []occ {
			var out []occ
			for _, o := range was {
				if o.start == "2027-07-12T20:00:00.000Z" {
					out = append(out, o)
					continue
				}
				at, _ := time.Parse(time.RFC3339, o.start)
				out = append(out, occ{o.start, at.Add(90 * time.Minute).Format(stamp)})
			}
			return out
		}, []string{"DTEND:20270105T010000Z", "EXDATE:20270802T233000Z", "RECURRENCE-ID:20270712T233000Z"}, true},
		{"summer_all_last_day", false, func(was []occ) []occ {
			return append(slices.Clone(was), occ{"2028-01-03T23:30:00.000Z", "2028-01-04T00:30:00.000Z"},
				occ{"2028-01-10T23:30:00.000Z", "2028-01-11T00:30:00.000Z"})
		}, []string{"BYDAY=MO;UNTIL=20280110T"}, true},
		// The series moves to Paris at 02:30 on Tuesdays, as typed on the summer
		// occurrence; its exceptions go, as the form warned.
		{"summer_all_time", false, func([]occ) []occ {
			var out []occ
			for d := time.Date(2027, 1, 5, 2, 30, 0, 0, paris); d.Year() == 2027; d = d.AddDate(0, 0, 7) {
				out = append(out, occ{d.UTC().Format(stamp), d.Add(time.Hour).UTC().Format(stamp)})
			}
			return out
		}, []string{"DTSTART;TZID=Europe/Paris:20270105T023000", "BYDAY=TU"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newImportEnv(t)
			if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_calendars SET home_tz = 'Europe/Paris'
				WHERE owner_id = ? AND legacy = 1`, int64(alex)); err != nil {
				t.Fatal(err)
			}
			if _, err := e.put("serie.ics", eventText("web-utc@example.com", when, exdates, moved), addon.SyncPut{}); err != nil {
				t.Fatal(err)
			}
			was := read(e)
			if len(was) != 50 || !slices.Contains(was, occ{summer, "2027-06-29T00:30:00.000Z"}) {
				t.Fatalf("the seed reads wrong: %d occurrences", len(was))
			}
			target := "/events/" + e.idOf("serie.ics")
			if c.one {
				target += "?occurrence=2027-06-28T23:30"
			}
			e.must(alex, http.MethodPatch, target, webPayload(t, c.name), http.StatusOK, nil)
			after := e.textAt("serie.ics")
			if c.utc && strings.Contains(after, "TZID") {
				t.Errorf("the series left UTC:\n%s", after)
			}
			for _, line := range c.lines {
				if !strings.Contains(after, line) {
					t.Errorf("no %q in\n%s", line, after)
				}
			}
			now, want := read(e), c.want(was)
			for _, o := range now {
				if !slices.Contains(want, o) {
					t.Errorf("an occurrence not expected: %v", o)
				}
			}
			for _, o := range want {
				if !slices.Contains(now, o) {
					t.Errorf("an occurrence missing: %v", o)
				}
			}
			if len(now) != len(want) {
				t.Errorf("%d occurrences, want %d", len(now), len(want))
			}
		})
	}
}
