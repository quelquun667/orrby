package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/directory"
)

// The link of an SSO identity from the account page (plan §1.7.5; owner's
// decision, 2026-11-27): each guard, then the way through.

const linkIssuer = "https://idp.example" // fakeDirectory.Issuer

// newLinkEnv is the fake directory and provider of directory_test.go, open,
// with the local account alex (password userPassword) and the directory's
// lou; the provider vouches for sub-1 ("lou") unless the test changes it.
func newLinkEnv(t *testing.T) (*testEnv, *fakeDirectory, *http.Cookie) {
	t.Helper()
	f := &fakeDirectory{verify: dirOK("g-lou", "lou", true), open: true, label: "Dex"}
	f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
		return addon.Identity{Issuer: linkIssuer, Subject: "sub-1", Nonce: l.Nonce, Allowed: true,
			Username: "lou", Email: "lou@example.org"}, nil
	}
	e, admin := newDirEnv(t, f)
	e.useBaseURL("https://orrby.example")
	// Over https the session cookie is __Host- (#329); one of the old name
	// opened after the upgrade is refused.
	admin = &http.Cookie{Name: hostPrefix + admin.Name, Value: admin.Value} //nolint:gosec // a request cookie
	e.createUser(admin, "alex", false)
	return e, f, admin
}

func (e *testEnv) signIn(name, password string) *http.Cookie {
	e.t.Helper()
	rec := e.login(name, password, false)
	wantStatus(e.t, rec, http.StatusOK)
	return sessionCookieOf(e.t, rec)
}

// linkStart posts /account/sso/link as c and returns the answer and the
// cookie of the link in flight (nil when none was set).
func (e *testEnv) linkStart(c *http.Cookie, body map[string]any, opts ...reqOpt) (*httptest.ResponseRecorder, *http.Cookie) {
	e.t.Helper()
	opts = append([]reqOpt{withCookie(c)}, opts...)
	rec := e.do(http.MethodPost, "/api/v1/account/sso/link", body, opts...)
	for _, ck := range rec.Result().Cookies() {
		if isCookie(ck, ssoCookie) && ck.Value != "" {
			return rec, ck
		}
	}
	return rec, nil
}

// linkBack is the browser back from the provider with the state of f's last
// start, the link's cookie and opts (the session's cookie, or none).
func (e *testEnv) linkBack(f *fakeDirectory, sso *http.Cookie, opts ...reqOpt) string {
	e.t.Helper()
	opts = append([]reqOpt{withCookie(sso)}, opts...)
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {"c"}, "state": {f.started.State}}.Encode(),
		nil, opts...)
	wantStatus(e.t, rec, http.StatusFound)
	if hasSession(rec) {
		e.t.Error("a link opened a session")
	}
	return rec.Header().Get("Location")
}

// startedLink is alex's link, started with the password, and its cookie.
func (e *testEnv) startedLink(c *http.Cookie) *http.Cookie {
	e.t.Helper()
	rec, sso := e.linkStart(c, map[string]any{"password": userPassword})
	wantStatus(e.t, rec, http.StatusOK)
	if sso == nil || !strings.HasPrefix(decodeJSONBody[map[string]string](e.t, rec)["url"], linkIssuer+"/authorize?") {
		e.t.Fatalf("no link in flight: %s", rec.Body.String())
	}
	return sso
}

func (e *testEnv) identities(name string) int {
	return e.count(`SELECT count(*) FROM user_identities WHERE user_id = (SELECT id FROM users WHERE username = ?)`, name)
}

func wantCode(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	wantStatus(t, rec, status)
	if !strings.Contains(rec.Body.String(), `"code":"`+code+`"`) {
		t.Errorf("want code %q: %s", code, rec.Body.String())
	}
}

