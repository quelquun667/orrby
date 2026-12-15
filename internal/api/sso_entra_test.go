package api

import (
	"database/sql"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/sso/ssotest"
)

// The automatic link of an SSO identity to the account an Entra ID sync
// created, by the token's oid (owner's decision, 2026-12-15), through the
// real sso addon, the fake OpenID Connect provider and a migrated database.

// entraSSO hands the core the real sso addon and an Entra ID addon running
// for tenant on issuer (the provider's unless set otherwise); off: Entra ID
// is not added.
type entraSSO struct {
	l              addon.ExternalLogin
	tenant, issuer string
	off            bool
}

func (*entraSSO) PasswordVerifier() (addon.PasswordVerifier, bool) { return nil, false }
func (d *entraSSO) ExternalLogin() (addon.ExternalLogin, bool)     { return d.l, true }
func (d *entraSSO) LinkTenant() (tenantID, issuer string)          { return d.tenant, d.issuer }

func (d *entraSSO) EntraLinker() (addon.TenantLinker, bool) {
	if d.off {
		return nil, false
	}
	return d, true
}

// The oids of the tests: amartin's (an Entra ID account) and one no sync
// brought.
const (
	oidAlex    = "0f1e2d3c-aaaa-bbbb-cccc-000000000001"
	oidUnknown = "0f1e2d3c-aaaa-bbbb-cccc-0000000000ff"
	otherTID   = "99999999-2222-3333-4444-555555555555"
)

// newEntraSSOEnv is a server with the SSO (gate: edit of the settings, the
// fake provider's domain by default) and Entra ID set up for entraTenant on
// the provider's issuer, and amartin, an Entra ID account with oid oidAlex.
// The provider's next tokens carry the tenant's tid and oidAlex.
func newEntraSSOEnv(t *testing.T, edit func(map[string]any)) (*testEnv, *ssotest.Provider, *entraSSO) {
	t.Helper()
	return newEntraSSOEnvAt(t, edit, false)
}

// newEntraSSOEnvAt is newEntraSSOEnv; with tenantPath the provider's issuer
// has the shape of a real one, <server>/<tid>/v2.0.
func newEntraSSOEnvAt(t *testing.T, edit func(map[string]any), tenantPath bool) (*testEnv, *ssotest.Provider, *entraSSO) {
	t.Helper()
	p := ssotest.New(t)
	if tenantPath {
		p.UseTenantPath(entraTenant)
	}
	e := newEnv(t)
	e.setupAdmin()
	e.useBaseURL("https://orrby.example")
	d := &entraSSO{l: ssoAddonFor(t, p, edit), tenant: entraTenant, issuer: p.Issuer}
	e.srv.dirAddons = d
	p.Set(func(p *ssotest.Provider) { p.TID, p.OID = entraTenant, oidAlex })
	e.exec(`INSERT INTO users (username, source, directory_kind, external_id, email)
		VALUES ('amartin', 'ldap', 'entra', ?, 'alex@example.org')`, oidAlex)
	return e, p, d
}

// noGate leaves the SSO without a gate of its own (no access group, no
// domain): with Entra ID ready, the sync is the only gate.
func noGate(s map[string]any) { delete(s, "allowedDomains") }

// ssoTry is a whole SSO sign-in: the start, the provider, the callback. It
// returns where the callback sent the browser and the session cookie; ""
// and nil when the start itself is refused (no sign-in button).
func ssoTry(t *testing.T, e *testEnv, p *ssotest.Provider) (string, *http.Cookie) {
	t.Helper()
	if !e.srv.ssoPublic().Enabled {
		return "", nil
	}
	return ssoRoundTrip(t, e, p, "/")
}

func wantSignedIn(t *testing.T, what, loc string, session *http.Cookie) {
	t.Helper()
	if loc != "/" || session == nil {
		t.Fatalf("%s: sent to %q, session %v; want signed in", what, loc, session)
	}
}

func wantSSORefused(t *testing.T, what, loc string, session *http.Cookie) {
	t.Helper()
	if loc != "/login?sso=failed" || session != nil {
		t.Fatalf("%s: sent to %q, session %v; want refused", what, loc, session)
	}
}

// identitiesOf counts the SSO identities of the account name.
func (e *testEnv) identitiesOf(name string) int {
	e.t.Helper()
	return e.count(`SELECT count(*) FROM user_identities i JOIN users u ON u.id = i.user_id WHERE u.username = ?`, name)
}

