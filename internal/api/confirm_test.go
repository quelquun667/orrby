package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/directory"
)

// The confirmed mode of a session (#329; owner's decision, 2026-12-02).

func TestConfirmFresh(t *testing.T) {
	at := time.Unix(1_800_000_000, 0)
	cases := []struct {
		name string
		age  time.Duration
		want bool
	}{
		{"just now", 0, true},
		{"9 min 59 s", 9*time.Minute + 59*time.Second, true},
		{"10 min", 10 * time.Minute, true},
		{"10 min 01 s", 10*time.Minute + time.Second, false},
		{"an hour", time.Hour, false},
		{"30 s ahead (clock set back)", -30 * time.Second, true},
		{"2 min ahead", -2 * time.Minute, false},
	}
	for _, c := range cases {
		if got := confirmFresh(at.Unix(), at.Add(c.age)); got != c.want {
			t.Errorf("%s: confirmFresh = %v, want %v", c.name, got, c.want)
		}
	}
	if confirmFresh(0, at) || confirmFresh(-1, at) {
		t.Error("a session never confirmed is fresh")
	}
}

func TestNeedsConfirm(t *testing.T) {
	cases := []struct {
		method, route, id string
		want              bool
	}{
		{"POST", "/account/tokens", "", true},
		{"GET", "/account/tokens", "", false},
		{"DELETE", "/account/tokens/{id}", "", false},
		{"POST", "/admin/users", "", true},
		{"GET", "/admin/users", "", false},
		{"PATCH", "/admin/users/{id}", "3", true},
		{"DELETE", "/admin/users/{id}", "3", true},
		{"GET", "/admin/users/{id}/access", "3", false},
		{"POST", "/admin/users/{id}/anything-later", "3", true},
		{"POST", "/admin/directory/conflicts/{id}/link", "1", true},
		{"POST", "/admin/directory/conflicts/{id}/rename", "1", true},
		{"POST", "/admin/directory/sync/held/apply", "", true},
		{"GET", "/admin/directory/conflicts", "", false},
		{"PUT", "/admin/addons/{id}/settings", "ldap", true},
		{"PUT", "/admin/addons/{id}/settings", "sso", true},
		{"PUT", "/admin/addons/{id}/settings", "notes", false},
		{"GET", "/admin/addons/{id}/settings", "sso", false},
		{"PUT", "/admin/addons/{id}/access", "notes", false},
		{"PUT", "/admin/addons/{id}/access", "sso", false},
		{"POST", "/admin/storage/vault/reset", "", true},
		{"PUT", "/admin/storage/s3/keys", "", true},
		{"POST", "/admin/backup", "", true},
		{"PUT", "/admin/backup/schedule", "", true},
		{"POST", "/admin/backup/run", "", true},
		{"GET", "/admin/backup", "", false},
		{"GET", "/admin/backup/archives/{name}", "", false},
		{"PATCH", "/admin/settings", "", false},
		{"POST", "/admin/usersx", "", false},
		{"POST", "/auth/confirm", "", false},
		{"POST", "", "", false},
		{"HEAD", "/admin/users", "", false},
		{"OPTIONS", "/admin/users", "", false},
	}
	for _, c := range cases {
		if got := needsConfirm(c.method, c.route, c.id); got != c.want {
			t.Errorf("needsConfirm(%s %s, %q) = %v, want %v", c.method, c.route, c.id, got, c.want)
		}
	}
}

