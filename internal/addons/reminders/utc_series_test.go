package reminders

import (
	"bytes"
	"net/http"
	"testing"
	"time"
)

// utcDue is the due date of a series a device wrote in UTC: 23:30Z on 4
// January 2027, 00:30 on the 5th in Paris in winter, 01:30 in summer.
const utcDue = "DTSTART:20270104T233000Z\r\nDUE:20270104T233000Z\r\n"

// parisEnv is an environment whose default list lives in Europe/Paris, as
// the page sets it (homeTz).
func parisEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.mustPut(alex, "autre.ics", seriesText("autre@example.com", "DUE:20270310T083000Z\r\n", "", ""))
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_reminders_lists SET home_tz = 'Europe/Paris'
		WHERE owner_id = ? AND legacy = 1`, int64(alex)); err != nil {
		t.Fatal(err)
	}
	return e
}

// rowCols are the columns of a reminder a test reads.
type rowCols struct {
	due, tz       string
	dueAt         int64
	aDay, aMonth  int
	rule          string
	revision      int64
	updated       int64
	text          string
	repeat, shape string
}

// rowOf reads the columns of the reminder at href.
func (e *env) rowOf(href string) rowCols {
	e.t.Helper()
	var r rowCols
	if err := e.db.QueryRowContext(e.t.Context(), `SELECT coalesce(due_local, ''), tz, coalesce(due_at, 0), anchor_day,
		anchor_month, coalesce(rule, ''), revision, updated_at, CAST(ical AS TEXT), repeat, shape
		FROM a_reminders_reminders WHERE href = ?`, href).Scan(&r.due, &r.tz, &r.dueAt, &r.aDay, &r.aMonth, &r.rule,
		&r.revision, &r.updated, &r.text, &r.repeat, &r.shape); err != nil {
		e.t.Fatalf("%s: %v", href, err)
	}
	return r
}

// TestUTCSeriesReadAsInstants (R1, #135): a series a device wrote in UTC
// repeats on UTC's clock, as RFC 5545 says: 23:30Z all year (00:30 in
// Paris in winter, 01:30 in summer), the EXDATE of 30 June 23:30Z closes
// the occurrence of 1 July in Paris, and a tick in the web goes to the next
// occurrence at 23:30Z, in summer too. The 1.13 reading gave 22:30Z in
// summer, and left 1 July open.
func TestUTCSeriesReadAsInstants(t *testing.T) {
	e := parisEnv(t)
	e.mustPut(alex, "plantes.ics", seriesText("utc-season@example.com", utcDue,
		"RRULE:FREQ=DAILY;COUNT=200\r\nEXDATE:20270630T233000Z\r\n", ""))
	j := e.jsonOf(alex, "plantes.ics")
	if j.DueAt == nil || *j.DueAt != "2027-01-04T23:30:00.000Z" {
		t.Fatalf("first dueAt %v, want 2027-01-04T23:30:00.000Z", j.DueAt)
	}
	if j.Due == nil || j.Due.Date != "2027-01-04" || j.Due.Time == nil || *j.Due.Time != "23:30" || j.Due.TZ != "UTC" {
		t.Errorf("due %+v, want 2027-01-04 23:30 UTC", j.Due)
	}
	if r := e.rowOf("plantes.ics"); r.due != "2027-01-04T23:30" || r.tz != "UTC" || r.aDay != 4 || r.aMonth != 1 {
		t.Errorf("columns %+v, want 2027-01-04T23:30 UTC, anchors 4/1", r)
	}
	for _, c := range []struct {
		now  time.Time
		next string
	}{
		{time.Date(2027, 6, 28, 23, 0, 0, 0, time.UTC), "2027-06-28T23:30:00.000Z"},
		{time.Date(2027, 6, 29, 23, 0, 0, 0, time.UTC), "2027-06-29T23:30:00.000Z"},
		// 30 June 23:30Z (1 July 01:30 in Paris) is taken away by the device.
		{time.Date(2027, 6, 30, 23, 0, 0, 0, time.UTC), "2027-07-01T23:30:00.000Z"},
		{time.Date(2027, 7, 1, 23, 0, 0, 0, time.UTC), "2027-07-02T23:30:00.000Z"},
	} {
		e.h.Clock = c.now
		var out reminderJSON
		e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"done":true}`, http.StatusOK, &out)
		if out.Done || out.DueAt == nil || *out.DueAt != c.next {
			t.Errorf("ticked at %s: done %v dueAt %v, want %s", c.now.Format(time.RFC3339), out.Done, out.DueAt, c.next)
		}
	}
	assertConsistent(t, e.db, alex)

	// Winter: the same UTC time, 00:30 in Paris.
	w := parisEnv(t)
	w.mustPut(alex, "plantes.ics", seriesText("utc-winter@example.com", utcDue, "RRULE:FREQ=DAILY\r\n", ""))
	jw := w.jsonOf(alex, "plantes.ics")
	w.h.Clock = time.Date(2027, 1, 5, 23, 0, 0, 0, time.UTC)
	var out reminderJSON
	w.must(alex, http.MethodPatch, "/reminders/"+jw.ID, `{"done":true}`, http.StatusOK, &out)
	if out.DueAt == nil || *out.DueAt != "2027-01-05T23:30:00.000Z" {
		t.Errorf("ticked in winter: dueAt %v, want 2027-01-05T23:30:00.000Z", out.DueAt)
	}
	if it, _ := w.get(alex, "plantes.ics"); !containsLine(it.Data, "DUE:20270105T233000Z") {
		t.Errorf("the due date ticked is not written in UTC:\n%s", it.Data)
	}
}

