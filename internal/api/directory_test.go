package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// fakeDirectory is a directory addon without a directory (#303): its
// answers are the test's.
type fakeDirectory struct {
	verify func(req addon.VerifyRequest) (addon.VerifyResult, error)
	calls  atomic.Int32
	// The SSO side: what Begin got, and the identity Finish returns.
	started  addon.LoginStart
	finished addon.LoginFinish
	identity func(f addon.LoginFinish) (addon.Identity, error)
	noLogin  bool
	// The public sign-in page's button (addon.SignInButton).
	open  bool
	label string
	// passwordOff: the option "linked accounts no longer sign in with a
	// password" (addon.LinkedPasswordPolicy, #325); inError: the addon is
	// added but in error (the registry then answers nil, true).
	passwordOff bool
	inError     bool
	// offFromCall, when above 0, turns the option on from that call of
	// LinkedNoPassword on: the administrator saving the settings in the
	// middle of a sign-in.
	offFromCall int32
	policyCalls atomic.Int32
}

func (f *fakeDirectory) LinkedNoPassword() bool {
	n := f.policyCalls.Add(1)
	return f.passwordOff || (f.offFromCall > 0 && n >= f.offFromCall)
}

func (f *fakeDirectory) SignInOpen() bool    { return f.open }
func (f *fakeDirectory) ButtonLabel() string { return f.label }

func (f *fakeDirectory) VerifyPassword(_ context.Context, req addon.VerifyRequest) (addon.VerifyResult, error) {
	f.calls.Add(1)
	return f.verify(req)
}

func (f *fakeDirectory) Issuer() string { return "https://idp.example" }

func (f *fakeDirectory) Begin(_ context.Context, s addon.LoginStart) (string, error) {
	f.started = s
	return "https://idp.example/authorize?state=" + url.QueryEscape(s.State), nil
}

func (f *fakeDirectory) Finish(_ context.Context, l addon.LoginFinish) (addon.Identity, error) {
	f.finished = l
	return f.identity(l)
}

func (f *fakeDirectory) PasswordVerifier() (addon.PasswordVerifier, bool) { return f, f.verify != nil }
func (f *fakeDirectory) EntraLinker() (addon.TenantLinker, bool)          { return nil, false }

func (f *fakeDirectory) ExternalLogin() (addon.ExternalLogin, bool) {
	if f.inError && !f.noLogin {
		return nil, true
	}
	return f, !f.noLogin
}

func dirOK(ext, name string, member bool) func(addon.VerifyRequest) (addon.VerifyResult, error) {
	return func(addon.VerifyRequest) (addon.VerifyResult, error) {
		return addon.VerifyResult{Status: addon.VerifyOK, Member: member, Active: true,
			User: &addon.DirectoryUser{ExternalID: ext, Username: name}}, nil
	}
}

func newDirEnv(t *testing.T, f *fakeDirectory) (*testEnv, *http.Cookie) {
	t.Helper()
	e := newEnv(t)
	admin := e.setupAdmin()
	e.srv.dirAddons = f
	e.exec(`INSERT INTO users (username, source, external_id) VALUES ('lou', 'ldap', 'g-lou')`)
	e.exec(`INSERT INTO users (username, source, external_id) VALUES ('kim', 'oidc', 'x')`)
	return e, admin
}

func TestDirectorySignInRoutedBySource(t *testing.T) {
	f := &fakeDirectory{verify: dirOK("g-lou", "lou", true)}
	e, _ := newDirEnv(t, f)
	wantStatus(t, e.login("lou", "Directory-pass1", false), http.StatusOK)
	// Another person under the same name in the directory: refused.
	f.verify = dirOK("g-other", "lou", true)
	wantStatus(t, e.login("lou", "Directory-pass1", false), http.StatusUnauthorized)
	// An SSO account has no password: the directory is never asked.
	n := f.calls.Load()
	wantStatus(t, e.login("kim", "Directory-pass1", false), http.StatusUnauthorized)
	// Never an empty password.
	wantStatus(t, e.login("lou", "", false), http.StatusUnauthorized)
	if f.calls.Load() != n {
		t.Errorf("the directory was asked %d times for an SSO account or an empty password", f.calls.Load()-n)
	}
	// The local admin goes on with its own password.
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
	if f.calls.Load() != n {
		t.Error("the directory was asked for a local account")
	}
}

