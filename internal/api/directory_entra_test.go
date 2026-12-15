package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/directory"
)

const entraTenant = "abcdef01-2222-3333-4444-555555555555"

// entraDirectory is fakeDirectory with the Entra ID addon added and
// running for tenant, behind the same SSO issuer (linkIssuer) unless
// issuer says another.
type entraDirectory struct {
	*fakeDirectory
	tenant, issuer string
}

func (d *entraDirectory) EntraLinker() (addon.TenantLinker, bool) { return d, true }

func (d *entraDirectory) LinkTenant() (tenantID, issuer string) {
	if d.issuer != "" {
		return d.tenant, d.issuer
	}
	return d.tenant, linkIssuer
}

// newEntraEnv is newDirEnv with the Entra ID addon running for entraTenant
// and eva, an Entra ID administrator's account (oid "oid-eva").
func newEntraEnv(t *testing.T, f *fakeDirectory) (*testEnv, *entraDirectory, *http.Cookie) {
	t.Helper()
	e, admin := newDirEnv(t, f)
	d := &entraDirectory{fakeDirectory: f, tenant: entraTenant}
	e.srv.dirAddons = d
	e.useBaseURL("https://orrby.example")
	admin = &http.Cookie{Name: hostPrefix + admin.Name, Value: admin.Value} //nolint:gosec // a request cookie
	e.exec(`INSERT INTO users (username, source, directory_kind, external_id, is_admin) VALUES ('eva', 'ldap', 'entra', 'oid-eva', 1)`)
	return e, d, admin
}

// ssoWith signs in through the fake provider with the identity id.
func (e *testEnv) ssoWith(f *fakeDirectory, id addon.Identity) *httptest.ResponseRecorder {
	e.t.Helper()
	f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
		id.Nonce = l.Nonce
		return id, nil
	}
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil)
	return e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {"c"}, "state": {f.started.State}}.Encode(),
		nil, withCookie(rec.Result().Cookies()[0]))
}

// evaIdentity is eva's identity at the provider, already linked to her
// account; allowed says whether the SSO's own gate lets it in.
func (e *testEnv) evaIdentity(allowed bool) addon.Identity {
	e.linkIdentity("eva", "sub-eva")
	return addon.Identity{Issuer: linkIssuer, Subject: "sub-eva", Allowed: allowed, Username: "eva",
		TenantID: entraTenant, ObjectID: "oid-eva", AuthTime: e.clock}
}

func TestConfirmEntraSettings(t *testing.T) {
	if !needsConfirm(http.MethodPut, "/admin/addons/{id}/settings", "entra") {
		t.Error("the entra addon's settings are saved without a recent confirmation")
	}
	if needsConfirm(http.MethodGet, "/admin/addons/{id}/settings", "entra") {
		t.Error("reading the entra addon's settings asks a confirmation")
	}
}

// An Entra ID account has no password Orrby can check: it confirms at the
// provider.
func TestConfirmMethodEntra(t *testing.T) {
	a := directory.Account{Source: directory.SourceLDAP, Kind: directory.KindEntra}
	if got := confirmMethodOf(a, false); got != confirmBySSO {
		t.Errorf("an Entra ID account confirms by %q", got)
	}
	if got := confirmMethodOf(directory.Account{Source: directory.SourceLDAP, Kind: directory.KindLDAP}, false); got != confirmByPassword {
		t.Errorf("an LDAP account confirms by %q", got)
	}
}

func TestConfirmEntraSecret(t *testing.T) {
	e, _, admin := newEntraEnv(t, &fakeDirectory{})
	e.staleBy()
	for _, m := range []string{http.MethodPut, http.MethodDelete} {
		wantConfirmRequired(t, e.do(m, "/api/v1/addons/entra/secret", map[string]any{"secret": "x"}, withCookie(admin)),
			confirmByPassword, false)
	}
	for _, c := range []struct{ method, id, path string }{
		{http.MethodPut, "entra", "/secret"}, {http.MethodDelete, "entra", "/secret"},
	} {
		if !addonNeedsConfirm(c.method, c.id, c.path) {
			t.Errorf("%s %s %s without a confirmation", c.method, c.id, c.path)
		}
	}
}

