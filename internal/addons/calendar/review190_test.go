package calendar

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// TestHomeZoneOwnerOnly: the zone of a calendar (home_tz) is a setting of
// the calendar: a person who may edit its events (Edit) sends homeTz
// without changing it, the owner changes it.
func TestHomeZoneOwnerOnly(t *testing.T) {
	e := newEnv(t)
	ev := e.create(alex, evBody("Réunion", ""))
	cid := e.calendars(alex)[0].ID
	e.shareWith(alex, cid, camille, "edit")
	e.must(camille, http.MethodPatch, "/events/"+ev.ID, `{"title":"Changé","homeTz":"Asia/Tokyo"}`, http.StatusOK, nil)
	e.must(camille, http.MethodPost, "/events", evBody("Autre", inCal(cid)+`,"homeTz":"Asia/Tokyo"`), http.StatusCreated, nil)
	if got := e.homeTZ(); got != "" {
		t.Fatalf("home_tz after an Edit sent homeTz = %q, want it unchanged", got)
	}
	if got := e.get(alex, "/events/"+ev.ID); got.Title != "Changé" {
		t.Fatalf("the event was not changed: %+v", got)
	}
	e.must(alex, http.MethodPatch, "/events/"+ev.ID, `{"title":"Encore","homeTz":"Asia/Tokyo"}`, http.StatusOK, nil)
	if got := e.homeTZ(); got != "Asia/Tokyo" {
		t.Fatalf("home_tz after the owner sent homeTz = %q, want Asia/Tokyo", got)
	}
}

// TestSharedCountHidden: the number of entries of a calendar's share is the
// owner's alone: a person at Read or Edit reads 0 (S6).
func TestSharedCountHidden(t *testing.T) {
	e := newEnv(t)
	club := e.newCalendar(alex, "Club")
	e.shareWith(alex, club.ID, camille, "read")
	find := func(who addon.UserID) calendarJSON {
		t.Helper()
		for _, c := range e.calendars(who) {
			if c.ID == club.ID {
				return c
			}
		}
		t.Fatalf("no calendar %s for %d", club.ID, who)
		return calendarJSON{}
	}
	for _, level := range []string{"read", "edit"} {
		e.shareWith(alex, club.ID, camille, level)
		if c := find(camille); c.Level != level || c.Shared != 0 {
			t.Fatalf("as %s: level %s, shared %d, want shared 0", level, c.Level, c.Shared)
		}
		if c := find(alex); c.Shared != 1 {
			t.Fatalf("as the owner (camille at %s): shared %d, want 1", level, c.Shared)
		}
	}
}

// TestSyncPutReadBeforeText: a device of a person below Edit is refused
// with need-privileges before its text is read: a text that is not iCalendar
// changes nothing to the answer.
func TestSyncPutReadBeforeText(t *testing.T) {
	e := newEnv(t)
	club := e.newCalendar(camille, "Club")
	e.shareWith(camille, club.ID, alex, "read")
	var se *addon.SyncError
	_, err := e.a.Put(t.Context(), alex, "e-"+club.ID, addon.SyncPut{Href: "x.ics", Body: []byte("not iCalendar at all")})
	if !errors.As(err, &se) || se.Status != http.StatusForbidden || se.Code != "caldav_read_only" || se.Privilege != "bind" {
		t.Fatalf("PUT of a bad text as Read = %v, want caldav_read_only (bind)", err)
	}
}

// TestWindowAllDayFirstCut: when the window keeps one occurrence only, it is
// the one over the whole day, not the timed one that starts with it and has
// the first title.
func TestWindowAllDayFirstCut(t *testing.T) {
	api, db := seedWindow(t, windowSeed{cals: 1, perCal: 1})
	day := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO a_calendar_events (id, owner_id, calendar_id, title, title_key,
			colour, text_bytes, all_day, start_local, end_local, tz, start_at, end_at, repeat, anchor_day, anchor_month,
			created_at, updated_at)
		SELECT 900001, 2, id, 'A timed', 'a timed', 'teal', 7, 0, '2026-11-02T00:00', '2026-11-02T01:00', 'UTC', ?, ?,
			'daily', 2, 11, 0, 0 FROM a_calendar_calendars
		UNION ALL SELECT 900002, 2, id, 'B all day', 'b all day', 'teal', 9, 1, '2026-11-02T00:00', '2026-11-03T00:00', 'UTC',
			?, ?, 'daily', 2, 11, 0, 0 FROM a_calendar_calendars`,
		day.UnixMilli(), day.Add(time.Hour).UnixMilli(), day.UnixMilli(), day.Add(24*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"/occurrences?from=2026-11-03T00:00:00Z&to=2026-11-05T00:00:00Z&limit=1", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `"B all day"`) || strings.Contains(body, `"A timed"`) {
		t.Fatalf("window of one = %d %.600s", rec.Code, body)
	}
}