func TestConfirmMethodOf(t *testing.T) {
	cases := []struct {
		name     string
		a        directory.Account
		required bool
		want     string
	}{
		{"local with a password", directory.Account{Source: directory.SourceLocal, HasPassword: true}, false, confirmByPassword},
		{"local, its password off by the SSO option", directory.Account{Source: directory.SourceLocal, HasPassword: true}, true, confirmBySSO},
		{"local without a password", directory.Account{Source: directory.SourceLocal}, false, confirmBySSO},
		{"the directory's", directory.Account{Source: directory.SourceLDAP, Kind: directory.KindLDAP}, false, confirmByPassword},
		{"the directory's, password off", directory.Account{Source: directory.SourceLDAP, Kind: directory.KindLDAP}, true, confirmBySSO},
		{"the SSO's", directory.Account{Source: directory.SourceOIDC}, false, confirmBySSO},
	}
	for _, c := range cases {
		if got := confirmMethodOf(c.a, c.required); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestConfirmBackURL(t *testing.T) {
	cases := map[string]string{
		"/admin/users":          "/admin/users?confirm=ok",
		"/account?tab=tokens#x": "/account?confirm=ok&tab=tokens#x",
		"/account?confirm=old":  "/account?confirm=ok",
	}
	for ret, want := range cases {
		if got := confirmBackURL(ret, "ok"); got != want {
			t.Errorf("confirmBackURL(%q) = %q, want %q", ret, got, want)
		}
	}
	if got := confirmBackURL("//evil.example/x", "ok"); got != "/?confirm=ok" {
		t.Errorf("an unclean path came back as %q", got)
	}
}

// unconfirmedWrites are the writes under /admin, /account and /auth that
// ask no confirmation, each with its reason (the table of the PR). A new
// write there fails TestConfirmCoversTheRouter until it is classed here or
// in needsConfirm.
var unconfirmedWrites = map[string]string{ //nolint:gosec // route names and reasons, not credentials
	"POST /auth/login":                       "a sign-in: it proves the person and confirms the session",
	"POST /auth/logout":                      "ends the session",
	"POST /auth/login/2fa":                   "the code step of a sign-in",
	"POST /auth/confirm":                     "the confirmation itself (password, code)",
	"POST /auth/confirm/sso":                 "the confirmation itself (code, then the provider)",
	"POST /auth/2fa/setup":                   "asks the password itself (reauth)",
	"POST /auth/2fa/enable":                  "follows setup; renews and confirms the session",
	"POST /auth/2fa/recovery-codes":          "asks the password and a code itself",
	"POST /auth/2fa/disable":                 "asks the password and a code itself",
	"POST /account/import":                   "asks it itself for a replace, which its body names (importNeedsConfirm)",
	"POST /account/password":                 "asks the current password itself",
	"POST /account/sso/link":                 "asks the password (and code) itself",
	"POST /account/sso/unlink":               "asks the password (and code) itself",
	"POST /account/export":                   "the export of GET /account/export, sealed with a passphrase: writes nothing",
	"DELETE /account/tokens/{id}":            "a revocation only takes access away",
	"POST /admin/checkup":                    "a check, changes nothing",
	"PATCH /admin/settings":                  "link creation and disk display: no account, role or sign-in",
	"POST /admin/storage/mounts":             "a mounted folder: files, not accounts",
	"PATCH /admin/storage/mounts/{id}":       "a mounted folder: files, not accounts",
	"DELETE /admin/storage/mounts/{id}":      "a mounted folder: files, not accounts",
	"POST /admin/storage/mounts/{id}/rescan": "a scan, changes no account",
	"PUT /admin/addons/{id}/access":          "who can use a component that serves people: no account, role or sign-in, like PUT /nodes/{id}/access",
	"POST /admin/addons/apply":               "adds or removes addons; an erase asks it in the handler (addonChangesErase), the SSO and directory settings that decide who signs in ask it (PUT .../settings)",
	"POST /admin/links/{id}/disable":         "only takes access away",
	"PATCH /admin/quotas":                    "space limits, not accounts",
	"PUT /admin/file-types":                  "file kinds, not accounts",
	"PATCH /admin/password-rules":            "the rule of future passwords; changes no account",
	"POST /admin/groups":                     "groups give folder rights only; an administrator reaches every folder already",
	"PATCH /admin/groups/{id}":               "groups give folder rights only; an administrator reaches every folder already",
	"DELETE /admin/groups/{id}":              "groups give folder rights only",
	"POST /admin/spaces":                     "team spaces: files, not accounts",
	"PATCH /admin/spaces/{id}":               "team spaces: files, not accounts",
	"DELETE /admin/spaces/{id}":              "team spaces: files, not accounts",
	"POST /admin/spaces/{id}/restore":        "team spaces: files, not accounts",
	"DELETE /admin/tokens/{id}":              "a revocation only takes access away",
	"PATCH /admin/audit/settings":            "the journal's retention; a lowering waits audit.RetentionDelay",
	"POST /admin/storage/encryption/check":   "a check of the bucket, changes nothing",
	"POST /admin/storage/encryption/pause":   "a pause of the pass: nothing lost",
	"POST /admin/storage/encryption/resume":  "resumes a pass already decided",
	"POST /admin/storage/encryption/retry":   "tries the same files again",
	"POST /admin/storage/move/check":         "a check of the target, changes nothing",
	"POST /admin/storage/move/pause":         "a pause of the move: nothing lost, Orrby stays on the old storage",
	"POST /admin/storage/move/resume":        "resumes a paused move: Orrby stays on the old storage until the switch",
	"POST /admin/storage/move/retry":         "retries a failed move: Orrby stays on the old storage until the switch",
	"POST /admin/storage/old/remind-later":   "only moves the reminder of the old storage",
}

// TestConfirmCoversTheRouter walks the router: every write under /admin,
// /account and /auth is in needsConfirm or in unconfirmedWrites, every
// route needsConfirm names one by one exists, and the addon settings route
// asks it for ldap and sso.
// movePendingRoutes are the routes of the storage move (1.10.0) that
// confirmedRoutes names before the router has them: the move's core lays
// the confirmation, the API work adds the routes and empties this list (a
// route of it that the router has fails below).
var movePendingRoutes = map[string]bool{}

func TestConfirmCoversTheRouter(t *testing.T) {
	e := newEnv(t)
	routes, ok := e.h.(chi.Routes)
	if !ok {
		t.Fatalf("the handler is a %T, not a chi router", e.h)
	}
	seen := map[string]bool{}
	err := chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		r, ok := strings.CutPrefix(route, "/api/v1")
		if !ok {
			return nil
		}
		key := method + " " + r
		seen[key] = true
		if method == http.MethodGet || method == http.MethodHead {
			return nil
		}
		if r == "/admin/addons/{id}/settings" {
			if !needsConfirm(method, r, "ldap") || !needsConfirm(method, r, "sso") {
				t.Errorf("%s does not ask a confirmation for the directory or the SSO", key)
			}
			return nil
		}
		sensitive := strings.HasPrefix(r, "/admin/") || strings.HasPrefix(r, "/account/") || strings.HasPrefix(r, "/auth/")
		_, classed := unconfirmedWrites[key]
		switch {
		case needsConfirm(method, r, "") && classed:
			t.Errorf("%s is both confirmed and listed as not", key)
		case sensitive && !needsConfirm(method, r, "") && !classed:
			t.Errorf("%s writes under /admin, /account or /auth without a confirmation nor a reason", key)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for key := range confirmedRoutes {
		if !seen[key] && !movePendingRoutes[key] {
			t.Errorf("needsConfirm names %s, which the router does not have", key)
		}
	}
	for key := range movePendingRoutes {
		if seen[key] {
			t.Errorf("the router has %s now: take it out of movePendingRoutes", key)
		}
		if !confirmedRoutes[key] {
			t.Errorf("movePendingRoutes names %s, which confirmedRoutes does not", key)
		}
	}
	for key := range unconfirmedWrites {
		if !seen[key] {
			t.Errorf("unconfirmedWrites names %s, which the router does not have", key)
		}
	}
	for _, key := range []string{"POST /admin/users", "PATCH /admin/users/{id}", "DELETE /admin/users/{id}",
		"POST /admin/directory/conflicts/{id}/link", "POST /admin/directory/sync/held/apply"} {
		if !seen[key] {
			t.Errorf("the router has no %s", key)
		}
	}
}

// staleBy moves the clock past the confirmation window.
func (e *testEnv) staleBy() { e.clock = e.clock.Add(confirmWindow + time.Second) }

func wantConfirmRequired(t *testing.T, rec *httptest.ResponseRecorder, method string, code bool) {
	t.Helper()
	d := wantError(t, rec, http.StatusForbidden, "confirm_required")
	if d.Confirm == nil || d.Confirm.Method != method || d.Confirm.NeedsCode != code {
		t.Errorf("confirm = %+v, want %s (code %v)", d.Confirm, method, code)
	}
}

func (e *testEnv) unconfirmedSessions() int {
	return e.count(`SELECT count(*) FROM sessions WHERE confirmed_at IS NULL`)
}

func TestConfirmByPassword(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	newUser := func(name string) *httptest.ResponseRecorder {
		return e.do(http.MethodPost, "/api/v1/admin/users",
			map[string]any{"username": name, "password": userPassword, "isAdmin": true}, withCookie(admin))
	}
	// The setup's sign-in confirms the session.
	wantStatus(t, newUser("ana"), http.StatusCreated)
	e.staleBy()
	wantConfirmRequired(t, newUser("ghost"), confirmByPassword, false)
	if e.count(`SELECT count(*) FROM users WHERE username = 'ghost'`) != 0 {
		t.Fatal("a refused creation wrote the account")
	}
	// Reads go on.
	wantStatus(t, e.do(http.MethodGet, "/api/v1/admin/users", nil, withCookie(admin)), http.StatusOK)
	me := decodeJSONBody[meJSON](t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(admin)))
	if me.Confirm.Method != confirmByPassword || me.Confirm.NeedsCode || me.Confirm.Until != nil {
		t.Errorf("me.confirm before = %+v", me.Confirm)
	}
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/confirm", map[string]any{"password": "wrong"}, withCookie(admin)),
		http.StatusForbidden, "wrong_password")
	wantConfirmRequired(t, newUser("ghost"), confirmByPassword, false)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/auth/confirm", map[string]any{"password": adminPassword}, withCookie(admin)),
		http.StatusNoContent)
	confirmedAt := e.clock
	wantStatus(t, newUser("ghost"), http.StatusCreated)
	me = decodeJSONBody[meJSON](t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(admin)))
	if want := isoTime(confirmedAt.Add(confirmWindow).Unix()); me.Confirm.Until == nil || *me.Confirm.Until != want {
		t.Errorf("me.confirm.until = %v, want %s", me.Confirm.Until, want)
	}
	// 10 minutes later it still holds; a second more, it no longer does.
	e.clock = confirmedAt.Add(confirmWindow)
	wantStatus(t, e.do(http.MethodPatch, userPath(2), map[string]any{"isAdmin": false}, withCookie(admin)), http.StatusOK)
	e.clock = confirmedAt.Add(confirmWindow + time.Second)
	wantConfirmRequired(t, e.do(http.MethodDelete, userPath(2), nil, withCookie(admin)), confirmByPassword, false)
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/admin/storage/vault/reset", map[string]any{}, withCookie(admin)),
		confirmByPassword, false)
	wantConfirmRequired(t, e.do(http.MethodPut, "/api/v1/admin/addons/sso/settings", map[string]any{}, withCookie(admin)),
		confirmByPassword, false)

	// A session from before the column is not confirmed.
	wantStatus(t, e.do(http.MethodPost, "/api/v1/auth/confirm", map[string]any{"password": adminPassword}, withCookie(admin)),
		http.StatusNoContent)
	e.exec(`UPDATE sessions SET confirmed_at = NULL`)
	wantConfirmRequired(t, newUser("ghost2"), confirmByPassword, false)

	// A person who is not an administrator meets requireAdmin first.
	alex := e.signIn("ana", userPassword)
	e.exec(`UPDATE users SET is_admin = 0 WHERE username = 'ana'`)
	e.staleBy()
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/users", map[string]any{"username": "x"}, withCookie(alex)),
		http.StatusForbidden, "forbidden")
}

