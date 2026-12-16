package api

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Personal API tokens (#276): the routes, and the order of the checks of a
// request that carries one (types.ts, "Teams: personal API tokens").

type createdToken struct {
	Token  apiTokenJSON `json:"token"`
	Secret string       `json:"secret"`
}

func bearer(secret string) reqOpt { return withHeader("Authorization", "Bearer "+secret) }

func tokenPath(id int64) string { return "/api/v1/account/tokens/" + strconv.FormatInt(id, 10) }

// newToken creates a token for the cookie's person and returns it.
func (e *testEnv) newToken(c *http.Cookie, scope string) createdToken {
	e.t.Helper()
	rec := e.do(http.MethodPost, "/api/v1/account/tokens", map[string]any{"name": "sync", "scope": scope}, withCookie(c))
	wantStatus(e.t, rec, http.StatusCreated)
	var got createdToken
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		e.t.Fatal(err)
	}
	return got
}

// alexEnv is an installation with the administrator "admin" and the person
// "alex", both signed in.
func alexEnv(t *testing.T) (e *testEnv, admin, alex *http.Cookie, alexID int64) {
	t.Helper()
	e = newEnv(t)
	admin = e.setupAdmin()
	alexID = e.createUser(admin, "alex", false)
	rec := e.login("alex", userPassword, false)
	wantStatus(t, rec, http.StatusOK)
	return e, admin, sessionCookieOf(t, rec), alexID
}

var tokenFormat = regexp.MustCompile(`^orrby_[A-Za-z0-9_-]{43}$`)

func TestTokenCreateShownOnceListRevoke(t *testing.T) {
	e, _, alex, _ := alexEnv(t)
	got := e.newToken(alex, "read")
	if !tokenFormat.MatchString(got.Secret) {
		t.Fatalf("secret = %q, want orrby_ and 43 base64url characters", got.Secret)
	}
	if got.Token.State != "active" || got.Token.Scope != "read" || got.Token.Name != "sync" || got.Token.LastUsedAt != nil {
		t.Errorf("token = %+v", got.Token)
	}
	created, _ := time.Parse(time.RFC3339, got.Token.CreatedAt)
	expires, _ := time.Parse(time.RFC3339, got.Token.ExpiresAt)
	if d := expires.Sub(created); d != 90*24*time.Hour {
		t.Errorf("expiry after %v, want 90 days by default", d)
	}
	// Only the SHA-256 is kept.
	sum := sha256.Sum256([]byte(got.Secret))
	if n := e.count("SELECT count(*) FROM api_tokens WHERE token_hash = ?", sum[:]); n != 1 {
		t.Errorf("%d rows with the token's SHA-256, want 1", n)
	}
	if n := e.count("SELECT count(*) FROM api_tokens WHERE CAST(token_hash AS TEXT) LIKE '%' || ? || '%'", got.Secret[6:]); n != 0 {
		t.Error("the token itself is in the database")
	}
	// Listed, never with its secret again.
	rec := e.do(http.MethodGet, "/api/v1/account/tokens", nil, withCookie(alex))
	wantStatus(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), got.Secret) || !strings.Contains(rec.Body.String(), `"state":"active"`) {
		t.Errorf("list = %s", rec.Body.String())
	}
	// Revoke: 204, again 204, and it no longer opens anything.
	wantStatus(t, e.do(http.MethodDelete, tokenPath(got.Token.ID), nil, withCookie(alex)), http.StatusNoContent)
	wantStatus(t, e.do(http.MethodDelete, tokenPath(got.Token.ID), nil, withCookie(alex)), http.StatusNoContent)
	rec = e.do(http.MethodGet, "/api/v1/account/tokens", nil, withCookie(alex))
	if !strings.Contains(rec.Body.String(), `"state":"revoked"`) {
		t.Errorf("list after revoking = %s", rec.Body.String())
	}
	wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(got.Secret)), http.StatusUnauthorized, "unauthenticated")
}