func TestSSOLinkThenSignIn(t *testing.T) {
	e, f, _ := newLinkEnv(t)
	// The identity's sign-in had left it "To link" (its name was taken).
	e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, found_at) VALUES ('user', 'oidc', ?, 'lou', 1)`,
		directory.OIDCExternalID(linkIssuer, "sub-1"))
	c := e.signIn("alex", userPassword)
	rec := e.do(http.MethodGet, "/api/v1/account/sso", nil, withCookie(c))
	wantStatus(t, rec, http.StatusOK)
	if got := decodeJSONBody[accountSSOJSON](t, rec); !got.Enabled || got.Linked || !got.CanLink || got.CanUnlink ||
		got.Label != "Dex" || got.NeedsCode {
		t.Errorf("before: %+v", got)
	}
	if loc := e.linkBack(f, e.startedLink(c), withCookie(c)); loc != "/account?sso=linked" {
		t.Fatalf("back to %q", loc)
	}
	if e.identities("alex") != 1 || e.count(`SELECT count(*) FROM directory_conflicts`) != 0 {
		t.Error("the identity is not linked, or its conflict stayed")
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sso_linked' AND target_label = 'alex'`) != 1 {
		t.Error("the link is not journaled")
	}
	rec = e.do(http.MethodGet, "/api/v1/account/sso", nil, withCookie(c))
	if got := decodeJSONBody[accountSSOJSON](t, rec); !got.Linked || got.CanLink || !got.CanUnlink || got.LinkedAt == "" {
		t.Errorf("after: %+v", got)
	}
	// The provider's sign-in now opens alex's account.
	rec = e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/files", nil)
	sso := rec.Result().Cookies()[0]
	rec = e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {"c"}, "state": {f.started.State}}.Encode(),
		nil, withCookie(sso))
	if rec.Header().Get("Location") != "/files" || !hasSession(rec) {
		t.Fatalf("sign-in: %q", rec.Header().Get("Location"))
	}
	rec = e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(sessionCookieOf(t, rec)))
	if !strings.Contains(rec.Body.String(), `"username":"alex"`) {
		t.Errorf("signed in as %s", rec.Body.String())
	}
}

func TestSSOLinkDirectoryAccount(t *testing.T) {
	e, f, _ := newLinkEnv(t)
	c := e.signIn("lou", "Directory-pass1")
	calls := f.calls.Load()
	rec, sso := e.linkStart(c, map[string]any{"password": "  "})
	wantCode(t, rec, http.StatusForbidden, "wrong_password")
	if sso != nil || f.calls.Load() != calls {
		t.Error("an empty password went to the directory")
	}
	f.verify = func(addon.VerifyRequest) (addon.VerifyResult, error) {
		return addon.VerifyResult{Status: addon.VerifyWrong}, nil
	}
	rec, sso = e.linkStart(c, map[string]any{"password": "wrong"})
	wantCode(t, rec, http.StatusForbidden, "wrong_password")
	// Someone else's entry under the same name in the directory.
	f.verify = dirOK("g-other", "lou", true)
	rec, _ = e.linkStart(c, map[string]any{"password": "Directory-pass1"})
	wantCode(t, rec, http.StatusForbidden, "wrong_password")
	f.verify = func(addon.VerifyRequest) (addon.VerifyResult, error) {
		return addon.VerifyResult{Status: addon.VerifyUnavailable}, nil
	}
	rec, _ = e.linkStart(c, map[string]any{"password": "Directory-pass1"})
	wantCode(t, rec, http.StatusServiceUnavailable, "directory_unavailable")
	if sso != nil || e.srv.ssoPending.Len() != 0 {
		t.Fatal("a link started without the directory's yes")
	}
	f.verify = dirOK("g-lou", "lou", true)
	rec, sso = e.linkStart(c, map[string]any{"password": "Directory-pass1"})
	wantStatus(t, rec, http.StatusOK)
	if loc := e.linkBack(f, sso, withCookie(c)); loc != "/account?sso=linked" || e.identities("lou") != 1 {
		t.Errorf("back to %q", loc)
	}
}