func TestConfirmSessionCreationSitesConfirm(t *testing.T) {
	e, admin, id, alex := newTwoFactorEnv(t)
	_ = admin
	// Setup and password sign-in.
	if n := e.unconfirmedSessions(); n != 0 {
		t.Fatalf("%d sessions opened unconfirmed", n)
	}
	// The renewal of two-step sign-in turned on confirms, even late.
	e.staleBy()
	secret, _ := e.enable(alex)
	e.newToken(alex, "read")
	// The code step of a sign-in.
	token := e.challenge()
	rec := e.code(token, codeAt(t, secret, e.clock.Add(30*time.Second)))
	wantStatus(t, rec, http.StatusOK)
	c := sessionCookieOf(t, rec)
	e.newToken(c, "read")
	// A password change renews and confirms.
	e.staleBy()
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/account/tokens", map[string]any{"name": "x", "scope": "read"},
		withCookie(c)), confirmByPassword, true)
	rec = e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": userPassword, "newPassword": "Another-pass-2026"}, withCookie(c))
	wantStatus(t, rec, http.StatusNoContent)
	keepRenewed(t, c, rec)
	e.newToken(c, "read")
	if n := e.unconfirmedSessions(); n != 0 || id == 0 {
		t.Errorf("%d sessions unconfirmed", n)
	}
}