func TestTokenRevokeOtherPersonsIs404(t *testing.T) {
	e, admin, alex, _ := alexEnv(t)
	tok := e.newToken(admin, "read")
	wantError(t, e.do(http.MethodDelete, tokenPath(tok.Token.ID), nil, withCookie(alex)), http.StatusNotFound, "not_found")
	wantError(t, e.do(http.MethodDelete, tokenPath(999), nil, withCookie(alex)), http.StatusNotFound, "not_found")
	wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(tok.Secret)), http.StatusOK)
}

func TestTokenFieldRules(t *testing.T) {
	e, _, alex, _ := alexEnv(t)
	cases := []struct {
		body  map[string]any
		field string
		code  string
	}{
		{map[string]any{"name": "  ", "scope": "read"}, "name", "required"},
		{map[string]any{"name": strings.Repeat("é", 81), "scope": "read"}, "name", "too_long"},
		{map[string]any{"name": "a\x07b", "scope": "read"}, "name", "invalid"},
		{map[string]any{"name": "a", "scope": "write"}, "scope", "invalid"},
		{map[string]any{"name": "a", "scope": "read", "expiresInDays": 0}, "expiresInDays", "invalid"},
		{map[string]any{"name": "a", "scope": "read", "expiresInDays": 367}, "expiresInDays", "too_long"},
	}
	for _, c := range cases {
		got := wantError(t, e.do(http.MethodPost, "/api/v1/account/tokens", c.body, withCookie(alex)),
			http.StatusUnprocessableEntity, "validation")
		if got.Fields[c.field] != c.code {
			t.Errorf("%v: fields = %v, want %s %s", c.body, got.Fields, c.field, c.code)
		}
	}
	if n := e.count("SELECT count(*) FROM api_tokens"); n != 0 {
		t.Errorf("%d tokens after refused requests", n)
	}
	rec := e.do(http.MethodPost, "/api/v1/account/tokens",
		map[string]any{"name": strings.Repeat("é", 80), "scope": "read_write", "expiresInDays": 366}, withCookie(alex))
	wantStatus(t, rec, http.StatusCreated)
}

func TestTokenAtMost50Active(t *testing.T) {
	e, _, alex, _ := alexEnv(t)
	var first createdToken
	for i := range apiTokenMaxActive {
		tok := e.newToken(alex, "read")
		if i == 0 {
			first = tok
		}
	}
	wantError(t, e.do(http.MethodPost, "/api/v1/account/tokens", map[string]any{"name": "one more", "scope": "read"},
		withCookie(alex)), http.StatusConflict, "tokens_too_many")
	wantStatus(t, e.do(http.MethodDelete, tokenPath(first.Token.ID), nil, withCookie(alex)), http.StatusNoContent)
	e.newToken(alex, "read")
}

// Check 1: a session cookie and an Authorization header together are
// refused before anything else, even with a revoked token: a request never
// falls back on the cookie.
func TestTokenWithCookieIs400(t *testing.T) {
	e, _, alex, _ := alexEnv(t)
	tok := e.newToken(alex, "read_write")
	for _, auth := range []string{"Bearer " + tok.Secret, "Basic YWxleDp4", "Bearer nonsense"} {
		wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, withCookie(alex), withHeader("Authorization", auth)),
			http.StatusBadRequest, "bad_request")
	}
	wantStatus(t, e.do(http.MethodDelete, tokenPath(tok.Token.ID), nil, withCookie(alex)), http.StatusNoContent)
	wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, withCookie(alex), bearer(tok.Secret)),
		http.StatusBadRequest, "bad_request")
}

