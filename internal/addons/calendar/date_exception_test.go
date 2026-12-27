package calendar

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// eventText is a VEVENT from a device: its time lines and its other lines,
// then whole extra components (with %s for the UID).
func eventText(uid, when, lines, extra string) []byte {
	return []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Example//Calendar//EN\r\nBEGIN:VEVENT\r\nUID:" + uid +
		"\r\nDTSTAMP:20261101T080000Z\r\nSUMMARY:Arrosage\r\n" + when + lines + "END:VEVENT\r\n" +
		strings.ReplaceAll(extra, "%s", uid) + "END:VCALENDAR\r\n")
}

// TestDateOnlyExceptionOnATimedSeries (#74): an EXDATE or a RECURRENCE-ID
// of VALUE=DATE on a series with a time names the occurrence of that day on
// the series' clock (Pacific/Auckland: its midnight is not UTC's), in the
// occurrences of the web; on a series of whole days nothing changes; on a
// day without an occurrence it touches nothing. The text stays as the
// device wrote it.
func TestDateOnlyExceptionOnATimedSeries(t *testing.T) {
	const (
		timed = "DTSTART;TZID=Pacific/Auckland:20270104T090000\r\nDTEND;TZID=Pacific/Auckland:20270104T100000\r\n"
		days  = "DTSTART;VALUE=DATE:20270104\r\nDTEND;VALUE=DATE:20270105\r\n"
		moved = "BEGIN:VEVENT\r\nUID:%s\r\nDTSTAMP:20261101T080000Z\r\nRECURRENCE-ID;VALUE=DATE:20270106\r\n" +
			"SUMMARY:Arrosage tardif\r\nDTSTART;TZID=Pacific/Auckland:20270106T140000\r\n" +
			"DTEND;TZID=Pacific/Auckland:20270106T150000\r\nEND:VEVENT\r\n"
		cancelled = "BEGIN:VEVENT\r\nUID:%s\r\nDTSTAMP:20261101T080000Z\r\nRECURRENCE-ID;VALUE=DATE:20270106\r\n" +
			"SUMMARY:Arrosage\r\nSTATUS:CANCELLED\r\nDTSTART;TZID=Pacific/Auckland:20270106T090000\r\n" +
			"DTEND;TZID=Pacific/Auckland:20270106T100000\r\nEND:VEVENT\r\n"
	)
	for _, c := range []struct {
		name, when, lines, extra string
		want                     []string // the starts shown, "date time title"
	}{
		{"exdate", timed, "RRULE:FREQ=DAILY;COUNT=4\r\nEXDATE;VALUE=DATE:20270105\r\n", "",
			[]string{"2027-01-04 09:00 Arrosage", "2027-01-06 09:00 Arrosage", "2027-01-07 09:00 Arrosage"}},
		{"recurrence-id moved", timed, "RRULE:FREQ=DAILY;COUNT=4\r\n", moved,
			[]string{"2027-01-04 09:00 Arrosage", "2027-01-05 09:00 Arrosage", "2027-01-06 14:00 Arrosage tardif",
				"2027-01-07 09:00 Arrosage"}},
		{"recurrence-id cancelled", timed, "RRULE:FREQ=DAILY;COUNT=4\r\n", cancelled,
			[]string{"2027-01-04 09:00 Arrosage", "2027-01-05 09:00 Arrosage", "2027-01-07 09:00 Arrosage"}},
		{"whole days", days, "RRULE:FREQ=DAILY;COUNT=4\r\nEXDATE;VALUE=DATE:20270105\r\n", "",
			[]string{"2027-01-04 00:00 Arrosage", "2027-01-06 00:00 Arrosage", "2027-01-07 00:00 Arrosage"}},
		// 4 January 2027 is a Monday: the 5th has no occurrence.
		{"exdate without an occurrence", timed, "RRULE:FREQ=WEEKLY;COUNT=2\r\nEXDATE;VALUE=DATE:20270105\r\n", "",
			[]string{"2027-01-04 09:00 Arrosage", "2027-01-11 09:00 Arrosage"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			body := eventText("date-exception@example.com", c.when, c.lines, c.extra)
			if _, err := e.put("arrosage.ics", body, addon.SyncPut{}); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, o := range e.window(alex, "2027-01-01T00:00:00Z", "2027-01-20T00:00:00Z") {
				got = append(got, o.Start.Date+" "+o.Start.Time+" "+o.Title)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("occurrences %q, want %q", got, c.want)
			}
			var text []byte
			if err := e.a.Get(t.Context(), alex, "events", []string{"arrosage.ics"}, true, func(it addon.SyncItem) error {
				text = it.Data
				return nil
			}); err != nil || !bytes.Equal(text, body) {
				t.Errorf("the text read back is not the device's (%v)", err)
			}
		})
	}
}

