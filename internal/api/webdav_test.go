package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addons/webdav"
)

func TestDAVPathAndBasicToken(t *testing.T) {
	for p, want := range map[string]bool{
		"/api/v1/addons/webdav":              true,
		"/api/v1/addons/webdav/":             true,
		"/api/v1/addons/webdav/Alex/a.txt":   true,
		"/api/v1/addons/webdavx":             false,
		"/api/v1/addons/notes/":              false,
		"/api/v1/addons/webdav/../notes/x":   false,
		"/api/v1/addons/webdav//a":           false,
		"/api/v1/addons/webdav/./a":          false,
		"/api/v1/nodes":                      false,
		"/api/v1/addons/WEBDAV/":             false,
		"/api/v1/addons/webdav/a/../../auth": false,
	} {
		if got := isDAVPath(p); got != want {
			t.Errorf("isDAVPath(%q) = %v, want %v", p, got, want)
		}
	}
	basic := func(s string) string { return "Basic " + base64.StdEncoding.EncodeToString([]byte(s)) }
	if u, tok, ok := davBasicToken(basic("alex:orrby_abc")); !ok || u != "alex" || tok != "orrby_abc" {
		t.Errorf("davBasicToken = %q %q %v", u, tok, ok)
	}
	for _, v := range []string{basic("alex:password"), basic("alex"), "Bearer orrby_abc", "Basic !!!", basic(":")} {
		if _, _, ok := davBasicToken(v); ok {
			t.Errorf("davBasicToken(%q) accepted", v)
		}
	}
	if !davUserMatches("Alex", "alex") || davUserMatches("", "alex") || davUserMatches("admin", "alex") {
		t.Error("davUserMatches")
	}
}

// davEnv is an installation where the WebDAV addon runs, reached through
// the real router and the real loopback.
type davEnv struct {
	*testEnv
	alex    *http.Cookie
	alexID  int64
	admin   *http.Cookie
	rw, ro  string // tokens
	space   string // alex's personal space as the drive names it
	spaceID int64
	host    *addontest.Host
}

func newDAVEnv(t *testing.T) *davEnv { return newDAVEnvFor(t, webdav.New()) }

// newDAVEnvFor is newDAVEnv with the addon the test built (to set its
// knobs).
func newDAVEnvFor(t *testing.T, dav *webdav.Addon) *davEnv {
	t.Helper()
	reg := fakeAddons{
		states:   map[string]AddonState{"webdav": AddonRunning},
		handlers: map[string]http.Handler{"webdav": dav.Handler()},
	}
	e := newEnv(t, func(o *Options) { o.Addons = reg })
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)
	rec := e.login("alex", userPassword, false)
	wantStatus(t, rec, http.StatusOK)
	alex := sessionCookieOf(t, rec)
	h := &addontest.Host{AddonID: "webdav", CallerID: addon.UserID(alexID), Loopback: e.srv.LoopbackFor, Spooler: e.srv.SpoolFile,
		Accounts: map[addon.UserID]addon.Account{addon.UserID(alexID): {ID: addon.UserID(alexID), Username: "alex"}}}
	if err := dav.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	d := &davEnv{testEnv: e, alex: alex, alexID: alexID, admin: admin, host: h}
	h.CanFunc = d.coreCan()
	d.rw = e.newToken(alex, "read_write").Secret
	d.ro = e.newToken(alex, "read").Secret
	var spaces struct {
		Spaces []spaceJSON `json:"spaces"`
	}
	if err := json.Unmarshal(e.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(alex)).Body.Bytes(), &spaces); err != nil || len(spaces.Spaces) == 0 {
		t.Fatalf("spaces: %v", err)
	}
	d.space, d.spaceID = spaces.Spaces[0].Name, spaces.Spaces[0].ID
	return d
}