// TestUTCOnceUnchanged (R2, #135): a reminder that does not repeat, due at
// a UTC time, keeps the columns 1.13.1 gave it (v1140 seed, unique.ics):
// its instant on the list's clock. A TZID series keeps them too.
func TestUTCOnceUnchanged(t *testing.T) {
	e := parisEnv(t)
	e.mustPut(alex, "unique.ics", seriesText("utc-once@example.com", "DUE:20270705T233000Z\r\n", "", ""))
	if r := e.rowOf("unique.ics"); r.due != "2027-07-06T01:30" || r.tz != "Europe/Paris" || r.dueAt != 1814830200000 ||
		r.aDay != 6 || r.aMonth != 7 || r.repeat != "none" {
		t.Errorf("unique: %+v, want 2027-07-06T01:30 Europe/Paris 1814830200000 anchors 6/7", r)
	}
	e.mustPut(alex, "zone.ics", seriesText("tzid-series@example.com",
		"DTSTART;TZID=Europe/Paris:20270104T083000\r\nDUE;TZID=Europe/Paris:20270104T083000\r\n", "RRULE:FREQ=WEEKLY\r\n", ""))
	if r := e.rowOf("zone.ics"); r.due != "2027-01-04T08:30" || r.tz != "Europe/Paris" || r.dueAt != 1799047800000 ||
		r.rule != `{"freq":"weekly","interval":1,"days":[1],"wkst":1}` {
		t.Errorf("zone: %+v", r)
	}
}

// containsLine reports a content line of text, whole.
func containsLine(text []byte, line string) bool {
	return bytes.Contains(text, []byte("\r\n"+line+"\r\n"))
}