// An Entra ID administrator confirms at the provider even when the SSO's
// own gate is empty: Entra ID opens it, at the start and at the return
// (owner's decision, 2026-12-15); the confirmed action then goes through.
func TestConfirmEntraNoGate(t *testing.T) {
	f := &fakeDirectory{}
	e, _, _ := newEntraEnv(t, f)
	loc, eva := e.confirmEntra(t, f, func(id *addon.Identity) {})
	if loc != "/admin?confirm=ok" {
		t.Errorf("came back to %q", loc)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sso_refused'`); n != 0 {
		t.Errorf("%d refusals journaled", n)
	}
	if n := e.count(`SELECT count(*) FROM sessions WHERE confirmed_at >= ?`, e.clock.Unix()); n != 1 {
		t.Errorf("%d sessions confirmed", n)
	}
	// The action the confirmation was for: no 403 confirm_required.
	rec := e.do(http.MethodPut, "/api/v1/admin/addons/entra/settings", map[string]any{}, withCookie(eva))
	if rec.Code == http.StatusForbidden {
		t.Errorf("the confirmed action: %d %s", rec.Code, rec.Body.String())
	}
}

// The return of a confirmation with another oid than the account's is
// refused, with one line in the journal.
func TestConfirmEntraOidMismatch(t *testing.T) {
	f := &fakeDirectory{}
	e, _, _ := newEntraEnv(t, f)
	loc, _ := e.confirmEntra(t, f, func(id *addon.Identity) { id.ObjectID = "oid-other" })
	if loc != "/admin?confirm=refused" {
		t.Errorf("came back to %q", loc)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sso_refused'`); n != 1 {
		t.Errorf("%d refusals journaled, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sso_refused'
		AND json_extract(details, '$.reason') = 'entra_oid_mismatch'`); n != 1 {
		t.Error("the refusal is not entra_oid_mismatch")
	}
	if n := e.count(`SELECT count(*) FROM sessions WHERE confirmed_at >= ?`, e.clock.Unix()); n != 0 {
		t.Errorf("%d sessions confirmed", n)
	}
}

// confirmEntra signs eva in (the SSO's gate admitting no one), starts a
// confirmation for /admin and comes back from the provider with eva's
// identity changed by edit: where it lands, and eva's session.
func (e *testEnv) confirmEntra(t *testing.T, f *fakeDirectory, edit func(*addon.Identity)) (string, *http.Cookie) {
	t.Helper()
	rec := e.ssoWith(f, e.evaIdentity(false))
	eva := sessionCookieOf(t, rec)
	e.staleBy()
	wantConfirmRequired(t, e.do(http.MethodPut, "/api/v1/admin/addons/entra/settings", map[string]any{}, withCookie(eva)),
		confirmBySSO, false)
	rec = e.do(http.MethodPost, "/api/v1/auth/confirm/sso", map[string]any{"return": "/admin"}, withCookie(eva))
	wantStatus(t, rec, http.StatusOK)
	var sso *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		if isCookie(ck, ssoCookie) && ck.Value != "" {
			sso = ck
		}
	}
	back := addon.Identity{Issuer: linkIssuer, Subject: "sub-eva", Username: "eva", TenantID: entraTenant,
		ObjectID: "oid-eva", AuthTime: e.clock}
	edit(&back)
	f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
		id := back
		id.Nonce = l.Nonce
		return id, nil
	}
	return e.linkBack(f, sso, withCookie(eva)), eva
}

// An Entra ID account never signs in with a password, and the directory is
// never asked for it, down or not.
func TestLoginEntraNoPassword(t *testing.T) {
	f := &fakeDirectory{verify: dirOK("oid-eva", "eva", true)}
	e, _, _ := newEntraEnv(t, f)
	wantStatus(t, e.login("eva", "Directory-pass1", false), http.StatusUnauthorized)
	// Down, the directory answers 503 to any refused sign-in; eva's
	// attempts are counted as a local account's, never left free as an
	// LDAP account's the directory could not check.
	e.srv.dirDown.Store(true)
	limited := false
	for range 40 {
		if e.login("eva", "Directory-pass1", false).Code == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Error("an Entra ID account's attempts are never limited while the directory is down")
	}
	if n := f.calls.Load(); n != 0 {
		t.Errorf("the directory was asked %d times for an Entra ID account", n)
	}
}

// Link of a local account to an Entra ID row: it becomes the directory's,
// loses every SSO identity, and what it had open is cut.
func TestLinkConflictEntra(t *testing.T) {
	e, _, admin := newEntraEnv(t, &fakeDirectory{})
	e.createUser(admin, "sam", false)
	e.linkIdentity("sam", "sub-sam")
	e.exec(`INSERT INTO directory_conflicts (kind, source, directory_kind, external_id, wanted_name, local_id, found_at)
		SELECT 'user', 'ldap', 'entra', 'oid-sam', 'sam', id, 1 FROM users WHERE username = 'sam'`)
	sam := e.signIn("sam", userPassword)
	rec := e.do(http.MethodGet, "/api/v1/admin/directory/conflicts", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"directoryKind":"entra"`) {
		t.Errorf("list: %s", rec.Body.String())
	}
	id := e.count(`SELECT id FROM directory_conflicts`)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/directory/conflicts/"+dirItoa(id)+"/link", map[string]any{}, withCookie(admin)),
		http.StatusNoContent)
	if e.count(`SELECT count(*) FROM users WHERE username = 'sam' AND source = 'ldap' AND directory_kind = 'entra'
		AND external_id = 'oid-sam'`) != 1 {
		t.Fatal("sam is not the Entra ID account")
	}
	if n := e.identities("sam"); n != 0 {
		t.Errorf("sam keeps %d SSO identities", n)
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(sam)), http.StatusUnauthorized)
}

