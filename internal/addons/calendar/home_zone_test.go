package calendar

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// crlf writes a text of the tests with the line ends of iCalendar.
func crlf(s string) []byte { return []byte(strings.ReplaceAll(s, "\n", "\r\n")) }

// homeTZ is alex's collection zone.
func (e *env) homeTZ() string {
	e.t.Helper()
	var tz string
	if err := e.db.QueryRowContext(e.t.Context(), `SELECT home_tz FROM a_calendar_calendars WHERE owner_id = ? AND legacy = 1`,
		int64(alex)).Scan(&tz); err != nil {
		e.t.Fatal(err)
	}
	return tz
}

// textAt is the text of alex's event href, as a device reads it.
func (e *env) textAt(href string) string {
	e.t.Helper()
	var text []byte
	if err := e.a.Get(e.t.Context(), alex, "events", []string{href}, true, func(it addon.SyncItem) error {
		text = it.Data
		return nil
	}); err != nil {
		e.t.Fatal(err)
	}
	return string(text)
}

// renameAsThePage changes the title of href as the page does: GET, then a
// PATCH of the fields it shows, the title alone changed, with the
// browser's zone. It answers the exceptions the answer counts.
func (e *env) renameAsThePage(href, title, browser string) int {
	e.t.Helper()
	id := e.idOf(href)
	var shown map[string]json.RawMessage
	e.must(alex, "GET", "/events/"+id, "", http.StatusOK, &shown)
	patch := map[string]any{"title": title, "homeTz": browser}
	for _, k := range []string{"place", "description", "colour", "allDay", "start", "end", "tz", "rule"} {
		if v, ok := shown[k]; ok {
			patch[k] = v
		}
	}
	b, err := json.Marshal(patch)
	if err != nil {
		e.t.Fatal(err)
	}
	var out eventJSON
	e.must(alex, "PATCH", "/events/"+id, string(b), http.StatusOK, &out)
	if out.Exceptions == nil {
		return -1
	}
	return *out.Exceptions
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

// A series a device wrote in UTC, with a deleted and a moved occurrence:
// the collection's zone then changes, and a title is changed in the web.
// Only SUMMARY, DTSTAMP and LAST-MODIFIED move (owner's decision: nothing
// a device sends is lost): not RRULE, EXDATE, RECURRENCE-ID or SEQUENCE.
// The collection's zone is the browser's, sent apart; never the zone of
// the event written.
func TestHomeZoneSeries(t *testing.T) {
	e := newEnv(t)
	series := crlf(`BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//EN
BEGIN:VEVENT
UID:series-utc
DTSTAMP:20261201T080000Z
SEQUENCE:2
DTSTART:20261207T090000Z
DTEND:20261207T100000Z
RRULE:FREQ=WEEKLY;UNTIL=20270201T090000Z
EXDATE:20261214T090000Z
SUMMARY:Serie
END:VEVENT
BEGIN:VEVENT
UID:series-utc
DTSTAMP:20261201T080000Z
SEQUENCE:2
RECURRENCE-ID:20261221T090000Z
DTSTART:20261221T110000Z
DTEND:20261221T120000Z
SUMMARY:Deplacee
END:VEVENT
END:VCALENDAR
`)
	if _, err := e.put("s.ics", series, addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	start := `"start":{"date":"2026-12-03","time":"09:00"},"end":{"date":"2026-12-03","time":"10:00"}`
	e.must(alex, "POST", "/events", `{"title":"Tokyo",`+start+`,"tz":"Asia/Tokyo"}`, http.StatusCreated, nil)
	if got := e.homeTZ(); got != "" {
		t.Errorf("the zone of an event became the collection's: %q", got)
	}
	rec := e.do(alex, "POST", "/events", `{"title":"x",`+start+`,"tz":"UTC","homeTz":"Mars/Base"}`)
	if got := errorOf(t, rec, rec.Body.String()); got != `422 validation "homeTz":"invalid"` {
		t.Errorf("an unknown browser zone = %s", got)
	}
	e.must(alex, "POST", "/events", `{"title":"NY",`+start+`,"tz":"America/New_York","homeTz":"America/New_York"}`,
		http.StatusCreated, nil)
	if got := e.homeTZ(); got != "America/New_York" {
		t.Fatalf("home_tz = %q, want the browser's", got)
	}

	before := e.textAt("s.ics")
	if n := e.renameAsThePage("s.ics", "Nouveau titre", "America/New_York"); n != 2 {
		t.Errorf("the answer counts %d exceptions, want 2", n)
	}
	after := e.textAt("s.ics")
	sameBut(t, before, after, "SUMMARY", "DTSTAMP", "LAST-MODIFIED")
	if !strings.Contains(after, "SUMMARY:Nouveau titre") || !strings.Contains(after, "SUMMARY:Deplacee") {
		t.Errorf("titles:\n%s", after)
	}
	assertConsistent(t, e.db, alex)

	// A PUT reads its text in the collection's zone of now, and keeps that
	// zone with the row in the same write: from a TZID to UTC, then the
	// title changed in the web after the browser moved again.
	zoned := `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//EN
BEGIN:VEVENT
UID:moves
DTSTAMP:20261201T080000Z
SEQUENCE:4
DTSTART;TZID=Europe/Paris:20261209T090000
DTEND;TZID=Europe/Paris:20261209T100000
SUMMARY:Rdv
END:VEVENT
END:VCALENDAR
`
	if _, err := e.put("m.ics", crlf(zoned), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	e.must(alex, "PATCH", "/events/"+e.idOf("s.ics"), `{"homeTz":"Asia/Tokyo"}`, http.StatusOK, nil)
	utc := strings.NewReplacer("DTSTART;TZID=Europe/Paris:20261209T090000", "DTSTART:20261209T230000Z",
		"DTEND;TZID=Europe/Paris:20261209T100000", "DTEND:20261210T000000Z").Replace(zoned)
	if _, err := e.put("m.ics", crlf(utc), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	var readTZ, tz, startLocal string
	if err := e.db.QueryRowContext(t.Context(),
		`SELECT read_tz, tz, start_local FROM a_calendar_events WHERE href = 'm.ics'`).
		Scan(&readTZ, &tz, &startLocal); err != nil {
		t.Fatal(err)
	}
	if readTZ != "Asia/Tokyo" || tz != "Asia/Tokyo" || !strings.HasPrefix(startLocal, "2026-12-10T08:00") {
		t.Errorf("after the PUT: read_tz %q, tz %q, start %q", readTZ, tz, startLocal)
	}
	e.must(alex, "PATCH", "/events/"+e.idOf("s.ics"), `{"homeTz":"Europe/Paris"}`, http.StatusOK, nil)
	before = e.textAt("m.ics")
	e.renameAsThePage("m.ics", "Rdv deplace", "Europe/Paris")
	sameBut(t, before, e.textAt("m.ics"), "SUMMARY", "DTSTAMP", "LAST-MODIFIED")
	assertConsistent(t, e.db, alex)
}
