package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

func dirDown() func(addon.VerifyRequest) (addon.VerifyResult, error) {
	return func(addon.VerifyRequest) (addon.VerifyResult, error) {
		return addon.VerifyResult{}, addon.ErrDirectoryUnavailable
	}
}

func wantUnavailable(t *testing.T, what string, rec *httptest.ResponseRecorder, body string) {
	t.Helper()
	if code := rec.Code; code != http.StatusServiceUnavailable || !strings.Contains(body, "directory_unavailable") {
		t.Errorf("%s: %d %s, want 503 directory_unavailable", what, code, body)
	}
}

// While the directory is down, a local name and an unknown one get the same
// 503; only a directory account's is free (owner's decision, 2026-11-26).
func TestDirectoryDownHidesLocalNames(t *testing.T) {
	e, _ := newDirEnv(t, &fakeDirectory{verify: dirDown()})
	rec := e.login("nobody", "Wrong-pass1", false)
	wantUnavailable(t, "an unknown name", rec, rec.Body.String())
	unknown := rec.Body.String()
	rec = e.login("admin", "Wrong-pass1", false)
	wantUnavailable(t, "a local account's wrong password", rec, rec.Body.String())
	if rec.Body.String() != unknown {
		t.Errorf("a local name answers %q, an unknown one %q", rec.Body.String(), unknown)
	}
	rec = e.login("kim", "Wrong-pass1", false)
	wantUnavailable(t, "an SSO account", rec, rec.Body.String())
	// The right password of a local account goes on.
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
	// Each of those was counted: an unknown name and a local failure are
	// written to the journal like any failed sign-in.
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'auth.login_failed'`); n != 3 {
		t.Errorf("%d failed sign-ins in the journal, want 3", n)
	}
}

// 200 unknown names from one address while the directory is down: counted,
// so the limiter answers 429 long before.
func TestDirectoryDownUnknownNamesAreLimited(t *testing.T) {
	e, _ := newDirEnv(t, &fakeDirectory{verify: dirDown()})
	limited := 0
	for i := range 200 {
		if e.login("probe"+dirItoa(i), "Wrong-pass1", false).Code == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited == 0 {
		t.Error("200 unknown names while the directory is down: never limited")
	}
}

// Every path hashes once, a known name or not, the directory up or down.
func TestDirectorySignInHashesOnEveryPath(t *testing.T) {
	f := &fakeDirectory{verify: func(addon.VerifyRequest) (addon.VerifyResult, error) {
		return addon.VerifyResult{Status: addon.VerifyWrong}, nil
	}}
	e, _ := newDirEnv(t, f)
	hashes := e.countHashes()
	for _, c := range []struct {
		name string
		down bool
	}{{"nobody", false}, {"admin", false}, {"lou", false}, {"kim", false},
		{"nobody2", true}, {"admin", true}, {"lou", true}} {
		if c.down {
			f.verify = dirDown()
		}
		before := *hashes
		e.login(c.name, "Wrong-pass1", false)
		if got := *hashes - before; got != 1 {
			t.Errorf("%s (directory down: %v): %d hashes, want 1", c.name, c.down, got)
		}
	}
}

// "ok" is checked again by the core: each missing or false part refuses.
func TestDirectorySignInRefusesAnIncompleteOK(t *testing.T) {
	good := func() addon.VerifyResult {
		return addon.VerifyResult{Status: addon.VerifyOK, Active: true, Member: true,
			User: &addon.DirectoryUser{ExternalID: "g-lou", Username: "lou"}}
	}
	for _, c := range []struct {
		name string
		edit func(*addon.VerifyResult)
	}{
		{"no user", func(r *addon.VerifyResult) { r.User = nil }},
		{"no external id", func(r *addon.VerifyResult) { r.User.ExternalID = "" }},
		{"not active", func(r *addon.VerifyResult) { r.Active = false }},
		{"not a member", func(r *addon.VerifyResult) { r.Member = false }},
		{"disabled in the directory", func(r *addon.VerifyResult) { r.User.Disabled = true }},
		{"another person", func(r *addon.VerifyResult) { r.User.ExternalID = "g-other" }},
	} {
		f := &fakeDirectory{verify: func(addon.VerifyRequest) (addon.VerifyResult, error) {
			r := good()
			c.edit(&r)
			return r, nil
		}}
		e, _ := newDirEnv(t, f)
		wantStatus(t, e.login("lou", "Directory-pass1", false), http.StatusUnauthorized)
	}
	f := &fakeDirectory{verify: func(addon.VerifyRequest) (addon.VerifyResult, error) { return good(), nil }}
	e, _ := newDirEnv(t, f)
	wantStatus(t, e.login("lou", "Directory-pass1", false), http.StatusOK)
	e.exec(`UPDATE users SET disabled = 1 WHERE username = 'lou'`)
	wantStatus(t, e.login("lou", "Directory-pass1", false), http.StatusUnauthorized)
}

// A held sync is kept by the core and applied only by an administrator's
// route, which names the one it saw; both are written to the journal.
func TestDirectoryHeldSyncAppliedByTheCore(t *testing.T) {
	e, admin := newDirEnv(t, &fakeDirectory{verify: dirOK("g-lou", "lou", true)})
	rep, err := e.srv.DirectoryLayer().ApplySync(t.Context(), addon.Snapshot{})
	if err != nil || !rep.Held || len(rep.HeldFor) == 0 || rep.HeldFor[0] != addon.HoldEmpty {
		t.Fatalf("empty snapshot: %+v, %v", rep, err)
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sync_held'`) != 1 {
		t.Error("the held sync is not in the journal")
	}
	type heldJSON struct {
		Held *struct {
			HeldAt string         `json:"heldAt"`
			Report syncReportJSON `json:"report"`
		} `json:"held"`
	}
	rec := e.do(http.MethodGet, "/api/v1/admin/directory/sync/held", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	got := decodeJSONBody[heldJSON](t, rec)
	if got.Held == nil || got.Held.HeldAt == "" || !got.Held.Report.Held || got.Held.Report.WouldDisable != 1 {
		t.Fatalf("held: %+v", got.Held)
	}
	apply := "/api/v1/admin/directory/sync/held/apply"
	wantStatus(t, e.do(http.MethodPost, apply, map[string]any{"heldAt": "2026-01-01T00:00:00Z"}, withCookie(admin)), http.StatusConflict)
	if e.count(`SELECT count(*) FROM users WHERE username = 'lou' AND disabled = 1`) != 0 {
		t.Fatal("a stale apply disabled lou")
	}
	rec = e.do(http.MethodPost, apply, map[string]any{"heldAt": got.Held.HeldAt}, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if e.count(`SELECT count(*) FROM users WHERE username = 'lou' AND disabled = 1 AND disabled_by = 'directory'`) != 1 {
		t.Error("applied anyway: lou is not disabled")
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sync_forced' AND actor_name = 'admin'`) != 1 {
		t.Error("applied anyway: not in the journal under the administrator")
	}
	wantStatus(t, e.do(http.MethodPost, apply, map[string]any{"heldAt": got.Held.HeldAt}, withCookie(admin)), http.StatusNotFound)
	// A sync that applies forgets a held one.
	if _, err := e.srv.DirectoryLayer().ApplySync(t.Context(), addon.Snapshot{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.srv.DirectoryLayer().ApplySync(t.Context(), addon.Snapshot{Users: []addon.DirectoryUser{
		{ExternalID: "g-lou", Username: "lou"}}}); err != nil {
		t.Fatal(err)
	}
	rec = e.do(http.MethodGet, "/api/v1/admin/directory/sync/held", nil, withCookie(admin))
	if !strings.Contains(rec.Body.String(), `"held":null`) {
		t.Errorf("after a sync that applied: %s", rec.Body.String())
	}
}

// The identity must come back from exactly the issuer of the settings.
func TestSSOIssuerIsCheckedByTheCore(t *testing.T) {
	for _, c := range []struct {
		issuer string
		ok     bool
	}{
		{"https://idp.example", true},
		{"https://idp.example/", false},
		{"https://idp.example.evil", false},
		{"https://IDP.example", false},
		{"", false},
	} {
		f := &fakeDirectory{}
		f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
			return addon.Identity{Issuer: c.issuer, Subject: "sub-1", Nonce: l.Nonce, Username: "noa", Allowed: true}, nil
		}
		e, _ := newDirEnv(t, f)
		e.useBaseURL("https://orrby.example")
		ck := ssoStartFor(t, e, "/")
		rec := e.do(http.MethodGet, "/api/v1/auth/sso/callback?code=c&state="+url.QueryEscape(f.started.State), nil, withCookie(ck))
		failed := rec.Header().Get("Location") == "/login?sso=failed"
		if failed == c.ok {
			t.Errorf("issuer %q: sent to %q", c.issuer, rec.Header().Get("Location"))
		}
	}
}

// "Link" checks again that the local account still holds the conflict's
// name (F2), and cuts what it had open (F3).
func TestDirectoryLinkChecksTheNameAndCutsSessions(t *testing.T) {
	e, admin := newDirEnv(t, &fakeDirectory{verify: dirOK("g-lou", "lou", true)})
	e.createUser(admin, "sam", false)
	e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at)
		SELECT 'user', 'ldap', 'g-sam', 'sam', id, 1 FROM users WHERE username = 'sam'`)
	id := e.count(`SELECT id FROM directory_conflicts`)
	link := "/api/v1/admin/directory/conflicts/" + dirItoa(id) + "/link"
	e.exec(`UPDATE users SET username = 'compta' WHERE username = 'sam'`)
	wantStatus(t, e.do(http.MethodPost, link, map[string]any{}, withCookie(admin)), http.StatusConflict)
	if e.count(`SELECT count(*) FROM users WHERE external_id = 'g-sam'`) != 0 {
		t.Fatal("an account renamed since was linked")
	}
	e.exec(`UPDATE users SET username = 'sam' WHERE username = 'compta'`)
	samCookie := sessionCookieOf(t, e.login("sam", userPassword, false))
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(samCookie)), http.StatusOK)
	wantStatus(t, e.do(http.MethodPost, link, map[string]any{}, withCookie(admin)), http.StatusNoContent)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(samCookie)), http.StatusUnauthorized)
	if e.count(`SELECT count(*) FROM known_logins WHERE user_id = (SELECT id FROM users WHERE username = 'sam')`) != 0 {
		t.Error("the linked account keeps its known places")
	}
}

// An administrator who disables an account the directory disabled takes it
// over: the directory never enables it again (F4).
func TestAdminDisableTakesOverTheDirectory(t *testing.T) {
	e, admin := newDirEnv(t, &fakeDirectory{verify: dirOK("g-lou", "lou", true)})
	e.exec(`UPDATE users SET disabled = 1, disabled_by = 'directory' WHERE username = 'lou'`)
	id := e.count(`SELECT id FROM users WHERE username = 'lou'`)
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/users/"+dirItoa(id), map[string]any{"disabled": true}, withCookie(admin)), http.StatusOK)
	if _, err := e.srv.DirectoryLayer().ApplySync(t.Context(), addon.Snapshot{Users: []addon.DirectoryUser{
		{ExternalID: "g-lou", Username: "lou"}}}); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM users WHERE username = 'lou' AND disabled = 1 AND disabled_by = 'admin'`) != 1 {
		t.Error("the directory enabled again an account an administrator disabled")
	}
}