// A row of a kind of directory that is not the one added is not linked.
func TestLinkConflictDirectoryRemoved(t *testing.T) {
	for _, c := range []struct {
		name, kind string
		entra      bool
	}{{"entra row, LDAP added", "entra", false}, {"ldap row, Entra ID added", "ldap", true}} {
		var e *testEnv
		var admin *http.Cookie
		if c.entra {
			e, _, admin = newEntraEnv(t, &fakeDirectory{})
		} else {
			e, admin = newDirEnv(t, &fakeDirectory{})
		}
		e.createUser(admin, "sam", false)
		e.exec(`INSERT INTO directory_conflicts (kind, source, directory_kind, external_id, wanted_name, local_id, found_at)
			SELECT 'user', 'ldap', ?, 'x-sam', 'sam', id, 1 FROM users WHERE username = 'sam'`, c.kind)
		id := e.count(`SELECT id FROM directory_conflicts`)
		wantError(t, e.do(http.MethodPost, "/api/v1/admin/directory/conflicts/"+dirItoa(id)+"/link", map[string]any{}, withCookie(admin)),
			http.StatusConflict, "conflict_directory_removed")
		if e.count(`SELECT count(*) FROM users WHERE username = 'sam' AND source = 'local'`) != 1 {
			t.Errorf("%s: sam was linked", c.name)
		}
	}
}

