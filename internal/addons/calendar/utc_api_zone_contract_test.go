package calendar

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// TestAPIMovesAUTCSeriesToAZoneKeepingItsExceptions (#135): the web keeps a
// series in UTC when only its last day changes, but a client of the API may
// still send it in a zone at the same moments. A year of Mondays at 23:30Z
// with an EXDATE and an occurrence moved on its own, sent in Europe/Paris
// with only its last day changed: both exceptions stay, written in that zone
// at the same moments (EXDATE and RECURRENCE-ID with TZID), their rows keyed
// on the new clock, and every occurrence up to the old last day is the same
// moment.
func TestAPIMovesAUTCSeriesToAZoneKeepingItsExceptions(t *testing.T) {
	const when = "DTSTART:20270104T233000Z\r\nDTEND:20270105T003000Z\r\n" +
		"RRULE:FREQ=WEEKLY;BYDAY=MO;UNTIL=20270301T233000Z\r\n"
	const moved = "BEGIN:VEVENT\r\nUID:%s\r\nDTSTAMP:20261101T080000Z\r\nRECURRENCE-ID:20270118T233000Z\r\n" +
		"SUMMARY:Arrosage\r\nDTSTART:20270118T200000Z\r\nDTEND:20270118T210000Z\r\nEND:VEVENT\r\n"
	// Tuesday 00:30 in Paris is Monday 23:30Z in winter; the last day moves
	// from 2 March to 6 April.
	const payload = `{"title":"Arrosage","place":"","description":"","colour":"teal","allDay":false,
		"tz":"Europe/Paris","homeTz":"Europe/Paris",
		"start":{"date":"2027-01-05","time":"00:30"},"end":{"date":"2027-01-05","time":"01:30"},
		"rule":{"freq":"weekly","interval":1,"days":["TU"],"monthly":null,"until":"2027-04-06","count":null}}`
	starts := func(e *env, from, to string) []string {
		var out []string
		for _, o := range e.window(alex, from, to) {
			out = append(out, o.StartAt)
		}
		return out
	}
	type row struct {
		occurrence string
		cancelled  bool
		start      int64
	}
	rows := func(e *env) []row {
		r, err := e.db.QueryContext(t.Context(), `SELECT occurrence, cancelled, COALESCE(start_at, 0)
			FROM a_calendar_exceptions WHERE owner_id = ? ORDER BY occurrence`, int64(alex))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Close() }()
		var out []row
		for r.Next() {
			var x row
			if err := r.Scan(&x.occurrence, &x.cancelled, &x.start); err != nil {
				t.Fatal(err)
			}
			out = append(out, x)
		}
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	e := newImportEnv(t)
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_calendars SET home_tz = 'Europe/Paris'
		WHERE owner_id = ? AND legacy = 1`, int64(alex)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.put("serie.ics", eventText("web-utc@example.com", when, "EXDATE:20270111T233000Z\r\n", moved),
		addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	was := starts(e, "2027-01-01T00:00:00Z", "2027-03-03T00:00:00Z")
	if len(was) != 8 || slices.Contains(was, "2027-01-11T23:30:00.000Z") || !slices.Contains(was, "2027-01-18T20:00:00.000Z") {
		t.Fatalf("the seed reads wrong: %v", was)
	}
	movedAt := time.Date(2027, 1, 18, 20, 0, 0, 0, time.UTC).UnixMilli()
	if got := rows(e); !slices.Equal(got, []row{{"2027-01-11T23:30", true, 0}, {"2027-01-18T23:30", false, movedAt}}) {
		t.Fatalf("the seed rows: %v", got)
	}
	target := "/events/" + e.idOf("serie.ics")
	e.must(alex, http.MethodPatch, target, payload, http.StatusOK, nil)
	var got struct {
		Exceptions *int `json:"exceptions"`
	}
	e.must(alex, http.MethodGet, target, "", http.StatusOK, &got)
	if got.Exceptions == nil || *got.Exceptions != 2 {
		t.Errorf("exceptions = %v, want 2", got.Exceptions)
	}
	after := e.textAt("serie.ics")
	for _, line := range []string{"DTSTART;TZID=Europe/Paris:20270105T003000", "BYDAY=TU",
		"EXDATE;TZID=Europe/Paris:20270112T003000", "RECURRENCE-ID;TZID=Europe/Paris:20270119T003000",
		"DTSTART:20270118T200000Z"} {
		if !strings.Contains(after, line) {
			t.Errorf("no %q in\n%s", line, after)
		}
	}
	for _, line := range []string{"EXDATE:20270111T233000Z", "RECURRENCE-ID:20270118T233000Z"} {
		if strings.Contains(after, line) {
			t.Errorf("%q still in\n%s", line, after)
		}
	}
	if got := rows(e); !slices.Equal(got, []row{{"2027-01-12T00:30", true, 0}, {"2027-01-19T00:30", false, movedAt}}) {
		t.Errorf("the rows of the exceptions: %v", got)
	}
	if now := starts(e, "2027-01-01T00:00:00Z", "2027-03-03T00:00:00Z"); !slices.Equal(now, was) {
		t.Errorf("the occurrences moved:\n%v\nwant\n%v", now, was)
	}
	// After the old last day, Tuesdays at 00:30 in Paris: 22:30Z once in summer time.
	if now := starts(e, "2027-03-03T00:00:00Z", "2027-05-01T00:00:00Z"); !slices.Equal(now, []string{
		"2027-03-08T23:30:00.000Z", "2027-03-15T23:30:00.000Z", "2027-03-22T23:30:00.000Z",
		"2027-03-29T22:30:00.000Z", "2027-04-05T22:30:00.000Z"}) {
		t.Errorf("the new occurrences: %v", now)
	}
}
