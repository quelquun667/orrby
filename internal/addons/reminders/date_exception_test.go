package reminders

import (
	"bytes"
	"net/http"
	"testing"
	"time"
)

// seriesText is a VTODO from a device: start and due given as lines, then
// the other lines of the main component, then whole extra components.
func seriesText(uid, when string, lines, extra string) []byte {
	return []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Example//Tasks//EN\r\nBEGIN:VTODO\r\nUID:" + uid +
		"\r\nDTSTAMP:20261101T080000Z\r\nSUMMARY:Arroser le jardin\r\n" + when + lines + "END:VTODO\r\n" + extra +
		"END:VCALENDAR\r\n")
}

// TestDateOnlyExceptionOnATimedSeries (#74): an EXDATE or a done
// RECURRENCE-ID of VALUE=DATE on a series with a time names the occurrence
// of that day, on the series' clock (Pacific/Auckland: its midnight is not
// UTC's); on a series of whole days nothing changes; on a day without an
// occurrence it closes nothing. The text stays as the device wrote it.
func TestDateOnlyExceptionOnATimedSeries(t *testing.T) {
	const (
		timed = "DTSTART;TZID=Pacific/Auckland:20270104T090000\r\nDUE;TZID=Pacific/Auckland:20270104T090000\r\n"
		days  = "DTSTART;VALUE=DATE:20270104\r\nDUE;VALUE=DATE:20270104\r\n"
		done  = "BEGIN:VTODO\r\nUID:%s\r\nDTSTAMP:20261101T080000Z\r\nRECURRENCE-ID;VALUE=DATE:20270104\r\n" +
			"SUMMARY:Arroser le jardin\r\nSTATUS:COMPLETED\r\nCOMPLETED:20270103T200000Z\r\nEND:VTODO\r\n"
	)
	for _, c := range []struct {
		name, when, lines, extra string
		date                     string
		clock                    *string
		dueAt                    string
	}{
		// 5 January 09:00 in Auckland (UTC+13) is 4 January 20:00 UTC.
		{"exdate", timed, "RRULE:FREQ=DAILY\r\nEXDATE;VALUE=DATE:20270104\r\n", "", "2027-01-05", clockOf("09:00"),
			"2027-01-04T20:00:00.000Z"},
		{"recurrence-id", timed, "RRULE:FREQ=DAILY\r\n", done, "2027-01-05", clockOf("09:00"), "2027-01-04T20:00:00.000Z"},
		{"two dates in one exdate", timed, "RRULE:FREQ=DAILY\r\nEXDATE;VALUE=DATE:20270104,20270105\r\n", "",
			"2027-01-06", clockOf("09:00"), "2027-01-05T20:00:00.000Z"},
		// Floating: on the clock of the list's zone.
		{"floating", "DTSTART:20270104T090000\r\nDUE:20270104T090000\r\n",
			"RRULE:FREQ=DAILY\r\nEXDATE;VALUE=DATE:20270104\r\n", "", "2027-01-05", clockOf("09:00"), ""},
		// The change of hour in Paris: on 28 March 2027, 02:30 does not exist.
		{"day of the change of hour", "DTSTART;TZID=Europe/Paris:20270327T023000\r\nDUE;TZID=Europe/Paris:20270327T023000\r\n",
			"RRULE:FREQ=DAILY\r\nEXDATE;VALUE=DATE:20270327,20270328\r\n", "", "2027-03-29", clockOf("02:30"),
			"2027-03-29T00:30:00.000Z"},
		{"whole days exdate", days, "RRULE:FREQ=DAILY\r\nEXDATE;VALUE=DATE:20270104\r\n", "", "2027-01-05", nil, ""},
		{"whole days recurrence-id", days, "RRULE:FREQ=DAILY\r\n", done, "2027-01-05", nil, ""},
		// 4 January 2027 is a Monday: the 5th has no occurrence.
		{"exdate without an occurrence", timed, "RRULE:FREQ=WEEKLY\r\nEXDATE;VALUE=DATE:20270105\r\n", "",
			"2027-01-04", clockOf("09:00"), "2027-01-03T20:00:00.000Z"},
		{"recurrence-id without an occurrence", timed, "RRULE:FREQ=WEEKLY\r\n",
			"BEGIN:VTODO\r\nUID:%s\r\nDTSTAMP:20261101T080000Z\r\nRECURRENCE-ID;VALUE=DATE:20270105\r\nSUMMARY:x\r\n" +
				"STATUS:COMPLETED\r\nEND:VTODO\r\n", "2027-01-04", clockOf("09:00"), "2027-01-03T20:00:00.000Z"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			uid := "date-exception@example.com"
			extra := c.extra
			if extra != "" {
				extra = string(bytes.ReplaceAll([]byte(extra), []byte("%s"), []byte(uid)))
			}
			body := seriesText(uid, c.when, c.lines, extra)
			e.mustPut(alex, "plantes.ics", body)
			j := e.jsonOf(alex, "plantes.ics")
			if j.Due == nil || j.Due.Date != c.date || (j.Due.Time == nil) != (c.clock == nil) ||
				c.clock != nil && *j.Due.Time != *c.clock {
				t.Fatalf("due %+v, want %s %v", j.Due, c.date, c.clock)
			}
			if c.dueAt != "" && (j.DueAt == nil || *j.DueAt != c.dueAt) {
				t.Errorf("dueAt %v, want %s", j.DueAt, c.dueAt)
			}
			if it, ok := e.get(alex, "plantes.ics"); !ok || !bytes.Equal(it.Data, body) {
				t.Errorf("the text read back is not the device's")
			}
		})
	}
}