func TestDirectorySignInCreatesMembersOnTheFly(t *testing.T) {
	f := &fakeDirectory{verify: dirOK("g-sam", "Sam", false)}
	e, _ := newDirEnv(t, f)
	wantStatus(t, e.login("sam", "Directory-pass1", false), http.StatusUnauthorized)
	if e.count(`SELECT count(*) FROM users WHERE username = 'sam'`) != 0 {
		t.Fatal("a non-member was created")
	}
	f.verify = dirOK("g-sam", "Sam", true)
	wantStatus(t, e.login("sam", "Directory-pass1", false), http.StatusOK)
	if e.count(`SELECT count(*) FROM users WHERE username = 'sam' AND source = 'ldap' AND external_id = 'g-sam' AND password_hash IS NULL AND is_admin = 0`) != 1 {
		t.Fatal("sam was not created as a directory account")
	}
}

// The directory down: 503, never counted, so Orrby never locks a directory
// account out; local accounts go on.
func TestDirectoryUnavailableIsNotCounted(t *testing.T) {
	f := &fakeDirectory{verify: func(addon.VerifyRequest) (addon.VerifyResult, error) {
		return addon.VerifyResult{}, addon.ErrDirectoryUnavailable
	}}
	e, _ := newDirEnv(t, f)
	for i := range 40 {
		rec := e.login("lou", "Directory-pass1", false)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "directory_unavailable") {
			t.Fatalf("attempt %d: %d %s, want 503 directory_unavailable", i, rec.Code, rec.Body.String())
		}
	}
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
	// A wrong password is counted.
	f.verify = func(addon.VerifyRequest) (addon.VerifyResult, error) {
		return addon.VerifyResult{Status: addon.VerifyWrong}, nil
	}
	limited := false
	for range 40 {
		if e.login("lou", "Directory-pass1", false).Code == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Error("wrong directory passwords are never limited")
	}
}

func TestDirectorySyncDisablesAndCutsSessions(t *testing.T) {
	f := &fakeDirectory{verify: dirOK("g-lou", "lou", true)}
	e, _ := newDirEnv(t, f)
	lou := sessionCookieOf(t, e.login("lou", "Directory-pass1", false))
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(lou)), http.StatusOK)
	rep, err := e.srv.DirectoryLayer().ApplySync(t.Context(), addon.Snapshot{Users: []addon.DirectoryUser{
		{ExternalID: "g-lou", Username: "lou", Disabled: true}}})
	if err != nil || rep.Disabled != 1 {
		t.Fatalf("ApplySync = %+v, %v", rep, err)
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(lou)), http.StatusUnauthorized)
	wantStatus(t, e.login("lou", "Directory-pass1", false), http.StatusUnauthorized)
	if e.count(`SELECT count(*) FROM users WHERE username = 'lou' AND disabled = 1 AND disabled_by = 'directory'`) != 1 {
		t.Error("lou is not disabled by the directory")
	}
}

func ssoStartFor(t *testing.T, e *testEnv, ret string) *http.Cookie {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return="+url.QueryEscape(ret), nil)
	wantStatus(t, rec, http.StatusFound)
	for _, c := range rec.Result().Cookies() {
		if isCookie(c, ssoCookie) && c.Value != "" {
			// Adapted (#329): over https, __Host-orrby_sso at Path=/.
			path := ssoCookiePath
			if c.Name == hostPrefix+ssoCookie {
				path = "/"
			}
			if !c.HttpOnly || c.Path != path || c.SameSite != http.SameSiteLaxMode {
				t.Errorf("SSO cookie %+v", c)
			}
			return c
		}
	}
	t.Fatal("no SSO cookie")
	return nil
}

func TestSSOSignIn(t *testing.T) {
	f := &fakeDirectory{}
	f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
		return addon.Identity{Issuer: "https://idp.example", Subject: "sub-1", Nonce: l.Nonce, Username: "Noa", Allowed: true,
			AMR: []string{"mfa"}}, nil
	}
	e, _ := newDirEnv(t, f)
	e.useBaseURL("https://orrby.example")
	c := ssoStartFor(t, e, "//evil.example")
	if f.started.RedirectURL != "https://orrby.example/api/v1/auth/sso/callback" || f.started.Challenge == "" || f.started.Nonce == "" {
		t.Fatalf("Begin got %+v", f.started)
	}
	callback := "/api/v1/auth/sso/callback?code=c&state=" + url.QueryEscape(f.started.State)
	rec := e.do(http.MethodGet, callback, nil, withCookie(c))
	wantStatus(t, rec, http.StatusFound)
	if loc := rec.Header().Get("Location"); loc != "/" {
		t.Errorf("sent to %q, want / (the return was not relative)", loc)
	}
	if f.finished.Verifier == "" || f.finished.Nonce != f.started.Nonce {
		t.Errorf("Finish got %+v", f.finished)
	}
	sessionCookieOf(t, rec)
	if e.count(`SELECT count(*) FROM users u JOIN user_identities i ON i.user_id = u.id
		WHERE u.username = 'noa' AND u.source = 'oidc' AND u.is_admin = 0 AND i.subject = 'sub-1'`) != 1 {
		t.Fatal("noa was not created as an SSO account")
	}
	// The state is used once.
	rec = e.do(http.MethodGet, callback, nil, withCookie(c))
	if loc := rec.Header().Get("Location"); loc != "/login?sso=failed" {
		t.Errorf("a replayed callback sent to %q", loc)
	}
}

