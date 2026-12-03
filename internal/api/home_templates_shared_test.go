package api

import (
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"testing"
)

// readSharedTemplates reads testdata/home-templates.json, the one copy of the
// home templates that both this package and web/src/lib/api/v02b-api.test.ts
// (against HOME_TEMPLATES in types.ts) are checked against.
func readSharedTemplates(t *testing.T) map[string]homeLayoutJSON {
	t.Helper()
	raw, err := os.ReadFile("testdata/home-templates.json")
	if err != nil {
		t.Fatal(err)
	}
	var shared map[string]homeLayoutJSON
	if err := json.Unmarshal(raw, &shared); err != nil {
		t.Fatal(err)
	}
	if len(shared) != 2 {
		t.Fatalf("shared file has %d templates, want personal and team", len(shared))
	}
	return shared
}

// TestHomeTemplatesMatchTheSharedFile: the templates of home_layout.go equal
// the shared JSON, and GET /home sends exactly that for each audience. Changing
// a template on one side only fails here or in the web test of the same file.
func TestHomeTemplatesMatchTheSharedFile(t *testing.T) {
	t.Parallel()
	shared := readSharedTemplates(t)
	for _, audience := range []string{"personal", "team"} {
		t.Run(audience, func(t *testing.T) {
			t.Parallel()
			want, ok := shared[audience]
			if !ok {
				t.Fatalf("no %q template in the shared file", audience)
			}
			if got := defaultHomeLayout(audience); !reflect.DeepEqual(got, want) {
				t.Errorf("defaultHomeLayout(%q) = %+v, want %+v", audience, got, want)
			}
			e := newEnv(t)
			admin := e.setupAdmin()
			e.exec(`UPDATE settings SET value = ? WHERE key = 'audience'`, audience)
			rec := e.do(http.MethodGet, "/api/v1/home", nil, withCookie(admin))
			wantStatus(t, rec, http.StatusOK)
			var body struct {
				Layout homeLayoutJSON `json:"layout"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(body.Layout, want) {
				t.Errorf("GET /home layout = %+v, want %+v", body.Layout, want)
			}
		})
	}
}
