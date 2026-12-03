package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
)

// TestPutHomeLayoutDuplicateKeys: a key given twice reads as the browser's
// JSON.parse reads it, the last one winning, in the body as in a block; a
// key is matched exactly ("Template" is not "template").
func TestPutHomeLayoutDuplicateKeys(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	admin := e.setupAdmin()

	rec := e.do(http.MethodPut, "/api/v1/home/layout",
		`{"template":"personal","template":"team","blocks":[{"id":"quota","hidden":true,"hidden":false,"id":"space"}]}`,
		withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	want := normalizeHomeLayout("team", []homeBlockJSON{{ID: "space"}})
	if got := homeLayoutIn(t, e, admin); !reflect.DeepEqual(got, want) {
		t.Errorf("layout = %+v, want %+v", got, want)
	}

	for body, field := range map[string]string{
		`{"template":"team","blocks":[],"blocks":"x"}`:                 "blocks",
		`{"template":"team","template":7,"blocks":[]}`:                 "template",
		`{"Template":"team","blocks":[]}`:                              "template",
		`{"template":"team","Blocks":[]}`:                              "blocks",
		`{"template":"team","blocks":[{"ID":"space","hidden":false}]}`: "blocks",
	} {
		rec := e.do(http.MethodPut, "/api/v1/home/layout", body, withCookie(admin))
		wantStatus(t, rec, http.StatusUnprocessableEntity)
		var got struct {
			Error struct {
				Fields map[string]string `json:"fields"`
			} `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Error.Fields[field] == "" {
			t.Errorf("%s: fields = %v (%v), want %s", body, got.Error.Fields, err, field)
		}
	}
	if got := homeLayoutIn(t, e, admin); !reflect.DeepEqual(got, want) {
		t.Errorf("after the refused bodies = %+v, want %+v kept", got, want)
	}
}

// TestHomeLayoutStoredValueCorrupted: a stored value that does not read as
// a layout gives the audience's default (team here, not personal), GET
// /home still answers, and the next save replaces it.
func TestHomeLayoutStoredValueCorrupted(t *testing.T) {
	t.Parallel()
	for _, stored := range []string{
		// The column only takes valid JSON (a CHECK of user_prefs), so what
		// can be found there is JSON that is not a layout.
		`null`, `"personal"`, `{"template":null,"blocks":[]}`,
		`{"template":"team","blocks":"x"}`, `{"template":"team","blocks":[{"id":1,"hidden":false}]}`,
		`{"template":"team","blocks":[{"id":"space","hidden":"yes"}]}`,
	} {
		t.Run(stored, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			admin := e.setupAdmin()
			e.exec(`UPDATE settings SET value = 'team' WHERE key = 'audience'`)
			e.exec(`INSERT INTO user_prefs (user_id, key, value) SELECT id, 'home.layout', ? FROM users`, stored)
			if got := homeLayoutIn(t, e, admin); !reflect.DeepEqual(got, defaultHomeLayout("team")) {
				t.Errorf("layout = %+v, want the team default", got)
			}
			body := map[string]any{"template": "personal", "blocks": []map[string]any{{"id": "quota", "hidden": false}}}
			wantStatus(t, e.do(http.MethodPut, "/api/v1/home/layout", body, withCookie(admin)), http.StatusOK)
			want := normalizeHomeLayout("personal", []homeBlockJSON{{ID: "quota"}})
			if got := homeLayoutIn(t, e, admin); !reflect.DeepEqual(got, want) {
				t.Errorf("after a save = %+v, want %+v", got, want)
			}
		})
	}
}

// TestHomeLayoutTwoTabsSaveInTurn: two sessions of one account save one
// after the other, each from what it was shown: the last save wins whole
// (no mix of both), and each session's next GET /home shows it at once,
// the 2 s memo of the first one notwithstanding.
func TestHomeLayoutTwoTabsSaveInTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tabA := e.setupAdmin()
	rec := e.login("admin", adminPassword, false)
	wantStatus(t, rec, http.StatusOK)
	tabB := sessionCookieOf(t, rec)
	// Both tabs drew the default, and the memo keeps it.
	homeLayoutIn(t, e, tabA)
	homeLayoutIn(t, e, tabB)

	first := map[string]any{"template": "personal", "blocks": []map[string]any{{"id": "space", "hidden": true}}}
	wantStatus(t, e.do(http.MethodPut, "/api/v1/home/layout", first, withCookie(tabA)), http.StatusOK)
	second := map[string]any{"template": "team", "blocks": []map[string]any{{"id": "recent", "hidden": false}}}
	rec = e.do(http.MethodPut, "/api/v1/home/layout", second, withCookie(tabB))
	wantStatus(t, rec, http.StatusOK)

	want := normalizeHomeLayout("team", []homeBlockJSON{{ID: "recent"}})
	var answered homeLayoutJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &answered); err != nil || !reflect.DeepEqual(answered, want) {
		t.Errorf("answer = %+v (%v), want %+v", answered, err, want)
	}
	for name, tab := range map[string]*http.Cookie{"tab A": tabA, "tab B": tabB} {
		if got := homeLayoutIn(t, e, tab); !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %+v, want %+v", name, got, want)
		}
	}
}