// Check 2: a bearer token skips the same-origin check, and only it.
func TestTokenBearerSkipsOriginCheckOnly(t *testing.T) {
	e, _, alex, _ := alexEnv(t)
	tok := e.newToken(alex, "read_write")
	foreign := withHeader("Origin", "https://elsewhere.example")
	// Past checkOrigin: the route's own answer (no such task).
	wantError(t, e.do(http.MethodPost, "/api/v1/tasks/999/cancel", nil, bearer(tok.Secret), foreign),
		http.StatusNotFound, "not_found")
	// A cookie session from elsewhere is still refused.
	wantError(t, e.do(http.MethodPost, "/api/v1/tasks/999/cancel", nil, withCookie(alex), foreign),
		http.StatusForbidden, "forbidden")
	// Basic, or a bearer that is not a token: 401, whatever the origin.
	for _, auth := range []string{"Basic YWxleDp1c2VyLXBhc3N3b3JkLTE=", "Bearer abc", "Token " + tok.Secret, ""} {
		opt := withHeader("Authorization", auth)
		if auth == "" {
			opt = func(r *http.Request) { r.Header["Authorization"] = []string{""} }
		}
		wantError(t, e.do(http.MethodPost, "/api/v1/tasks/999/cancel", nil, opt, foreign),
			http.StatusUnauthorized, "unauthenticated")
		wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, opt), http.StatusUnauthorized, "unauthenticated")
	}
}

// Check 3: an unknown, expired or revoked token, or one of a disabled
// account, is 401 and never anyone's session.
func TestTokenUnknownExpiredRevokedDisabledIs401(t *testing.T) {
	e, admin, alex, alexID := alexEnv(t)
	short := e.do(http.MethodPost, "/api/v1/account/tokens",
		map[string]any{"name": "short", "scope": "read", "expiresInDays": 1}, withCookie(alex))
	wantStatus(t, short, http.StatusCreated)
	var expiring createdToken
	_ = json.Unmarshal(short.Body.Bytes(), &expiring)
	other := e.newToken(alex, "read")

	wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(expiring.Secret)), http.StatusOK)
	unknown := "orrby_" + strings.Repeat("A", 43)
	wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(unknown)), http.StatusUnauthorized, "unauthenticated")
	wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(expiring.Secret[:20])), http.StatusUnauthorized, "unauthenticated")

	e.clock = e.clock.Add(24 * time.Hour)
	wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(expiring.Secret)), http.StatusUnauthorized, "unauthenticated")
	wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(other.Secret)), http.StatusOK)

	// A disabled account: the token stops working (and is revoked).
	e.exec("UPDATE users SET disabled = 1 WHERE id = ?", alexID)
	wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(other.Secret)), http.StatusUnauthorized, "unauthenticated")
	// The account enabled again by hand (no revocation, unlike PATCH
	// disabled): the token works again, so the check is the account's.
	e.exec("UPDATE users SET disabled = 0 WHERE id = ?", alexID)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(other.Secret)), http.StatusOK)
	_ = admin
}

func TestTokenFailuresAreRateLimitedPerAddress(t *testing.T) {
	e, _, alex, _ := alexEnv(t)
	tok := e.newToken(alex, "read")
	wrong := bearer("orrby_" + strings.Repeat("B", 43))
	from := withRemote("192.0.2.7:1234")
	for range apiTokenFailMaxPerIP {
		wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, wrong, from), http.StatusUnauthorized, "unauthenticated")
	}
	rec := e.do(http.MethodGet, "/api/v1/recent", nil, wrong, from)
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	// Another address is not blocked; good tokens give their slot back.
	for range apiTokenFailMaxPerIP + 5 {
		wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(tok.Secret), withRemote("192.0.2.8:1234")), http.StatusOK)
	}
}