func (e *testEnv) journalCount(action string) int {
	e.t.Helper()
	return e.count(`SELECT count(*) FROM audit_log WHERE action = ?`, action)
}

// wantNoOIDCAccount checks that only the administrator and the Entra ID
// accounts exist: a person of the tenant never gets an oidc account.
func (e *testEnv) wantNoOIDCAccount() {
	e.t.Helper()
	if n := e.count(`SELECT count(*) FROM users WHERE source = 'oidc'`); n != 0 {
		e.t.Fatalf("%d accounts created by the SSO", n)
	}
}

func TestSSOEntraAutoLink(t *testing.T) {
	e, p, _ := newEntraSSOEnv(t, nil)
	loc, session := ssoTry(t, e, p)
	wantSignedIn(t, "first sign-in", loc, session)
	if e.count(`SELECT count(*) FROM user_identities i JOIN users u ON u.id = i.user_id
		WHERE u.username = 'amartin' AND i.issuer = ? AND i.subject = 'sub-alex' AND i.name = 'alex'
		AND i.last_used_at IS NOT NULL`, p.Issuer) != 1 {
		t.Fatal("the identity was not linked to amartin")
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sso_linked_auto'
		AND target_id = (SELECT CAST(id AS TEXT) FROM users WHERE username = 'amartin')
		AND json_extract(details, '$.name') = 'alex' AND json_extract(details, '$.issuer') = ?`, p.Issuer) != 1 {
		t.Fatal("the link is not in the journal, or not as it should be")
	}
	e.wantNoOIDCAccount()

	// Signed in again: found by (issuer, subject), no new link nor line.
	loc, session = ssoTry(t, e, p)
	wantSignedIn(t, "second sign-in", loc, session)
	if e.identitiesOf("amartin") != 1 || e.journalCount("directory.sso_linked_auto") != 1 {
		t.Fatal("the second sign-in linked again")
	}
}

func TestSSOEntraOtherTenant(t *testing.T) {
	e, p, _ := newEntraSSOEnv(t, nil)
	p.Set(func(p *ssotest.Provider) { p.TID = otherTID })
	// The SSO's own gate decides, as without Entra ID: an oidc account.
	loc, session := ssoTry(t, e, p)
	wantSignedIn(t, "another tenant through the SSO's gate", loc, session)
	if e.identitiesOf("amartin") != 0 || e.journalCount("directory.sso_linked_auto") != 0 {
		t.Fatal("an identity of another tenant was linked by its oid")
	}
	if e.identitiesOf("alex") != 1 || e.count(`SELECT count(*) FROM users WHERE username = 'alex' AND source = 'oidc'`) != 1 {
		t.Fatal("the SSO's gate did not decide")
	}
	// Without a tid either.
	p.Set(func(p *ssotest.Provider) { p.TID, p.Subject = "", "sub-two" })
	if ssoTry(t, e, p); e.identitiesOf("amartin") != 0 {
		t.Fatal("an identity without a tid was linked by its oid")
	}
}

// A refusal of DecideEntraLink without Fallback ends the sign-in, written
// once to the journal, and never creates an oidc account.
func refusedNoFallback(t *testing.T, e *testEnv, p *ssotest.Provider, reason string) {
	t.Helper()
	loc, session := ssoTry(t, e, p)
	wantSSORefused(t, reason, loc, session)
	if n := e.ssoRefusals("entra_" + reason); n != 1 {
		t.Fatalf("%d journal lines entra_%s, want 1", n, reason)
	}
	if n := e.journalCount("directory.sso_refused"); n != 1 {
		t.Fatalf("%d refusal lines, want 1", n)
	}
	e.wantNoOIDCAccount()
	if n := e.count(`SELECT count(*) FROM user_identities`); n != 0 {
		t.Fatalf("%d identities linked", n)
	}
	if e.journalCount("directory.sso_linked_auto") != 0 {
		t.Fatal("a refused link is in the journal")
	}
}

func TestSSOEntraDisabledNoFallback(t *testing.T) {
	e, p, _ := newEntraSSOEnv(t, nil)
	e.exec(`UPDATE users SET disabled = 1 WHERE username = 'amartin'`)
	refusedNoFallback(t, e, p, "disabled")
}

func TestSSOEntraGone(t *testing.T) {
	e, p, _ := newEntraSSOEnv(t, nil)
	e.exec(`UPDATE users SET directory_missing_since = 1 WHERE username = 'amartin'`)
	refusedNoFallback(t, e, p, "gone")
}

func TestSSOEntraNoOID(t *testing.T) {
	for name, edit := range map[string]func(map[string]any){"SSO gate open": nil, "no SSO gate": noGate} {
		t.Run(name, func(t *testing.T) {
			e, p, _ := newEntraSSOEnv(t, edit)
			// An Entra ID account of the token's very name: never linked
			// by it.
			e.exec(`INSERT INTO users (username, source, directory_kind, external_id)
				VALUES ('alex', 'ldap', 'entra', '0f1e2d3c-aaaa-bbbb-cccc-000000000002')`)
			p.Set(func(p *ssotest.Provider) { p.OID = "" })
			refusedNoFallback(t, e, p, "no_oid")
			// An oid of another type reads "": the same.
			p.Set(func(p *ssotest.Provider) { p.RawOID = 12345 })
			if loc, session := ssoTry(t, e, p); session != nil || e.ssoRefusals("entra_no_oid") != 2 {
				t.Fatalf("a numeric oid: sent to %q", loc)
			}
		})
	}
}

func TestSSOEntraNotSynced(t *testing.T) {
	// The SSO's gate (accepted domains) admits the person: still refused.
	e, p, _ := newEntraSSOEnv(t, nil)
	p.Set(func(p *ssotest.Provider) { p.OID = oidUnknown })
	users := e.count(`SELECT count(*) FROM users`)
	refusedNoFallback(t, e, p, "not_synced")
	if e.count(`SELECT count(*) FROM users`) != users {
		t.Fatal("an account was created")
	}
}

// An account of kind ldap (one from 1.10.0, whose kind reads ldap by
// default) whose external id is the oid is never linked: the account is
// looked up among the Entra ID ones only (DecideEntraLink's not_entra can
// then not be reached from a sign-in), and the person is not synced.
func TestSSOEntraNotEntra(t *testing.T) {
	e, p, _ := newEntraSSOEnv(t, nil)
	e.exec(`INSERT INTO users (username, source, external_id) VALUES ('ldapalex', 'ldap', ?)`, oidUnknown)
	p.Set(func(p *ssotest.Provider) { p.OID = strings.ToUpper(oidUnknown) })
	refusedNoFallback(t, e, p, "not_synced")
	if e.identitiesOf("ldapalex") != 0 {
		t.Fatal("an LDAP account was linked by an oid")
	}
}

func TestSSOEntraIdentityTaken(t *testing.T) {
	t.Run("a local account linked from My account", func(t *testing.T) {
		e, p, _ := newEntraSSOEnv(t, nil)
		e.exec(`INSERT INTO users (username, password_hash) VALUES ('kim', 'x')`)
		e.exec(`INSERT INTO user_identities (user_id, issuer, subject, created_at)
			VALUES ((SELECT id FROM users WHERE username = 'kim'), ?, 'sub-alex', 1)`, p.Issuer)
		loc, session := ssoTry(t, e, p)
		wantSignedIn(t, "the local account", loc, session)
		if e.count(`SELECT count(*) FROM user_identities WHERE subject = 'sub-alex' AND last_used_at IS NOT NULL
			AND user_id = (SELECT id FROM users WHERE username = 'kim')`) != 1 {
			t.Fatal("not signed in as kim")
		}
		if e.identitiesOf("amartin") != 0 || e.journalCount("directory.sso_linked_auto") != 0 {
			t.Fatal("the automatic link was tried")
		}
	})
	t.Run("an oidc account from before Entra ID", func(t *testing.T) {
		e, p, _ := newEntraSSOEnv(t, nil)
		e.exec(`INSERT INTO users (username, source, external_id) VALUES ('alexo', 'oidc', 'oidc-old')`)
		e.exec(`INSERT INTO user_identities (user_id, issuer, subject, created_at)
			VALUES ((SELECT id FROM users WHERE username = 'alexo'), ?, 'sub-alex', 1)`, p.Issuer)
		loc, session := ssoTry(t, e, p)
		wantSSORefused(t, "the oidc account", loc, session)
		if e.ssoRefusals("entra_not_synced") != 1 || e.journalCount("directory.sso_refused") != 1 {
			t.Fatal("the refusal is not in the journal once")
		}
		if e.count(`SELECT count(*) FROM user_identities WHERE last_used_at IS NOT NULL`) != 0 || e.identitiesOf("amartin") != 0 {
			t.Fatal("the oidc account was signed in, or amartin linked")
		}
	})
}

// addIdentity links the account name to a further identity of issuer.
func (e *testEnv) addIdentity(name, issuer, subject, label string) {
	e.t.Helper()
	e.exec(`INSERT INTO user_identities (user_id, issuer, subject, created_at, name)
		VALUES ((SELECT id FROM users WHERE username = ?), ?, ?, 1, ?)`, name, issuer, subject, label)
}

func TestSSOEntraAccountLinked(t *testing.T) {
	e, p, _ := newEntraSSOEnv(t, nil)
	e.addIdentity("amartin", p.Issuer, "sub-old-1", "alex")
	e.addIdentity("amartin", p.Issuer, "sub-old-2", "alex")
	loc, session := ssoTry(t, e, p)
	wantSSORefused(t, "two identities of the issuer", loc, session)
	if e.ssoRefusals("entra_account_linked") != 1 || e.identitiesOf("amartin") != 2 {
		t.Fatal("not refused as account_linked, or the identities changed")
	}
	e.wantNoOIDCAccount()

	// An identity of another issuer does not count.
	e2, p2, _ := newEntraSSOEnv(t, nil)
	e2.addIdentity("amartin", "https://other.example", "sub-elsewhere", "alex")
	loc, session = ssoTry(t, e2, p2)
	wantSignedIn(t, "an identity of another issuer", loc, session)
	if e2.identitiesOf("amartin") != 2 {
		t.Fatal("the identity of another issuer was touched")
	}
}

// Fallback: not an identity of the Entra ID tenant, the SSO decides as in
// 1.10.0.
func TestSSOEntraFallbacks(t *testing.T) {
	t.Run("Entra ID not added", func(t *testing.T) {
		e, p, d := newEntraSSOEnv(t, nil)
		d.off = true
		loc, session := ssoTry(t, e, p)
		wantSignedIn(t, "without Entra ID", loc, session)
		if e.identitiesOf("amartin") != 0 || e.count(`SELECT count(*) FROM users WHERE username = 'alex' AND source = 'oidc'`) != 1 {
			t.Fatal("without Entra ID the sign-in is not 1.10.0's")
		}
	})
	t.Run("Entra ID not set up", func(t *testing.T) {
		e, p, d := newEntraSSOEnv(t, nil)
		d.tenant = ""
		if loc, session := ssoTry(t, e, p); session == nil || e.identitiesOf("amartin") != 0 {
			t.Fatalf("Entra ID without a tenant: sent to %q", loc)
		}
	})
	t.Run("another issuer", func(t *testing.T) {
		e, p, d := newEntraSSOEnv(t, nil)
		d.issuer = "https://login.microsoftonline.com/" + entraTenant + "/v2.0"
		if loc, session := ssoTry(t, e, p); session == nil || e.identitiesOf("amartin") != 0 {
			t.Fatalf("another issuer: sent to %q", loc)
		}
	})
}

func TestSSOEntraGateBypass(t *testing.T) {
	e, p, _ := newEntraSSOEnv(t, noGate)
	loc, session := ssoTry(t, e, p)
	wantSignedIn(t, "an Entra ID account, no SSO gate", loc, session)
	if e.identitiesOf("amartin") != 1 {
		t.Fatal("not linked")
	}
	// Linked: signed in again without the SSO's gate.
	loc, session = ssoTry(t, e, p)
	wantSignedIn(t, "linked, no SSO gate", loc, session)
	// A person of the tenant no sync brought: refused.
	p.Set(func(p *ssotest.Provider) { p.Subject, p.OID = "sub-other", oidUnknown })
	loc, session = ssoTry(t, e, p)
	wantSSORefused(t, "no account, no SSO gate", loc, session)
	e.wantNoOIDCAccount()
}

func TestSSOEntraKeptIdentityRefused(t *testing.T) {
	e, p, _ := newEntraSSOEnv(t, nil)
	e.addIdentity("amartin", p.Issuer, "sub-alex", "alex")
	// The token's oid is not amartin's: someone else's identity was kept.
	p.Set(func(p *ssotest.Provider) { p.OID = oidUnknown })
	loc, session := ssoTry(t, e, p)
	wantSSORefused(t, "another oid", loc, session)
	if e.ssoRefusals("entra_oid_mismatch") != 1 {
		t.Fatal("the refusal is not in the journal")
	}
	// amartin's oid from another tenant, the SSO's gate admitting it.
	p.Set(func(p *ssotest.Provider) { p.OID, p.TID = oidAlex, otherTID })
	loc, session = ssoTry(t, e, p)
	wantSSORefused(t, "another tid", loc, session)
	if e.ssoRefusals("entra_oid_mismatch") != 2 {
		t.Fatal("the refusal is not in the journal")
	}
	if e.count(`SELECT count(*) FROM sessions WHERE user_id = (SELECT id FROM users WHERE username = 'amartin')`) != 0 {
		t.Fatal("a session was opened")
	}
}

func TestSSOEntraRemovedNeedsGate(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(map[string]any)
		in   bool
	}{
		{"no SSO gate", noGate, false},
		{"an SSO gate that refuses", func(s map[string]any) { s["allowedDomains"] = []string{"other.example"} }, false},
		{"an SSO gate that admits", nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, p, d := newEntraSSOEnv(t, c.edit)
			e.addIdentity("amartin", p.Issuer, "sub-alex", "alex")
			d.off = true
			loc, session := ssoTry(t, e, p)
			if c.in {
				wantSignedIn(t, c.name, loc, session)
			} else if session != nil {
				t.Fatalf("Entra ID removed: signed in through %s", c.name)
			}
		})
	}
}

// ssoCallbackOf runs the start and the provider of a sign-in, and returns
// its callback to run later.
func ssoCallbackOf(t *testing.T, e *testEnv, p *ssotest.Provider) func() int {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil)
	wantStatus(t, rec, http.StatusFound)
	var c *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		if isCookie(ck, ssoCookie) && ck.Value != "" {
			c = ck
		}
	}
	code, state := p.Authorize(t, rec.Header().Get("Location"))
	target := "/api/v1/auth/sso/callback?" + url.Values{"code": {code}, "state": {state}}.Encode()
	return func() int {
		r := e.do(http.MethodGet, target, nil, withCookie(c))
		n := 0
		for _, ck := range r.Result().Cookies() {
			if isCookie(ck, sessionCookie) && ck.Value != "" {
				n++
			}
		}
		return n
	}
}

// both runs two callbacks at once and returns the sessions they opened.
func both(a, b func() int) int {
	var wg sync.WaitGroup
	var na, nb int
	wg.Add(2)
	go func() { defer wg.Done(); na = a() }()
	go func() { defer wg.Done(); nb = b() }()
	wg.Wait()
	return na + nb
}

func TestSSOEntraAutoLinkRace(t *testing.T) {
	e, p, _ := newEntraSSOEnv(t, nil)
	for i := range 5 {
		a, b := ssoCallbackOf(t, e, p), ssoCallbackOf(t, e, p)
		if n := both(a, b); n != 2 {
			t.Fatalf("round %d: %d sessions, want 2", i, n)
		}
		if e.identitiesOf("amartin") != 1 || e.count(`SELECT count(*) FROM user_identities`) != 1 {
			t.Fatalf("round %d: the identity was linked twice", i)
		}
		if e.journalCount("directory.sso_linked_auto") != 1 {
			t.Fatalf("round %d: %d link lines", i, e.journalCount("directory.sso_linked_auto"))
		}
		// Again from scratch.
		e.exec(`DELETE FROM user_identities`)
		e.exec(`DELETE FROM audit_log WHERE action = 'directory.sso_linked_auto'`)
	}
}

// [RELINK] (owner's decision, 2026-12-15): a new SSO application gives the
// same person a new sub; the account's one identity of the issuer is
// replaced when the tid and the oid are the account's.

func TestSSOEntraRelink(t *testing.T) {
	e, p, _ := newEntraSSOEnv(t, nil)
	e.addIdentity("amartin", p.Issuer, "sub-old-app", "alex.old")
	p.Set(func(p *ssotest.Provider) { p.Subject = "sub-new-app" })
	loc, session := ssoTry(t, e, p)
	wantSignedIn(t, "the new application", loc, session)
	if e.count(`SELECT count(*) FROM user_identities i JOIN users u ON u.id = i.user_id
		WHERE u.username = 'amartin' AND i.issuer = ? AND i.subject = 'sub-new-app' AND i.name = 'alex'`, p.Issuer) != 1 ||
		e.identitiesOf("amartin") != 1 {
		t.Fatal("the old identity was not replaced by the new one")
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sso_relinked_auto'
		AND target_id = (SELECT CAST(id AS TEXT) FROM users WHERE username = 'amartin')
		AND json_extract(details, '$.old_name') = 'alex.old' AND json_extract(details, '$.name') = 'alex'
		AND json_extract(details, '$.issuer') = ?`, p.Issuer) != 1 {
		t.Fatal("the replacement is not in the journal, or not as it should be")
	}
	if e.journalCount("directory.sso_linked_auto") != 0 {
		t.Fatal("a replacement journaled as a first link")
	}
	// Signed in again: the new identity, nothing more.
	loc, session = ssoTry(t, e, p)
	wantSignedIn(t, "again", loc, session)
	if e.journalCount("directory.sso_relinked_auto") != 1 || e.identitiesOf("amartin") != 1 {
		t.Fatal("the second sign-in replaced again")
	}
	// Back to the old application (same tid and oid): replaced again, in
	// the journal again; still one identity of the issuer.
	p.Set(func(p *ssotest.Provider) { p.Subject = "sub-old-app" })
	loc, session = ssoTry(t, e, p)
	wantSignedIn(t, "back to the old application", loc, session)
	if e.identitiesOf("amartin") != 1 || e.journalCount("directory.sso_relinked_auto") != 2 ||
		e.count(`SELECT count(*) FROM user_identities WHERE subject = 'sub-old-app'`) != 1 {
		t.Fatal("the way back was not one more replacement")
	}
}

