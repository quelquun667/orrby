package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
)

// fakeAddons is an AddonRoutes with fixed states.
type fakeAddons struct {
	states   map[string]AddonState
	handlers map[string]http.Handler
}

func (f fakeAddons) Route(id string) (http.Handler, AddonState) { return f.handlers[id], f.states[id] }

func (f fakeAddons) Added() []AddedAddon {
	return []AddedAddon{{ID: "notes"}, {ID: "broken", InError: true}}
}

// The addon routes: a session first, then 404 when the addon is not added
// or has no API, 503 when it is in error, and the addon's handler with the
// prefix stripped and the user in the context otherwise.
func TestAddonRoutes(t *testing.T) {
	var gotPath, gotUser string
	notes := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if u, ok := RequestUser(r.Context()); ok {
			gotUser = u.Username
		}
		w.WriteHeader(http.StatusTeapot)
	})
	reg := fakeAddons{
		states:   map[string]AddonState{"notes": AddonRunning, "broken": AddonInError, "quiet": AddonRunning},
		handlers: map[string]http.Handler{"notes": notes},
	}
	e := newEnv(t, func(o *Options) { o.Addons = reg })
	admin := e.setupAdmin()

	if w := e.do(http.MethodGet, "/api/v1/addons/notes/items", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("without a session: %d", w.Code)
	}
	for _, c := range []struct {
		path   string
		status int
		code   string
	}{
		{"/api/v1/addons/notes/items/42", http.StatusTeapot, ""},
		{"/api/v1/addons/broken/items", http.StatusServiceUnavailable, "addon_in_error"},
		{"/api/v1/addons/absent/items", http.StatusNotFound, "addon_not_found"},
		{"/api/v1/addons/quiet/items", http.StatusNotFound, "addon_not_found"},
	} {
		w := e.do(http.MethodGet, c.path, nil, withCookie(admin))
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.code) {
			t.Errorf("%s: %d %s", c.path, w.Code, w.Body.String())
		}
	}
	if gotPath != "/items/42" || gotUser != "admin" {
		t.Errorf("the addon got path %q and user %q", gotPath, gotUser)
	}

	w := e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(admin))
	if !strings.Contains(w.Body.String(), `"addons":[{"id":"notes","state":"added","menu":[]},{"id":"broken","state":"error","menu":[]}]`) {
		t.Errorf("GET /auth/me: %s", w.Body.String())
	}
}

// NodeLevel applies the rules of the file routes: a node of another
// account's personal space, a trashed node, an unknown user or node are not
// found; the owner gets full access.
func TestNodeLevel(t *testing.T) {
	f := newFilesEnv(t)
	ctx := t.Context()
	f.addNode("doc", f.alexSpace, "", "doc.txt", false)
	f.addNode("gone", f.alexSpace, "", "gone.txt", false)
	f.exec(`UPDATE nodes SET deleted_at = unixepoch() WHERE id = 'gone'`)

	n, level, ok, err := f.srv.NodeLevel(ctx, f.alex.ID, "doc")
	if err != nil || !ok || level != access.Full || n.Name != "doc.txt" {
		t.Fatalf("owner: %v %v %v %v", n.Name, level, ok, err)
	}
	for _, c := range []struct {
		user int64
		node string
	}{{f.admin.ID, "doc"}, {f.alex.ID, "gone"}, {f.alex.ID, "nope"}, {9999, "doc"}} {
		if _, _, ok, err := f.srv.NodeLevel(ctx, c.user, c.node); ok || err != nil {
			t.Errorf("user %d, node %s: ok %v, err %v", c.user, c.node, ok, err)
		}
	}
	f.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, f.alex.ID)
	if _, _, ok, err := f.srv.NodeLevel(ctx, f.alex.ID, "doc"); ok || err != nil {
		t.Errorf("disabled owner: ok %v, err %v", ok, err)
	}
}

// menuAddons is fakeAddons whose added addons carry a menu.
type menuAddons struct{ fakeAddons }

func (fakeAddons) ForServer(string) bool { return false }

func (menuAddons) ForServer(string) bool { return false }

func (menuAddons) Added() []AddedAddon {
	return []AddedAddon{
		{ID: "notes", Menu: []AddonMenuEntry{{ID: "notes", LabelKey: "addon_notes_menu", Path: "/a/notes", Icon: "notebook-pen"}}},
		{ID: "videopreviews"},
	}
}

// GET /auth/me gives each added addon's sidebar entries, as its manifest
// declares them, and an empty list for an addon without screens.
func TestAuthMeGivesTheAddonsMenu(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.Addons = menuAddons{} })
	admin := e.setupAdmin()
	w := e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(admin))
	want := `"addons":[{"id":"notes","state":"added","menu":[{"id":"notes","labelKey":"addon_notes_menu","path":"/a/notes","icon":"notebook-pen"}]},{"id":"videopreviews","state":"added","menu":[]}]`
	if !strings.Contains(w.Body.String(), want) {
		t.Errorf("GET /auth/me: %s", w.Body.String())
	}
}
