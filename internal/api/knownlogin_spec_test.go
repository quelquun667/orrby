package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
)

// Tests of issue #86 that write the decided numbers as literals: the tests
// above use the constants of the code, so changing a constant changed both
// sides and went unnoticed.

// At most 20 networks and 10 devices are kept per user, each kind in its own
// quota.
func TestSpecKnownLoginQuotas(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	for i := range 30 {
		e.clock = e.clock.Add(time.Second)
		e.forgetSuccesses()
		rec := e.login("alex", userPassword, false, withRemote(fmt.Sprintf("[2001:db8:%x::1]:1", i+1)))
		wantStatus(t, rec, http.StatusOK)
	}
	for prefix, want := range map[string]int{"net:": 20, "dev:": 10} {
		got := e.count("SELECT count(*) FROM known_logins WHERE user_id = 2 AND substr(login_key, 1, 4) = ?", prefix)
		if got != want {
			t.Errorf("alex has %d %q known logins, want %d", got, prefix, want)
		}
	}
}

// Of the device cookies of one request, the first 8 are read.
func TestSpecDeviceCookiesReadAreEight(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	device := deviceCookieOf(t, e.login("admin", adminPassword, false))
	failFromSixAddresses(e, "admin")
	junk := make([]reqOpt, 0, 8)
	for i := range 8 {
		junk = append(junk, withCookie(&http.Cookie{Name: device.Name, Value: fmt.Sprintf("junk-%d", i)})) //nolint:gosec // a request cookie, sent by a client
	}
	rec := e.login("admin", adminPassword, false, append([]reqOpt{withRemote("203.0.113.90:1")}, append(junk, withCookie(device))...)...)
	wantStatus(t, rec, http.StatusTooManyRequests)
	rec = e.login("admin", adminPassword, false, append([]reqOpt{withRemote("203.0.113.91:1"), withCookie(device)}, junk[:7]...)...)
	wantStatus(t, rec, http.StatusOK)
}

// A device token of 128 characters is read, one of 129 is not.
func TestSpecDeviceTokenLength(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	ok, tooLong := strings.Repeat("a", 128), strings.Repeat("a", 129)
	for _, token := range []string{ok, tooLong} {
		e.exec("INSERT INTO known_logins (user_id, login_key, last_login_at) VALUES (1, ?, ?)", deviceKeyOf(token), e.clock.Unix())
	}
	failFromSixAddresses(e, "admin")
	cookie := func(v string) reqOpt {
		return withCookie(&http.Cookie{Name: deviceCookieName(1), Value: v}) //nolint:gosec // a request cookie, sent by a client
	}
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("203.0.113.70:1"), cookie(ok)), http.StatusOK)
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("203.0.113.71:1"), cookie(tooLong)), http.StatusTooManyRequests)
}

// The device cookie is Secure as the session cookie is: over an https base
// URL, not over plain HTTP.
func TestSpecDeviceCookieSecure(t *testing.T) {
	plain := newEnv(t)
	plain.setupAdmin()
	if c := deviceCookieOf(t, plain.login("admin", adminPassword, false)); c.Secure {
		t.Error("device cookie Secure over plain HTTP")
	}
	s := newEnv(t, func(o *Options) { o.BaseURL = "https://files.example.com" })
	rec := s.do(http.MethodPost, "/api/v1/setup", setupBody("admin"), withHeader("Origin", "https://files.example.com"))
	wantStatus(t, rec, http.StatusCreated)
	if c := deviceCookieOf(t, rec); !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Errorf("device cookie over https = %+v", c)
	}
}

// An open session refreshes its place after a day, not after an hour.
func TestSpecSessionRefreshesAfterADay(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	rec := e.login("admin", adminPassword, true)
	session, device := sessionCookieOf(t, rec), deviceCookieOf(t, rec)
	net := e.netKey("192.0.2.1")
	start := e.clock.Unix()
	e.clock = e.clock.Add(23 * time.Hour)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(session), withCookie(device)), http.StatusOK)
	if e.lastKnown(net) != start {
		t.Fatal("an open session rewrote its place before a day")
	}
	e.clock = e.clock.Add(time.Hour)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(session), withCookie(device)), http.StatusOK)
	if e.lastKnown(net) != e.clock.Unix() {
		t.Error("an open session did not refresh its place after a day")
	}
}

