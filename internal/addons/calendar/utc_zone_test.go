package calendar

import (
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// utcEnv is an environment whose calendar is on UTC's clock (a server
// installed in a VM set to UTC).
func utcEnv(t *testing.T) *env {
	t.Helper()
	e := parisEnv(t)
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_calendars SET home_tz = 'UTC'
		WHERE owner_id = ? AND legacy = 1`, int64(alex)); err != nil {
		t.Fatal(err)
	}
	return e
}

// TestUTCCalendarRepeatAdded (#135): in a calendar whose zone is UTC, a
// repeat added to an event alone written in UTC keeps its Z: the series
// reads on UTC's clock, the clock of its calendar, so nothing moves. A
// TZID=UTC without its VTIMEZONE (RFC 5545, 3.2.19) is never written.
func TestUTCCalendarRepeatAdded(t *testing.T) {
	e := utcEnv(t)
	if _, err := e.put("once.ics", eventText("once@example.com", "DTSTART:20270704T233000Z\r\nDTEND:20270705T003000Z\r\n",
		"", ""), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	var got eventJSON
	e.must(alex, http.MethodPatch, "/events/"+e.idOf("once.ics"), `{"repeat":"daily"}`, http.StatusOK, &got)
	text := e.textAt("once.ics")
	if !strings.Contains(text, "\r\nDTSTART:20270704T233000Z\r\n") || !strings.Contains(text, "\r\nDTEND:20270705T003000Z\r\n") ||
		!strings.Contains(text, "RRULE:FREQ=DAILY") || strings.Contains(text, "TZID") {
		t.Errorf("text:\n%s", text)
	}
	if got.TZ != "UTC" || got.StartAt != "2027-07-04T23:30:00.000Z" {
		t.Errorf("answered %s %s", got.TZ, got.StartAt)
	}
	wantColumns(t, e.columns("once.ics", "tz", "start_local", "end_local", "repeat"), map[string]string{
		"tz": "UTC", "start_local": "2027-07-04T23:30", "end_local": "2027-07-05T00:30", "repeat": "daily"})
}

// TestWhenOfAnEventAloneInUTC (#135): only a series written in UTC is shown
// on its calendar's clock; an event alone whose zone is UTC (a TZID=UTC
// from Outlook) keeps the line of 1.13, its author's wall clock.
func TestWhenOfAnEventAloneInUTC(t *testing.T) {
	e := parisEnv(t)
	if _, err := e.put("once.ics", eventText("once@example.com",
		"DTSTART;TZID=UTC:20270704T233000\r\nDTEND;TZID=UTC:20270705T003000\r\n", "", ""), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	wantColumns(t, e.columns("once.ics", "tz", "start_local", "repeat"), map[string]string{
		"tz": "UTC", "start_local": "2027-07-04T23:30", "repeat": "none"})
	id := e.idOf("once.ics")
	linked, err := e.a.LinkedObjects(t.Context(), alex, []string{id})
	if err != nil {
		t.Fatal(err)
	}
	if got := linked[id].Detail; got != "2027-07-04 23:30" {
		t.Errorf("linked event alone in UTC: %q, want 2027-07-04 23:30", got)
	}
	hits, err := e.a.Search(t.Context(), alex, "Arrosage", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Snippet != "2027-07-04 23:30" {
		t.Errorf("search: %+v, want 2027-07-04 23:30", hits)
	}
}

// TestUTCSeriesOfRDATEOnly (#135): a series written in UTC made of RDATE
// alone is a series too (RFC 5545, 3.8.5.2): it reads on UTC's clock, its
// columns in UTC, and the grid shows its start on UTC's clock (Orrby shows
// an RDATE outside its subset of rules at its start alone).
func TestUTCSeriesOfRDATEOnly(t *testing.T) {
	e := parisEnv(t)
	if _, err := e.put("rdate.ics", eventText("rdate@example.com",
		"DTSTART:20270104T233000Z\r\nDTEND:20270105T003000Z\r\nRDATE:20270705T233000Z\r\n", "", ""), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	wantColumns(t, e.columns("rdate.ics", "tz", "start_local", "end_local", "start_at"), map[string]string{
		"tz": "UTC", "start_local": "2027-01-04T23:30", "end_local": "2027-01-05T00:30", "start_at": "1799105400000"})
	got := e.startsAt("2027-01-04T00:00:00Z", "2027-01-06T00:00:00Z", "Arrosage")
	if len(got) != 1 || got[0] != "2027-01-04T23:30:00.000Z UTC 23:30" {
		t.Errorf("grid: %q, want 2027-01-04T23:30:00.000Z UTC 23:30", got)
	}
}

// TestUTCSeriesMadeWholeDays (#135): a series written in UTC, with an
// occurrence moved, made a series of whole days in the form: its days are
// written as dates, the moved occurrence goes with its old start, and the
// change reads back.
func TestUTCSeriesMadeWholeDays(t *testing.T) {
	e := parisEnv(t)
	moved := "BEGIN:VEVENT\r\nUID:%s\r\nDTSTAMP:20261101T080000Z\r\nRECURRENCE-ID:20270106T233000Z\r\n" +
		"DTSTART:20270107T080000Z\r\nDTEND:20270107T090000Z\r\nSUMMARY:Arrosage tardif\r\nEND:VEVENT\r\n"
	if _, err := e.put("arrosage.ics", eventText("utc-days@example.com", utcDaily, "", moved), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	var got eventJSON
	e.must(alex, http.MethodPatch, "/events/"+e.idOf("arrosage.ics"),
		`{"allDay":true,"start":{"date":"2027-01-04"},"end":{"date":"2027-01-04"},"tz":"UTC"}`, http.StatusOK, &got)
	text := e.textAt("arrosage.ics")
	if !strings.Contains(text, "\r\nDTSTART;VALUE=DATE:20270104\r\n") || !strings.Contains(text, "RRULE:FREQ=DAILY;COUNT=200") ||
		strings.Contains(text, "RECURRENCE-ID") || strings.Contains(text, "tardif") {
		t.Errorf("text:\n%s", text)
	}
	wantColumns(t, e.columns("arrosage.ics", "all_day", "start_local", "repeat"), map[string]string{
		"all_day": "1", "start_local": "2027-01-04T00:00", "repeat": "daily"})
	if keys := e.keys("arrosage.ics"); len(keys) != 0 {
		t.Errorf("exceptions left: %q", keys)
	}
}

// TestWhenOfAUTCRepeatWithoutText (#135): a repeating event written in UTC
// whose text is not kept (ical NULL, a row only written by hand: a browser
// set to UTC wrote such rows before the text was kept) shows on the clock of
// its author, as its row says, not on its calendar's.
func TestWhenOfAUTCRepeatWithoutText(t *testing.T) {
	e := parisEnv(t)
	if _, err := e.put("s.ics", eventText("s@example.com", utcDaily, "SUMMARY:Arrosage\r\n", ""), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_events SET ical = NULL WHERE href = 's.ics'`); err != nil {
		t.Fatal(err)
	}
	id := e.idOf("s.ics")
	linked, err := e.a.LinkedObjects(t.Context(), alex, []string{id})
	if err != nil {
		t.Fatal(err)
	}
	if got := linked[id].Detail; got != "2027-01-04 23:30" {
		t.Errorf("series in UTC without text: %q, want 2027-01-04 23:30 (its author's clock)", got)
	}
}
