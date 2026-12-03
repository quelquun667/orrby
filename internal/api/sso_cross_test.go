package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/quelquun667/orrby/internal/addons/sso/ssotest"
)

// Cross checks of #314 with the conflicts routes of the directory core
// (#311): a conflict "To link" with no local account (reserved name) must
// be listed, and must never be linked nor renamed.
func TestSSOReservedConflictHasNoLocalAccount(t *testing.T) {
	e, p := ssoFixEnv(t, nil)
	admin := e.login("admin", adminPassword, false)
	adminCookie := sessionCookieOf(t, admin)
	p.Set(func(p *ssotest.Provider) {
		p.Subject = "sub-root"
		p.Edit = func(c map[string]any) { c["preferred_username"] = "root" }
	})
	if loc, s := ssoRoundTrip(t, e, p, "/"); s != nil || loc != "/login?sso=failed" {
		t.Fatalf("reserved name: %q", loc)
	}
	if e.count(`SELECT count(*) FROM directory_conflicts WHERE source = 'oidc' AND local_id IS NULL AND wanted_name = 'root'`) != 1 {
		t.Fatal("no conflict without a local account")
	}
	// The list renders it, without a local account.
	rec := e.do(http.MethodGet, "/api/v1/admin/directory/conflicts", nil, withCookie(adminCookie))
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		Conflicts []struct {
			ID         int64           `json:"id"`
			Source     string          `json:"source"`
			WantedName string          `json:"wantedName"`
			Local      json.RawMessage `json:"local"`
		} `json:"conflicts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Conflicts) != 1 {
		t.Fatalf("list: %v %s", err, rec.Body)
	}
	c := out.Conflicts[0]
	if c.Source != "oidc" || c.WantedName != "root" || (len(c.Local) != 0 && string(c.Local) != "null") {
		t.Errorf("conflict: %+v", c)
	}
	base := "/api/v1/admin/directory/conflicts/" + strconv.FormatInt(c.ID, 10)
	users := e.count(`SELECT count(*) FROM users`)
	// Neither the link nor the rename can touch an account: none holds it.
	for _, route := range []string{"/link", "/rename"} {
		rec := e.do(http.MethodPost, base+route, map[string]any{"name": "rooty", "confirmName": ""}, withCookie(adminCookie))
		if rec.Code < 400 {
			t.Errorf("%s of a conflict with no account: %d", route, rec.Code)
		}
	}
	if got := e.count(`SELECT count(*) FROM users`); got != users {
		t.Errorf("%d accounts, was %d", got, users)
	}
	if e.count(`SELECT count(*) FROM users WHERE source = 'oidc' OR external_id IS NOT NULL`) != 0 {
		t.Error("an account was linked or created")
	}
	// Ignoring works, and the name stays refused afterwards.
	wantStatus(t, e.do(http.MethodPost, base+"/ignore", map[string]any{}, withCookie(adminCookie)), http.StatusNoContent)
	if loc, s := ssoRoundTrip(t, e, p, "/"); s != nil || loc != "/login?sso=failed" {
		t.Errorf("after ignoring: %q", loc)
	}
}

// A refused domain is a refusal in the journal, never a conflict nor an
// account.
func TestSSORefusedDomainLeavesNoConflict(t *testing.T) {
	e, p := ssoFixEnv(t, nil)
	p.Set(func(p *ssotest.Provider) {
		p.Subject = "sub-evil"
		p.Edit = func(c map[string]any) {
			c["email"] = "root@evil.example"
			c["preferred_username"] = "root@evil.example"
		}
	})
	if loc, s := ssoRoundTrip(t, e, p, "/"); s != nil || loc != "/login?sso=failed" {
		t.Fatalf("other domain: %q", loc)
	}
	if e.count(`SELECT count(*) FROM directory_conflicts`) != 0 || e.count(`SELECT count(*) FROM users`) != 1 {
		t.Error("a refused domain left a conflict or an account")
	}
	if e.ssoRefusals("domain") != 1 {
		t.Error("domain not journaled")
	}
}

// The SSO is closed by default: a component registered with neither a
// group nor a domain lets nobody in.
func TestSSOClosedWithoutGateLetsNobodyIn(t *testing.T) {
	e, p := ssoFixEnv(t, func(s map[string]any) { delete(s, "allowedDomains") })
	if loc, s := ssoRoundTrip(t, e, p, "/"); s != nil || loc != "/login?sso=failed" {
		t.Fatalf("closed SSO let in: %q", loc)
	}
	if e.count(`SELECT count(*) FROM users`) != 1 || e.count(`SELECT count(*) FROM directory_conflicts`) != 0 {
		t.Error("an account or a conflict was created by a closed SSO")
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sso_refused'`) != 1 {
		t.Error("the refusal is not in the journal")
	}
}

// The callback has its own limiter: a full sign-in costs one start and one
// callback, so an office behind one address can sign in ssoMaxPerIP times
// per window (no double counting), and the next start is refused.
func TestSSOLimitersDoNotCountTwice(t *testing.T) {
	e, p := ssoFixEnv(t, nil)
	for i := range ssoMaxPerIP {
		p.Set(func(p *ssotest.Provider) {
			p.Subject = "sub-" + strconv.Itoa(i)
			p.Edit = func(c map[string]any) { c["preferred_username"] = "user" + strconv.Itoa(i) }
		})
		if loc, s := ssoRoundTrip(t, e, p, "/"); s == nil || loc != "/" {
			t.Fatalf("sign-in %d of %d from one address: %q", i+1, ssoMaxPerIP, loc)
		}
	}
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil)
	if rec.Code == http.StatusFound && rec.Header().Get("Location") != "/login?sso=busy" {
		t.Errorf("start %d went through: %q", ssoMaxPerIP+1, rec.Header().Get("Location"))
	}
}