func TestConfirmAsksTheCode(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	secret, recovery := e.enable(alex)
	e.staleBy()
	body := map[string]any{"name": "x", "scope": "read"}
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/account/tokens", body, withCookie(alex)), confirmByPassword, true)
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/confirm", map[string]any{"password": userPassword}, withCookie(alex)),
		http.StatusForbidden, "invalid_code")
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/account/tokens", body, withCookie(alex)), confirmByPassword, true)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/auth/confirm",
		map[string]any{"password": userPassword, "code": codeAt(t, secret, e.clock.Add(30*time.Second))}, withCookie(alex)),
		http.StatusNoContent)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/tokens", body, withCookie(alex)), http.StatusCreated)
	_ = recovery
}

func TestConfirmRefusesAToken(t *testing.T) {
	e, _, alex, _ := alexEnv(t)
	tok := e.newToken(alex, "read_write")
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/tokens", map[string]any{"name": "x", "scope": "read"},
		bearer(tok.Secret)), http.StatusForbidden)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/auth/confirm", map[string]any{"password": userPassword},
		bearer(tok.Secret)), http.StatusForbidden)
	// The guard's own lock, should a token ever reach a confirmed route.
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			sess := &session{apiToken: true, confirmedAt: e.clock.Unix()}
			next.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), sessionKey{}, sess)))
		})
	})
	var routes chi.Router = r
	e.srv.confirmRoutes.Store(&routes)
	r.Use(e.srv.requireRecentConfirm)
	r.Post("/account/tokens", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) })
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/account/tokens", nil))
	wantError(t, rec, http.StatusForbidden, "confirm_required")
}