func TestSSOLinkStartGuards(t *testing.T) {
	e, _, _ := newLinkEnv(t)
	c := e.signIn("alex", userPassword)
	for _, body := range []map[string]any{{}, {"password": ""}, {"password": "not-the-password"}} {
		rec, sso := e.linkStart(c, body)
		wantCode(t, rec, http.StatusForbidden, "wrong_password")
		if sso != nil {
			t.Error("a cookie without the password")
		}
	}
	// A cross-site form (CSRF).
	rec, sso := e.linkStart(c, map[string]any{"password": userPassword}, withHeader("Origin", "https://evil.example"))
	wantStatus(t, rec, http.StatusForbidden)
	// An API token, even its owner's, with the password.
	tok := e.newToken(c, "read")
	rec = e.do(http.MethodPost, "/api/v1/account/sso/link", map[string]any{"password": userPassword}, bearer(tok.Secret))
	if rec.Code == http.StatusOK || sso != nil || e.srv.ssoPending.Len() != 0 {
		t.Fatalf("a link started from a token or another site: %d", rec.Code)
	}
	rec = e.do(http.MethodPost, "/api/v1/account/sso/unlink", map[string]any{"password": userPassword}, bearer(tok.Secret))
	if rec.Code == http.StatusNoContent || rec.Code == http.StatusConflict {
		t.Errorf("a token reached unlink: %d", rec.Code)
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/account/sso", nil), http.StatusUnauthorized)
}

func TestSSOLinkNeedsTheCode(t *testing.T) {
	e, _, _, c := newTwoFactorEnv(t) // a vault, for the code's secret
	f := &fakeDirectory{open: true, identity: func(l addon.LoginFinish) (addon.Identity, error) {
		return addon.Identity{Issuer: linkIssuer, Subject: "sub-1", Nonce: l.Nonce, Allowed: true, Username: "lou"}, nil
	}}
	e.srv.dirAddons = f
	e.useBaseURL("https://orrby.example")
	// Over https the session cookie is __Host- (#329).
	*c = http.Cookie{Name: hostPrefix + c.Name, Value: c.Value} //nolint:gosec // a request cookie
	secret, _ := e.enable(c)
	rec, _ := e.linkStart(c, map[string]any{"password": userPassword})
	wantCode(t, rec, http.StatusForbidden, "invalid_code")
	rec, _ = e.linkStart(c, map[string]any{"password": userPassword, "code": "000000"})
	wantCode(t, rec, http.StatusForbidden, "invalid_code")
	if e.srv.ssoPending.Len() != 0 {
		t.Fatal("a link started without the code")
	}
	e.clock = e.clock.Add(time.Minute) // the code of enable is used
	rec, sso := e.linkStart(c, map[string]any{"password": userPassword, "code": codeAt(t, secret, e.clock)})
	wantStatus(t, rec, http.StatusOK)
	if loc := e.linkBack(f, sso, withCookie(c)); loc != "/account?sso=linked" {
		t.Errorf("back to %q", loc)
	}
}

func TestSSOLinkReturnGuards(t *testing.T) {
	cases := []struct {
		name    string
		between func(e *testEnv, f *fakeDirectory, c *http.Cookie) []reqOpt // what happens meanwhile; the return's options
		want    string
	}{
		{"another session of the same account", func(e *testEnv, _ *fakeDirectory, _ *http.Cookie) []reqOpt {
			return []reqOpt{withCookie(e.signIn("alex", userPassword))}
		}, "/account?sso=session"},
		{"another browser, signed out", func(*testEnv, *fakeDirectory, *http.Cookie) []reqOpt { return nil },
			"/account?sso=session"},
		{"another account's session", func(e *testEnv, _ *fakeDirectory, _ *http.Cookie) []reqOpt {
			return []reqOpt{withCookie(e.signIn("lou", "Directory-pass1"))}
		}, "/account?sso=session"},
		{"session closed meanwhile", func(e *testEnv, _ *fakeDirectory, c *http.Cookie) []reqOpt {
			wantStatus(e.t, e.do(http.MethodPost, "/api/v1/auth/logout", nil, withCookie(c)), http.StatusNoContent)
			return []reqOpt{withCookie(c)}
		}, "/account?sso=session"},
		// Adapted (#329): one's own change renews the session, so the link
		// meets another session ("session", the case above); the password
		// is changed here without ending the session, to keep the stamp's
		// check covered.
		{"password changed meanwhile", func(e *testEnv, _ *fakeDirectory, c *http.Cookie) []reqOpt {
			e.exec(`UPDATE users SET password_hash = 'another-hash' WHERE username = 'alex'`)
			return []reqOpt{withCookie(c)}
		}, "/account?sso=password"},
		{"own password change meanwhile", func(e *testEnv, _ *fakeDirectory, c *http.Cookie) []reqOpt {
			rec := e.do(http.MethodPost, "/api/v1/account/password",
				map[string]any{"currentPassword": userPassword, "newPassword": "Another-pass-2026"}, withCookie(c))
			wantStatus(e.t, rec, http.StatusNoContent)
			keepRenewed(e.t, c, rec)
			return []reqOpt{withCookie(c)}
		}, "/account?sso=session"},
		// The session of a disabled account is no longer read (loadSession):
		// refused as "session" first; DecideLink checks the account too.
		{"account disabled meanwhile", func(e *testEnv, _ *fakeDirectory, c *http.Cookie) []reqOpt {
			e.exec(`UPDATE users SET disabled = 1, disabled_by = 'admin' WHERE username = 'alex'`)
			return []reqOpt{withCookie(c)}
		}, "/account?sso=session"},
		{"more than 5 minutes", func(e *testEnv, _ *fakeDirectory, c *http.Cookie) []reqOpt {
			e.clock = e.clock.Add(directory.LinkTTL + time.Second)
			return []reqOpt{withCookie(c)}
		}, "/login?sso=failed"},
		{"identity linked to another account", func(e *testEnv, _ *fakeDirectory, c *http.Cookie) []reqOpt {
			e.exec(`INSERT INTO user_identities (user_id, issuer, subject, created_at)
				SELECT id, ?, 'sub-1', 1 FROM users WHERE username = 'lou'`, linkIssuer)
			return []reqOpt{withCookie(c)}
		}, "/account?sso=taken"},
		{"account linked to the provider meanwhile", func(e *testEnv, _ *fakeDirectory, c *http.Cookie) []reqOpt {
			e.exec(`INSERT INTO user_identities (user_id, issuer, subject, created_at)
				SELECT id, ?, 'sub-other', 1 FROM users WHERE username = 'alex'`, linkIssuer)
			return []reqOpt{withCookie(c)}
		}, "/account?sso=issuer"},
		{"access rule refuses the identity", func(_ *testEnv, f *fakeDirectory, c *http.Cookie) []reqOpt {
			f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
				return addon.Identity{Issuer: linkIssuer, Subject: "sub-1", Nonce: l.Nonce, Refusal: addon.SSORefusalDomain,
					Username: "lou"}, nil
			}
			return []reqOpt{withCookie(c)}
		}, "/account?sso=refused"},
		{"provider says no", func(e *testEnv, f *fakeDirectory, c *http.Cookie) []reqOpt {
			f.identity = func(addon.LoginFinish) (addon.Identity, error) {
				return addon.Identity{}, addon.ErrDirectoryUnavailable
			}
			return []reqOpt{withCookie(c)}
		}, "/account?sso=unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, f, _ := newLinkEnv(t)
			c := e.signIn("alex", userPassword)
			sso := e.startedLink(c)
			opts := tc.between(e, f, c)
			before := e.count(`SELECT count(*) FROM user_identities`)
			if loc := e.linkBack(f, sso, opts...); loc != tc.want {
				t.Errorf("back to %q, want %q", loc, tc.want)
			}
			if e.count(`SELECT count(*) FROM user_identities`) != before {
				t.Error("an identity was linked")
			}
			if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sso_linked'`) != 0 {
				t.Error("a refused link is journaled as linked")
			}
		})
	}
}

