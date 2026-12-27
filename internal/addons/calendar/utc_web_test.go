package calendar

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// utcWebEnv is an environment whose calendar is on Paris' clock, holding a
// series a device wrote in UTC: daily at 23:30Z (00:30 in Paris, from the
// 5th; read on UTC's clock since #135), the occurrence of the UTC day 5 cancelled (VALUE=DATE) and that of
// the UTC day 6 moved on its own (RECURRENCE-ID of VALUE=DATE).
func utcWebEnv(t *testing.T) (*env, string) {
	t.Helper()
	e := newImportEnv(t)
	const when = "DTSTART:20270104T233000Z\r\nDTEND:20270105T003000Z\r\nRRULE:FREQ=DAILY;COUNT=6\r\n"
	if _, err := e.put("autre.ics", eventText("autre@example.com", when, "", ""), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_calendars SET home_tz = 'Europe/Paris'
		WHERE owner_id = ? AND legacy = 1`, int64(alex)); err != nil {
		t.Fatal(err)
	}
	if err := e.a.Delete(t.Context(), alex, "events", "autre.ics", nil); err != nil {
		t.Fatal(err)
	}
	moved := "BEGIN:VEVENT\r\nUID:%s\r\nDTSTAMP:20261101T080000Z\r\nRECURRENCE-ID;VALUE=DATE:20270106\r\n" +
		"SUMMARY:Arrosage tardif\r\nDTSTART:20270107T080000Z\r\nDTEND:20270107T090000Z\r\nEND:VEVENT\r\n"
	body := eventText("utc-web@example.com", when, "EXDATE;VALUE=DATE:20270105\r\n", moved)
	if _, err := e.put("arrosage.ics", body, addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	return e, "/events/" + e.idOf("arrosage.ics")
}

// shown lists the occurrences of the series, "date time title".
func (e *env) shown() []string {
	e.t.Helper()
	var got []string
	for _, o := range e.window(alex, "2027-01-01T00:00:00Z", "2027-01-20T00:00:00Z") {
		got = append(got, o.Start.Date+" "+o.Start.Time+" "+o.Title)
	}
	return got
}

// TestWebEditsOfAUTCSeries (#74): a series a device wrote in UTC, with its
// exceptions named by a DATE (the UTC day), changed in the web. The text
// sent back to the device keeps each exception on its occurrence.
func TestWebEditsOfAUTCSeries(t *testing.T) {
	const (
		// The series repeats on UTC's clock (#135): the UTC day 5 is the
		// occurrence of 23:30 on the 5th, the UTC day 6 that of the 6th.
		first = "2027-01-04 23:30 Arrosage"
	)
	t.Run("an occurrence changed again is the same RECURRENCE-ID", func(t *testing.T) {
		e, a := utcWebEnv(t)
		if got := e.shown(); !slices.Equal(got, []string{first, "2027-01-07 08:00 Arrosage tardif",
			"2027-01-07 23:30 Arrosage", "2027-01-08 23:30 Arrosage", "2027-01-09 23:30 Arrosage"}) {
			t.Fatalf("the device's text shows %q", got)
		}
		e.must(alex, http.MethodPatch, a+"?occurrence="+url.QueryEscape("2027-01-06T23:30"), `{"title":"Arrosage encore"}`,
			http.StatusOK, nil)
		text := e.textAt("arrosage.ics")
		if n := strings.Count(text, "RECURRENCE-ID"); n != 1 || !strings.Contains(text, "RECURRENCE-ID;VALUE=DATE:20270106") ||
			!strings.Contains(text, "SUMMARY:Arrosage encore") || strings.Contains(text, "Arrosage tardif") {
			t.Errorf("the occurrence changed on its own is not changed in place (%d RECURRENCE-ID):\n%s", n, text)
		}
	})
	t.Run("an occurrence deleted keeps the device's exception", func(t *testing.T) {
		e, a := utcWebEnv(t)
		e.must(alex, http.MethodDelete, a+"?occurrence="+url.QueryEscape("2027-01-07T23:30"), "", http.StatusNoContent, nil)
		text := e.textAt("arrosage.ics")
		if !strings.Contains(text, "EXDATE;VALUE=DATE:20270105") || !strings.Contains(text, "RECURRENCE-ID;VALUE=DATE:20270106") {
			t.Errorf("the device's exceptions are gone:\n%s", text)
		}
		if got := e.shown(); !slices.Equal(got, []string{first, "2027-01-07 08:00 Arrosage tardif",
			"2027-01-08 23:30 Arrosage", "2027-01-09 23:30 Arrosage"}) {
			t.Errorf("shown %q", got)
		}
	})
	t.Run("a new start time drops the exceptions it no longer names", func(t *testing.T) {
		e, a := utcWebEnv(t)
		e.must(alex, http.MethodPatch, a, `{"start":{"date":"2027-01-05","time":"01:30"},`+
			`"end":{"date":"2027-01-05","time":"02:30"},"tz":"Europe/Paris"}`, http.StatusOK, nil)
		text := e.textAt("arrosage.ics")
		if strings.Contains(text, "EXDATE") || strings.Contains(text, "RECURRENCE-ID") || len(e.shown()) != 6 {
			t.Errorf("shown %q\n%s", e.shown(), text)
		}
	})
	t.Run("a new zone keeps each exception on its occurrence", func(t *testing.T) {
		e, a := utcWebEnv(t)
		// The wall clock stays 23:30 (UTC's, #135): the series now follows
		// New York's, and its exceptions are written again in the new zone
		// (rekey).
		e.must(alex, http.MethodPatch, a, `{"tz":"America/New_York"}`, http.StatusOK, nil)
		text := e.textAt("arrosage.ics")
		// The UTC day 5 and 6 named the occurrences of the 5th and the 6th at
		// 23:30: they are those of New York's clock now.
		for _, want := range []string{"EXDATE;TZID=America/New_York:20270105T233000",
			"RECURRENCE-ID;TZID=America/New_York:20270106T233000"} {
			if !strings.Contains(text, want) {
				t.Fatalf("no %q in\n%s", want, text)
			}
		}
		var days []string
		for _, o := range e.window(alex, "2027-01-01T00:00:00Z", "2027-01-20T00:00:00Z") {
			days = append(days, o.Start.Date+" "+o.Title)
		}
		want := []string{"2027-01-04 Arrosage", "2027-01-07 Arrosage tardif", "2027-01-07 Arrosage", "2027-01-08 Arrosage",
			"2027-01-09 Arrosage"}
		if !slices.Equal(days, want) {
			t.Errorf("shown %q, want %q\n%s", days, want, text)
		}
	})
}

// TestReadICSKeysOfAUTCSeries (#74): the reader of files (readICSIn, the
// oracle of the export's round trip) keys the exceptions of a series
// written in UTC as the device counts them: in Paris the DATE 20270105
// names the occurrence of 00:30 on the 6th. It shows nowhere else: what an
// import displays is read again from the kept text (deriveEvent).
func TestReadICSKeysOfAUTCSeries(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	body := string(eventText("keys@example.com", "DTSTART:20270104T233000Z\r\nDTEND:20270105T003000Z\r\nRRULE:FREQ=DAILY;COUNT=6\r\n",
		"EXDATE;VALUE=DATE:20270105\r\n", ""))
	file, err := readICSIn(context.Background(), strings.NewReader(body), 100, paris)
	if err != nil || len(file.items) != 1 {
		t.Fatalf("read %d items (%v)", len(file.items), err)
	}
	var keys []string
	for k := range file.items[0].xs {
		keys = append(keys, k)
	}
	if want := []string{"2027-01-06T00:30"}; !slices.Equal(keys, want) {
		t.Errorf("exceptions keyed %q, want %q", keys, want)
	}
}