// Renaming and ignoring a conflict are written to the journal (F7).
func TestDirectoryConflictRenameAndIgnoreAreJournaled(t *testing.T) {
	e, admin := newDirEnv(t, &fakeDirectory{verify: dirOK("g-lou", "lou", true)})
	e.createUser(admin, "sam", false)
	e.createUser(admin, "max", false)
	e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at)
		SELECT 'user', 'ldap', 'g-' || username, username, id, 1 FROM users WHERE username IN ('sam', 'max')`)
	samC := e.count(`SELECT id FROM directory_conflicts WHERE wanted_name = 'sam'`)
	maxC := e.count(`SELECT id FROM directory_conflicts WHERE wanted_name = 'max'`)
	base := "/api/v1/admin/directory/conflicts/"
	wantStatus(t, e.do(http.MethodPost, base+dirItoa(samC)+"/rename", map[string]any{"name": "sam2"}, withCookie(admin)), http.StatusNoContent)
	wantStatus(t, e.do(http.MethodPost, base+dirItoa(maxC)+"/ignore", nil, withCookie(admin)), http.StatusNoContent)
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'user.update' AND target_label = 'sam2'
		AND json_extract(details, '$.old_name') = 'sam'`) != 1 {
		t.Error("the rename is not in the journal")
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.conflict_ignored' AND actor_name = 'admin'
		AND json_extract(details, '$.name') = 'max'`) != 1 {
		t.Error("the ignore is not in the journal")
	}
}

// recordingDirectory is a directory addon with a history of syncs
// (addon.SyncRecorder), as ldap is.
type recordingDirectory struct {
	*fakeDirectory
	at   []time.Time
	reps []addon.SyncReport
}

func (d *recordingDirectory) EntraLinker() (addon.TenantLinker, bool)          { return nil, false }
func (d *recordingDirectory) PasswordVerifier() (addon.PasswordVerifier, bool) { return d, true }

func (d *recordingDirectory) RecordAppliedSync(at time.Time, rep addon.SyncReport) {
	d.at, d.reps = append(d.at, at), append(d.reps, rep)
}

// The sync an administrator applies anyway reaches the history of the addon
// that keeps one, once, with the report of what it applied; a stale or
// repeated apply reaches it not at all. An addon without a history is fine.
func TestHeldSyncAppliedAnywayIsRecordedByTheAddon(t *testing.T) {
	d := &recordingDirectory{fakeDirectory: &fakeDirectory{verify: dirOK("g-lou", "lou", true)}}
	e, admin := newDirEnv(t, d.fakeDirectory)
	e.srv.dirAddons = d
	if _, err := e.srv.DirectoryLayer().ApplySync(t.Context(), addon.Snapshot{}); err != nil {
		t.Fatal(err)
	}
	apply := "/api/v1/admin/directory/sync/held/apply"
	wantStatus(t, e.do(http.MethodPost, apply, map[string]any{"heldAt": "2026-01-01T00:00:00Z"}, withCookie(admin)), http.StatusConflict)
	if len(d.reps) != 0 {
		t.Fatalf("a stale apply was recorded: %+v", d.reps)
	}
	rec := e.do(http.MethodGet, "/api/v1/admin/directory/sync/held", nil, withCookie(admin))
	heldAt := decodeJSONBody[struct {
		Held struct {
			HeldAt string `json:"heldAt"`
		} `json:"held"`
	}](t, rec).Held.HeldAt
	wantStatus(t, e.do(http.MethodPost, apply, map[string]any{"heldAt": heldAt}, withCookie(admin)), http.StatusOK)
	if len(d.reps) != 1 || d.reps[0].Held || d.reps[0].Disabled != 1 || !d.at[0].Equal(e.clock) {
		t.Fatalf("recorded %+v at %v, want the applied sync (1 disabled) at %v", d.reps, d.at, e.clock)
	}
	wantStatus(t, e.do(http.MethodPost, apply, map[string]any{"heldAt": heldAt}, withCookie(admin)), http.StatusNotFound)
	if len(d.reps) != 1 {
		t.Errorf("a repeated apply was recorded: %d", len(d.reps))
	}
	// An addon that keeps no history (the fake alone) applies as before.
	e2, admin2 := newDirEnv(t, &fakeDirectory{verify: dirOK("g-lou", "lou", true)})
	if _, err := e2.srv.DirectoryLayer().ApplySync(t.Context(), addon.Snapshot{}); err != nil {
		t.Fatal(err)
	}
	rec = e2.do(http.MethodGet, "/api/v1/admin/directory/sync/held", nil, withCookie(admin2))
	at := decodeJSONBody[struct {
		Held struct {
			HeldAt string `json:"heldAt"`
		} `json:"held"`
	}](t, rec).Held.HeldAt
	wantStatus(t, e2.do(http.MethodPost, apply, map[string]any{"heldAt": at}, withCookie(admin2)), http.StatusOK)
}
