package reminders

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// crlf writes a text of the tests with the line ends of iCalendar.
func crlf(s string) []byte { return []byte(strings.ReplaceAll(s, "\n", "\r\n")) }

// homeTZ is alex's collection zone.
func (e *env) homeTZ() string {
	e.t.Helper()
	var tz string
	if err := e.db.QueryRowContext(e.t.Context(), `SELECT home_tz FROM a_reminders_lists WHERE owner_id = ? AND legacy = 1`,
		int64(alex)).Scan(&tz); err != nil {
		e.t.Fatal(err)
	}
	return tz
}

// textAt is the text of alex's reminder href, as a device reads it.
func (e *env) textAt(href string) string {
	e.t.Helper()
	it, ok := e.get(alex, href)
	if !ok {
		e.t.Fatalf("no %s", href)
	}
	return string(it.Data)
}

// sameBut fails unless before and after have the same lines, in order,
// but those of the properties named.
func sameBut(t *testing.T, before, after string, names ...string) {
	t.Helper()
	keep := func(s string) []string {
		var out []string
		for _, l := range strings.Split(s, "\r\n") {
			name := strings.SplitN(strings.SplitN(l, ":", 2)[0], ";", 2)[0]
			if !slices.Contains(names, name) {
				out = append(out, l)
			}
		}
		return out
	}
	if b, a := keep(before), keep(after); !slices.Equal(b, a) {
		t.Errorf("a change of title moved other lines:\n%s\n---\n%s", before, after)
	}
}

// The case of the Calendar (TestHomeZoneSeries) for a reminder: a series
// a device wrote in UTC, with a deleted and a moved occurrence, the
// collection's zone then changed by the browser, and the title changed in
// the web as the page does it (GET, then the fields shown). Only SUMMARY,
// DTSTAMP and LAST-MODIFIED move. The collection's zone is the browser's,
// sent apart; never the zone of the due date written.
func TestHomeZoneSeries(t *testing.T) {
	e := newEnv(t)
	e.mustPut(alex, "s.ics", crlf(`BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//EN
BEGIN:VTODO
UID:todo-utc
DTSTAMP:20261201T080000Z
SEQUENCE:2
DTSTART:20261207T090000Z
DUE:20261207T090000Z
RRULE:FREQ=WEEKLY;UNTIL=20270201T090000Z
EXDATE:20261214T090000Z
SUMMARY:Serie
END:VTODO
BEGIN:VTODO
UID:todo-utc
DTSTAMP:20261201T080000Z
SEQUENCE:2
RECURRENCE-ID:20261221T090000Z
DUE:20261221T110000Z
SUMMARY:Deplacee
END:VTODO
END:VCALENDAR
`))
	e.must(alex, "POST", "/reminders", `{"title":"Tokyo","due":{"date":"2026-12-03","time":"09:00","tz":"Asia/Tokyo"}}`,
		http.StatusCreated, nil)
	if got := e.homeTZ(); got != "" {
		t.Errorf("the zone of a due date became the collection's: %q", got)
	}
	rec := e.do(alex, "POST", "/reminders", `{"title":"x","homeTz":"Mars/Base"}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"homeTz":"invalid"`) {
		t.Errorf("an unknown browser zone = %d %s", rec.Code, rec.Body.String())
	}
	e.must(alex, "POST", "/reminders", `{"title":"NY","homeTz":"America/New_York"}`, http.StatusCreated, nil)
	if got := e.homeTZ(); got != "America/New_York" {
		t.Fatalf("home_tz = %q, want the browser's", got)
	}

	id := e.jsonOf(alex, "s.ics").ID
	var shown map[string]json.RawMessage
	e.must(alex, "GET", "/reminders/"+id, "", http.StatusOK, &shown)
	patch := map[string]any{"title": "Nouveau titre", "homeTz": "America/New_York"}
	for _, k := range []string{"note", "due", "rule"} {
		if v, ok := shown[k]; ok && string(v) != "null" {
			patch[k] = v
		}
	}
	b, err := json.Marshal(patch)
	if err != nil {
		t.Fatal(err)
	}
	before := e.textAt("s.ics")
	e.must(alex, "PATCH", "/reminders/"+id, string(b), http.StatusOK, nil)
	after := e.textAt("s.ics")
	sameBut(t, before, after, "SUMMARY", "DTSTAMP", "LAST-MODIFIED")
	if !strings.Contains(after, "SUMMARY:Nouveau titre") || !strings.Contains(after, "SUMMARY:Deplacee") {
		t.Errorf("titles:\n%s", after)
	}
	assertConsistent(t, e.db, alex)
}
