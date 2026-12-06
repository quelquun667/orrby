package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addons/caldav"
	"github.com/quelquun667/orrby/internal/auth"
)

func TestDAVAddonOf(t *testing.T) {
	for p, want := range map[string]string{
		"/api/v1/addons/webdav":                     "webdav",
		"/api/v1/addons/webdav/Alex/a.txt":          "webdav",
		"/api/v1/addons/caldav":                     "caldav",
		"/api/v1/addons/caldav/":                    "caldav",
		"/api/v1/addons/caldav/calendars/7/events/": "caldav",
		"/api/v1/addons/caldavx/":                   "",
		"/api/v1/addons/caldav/../webdav/":          "",
		"/api/v1/addons/caldav//x":                  "",
		"/api/v1/addons/CALDAV/":                    "",
		"/api/v1/addons/calendar/":                  "",
		"/.well-known/caldav":                       "",
	} {
		if got := davAddonOf(p); got != want {
			t.Errorf("davAddonOf(%q) = %q, want %q", p, got, want)
		}
		if isDAVPath(p) != (want != "") {
			t.Errorf("isDAVPath(%q)", p)
		}
	}
	// REPORT is a read; every method that writes is not.
	if !tokenMethodAllowed(tokenScopeRead, "REPORT") || !tokenMethodAllowed(tokenScopeRead, "PROPFIND") {
		t.Error("a read token may not REPORT")
	}
	for _, m := range []string{"PUT", "DELETE", "PROPPATCH", "MKCALENDAR", "MKCOL", "POST"} {
		if tokenMethodAllowed(tokenScopeRead, m) {
			t.Errorf("a read token may %s", m)
		}
	}
}

// calDAVEnv is an installation where the caldav addon runs, behind the real
// router, over a fake source of events.
type calDAVEnv struct {
	*testEnv
	alex   *http.Cookie
	rw, ro string
	src    *addontest.SyncSource
	events string // alex's collection of events, under the addon's address
}

func newCalDAVEnv(t *testing.T, state AddonState, extra map[string]http.Handler) *calDAVEnv {
	t.Helper()
	dav := caldav.New()
	reg := fakeAddons{states: map[string]AddonState{"caldav": state, "webdav": AddonRunning},
		handlers: map[string]http.Handler{"caldav": dav.Handler()}}
	for id, h := range extra {
		reg.handlers[id] = h
	}
	e := newEnv(t, func(o *Options) { o.Addons = reg })
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)
	rec := e.login("alex", userPassword, false)
	wantStatus(t, rec, http.StatusOK)
	alex := sessionCookieOf(t, rec)
	src := addontest.NewSyncSource(addon.SyncEvents)
	id := addon.UserID(alexID)
	h := &addontest.Host{AddonID: "caldav", CallerID: id, Sources: []addon.SyncSource{src},
		Accounts: map[addon.UserID]addon.Account{id: {ID: id, Username: "alex", ByToken: true}}}
	if err := dav.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	return &calDAVEnv{testEnv: e, alex: alex, src: src, events: "/calendars/" + strconv.FormatInt(alexID, 10) + "/events/",
		rw: e.newToken(alex, "read_write").Secret, ro: e.newToken(alex, "read").Secret}
}

func (c *calDAVEnv) cal(method, p, body string, opts ...reqOpt) *http.Response {
	c.t.Helper()
	var b any
	if body != "" {
		b = body
	}
	return c.do(method, calDAVAddonPath+p, b, opts...).Result()
}

// The calendar sync's sign-in is the drive's: the username and a token in
// Basic, never the account's password, a session or a bearer token.
func TestCalDAVSignIn(t *testing.T) {
	c := newCalDAVEnv(t, AddonRunning, nil)
	if r := c.cal("PROPFIND", "/", "", davAuth("alex", c.rw), withHeader("Depth", "0")); r.StatusCode != http.StatusMultiStatus {
		t.Fatalf("PROPFIND with a token: %d", r.StatusCode)
	}
	for name, opts := range map[string][]reqOpt{
		"nothing":        nil,
		"a cookie":       {withCookie(c.alex)},
		"a bearer token": {bearer(c.rw)},
		"another name":   {davAuth("admin", c.rw)},
		"the password":   {davAuth("alex", userPassword)},
	} {
		r := c.cal("PROPFIND", "/", "", opts...)
		if r.StatusCode != http.StatusUnauthorized || r.Header.Get("WWW-Authenticate") != davRealm {
			t.Errorf("%s: %d %q, want 401 with the Basic challenge", name, r.StatusCode, r.Header.Get("WWW-Authenticate"))
		}
	}
}

