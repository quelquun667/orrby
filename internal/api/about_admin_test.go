package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestAdminAbout(t *testing.T) {
	e := newEnv(t, func(o *Options) {
		o.Version = "v1.2.3"
		o.DataDir = "/data"
		o.SchemaVersion = 14
	})
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	alex := sessionCookieOf(t, e.login("alex", userPassword, false))

	wantError(t, e.do(http.MethodGet, "/api/v1/admin/about", nil), http.StatusUnauthorized, "unauthenticated")
	wantError(t, e.do(http.MethodGet, "/api/v1/admin/about", nil, withCookie(alex)), http.StatusForbidden, "forbidden")

	rec := e.do(http.MethodGet, "/api/v1/admin/about", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	var got map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"version": "v1.2.3", "dataDir": "/data", "schemaVersion": float64(14)}
	// 1.2: updates, the check for a new version (updates_test.go).
	if _, ok := got["updates"].(map[string]any); !ok || len(got) != len(want)+1 {
		t.Errorf("answer = %v, want exactly %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
}
