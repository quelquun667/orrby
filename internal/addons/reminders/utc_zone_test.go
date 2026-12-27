package reminders

import (
	"bytes"
	"net/http"
	"regexp"
	"testing"
)

// utcTime is a DUE or a DTSTART written in UTC.
var utcTime = regexp.MustCompile(`\r\n(DUE|DTSTART):\d{8}T\d{6}Z\r\n`)

// TestUTCSeriesGivenAnotherZone (#135): the web sends the zone of the
// browser when the date or the time of a reminder changes. A series
// written in UTC given another zone leaves UTC's clock: its DUE and its
// DTSTART are written in the TZID of that zone, with its VTIMEZONE, and its
// UNTIL keeps its moment (TestUTCUntilOfASeriesLeavingUTC); the change reads back (it answered 500).
// Given "UTC", the series stays as written, on UTC's clock.
func TestUTCSeriesGivenAnotherZone(t *testing.T) {
	for _, c := range []struct {
		name, rule, body string
		date, clock, tz  string
		dueAt            string
		lines            []string
	}{
		{name: "web time change sends the browser zone", rule: "RRULE:FREQ=DAILY;COUNT=200\r\n",
			body: `{"title":"Arroser le jardin","note":"","due":{"date":"2027-01-05","time":"02:00","tz":"Europe/Paris"},"homeTz":"Europe/Paris"}`,
			date: "2027-01-05", clock: "02:00", tz: "Europe/Paris", dueAt: "2027-01-05T01:00:00.000Z",
			lines: []string{"DUE;TZID=Europe/Paris:20270105T020000", "DTSTART;TZID=Europe/Paris:20270105T020000",
				"BEGIN:VTIMEZONE", "TZID:Europe/Paris", "RRULE:FREQ=DAILY;COUNT=200"}},
		{name: "date changed, same time (web)", rule: "RRULE:FREQ=DAILY;COUNT=200\r\n",
			body: `{"title":"Arroser le jardin","note":"","due":{"date":"2027-01-06","time":"23:30","tz":"Europe/Paris"},"homeTz":"Europe/Paris"}`,
			date: "2027-01-06", clock: "23:30", tz: "Europe/Paris", dueAt: "2027-01-06T22:30:00.000Z",
			lines: []string{"DUE;TZID=Europe/Paris:20270106T233000", "DTSTART;TZID=Europe/Paris:20270106T233000",
				"BEGIN:VTIMEZONE", "TZID:Europe/Paris"}},
		{name: "an UNTIL ends the last day of the new zone when the time changes", rule: "RRULE:FREQ=DAILY;UNTIL=20270110T235959Z\r\n",
			body: `{"due":{"date":"2027-01-05","time":"02:00","tz":"Europe/Paris"}}`,
			date: "2027-01-05", clock: "02:00", tz: "Europe/Paris", dueAt: "2027-01-05T01:00:00.000Z",
			lines: []string{"DUE;TZID=Europe/Paris:20270105T020000", "RRULE:FREQ=DAILY;UNTIL=20270111T225959Z"}},
		{name: "UTC keeps the series on UTC's clock", rule: "RRULE:FREQ=DAILY;COUNT=200\r\n",
			body: `{"due":{"date":"2027-01-05","time":"02:00","tz":"UTC"}}`,
			date: "2027-01-05", clock: "02:00", tz: "UTC", dueAt: "2027-01-05T02:00:00.000Z",
			lines: []string{"DUE:20270105T020000Z", "DTSTART:20270105T020000Z", "RRULE:FREQ=DAILY;COUNT=200"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := parisEnv(t)
			e.mustPut(alex, "p.ics", seriesText("u@example.com", utcDue, c.rule, ""))
			j := e.jsonOf(alex, "p.ics")
			var out reminderJSON
			e.must(alex, http.MethodPatch, "/reminders/"+j.ID, c.body, http.StatusOK, &out)
			if out.DueAt == nil || *out.DueAt != c.dueAt || out.Due == nil || out.Due.Date != c.date ||
				out.Due.Time == nil || *out.Due.Time != c.clock || out.Due.TZ != c.tz {
				t.Errorf("answered dueAt %v due %+v, want %s %s %s (%s)", out.DueAt, out.Due, c.date, c.clock, c.tz, c.dueAt)
			}
			if r := e.rowOf("p.ics"); r.tz != c.tz || r.due != c.date+"T"+c.clock || r.repeat != "daily" {
				t.Errorf("columns %+v", r)
			}
			it, _ := e.get(alex, "p.ics")
			for _, line := range c.lines {
				if !containsLine(it.Data, line) {
					t.Errorf("no %s in\n%s", line, it.Data)
				}
			}
			if c.tz != "UTC" && utcTime.Match(it.Data) {
				t.Errorf("a UTC time is left:\n%s", it.Data)
			}
			if c.tz == "UTC" && bytes.Contains(it.Data, []byte("TZID")) {
				t.Errorf("a TZID is written:\n%s", it.Data)
			}
			assertConsistent(t, e.db, alex)
		})
	}
}

