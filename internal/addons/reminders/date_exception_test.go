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
		"\r\nDTSTAMP:20261101T080000Z\r\nSUMMARY:Arroser les plantes\r\n" + when + lines + "END:VTODO\r\n" + extra +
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
			"SUMMARY:Arroser les plantes\r\nSTATUS:COMPLETED\r\nCOMPLETED:20270103T200000Z\r\nEND:VTODO\r\n"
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
