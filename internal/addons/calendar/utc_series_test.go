package calendar

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
)

// utcDaily is a daily series a device wrote in UTC (#135): 23:30Z, 00:30 in
// Paris in winter and 01:30 in summer.
const utcDaily = "DTSTART:20270104T233000Z\r\nDTEND:20270105T003000Z\r\nRRULE:FREQ=DAILY;COUNT=200\r\n"

// seed1131Series is the text 1.13.1 kept for utcDaily on Paris' clock,
// after the device's EXDATE (1 July in Paris), the web's deletion of 3
// July and its move of 10 July, both keyed on the old reading (22:30Z).
const seed1131Series = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Example//Calendar//EN\r\nBEGIN:VEVENT\r\n" +
	"UID:utc-season@example.com\r\nDTSTAMP:20261117T090001Z\r\nSUMMARY:Arrosage\r\nDTSTART:20270104T233000Z\r\n" +
	"DTEND:20270105T003000Z\r\nRRULE:FREQ=DAILY;COUNT=200\r\nEXDATE:20270630T233000Z\r\nEXDATE:20270702T223000Z\r\n" +
	"LAST-MODIFIED:20261117T090001Z\r\nEND:VEVENT\r\nBEGIN:VEVENT\r\nUID:utc-season@example.com\r\n" +
	"DTSTAMP:20261117T090002Z\r\nRECURRENCE-ID:20270709T223000Z\r\nDTSTART:20270710T060000Z\r\n" +
	"DTEND:20270710T070000Z\r\nSUMMARY:Arrosage déplacé\r\nLAST-MODIFIED:20261117T090002Z\r\nEND:VEVENT\r\n" +
	"END:VCALENDAR\r\n"