// TestUTCRuleAddedAndRemoved (R3, #135): Orrby never makes a series
// written in UTC. A rule added in the web to a reminder due at a UTC time
// writes its DUE and DTSTART in the TZID of its zone, with its VTIMEZONE,
// at the same instant; the rule taken away from a series written in UTC
// leaves a reminder due at that instant on the list's clock, its text
// still in UTC.
func TestUTCRuleAddedAndRemoved(t *testing.T) {
	e := parisEnv(t)
	e.mustPut(alex, "unique.ics", seriesText("utc-once@example.com",
		"DTSTART:20270705T233000Z\r\nDUE:20270705T233000Z\r\n", "", ""))
	j := e.jsonOf(alex, "unique.ics")
	var out reminderJSON
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"repeat":"daily"}`, http.StatusOK, &out)
	if out.DueAt == nil || *out.DueAt != "2027-07-05T23:30:00.000Z" || out.Due == nil || out.Due.TZ != "Europe/Paris" ||
		out.Due.Time == nil || *out.Due.Time != "01:30" {
		t.Errorf("rule added: dueAt %v due %+v, want 01:30 Europe/Paris", out.DueAt, out.Due)
	}
	it, _ := e.get(alex, "unique.ics")
	for _, line := range []string{"DUE;TZID=Europe/Paris:20270706T013000", "DTSTART;TZID=Europe/Paris:20270706T013000",
		"BEGIN:VTIMEZONE", "TZID:Europe/Paris", "RRULE:FREQ=DAILY"} {
		if !containsLine(it.Data, line) {
			t.Errorf("rule added: no %s in\n%s", line, it.Data)
		}
	}
	if bytes.Contains(it.Data, []byte("T233000Z")) {
		t.Errorf("rule added: a UTC due date is left:\n%s", it.Data)
	}

	e.mustPut(alex, "plantes.ics", seriesText("utc-series@example.com", utcDue, "RRULE:FREQ=DAILY\r\n", ""))
	js := e.jsonOf(alex, "plantes.ics")
	e.must(alex, http.MethodPatch, "/reminders/"+js.ID, `{"repeat":"none"}`, http.StatusOK, &out)
	if out.DueAt == nil || *out.DueAt != "2027-01-04T23:30:00.000Z" || out.Due == nil || out.Due.TZ != "Europe/Paris" ||
		out.Due.Date != "2027-01-05" || out.Due.Time == nil || *out.Due.Time != "00:30" {
		t.Errorf("rule removed: dueAt %v due %+v, want 2027-01-05 00:30 Europe/Paris", out.DueAt, out.Due)
	}
	if r := e.rowOf("plantes.ics"); r.tz != "Europe/Paris" || r.due != "2027-01-05T00:30" || r.repeat != "none" {
		t.Errorf("rule removed: columns %+v", r)
	}
	it, _ = e.get(alex, "plantes.ics")
	if !containsLine(it.Data, "DUE:20270104T233000Z") || bytes.Contains(it.Data, []byte("RRULE")) {
		t.Errorf("rule removed: text\n%s", it.Data)
	}
	assertConsistent(t, e.db, alex)
}

// TestUTCSeriesLinkedDetail (R5, #135): a file linked to a series written
// in UTC shows its due date on the clock of its list (00:30 in Paris),
// not on UTC's; a reminder of another zone keeps its own wall clock.
func TestUTCSeriesLinkedDetail(t *testing.T) {
	e := parisEnv(t)
	e.mustPut(alex, "plantes.ics", seriesText("utc-series@example.com", utcDue, "RRULE:FREQ=DAILY\r\n", ""))
	e.mustPut(alex, "zone.ics", seriesText("tzid-series@example.com",
		"DTSTART;TZID=America/New_York:20270104T083000\r\nDUE;TZID=America/New_York:20270104T083000\r\n",
		"RRULE:FREQ=WEEKLY\r\n", ""))
	utc, ny := e.jsonOf(alex, "plantes.ics").ID, e.jsonOf(alex, "zone.ics").ID
	objs, err := e.a.LinkedObjects(t.Context(), alex, []string{utc, ny})
	if err != nil {
		t.Fatal(err)
	}
	if got := objs[utc].Detail; got != "2027-01-05 00:30" {
		t.Errorf("UTC series: detail %q, want 2027-01-05 00:30", got)
	}
	if got := objs[ny].Detail; got != "2027-01-04 08:30" {
		t.Errorf("New York series: detail %q, want 2027-01-04 08:30", got)
	}
}
