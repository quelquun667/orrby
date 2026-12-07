package calendar

import (
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// An event a device wrote without a SUMMARY shows an empty title with
// `untitled`; the web's form leaves the field empty and used to send it, which
// the title check refused (REV160 web): saving other fields works, for the
// event and for one of its occurrences, and the event stays untitled. A real
// title emptied stays refused.
func TestWebSavesAnUntitledEvent(t *testing.T) {
	e := newEnv(t)
	series := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:untitled-series@t\r\n" +
		"DTSTAMP:20261201T000000Z\r\nDTSTART:20261203T090000Z\r\nDTEND:20261203T100000Z\r\nRRULE:FREQ=DAILY;COUNT=5\r\n" +
		"END:VEVENT\r\nEND:VCALENDAR\r\n"
	if _, err := e.put("u.ics", []byte(series), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	id := e.idOf("u.ics")
	var got eventJSON
	e.must(alex, "GET", "/events/"+id, "", http.StatusOK, &got)
	if !got.Untitled || got.Title != "" {
		t.Fatalf("not untitled: %+v", got)
	}
	// The whole series, then one occurrence, with the empty title the form sent.
	e.must(alex, "PATCH", "/events/"+id, `{"title":"","place":"Room 4"}`, http.StatusOK, &got)
	if got.Place != "Room 4" || !got.Untitled || got.Title != "" {
		t.Errorf("series after the save = %+v", got)
	}
	e.must(alex, "PATCH", "/events/"+id+"?occurrence=2026-12-04T09:00", `{"title":"  ","place":"Room 5"}`, http.StatusOK, &got)
	if got.Place != "Room 5" || !got.Untitled || got.Title != "" {
		t.Errorf("occurrence after the save = %+v", got)
	}
	// A title typed makes it a titled event; emptying it again is refused.
	e.must(alex, "PATCH", "/events/"+id, `{"title":"Stand-up"}`, http.StatusOK, &got)
	if got.Untitled || got.Title != "Stand-up" {
		t.Errorf("titled = %+v", got)
	}
	rec := e.do(alex, "PATCH", "/events/"+id, `{"title":""}`)
	if code := errorOf(t, rec, rec.Body.String()); code != `422 validation "title":"required"` {
		t.Errorf("a real title emptied = %s", code)
	}
}