func TestSSOEntraRelinkTwoIdentities(t *testing.T) {
	e, p, _ := newEntraSSOEnv(t, nil)
	e.addIdentity("amartin", p.Issuer, "sub-old-1", "alex")
	e.addIdentity("amartin", p.Issuer, "sub-old-2", "alex")
	p.Set(func(p *ssotest.Provider) { p.Subject = "sub-new-app" })
	loc, session := ssoTry(t, e, p)
	wantSSORefused(t, "two identities", loc, session)
	if e.count(`SELECT count(*) FROM user_identities WHERE subject IN ('sub-old-1', 'sub-old-2')`) != 2 ||
		e.count(`SELECT count(*) FROM user_identities`) != 2 {
		t.Fatal("an identity was removed or added")
	}
	if e.ssoRefusals("entra_account_linked") != 1 || e.journalCount("directory.sso_relinked_auto") != 0 {
		t.Fatal("the refusal is not in the journal, or a replacement is")
	}
}

func TestSSOEntraRelinkRace(t *testing.T) {
	e, p, _ := newEntraSSOEnv(t, nil)
	e.addIdentity("amartin", p.Issuer, "sub-old-app", "alex.old")
	p.Set(func(p *ssotest.Provider) { p.Subject = "sub-new-app" })
	a, b := ssoCallbackOf(t, e, p), ssoCallbackOf(t, e, p)
	if n := both(a, b); n != 2 {
		t.Fatalf("%d sessions, want 2", n)
	}
	if e.identitiesOf("amartin") != 1 ||
		e.count(`SELECT count(*) FROM user_identities WHERE subject = 'sub-new-app'`) != 1 {
		t.Fatal("not one identity of the issuer, the new one")
	}
	if n := e.journalCount("directory.sso_relinked_auto"); n > 1 {
		t.Fatalf("%d replacement lines", n)
	}
}

