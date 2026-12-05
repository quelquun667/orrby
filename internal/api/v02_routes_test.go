package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// v02Route is one route of the first v0.2 contract wave (#113), with who may
// call it. Every one answers 501 not_implemented until its feature issue
// fills the handler; the auth around it is already the final one.
type v02Route struct {
	method, pattern, target string
	admin                   bool // requireAdmin instead of requireUser
	storage                 bool // requireStorage too: the route reads file content
}

// v02Filled are the routes whose feature issue has filled the handler: they
// keep their middleware and their 401 (and 403) here, and their own tests
// check what they answer instead of 501.
var v02Filled = map[string]bool{
	"/search":             true, // #121, search_test.go
	"/nodes/{id}/links":   true, // #123, links_test.go
	"/home/layout":        true, // #138, home_layout_test.go
	"/nodes/{id}/archive": true, // #130, archive_test.go
	// #118: internal/addonhost/admin_api_test.go, with the real registry.
	"/admin/addons":             true,
	"/admin/addons/{id}/impact": true,
	"/admin/addons/apply":       true,
	// v0.5: the permission "Create links" rides on routes that already answer.
	"/admin/users/{id}": true, "/admin/settings": true, "/auth/me": true,
	// #135, storage_report_test.go
	"/storage/report": true, "/storage/folders/{id}": true, "/storage/duplicates": true,
	// #245, sharelinks_test.go; #246, drop_test.go.
	"/links/{id}/received": true, "/public/{token}/upload": true, "/public/{token}/upload/*": true,
	"/links": true, "/links/{id}": true, "/links/{id}/disable": true, "/links/{id}/url": true,
	"/admin/links": true, "/admin/links/{id}/disable": true,
	// 1.5.0: the files next to a glTF, model_related_test.go.
	"/nodes/{id}/related": true,
}

var v02Routes = []v02Route{
	{http.MethodGet, "/admin/addons", "/api/v1/admin/addons", true, false},
	{http.MethodGet, "/admin/addons/{id}/impact", "/api/v1/admin/addons/notes/impact", true, false},
	{http.MethodPost, "/admin/addons/apply", "/api/v1/admin/addons/apply", true, false},
	{http.MethodGet, "/search", "/api/v1/search?q=fact", false, false},
	{http.MethodGet, "/nodes/{id}/links", "/api/v1/nodes/n1/links", false, false},
	{http.MethodGet, "/nodes/{id}/archive", "/api/v1/nodes/n1/archive", false, true},
	// 1.5.0: the files next to a glTF model, beside /nodes/{id}/content.
	{http.MethodGet, "/nodes/{id}/related", "/api/v1/nodes/n1/related?path=a.bin", false, true},
	// Second wave (#133): they read the database only, like the home page.
	{http.MethodGet, "/storage/report", "/api/v1/storage/report?space=1&olderThan=2y", false, false},
	{http.MethodGet, "/storage/folders/{id}", "/api/v1/storage/folders/n1", false, false},
	{http.MethodGet, "/storage/duplicates", "/api/v1/storage/duplicates?space=1", false, false},
	{http.MethodPut, "/home/layout", "/api/v1/home/layout", false, false},
	// v0.5 contract wave: share and drop links, the owner's side (#245, #246).
	{http.MethodPost, "/links", "/api/v1/links", false, false},
	{http.MethodGet, "/links", "/api/v1/links?kind=share", false, false},
	{http.MethodPatch, "/links/{id}", "/api/v1/links/1", false, false},
	{http.MethodPost, "/links/{id}/disable", "/api/v1/links/1/disable", false, false},
	{http.MethodGet, "/links/{id}/url", "/api/v1/links/1/url", false, false},
	{http.MethodGet, "/links/{id}/received", "/api/v1/links/1/received", false, false},
	{http.MethodGet, "/admin/links", "/api/v1/admin/links", true, false},
	{http.MethodPost, "/admin/links/{id}/disable", "/api/v1/admin/links/1/disable", true, false},
	// The permission "Create links" rides on routes that already exist: the
	// users' page (PATCH /admin/users/{id} with linkPermission), the
	// administrator's settings (linkCreation) and the caller's GET /auth/me
	// (canCreateLinks). They are listed here for their middleware and
	// answer for themselves (v02Filled).
	{http.MethodPatch, "/admin/users/{id}", "/api/v1/admin/users/1", true, false},
	{http.MethodGet, "/admin/settings", "/api/v1/admin/settings", true, false},
	{http.MethodPatch, "/admin/settings", "/api/v1/admin/settings", true, false},
	{http.MethodGet, "/auth/me", "/api/v1/auth/me", false, false},
}

