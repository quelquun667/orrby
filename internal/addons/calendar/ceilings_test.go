package calendar

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// errorCode sends a request that must answer want and returns its error code.
func (e *env) errorCode(who addon.UserID, method, target, body string, want int) string {
	e.t.Helper()
	var out struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	e.must(who, method, target, body, want, &out)
	return out.Error.Code
}

// get reads an event, or one of its occurrences.
func (e *env) get(who addon.UserID, target string) eventJSON {
	e.t.Helper()
	var out eventJSON
	e.must(who, http.MethodGet, target, "", http.StatusOK, &out)
	return out
}

// Changing the title of an event, from a browser in another zone that
// sends none, keeps its zone and its moment; so does the title of one
// occurrence.
func TestChangingTheTitleKeepsTheZone(t *testing.T) {
	e := newEnv(t)
	ev := e.create(alex, meeting)
	e.must(alex, http.MethodPatch, "/events/"+ev.ID, `{"title":"Point du jeudi"}`, http.StatusOK, nil)
	got := e.get(alex, "/events/"+ev.ID)
	if got.TZ != "Europe/Paris" || got.StartAt != ev.StartAt || got.Start != ev.Start {
		t.Errorf("after a new title: tz %q, start %v at %s; was %v at %s", got.TZ, got.Start, got.StartAt, ev.Start, ev.StartAt)
	}
	one := "/events/" + ev.ID + "?occurrence=2026-10-29T09:00"
	before := e.get(alex, one)
	e.must(alex, http.MethodPatch, one, `{"title":"Une fois"}`, http.StatusOK, nil)
	after := e.get(alex, one)
	if after.TZ != "Europe/Paris" || after.StartAt != before.StartAt || after.Title != "Une fois" {
		t.Errorf("one occurrence: %+v, was %+v", after, before)
	}
}

func TestCountCeiling(t *testing.T) {
	e := newEnv(t)
	e.seedDaily(alex, MaxEventsPerAccount-1, 8)
	last := e.create(alex, meeting)
	if code := e.errorCode(alex, http.MethodPost, "/events", meeting, http.StatusConflict); code != "calendar_too_many" {
		t.Errorf("one event too many: %q", code)
	}
	e.create(camille, meeting)
	// Changing and deleting still work at the ceiling.
	e.must(alex, http.MethodPatch, "/events/"+last.ID, `{"title":"Point"}`, http.StatusOK, nil)
	e.must(alex, http.MethodDelete, "/events/"+last.ID, "", http.StatusNoContent, nil)
	e.create(alex, meeting)
}

// seedExceptions adds n occurrences deleted on their own to the daily
// series id, from the day after start (a date), straight into the table.
func (e *env) seedExceptions(id string, owner addon.UserID, start string, n int) {
	e.t.Helper()
	if _, err := e.db.ExecContext(e.t.Context(), `WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM seq WHERE i < ?)
		INSERT INTO a_calendar_exceptions (event_id, owner_id, occurrence, cancelled, updated_at, calendar_id)
		SELECT ?, ?, date(?, '+' || i || ' days') || 'T08:00', 1, 0, (SELECT calendar_id FROM a_calendar_events WHERE id = ?)
		FROM seq`, n, id, int64(owner), start, id); err != nil {
		e.t.Fatal(err)
	}
}