// Check 4: the routes a token never reaches, an administrator's token
// included, whatever the spelling of the path.
func TestTokenRefusedRoutes(t *testing.T) {
	e, admin, _, _ := alexEnv(t)
	tok := e.newToken(admin, "read_write")
	cases := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/users"},
		{http.MethodGet, "/api/v1/admin/tokens"},
		{http.MethodGet, "/api/v1/account/tokens"},
		{http.MethodPost, "/api/v1/account/tokens"},
		{http.MethodGet, "/api/v1/auth/me"},
		{http.MethodPost, "/api/v1/auth/logout"},
		{http.MethodGet, "/api/v1/setup/status"},
		{http.MethodPost, "/api/v1/links"},
		{http.MethodPatch, "/api/v1/links/12"},
		{http.MethodPut, "/api/v1/nodes/abc/access"},
		{http.MethodGet, "/api/v1/principals?q=al"},
		{http.MethodGet, "/api/v1//admin/users"},
		{http.MethodGet, "/api/v1/./admin/users"},
		{http.MethodGet, "/api/v1/%61dmin/users"},
		{http.MethodGet, "/api/v1/ADMIN/users"},
		// 1.9.0: the export of one calendar or list, and its share.
		{http.MethodGet, "/api/v1/addons/calendar/calendars/123/export"},
		{http.MethodGet, "/api/v1/addons/reminders/lists/88/export"},
		{http.MethodGet, "/api/v1/addons/calendar/calendars/123/shares"},
		{http.MethodPut, "/api/v1/addons/calendar/calendars/123/shares"},
		{http.MethodGet, "/api/v1/addons/calendar/calendars/123/shares/preview?user=3"},
		{http.MethodGet, "/api/v1/addons/reminders/lists/88/shares"},
		{http.MethodPut, "/api/v1/addons/reminders/lists/88/shares"},
		{http.MethodGet, "/api/v1/addons/reminders/lists/88/shares/preview"},
		{http.MethodGet, "/api/v1/addons/calendar/calendars/123/Shares"},
		{http.MethodGet, "/api/v1/addons/calendar/calendars/123//export"},
		// 1.10.0: the move of the storage and its old storage.
		{http.MethodGet, "/api/v1/admin/storage/move"},
		{http.MethodPost, "/api/v1/admin/storage/move"},
		{http.MethodPost, "/api/v1/admin/storage/move/check"},
		{http.MethodPost, "/api/v1/admin/storage/move/cancel"},
		{http.MethodGet, "/api/v1/admin/storage/move/problems?cursor=x"},
		{http.MethodPost, "/api/v1/admin/storage/old/erase"},
		{http.MethodPost, "/api/v1/admin/storage/old/forget"},
		{http.MethodPost, "/api/v1/admin/storage/Old/Erase"},
		// 1.11.0: the Entra ID addon's client secret.
		{http.MethodPut, "/api/v1/addons/entra/secret"},
		{http.MethodDelete, "/api/v1/addons/entra/secret"},
		{http.MethodPut, "/api/v1/addons/entra/secret/"},
	}
	for _, c := range cases {
		wantError(t, e.do(c.method, c.path, map[string]any{}, bearer(tok.Secret)), http.StatusForbidden, "token_not_allowed")
	}
	// The move's routes are refused by their own rule, not only by the
	// /admin area: the rule holds whatever becomes of the area.
	for _, p := range []string{"/admin/storage/move", "/admin/storage/move/approve", "/admin/storage/old",
		"/admin/storage/old/remind-later"} {
		named := false
		for _, route := range tokenRefusedRoutes {
			named = named || route.path.MatchString(p)
		}
		if !named {
			t.Errorf("%s is not named by tokenRefusedRoutes", p)
		}
	}
	for _, p := range []string{"/admin/storage", "/admin/storage/moves", "/admin/storage/s3/keys"} {
		for _, route := range tokenRefusedRoutes {
			if route.path.MatchString(p) {
				t.Errorf("%s is named by the move's rule %s", p, route.path)
			}
		}
	}
	// The other routes of a calendar or a list stay open to a token.
	for _, p := range []string{"/addons/calendar/calendars", "/addons/calendar/calendars/123", "/addons/calendar/calendars/123/view",
		"/addons/reminders/lists/88", "/addons/calendar/events", "/addons/calendar/occurrences", "/addons/calendar/calendars/123/import/merge"} {
		if !tokenRouteAllowed(http.MethodGet, "/api/v1"+p, "") || !tokenRouteAllowed(http.MethodPut, "/api/v1"+p, "") {
			t.Errorf("%s is refused to a token", p)
		}
	}
	// The same administrator with their session reaches the administration.
	wantStatus(t, e.do(http.MethodGet, "/api/v1/admin/users", nil, withCookie(admin)), http.StatusOK)
	// Reading the links and turning one off stay open to a token.
	wantStatus(t, e.do(http.MethodGet, "/api/v1/links", nil, bearer(tok.Secret)), http.StatusOK)
}