// v05PublicRoutes are the visitor's routes of the share and drop links
// (#245, #246): no session, the link's headers and token first, and the
// storage for those that read or write content.
var v05PublicRoutes = []v02Route{
	{http.MethodGet, "/public/{token}/", "/api/v1/public/AAAAAAAAAAAAAAAAAAAAAA", false, false},
	{http.MethodPost, "/public/{token}/password", "/api/v1/public/AAAAAAAAAAAAAAAAAAAAAA/password", false, false},
	{http.MethodGet, "/public/{token}/children", "/api/v1/public/AAAAAAAAAAAAAAAAAAAAAA/children", false, false},
	{http.MethodGet, "/public/{token}/download", "/api/v1/public/AAAAAAAAAAAAAAAAAAAAAA/download", false, true},
	{http.MethodGet, "/public/{token}/zip", "/api/v1/public/AAAAAAAAAAAAAAAAAAAAAA/zip", false, true},
	{http.MethodGet, "/public/{token}/thumbnail", "/api/v1/public/AAAAAAAAAAAAAAAAAAAAAA/thumbnail?node=n1&size=256", false, true},
	{http.MethodGet, "/public/{token}/content", "/api/v1/public/AAAAAAAAAAAAAAAAAAAAAA/content?node=n1", false, true},
	{http.MethodGet, "/public/{token}/related", "/api/v1/public/AAAAAAAAAAAAAAAAAAAAAA/related?node=n1&path=a.bin", false, true},
	{http.MethodPost, "/public/{token}/upload", "/api/v1/public/AAAAAAAAAAAAAAAAAAAAAA/upload", false, true},
	{http.MethodPatch, "/public/{token}/upload/*", "/api/v1/public/AAAAAAAAAAAAAAAAAAAAAA/upload/u1", false, true},
	{http.MethodHead, "/public/{token}/upload/*", "/api/v1/public/AAAAAAAAAAAAAAAAAAAAAA/upload/u1", false, true},
}

// middlewareName is the short name of a middleware: "requireUser" for the
// method value s.requireUser.
func middlewareName(mw func(http.Handler) http.Handler) string {
	name := runtime.FuncForPC(reflect.ValueOf(mw).Pointer()).Name()
	name = strings.TrimSuffix(name, "-fm")
	return name[strings.LastIndex(name, ".")+1:]
}

// TestV02RoutesMiddleware lists every v0.2 route with its method and the
// exact middleware chain routes() gives it.
func TestV02RoutesMiddleware(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r := chi.NewRouter()
	e.srv.routes(r)

	got := map[string][]string{}
	err := chi.Walk(r, func(method, route string, _ http.Handler, mws ...func(http.Handler) http.Handler) error {
		names := make([]string, 0, len(mws))
		for _, mw := range mws {
			names = append(names, middlewareName(mw))
		}
		got[method+" "+route] = names
		return nil
	})
	if err != nil {
		t.Fatalf("chi.Walk() error = %v", err)
	}
	for _, rt := range v02Routes {
		// noteClientIP puts the client's address in the context for the
		// audit log (#277), on every route.
		want := []string{"noteProxyPeer", "noteClientIP", "loadSession", "requireRecentConfirm", "requireUser"}
		switch {
		case rt.admin:
			want = []string{"noteProxyPeer", "noteClientIP", "loadSession", "requireRecentConfirm", "requireAdmin"}
		case rt.storage:
			want = append(want, "requireStorage")
		}
		key := rt.method + " " + rt.pattern
		mws, ok := got[key]
		if !ok {
			t.Errorf("%s is not registered", key)
			continue
		}
		if !slices.Equal(mws, want) {
			t.Errorf("%s middleware = %v, want %v", key, mws, want)
		}
	}
}

