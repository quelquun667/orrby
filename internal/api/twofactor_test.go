package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/secrets"
)

// newTwoFactorEnv is newEnv with a secrets vault, the admin and the user
// "alex"; it returns alex's id and session.
func newTwoFactorEnv(t *testing.T) (*testEnv, *http.Cookie, int64, *http.Cookie) {
	t.Helper()
	keyPath := filepath.Join(t.TempDir(), "secret.key")
	e := newEnv(t, func(o *Options) {
		v, err := secrets.Open(t.Context(), o.DB, slog.New(slog.DiscardHandler), keyPath)
		if err != nil {
			t.Fatal(err)
		}
		o.Secrets = v
	})
	admin := e.setupAdmin()
	id := e.createUser(admin, "alex", false)
	rec := e.login("alex", userPassword, false)
	wantStatus(t, rec, http.StatusOK)
	return e, admin, id, sessionCookieOf(t, rec)
}

type setupJSON struct {
	Secret string `json:"secret"`
	URI    string `json:"uri"`
	QR     string `json:"qr"`
}

func decodeJSONBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.NewDecoder(rec.Body).Decode(&v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	return v
}

// codeAt is the TOTP code of secret (base32) at t.
func codeAt(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	raw, err := auth.DecodeTOTPSecret(secret)
	if err != nil {
		t.Fatal(err)
	}
	return auth.HOTP(raw, auth.TOTPStep(at), auth.TOTPDigits)
}

// enable turns on two-step sign-in for the session cookie's account and
// returns its secret and recovery codes.
func (e *testEnv) enable(c *http.Cookie) (string, []string) {
	e.t.Helper()
	rec := e.do(http.MethodPost, "/api/v1/auth/2fa/setup", map[string]any{"password": userPassword}, withCookie(c))
	wantStatus(e.t, rec, http.StatusOK)
	setup := decodeJSONBody[setupJSON](e.t, rec)
	rec = e.do(http.MethodPost, "/api/v1/auth/2fa/enable", map[string]any{"code": codeAt(e.t, setup.Secret, e.clock)}, withCookie(c))
	wantStatus(e.t, rec, http.StatusOK)
	// The session is renewed (#329): c takes the new cookie, as a
	// browser's cookie jar would.
	*c = *sessionCookieOf(e.t, rec)
	codes := decodeJSONBody[struct {
		RecoveryCodes []string `json:"recoveryCodes"`
	}](e.t, rec).RecoveryCodes
	return setup.Secret, codes
}

// challenge signs alex in with the password and returns the token of the
// code step.
func (e *testEnv) challenge(opts ...reqOpt) string {
	e.t.Helper()
	rec := e.login("alex", userPassword, false, opts...)
	wantStatus(e.t, rec, http.StatusOK)
	for _, c := range rec.Result().Cookies() {
		if isCookie(c, sessionCookie) {
			e.t.Fatalf("a session cookie before the code: %v", c)
		}
	}
	body := decodeJSONBody[struct {
		TwoFactor struct {
			Token     string `json:"token"`
			ExpiresIn int    `json:"expiresIn"`
		} `json:"twoFactor"`
	}](e.t, rec)
	if body.TwoFactor.Token == "" || body.TwoFactor.ExpiresIn != 300 {
		e.t.Fatalf("challenge = %+v", body)
	}
	return body.TwoFactor.Token
}

func (e *testEnv) code(token, code string, opts ...reqOpt) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.do(http.MethodPost, "/api/v1/auth/login/2fa", map[string]any{"token": token, "code": code}, opts...)
}

