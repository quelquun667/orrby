package reminders

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// raw decodes the JSON answer of a request as a map, so the tests see the
// keys a client sees.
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

// TestReminderShape190: a reminder answers with its list and the level of
// the caller there, new or shared.
func TestReminderShape190(t *testing.T) {
	e := newEnv(t)
	def := e.legacyInfo(alex).ID
	fresh := e.raw(alex, http.MethodPost, "/reminders", `{"title":"Pain"}`, http.StatusCreated)
	if string(fresh["listId"]) != `"`+def+`"` || string(fresh["level"]) != `"owner"` {
		t.Errorf("new reminder: listId %s level %s, want %q owner", fresh["listId"], fresh["level"], def)
	}
	l := e.newList(alex, "Courses")
	e.share(l.ID, alex, user(camille, addonshare.Read))
	r := e.add(alex, l.ID, "Lait")
	seen := e.raw(camille, http.MethodGet, "/reminders/"+r.ID, "", http.StatusOK)
	if string(seen["listId"]) != `"`+l.ID+`"` || string(seen["level"]) != `"read"` {
		t.Errorf("shared reminder as Camille: listId %s level %s, want %q read", seen["listId"], seen["level"], l.ID)
	}
}

// TestListsShape190: GET /lists answers {"lists": [...]}, each with its
// level, and never says how many people a share reaches to someone who is
// not an administrator (S9).
func TestListsShape190(t *testing.T) {
	e := newEnv(t)
	l := e.newList(alex, "Courses")
	e.share(l.ID, alex, user(camille, addonshare.Edit))
	for _, who := range []addon.UserID{alex, camille} {
		rec := e.do(who, http.MethodGet, "/lists", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /lists as %d = %d %s", who, rec.Code, rec.Body)
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &top); err != nil {
			t.Fatal(err)
		}
		if len(top) != 1 {
			t.Errorf("as %d: keys %v, want only lists", who, top)
		}
		var list []map[string]json.RawMessage
		if err := json.Unmarshal(top["lists"], &list); err != nil || len(list) == 0 {
			t.Fatalf("as %d: lists = %s (%v)", who, top["lists"], err)
		}
		for _, c := range list {
			if lv := string(c["level"]); lv == "" || lv == "null" || lv == `""` {
				t.Errorf("as %d: a list without level: %v", who, c)
			}
		}
		if strings.Contains(rec.Body.String(), "people") {
			t.Errorf("as %d, not an administrator: people in %s", who, rec.Body)
		}
	}
	for _, c := range e.lists(camille) {
		if c.ID == l.ID && c.Level != "edit" {
			t.Errorf("level of the shared list for Camille = %q, want edit", c.Level)
		}
	}
}