// An administrator's account is never linked to a guest's row; another
// account is.
func TestLinkConflictGuestAdmin(t *testing.T) {
	e, _, admin := newEntraEnv(t, &fakeDirectory{})
	e.createUser(admin, "boss", true)
	e.createUser(admin, "sam", false)
	e.exec(`INSERT INTO directory_conflicts (kind, source, directory_kind, external_id, wanted_name, local_id, found_at, guest, origin)
		SELECT 'user', 'ldap', 'entra', 'oid-' || username, username, id, 1, 1, username || '@other.example' FROM users
		WHERE username IN ('boss', 'sam')`)
	boss := e.count(`SELECT id FROM directory_conflicts WHERE wanted_name = 'boss'`)
	sam := e.count(`SELECT id FROM directory_conflicts WHERE wanted_name = 'sam'`)
	rec := e.do(http.MethodGet, "/api/v1/admin/directory/conflicts", nil, withCookie(admin))
	if !strings.Contains(rec.Body.String(), `"guest":true`) || !strings.Contains(rec.Body.String(), `"origin":"boss@other.example"`) {
		t.Errorf("list: %s", rec.Body.String())
	}
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/directory/conflicts/"+dirItoa(boss)+"/link",
		map[string]any{"confirmName": "boss"}, withCookie(admin)), http.StatusConflict, "conflict_guest_admin")
	if e.count(`SELECT count(*) FROM users WHERE username = 'boss' AND source = 'local' AND is_admin = 1`) != 1 {
		t.Error("boss changed")
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/directory/conflicts/"+dirItoa(sam)+"/link", map[string]any{}, withCookie(admin)),
		http.StatusNoContent)
}

// A held Entra ID sync applies only to the tenant set now.
func TestHeldSyncOtherTenant(t *testing.T) {
	e, d, admin := newEntraEnv(t, &fakeDirectory{})
	apply := func() *httptest.ResponseRecorder {
		rec := e.do(http.MethodGet, "/api/v1/admin/directory/sync/held", nil, withCookie(admin))
		wantStatus(t, rec, http.StatusOK)
		if !strings.Contains(rec.Body.String(), `"kind":"entra"`) {
			t.Errorf("held: %s", rec.Body.String())
		}
		held, _ := decodeMap(t, rec.Body)["held"].(map[string]any)
		return e.do(http.MethodPost, "/api/v1/admin/directory/sync/held/apply", map[string]any{"heldAt": held["heldAt"]},
			withCookie(admin))
	}
	at := time.Unix(1_800_000_000, 0)
	e.srv.dirHeld.Set(&directory.HeldSync{At: at, Kind: directory.KindEntra,
		Snapshot: addon.Snapshot{TenantID: "99999999-2222-3333-4444-555555555555"}, Report: addon.SyncReport{HeldFor: []string{addon.HoldFirst}}})
	wantError(t, apply(), http.StatusConflict, "conflict_directory_removed")
	d.tenant = ""
	e.srv.dirHeld.Set(&directory.HeldSync{At: at, Kind: directory.KindEntra,
		Snapshot: addon.Snapshot{TenantID: entraTenant}, Report: addon.SyncReport{HeldFor: []string{addon.HoldFirst}}})
	wantError(t, apply(), http.StatusConflict, "conflict_directory_removed")
	if _, ok := e.srv.dirHeld.Get(); !ok {
		t.Error("the refused sync is no longer held")
	}
}

// entraInError is entraDirectory while the Entra ID addon is added but in
// error: found, nil.
type entraInError struct{ *entraDirectory }

func (d entraInError) EntraLinker() (addon.TenantLinker, bool) { return nil, true }

// Entra ID added but in error still counts as added: "Link" refuses the
// LDAP rows left, and its own rows until it runs again.
func TestLinkConflictEntraInError(t *testing.T) {
	for _, kind := range []string{"ldap", "entra"} {
		e, d, admin := newEntraEnv(t, &fakeDirectory{})
		e.srv.dirAddons = entraInError{d}
		e.createUser(admin, "sam", false)
		e.exec(`INSERT INTO directory_conflicts (kind, source, directory_kind, external_id, wanted_name, local_id, found_at)
			SELECT 'user', 'ldap', ?, 'x-sam', 'sam', id, 1 FROM users WHERE username = 'sam'`, kind)
		id := e.count(`SELECT id FROM directory_conflicts`)
		wantError(t, e.do(http.MethodPost, "/api/v1/admin/directory/conflicts/"+dirItoa(id)+"/link", map[string]any{}, withCookie(admin)),
			http.StatusConflict, "conflict_directory_removed")
		if e.count(`SELECT count(*) FROM users WHERE username = 'sam' AND source = 'local'`) != 1 {
			t.Errorf("%s row: sam was linked", kind)
		}
	}
}

