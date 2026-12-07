package calendar

import (
	"net/http"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
)

// save reads the merged text back: a merge that loses a line the change
// did not ask for (here the EXDATE of a series) is refused with 500, and
// the text kept does not change. Not parallel: it swaps merge.
func TestSaveRefusesALostLine(t *testing.T) {
	e := newEnv(t)
	if _, err := e.put("s.ics", crlf(`BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//EN
BEGIN:VEVENT
UID:lost-line
DTSTAMP:20261201T080000Z
DTSTART;TZID=Europe/Paris:20261207T090000
DTEND;TZID=Europe/Paris:20261207T100000
RRULE:FREQ=WEEKLY;COUNT=6
EXDATE;TZID=Europe/Paris:20261214T090000
SUMMARY:Serie
END:VEVENT
END:VCALENDAR
`), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	before := e.textAt("s.ics")
	merge = func(res *calobj.Resource, b, a derived, home *time.Location, now time.Time) (*calobj.Resource, error) {
		out, err := mergeEvent(res, b, a, home, now)
		if err == nil {
			removeProps(out.Master, "EXDATE")
		}
		return out, err
	}
	t.Cleanup(func() { merge = mergeEvent })
	rec := e.do(alex, "PATCH", "/events/"+e.idOf("s.ics"), `{"title":"Autre"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("a merge that lost the EXDATE = %d %s, want 500", rec.Code, rec.Body.String())
	}
	if after := e.textAt("s.ics"); after != before {
		t.Errorf("the text changed:\n%s", after)
	}
}