// TestDateOnlyExceptionTicked (#74): ticked in the web, a repeating
// reminder with a time goes to the next occurrence a VALUE=DATE EXDATE
// leaves open, not to the excluded day.
func TestDateOnlyExceptionTicked(t *testing.T) {
	e := newEnv(t)
	body := seriesText("ticked@example.com", "DTSTART;TZID=Pacific/Auckland:20270104T090000\r\n"+
		"DUE;TZID=Pacific/Auckland:20270104T090000\r\n", "RRULE:FREQ=DAILY\r\nEXDATE;VALUE=DATE:20270105\r\n", "")
	e.mustPut(alex, "plantes.ics", body)
	j := e.jsonOf(alex, "plantes.ics")
	if j.Due == nil || j.Due.Date != "2027-01-04" {
		t.Fatalf("due %+v", j.Due)
	}
	e.h.Clock = time.Date(2027, 1, 3, 21, 0, 0, 0, time.UTC) // 4 January 10:00 in Auckland
	var out reminderJSON
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"done":true}`, http.StatusOK, &out)
	if out.Done || out.Due == nil || out.Due.Date != "2027-01-06" || out.Due.Time == nil || *out.Due.Time != "09:00" {
		t.Errorf("ticked: done %v due %+v, want 6 January at 09:00", out.Done, out.Due)
	}
	assertConsistent(t, e.db, alex)
}

// TestDateOnlyOverrideKeptWhenTicked (#74): ticked in the web, a series
// with a time keeps the occurrence changed on its own (RECURRENCE-ID of
// VALUE=DATE) of the day it moves to: only those before it go.
func TestDateOnlyOverrideKeptWhenTicked(t *testing.T) {
	e := newEnv(t)
	body := seriesText("kept@example.com", "DTSTART;TZID=Pacific/Auckland:20270104T090000\r\n"+
		"DUE;TZID=Pacific/Auckland:20270104T090000\r\n", "RRULE:FREQ=DAILY\r\n",
		"BEGIN:VTODO\r\nUID:kept@example.com\r\nDTSTAMP:20261101T080000Z\r\nRECURRENCE-ID;VALUE=DATE:20270105\r\n"+
			"SUMMARY:Arroser le balcon\r\nEND:VTODO\r\n")
	e.mustPut(alex, "plantes.ics", body)
	j := e.jsonOf(alex, "plantes.ics")
	e.h.Clock = time.Date(2027, 1, 3, 21, 0, 0, 0, time.UTC) // 4 January 10:00 in Auckland
	var out reminderJSON
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"done":true}`, http.StatusOK, &out)
	if out.Due == nil || out.Due.Date != "2027-01-05" {
		t.Fatalf("ticked: due %+v, want 5 January", out.Due)
	}
	if it, _ := e.get(alex, "plantes.ics"); !bytes.Contains(it.Data, []byte("RECURRENCE-ID;VALUE=DATE:20270105")) {
		t.Errorf("the occurrence of 5 January changed on its own is gone:\n%s", it.Data)
	}
}