// A held sync of a directory no longer added is not applied, either way:
// an LDAP one once the AD/LDAP directory is removed (Entra ID added in its
// place, or nothing), an Entra ID one once Entra ID is removed.
func TestHeldSyncDirectoryRemoved(t *testing.T) {
	snap := addon.Snapshot{Users: []addon.DirectoryUser{{ExternalID: "x-new", Username: "newbie"}}}
	for _, c := range []struct {
		name string
		kind string
		env  func() (*testEnv, *http.Cookie)
	}{
		{"LDAP held, Entra ID added", directory.KindLDAP, func() (*testEnv, *http.Cookie) {
			e, _, admin := newEntraEnv(t, &fakeDirectory{})
			return e, admin
		}},
		{"LDAP held, no directory", directory.KindLDAP, func() (*testEnv, *http.Cookie) { return newDirEnv(t, &fakeDirectory{}) }},
		{"Entra ID held, LDAP added", directory.KindEntra, func() (*testEnv, *http.Cookie) {
			return newDirEnv(t, &fakeDirectory{verify: dirOK("g-lou", "lou", true)})
		}},
	} {
		e, admin := c.env()
		at := time.Unix(1_800_000_000, 0)
		sn := snap
		if c.kind == directory.KindEntra {
			sn.TenantID = entraTenant
		}
		e.srv.dirHeld.Set(&directory.HeldSync{At: at, Kind: c.kind, Snapshot: sn,
			Report: addon.SyncReport{HeldFor: []string{addon.HoldFirst}}})
		wantError(t, e.do(http.MethodPost, "/api/v1/admin/directory/sync/held/apply",
			map[string]any{"heldAt": at.UTC().Format(time.RFC3339Nano)}, withCookie(admin)),
			http.StatusConflict, "conflict_directory_removed")
		if n := e.count(`SELECT count(*) FROM users WHERE username = 'newbie'`); n != 0 {
			t.Errorf("%s: the held sync was applied", c.name)
		}
		if _, ok := e.srv.dirHeld.Get(); !ok {
			t.Errorf("%s: the refused sync is no longer held", c.name)
		}
	}
}

// The entra addon's four actions reach the journal.
func TestDirectoryAuditEventEntra(t *testing.T) {
	for act, want := range map[addon.DirectoryAction]audit.Action{
		addon.DirectoryEntraTested:         audit.DirectoryEntraTested,
		addon.DirectoryEntraSecretSet:      audit.DirectoryEntraSecretSet,
		addon.DirectoryEntraSecretCleared:  audit.DirectoryEntraSecretCleared,
		addon.DirectoryEntraSecretExpiring: audit.DirectoryEntraSecretExpiring,
	} {
		ev, ok := directoryAuditEvent(addon.DirectoryEvent{Action: act, Target: "contoso", Reason: "expired"})
		if !ok || ev.Action != want {
			t.Errorf("%s: %v %q", act, ok, ev.Action)
			continue
		}
		if act == addon.DirectoryEntraSecretExpiring && (ev.Details["target"] != "contoso" || ev.Details["reason"] != "expired") {
			t.Errorf("%s: details %v", act, ev.Details)
		}
		ev.At = time.Unix(1_800_000_000, 0)
		if err := audit.Check(ev); err != nil {
			t.Errorf("%s: %v", act, err)
		}
	}
}