// A read-only token reads (REPORT included) and is refused by the core
// every method that writes, before the addon.
func TestCalDAVReadOnlyToken(t *testing.T) {
	c := newCalDAVEnv(t, AddonRunning, nil)
	sync := `<?xml version="1.0"?><D:sync-collection xmlns:D="DAV:"><D:sync-token/><D:sync-level>1</D:sync-level><D:prop><D:getetag/></D:prop></D:sync-collection>`
	if r := c.cal("REPORT", c.events, sync, davAuth("alex", c.ro)); r.StatusCode != http.StatusMultiStatus {
		t.Fatalf("REPORT with a read token: %d", r.StatusCode)
	}
	calls := len(c.src.Calls())
	for _, m := range []string{"PUT", "DELETE", "PROPPATCH", "MKCALENDAR"} {
		w := c.do(m, calDAVAddonPath+c.events+"a.ics", "BEGIN:VCALENDAR", davAuth("alex", c.ro))
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"token_read_only"`) {
			t.Errorf("%s with a read token: %d %s", m, w.Code, w.Body.String())
		}
	}
	if got := c.src.Calls()[calls:]; len(got) != 0 {
		t.Errorf("the source was reached: %v", got)
	}
	// chi knows MKCALENDAR: the addon refuses it, not chi's 405 in JSON.
	w := c.do("MKCALENDAR", calDAVAddonPath+c.events, nil, davAuth("alex", c.rw))
	if w.Code != http.StatusMethodNotAllowed || !strings.Contains(w.Body.String(), "caldav_method_not_allowed") {
		t.Errorf("MKCALENDAR: %d %s", w.Code, w.Body.String())
	}
}

// The limiter of the calendar sync counts each token's requests there, and
// nowhere else.
func TestCalDAVLimiterPerToken(t *testing.T) {
	c := newCalDAVEnv(t, AddonRunning, nil)
	c.srv.calDAVByToken = auth.NewLimiter(3, time.Minute, 100)
	for i := range 3 {
		if r := c.cal(http.MethodOptions, "/", "", davAuth("alex", c.rw)); r.StatusCode != http.StatusOK {
			t.Fatalf("request %d: %d", i, r.StatusCode)
		}
	}
	r := c.cal(http.MethodOptions, "/", "", davAuth("alex", c.rw))
	if r.StatusCode != http.StatusTooManyRequests || r.Header.Get("Retry-After") == "" {
		t.Fatalf("4th request: %d %q, want 429 with Retry-After", r.StatusCode, r.Header.Get("Retry-After"))
	}
	if r := c.cal(http.MethodOptions, "/", "", davAuth("alex", c.ro)); r.StatusCode != http.StatusOK {
		t.Errorf("another token: %d", r.StatusCode)
	}
	for range 4 {
		if w := c.do("PROPFIND", davAddonPath+"/", nil, davAuth("alex", c.rw)); w.Code == http.StatusTooManyRequests {
			t.Fatal("the drive is limited by the calendar sync's limiter")
		}
	}
	if s := calDAVMaxPerToken; s != 1200 || calDAVWindow != time.Minute {
		t.Errorf("limit %d per %v", s, calDAVWindow)
	}
}

// The loopback to the API is the drive's only.
func TestCalDAVNoLoopback(t *testing.T) {
	var got = map[string]error{}
	var c *calDAVEnv
	probe := func(id string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, got[id] = c.srv.LoopbackFor(r)
			w.WriteHeader(http.StatusNoContent)
		})
	}
	c = newCalDAVEnv(t, AddonRunning, map[string]http.Handler{"caldav": probe("caldav"), "webdav": probe("webdav")})
	c.do(http.MethodGet, calDAVAddonPath+"/", nil, davAuth("alex", c.rw))
	c.do(http.MethodGet, davAddonPath+"/", nil, davAuth("alex", c.rw))
	if !errors.Is(got["caldav"], addon.ErrNoLoopback) {
		t.Errorf("caldav's loopback: %v", got["caldav"])
	}
	if e, ok := got["webdav"]; !ok || e != nil {
		t.Errorf("webdav's loopback: %v %v", e, ok)
	}
}

func TestWellKnownCalDAV(t *testing.T) {
	if s, l := wellKnownCalDAV(true); s != http.StatusMovedPermanently || l != "/api/v1/addons/caldav/" {
		t.Errorf("added: %d %q", s, l)
	}
	if s, l := wellKnownCalDAV(false); s != http.StatusNotFound || l != "" {
		t.Errorf("absent: %d %q", s, l)
	}
	for state, want := range map[AddonState]int{AddonRunning: http.StatusMovedPermanently, AddonInError: http.StatusMovedPermanently, AddonAbsent: http.StatusNotFound} {
		c := newCalDAVEnv(t, state, nil)
		for _, p := range []string{"/.well-known/caldav", "/.well-known/caldav/"} {
			for _, m := range []string{"PROPFIND", http.MethodGet, http.MethodOptions, "REPORT"} {
				w := c.do(m, p, nil)
				if w.Code != want {
					t.Errorf("state %v, %s %s: %d, want %d", state, m, p, w.Code, want)
				}
				if loc := w.Header().Get("Location"); (want == http.StatusMovedPermanently) != (loc == "/api/v1/addons/caldav/") {
					t.Errorf("state %v, %s %s: Location %q", state, m, p, loc)
				}
			}
		}
	}
}