// The refusals that matter are journaled, with the person's name.
func TestSSOLinkRefusalsJournaled(t *testing.T) {
	e, f, _ := newLinkEnv(t)
	e.exec(`INSERT INTO user_identities (user_id, issuer, subject, created_at)
		SELECT id, ?, 'sub-1', 1 FROM users WHERE username = 'lou'`, linkIssuer)
	c := e.signIn("alex", userPassword)
	if loc := e.linkBack(f, e.startedLink(c), withCookie(c)); loc != "/account?sso=taken" {
		t.Fatalf("back to %q", loc)
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sso_refused'
		AND json_extract(details, '$.reason') = 'link_taken' AND json_extract(details, '$.name') = 'lou'`) != 1 {
		t.Error("the refusal is not journaled with the name")
	}
	if e.identities("lou") != 1 || e.identities("alex") != 0 {
		t.Error("the identity moved")
	}
}

// A link used once: the same return again links nothing more.
func TestSSOLinkReplayed(t *testing.T) {
	e, f, _ := newLinkEnv(t)
	c := e.signIn("alex", userPassword)
	sso := e.startedLink(c)
	if loc := e.linkBack(f, sso, withCookie(c)); loc != "/account?sso=linked" {
		t.Fatalf("back to %q", loc)
	}
	e.exec(`DELETE FROM user_identities`)
	if loc := e.linkBack(f, sso, withCookie(c)); loc != "/login?sso=failed" || e.identities("alex") != 0 {
		t.Errorf("replayed: %q", loc)
	}
}

func TestSSOLinkAnswersBeforeThePassword(t *testing.T) {
	e, f, _ := newLinkEnv(t)
	// An account the SSO created: neither link nor unlink.
	f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
		return addon.Identity{Issuer: linkIssuer, Subject: "sub-nina", Nonce: l.Nonce, Allowed: true, Username: "nina"}, nil
	}
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil)
	rec = e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {"c"}, "state": {f.started.State}}.Encode(),
		nil, withCookie(rec.Result().Cookies()[0]))
	nina := sessionCookieOf(t, rec)
	rec, _ = e.linkStart(nina, map[string]any{"password": "x"})
	wantCode(t, rec, http.StatusConflict, directory.LinkSSOAccount)
	wantCode(t, e.do(http.MethodPost, "/api/v1/account/sso/unlink", map[string]any{"password": "x"}, withCookie(nina)),
		http.StatusConflict, directory.LinkSSOAccount)
	rec = e.do(http.MethodGet, "/api/v1/account/sso", nil, withCookie(nina))
	if got := decodeJSONBody[accountSSOJSON](t, rec); !got.Linked || got.CanLink || got.CanUnlink {
		t.Errorf("nina: %+v", got)
	}
	// Not linked: nothing to unlink. Linked: nothing more to link.
	c := e.signIn("alex", userPassword)
	wantCode(t, e.do(http.MethodPost, "/api/v1/account/sso/unlink", map[string]any{"password": userPassword}, withCookie(c)),
		http.StatusConflict, directory.LinkNotLinked)
	e.exec(`INSERT INTO user_identities (user_id, issuer, subject, created_at)
		SELECT id, ?, 'sub-a', 1 FROM users WHERE username = 'alex'`, linkIssuer)
	rec, _ = e.linkStart(c, map[string]any{"password": userPassword})
	wantCode(t, rec, http.StatusConflict, directory.LinkAlreadyLinked)
	// Single sign-on off: the section is hidden, the routes say so.
	f.open = false
	rec, _ = e.linkStart(c, map[string]any{"password": userPassword})
	wantCode(t, rec, http.StatusNotFound, "sso_off")
	rec = e.do(http.MethodGet, "/api/v1/account/sso", nil, withCookie(c))
	if got := decodeJSONBody[accountSSOJSON](t, rec); got.Enabled || got.CanLink || got.CanUnlink {
		t.Errorf("off: %+v", got)
	}
}

func TestSSOUnlink(t *testing.T) {
	e, f, _ := newLinkEnv(t)
	c := e.signIn("alex", userPassword)
	e.linkBack(f, e.startedLink(c), withCookie(c))
	wantCode(t, e.do(http.MethodPost, "/api/v1/account/sso/unlink", map[string]any{"password": "wrong"}, withCookie(c)),
		http.StatusForbidden, "wrong_password")
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/sso/unlink", map[string]any{"password": userPassword},
		withCookie(c), withHeader("Origin", "https://evil.example")), http.StatusForbidden)
	if e.identities("alex") != 1 {
		t.Fatal("unlinked without the password")
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/sso/unlink", map[string]any{"password": userPassword}, withCookie(c)),
		http.StatusNoContent)
	if e.identities("alex") != 0 ||
		e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sso_unlinked' AND target_label = 'alex'`) != 1 {
		t.Error("not unlinked, or not journaled")
	}
}