// Check 5: a `read` token has a list of allowed methods.
func TestTokenReadOnlyRefusesWrites(t *testing.T) {
	e, _, alex, _ := alexEnv(t)
	read := e.newToken(alex, "read")
	write := e.newToken(alex, "read_write")
	wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(read.Secret)), http.StatusOK)
	// WebDAV's methods (MKCOL, MOVE…) never reach /api: chi answers 405
	// before any route; TestTokenMethodAllowed covers them.
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		wantError(t, e.do(m, "/api/v1/tasks/999/cancel", nil, bearer(read.Secret)), http.StatusForbidden, "token_read_only")
	}
	wantError(t, e.do(http.MethodPost, "/api/v1/tasks/999/cancel", nil, bearer(write.Secret)), http.StatusNotFound, "not_found")
	// The route check comes before the method's.
	wantError(t, e.do(http.MethodPost, "/api/v1/links", map[string]any{}, bearer(read.Secret)), http.StatusForbidden, "token_not_allowed")
}

// A token is never an administrator's, for the whole request (owner's
// decision, 2026-11-25).
func TestTokenOfAdminIsNeverAdmin(t *testing.T) {
	e, admin, _, _ := alexEnv(t)
	tok := e.newToken(admin, "read_write")
	wantError(t, e.do(http.MethodGet, "/api/v1/admin/users", nil, bearer(tok.Secret)), http.StatusForbidden, "token_not_allowed")

	var seen *session
	h := e.srv.loadSession(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen = currentSession(r) }))
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/recent", nil)
	r.Header.Set("Authorization", "Bearer "+tok.Secret)
	h.ServeHTTP(httptest.NewRecorder(), r)
	if seen == nil || seen.user.Username != "admin" || seen.user.IsAdmin || !seen.apiToken {
		t.Fatalf("session = %+v, want admin's account without the administrator flag", seen)
	}
	// The flag is the request's only: the account stays an administrator.
	if n := e.count("SELECT count(*) FROM users WHERE username = 'admin' AND is_admin = 1"); n != 1 {
		t.Error("the account lost its administrator flag")
	}
}

func TestTokensRevokedOnResetAndDisable(t *testing.T) {
	e, admin, alex, alexID := alexEnv(t)
	a := e.newToken(alex, "read")
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"password": "another-password-2"}, withCookie(admin)), http.StatusOK)
	wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(a.Secret)), http.StatusUnauthorized, "unauthenticated")

	rec := e.login("alex", "another-password-2", false)
	wantStatus(t, rec, http.StatusOK)
	b := e.newToken(sessionCookieOf(t, rec), "read")
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"disabled": true}, withCookie(admin)), http.StatusOK)
	if n := e.count("SELECT count(*) FROM api_tokens WHERE user_id = ? AND revoked_at IS NULL", alexID); n != 0 {
		t.Errorf("%d tokens still valid after disabling the account", n)
	}
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"disabled": false}, withCookie(admin)), http.StatusOK)
	wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(b.Secret)), http.StatusUnauthorized, "unauthenticated")
	// Another account's tokens are untouched.
	c := e.newToken(admin, "read")
	wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(c.Secret)), http.StatusOK)
}