func TestSSOEntraRelinkOtherOID(t *testing.T) {
	e, p, _ := newEntraSSOEnv(t, nil)
	e.addIdentity("amartin", p.Issuer, "sub-old-app", "alex.old")
	// The old sub with another oid: refused, nothing removed.
	p.Set(func(p *ssotest.Provider) { p.Subject, p.OID = "sub-old-app", oidUnknown })
	loc, session := ssoTry(t, e, p)
	wantSSORefused(t, "the old sub, another oid", loc, session)
	if e.ssoRefusals("entra_oid_mismatch") != 1 || e.count(`SELECT count(*) FROM user_identities WHERE subject = 'sub-old-app'`) != 1 {
		t.Fatal("not refused as oid_mismatch, or the identity was removed")
	}
	// A new sub with another oid: not amartin's, nothing removed either.
	p.Set(func(p *ssotest.Provider) { p.Subject = "sub-new-app" })
	ssoTry(t, e, p)
	if e.identitiesOf("amartin") != 1 || e.journalCount("directory.sso_relinked_auto") != 0 {
		t.Fatal("a token of another oid replaced amartin's identity")
	}
}

// No sub, oid nor token in any journal line, and the tid only in the issuer
// field of the two auto-link lines (R3, R5; owner's decision, 2026-12-15:
// the issuer, <tid>/v2.0, is kept, the administrators see it in the settings).
// The provider has the issuer of a real tenant, so that the tid is there.
func TestSSOEntraJournalNoIDs(t *testing.T) {
	e, p, _ := newEntraSSOEnvAt(t, nil, true)
	if !strings.Contains(p.Issuer, "/"+entraTenant+"/v2.0") {
		t.Fatalf("the test's issuer %q has not the shape of a real one", p.Issuer)
	}
	p.Set(func(p *ssotest.Provider) { p.Subject = "sub-secret-first" })
	ssoTry(t, e, p) // linked
	p.Set(func(p *ssotest.Provider) { p.Subject = "sub-secret-second" })
	e.exec(`UPDATE user_identities SET subject = 'sub-secret-old'`)
	ssoTry(t, e, p) // replaced
	p.Set(func(p *ssotest.Provider) { p.Subject, p.OID = "sub-secret-third", oidUnknown })
	ssoTry(t, e, p) // refused, not synced
	p.Set(func(p *ssotest.Provider) { p.OID = "" })
	ssoTry(t, e, p) // refused, no oid
	if e.journalCount("directory.sso_linked_auto") != 1 || e.journalCount("directory.sso_relinked_auto") != 1 ||
		e.journalCount("directory.sso_refused") != 2 {
		t.Fatal("the journal lines are not those expected")
	}
	rows, err := e.db.QueryContext(t.Context(), `SELECT * FROM audit_log`)
	issuerLines := 0
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	cols, _ := rows.Columns()
	for rows.Next() {
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		var line strings.Builder
		for _, v := range vals {
			line.WriteString(v.String + " ")
		}
		low := strings.ToLower(line.String())
		// The issuer field of an auto-link line is the only place of the tid.
		if strings.Contains(low, "directory.sso_linked_auto") || strings.Contains(low, "directory.sso_relinked_auto") {
			if !strings.Contains(low, `"issuer":"`+strings.ToLower(p.Issuer)+`"`) {
				t.Errorf("an auto-link line has not the issuer field: %s", line.String())
			}
			issuerLines++
			low = strings.ReplaceAll(low, strings.ToLower(p.Issuer), "")
		}
		for _, bad := range []string{"sub-secret", oidAlex, oidUnknown, entraTenant, "eyj"} {
			if strings.Contains(low, bad) {
				t.Errorf("a journal line holds %q: %s", bad, line.String())
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if issuerLines != 2 {
		t.Fatalf("%d auto-link lines read, want 2", issuerLines)
	}
}

// A guest of the tenant refused as not synced is named in the journal by
// the name the provider gives (its UPN, which makes no account name), never
// by its sub, oid nor tid (the trial of 1.11.0).
func TestSSOEntraNotSyncedNamed(t *testing.T) {
	const upn = "eli_example.net#EXT#@contoso.example"
	e, p, _ := newEntraSSOEnv(t, nil)
	p.Set(func(p *ssotest.Provider) {
		p.OID = oidUnknown
		p.Edit = func(c map[string]any) {
			c["preferred_username"] = upn
			delete(c, "email")
			delete(c, "email_verified")
		}
	})
	refusedNoFallback(t, e, p, "not_synced")
	var details string
	if err := e.db.QueryRowContext(t.Context(), `SELECT details FROM audit_log WHERE action = 'directory.sso_refused'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(details, `"name":"`+upn+`"`) {
		t.Fatalf("details %s, want the name %s", details, upn)
	}
	for _, secret := range []string{oidUnknown, "sub-alex"} {
		if strings.Contains(details, secret) {
			t.Fatalf("details %s name %s", details, secret)
		}
	}
	// A name with a control character or out of bounds is left out.
	for _, bad := range []string{"eli\x01@contoso.example", strings.Repeat("e", 129)} {
		if got := printable(bad); got != "" {
			t.Errorf("printable(%q) = %q", bad, got)
		}
	}
}