// The link's start shares the SSO sign-in's limit per address.
func TestSSOLinkSharesTheStartLimit(t *testing.T) {
	e, _, _ := newLinkEnv(t)
	c := e.signIn("alex", userPassword)
	for range ssoMaxPerIP {
		e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil)
	}
	rec, sso := e.linkStart(c, map[string]any{"password": userPassword})
	wantStatus(t, rec, http.StatusTooManyRequests)
	if sso != nil {
		t.Error("a link past the limit")
	}
}

// Point 2: "Link" on a directory conflict takes an account the SSO created.
// Adapted (2026-11-27, the security review of #324): it used to keep the
// account's SSO identity, which opened the directory's person's account to
// whoever held it; the identity is erased and its person links it again.
func TestDirectoryLinkTakesAnSSOAccount(t *testing.T) {
	e, f, admin := newLinkEnv(t)
	f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
		return addon.Identity{Issuer: linkIssuer, Subject: "sub-nina", Nonce: l.Nonce, Allowed: true, Username: "nina"}, nil
	}
	signInSSO := func() *httptest.ResponseRecorder {
		rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil)
		return e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {"c"}, "state": {f.started.State}}.Encode(),
			nil, withCookie(rec.Result().Cookies()[0]))
	}
	if !hasSession(signInSSO()) {
		t.Fatal("nina's first sign-in")
	}
	id := int64(e.count(`SELECT id FROM users WHERE username = 'nina'`))
	e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at)
		VALUES ('user', 'ldap', 'g-nina', 'nina', ?, 1)`, id)
	conflict := e.count(`SELECT id FROM directory_conflicts`)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/directory/conflicts/"+itoa(int64(conflict))+"/link", map[string]any{},
		withCookie(admin)), http.StatusNoContent)
	if e.count(`SELECT count(*) FROM users WHERE id = ? AND source = 'ldap' AND external_id = 'g-nina'`, id) != 1 ||
		e.identities("nina") != 0 {
		t.Fatal("nina is not the directory's, or kept the identity")
	}
	if rec := signInSSO(); hasSession(rec) {
		t.Errorf("the erased identity still opens the account: %q", rec.Header().Get("Location"))
	}
	// Never another directory's account.
	e.exec(`UPDATE users SET source = 'ldap', external_id = 'g-alex-old', password_hash = NULL WHERE username = 'alex'`)
	e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at)
		SELECT 'user', 'ldap', 'g-alex', 'alex', id, 1 FROM users WHERE username = 'alex'`)
	conflict = e.count(`SELECT id FROM directory_conflicts WHERE wanted_name = 'alex'`)
	wantCode(t, e.do(http.MethodPost, "/api/v1/admin/directory/conflicts/"+itoa(int64(conflict))+"/link", map[string]any{},
		withCookie(admin)), http.StatusConflict, "conflict_stale")
}