func TestExceptionCeiling(t *testing.T) {
	e := newEnv(t)
	ev := e.create(alex, body("Café", "2026-01-01", "08:00", "2026-01-01", "08:30", "Europe/Paris", "daily", ""))
	e.seedExceptions(ev.ID, alex, "2026-01-01", MaxExceptionsPerEvent-1)
	last := "/events/" + ev.ID + "?occurrence=2029-01-01T08:00"
	e.must(alex, http.MethodPatch, last, `{"title":"Le dernier"}`, http.StatusOK, nil)
	if code := e.errorCode(alex, http.MethodDelete, "/events/"+ev.ID+"?occurrence=2029-01-02T08:00", "",
		http.StatusConflict); code != "calendar_too_many_exceptions" {
		t.Errorf("deleting one more: %q", code)
	}
	if code := e.errorCode(alex, http.MethodPatch, "/events/"+ev.ID+"?occurrence=2029-01-03T08:00", `{"title":"x"}`,
		http.StatusConflict); code != "calendar_too_many_exceptions" {
		t.Errorf("changing one more: %q", code)
	}
	// One already changed can be changed again, and "all" still works.
	e.must(alex, http.MethodPatch, last, `{"title":"Encore"}`, http.StatusOK, nil)
	e.must(alex, http.MethodPatch, "/events/"+ev.ID, `{"place":"Cuisine"}`, http.StatusOK, nil)
	if n := e.countRows(`SELECT count(*) FROM a_calendar_exceptions WHERE event_id = ?`, ev.ID); n != MaxExceptionsPerEvent {
		t.Errorf("%d exceptions", n)
	}
	if got := e.get(alex, "/events/"+ev.ID); got.Exceptions == nil || *got.Exceptions != MaxExceptionsPerEvent {
		t.Errorf("exceptions = %v", got.Exceptions)
	}
}

func TestTextCeiling(t *testing.T) {
	e := newEnv(t)
	small := e.create(alex, `{"title":"abc","start":{"date":"2026-11-20","time":"10:00"},
		"end":{"date":"2026-11-20","time":"11:00"},"tz":"Europe/Paris"}`)
	series := e.create(alex, body("s", "2026-11-02", "08:00", "2026-11-02", "09:00", "Europe/Paris", "weekly", ""))
	e.seedDaily(alex, 1, MaxBytesPerAccount-3-1-10)
	// 3 + 1 + (32 MiB - 14) + 10 = the ceiling, to the byte.
	e.create(alex, body("0123456789", "2026-11-21", "10:00", "2026-11-21", "11:00", "Europe/Paris", "none", ""))
	if code := e.errorCode(alex, http.MethodPost, "/events", meeting, http.StatusConflict); code != "calendar_too_much_text" {
		t.Errorf("create over the ceiling: %q", code)
	}
	if code := e.errorCode(alex, http.MethodPatch, "/events/"+small.ID, `{"description":"d"}`, http.StatusConflict); code != "calendar_too_much_text" {
		t.Errorf("grow over the ceiling: %q", code)
	}
	// The text of one occurrence counts too.
	if code := e.errorCode(alex, http.MethodPatch, "/events/"+series.ID+"?occurrence=2026-11-09T08:00", `{"title":"ss"}`,
		http.StatusConflict); code != "calendar_too_much_text" {
		t.Errorf("one occurrence over the ceiling: %q", code)
	}
	if got := e.get(alex, "/events/"+small.ID); got.Description == nil || *got.Description != "" {
		t.Errorf("description after the refusal = %v", got.Description)
	}
	e.must(alex, http.MethodPatch, "/events/"+small.ID, `{"title":"xyz"}`, http.StatusOK, nil)
	e.must(alex, http.MethodPatch, "/events/"+small.ID, `{"title":"x"}`, http.StatusOK, nil)
	e.must(alex, http.MethodPatch, "/events/"+small.ID, `{"description":"yz"}`, http.StatusOK, nil)
	e.must(alex, http.MethodPatch, "/events/"+small.ID, `{"description":"yzw"}`, http.StatusConflict, nil)
}

