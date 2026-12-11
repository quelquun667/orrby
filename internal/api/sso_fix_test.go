package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addons/sso/ssotest"
)

// The fixes of the security review of #314, through the real router.

func ssoFixEnv(t *testing.T, edit func(map[string]any)) (*testEnv, *ssotest.Provider) {
	t.Helper()
	p := ssotest.New(t)
	e := newEnv(t)
	e.setupAdmin()
	e.srv.envBaseURL = "https://orrby.example"
	e.srv.dirAddons = realSSO{ssoAddonFor(t, p, edit)}
	return e, p
}

func ssoFixStart(t *testing.T, e *testEnv) (string, *http.Cookie) {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil)
	wantStatus(t, rec, http.StatusFound)
	for _, ck := range rec.Result().Cookies() {
		if isCookie(ck, ssoCookie) && ck.Value != "" {
			return rec.Header().Get("Location"), ck
		}
	}
	t.Fatal("no cookie")
	return "", nil
}

func hasSession(rec interface{ Result() *http.Response }) bool {
	res := rec.Result()
	defer func() { _ = res.Body.Close() }()
	for _, ck := range res.Cookies() {
		if isCookie(ck, sessionCookie) && ck.Value != "" {
			return true
		}
	}
	return false
}

func (e *testEnv) ssoRefusals(reason string) int {
	return e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sso_refused'
		AND json_extract(details, '$.reason') = ?`, reason)
}

func TestSSOProviderErrorThenCode(t *testing.T) {
	e, p := ssoFixEnv(t, nil)
	authURL, c := ssoFixStart(t, e)
	code, state := p.Authorize(t, authURL)
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"error": {"access_denied"}, "state": {state}}.Encode(), nil, withCookie(c))
	if loc := rec.Header().Get("Location"); loc != "/login?sso=failed" {
		t.Fatalf("error=access_denied: %q", loc)
	}
	// The same state with the code, after the error: the entry is gone.
	rec = e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {code}, "state": {state}}.Encode(), nil, withCookie(c))
	if loc := rec.Header().Get("Location"); loc != "/login?sso=failed" || hasSession(rec) || p.Exchanges != 0 {
		t.Fatalf("after the error: %q, exchanges %d", loc, p.Exchanges)
	}
}

func TestSSOCodeOfAnotherSession(t *testing.T) {
	e, p := ssoFixEnv(t, nil)
	authURL1, _ := ssoFixStart(t, e)
	_, c2 := ssoFixStart(t, e)
	code, state := p.Authorize(t, authURL1)
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {code}, "state": {state}}.Encode(), nil, withCookie(c2))
	if loc := rec.Header().Get("Location"); loc != "/login?sso=failed" || hasSession(rec) || p.Exchanges != 0 {
		t.Fatalf("code of another session: %q, exchanges %d", loc, p.Exchanges)
	}
}

func TestSSOReturnTraps(t *testing.T) {
	e, p := ssoFixEnv(t, nil)
	for _, ret := range []string{"//evil.example", "/\\evil.example", "/%2F%2Fevil.example", "/%5Cevil.example",
		"https://evil.example", "/%09/evil.example", "/\t/evil.example", "/.//evil.example"} {
		loc, session := ssoRoundTrip(t, e, p, ret)
		if session == nil || strings.HasPrefix(loc, "//") || strings.Contains(loc, "\\") || strings.Contains(loc, "://") {
			t.Errorf("return %q: %q", ret, loc)
		}
	}
}

func TestSSODisabledAndTwoFactor(t *testing.T) {
	e, p := ssoFixEnv(t, nil)
	if _, s := ssoRoundTrip(t, e, p, "/"); s == nil {
		t.Fatal("first sign-in")
	}
	e.exec(`INSERT INTO user_totp (user_id) SELECT id FROM users WHERE username = 'alex'`)
	if loc, s := ssoRoundTrip(t, e, p, "/"); s != nil || !strings.HasPrefix(loc, "/login#sso2fa=") {
		t.Errorf("two-step sign-in: %q, session %v", loc, s)
	}
	e.exec(`DELETE FROM user_totp`)
	e.exec(`UPDATE users SET disabled = 1, disabled_by = 'admin' WHERE username = 'alex'`)
	if loc, s := ssoRoundTrip(t, e, p, "/"); s != nil || loc != "/login?sso=failed" {
		t.Errorf("disabled account: %q", loc)
	}
}

// Taken and reserved names are conflicts "To link", never accounts.
func TestSSONames(t *testing.T) {
	e, p := ssoFixEnv(t, nil)
	name := func(n, sub string) {
		p.Set(func(p *ssotest.Provider) {
			p.Subject = sub
			p.Edit = func(c map[string]any) { c["preferred_username"] = n }
		})
	}
	refused := func(what string) {
		t.Helper()
		if loc, s := ssoRoundTrip(t, e, p, "/"); s != nil || loc != "/login?sso=failed" {
			t.Errorf("%s: %q", what, loc)
		}
	}
	name("ADMIN@example.org", "sub-admin")
	refused("the local admin's name")
	// Adapted (owner's decision, 2026-11-26): a reserved name is written
	// without the local account that holds it, so the page only offers
	// "Ignore" and the directory's "admin" is never the local one.
	if e.count(`SELECT count(*) FROM directory_conflicts WHERE wanted_name = 'admin' AND source = 'oidc' AND local_id IS NULL`) != 1 {
		t.Error("conflict on admin not recorded without a local account")
	}
	for i, n := range []string{"root", "Support", "postmaster", "orrby"} {
		name(n, "sub-reserved-"+string(rune('a'+i)))
		refused("reserved " + n)
	}
	if got := e.count(`SELECT count(*) FROM users WHERE username IN ('root', 'support', 'postmaster', 'orrby')`); got != 0 {
		t.Errorf("%d accounts with a reserved name", got)
	}
	if got := e.count(`SELECT count(*) FROM directory_conflicts WHERE source = 'oidc' AND local_id IS NULL`); got != 5 {
		t.Errorf("%d conflicts for reserved names, want 5 (admin and the 4 others)", got)
	}
	// Another sub with the name of an SSO account: a conflict.
	name("carol", "sub-carol")
	if _, s := ssoRoundTrip(t, e, p, "/"); s == nil {
		t.Fatal("carol")
	}
	name("carol", "sub-carol-2")
	refused("changed sub")
	// Trapped characters.
	name("ale\u202ex", "sub-3")
	if loc, s := ssoRoundTrip(t, e, p, "/"); s != nil {
		t.Errorf("trapped name accepted: %q", loc)
	}
}

// Begin first: a provider down leaves nothing in the table.
func TestSSOStartLeavesNothingWhenBeginFails(t *testing.T) {
	e, p := ssoFixEnv(t, nil)
	p.Server.Close()
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil)
	// Adapted: the start sends the browser back to the sign-in page, never
	// a JSON page (owner's decision, 2026-11-27).
	wantStatus(t, rec, http.StatusFound)
	if loc := rec.Header().Get("Location"); loc != "/login?sso=unavailable" {
		t.Errorf("sent to %q", loc)
	}
	if n := e.srv.ssoPending.Len(); n != 0 {
		t.Errorf("%d sign-ins in flight after a failed Begin", n)
	}
}

func TestSSOCallbackLimitedPerAddress(t *testing.T) {
	e, _ := ssoFixEnv(t, nil)
	for i := range ssoMaxPerIP {
		rec := e.do(http.MethodGet, "/api/v1/auth/sso/callback?state=x&code=y", nil)
		if loc := rec.Header().Get("Location"); loc != "/login?sso=failed" {
			t.Fatalf("callback %d: %q", i, loc)
		}
	}
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/callback?state=x&code=y", nil)
	if loc := rec.Header().Get("Location"); loc != "/login?sso=busy" {
		t.Fatalf("callback past the limit: %q", loc)
	}
}

func TestSSORefusalsJournaled(t *testing.T) {
	// Outside the access group.
	e, p := ssoFixEnv(t, func(s map[string]any) { s["accessGroup"] = "admins" })
	if _, s := ssoRoundTrip(t, e, p, "/"); s != nil {
		t.Fatal("signed in outside the access group")
	}
	if e.ssoRefusals("access_group") != 1 {
		t.Error("access_group not journaled")
	}
	// Another domain.
	p.Set(func(p *ssotest.Provider) { p.Edit = func(c map[string]any) { c["email"] = "alex@evil.example" } })
	ssoRoundTrip(t, e, p, "/")
	if e.ssoRefusals("domain") != 1 {
		t.Error("domain not journaled")
	}
	// A provider that stops answering after the start.
	e2, p2 := ssoFixEnv(t, nil)
	authURL, c := ssoFixStart(t, e2)
	code, state := p2.Authorize(t, authURL)
	p2.Server.Close()
	rec := e2.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {code}, "state": {state}}.Encode(), nil, withCookie(c))
	if loc := rec.Header().Get("Location"); loc != "/login?sso=unavailable" {
		t.Fatalf("provider down: %q", loc)
	}
	if e2.ssoRefusals("provider_unreachable") != 1 {
		t.Error("provider_unreachable not journaled")
	}
	// Never the secret nor a token in the journal.
	if e2.count(`SELECT count(*) FROM audit_log WHERE details LIKE ? OR details LIKE '%eyJ%'`,
		"%"+p2.ClientSecret+"%") != 0 {
		t.Error("a secret or a token in the journal")
	}
}
