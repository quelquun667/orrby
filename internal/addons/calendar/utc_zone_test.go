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