// TestLinkedDetailOfAReminderAloneInUTC (#135): only a series written in
// UTC is shown on the clock of its list; a reminder alone whose zone is UTC
// (a TZID=UTC) keeps the line of 1.13, its author's wall clock.
func TestLinkedDetailOfAReminderAloneInUTC(t *testing.T) {
	e := parisEnv(t)
	e.mustPut(alex, "once.ics", seriesText("once@example.com", "DUE;TZID=UTC:20270704T233000\r\n", "", ""))
	if r := e.rowOf("once.ics"); r.tz != "UTC" || r.due != "2027-07-04T23:30" || r.repeat != "none" {
		t.Fatalf("columns %+v", r)
	}
	id := e.jsonOf(alex, "once.ics").ID
	objs, err := e.a.LinkedObjects(t.Context(), alex, []string{id})
	if err != nil {
		t.Fatal(err)
	}
	if got := objs[id].Detail; got != "2027-07-04 23:30" {
		t.Errorf("reminder alone in UTC: detail %q, want 2027-07-04 23:30", got)
	}
}

// TestUTCSeriesOfRDATEOnly (#135): a series written in UTC made of RDATE
// alone is a series too (RFC 5545, 3.8.5.2): its columns are on UTC's clock.
func TestUTCSeriesOfRDATEOnly(t *testing.T) {
	e := parisEnv(t)
	e.mustPut(alex, "rdate.ics", seriesText("rdate@example.com", utcDue, "RDATE:20270705T233000Z\r\n", ""))
	if r := e.rowOf("rdate.ics"); r.tz != "UTC" || r.due != "2027-01-04T23:30" || r.dueAt != 1799105400000 {
		t.Errorf("columns %+v, want 2027-01-04T23:30 UTC", r)
	}
}

// TestUTCListRepeatAdded (#135): in a list whose zone is UTC, a rule added
// to a reminder due at a UTC time keeps its Z: the series reads on UTC's
// clock, the list's, and no TZID=UTC is written.
func TestUTCListRepeatAdded(t *testing.T) {
	e := parisEnv(t)
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_reminders_lists SET home_tz = 'UTC' WHERE owner_id = ?`, int64(alex)); err != nil {
		t.Fatal(err)
	}
	e.mustPut(alex, "unique.ics", seriesText("utc-once@example.com", "DTSTART:20270705T233000Z\r\nDUE:20270705T233000Z\r\n", "", ""))
	var out reminderJSON
	e.must(alex, http.MethodPatch, "/reminders/"+e.jsonOf(alex, "unique.ics").ID, `{"repeat":"daily"}`, http.StatusOK, &out)
	it, _ := e.get(alex, "unique.ics")
	for _, line := range []string{"DUE:20270705T233000Z", "DTSTART:20270705T233000Z", "RRULE:FREQ=DAILY"} {
		if !containsLine(it.Data, line) {
			t.Errorf("no %s in\n%s", line, it.Data)
		}
	}
	if bytes.Contains(it.Data, []byte("TZID")) {
		t.Errorf("a TZID is written:\n%s", it.Data)
	}
	if r := e.rowOf("unique.ics"); r.tz != "UTC" || r.due != "2027-07-05T23:30" || r.repeat != "daily" {
		t.Errorf("columns %+v", r)
	}
}

// TestUTCSeriesMadeDateOnlyAndUnrepeated (#135): a series written in UTC
// whose rule is taken away and whose time is taken away keeps the date the
// form asks; it is not moved to the clock of its list (New York: the 4th).
func TestUTCSeriesMadeDateOnlyAndUnrepeated(t *testing.T) {
	e := parisEnv(t)
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_reminders_lists SET home_tz = 'America/New_York' WHERE owner_id = ?`,
		int64(alex)); err != nil {
		t.Fatal(err)
	}
	e.mustPut(alex, "p.ics", seriesText("u@example.com", utcDue, "RRULE:FREQ=DAILY\r\n", ""))
	var out reminderJSON
	e.must(alex, http.MethodPatch, "/reminders/"+e.jsonOf(alex, "p.ics").ID,
		`{"due":{"date":"2027-01-05","time":null,"tz":"UTC"},"repeat":"none"}`, http.StatusOK, &out)
	if out.Due == nil || out.Due.Date != "2027-01-05" || out.Due.Time != nil {
		t.Errorf("answered due %+v, want 2027-01-05 without a time", out.Due)
	}
	if r := e.rowOf("p.ics"); r.due != "2027-01-05" || r.repeat != "none" {
		t.Errorf("columns %+v", r)
	}
	it, _ := e.get(alex, "p.ics")
	if !containsLine(it.Data, "DUE;VALUE=DATE:20270105") || bytes.Contains(it.Data, []byte("RRULE")) {
		t.Errorf("text:\n%s", it.Data)
	}
}