// TestDateOnlyExceptionOnAUTCSeries (#74): on a series written in UTC, a
// VALUE=DATE EXDATE or done RECURRENCE-ID names the occurrence of that day
// in UTC, as the device counts it, though the series is read on the clock
// of the list's zone: in Paris (UTC+1) 23:30Z is 00:30 the next day, in Los
// Angeles (UTC-8) 05:30Z is 21:30 the day before. Ticked, the reminder
// skips the occurrence taken away, not its neighbour. The text stays as the
// device wrote it.
func TestDateOnlyExceptionOnAUTCSeries(t *testing.T) {
	const (
		paris = "DTSTART:20270104T233000Z\r\nDUE:20270104T233000Z\r\n"
		la    = "DTSTART:20270105T053000Z\r\nDUE:20270105T053000Z\r\n"
		done  = "BEGIN:VTODO\r\nUID:%s\r\nDTSTAMP:20261101T080000Z\r\nRECURRENCE-ID;VALUE=DATE:20270104\r\n" +
			"SUMMARY:Arroser le jardin\r\nSTATUS:COMPLETED\r\nCOMPLETED:20270104T200000Z\r\nEND:VTODO\r\n"
	)
	for _, c := range []struct {
		name, home, when, lines, extra string
		dueAt                          string
		tick                           time.Time // zero: not ticked
		next                           string    // dueAt once ticked
	}{
		{"exdate of the 4th", "Europe/Paris", paris, "RRULE:FREQ=DAILY\r\nEXDATE;VALUE=DATE:20270104\r\n", "",
			"2027-01-05T23:30:00.000Z", time.Time{}, ""},
		{"exdate of the 5th", "Europe/Paris", paris, "RRULE:FREQ=DAILY\r\nEXDATE;VALUE=DATE:20270105\r\n", "",
			"2027-01-04T23:30:00.000Z", time.Date(2027, 1, 4, 23, 45, 0, 0, time.UTC), "2027-01-06T23:30:00.000Z"},
		{"recurrence-id", "Europe/Paris", paris, "RRULE:FREQ=DAILY\r\n", done,
			"2027-01-05T23:30:00.000Z", time.Time{}, ""},
		{"west of utc", "America/Los_Angeles", la, "RRULE:FREQ=DAILY\r\nEXDATE;VALUE=DATE:20270105\r\n", "",
			"2027-01-06T05:30:00.000Z", time.Time{}, ""},
		{"west of utc, the next day", "America/Los_Angeles", la, "RRULE:FREQ=DAILY\r\nEXDATE;VALUE=DATE:20270106\r\n", "",
			"2027-01-05T05:30:00.000Z", time.Date(2027, 1, 5, 6, 0, 0, 0, time.UTC), "2027-01-07T05:30:00.000Z"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			uid := "utc-series@example.com"
			e.mustPut(alex, "autre.ics", seriesText("autre@example.com", c.when, "", ""))
			if _, err := e.db.ExecContext(t.Context(), `UPDATE a_reminders_lists SET home_tz = ?
				WHERE owner_id = ? AND legacy = 1`, c.home, int64(alex)); err != nil {
				t.Fatal(err)
			}
			body := seriesText(uid, c.when, c.lines, string(bytes.ReplaceAll([]byte(c.extra), []byte("%s"), []byte(uid))))
			e.mustPut(alex, "plantes.ics", body)
			j := e.jsonOf(alex, "plantes.ics")
			if j.DueAt == nil || *j.DueAt != c.dueAt {
				t.Fatalf("dueAt %v (due %+v), want %s", j.DueAt, j.Due, c.dueAt)
			}
			if it, ok := e.get(alex, "plantes.ics"); !ok || !bytes.Equal(it.Data, body) {
				t.Errorf("the text read back is not the device's")
			}
			if c.tick.IsZero() {
				return
			}
			e.h.Clock = c.tick
			var out reminderJSON
			e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"done":true}`, http.StatusOK, &out)
			if out.Done || out.DueAt == nil || *out.DueAt != c.next {
				t.Errorf("ticked: done %v dueAt %v, want %s", out.Done, out.DueAt, c.next)
			}
			assertConsistent(t, e.db, alex)
		})
	}
}

// TestDateOnlyOverrideKeptWhenTickedOnAUTCSeries (#74): ticked in the web,
// a series written in UTC keeps the occurrence changed on its own
// (RECURRENCE-ID of VALUE=DATE) of the UTC day it moves to: in Paris, the
// DATE 20270105 is the occurrence of 00:30 on the 6th.
func TestDateOnlyOverrideKeptWhenTickedOnAUTCSeries(t *testing.T) {
	e := newEnv(t)
	when := "DTSTART:20270104T233000Z\r\nDUE:20270104T233000Z\r\n"
	e.mustPut(alex, "autre.ics", seriesText("autre@example.com", when, "", ""))
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_reminders_lists SET home_tz = 'Europe/Paris'
		WHERE owner_id = ? AND legacy = 1`, int64(alex)); err != nil {
		t.Fatal(err)
	}
	e.mustPut(alex, "plantes.ics", seriesText("kept-utc@example.com", when, "RRULE:FREQ=DAILY\r\n",
		"BEGIN:VTODO\r\nUID:kept-utc@example.com\r\nDTSTAMP:20261101T080000Z\r\nRECURRENCE-ID;VALUE=DATE:20270105\r\n"+
			"SUMMARY:Arroser le balcon\r\nEND:VTODO\r\n"))
	j := e.jsonOf(alex, "plantes.ics")
	e.h.Clock = time.Date(2027, 1, 4, 23, 45, 0, 0, time.UTC)
	var out reminderJSON
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"done":true}`, http.StatusOK, &out)
	if out.DueAt == nil || *out.DueAt != "2027-01-05T23:30:00.000Z" {
		t.Fatalf("ticked: dueAt %v, want 2027-01-05T23:30:00.000Z", out.DueAt)
	}
	if it, _ := e.get(alex, "plantes.ics"); !bytes.Contains(it.Data, []byte("RECURRENCE-ID;VALUE=DATE:20270105")) {
		t.Errorf("the occurrence changed on its own of the UTC day 5 January is gone:\n%s", it.Data)
	}
}