func TestTwoFactorEnableAndSignIn(t *testing.T) {
	e, admin, id, alex := newTwoFactorEnv(t)
	other := sessionCookieOf(t, e.login("alex", userPassword, false))

	rec := e.do(http.MethodGet, "/api/v1/auth/2fa", nil, withCookie(alex))
	wantStatus(t, rec, http.StatusOK)
	if got := rec.Body.String(); !strings.Contains(got, `"enabled":false`) || !strings.Contains(got, `"available":true`) {
		t.Fatalf("status = %s", got)
	}
	// Setup needs the password.
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/2fa/setup", map[string]any{"password": "nope"}, withCookie(alex)),
		http.StatusForbidden, "wrong_password")
	// Enable needs a setup first.
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/2fa/enable", map[string]any{"code": "123456"}, withCookie(alex)),
		http.StatusConflict, "no_setup")

	rec = e.do(http.MethodPost, "/api/v1/auth/2fa/setup", map[string]any{"password": userPassword}, withCookie(alex))
	wantStatus(t, rec, http.StatusOK)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("setup Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	setup := decodeJSONBody[setupJSON](t, rec)
	if len(setup.Secret) != 32 || !strings.HasPrefix(setup.URI, "otpauth://totp/Orrby:alex?") ||
		!strings.HasPrefix(setup.QR, "data:image/svg+xml;base64,") {
		t.Fatalf("setup = %+v", setup)
	}
	// Nothing is on until the first code.
	wantStatus(t, e.login("alex", userPassword, false), http.StatusOK)
	if n := e.count("SELECT count(*) FROM user_totp"); n != 0 {
		t.Fatalf("user_totp rows before the code = %d", n)
	}
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/2fa/enable", map[string]any{"code": "000000"}, withCookie(alex)),
		http.StatusForbidden, "invalid_code")

	enableAt := e.clock
	rec = e.do(http.MethodPost, "/api/v1/auth/2fa/enable", map[string]any{"code": codeAt(t, setup.Secret, e.clock)}, withCookie(alex))
	wantStatus(t, rec, http.StatusOK)
	keepRenewed(t, alex, rec) // Adapted (#329): the session is renewed
	codes := decodeJSONBody[struct {
		RecoveryCodes []string `json:"recoveryCodes"`
	}](t, rec).RecoveryCodes
	if len(codes) != 10 {
		t.Fatalf("recovery codes = %v", codes)
	}
	// Stored hashed, the secret sealed in the vault, the pending one gone.
	if n := e.count("SELECT count(*) FROM user_recovery_codes WHERE user_id = ? AND length(code_hash) = 32", id); n != 10 {
		t.Errorf("recovery code rows = %d", n)
	}
	if n := e.count("SELECT count(*) FROM secrets WHERE name = ?", totpSecretName(id)); n != 1 {
		t.Errorf("vault rows of the secret = %d", n)
	}
	if n := e.count("SELECT count(*) FROM secrets WHERE name LIKE '%setup%'"); n != 0 {
		t.Errorf("pending secrets left = %d", n)
	}
	if n := e.count("SELECT count(*) FROM secrets WHERE instr(value, ?) > 0", setup.Secret); n != 0 {
		t.Errorf("the secret is stored in clear")
	}
	// The other session ended, this one stays.
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(other)), http.StatusUnauthorized)
	rec = e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex))
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"twoFactor":true`) {
		t.Errorf("me = %s", rec.Body.String())
	}
	// Enabling twice is refused.
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/2fa/setup", map[string]any{"password": userPassword}, withCookie(alex)),
		http.StatusConflict, "already_enabled")
	// The admin sees that it is on, never the secret.
	rec = e.do(http.MethodGet, "/api/v1/admin/users", nil, withCookie(admin))
	if body := rec.Body.String(); !strings.Contains(body, `"twoFactor":true`) || strings.Contains(body, setup.Secret) {
		t.Errorf("users = %s", body)
	}

	// Sign-in: the password gives a token, not a session.
	token := e.challenge()
	// The step the setup used is never accepted again.
	wantError(t, e.code(token, codeAt(t, setup.Secret, enableAt)), http.StatusForbidden, "invalid_code")
	e.clock = e.clock.Add(30 * time.Second)
	rec = e.code(token, codeAt(t, setup.Secret, e.clock))
	wantStatus(t, rec, http.StatusOK)
	if decodeUser(t, rec).Username != "alex" {
		t.Errorf("user of the code step")
	}
	sessionCookieOf(t, rec)
	// The token works once; the same code never twice.
	wantError(t, e.code(token, codeAt(t, setup.Secret, e.clock)), http.StatusUnauthorized, "challenge_expired")
	wantError(t, e.code(e.challenge(), codeAt(t, setup.Secret, e.clock)), http.StatusForbidden, "invalid_code")
	// An unknown token.
	wantError(t, e.code("nope", "123456"), http.StatusUnauthorized, "challenge_expired")
}

func TestTwoFactorRecoveryCodes(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	_, codes := e.enable(alex)

	rec := e.code(e.challenge(), strings.ToLower(codes[3]))
	wantStatus(t, rec, http.StatusOK)
	// Used once only.
	wantError(t, e.code(e.challenge(), codes[3]), http.StatusForbidden, "invalid_code")
	rec = e.do(http.MethodGet, "/api/v1/auth/2fa", nil, withCookie(alex))
	if !strings.Contains(rec.Body.String(), `"recoveryCodesLeft":9`) {
		t.Errorf("status = %s", rec.Body.String())
	}
	// New codes need the password and a code, and the old ones stop working.
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/2fa/recovery-codes", map[string]any{"password": "nope", "code": codes[5]}, withCookie(alex)),
		http.StatusForbidden, "wrong_password")
	rec = e.do(http.MethodPost, "/api/v1/auth/2fa/recovery-codes", map[string]any{"password": userPassword, "code": codes[5]}, withCookie(alex))
	wantStatus(t, rec, http.StatusOK)
	fresh := decodeJSONBody[struct {
		RecoveryCodes []string `json:"recoveryCodes"`
	}](t, rec).RecoveryCodes
	if len(fresh) != 10 {
		t.Fatalf("new codes = %v", fresh)
	}
	wantError(t, e.code(e.challenge(), codes[0]), http.StatusForbidden, "invalid_code")
	wantStatus(t, e.code(e.challenge(), fresh[0]), http.StatusOK)
}

func TestTwoFactorChallengeLimits(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	secret, _ := e.enable(alex)
	e.clock = e.clock.Add(time.Minute)

	// A token takes 5 wrong codes, then the password is asked again.
	token := e.challenge()
	for i := range 4 {
		d := wantError(t, e.code(token, "000000"), http.StatusForbidden, "invalid_code")
		if d.AttemptsLeft == nil || *d.AttemptsLeft != 4-i {
			t.Fatalf("attempt %d: attemptsLeft = %v", i, d.AttemptsLeft)
		}
	}
	wantError(t, e.code(token, "000000"), http.StatusForbidden, "invalid_code")
	wantError(t, e.code(token, codeAt(t, secret, e.clock)), http.StatusUnauthorized, "challenge_expired")

	// 5 wrong codes in 15 minutes for the account from this place: even the
	// right code waits, whatever the token.
	token = e.challenge()
	rec := e.code(token, codeAt(t, secret, e.clock))
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	// A right code does not count (the limiters run on the real clock; the
	// window's end is tested in internal/auth).
	e.srv.twoFactorByKey = auth.NewLimiter(twoFactorMaxPerKey, twoFactorWindow, limiterMaxKeys)
	for range 6 {
		e.clock = e.clock.Add(30 * time.Second)
		wantStatus(t, e.code(e.challenge(), codeAt(t, secret, e.clock)), http.StatusOK)
	}
	e.clock = e.clock.Add(time.Minute)

	// A token lasts 5 minutes.
	token = e.challenge()
	e.clock = e.clock.Add(5 * time.Minute)
	wantError(t, e.code(token, codeAt(t, secret, e.clock)), http.StatusUnauthorized, "challenge_expired")
}

func TestTwoFactorDayLimit(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	secret, _ := e.enable(alex)
	// The 15-minute limit as if its windows had ended: 20 wrong codes in a
	// day, then even the right code waits.
	e.srv.twoFactorByKey = auth.NewLimiter(1000, twoFactorWindow, limiterMaxKeys)
	for range 4 {
		token := e.challenge()
		for range 5 {
			wantError(t, e.code(token, "000000"), http.StatusForbidden, "invalid_code")
		}
	}
	e.clock = e.clock.Add(time.Minute)
	rec := e.code(e.challenge(), codeAt(t, secret, e.clock))
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if got := rec.Header().Get("Retry-After"); got != "86400" {
		t.Errorf("Retry-After = %q, want 86400", got)
	}
}

func TestTwoFactorPerIPLimit(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	secret, _ := e.enable(alex)
	e.srv.twoFactorByIP = auth.NewLimiter(2, twoFactorWindow, limiterMaxKeys)
	e.clock = e.clock.Add(time.Minute)
	token := e.challenge()
	wantError(t, e.code(token, "000000"), http.StatusForbidden, "invalid_code")
	wantError(t, e.code(token, "000000"), http.StatusForbidden, "invalid_code")
	wantError(t, e.code(token, codeAt(t, secret, e.clock)), http.StatusTooManyRequests, "rate_limited")
	// Another address is not blocked by this one.
	wantStatus(t, e.code(token, codeAt(t, secret, e.clock), withRemote("198.51.100.20:1")), http.StatusOK)
}

// A device the person completed a sign-in from keeps its own code budget:
// wrong codes from elsewhere do not block it.
func TestTwoFactorKnownDeviceKeepsItsBudget(t *testing.T) {
	e, _, id, alex := newTwoFactorEnv(t)
	secret, _ := e.enable(alex)
	e.clock = e.clock.Add(time.Minute)
	rec := e.code(e.challenge(), codeAt(t, secret, e.clock))
	wantStatus(t, rec, http.StatusOK)
	var device *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if isCookie(c, deviceCookieName(id)) {
			device = c
		}
	}
	if device == nil {
		t.Fatal("no device cookie after the code step")
	}
	for range 5 {
		wantError(t, e.code(e.challenge(withRemote("203.0.113.5:1")), "000000", withRemote("203.0.113.5:1")),
			http.StatusForbidden, "invalid_code")
	}
	e.clock = e.clock.Add(30 * time.Second)
	wantError(t, e.code(e.challenge(withRemote("203.0.113.6:1")), codeAt(t, secret, e.clock), withRemote("203.0.113.6:1")),
		http.StatusTooManyRequests, "rate_limited")
	from := []reqOpt{withRemote("192.0.2.77:1"), withCookie(device)}
	wantStatus(t, e.code(e.challenge(from...), codeAt(t, secret, e.clock), from...), http.StatusOK)
}

// A password alone never makes a place known.
func TestTwoFactorPasswordAloneRecordsNoPlace(t *testing.T) {
	e, _, id, alex := newTwoFactorEnv(t)
	e.enable(alex)
	before := e.count("SELECT count(*) FROM known_logins WHERE user_id = ?", id)
	e.challenge(withRemote("203.0.113.50:1"))
	if after := e.count("SELECT count(*) FROM known_logins WHERE user_id = ?", id); after != before {
		t.Errorf("known logins %d -> %d after a password alone", before, after)
	}
}

func TestTwoFactorDisable(t *testing.T) {
	e, _, id, alex := newTwoFactorEnv(t)
	secret, codes := e.enable(alex)
	e.clock = e.clock.Add(time.Minute)
	rec := e.code(e.challenge(), codeAt(t, secret, e.clock))
	wantStatus(t, rec, http.StatusOK)
	other := sessionCookieOf(t, rec)

	wantError(t, e.do(http.MethodPost, "/api/v1/auth/2fa/disable", map[string]any{"password": "nope", "code": codes[0]}, withCookie(alex)),
		http.StatusForbidden, "wrong_password")
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/2fa/disable", map[string]any{"password": userPassword, "code": "000000"}, withCookie(alex)),
		http.StatusForbidden, "invalid_code")
	rec = e.do(http.MethodPost, "/api/v1/auth/2fa/disable", map[string]any{"password": userPassword, "code": codes[0]}, withCookie(alex))
	wantStatus(t, rec, http.StatusNoContent)
	keepRenewed(t, alex, rec) // Adapted (#329): the session is renewed
	for _, q := range []string{"SELECT count(*) FROM user_totp WHERE user_id = ?", "SELECT count(*) FROM user_recovery_codes WHERE user_id = ?"} {
		if n := e.count(q, id); n != 0 {
			t.Errorf("%s = %d", q, n)
		}
	}
	if n := e.count("SELECT count(*) FROM secrets WHERE name LIKE 'user.%'"); n != 0 {
		t.Errorf("vault rows left = %d", n)
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(other)), http.StatusUnauthorized)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex)), http.StatusOK)
	// Signing in is one step again.
	sessionCookieOf(t, e.login("alex", userPassword, false))
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/2fa/disable", map[string]any{"password": userPassword, "code": "000000"}, withCookie(alex)),
		http.StatusConflict, "not_enabled")
}

func TestTwoFactorReauthLimit(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	// The session that uses its tries is closed (owner's decision,
	// 2026-11-25); the account's wide cap is TestReauthAccountCap.
	for range reauthMaxPerSession - 1 {
		wantError(t, e.do(http.MethodPost, "/api/v1/auth/2fa/setup", map[string]any{"password": "nope"}, withCookie(alex)),
			http.StatusForbidden, "wrong_password")
	}
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/2fa/setup", map[string]any{"password": "nope"}, withCookie(alex)),
		http.StatusUnauthorized, "unauthenticated")
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/2fa/setup", map[string]any{"password": userPassword}, withCookie(alex)),
		http.StatusUnauthorized, "unauthenticated")
}

func TestTwoFactorAdminRemoves(t *testing.T) {
	e, admin, id, alex := newTwoFactorEnv(t)
	e.enable(alex)
	wantError(t, e.do(http.MethodPatch, userPath(id), map[string]any{"twoFactor": true}, withCookie(admin)),
		http.StatusUnprocessableEntity, "validation")
	token := e.challenge()
	rec := e.do(http.MethodPatch, userPath(id), map[string]any{"twoFactor": false}, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if decodeUser(t, rec).TwoFactor {
		t.Error("twoFactor still on")
	}
	// Every session of the account ended, and its waiting sign-ins.
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex)), http.StatusUnauthorized)
	wantError(t, e.code(token, "000000"), http.StatusUnauthorized, "challenge_expired")
	sessionCookieOf(t, e.login("alex", userPassword, false))
	// An admin turns their own off from their account page only.
	adminID := int64(e.count("SELECT id FROM users WHERE username = 'admin'"))
	wantError(t, e.do(http.MethodPatch, userPath(adminID), map[string]any{"twoFactor": false}, withCookie(admin)),
		http.StatusConflict, "self_two_factor")
}

func TestResetTwoFactorCommand(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	if err := e.srv.ResetTwoFactor(t.Context(), "test", "nobody"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("unknown user: %v", err)
	}
	if err := e.srv.ResetTwoFactor(t.Context(), "test", "alex"); !errors.Is(err, ErrTwoFactorOff) {
		t.Errorf("off: %v", err)
	}
	e.enable(alex)
	if err := e.srv.ResetTwoFactor(t.Context(), "test", "ALEX"); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex)), http.StatusUnauthorized)
	sessionCookieOf(t, e.login("alex", userPassword, false))
}

// Without its secret (the vault was reset), the app's codes cannot be
// checked, and recovery codes still work.
func TestTwoFactorSecretUnavailable(t *testing.T) {
	e, _, id, alex := newTwoFactorEnv(t)
	_, codes := e.enable(alex)
	if err := e.srv.secrets.Delete(t.Context(), totpSecretName(id)); err != nil {
		t.Fatal(err)
	}
	token := e.challenge()
	wantError(t, e.code(token, "123456"), http.StatusServiceUnavailable, "code_unavailable")
	wantStatus(t, e.code(token, codes[1]), http.StatusOK)
}

func TestChallengesFull(t *testing.T) {
	var c challenges
	now := time.Unix(1000, 0)
	for range maxChallenges {
		if _, err := c.add(now, &challenge{userID: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.add(now, &challenge{userID: 1}); !errors.Is(err, errChallengesFull) {
		t.Fatalf("full: %v", err)
	}
	// Expired tokens make room.
	if _, err := c.add(now.Add(challengeTTL), &challenge{userID: 1}); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
}

// Someone who knows the password and repeats the password step from unknown
// places uses up the successful sign-ins of unknown places only: the
// person's known device still gets its code step.
func TestTwoFactorPasswordHolderCannotBlockKnownDevice(t *testing.T) {
	e, _, id, alex := newTwoFactorEnv(t)
	secret, _ := e.enable(alex)
	e.clock = e.clock.Add(time.Minute)
	rec := e.code(e.challenge(), codeAt(t, secret, e.clock))
	wantStatus(t, rec, http.StatusOK)
	var device *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if isCookie(c, deviceCookieName(id)) {
			device = c
		}
	}
	if device == nil {
		t.Fatal("no device cookie after the code step")
	}
	// One address each, until the unknown places' budget is used up (the
	// first sign-ins above used some of it).
	blocked := false
	for i := range loginOKMax {
		rec := e.login("alex", userPassword, false, withRemote(fmt.Sprintf("198.51.100.%d:1", i+1)))
		if rec.Code == http.StatusTooManyRequests {
			blocked = true
			break
		}
		wantStatus(t, rec, http.StatusOK)
	}
	if !blocked {
		t.Fatal("the password step from unknown places was never limited")
	}
	e.challenge(withRemote("192.0.2.77:1"), withCookie(device))
}

// A sign-in waiting for its code proved the old password: a new password
// set by an admin drops it.
func TestTwoFactorPasswordChangeDropsChallenge(t *testing.T) {
	e, admin, id, alex := newTwoFactorEnv(t)
	secret, _ := e.enable(alex)
	e.clock = e.clock.Add(time.Minute)
	token := e.challenge()
	wantStatus(t, e.do(http.MethodPatch, userPath(id), map[string]any{"password": "another-password-2"}, withCookie(admin)),
		http.StatusOK)
	wantError(t, e.code(token, codeAt(t, secret, e.clock)), http.StatusUnauthorized, "challenge_expired")
}

// New recovery codes need a code too: a stolen session and the password
// alone would otherwise give codes that skip the code step.
func TestTwoFactorNewRecoveryCodesNeedACode(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	secret, _ := e.enable(alex)
	e.clock = e.clock.Add(time.Minute)
	path := "/api/v1/auth/2fa/recovery-codes"
	wantError(t, e.do(http.MethodPost, path, map[string]any{"password": userPassword}, withCookie(alex)),
		http.StatusForbidden, "invalid_code")
	wantError(t, e.do(http.MethodPost, path, map[string]any{"password": userPassword, "code": "000000"}, withCookie(alex)),
		http.StatusForbidden, "invalid_code")
	wantStatus(t, e.do(http.MethodPost, path, map[string]any{"password": userPassword, "code": codeAt(t, secret, e.clock)}, withCookie(alex)),
		http.StatusOK)
}

// An admin's PATCH twoFactor:false logs a removal only when there was one.
func TestTwoFactorAdminRemoveLogsOnlyARealRemoval(t *testing.T) {
	e, admin, id, alex := newTwoFactorEnv(t)
	var buf bytes.Buffer
	e.srv.logger = slog.New(slog.NewTextHandler(&buf, nil))
	const line = "two-step sign-in removed"
	wantStatus(t, e.do(http.MethodPatch, userPath(id), map[string]any{"twoFactor": false}, withCookie(admin)), http.StatusOK)
	if strings.Contains(buf.String(), line) {
		t.Errorf("logged a removal on an account without two-step sign-in:\n%s", buf.String())
	}
	e.enable(alex)
	wantStatus(t, e.do(http.MethodPatch, userPath(id), map[string]any{"twoFactor": false}, withCookie(admin)), http.StatusOK)
	if n := strings.Count(buf.String(), line); n != 1 {
		t.Errorf("%d removal lines, want 1:\n%s", n, buf.String())
	}
}

// The TOTP secret goes with two-step sign-in, and with the account, even
// while the vault is locked: it deletes without the key.
func TestTwoFactorSecretGoesFromALockedVault(t *testing.T) {
	for _, tc := range []struct {
		name   string
		remove func(e *testEnv, admin *http.Cookie, id int64)
	}{
		{"removed by an admin", func(e *testEnv, admin *http.Cookie, id int64) {
			wantStatus(e.t, e.do(http.MethodPatch, userPath(id), map[string]any{"twoFactor": false}, withCookie(admin)), http.StatusOK)
		}},
		{"account deleted", func(e *testEnv, admin *http.Cookie, id int64) {
			wantStatus(e.t, e.do(http.MethodDelete, userPath(id), nil, withCookie(admin)), http.StatusNoContent)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, admin, id, alex := newTwoFactorEnv(t)
			e.enable(alex)
			locked, err := secrets.Open(t.Context(), e.srv.db, slog.New(slog.DiscardHandler), filepath.Join(t.TempDir(), "missing.key"))
			if err != nil || !locked.Locked() {
				t.Fatalf("a vault without its key: %v", err)
			}
			e.srv.secrets = locked
			tc.remove(e, admin, id)
			if n := e.count("SELECT count(*) FROM secrets WHERE name LIKE 'user.%'"); n != 0 {
				t.Errorf("vault rows left = %d", n)
			}
		})
	}
}

// A one-step sign-in that read two-step sign-in as off just before
// /2fa/enable commits does not get a session past it: the session is opened
// in a transaction that reads it again, and asks for the code instead.
func TestTwoFactorTurnedOnDuringASignIn(t *testing.T) {
	e, _, id, _ := newTwoFactorEnv(t)
	ctx := t.Context()
	// The enabling transaction holds the write lock (BEGIN IMMEDIATE) from
	// before the sign-in reads anything; what it writes is not seen until
	// it commits.
	tx, err := e.srv.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "INSERT INTO user_totp (user_id, last_step) VALUES (?, 0)", id); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", id); err != nil {
		t.Fatal(err)
	}
	checked := make(chan struct{})
	verify := e.srv.verifyPassword
	e.srv.verifyPassword = func(ctx context.Context, password, hash string) (bool, error) {
		defer close(checked)
		return verify(ctx, password, hash)
	}
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- e.login("alex", userPassword, false) }()
	<-checked
	// The sign-in reads two-step sign-in (off) right after the password,
	// then waits for the write lock.
	time.Sleep(200 * time.Millisecond)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	rec := <-done
	wantStatus(t, rec, http.StatusOK)
	if body := rec.Body.String(); !strings.Contains(body, `"twoFactor":{`) || strings.Contains(body, `"user":`) {
		t.Errorf("a session past two-step sign-in: %s", rec.Body.String())
	}
	if n := e.count("SELECT count(*) FROM sessions WHERE user_id = ?", id); n != 0 {
		t.Errorf("%d sessions after two-step sign-in was turned on", n)
	}
}