// parisEnv is an environment whose calendar is on Paris' clock.
func parisEnv(t *testing.T) *env {
	t.Helper()
	e := newImportEnv(t)
	if _, err := e.put("autre.ics", eventText("autre@example.com", utcDaily, "", ""), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_calendars SET home_tz = 'Europe/Paris'
		WHERE owner_id = ? AND legacy = 1`, int64(alex)); err != nil {
		t.Fatal(err)
	}
	if err := e.a.Delete(t.Context(), alex, "events", "autre.ics", nil); err != nil {
		t.Fatal(err)
	}
	return e
}

// columns are the columns of the event at href, as text.
func (e *env) columns(href string, names ...string) map[string]string {
	e.t.Helper()
	out := map[string]string{}
	rows := rowsOf(e.t, e.db, `SELECT * FROM a_calendar_events WHERE href = '`+href+`'`)
	if len(rows) != 1 {
		e.t.Fatalf("%d rows at %s", len(rows), href)
	}
	for _, n := range names {
		out[n] = fmt.Sprint(rows[0][n])
	}
	return out
}

// keys are the exceptions of the event at href, "occurrence cancelled".
func (e *env) keys(href string) []string {
	e.t.Helper()
	var out []string
	for _, r := range rowsOf(e.t, e.db, `SELECT occurrence, cancelled FROM a_calendar_exceptions
		WHERE event_id = (SELECT id FROM a_calendar_events WHERE href = '`+href+`') ORDER BY occurrence`) {
		out = append(out, fmt.Sprint(r["occurrence"], " ", r["cancelled"]))
	}
	return out
}

// startsAt lists the startAt of the occurrences of title between two moments.
func (e *env) startsAt(from, to, title string) []string {
	e.t.Helper()
	var out []string
	for _, o := range e.window(alex, from, to) {
		if o.Title == title {
			out = append(out, o.StartAt+" "+o.TZ+" "+o.Start.Time)
		}
	}
	return out
}

func wantColumns(t *testing.T, got, want map[string]string) {
	t.Helper()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

// TestUTCSeriesReadAsInstants (#135): a series a device wrote in UTC
// repeats on UTC's clock (RFC 5545, 3.3.5 and 3.8.5.3): 23:30Z all year,
// 00:30 in Paris in winter and 01:30 in summer; its EXDATE in UTC deletes
// the occurrence it names, in summer too.
func TestUTCSeriesReadAsInstants(t *testing.T) {
	e := parisEnv(t)
	if _, err := e.put("arrosage.ics", eventText("utc-season@example.com", utcDaily, "EXDATE:20270630T233000Z\r\n", ""),
		addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	summer := e.startsAt("2027-06-28T00:00:00Z", "2027-07-05T00:00:00Z", "Arrosage")
	// The occurrence of 27 June ends in the window; 1 July in Paris
	// (2027-06-30T23:30Z) is deleted.
	if want := []string{"2027-06-27T23:30:00.000Z UTC 23:30", "2027-06-28T23:30:00.000Z UTC 23:30",
		"2027-06-29T23:30:00.000Z UTC 23:30", "2027-07-01T23:30:00.000Z UTC 23:30", "2027-07-02T23:30:00.000Z UTC 23:30",
		"2027-07-03T23:30:00.000Z UTC 23:30", "2027-07-04T23:30:00.000Z UTC 23:30"}; !slices.Equal(summer, want) {
		t.Errorf("summer: %q, want %q", summer, want)
	}
	winter := e.startsAt("2027-01-04T00:00:00Z", "2027-01-08T00:00:00Z", "Arrosage")
	if want := []string{"2027-01-04T23:30:00.000Z UTC 23:30", "2027-01-05T23:30:00.000Z UTC 23:30",
		"2027-01-06T23:30:00.000Z UTC 23:30", "2027-01-07T23:30:00.000Z UTC 23:30"}; !slices.Equal(winter, want) {
		t.Errorf("winter: %q, want %q", winter, want)
	}
	wantColumns(t, e.columns("arrosage.ics", "tz", "start_local", "end_local", "start_at", "end_at", "anchor_day",
		"anchor_month", "repeat_until", "read_tz"), map[string]string{"tz": "UTC", "start_local": "2027-01-04T23:30",
		"end_local": "2027-01-05T00:30", "start_at": "1799105400000", "end_at": "1799109000000", "anchor_day": "4",
		"anchor_month": "1", "repeat_until": "2027-07-22", "read_tz": "Europe/Paris"})
	if got := e.keys("arrosage.ics"); !slices.Equal(got, []string{"2027-06-30T23:30 1"}) {
		t.Errorf("exceptions %q", got)
	}
}

// TestUTCSingleEventUnchanged (#135): an event alone written in UTC is read
// as 1.13.1 read it, on the calendar's clock: the columns are those 1.13.1
// wrote (v1140 seed, once.ics), byte for byte.
func TestUTCSingleEventUnchanged(t *testing.T) {
	e := parisEnv(t)
	if _, err := e.put("once.ics", eventText("once@example.com", "DTSTART:20270704T233000Z\r\nDTEND:20270705T003000Z\r\n",
		"", ""), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	wantColumns(t, e.columns("once.ics", "tz", "start_local", "end_local", "start_at", "end_at", "anchor_day",
		"anchor_month", "repeat", "repeat_until", "rule", "last_end_at", "read_tz", "all_day"),
		map[string]string{"tz": "Europe/Paris", "start_local": "2027-07-05T01:30", "end_local": "2027-07-05T02:30",
			"start_at": "1814743800000", "end_at": "1814747400000", "anchor_day": "5", "anchor_month": "7",
			"repeat": "none", "repeat_until": "", "rule": "", "last_end_at": "1814747400000", "read_tz": "Europe/Paris",
			"all_day": "0"})
}

// TestDeriveEventAsLegacy (#135): legacy reads a text of 1.13.1 as 1.13.1
// did (the columns of the v1140 seed), the default as RFC 5545 does.
func TestDeriveEventAsLegacy(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	res, err := calobj.Parse(t.Context(), []byte(seed1131Series), string(addon.SyncEvents))
	if err != nil {
		t.Fatal(err)
	}
	day := func(c fmt.Stringer) string { return c.String()[:10] }
	for _, c := range []struct {
		legacy                bool
		tz, start, end, until string
		anchor                int
		keys                  []string
	}{
		{true, "Europe/Paris", "2027-01-05T00:30", "2027-01-05T01:30", "2027-07-23", 5,
			[]string{"2027-07-03T00:30 true Europe/Paris", "2027-07-10T00:30 false Europe/Paris 2027-07-10T08:00"}},
		{false, "UTC", "2027-01-04T23:30", "2027-01-05T00:30", "2027-07-22", 4,
			[]string{"2027-06-30T23:30 true UTC", "2027-07-09T22:30 false UTC 2027-07-10T06:00"}},
	} {
		d, err := deriveEventAs(res, paris, c.legacy)
		if err != nil {
			t.Fatal(err)
		}
		if d.f.tz != c.tz || d.f.start.String() != c.start || d.f.end.String() != c.end || day(d.until) != c.until ||
			d.series().anchorDay != c.anchor || d.home != "Europe/Paris" {
			t.Errorf("legacy %v: %s %s %s until %s anchor %d home %s", c.legacy, d.f.tz, d.f.start, d.f.end, d.until,
				d.series().anchorDay, d.home)
		}
		var keys []string
		for _, x := range d.xs {
			k := fmt.Sprint(x.occurrence, " ", x.cancelled, " ", c.tz)
			if !x.cancelled {
				k = fmt.Sprint(x.occurrence, " ", x.cancelled, " ", x.fields.tz, " ", x.fields.start)
			}
			keys = append(keys, k)
		}
		if !slices.Equal(keys, c.keys) {
			t.Errorf("legacy %v: exceptions %q, want %q", c.legacy, keys, c.keys)
		}
	}
	if d, err := deriveEvent(res, paris); err != nil || d.f.tz != "UTC" {
		t.Errorf("deriveEvent reads on %q (%v), want UTC", d.f.tz, err)
	}
}

// TestDeleteAnOccurrenceOfAUTCSeries (#135): an occurrence deleted in the
// web, keyed on UTC's clock, is written as the UTC moment the device
// repeats (an EXDATE on an occurrence of RFC 5545), in summer as in winter.
func TestDeleteAnOccurrenceOfAUTCSeries(t *testing.T) {
	for _, c := range []struct{ key, exdate, gone string }{
		{"2027-07-02T23:30", "EXDATE:20270702T233000Z", "2027-07-02T23:30:00.000Z UTC 23:30"},
		{"2027-01-09T23:30", "EXDATE:20270109T233000Z", "2027-01-09T23:30:00.000Z UTC 23:30"},
	} {
		e := parisEnv(t)
		if _, err := e.put("arrosage.ics", eventText("utc-season@example.com", utcDaily, "", ""), addon.SyncPut{}); err != nil {
			t.Fatal(err)
		}
		e.must(alex, http.MethodDelete, "/events/"+e.idOf("arrosage.ics")+"?occurrence="+url.QueryEscape(c.key), "",
			http.StatusNoContent, nil)
		if text := e.textAt("arrosage.ics"); !strings.Contains(text, c.exdate+"\r\n") {
			t.Errorf("%s: no %s in\n%s", c.key, c.exdate, text)
		}
		if got := e.keys("arrosage.ics"); !slices.Equal(got, []string{c.key + " 1"}) {
			t.Errorf("%s: exceptions %q", c.key, got)
		}
		day, _ := time.Parse("2006-01-02T15:04", c.key)
		from, to := day.Add(-24*time.Hour).Format(time.RFC3339), day.Add(24*time.Hour).Format(time.RFC3339)
		// The window holds the occurrence before (it ends after from) and
		// the deleted one; the next one starts at to.
		if got := e.startsAt(from, to, "Arrosage"); slices.Contains(got, c.gone) || len(got) != 1 {
			t.Errorf("%s: still shown in %q", c.key, got)
		}
	}
}

// TestWebWritesOfAUTCSeries (#135): what the web writes on a text a device
// wrote in UTC.
func TestWebWritesOfAUTCSeries(t *testing.T) {
	t.Run("a new title and time keep the UTC form", func(t *testing.T) {
		e := parisEnv(t)
		if _, err := e.put("arrosage.ics", eventText("utc-season@example.com", utcDaily, "", ""), addon.SyncPut{}); err != nil {
			t.Fatal(err)
		}
		e.must(alex, http.MethodPatch, "/events/"+e.idOf("arrosage.ics"), `{"title":"Arrosage tôt",`+
			`"start":{"date":"2027-01-04","time":"22:30"},"end":{"date":"2027-01-04","time":"23:30"},"tz":"UTC"}`,
			http.StatusOK, nil)
		text := e.textAt("arrosage.ics")
		if !strings.Contains(text, "DTSTART:20270104T223000Z\r\n") || !strings.Contains(text, "DTEND:20270104T233000Z\r\n") ||
			strings.Contains(text, "TZID") || strings.Contains(text, "VTIMEZONE") || !strings.Contains(text, "SUMMARY:Arrosage tôt") {
			t.Errorf("not kept in UTC:\n%s", text)
		}
		wantColumns(t, e.columns("arrosage.ics", "tz", "start_local", "start_at"),
			map[string]string{"tz": "UTC", "start_local": "2027-01-04T22:30", "start_at": "1799101800000"})
	})
	t.Run("an occurrence moved to the calendar's clock writes its zone", func(t *testing.T) {
		e := parisEnv(t)
		if _, err := e.put("arrosage.ics", eventText("utc-season@example.com", utcDaily, "", ""), addon.SyncPut{}); err != nil {
			t.Fatal(err)
		}
		// The series stays on UTC's clock: an occurrence asked on Paris'
		// is written there, not as a UTC time read back on UTC's clock.
		e.must(alex, http.MethodPatch, "/events/"+e.idOf("arrosage.ics")+"?occurrence="+url.QueryEscape("2027-01-05T23:30"),
			`{"start":{"date":"2027-01-06","time":"08:00"},"end":{"date":"2027-01-06","time":"09:00"},"tz":"Europe/Paris"}`,
			http.StatusOK, nil)
		text := e.textAt("arrosage.ics")
		for _, want := range []string{"RECURRENCE-ID:20270105T233000Z\r\n", "DTSTART;TZID=Europe/Paris:20270106T080000\r\n",
			"DTSTART:20270104T233000Z\r\n"} {
			if !strings.Contains(text, want) {
				t.Errorf("no %q in\n%s", want, text)
			}
		}
		if got := e.startsAt("2027-01-05T12:00:00Z", "2027-01-06T12:00:00Z", "Arrosage"); !slices.Equal(got,
			[]string{"2027-01-06T07:00:00.000Z Europe/Paris 08:00"}) {
			t.Errorf("shown %q", got)
		}
	})
	t.Run("a repeat added to an event alone in UTC writes the zone", func(t *testing.T) {
		e := parisEnv(t)
		if _, err := e.put("once.ics", eventText("once@example.com", "DTSTART:20270704T233000Z\r\nDTEND:20270705T003000Z\r\n",
			"", ""), addon.SyncPut{}); err != nil {
			t.Fatal(err)
		}
		e.must(alex, http.MethodPatch, "/events/"+e.idOf("once.ics"), `{"repeat":"daily"}`, http.StatusOK, nil)
		text := e.textAt("once.ics")
		for _, want := range []string{"DTSTART;TZID=Europe/Paris:20270705T013000\r\n",
			"DTEND;TZID=Europe/Paris:20270705T023000\r\n", "BEGIN:VTIMEZONE\r\nTZID:Europe/Paris\r\n", "RRULE:FREQ=DAILY"} {
			if !strings.Contains(text, want) {
				t.Errorf("no %q in\n%s", want, text)
			}
		}
		wantColumns(t, e.columns("once.ics", "tz", "start_local", "start_at", "repeat"), map[string]string{
			"tz": "Europe/Paris", "start_local": "2027-07-05T01:30", "start_at": "1814743800000", "repeat": "daily"})
	})
	t.Run("a repeat removed from a UTC series reads it on the calendar's clock", func(t *testing.T) {
		e := parisEnv(t)
		if _, err := e.put("arrosage.ics", eventText("utc-season@example.com", utcDaily, "", ""), addon.SyncPut{}); err != nil {
			t.Fatal(err)
		}
		var got eventJSON
		e.must(alex, http.MethodPatch, "/events/"+e.idOf("arrosage.ics"), `{"repeat":"none","tz":"UTC"}`, http.StatusOK, &got)
		text := e.textAt("arrosage.ics")
		if !strings.Contains(text, "DTSTART:20270104T233000Z\r\n") || strings.Contains(text, "RRULE") || strings.Contains(text, "TZID") {
			t.Errorf("text:\n%s", text)
		}
		if got.TZ != "Europe/Paris" || got.StartAt != "2027-01-04T23:30:00.000Z" {
			t.Errorf("answered %s %s", got.TZ, got.StartAt)
		}
		wantColumns(t, e.columns("arrosage.ics", "tz", "start_local", "end_local", "start_at", "repeat"), map[string]string{
			"tz": "Europe/Paris", "start_local": "2027-01-05T00:30", "end_local": "2027-01-05T01:30",
			"start_at": "1799105400000", "repeat": "none"})
	})
}

// TestWhenOfAUTCSeries (#135): the line of a series written in UTC, in the
// details of a linked file and in the search, is its start on the
// calendar's clock, as before; an event alone in UTC keeps its line.
func TestWhenOfAUTCSeries(t *testing.T) {
	e := parisEnv(t)
	if _, err := e.put("arrosage.ics", eventText("utc-season@example.com", utcDaily, "", ""), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.put("once.ics", eventText("once@example.com", "DTSTART:20270704T233000Z\r\nDTEND:20270705T003000Z\r\n",
		"SUMMARY:Unique\r\n", ""), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	series, once := e.idOf("arrosage.ics"), e.idOf("once.ics")
	linked, err := e.a.LinkedObjects(t.Context(), alex, []string{series, once})
	if err != nil {
		t.Fatal(err)
	}
	if got := linked[series].Detail; got != "2027-01-05 00:30" {
		t.Errorf("linked series: %q, want 2027-01-05 00:30", got)
	}
	if got := linked[once].Detail; got != "2027-07-05 01:30" {
		t.Errorf("linked event alone: %q, want 2027-07-05 01:30", got)
	}
	hits, err := e.a.Search(t.Context(), alex, "Arrosage", 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, x := range hits {
		got = append(got, x.ObjectID+" "+x.Snippet)
	}
	if !slices.Contains(got, series+" 2027-01-05 00:30") {
		t.Errorf("search: %q, want %s 2027-01-05 00:30", got, series)
	}
}