// TestV05PublicRoutesMiddleware: the visitor's routes never ask for a
// session; they set the link's headers and resolve its token first.
func TestV05PublicRoutesMiddleware(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r := chi.NewRouter()
	e.srv.routes(r)

	got := map[string][]string{}
	err := chi.Walk(r, func(method, route string, _ http.Handler, mws ...func(http.Handler) http.Handler) error {
		names := make([]string, 0, len(mws))
		for _, mw := range mws {
			names = append(names, middlewareName(mw))
		}
		got[method+" "+route] = names
		return nil
	})
	if err != nil {
		t.Fatalf("chi.Walk() error = %v", err)
	}
	for _, rt := range v05PublicRoutes {
		want := []string{"noteProxyPeer", "noteClientIP", "loadSession", "requireRecentConfirm", "linkHeaders", "requireLink"}
		if rt.storage {
			want = append(want, "requireStorage")
		}
		key := rt.method + " " + rt.pattern
		mws, ok := got[key]
		if !ok {
			t.Errorf("%s is not registered", key)
			continue
		}
		if !slices.Equal(mws, want) {
			t.Errorf("%s middleware = %v, want %v", key, mws, want)
		}
	}
}

// TestV05PublicRoutesAnswer calls each public route without a session and
// with a token no link has: 404 link_unavailable (#245; the drop links'
// upload too, since the token is resolved first) with the link's headers,
// and a change from another site refused (CSRF) before anything else. The
// page shell of a link carries the same headers.
func TestV05PublicRoutesAnswer(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.setupAdmin()
	wantLinkHeaders := func(t *testing.T, h http.Header) {
		t.Helper()
		for key, want := range map[string]string{
			"Referrer-Policy": "no-referrer",
			"X-Robots-Tag":    "noindex, nofollow",
			"Cache-Control":   "no-store",
		} {
			if got := h.Get(key); got != want {
				t.Errorf("%s = %q, want %q", key, got, want)
			}
		}
	}
	for _, rt := range v05PublicRoutes {
		t.Run(rt.method+" "+rt.pattern, func(t *testing.T) {
			rec := e.do(rt.method, rt.target, nil)
			if rt.method == http.MethodHead {
				wantStatus(t, rec, http.StatusNotFound)
			} else {
				wantError(t, rec, http.StatusNotFound, "link_unavailable")
			}
			wantLinkHeaders(t, rec.Header())
			if rt.method == http.MethodPost || rt.method == http.MethodPatch {
				wantError(t, e.do(rt.method, rt.target, nil, withHeader("Origin", "https://evil.example")),
					http.StatusForbidden, "forbidden")
			}
		})
	}
	t.Run("page shell", func(t *testing.T) {
		rec := e.do(http.MethodGet, "/s/AAAAAAAAAAAAAAAAAAAAAA", nil)
		wantStatus(t, rec, http.StatusOK)
		wantLinkHeaders(t, rec.Header())
	})
}

// TestV02RoutesAuth calls each stub without a session, as a non-admin and
// as the admin: 401, then 403 on admin routes, then 501 not_implemented.
// Unsafe methods from another site are refused (CSRF) before anything else.
func TestV02RoutesAuth(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "sam", false)
	rec := e.login("sam", userPassword, false)
	wantStatus(t, rec, http.StatusOK)
	user := sessionCookieOf(t, rec)

	for _, rt := range v02Routes {
		t.Run(rt.method+" "+rt.pattern, func(t *testing.T) {
			wantError(t, e.do(rt.method, rt.target, nil), http.StatusUnauthorized, "unauthenticated")
			if rt.admin {
				wantError(t, e.do(rt.method, rt.target, nil, withCookie(user)), http.StatusForbidden, "forbidden")
			}
			// A filled route keeps its 401 (and 403) here; its own tests
			// check the rest.
			if v02Filled[rt.pattern] {
				return
			}
			if !rt.admin {
				wantError(t, e.do(rt.method, rt.target, nil, withCookie(user)), http.StatusNotImplemented, "not_implemented")
			}
			wantError(t, e.do(rt.method, rt.target, nil, withCookie(admin)), http.StatusNotImplemented, "not_implemented")
			if rt.method != http.MethodGet {
				d := wantError(t, e.do(rt.method, rt.target, nil, withCookie(admin),
					withHeader("Origin", "https://evil.example")), http.StatusForbidden, "forbidden")
				if !strings.Contains(d.Message, "Cross-origin") {
					t.Errorf("message = %q, want the CSRF refusal", d.Message)
				}
			}
		})
	}
}