// Point 3: every error of the start sends the browser to the sign-in page
// with a short code, never a JSON page.
func TestSSOStartErrorsGoToTheSignInPage(t *testing.T) {
	e, f, _ := newLinkEnv(t)
	loc := func() string {
		rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil)
		wantStatus(t, rec, http.StatusFound)
		if strings.Contains(rec.Header().Get("Content-Type"), "json") {
			t.Error("a JSON answer")
		}
		return rec.Header().Get("Location")
	}
	e.useBaseURL("")
	if got := loc(); got != "/login?sso=config" {
		t.Errorf("no ORRBY_BASE_URL: %q", got)
	}
	e.useBaseURL("https://orrby.example")
	f.noLogin = true
	if got := loc(); got != "/login?sso=off" {
		t.Errorf("no SSO: %q", got)
	}
	f.noLogin = false
	e.srv.dirAddons = beginFails{f}
	if got := loc(); got != "/login?sso=unavailable" || e.srv.ssoPending.Len() != 0 {
		t.Errorf("provider down: %q", got)
	}
}

type beginFails struct{ *fakeDirectory }

func (beginFails) Begin(context.Context, addon.LoginStart) (string, error) {
	return "", addon.ErrDirectoryUnavailable
}

func (beginFails) EntraLinker() (addon.TenantLinker, bool)      { return nil, false }
func (b beginFails) ExternalLogin() (addon.ExternalLogin, bool) { return b, true }

