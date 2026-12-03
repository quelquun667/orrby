package api

import (
	"net/http"
	"testing"
)

// A path that is not clean never reaches an addon's handler: dot segments
// and doubled slashes answer 404 addon_not_found (the same answer as an
// addon that is not added), while a clean path, and a final slash that an
// addon may route, still get through.
func TestAddonRoutesRefuseUncleanPaths(t *testing.T) {
	var seen []string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	})
	reg := fakeAddons{
		states:   map[string]AddonState{"notes": AddonRunning},
		handlers: map[string]http.Handler{"notes": h},
	}
	e := newEnv(t, func(o *Options) { o.Addons = reg })
	admin := e.setupAdmin()
	for _, c := range []struct {
		path string
		want int
	}{
		{"/api/v1/addons/notes/notes", http.StatusNoContent},
		{"/api/v1/addons/notes/notes/", http.StatusNoContent},
		{"/api/v1/addons/notes/a/b/c", http.StatusNoContent},
		{"/api/v1/addons/notes/../../admin/addons", http.StatusNotFound},
		{"/api/v1/addons/notes/./notes", http.StatusNotFound},
		{"/api/v1/addons/notes/a/../notes", http.StatusNotFound},
		{"/api/v1/addons/notes/a//b", http.StatusNotFound},
		{"/api/v1/addons/notes/%2e%2e/%2e%2e/admin/addons", http.StatusNotFound},
		{"/api/v1/addons/notes/a/..", http.StatusNotFound},
	} {
		before := len(seen)
		w := e.do(http.MethodGet, c.path, nil, withCookie(admin))
		if w.Code != c.want {
			t.Errorf("%s = %d %s, want %d", c.path, w.Code, w.Body, c.want)
		}
		if reached := len(seen) > before; reached != (c.want == http.StatusNoContent) {
			t.Errorf("%s: the addon's handler reached = %v", c.path, reached)
		}
	}
}
