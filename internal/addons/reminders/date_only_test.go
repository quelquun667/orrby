package reminders

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// clockOf is a time of day of the JSON.
func clockOf(s string) *string { return &s }

// TestDateOnlyFromDevices: a DUE or DTSTART of VALUE=DATE (tasks.org,
// Thunderbird) is a date without a time: time null in the JSON (no 9:00
// made up), dueAt the start of its day in its zone.
func TestDateOnlyFromDevices(t *testing.T) {
	e := newEnv(t)
	for href, corpus := range map[string]string{
		"poubelles.ics": "tasksorg-recurring-todo.ics",
		"valise.ics":    "thunderbird-todo-subtask.ics",
	} {
		e.mustPut(alex, href, readCorpus(t, corpus))
		j := e.jsonOf(alex, href)
		if j.Due == nil || j.Due.Time != nil || j.DueAt == nil {
			t.Fatalf("%s: due %+v, want a date without a time", corpus, j.Due)
		}
		if want := j.Due.Date + "T00:00:00.000Z"; j.Due.TZ != "UTC" || *j.DueAt != want {
			t.Errorf("%s: dueAt %s in %s, want %s", corpus, *j.DueAt, j.Due.TZ, want)
		}
	}
}

// TestDateOnlyOverdue: a reminder without a time is overdue once its day
// is over in its zone, not from its start.
func TestDateOnlyOverdue(t *testing.T) {
	e := newEnv(t) // 17 November, 10:00 in Paris
	var r reminderJSON
	e.must(alex, http.MethodPost, "/reminders",
		`{"title":"Pain","due":{"date":"2026-11-17","time":null,"tz":"Europe/Paris"}}`, http.StatusCreated, &r)
	if r.Due == nil || r.Due.Time != nil || r.DueAt == nil || *r.DueAt != "2026-11-16T23:00:00.000Z" {
		t.Fatalf("created: due %+v at %v", r.Due, r.DueAt)
	}
	for _, c := range []struct {
		now            time.Time
		overdue, today int64
	}{
		{time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC), 0, 1},
		{time.Date(2026, 11, 17, 22, 59, 0, 0, time.UTC), 0, 1}, // 23:59 in Paris
		{time.Date(2026, 11, 17, 23, 0, 0, 0, time.UTC), 1, 1},  // midnight in Paris
	} {
		e.h.Clock = c.now
		var s summary
		e.must(alex, http.MethodGet, "/summary?until=2026-11-17T23:00:00Z", "", http.StatusOK, &s)
		if s.Overdue != c.overdue || s.Today != c.today {
			t.Errorf("at %s: overdue %d today %d, want %d and %d", c.now, s.Overdue, s.Today, c.overdue, c.today)
		}
	}
}

// TestDateOnlyTicked: a repeating reminder without a time ticked in the
// web moves from date to date and stays without a time, in the columns and
// in its text.
func TestDateOnlyTicked(t *testing.T) {
	e := newEnv(t) // Tuesday 17 November 2026
	e.mustPut(alex, "poubelles.ics", readCorpus(t, "tasksorg-recurring-todo.ics"))
	j := e.jsonOf(alex, "poubelles.ics")
	var out reminderJSON
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"done":true}`, http.StatusOK, &out)
	if out.Done || out.Due == nil || out.Due.Time != nil || out.Due.Date != "2026-11-21" {
		t.Fatalf("ticked: done %v due %+v, want Saturday 21 November without a time", out.Done, out.Due)
	}
	it, _ := e.get(alex, "poubelles.ics")
	if text := string(it.Data); !strings.Contains(text, "DUE;VALUE=DATE:20261121\r\n") {
		t.Errorf("the text:\n%s", text)
	}
}

// TestDateOnlyWritten: a reminder made in the web without a time is
// written DUE;VALUE=DATE, with a DTSTART and an UNTIL of the same type and
// no zone; a time cleared on a device's to-do turns its DUE and DTSTART
// into dates; saving the same date leaves a kept text as it is.
func TestDateOnlyWritten(t *testing.T) {
	e := newEnv(t)
	var r reminderJSON
	e.must(alex, http.MethodPost, "/reminders", `{"title":"Poubelles","due":{"date":"2026-11-19","time":null,`+
		`"tz":"Europe/Paris"},"rule":{"freq":"weekly","interval":1,"days":["TH"],"until":"2026-12-31"}}`,
		http.StatusCreated, &r)
	it, _ := e.get(alex, r.ID+"@orrby.ics")
	text := string(it.Data)
	for _, want := range []string{"DUE;VALUE=DATE:20261119\r\n", "DTSTART;VALUE=DATE:20261119\r\n", "UNTIL=20261231\r\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in the generated text:\n%s", want, text)
		}
	}
	if strings.Contains(text, "VTIMEZONE") || strings.Contains(text, "TZID") {
		t.Errorf("a zone in the text of a date:\n%s", text)
	}

	// The time cleared on Apple's to-do (DTSTART and DUE at 9:00 in Paris).
	e.mustPut(alex, "plantes.ics", readCorpus(t, "apple-reminder-advanced.ics"))
	j := e.jsonOf(alex, "plantes.ics")
	var out reminderJSON
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID,
		`{"due":{"date":"2026-12-14","time":null,"tz":"Europe/Paris"}}`, http.StatusOK, &out)
	if out.Due == nil || out.Due.Time != nil {
		t.Fatalf("time cleared: %+v", out.Due)
	}
	it, _ = e.get(alex, "plantes.ics")
	text = string(it.Data)
	for _, want := range []string{"\r\nDUE;VALUE=DATE:20261214\r\n", "\r\nDTSTART;VALUE=DATE:20261214\r\n", "RRULE:FREQ=WEEKLY"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q once the time is cleared:\n%s", want, text)
		}
	}

	// Saved again with the same date and no time: the kept text does not move.
	before, _ := e.get(alex, "plantes.ics")
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"title":"`+out.Title+`",`+
		`"due":{"date":"2026-12-14","time":null,"tz":"`+out.Due.TZ+`"}}`, http.StatusOK, &out)
	if after, _ := e.get(alex, "plantes.ics"); string(after.Data) != string(before.Data) {
		t.Errorf("saved unchanged, the text moved:\n%s\n---\n%s", before.Data, after.Data)
	}

	// A time given back: the date-time of Paris again.
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID,
		`{"due":{"date":"2026-12-14","time":"08:30","tz":"Europe/Paris"}}`, http.StatusOK, &out)
	if out.Due == nil || out.Due.Time == nil || *out.Due.Time != "08:30" {
		t.Fatalf("time given back: %+v", out.Due)
	}
	it, _ = e.get(alex, "plantes.ics")
	if text := string(it.Data); !strings.Contains(text, "\r\nDUE;TZID=Europe/Paris:20261214T083000\r\n") ||
		!strings.Contains(text, "\r\nDTSTART;TZID=Europe/Paris:20261214T") {
		t.Errorf("time given back, the text:\n%s", text)
	}
}