func TestAdminTokensListAndRevoke(t *testing.T) {
	e, admin, alex, alexID := alexEnv(t)
	tok := e.newToken(alex, "read")
	wantError(t, e.do(http.MethodGet, "/api/v1/admin/tokens", nil, withCookie(alex)), http.StatusForbidden, "forbidden")
	wantError(t, e.do(http.MethodGet, "/api/v1/admin/tokens", nil), http.StatusUnauthorized, "unauthenticated")

	rec := e.do(http.MethodGet, "/api/v1/admin/tokens", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	var list struct{ Tokens []adminAPITokenJSON }
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Tokens) != 1 || list.Tokens[0].User.ID != alexID || list.Tokens[0].User.Username != "alex" || list.Tokens[0].ID != tok.Token.ID {
		t.Fatalf("tokens = %+v", list.Tokens)
	}
	path := "/api/v1/admin/tokens/" + strconv.FormatInt(tok.Token.ID, 10)
	wantError(t, e.do(http.MethodDelete, path, nil, withCookie(alex)), http.StatusForbidden, "forbidden")
	wantStatus(t, e.do(http.MethodDelete, path, nil, withCookie(admin)), http.StatusNoContent)
	wantStatus(t, e.do(http.MethodDelete, path, nil, withCookie(admin)), http.StatusNoContent)
	wantError(t, e.do(http.MethodDelete, "/api/v1/admin/tokens/999", nil, withCookie(admin)), http.StatusNotFound, "not_found")
	wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(tok.Secret)), http.StatusUnauthorized, "unauthenticated")
}

func TestTokenLastUseAtMostOnceAMinute(t *testing.T) {
	e, _, alex, _ := alexEnv(t)
	tok := e.newToken(alex, "read")
	lastUse := func() int64 {
		var v int64
		if err := e.db.QueryRowContext(t.Context(), "SELECT coalesce(last_used_at, 0) FROM api_tokens WHERE id = ?", tok.Token.ID).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if lastUse() != 0 {
		t.Fatal("used before any use")
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(tok.Secret)), http.StatusOK)
	first := lastUse()
	if first != e.clock.Unix() {
		t.Fatalf("last use = %d, want %d", first, e.clock.Unix())
	}
	e.clock = e.clock.Add(59 * time.Second)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(tok.Secret)), http.StatusOK)
	if lastUse() != first {
		t.Error("written again within the minute")
	}
	e.clock = e.clock.Add(time.Second)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(tok.Secret)), http.StatusOK)
	if lastUse() != e.clock.Unix() {
		t.Error("not written after a minute")
	}
}

func TestTokensPurgedAfter30Days(t *testing.T) {
	e, _, alex, alexID := alexEnv(t)
	revoked := e.newToken(alex, "read")
	e.newToken(alex, "read")
	wantStatus(t, e.do(http.MethodDelete, tokenPath(revoked.Token.ID), nil, withCookie(alex)), http.StatusNoContent)

	e.clock = e.clock.Add(29 * 24 * time.Hour)
	e.srv.CleanSessionsOnce(t.Context())
	if n := e.count("SELECT count(*) FROM api_tokens WHERE user_id = ?", alexID); n != 2 {
		t.Fatalf("%d tokens after 29 days, want 2", n)
	}
	e.clock = e.clock.Add(2 * 24 * time.Hour)
	e.srv.CleanSessionsOnce(t.Context())
	if n := e.count("SELECT count(*) FROM api_tokens WHERE user_id = ?", alexID); n != 1 {
		t.Fatalf("%d tokens after 31 days, want 1 (the revoked one purged)", n)
	}
	// The 90-day one, expired for 31 days, goes too.
	e.clock = e.clock.Add(90 * 24 * time.Hour)
	e.srv.CleanSessionsOnce(t.Context())
	if n := e.count("SELECT count(*) FROM api_tokens WHERE user_id = ?", alexID); n != 0 {
		t.Fatalf("%d tokens after 121 days, want 0", n)
	}
}