// A login does not rewrite a place of less than an hour, and rewrites one of
// an hour: not after a day.
func TestSpecLoginRewritesAfterAnHour(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	device := deviceCookieOf(t, e.login("admin", adminPassword, false))
	net := e.netKey("192.0.2.1")
	e.clock = e.clock.Add(time.Hour)
	wantStatus(t, e.login("admin", adminPassword, false, withCookie(device)), http.StatusOK)
	if e.lastKnown(net) != e.clock.Unix() || e.lastKnown(deviceKeyOf(device.Value)) != e.clock.Unix() {
		t.Error("a login an hour later did not rewrite the places")
	}
}

// Networks are HMAC-SHA256 of the address under the stored salt, devices the
// SHA-256 of the token.
func TestSpecKeysAreHMACAndSHA256(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	rec := e.login("admin", adminPassword, false, withRemote("[2001:db8:5:6:7:8:9:a]:1"))
	device := deviceCookieOf(t, rec)
	var saltHex string
	if err := e.db.QueryRowContext(t.Context(), "SELECT value FROM settings WHERE key = 'known_login_salt'").Scan(&saltHex); err != nil {
		t.Fatal(err)
	}
	salt, err := hex.DecodeString(saltHex)
	if err != nil || len(salt) != 32 {
		t.Fatalf("salt %q: %v", saltHex, err)
	}
	for _, network := range []string{"192.0.2.1", "2001:db8:5:6::/64"} {
		m := hmac.New(sha256.New, salt)
		m.Write([]byte(network))
		want := "net:" + hex.EncodeToString(m.Sum(nil))
		if e.lastKnown(want) == 0 {
			t.Errorf("no known login %s for network %s", want, network)
		}
	}
	sum := sha256.Sum256([]byte(device.Value))
	if want := "dev:" + hex.EncodeToString(sum[:]); e.lastKnown(want) == 0 {
		t.Errorf("no known login %s for the device token", want)
	}
}

// Thirty successful logins per address, and thirty per username, then 429.
func TestSpecSuccessLimitIsThirty(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	for range 30 {
		wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
	}
	wantError(t, e.login("admin", adminPassword, false), http.StatusTooManyRequests, "rate_limited")

	e.forgetSuccesses()
	for i := range 30 {
		wantStatus(t, e.login("admin", adminPassword, false, withRemote(fmt.Sprintf("198.51.100.%d:1", i+1))), http.StatusOK)
	}
	wantError(t, e.login("admin", adminPassword, false, withRemote("203.0.113.1:1")), http.StatusTooManyRequests, "rate_limited")
}

// A request that was loaded as a session before the password changed must not
// record its place afterwards: the change forgot every place, and a place
// recorded by a session the change ended would let its holder (the reason
// for the change) skip the per-username limit for 60 days. Found by the
// check of issue #86.
func TestSpecSessionEndedByPasswordChangeRecordsNoPlace(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	id := e.createUser(admin, "alex", false)
	token := sessionCookieOf(t, e.login("alex", userPassword, false)).Value
	user, err := e.srv.q.GetUserByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	stale := &session{user: user, tokenHash: auth.HashSessionToken(token)}
	wantStatus(t, e.do(http.MethodPatch, userPath(id), map[string]any{"password": userPassword}, withCookie(admin)), http.StatusOK)
	if n := e.knownLoginsOf("alex"); n != 0 {
		t.Fatalf("alex has %d known logins after the change, want 0", n)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/auth/me", nil)
	req.RemoteAddr = "203.0.113.5:1"
	if err := e.srv.refreshPlace(httptest.NewRecorder(), req, stale); err != nil {
		t.Fatal(err)
	}
	if n := e.knownLoginsOf("alex"); n != 0 {
		t.Errorf("a session ended by the password change recorded %d places", n)
	}
}