func TestConfirmDirectoryAccount(t *testing.T) {
	e, _, _ := newLinkEnv(t)
	lou := e.signIn("lou", "Directory-pass1")
	e.staleBy()
	body := map[string]any{"name": "x", "scope": "read"}
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/account/tokens", body, withCookie(lou)), confirmByPassword, false)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/auth/confirm", map[string]any{"password": "Directory-pass1"}, withCookie(lou)),
		http.StatusNoContent)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/tokens", body, withCookie(lou)), http.StatusCreated)
}

func TestConfirmThroughSSO(t *testing.T) {
	e, f, _ := newLinkEnv(t)
	vouch := func(subject string) {
		f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
			// The callback ends with the address of its start: the
			// provider asks for the same one, and the real addon refuses
			// an empty one (#95's review).
			if l.RedirectURL == "" || l.RedirectURL != f.started.RedirectURL {
				t.Errorf("finished with the callback %q, started with %q", l.RedirectURL, f.started.RedirectURL)
			}
			// The provider says it signed the person in just now: since
			// #329's review, an SSO sign-in without it opens unconfirmed
			// (TestSilentSSOSignInDoesNotConfirm).
			return addon.Identity{Issuer: linkIssuer, Subject: subject, Nonce: l.Nonce, Allowed: true, Username: "nina",
				AuthTime: e.clock}, nil
		}
	}
	vouch("sub-nina")
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil)
	rec = e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {"c"}, "state": {f.started.State}}.Encode(),
		nil, withCookie(rec.Result().Cookies()[0]))
	nina := sessionCookieOf(t, rec)
	if n := e.unconfirmedSessions(); n != 0 {
		t.Fatalf("the SSO sign-in opened %d unconfirmed sessions", n)
	}
	body := map[string]any{"name": "x", "scope": "read"}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/tokens", body, withCookie(nina)), http.StatusCreated)
	e.staleBy()
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/account/tokens", body, withCookie(nina)), confirmBySSO, false)
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/confirm", map[string]any{"password": "anything"}, withCookie(nina)),
		http.StatusForbidden, "confirm_by_sso")
	for _, ret := range []string{"", "https://evil.example/", "//evil.example", "/\\evil.example", "/%2F%2Fevil.example"} {
		wantError(t, e.do(http.MethodPost, "/api/v1/auth/confirm/sso", map[string]any{"return": ret}, withCookie(nina)),
			http.StatusUnprocessableEntity, "validation")
	}
	start := func() *http.Cookie {
		t.Helper()
		rec := e.do(http.MethodPost, "/api/v1/auth/confirm/sso", map[string]any{"return": "/account?tab=tokens"}, withCookie(nina))
		wantStatus(t, rec, http.StatusOK)
		if !f.started.ForceLogin {
			t.Error("the provider is not asked for a new sign-in")
		}
		for _, ck := range rec.Result().Cookies() {
			if isCookie(ck, ssoCookie) && ck.Value != "" {
				return ck
			}
		}
		t.Fatal("no confirmation in flight")
		return nil
	}
	back := func(sso *http.Cookie) string {
		t.Helper()
		return e.linkBack(f, sso, withCookie(nina))
	}
	// Another account's identity, or one linked to nobody: refused.
	e.linkIdentity("alex", "sub-alex")
	vouch("sub-alex")
	if loc := back(start()); loc != "/account?confirm=identity&tab=tokens" {
		t.Errorf("another account's identity came back to %q", loc)
	}
	vouch("sub-unknown")
	if loc := back(start()); loc != "/account?confirm=identity&tab=tokens" {
		t.Errorf("an unlinked identity came back to %q", loc)
	}
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/account/tokens", body, withCookie(nina)), confirmBySSO, false)
	if e.ssoRefusals("confirm_identity") != 2 {
		t.Error("the refusals are not journaled")
	}
	// Another session of the same account: refused.
	vouch("sub-nina")
	sso := start()
	if loc := e.linkBack(f, sso, withCookie(e.signIn("admin", adminPassword))); loc != "/account?confirm=session&tab=tokens" {
		t.Errorf("another session came back to %q", loc)
	}
	if loc := back(start()); loc != "/account?confirm=ok&tab=tokens" {
		t.Fatalf("the confirmation came back to %q", loc)
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/tokens", body, withCookie(nina)), http.StatusCreated)
	// A password account confirms with its password.
	alex := e.signIn("alex", userPassword)
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/confirm/sso", map[string]any{"return": "/"}, withCookie(alex)),
		http.StatusForbidden, "confirm_by_password")
}