func TestTokenRouteAllowed(t *testing.T) {
	cases := []struct {
		method, path, raw string
		want              bool
	}{
		{"GET", "/api/v1/recent", "", true},
		{"GET", "/api/v1/nodes/abc/children", "", true},
		{"GET", "/api/v1/nodes/abc/access", "", false}, // every permission route, read included (#273)
		{"GET", "/api/v1/links", "", true},
		{"POST", "/api/v1/links/3/disable", "", true},
		{"GET", "/api/v1/administrator", "", true},
		{"GET", "/api/v1/admin", "", false},
		{"GET", "/api/v1/admin/users", "", false},
		{"GET", "/api/v1/account/tokens", "", false},
		{"POST", "/api/v1/auth/logout", "", false},
		{"GET", "/api/v1/setup/status", "", false},
		{"POST", "/api/v1/links", "", false},
		{"POST", "/api/v1/links/", "", false},
		{"PATCH", "/api/v1/links/7", "", false},
		{"PUT", "/api/v1/nodes/abc/access", "", false},
		{"GET", "/api/v1/principals", "", false},
		{"GET", "/api/v1/principals/x", "", false},
		{"GET", "/api/v1//admin/users", "", false},
		{"GET", "/api/v1/x/../admin/users", "", false},
		{"GET", "/api/v1/Admin/users", "", false},
		{"GET", "/api/v1/admin/users", "/api/v1/%61dmin/users", false},
		{"GET", "/api/v1/../v1/admin", "/api/v1/%2e%2e/v1/admin", false},
		{"GET", "/api/v1/x", "/api/v1/x/../../v1/admin", false},
		{"GET", "/api/v2/files", "", false},
		{"GET", "/api/v1files", "", false},
		// An addon's export: never to a token, as the archive of the account.
		{"GET", "/api/v1/addons/notes/export", "", false},
		{"GET", "/api/v1/addons/calendar/export/", "", false},
		{"HEAD", "/api/v1/addons/Notes/Export", "", false},
		{"GET", "/api/v1/addons/notes/x/../export", "", false},
		{"GET", "/api/v1/addons/notes/export", "/api/v1/addons/notes/%65xport", false},
		{"GET", "/api/v1/addons/notes/notes", "", true},
		{"GET", "/api/v1/addons/notes/exports", "", true},
		{"GET", "/api/v1/addons/notes/items/export", "", true},
		{"POST", "/api/v1/addons/notes/import/merge", "", true},
	}
	for _, c := range cases {
		if got := tokenRouteAllowed(c.method, c.path, c.raw); got != c.want {
			t.Errorf("tokenRouteAllowed(%s %s %q) = %v, want %v", c.method, c.path, c.raw, got, c.want)
		}
	}
}

func TestTokenMethodAllowed(t *testing.T) {
	for _, m := range []string{"GET", "HEAD", "OPTIONS", "PROPFIND"} {
		if !tokenMethodAllowed("read", m) {
			t.Errorf("read refuses %s", m)
		}
	}
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE", "MKCOL", "MOVE", "COPY", "PROPPATCH", "LOCK", "UNLOCK", "TRACE", "get", "SEARCH"} {
		if tokenMethodAllowed("read", m) {
			t.Errorf("read allows %s", m)
		}
		if !tokenMethodAllowed("read_write", m) {
			t.Errorf("read_write refuses %s", m)
		}
	}
	if tokenMethodAllowed("", "GET") || tokenMethodAllowed("admin", "GET") {
		t.Error("an unknown scope allows something")
	}
}

func TestRequestAuthKind(t *testing.T) {
	secret := "orrby_" + strings.Repeat("x", 43)
	cases := []struct {
		auth   []string
		cookie bool
		want   authKind
	}{
		{nil, false, authNone},
		{nil, true, authNone},
		{[]string{"Bearer " + secret}, false, authBearer},
		{[]string{"bearer " + secret}, false, authBearer},
		{[]string{"Bearer " + secret}, true, authBoth},
		{[]string{"Basic eDp5"}, true, authBoth},
		{[]string{"Basic eDp5"}, false, authOther},
		{[]string{"Bearer abc"}, false, authOther},
		{[]string{""}, false, authOther},
		{[]string{"Bearer " + secret, "Bearer " + secret}, false, authOther},
	}
	for _, c := range cases {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/recent", nil)
		if c.auth != nil {
			r.Header["Authorization"] = c.auth
		}
		if c.cookie {
			r.AddCookie(&http.Cookie{Name: sessionCookie, Value: "x", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		}
		if got := requestAuthKind(r); got != c.want {
			t.Errorf("auth %q cookie %v: %v, want %v", c.auth, c.cookie, got, c.want)
		}
	}
}
