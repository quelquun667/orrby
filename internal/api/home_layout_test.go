package api

import (
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
)

// homeLayoutCase is one case of testdata/home-layout-cases.json, the file
// web/src/lib/home/layout-cases.test.ts checks the web app against.
type homeLayoutCase struct {
	Name   string            `json:"name"`
	Body   json.RawMessage   `json:"body"`
	Status int               `json:"status"`
	Layout *homeLayoutJSON   `json:"layout"`
	Fields map[string]string `json:"fields"`
}

func readHomeLayoutCases(t *testing.T) []homeLayoutCase {
	t.Helper()
	raw, err := os.ReadFile("testdata/home-layout-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Cases []homeLayoutCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Cases) < 10 {
		t.Fatalf("%d cases, the file was not read", len(doc.Cases))
	}
	return doc.Cases
}

// homeLayoutIn is the layout GET /home sends.
func homeLayoutIn(t *testing.T, e *testEnv, cookie *http.Cookie) homeLayoutJSON {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/v1/home", nil, withCookie(cookie))
	wantStatus(t, rec, http.StatusOK)
	var body struct {
		Layout homeLayoutJSON `json:"layout"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Layout
}

// TestPutHomeLayoutSharedCases runs every shared case on the real route, each
// from an account with no saved layout: the answer, then what GET /home sends
// right after (the clock stands still within a case, so a kept answer would
// show).
func TestPutHomeLayoutSharedCases(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	user := e.setupAdmin()
	personal := defaultHomeLayout("personal")
	for _, c := range readHomeLayoutCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			e.exec(`DELETE FROM user_prefs`)
			e.clock = e.clock.Add(homeMemoTTL) // the previous case's answer is stale
			if got := homeLayoutIn(t, e, user); !reflect.DeepEqual(got, personal) {
				t.Fatalf("before = %+v, want the personal default", got)
			}

			rec := e.do(http.MethodPut, "/api/v1/home/layout", c.Body, withCookie(user))
			if c.Status != http.StatusOK {
				d := wantError(t, rec, c.Status, "validation")
				if !reflect.DeepEqual(d.Fields, c.Fields) {
					t.Errorf("fields = %v, want %v", d.Fields, c.Fields)
				}
				if got := homeLayoutIn(t, e, user); !reflect.DeepEqual(got, personal) {
					t.Errorf("after a refusal = %+v, want the default kept", got)
				}
				return
			}
			wantStatus(t, rec, http.StatusOK)
			var got homeLayoutJSON
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, *c.Layout) {
				t.Errorf("answer = %+v, want %+v", got, *c.Layout)
			}
			if after := homeLayoutIn(t, e, user); !reflect.DeepEqual(after, *c.Layout) {
				t.Errorf("GET /home after = %+v, want %+v", after, *c.Layout)
			}
		})
	}
}

// TestHomeLayoutFollowsTheAccount: a layout saved in one browser shows in
// another session of the same account at once, never for another account,
// and the memo of the account that saved is dropped even though the clock
// stands still.
func TestHomeLayoutFollowsTheAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	admin := e.setupAdmin()
	e.exec(`UPDATE settings SET value = 'team' WHERE key = 'audience'`)
	e.createUser(admin, "leo", false)
	rec := e.login("leo", userPassword, false)
	wantStatus(t, rec, http.StatusOK)
	leo := sessionCookieOf(t, rec)

	team := defaultHomeLayout("team")
	if got := homeLayoutIn(t, e, admin); !reflect.DeepEqual(got, team) {
		t.Fatalf("admin before = %+v, want the team default", got)
	}
	if got := homeLayoutIn(t, e, leo); !reflect.DeepEqual(got, team) {
		t.Fatalf("leo before = %+v, want the team default", got)
	}

	body := map[string]any{"template": "personal", "blocks": []map[string]any{
		{"id": "recent", "hidden": false}, {"id": "space", "hidden": true},
	}}
	wantStatus(t, e.do(http.MethodPut, "/api/v1/home/layout", body, withCookie(admin)), http.StatusOK)
	want := homeLayoutJSON{Template: "personal", Blocks: []homeBlockJSON{
		{ID: "recent"}, {ID: "favorites"}, {ID: "teamSpaces", Hidden: true}, {ID: "quota", Hidden: true}, {ID: "space", Hidden: true}, {ID: "devices"},
	}}
	if got := homeLayoutIn(t, e, admin); !reflect.DeepEqual(got, want) {
		t.Errorf("same session after = %+v, want %+v", got, want)
	}
	rec = e.login("admin", adminPassword, false)
	wantStatus(t, rec, http.StatusOK)
	other := sessionCookieOf(t, rec)
	if got := homeLayoutIn(t, e, other); !reflect.DeepEqual(got, want) {
		t.Errorf("another browser = %+v, want %+v", got, want)
	}
	if got := homeLayoutIn(t, e, leo); !reflect.DeepEqual(got, team) {
		t.Errorf("leo after = %+v, want the team default", got)
	}

	// Saving again replaces the row.
	body = map[string]any{"template": "team", "blocks": []map[string]any{}}
	wantStatus(t, e.do(http.MethodPut, "/api/v1/home/layout", body, withCookie(other)), http.StatusOK)
	if got := homeLayoutIn(t, e, admin); !reflect.DeepEqual(got, team) {
		t.Errorf("after the second save = %+v, want %+v", got, team)
	}
	var rows int
	if err := e.db.QueryRowContext(t.Context(), `SELECT count(*) FROM user_prefs WHERE key = 'home.layout'`).Scan(&rows); err != nil || rows != 1 {
		t.Errorf("user_prefs rows = %d (%v), want 1", rows, err)
	}
}

// TestHomeLayoutStoredByAnOlderOrNewerVersion: what GET /home makes of a
// stored value it did not write itself. A layout saved by 0.2 still loads
// once a block exists that it does not list, and one with ids or a template
// of a newer version (after a downgrade) loads as well as it can.
func TestHomeLayoutStoredByAnOlderOrNewerVersion(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, stored string
		want         homeLayoutJSON
	}{
		{
			"a 0.2 layout without a block added later",
			`{"template":"team","blocks":[{"id":"recent","hidden":false},{"id":"teamSpaces","hidden":true}]}`,
			homeLayoutJSON{Template: "team", Blocks: []homeBlockJSON{
				{ID: "recent"}, {ID: "favorites"}, {ID: "space", Hidden: true}, {ID: "devices", Hidden: true}, {ID: "teamSpaces", Hidden: true}, {ID: "quota"},
			}},
		},
		{
			"a block of a newer version",
			`{"template":"personal","blocks":[{"id":"weather","hidden":false},{"id":"quota","hidden":false},{"id":"space","hidden":false},{"id":"recent","hidden":false},{"id":"favorites","hidden":true},{"id":"teamSpaces","hidden":true}]}`,
			homeLayoutJSON{Template: "personal", Blocks: []homeBlockJSON{
				{ID: "quota"}, {ID: "space"}, {ID: "devices"}, {ID: "recent"}, {ID: "favorites", Hidden: true}, {ID: "teamSpaces", Hidden: true},
			}},
		},
		{"a template of a newer version", `{"template":"family","blocks":[]}`, defaultHomeLayout("personal")},
		{"not a layout at all", `[1, 2]`, defaultHomeLayout("personal")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			admin := e.setupAdmin()
			e.exec(`INSERT INTO user_prefs (user_id, key, value) SELECT id, 'home.layout', ? FROM users`, c.stored)
			if got := homeLayoutIn(t, e, admin); !reflect.DeepEqual(got, c.want) {
				t.Errorf("layout = %+v, want %+v", got, c.want)
			}
		})
	}
}

// TestPutHomeLayoutRefusesBadJSON: a body that is not a JSON object is a
// 400, like the other routes; a body too large too.
func TestPutHomeLayoutRefusesBadJSON(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	admin := e.setupAdmin()
	for _, body := range []string{`{`, `[]`, `"team"`, `{"template":"team","blocks":[]} {}`,
		`{"template":"team","blocks":[],"x":"` + strings.Repeat("a", maxBodyBytes) + `"}`} {
		wantError(t, e.do(http.MethodPut, "/api/v1/home/layout", body, withCookie(admin)), http.StatusBadRequest, "bad_request")
	}
	if got := homeLayoutIn(t, e, admin); !reflect.DeepEqual(got, defaultHomeLayout("personal")) {
		t.Errorf("layout = %+v, want the default kept", got)
	}
}

// TestNormalizeHomeLayoutKeepsTheTemplates: normalizing never changes the
// templates themselves, and every template lists every block once.
func TestNormalizeHomeLayoutKeepsTheTemplates(t *testing.T) {
	t.Parallel()
	for name := range homeTemplates {
		got := normalizeHomeLayout(name, nil)
		got.Blocks[0].Hidden = !got.Blocks[0].Hidden
		if !reflect.DeepEqual(normalizeHomeLayout(name, nil), defaultHomeLayout(name)) {
			t.Errorf("%s: the template was changed through a normalized layout", name)
		}
	}
	ids := func(bs []homeBlockJSON) map[string]bool {
		m := map[string]bool{}
		for _, b := range bs {
			m[b.ID] = true
		}
		return m
	}
	if p, tm := ids(homeTemplates["personal"]), ids(homeTemplates["team"]); !reflect.DeepEqual(p, tm) || len(p) != len(homeTemplates["team"]) {
		t.Errorf("the templates do not list the same blocks once: %v, %v", p, tm)
	}
}