// TestMeListsAddons: GET /auth/me carries the added addons, an empty list
// (never null) while none can be added.
func TestMeListsAddons(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	admin := e.setupAdmin()
	rec := e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	var body map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if string(body["addons"]) != "[]" {
		t.Errorf("addons = %s, want []", body["addons"])
	}
	if len(body["user"]) == 0 {
		t.Error("user is missing")
	}
}

// TestNodeCarriesFavoriteAndLinked: every listed node sends favorite and
// linkedByMe (FileNode in types.ts), false until #131 and #123 fill them.
func TestNodeCarriesFavoriteAndLinked(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	admin := e.setupAdmin()
	rec := e.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	var spaces struct {
		Spaces []struct {
			ID int64 `json:"id"`
		} `json:"spaces"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &spaces); err != nil || len(spaces.Spaces) == 0 {
		t.Fatalf("spaces = %s (%v)", rec.Body, err)
	}
	rec = e.do(http.MethodPost, "/api/v1/nodes",
		map[string]any{"spaceId": spaces.Spaces[0].ID, "name": "Factures"}, withCookie(admin))
	wantStatus(t, rec, http.StatusCreated)
	var created struct {
		Node map[string]json.RawMessage `json:"node"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"favorite", "linkedByMe"} {
		if string(created.Node[key]) != "false" {
			t.Errorf("%s = %s, want false", key, created.Node[key])
		}
	}
}

// TestHomeSendsDefaultLayout: GET /home carries `layout` (HomeLayout in
// types.ts), the default of the setup's audience until #138 stores one per
// account. Every block is listed, the hidden ones too, in the order of
// HOME_TEMPLATES.
func TestHomeSendsDefaultLayout(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"personal": `{"template":"personal","blocks":[{"id":"space","hidden":false},{"id":"devices","hidden":false},{"id":"recent","hidden":false},{"id":"favorites","hidden":false},{"id":"teamSpaces","hidden":true},{"id":"quota","hidden":true}]}`,
		"team":     `{"template":"team","blocks":[{"id":"teamSpaces","hidden":false},{"id":"quota","hidden":false},{"id":"recent","hidden":false},{"id":"favorites","hidden":false},{"id":"space","hidden":true},{"id":"devices","hidden":true}]}`,
	}
	for _, audience := range []string{"personal", "team"} {
		t.Run(audience, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			admin := e.setupAdmin()
			e.exec(`UPDATE settings SET value = ? WHERE key = 'audience'`, audience)
			rec := e.do(http.MethodGet, "/api/v1/home", nil, withCookie(admin))
			wantStatus(t, rec, http.StatusOK)
			var body map[string]json.RawMessage
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if string(body["layout"]) != want[audience] {
				t.Errorf("layout = %s, want %s", body["layout"], want[audience])
			}
		})
	}
}

// TestDefaultHomeLayoutIsACopy: changing the layout one answer carries
// never changes the templates themselves.
func TestDefaultHomeLayoutIsACopy(t *testing.T) {
	t.Parallel()
	l := defaultHomeLayout("team")
	l.Blocks[0].Hidden = true
	if defaultHomeLayout("team").Blocks[0].Hidden {
		t.Error("the team template was changed through a copy")
	}
	if got := defaultHomeLayout("other").Template; got != "personal" {
		t.Errorf("unknown template = %q, want personal", got)
	}
}