// Every write that makes the data grow asks the disk first; one that does
// not grow it works on a full disk.
func TestDiskAlmostFull(t *testing.T) {
	e := newEnv(t)
	ev := e.create(alex, meeting)
	room := int64(100)
	e.h.FreeRoom = &room
	if code := e.errorCode(alex, http.MethodPost, "/events", meeting, http.StatusInsufficientStorage); code != "calendar_disk_full" {
		t.Errorf("create on a full disk: %q", code)
	}
	if code := e.errorCode(alex, http.MethodPatch, "/events/"+ev.ID, `{"description":"`+strings.Repeat("x", 200)+`"}`,
		http.StatusInsufficientStorage); code != "calendar_disk_full" {
		t.Errorf("grow on a full disk: %q", code)
	}
	// A new exception is a new row, even with the same text.
	if code := e.errorCode(alex, http.MethodPatch, "/events/"+ev.ID+"?occurrence=2026-10-22T09:00", `{"colour":"red"}`,
		http.StatusInsufficientStorage); code != "calendar_disk_full" {
		t.Errorf("one occurrence on a full disk: %q", code)
	}
	if code := e.errorCode(alex, http.MethodPut, "/events/"+ev.ID+"/links/doc", "", http.StatusInsufficientStorage); code != "calendar_disk_full" {
		t.Errorf("link on a full disk: %q", code)
	}
	e.must(alex, http.MethodPatch, "/events/"+ev.ID, `{"title":"Point","colour":"red"}`, http.StatusOK, nil)
	if n := e.countRows(`SELECT count(*) FROM a_calendar_events`); n != 1 {
		t.Errorf("%d events after a refused creation", n)
	}
	if n := e.countRows(`SELECT count(*) FROM a_calendar_exceptions`); n != 0 {
		t.Errorf("%d exceptions after a refused change", n)
	}
}

// A series says how many of its occurrences were changed or deleted on
// their own, so the web app can warn before "all" drops them.
func TestExceptionsCount(t *testing.T) {
	e := newEnv(t)
	ev := e.create(alex, meeting)
	if ev.Exceptions == nil || *ev.Exceptions != 0 {
		t.Fatalf("a new series: %v", ev.Exceptions)
	}
	single := e.create(alex, `{"title":"Une fois","start":{"date":"2026-11-20","time":"10:00"},
		"end":{"date":"2026-11-20","time":"11:00"},"tz":"Europe/Paris"}`)
	if single.Exceptions != nil || e.get(alex, "/events/"+single.ID).Exceptions != nil {
		t.Error("an event that does not repeat has no exceptions to count")
	}
	e.must(alex, http.MethodDelete, "/events/"+ev.ID+"?occurrence=2026-10-22T09:00", "", http.StatusNoContent, nil)
	var changed eventJSON
	e.must(alex, http.MethodPatch, "/events/"+ev.ID+"?occurrence=2026-11-12T09:00", `{"title":"Ailleurs"}`, http.StatusOK, &changed)
	count := func(j eventJSON) int {
		t.Helper()
		if j.Exceptions == nil {
			t.Fatalf("no count in %+v", j)
		}
		return *j.Exceptions
	}
	if n := count(changed); n != 2 {
		t.Errorf("after one change: %d", n)
	}
	if n := count(e.get(alex, "/events/"+ev.ID)); n != 2 {
		t.Errorf("the series: %d", n)
	}
	if n := count(e.get(alex, "/events/"+ev.ID+"?occurrence=2026-10-29T09:00")); n != 2 {
		t.Errorf("one occurrence of it: %d", n)
	}
	var all eventJSON
	e.must(alex, http.MethodPatch, "/events/"+ev.ID, `{"title":"Point","until":"2026-11-05"}`, http.StatusOK, &all)
	if n := count(all); n != 1 {
		t.Errorf("the one changed past the last day still counted: %d", n)
	}
	// Another time for all: the answer says they were dropped.
	e.must(alex, http.MethodPatch, "/events/"+ev.ID, `{"until":"","start":{"date":"2026-10-15","time":"10:00"},
		"end":{"date":"2026-10-15","time":"11:00"}}`, http.StatusOK, &all)
	if n := count(all); n != 0 || e.countRows(`SELECT count(*) FROM a_calendar_exceptions`) != 0 {
		t.Errorf("after a new start: %d", n)
	}
	raw := e.do(alex, http.MethodGet, "/occurrences?from=2026-10-01T00:00:00Z&to=2026-11-01T00:00:00Z", "")
	var list struct {
		Occurrences []map[string]json.RawMessage `json:"occurrences"`
	}
	if err := json.Unmarshal(raw.Body.Bytes(), &list); err != nil || len(list.Occurrences) == 0 {
		t.Fatalf("window: %v %s", err, raw.Body)
	}
	if _, ok := list.Occurrences[0]["exceptions"]; ok {
		t.Error("a view carries no count")
	}
}