// Point 4: a refusal names the person when the token was valid, and a name
// left "To link" is journaled and logged.
func TestSSORefusalsNameThePerson(t *testing.T) {
	e, f, _ := newLinkEnv(t)
	signInSSO := func() string {
		rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil)
		rec = e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {"c"}, "state": {f.started.State}}.Encode(),
			nil, withCookie(rec.Result().Cookies()[0]))
		return rec.Header().Get("Location")
	}
	f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
		return addon.Identity{Issuer: linkIssuer, Subject: "sub-nathan", Nonce: l.Nonce, Refusal: addon.SSORefusalAccessGroup,
			Username: "nathan"}, nil
	}
	if signInSSO() != "/login?sso=failed" || e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sso_refused'
		AND json_extract(details, '$.reason') = 'access_group' AND json_extract(details, '$.name') = 'nathan'`) != 1 {
		t.Error("the access refusal does not name nathan")
	}
	// The name alex is taken by a local account: "To link", journaled.
	f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
		return addon.Identity{Issuer: linkIssuer, Subject: "sub-alex", Nonce: l.Nonce, Allowed: true, Username: "alex"}, nil
	}
	if signInSSO() != "/login?sso=failed" || e.ssoRefusals(ssoRefusalToLink) != 1 ||
		e.count(`SELECT count(*) FROM audit_log WHERE json_extract(details, '$.reason') = 'to_link'
			AND json_extract(details, '$.name') = 'alex'`) != 1 {
		t.Error("the name to link is not journaled")
	}
	// The e-mail when the user name is not an account name; nothing when
	// neither is plain.
	for _, c := range []struct {
		id   *addon.Identity
		want string
	}{
		{nil, ""},
		{&addon.Identity{Username: "Lou"}, "lou"},
		{&addon.Identity{Username: "a b/c", Email: "lou@example.org"}, "lou@example.org"},
		{&addon.Identity{Email: "lou\u202e@example.org"}, ""},
		{&addon.Identity{Email: "lou @example.org"}, ""},
		{&addon.Identity{Email: strings.Repeat("a", 120) + "@example.org"}, ""},
	} {
		if got := ssoRefusedName(c.id); got != c.want {
			t.Errorf("ssoRefusedName(%+v) = %q, want %q", c.id, got, c.want)
		}
	}
}

// ssoStartCode reads a start's answer as a status: 302 to the provider, or
// 429 for "/login?sso=busy" (any other "/login?sso=" is 503).
func ssoStartCode(rec *httptest.ResponseRecorder) int {
	loc := rec.Header().Get("Location")
	switch {
	case rec.Code != http.StatusFound:
		return rec.Code
	case loc == "/login?sso=busy":
		return http.StatusTooManyRequests
	case strings.HasPrefix(loc, "/login?sso="):
		return http.StatusServiceUnavailable
	}
	return http.StatusFound
}

// The whole way with the real sso addon and the fake provider: alex's SSO
// sign-in is left "To link" (the name is a local account's), alex links it
// from the account page, then signs in through the provider.
func TestSSOLinkThroughTheRealAddon(t *testing.T) {
	e, p := ssoFixEnv(t, nil)
	admin := e.signIn("admin", adminPassword)
	alex := e.createUser(admin, "alex", false)
	if loc, s := ssoRoundTrip(t, e, p, "/"); s != nil || loc != "/login?sso=failed" ||
		e.count(`SELECT count(*) FROM directory_conflicts WHERE source = 'oidc' AND wanted_name = 'alex'`) != 1 ||
		e.ssoRefusals(ssoRefusalToLink) != 1 {
		t.Fatalf("first sign-in: %q", loc)
	}
	c := e.signIn("alex", userPassword)
	rec, sso := e.linkStart(c, map[string]any{"password": userPassword})
	wantStatus(t, rec, http.StatusOK)
	code, state := p.Authorize(t, decodeJSONBody[map[string]string](t, rec)["url"])
	rec = e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {code}, "state": {state}}.Encode(), nil,
		withCookie(sso), withCookie(c))
	if loc := rec.Header().Get("Location"); loc != "/account?sso=linked" || hasSession(rec) {
		t.Fatalf("link: %q", loc)
	}
	if e.count(`SELECT count(*) FROM directory_conflicts`) != 0 ||
		e.count(`SELECT count(*) FROM user_identities WHERE user_id = ? AND subject = ?`, alex, p.Subject) != 1 {
		t.Fatal("not linked")
	}
	loc, s := ssoRoundTrip(t, e, p, "/files")
	if s == nil || loc != "/files" {
		t.Fatalf("sign-in after the link: %q", loc)
	}
	if rec := e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(s)); !strings.Contains(rec.Body.String(), `"username":"alex"`) {
		t.Errorf("signed in as %s", rec.Body.String())
	}
}