func TestSSORefusals(t *testing.T) {
	f := &fakeDirectory{}
	nonce := ""
	username := "admin"
	f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
		n := l.Nonce
		if nonce != "" {
			n = nonce
		}
		return addon.Identity{Issuer: "https://idp.example", Subject: "sub-2", Nonce: n, Username: username, Allowed: true}, nil
	}
	e, _ := newDirEnv(t, f)
	e.useBaseURL("https://orrby.example")
	try := func() string {
		c := ssoStartFor(t, e, "/files")
		rec := e.do(http.MethodGet, "/api/v1/auth/sso/callback?code=c&state="+url.QueryEscape(f.started.State), nil, withCookie(c))
		return rec.Header().Get("Location")
	}
	// The name of the local admin: never merged, listed "To link".
	if loc := try(); loc != "/login?sso=failed" {
		t.Errorf("a taken name: sent to %q", loc)
	}
	if e.count(`SELECT count(*) FROM directory_conflicts WHERE source = 'oidc' AND wanted_name = 'admin'`) != 1 {
		t.Error("the conflict was not recorded")
	}
	username, nonce = "eli", "another"
	if loc := try(); loc != "/login?sso=failed" {
		t.Errorf("a wrong nonce: sent to %q", loc)
	}
	// Without the cookie, or with a wrong state.
	c := ssoStartFor(t, e, "/")
	if loc := e.do(http.MethodGet, "/api/v1/auth/sso/callback?code=c&state=x", nil, withCookie(c)).Header().Get("Location"); loc != "/login?sso=failed" {
		t.Errorf("a wrong state: %q", loc)
	}
	if loc := e.do(http.MethodGet, "/api/v1/auth/sso/callback?code=c&state="+url.QueryEscape(f.started.State), nil).Header().Get("Location"); loc != "/login?sso=failed" {
		t.Errorf("no cookie: %q", loc)
	}
	f.identity = func(addon.LoginFinish) (addon.Identity, error) {
		return addon.Identity{}, addon.ErrDirectoryUnavailable
	}
	if loc := try(); loc != "/login?sso=unavailable" {
		t.Errorf("the provider down: %q", loc)
	}
	if e.count(`SELECT count(*) FROM users WHERE source = 'oidc' AND username <> 'kim'`) != 0 {
		t.Error("an account was created")
	}
	f.noLogin = true
	// Adapted: back to the sign-in page, never a JSON page (owner's
	// decision, 2026-11-27).
	if rec := e.do(http.MethodGet, "/api/v1/auth/sso/start", nil); rec.Header().Get("Location") != "/login?sso=off" {
		t.Errorf("no SSO: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestRescueAdminStays(t *testing.T) {
	f := &fakeDirectory{verify: dirOK("g-boss", "boss", true)}
	e, admin := newDirEnv(t, f)
	e.exec(`INSERT INTO users (username, source, external_id, is_admin) VALUES ('boss', 'ldap', 'g-boss', 1)`)
	boss := sessionCookieOf(t, e.login("boss", "Directory-pass1", false))
	adminID := int64(e.count(`SELECT id FROM users WHERE username = 'admin'`))
	// A directory admin never takes away the last local admin.
	for _, body := range []map[string]any{{"isAdmin": false}, {"disabled": true}} {
		rec := e.do(http.MethodPatch, userPath(adminID), body, withCookie(boss))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "rescue_admin") {
			t.Errorf("%v: %d %s, want 409 rescue_admin", body, rec.Code, rec.Body.String())
		}
	}
	rec := e.do(http.MethodDelete, userPath(adminID), nil, withCookie(boss))
	wantStatus(t, rec, http.StatusConflict)

	// Nor links it to the directory.
	e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at) VALUES ('user', 'ldap', 'g-admin', 'admin', ?, 1)`, adminID)
	cid := e.count(`SELECT id FROM directory_conflicts WHERE wanted_name = 'admin'`)
	link := "/api/v1/admin/directory/conflicts/" + dirItoa(cid) + "/link"
	rec = e.do(http.MethodPost, link, map[string]any{"confirmName": "admin"}, withCookie(admin))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "rescue_admin") {
		t.Fatalf("linking the rescue admin: %d %s", rec.Code, rec.Body.String())
	}
	// Another local admin: linked with its name typed, password erased.
	alexID := e.createUser(admin, "alex", true)
	e.exec(`UPDATE directory_conflicts SET local_id = ?, wanted_name = 'alex' WHERE id = ?`, alexID, cid)
	wantStatus(t, e.do(http.MethodPost, link, map[string]any{}, withCookie(admin)), http.StatusUnprocessableEntity)
	wantStatus(t, e.do(http.MethodPost, link, map[string]any{"confirmName": "alex"}, withCookie(admin)), http.StatusNoContent)
	if e.count(`SELECT count(*) FROM users WHERE id = ? AND source = 'ldap' AND external_id = 'g-admin' AND password_hash IS NULL`, alexID) != 1 {
		t.Error("alex was not linked")
	}
	if e.count(`SELECT count(*) FROM directory_conflicts`) != 0 {
		t.Error("the conflict stays")
	}
}

func TestDirectoryConflictRenameAndIgnore(t *testing.T) {
	e, admin := newDirEnv(t, &fakeDirectory{})
	alexID := e.createUser(admin, "alex", false)
	e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at) VALUES ('user', 'ldap', 'g-alex', 'alex', ?, 1)`, alexID)
	e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at) VALUES ('user', 'oidc', 'h', 'alex', ?, 1)`, alexID)
	rec := e.do(http.MethodGet, "/api/v1/admin/directory/conflicts", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"local":{"id":`) || !strings.Contains(rec.Body.String(), `"wantedName":"alex"`) {
		t.Errorf("list: %s", rec.Body.String())
	}
	ids := []int{e.count(`SELECT id FROM directory_conflicts WHERE source = 'ldap'`), e.count(`SELECT id FROM directory_conflicts WHERE source = 'oidc'`)}
	base := "/api/v1/admin/directory/conflicts/"
	// An SSO identity is linked by its person, never by an admin.
	wantStatus(t, e.do(http.MethodPost, base+dirItoa(ids[1])+"/link", map[string]any{}, withCookie(admin)), http.StatusConflict)
	wantStatus(t, e.do(http.MethodPost, base+dirItoa(ids[1])+"/ignore", nil, withCookie(admin)), http.StatusNoContent)
	wantStatus(t, e.do(http.MethodPost, base+dirItoa(ids[0])+"/rename", map[string]any{"name": "admin"}, withCookie(admin)), http.StatusUnprocessableEntity)
	wantStatus(t, e.do(http.MethodPost, base+dirItoa(ids[0])+"/rename", map[string]any{"name": "alex.local"}, withCookie(admin)), http.StatusNoContent)
	if e.count(`SELECT count(*) FROM users WHERE id = ? AND username = 'alex.local' AND source = 'local'`, alexID) != 1 {
		t.Error("alex was not renamed")
	}
	// A user is not an admin.
	user := sessionCookieOf(t, e.login("alex.local", userPassword, false))
	wantStatus(t, e.do(http.MethodGet, "/api/v1/admin/directory/conflicts", nil, withCookie(user)), http.StatusForbidden)
}

func TestResetPasswordFromTheCommandLine(t *testing.T) {
	e, _ := newDirEnv(t, &fakeDirectory{})
	pw, _, err := e.srv.ResetPassword(t.Context(), "test", "admin", false)
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusUnauthorized)
	rec := e.login("admin", pw, false)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"mustChangePassword":true`) {
		t.Errorf("the temporary password is not flagged: %s", rec.Body.String())
	}
	if _, _, err := e.srv.ResetPassword(t.Context(), "test", "lou", false); !errors.Is(err, ErrNotLocal) {
		t.Errorf("a directory account: %v, want ErrNotLocal", err)
	}
	if _, _, err := e.srv.ResetPassword(t.Context(), "test", "nobody", false); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("an unknown name: %v", err)
	}
}

func dirItoa(n int) string { return strconv.Itoa(n) }