func davAuth(user, token string) reqOpt {
	return withHeader("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+token)))
}

func (d *davEnv) dav(method, p, body string, opts ...reqOpt) *httptest.ResponseRecorder {
	d.t.Helper()
	var b any
	if body != "" {
		b = body
	}
	return d.do(method, davAddonPath+p, b, opts...)
}

// The drive's sign-in: the username and a token in Basic, nothing else.
func TestDAVSignIn(t *testing.T) {
	d := newDAVEnv(t)
	root := "/" + d.space + "/"
	ok := d.dav("PROPFIND", "/", "", davAuth("alex", d.rw), withHeader("Depth", "1"))
	wantStatus(t, ok, http.StatusMultiStatus)
	if !strings.Contains(ok.Body.String(), d.space) {
		t.Errorf("the root does not list %q: %s", d.space, ok.Body.String())
	}
	for name, opts := range map[string][]reqOpt{
		"nothing":        nil,
		"a cookie":       {withCookie(d.alex)},
		"a bearer token": {bearer(d.rw)},
		"another name":   {davAuth("admin", d.rw)},
		"no name":        {davAuth("", d.rw)},
		"the password":   {davAuth("alex", userPassword)},
		"a wrong token":  {davAuth("alex", "orrby_"+strings.Repeat("A", 43))},
	} {
		w := d.dav("PROPFIND", root, "", append(opts, withHeader("Depth", "0"))...)
		if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != davRealm {
			t.Errorf("%s: %d %q, want 401 with the Basic challenge", name, w.Code, w.Header().Get("WWW-Authenticate"))
		}
	}
	// Basic with a token stays refused anywhere else on /api.
	wantStatus(t, d.do(http.MethodGet, "/api/v1/spaces", nil, davAuth("alex", d.rw)), http.StatusUnauthorized)
}

// The drive's operations go through the API's rules: a deletion is the
// trash, a read token only reads, depth infinity is refused.
func TestDAVFileOperations(t *testing.T) {
	d := newDAVEnv(t)
	rw := davAuth("alex", d.rw)
	sp := "/" + d.space
	wantStatus(t, d.dav("MKCOL", sp+"/Docs", "", rw), http.StatusCreated)
	wantStatus(t, d.dav("MKCOL", sp+"/Docs", "", rw), http.StatusMethodNotAllowed)
	wantStatus(t, d.dav(http.MethodPut, sp+"/Docs/a.txt", "hello", rw), http.StatusCreated)
	get := d.dav(http.MethodGet, sp+"/Docs/a.txt", "", rw)
	if get.Code != http.StatusOK || get.Body.String() != "hello" {
		t.Fatalf("GET = %d %q", get.Code, get.Body.String())
	}
	// Replacing keeps one file of that name.
	wantStatus(t, d.dav(http.MethodPut, sp+"/Docs/a.txt", "hello again", rw), http.StatusCreated)
	list := d.dav("PROPFIND", sp+"/Docs/", "", rw, withHeader("Depth", "1"))
	wantStatus(t, list, http.StatusMultiStatus)
	if n := strings.Count(list.Body.String(), "<D:displayname>a.txt<"); n != 1 {
		t.Errorf("a.txt listed %d times: %s", n, list.Body.String())
	}
	if got := d.dav(http.MethodGet, sp+"/Docs/a.txt", "", rw).Body.String(); got != "hello again" {
		t.Errorf("after the replace: %q", got)
	}
	// Rename inside the space.
	wantStatus(t, d.dav("MOVE", sp+"/Docs/a.txt", "", rw, withHeader("Destination", davAddonPath+sp+"/Docs/b.txt")), http.StatusCreated)
	wantStatus(t, d.dav(http.MethodGet, sp+"/Docs/a.txt", "", rw), http.StatusNotFound)
	// Between spaces: 502, before anything.
	wantStatus(t, d.dav("MOVE", sp+"/Docs/b.txt", "", rw, withHeader("Destination", davAddonPath+"/Other/b.txt")), http.StatusBadGateway)
	// A space itself is not deleted, nor created.
	wantStatus(t, d.dav(http.MethodDelete, sp, "", rw), http.StatusForbidden)
	wantStatus(t, d.dav("MKCOL", "/New", "", rw), http.StatusForbidden)
	// Depth infinity is refused.
	wantStatus(t, d.dav("PROPFIND", sp+"/", "", rw, withHeader("Depth", "infinity")), http.StatusForbidden)
	// A read token reads, and writes nothing.
	ro := davAuth("alex", d.ro)
	wantStatus(t, d.dav(http.MethodGet, sp+"/Docs/b.txt", "", ro), http.StatusOK)
	wantError(t, d.dav(http.MethodPut, sp+"/Docs/c.txt", "x", ro), http.StatusForbidden, "token_read_only")
	wantError(t, d.dav("MKCOL", sp+"/X", "", ro), http.StatusForbidden, "token_read_only")
	// A deletion puts the file in the trash.
	wantStatus(t, d.dav(http.MethodDelete, sp+"/Docs/b.txt", "", rw), http.StatusNoContent)
	trash := d.do(http.MethodGet, "/api/v1/trash", nil, withCookie(d.alex))
	if !strings.Contains(trash.Body.String(), `"b.txt"`) {
		t.Errorf("b.txt is not in the trash: %s", trash.Body.String())
	}
	// A body too big for a PROPFIND is refused.
	big := `<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:prop>` + strings.Repeat("<D:x/>", 20000) + `</D:prop></D:propfind>`
	if w := d.dav("PROPFIND", sp+"/", big, rw, withHeader("Depth", "0")); w.Code < 400 {
		t.Errorf("a %d bytes PROPFIND: %d", len(big), w.Code)
	}
	// An external entity is never read.
	xxe := `<?xml version="1.0"?><!DOCTYPE p [<!ENTITY x SYSTEM "file:///etc/passwd">]><D:propfind xmlns:D="DAV:"><D:prop><D:displayname>&x;</D:displayname></D:prop></D:propfind>`
	if w := d.dav("PROPFIND", sp+"/", xxe, rw, withHeader("Depth", "0")); strings.Contains(w.Body.String(), "root:") {
		t.Errorf("an external entity was read: %s", w.Body.String())
	}
}