// TestDateOnlyExceptionInATimeRange (#74): a calendar-query on the day a
// VALUE=DATE EXDATE takes away, in Auckland, does not answer the series;
// on the day before (a kept occurrence) it does.
func TestDateOnlyExceptionInATimeRange(t *testing.T) {
	e := newEnv(t)
	body := eventText("range@example.com", "DTSTART;TZID=Pacific/Auckland:20270104T090000\r\n"+
		"DTEND;TZID=Pacific/Auckland:20270104T100000\r\n", "RRULE:FREQ=DAILY;COUNT=2\r\nEXDATE;VALUE=DATE:20270105\r\n", "")
	if _, err := e.put("range.ics", body, addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	auckland, err := time.LoadLocation("Pacific/Auckland")
	if err != nil {
		t.Fatal(err)
	}
	query := func(day int) []string {
		r := addon.SyncRange{Start: time.Date(2027, 1, day, 0, 0, 0, 0, auckland),
			End: time.Date(2027, 1, day+1, 0, 0, 0, 0, auckland)}
		var out []string
		if err := e.a.Query(t.Context(), alex, "events", addon.SyncQuery{Range: &r}, false, func(it addon.SyncItem) error {
			out = append(out, it.Href)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := query(5); len(got) != 0 {
		t.Errorf("the day taken away answers %v", got)
	}
	if got := query(4); !slices.Equal(got, []string{"range.ics"}) {
		t.Errorf("the day kept answers %v", got)
	}
}

// TestDateOnlyExceptionOnAUTCSeries (#74): on a series written in UTC, a
// VALUE=DATE EXDATE or RECURRENCE-ID names the occurrence of that day in
// UTC, as the device counts it, though the series is read on the clock of
// the calendar's zone: in Paris (UTC+1) 23:30Z is 00:30 the next day, in
// Los Angeles (UTC-8) 05:30Z is 21:30 the day before. Sent by a device or
// imported from a file that names its zone, the same occurrences show. The
// text stays as the device wrote it.
func TestDateOnlyExceptionOnAUTCSeries(t *testing.T) {
	const (
		paris = "DTSTART:20270104T233000Z\r\nDTEND:20270105T003000Z\r\nRRULE:FREQ=DAILY;COUNT=4\r\n"
		la    = "DTSTART:20270105T053000Z\r\nDTEND:20270105T063000Z\r\nRRULE:FREQ=DAILY;COUNT=3\r\n"
		moved = "BEGIN:VEVENT\r\nUID:%s\r\nDTSTAMP:20261101T080000Z\r\nRECURRENCE-ID;VALUE=DATE:20270104\r\n" +
			"SUMMARY:Arrosage tardif\r\nDTSTART:20270105T080000Z\r\nDTEND:20270105T090000Z\r\nEND:VEVENT\r\n"
	)
	for _, c := range []struct {
		name, home, when, lines, extra string
		imported                       bool
		// want: the starts shown, "date time title", on UTC's clock: the
		// series repeats there (RFC 5545, 3.3.5 and 3.8.5.3; #135).
		want []string
	}{
		{"exdate of the 4th", "Europe/Paris", paris, "EXDATE;VALUE=DATE:20270104\r\n", "", false,
			[]string{"2027-01-05 23:30 Arrosage", "2027-01-06 23:30 Arrosage", "2027-01-07 23:30 Arrosage"}},
		{"exdate of the 5th", "Europe/Paris", paris, "EXDATE;VALUE=DATE:20270105\r\n", "", false,
			[]string{"2027-01-04 23:30 Arrosage", "2027-01-06 23:30 Arrosage", "2027-01-07 23:30 Arrosage"}},
		{"recurrence-id moved", "Europe/Paris", paris, "", moved, false,
			[]string{"2027-01-05 08:00 Arrosage tardif", "2027-01-05 23:30 Arrosage", "2027-01-06 23:30 Arrosage",
				"2027-01-07 23:30 Arrosage"}},
		{"west of utc", "America/Los_Angeles", la, "EXDATE;VALUE=DATE:20270105\r\n", "", false,
			[]string{"2027-01-06 05:30 Arrosage", "2027-01-07 05:30 Arrosage"}},
		{"imported exdate", "Europe/Paris", paris, "EXDATE;VALUE=DATE:20270105\r\n", "", true,
			[]string{"2027-01-04 23:30 Arrosage", "2027-01-06 23:30 Arrosage", "2027-01-07 23:30 Arrosage"}},
		{"imported recurrence-id", "Europe/Paris", paris, "", moved, true,
			[]string{"2027-01-05 08:00 Arrosage tardif", "2027-01-05 23:30 Arrosage", "2027-01-06 23:30 Arrosage",
				"2027-01-07 23:30 Arrosage"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newImportEnv(t)
			if _, err := e.put("autre.ics", eventText("autre@example.com", c.when, "", ""), addon.SyncPut{}); err != nil {
				t.Fatal(err)
			}
			if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_calendars SET home_tz = ?
				WHERE owner_id = ? AND legacy = 1`, c.home, int64(alex)); err != nil {
				t.Fatal(err)
			}
			if err := e.a.Delete(t.Context(), alex, "events", "autre.ics", nil); err != nil {
				t.Fatal(err)
			}
			body := eventText("utc-series@example.com", c.when, c.lines, c.extra)
			if c.imported {
				file := strings.Replace(string(body), "VERSION:2.0\r\n", "VERSION:2.0\r\nX-WR-TIMEZONE:"+c.home+"\r\n", 1)
				if res := e.importFile(alex, "merge", file, 200); res.Added != 1 {
					t.Fatalf("import = %+v", res)
				}
			} else if _, err := e.put("arrosage.ics", body, addon.SyncPut{}); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, o := range e.window(alex, "2027-01-01T00:00:00Z", "2027-01-20T00:00:00Z") {
				got = append(got, o.Start.Date+" "+o.Start.Time+" "+o.Title)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("occurrences %q, want %q", got, c.want)
			}
			if !c.imported && e.textAt("arrosage.ics") != string(body) {
				t.Errorf("the text read back is not the device's")
			}
		})
	}
}
