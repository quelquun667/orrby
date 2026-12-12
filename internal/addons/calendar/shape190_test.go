package calendar

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// raw decodes the JSON answer of a request as a map, so the tests see the
// keys a client sees: a key that is absent, null or set.
func (e *env) raw(who addon.UserID, method, target, body string, want int) map[string]json.RawMessage {
	e.t.Helper()
	rec := e.do(who, method, target, body)
	if rec.Code != want {
		e.t.Fatalf("%s %s = %d %s, want %d", method, target, rec.Code, rec.Body, want)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		e.t.Fatalf("%s %s: %v in %s", method, target, err, rec.Body)
	}
	return m
}

// TestEventShape190: an event answers with its calendar and the level of
// the caller there; a new event with no colour chosen says colour null (it
// takes its calendar's), an event of before 1.9.0 keeps the colour it had.
func TestEventShape190(t *testing.T) {
	e := newEnv(t)
	// The default calendar of Alex, as the page asks for it.
	cals := e.calendars(alex)
	if len(cals) != 1 {
		t.Fatalf("%d calendars at first, want the default one", len(cals))
	}
	def := cals[0].ID

	fresh := e.raw(alex, http.MethodPost, "/events", evBody("Neuf", ""), http.StatusCreated)
	if string(fresh["colour"]) != "null" {
		t.Errorf("new event without a colour: colour = %s, want null", fresh["colour"])
	}
	if string(fresh["calendarId"]) != `"`+def+`"` || string(fresh["level"]) != `"owner"` {
		t.Errorf("new event: calendarId %s level %s, want %q owner", fresh["calendarId"], fresh["level"], def)
	}
	chosen := e.raw(alex, http.MethodPost, "/events", evBody("Choisi", `,"colour":"blue"`), http.StatusCreated)
	if string(chosen["colour"]) != `"blue"` {
		t.Errorf("event with a colour chosen: colour = %s, want \"blue\"", chosen["colour"])
	}

	// An event as 1.8.0 stored it: a colour of its own, in the default calendar.
	if _, err := e.db.ExecContext(t.Context(), `INSERT INTO a_calendar_events (id, owner_id, calendar_id, title, title_key,
		colour, start_local, end_local, tz, start_at, end_at, repeat, created_at, updated_at)
		VALUES (7001, ?, (SELECT id FROM a_calendar_calendars WHERE owner_id = ? AND legacy = 1), 'Ancien', 'ancien',
		'green', '2026-11-24T14:30', '2026-11-24T15:00', 'UTC', 0, 0, 'none', 0, 0)`, int64(alex), int64(alex)); err != nil {
		t.Fatal(err)
	}
	old := e.raw(alex, http.MethodGet, "/events/7001", "", http.StatusOK)
	if string(old["colour"]) != `"green"` {
		t.Errorf("event of 1.8.0: colour = %s, want \"green\"", old["colour"])
	}
	if string(old["calendarId"]) != `"`+def+`"` || string(old["level"]) != `"owner"` {
		t.Errorf("event of 1.8.0: calendarId %s level %s, want %q owner", old["calendarId"], old["level"], def)
	}

	// Shared, the event tells the level of each caller: Read for Camille.
	cal := e.newCalendar(alex, "Partagé")
	e.shareWith(alex, cal.ID, camille, "read")
	ev := e.raw(alex, http.MethodPost, "/events", evBody("Vu", inCal(cal.ID)), http.StatusCreated)
	var id string
	if err := json.Unmarshal(ev["id"], &id); err != nil {
		t.Fatal(err)
	}
	seen := e.raw(camille, http.MethodGet, "/events/"+id, "", http.StatusOK)
	if string(seen["level"]) != `"read"` || string(seen["calendarId"]) != `"`+cal.ID+`"` {
		t.Errorf("shared event as Camille: calendarId %s level %s, want %q read", seen["calendarId"], seen["level"], cal.ID)
	}
}

// TestCalendarsShape190: GET /calendars answers {"calendars": [...]}, each
// with its level, and never says how many people a share reaches to
// someone who is not an administrator (S9).
func TestCalendarsShape190(t *testing.T) {
	e := newEnv(t)
	cal := e.newCalendar(alex, "Partagé")
	e.shareWith(alex, cal.ID, camille, "edit")
	for _, who := range []addon.UserID{alex, camille} {
		rec := e.do(who, http.MethodGet, "/calendars", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /calendars as %d = %d %s", who, rec.Code, rec.Body)
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &top); err != nil {
			t.Fatal(err)
		}
		if len(top) != 1 {
			t.Errorf("as %d: keys %v, want only calendars", who, top)
		}
		var list []map[string]json.RawMessage
		if err := json.Unmarshal(top["calendars"], &list); err != nil || len(list) == 0 {
			t.Fatalf("as %d: calendars = %s (%v)", who, top["calendars"], err)
		}
		for _, c := range list {
			if lv := string(c["level"]); lv == "" || lv == "null" || lv == `""` {
				t.Errorf("as %d: a calendar without level: %v", who, c)
			}
		}
		if strings.Contains(rec.Body.String(), "people") {
			t.Errorf("as %d, not an administrator: people in %s", who, rec.Body)
		}
	}
	// The levels themselves: Camille sees Alex's calendar at edit.
	for _, c := range e.calendars(camille) {
		if c.ID == cal.ID && c.Level != "edit" {
			t.Errorf("level of the shared calendar for Camille = %q, want edit", c.Level)
		}
	}
}
