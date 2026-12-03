package api

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
)

// The admin's usual address in these tests: requests without withRemote come
// from it (httptest's default).
const knownAddr = "192.0.2.1:1234"

func deviceCookieOf(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		// Either name (#329), never the deletion of the old one.
		if strings.HasPrefix(strings.TrimPrefix(c.Name, hostPrefix), deviceCookiePrefix) && c.MaxAge >= 0 {
			return c
		}
	}
	t.Fatalf("no %s cookie in %v", deviceCookiePrefix, rec.Header().Values("Set-Cookie"))
	return nil
}

func (e *testEnv) knownLoginsOf(username string) int {
	e.t.Helper()
	return e.count("SELECT count(*) FROM known_logins WHERE user_id = (SELECT id FROM users WHERE username = ?)", username)
}

// failFromSixAddresses replays the attack of issue #86: 30 wrong passwords on
// username, 5 from each of 6 addresses, all reaching the password check.
func failFromSixAddresses(e *testEnv, username string) {
	e.t.Helper()
	for a := range 6 {
		for range loginMaxPerUser {
			rec := e.login(username, "wrong-password-1", false, withRemote(fmt.Sprintf("198.51.100.%d:4000", a+10)))
			wantStatus(e.t, rec, http.StatusUnauthorized)
		}
	}
}

func TestKnownNetworkSkipsNameLimit(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	rec := e.login("admin", adminPassword, false)
	wantStatus(t, rec, http.StatusOK)
	device := deviceCookieOf(t, rec)
	if device.Path != deviceCookiePath || !device.HttpOnly || device.SameSite != http.SameSiteStrictMode ||
		device.MaxAge != int(knownLoginMaxAge.Seconds()) {
		t.Errorf("device cookie = %+v", device)
	}

	failFromSixAddresses(e, "admin")

	// From a never-seen address, without a device token: still refused, and
	// the message says what works.
	rec = e.login("admin", adminPassword, false, withRemote("203.0.113.99:1"))
	d := wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if !strings.Contains(d.Message, "device or network you logged in from") || rec.Header().Get("Retry-After") == "" {
		t.Errorf("message = %q, Retry-After = %q", d.Message, rec.Header().Get("Retry-After"))
	}
	// From the known address: in, several times.
	for range 3 {
		wantStatus(t, e.login("admin", adminPassword, false, withRemote(knownAddr)), http.StatusOK)
	}
	// From the never-seen address with the device token: in.
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("203.0.113.99:1"), withCookie(device)), http.StatusOK)
	// A forged token does not help.
	forged := &http.Cookie{Name: device.Name, Value: "forged-token"} //nolint:gosec // a request cookie, sent by a client
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("203.0.113.98:1"), withCookie(forged)), http.StatusTooManyRequests)
}

// A known IPv6 network is the whole /64.
func TestKnownNetworkIPv6Prefix(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("[2001:db8:1:2::10]:1")), http.StatusOK)
	failFromSixAddresses(e, "admin")
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("[2001:db8:1:2:ffff::1]:1")), http.StatusOK)
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("[2001:db8:1:3::10]:1")), http.StatusTooManyRequests)
}

// A known place skips the per-username limit, not the per-pair one, and a
// device token is counted per (device, username) wherever it comes from: a
// stolen token gives no more guesses than one address.
func TestKnownPlacesKeepTheirOwnLimit(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	device := deviceCookieOf(t, e.login("admin", adminPassword, false))
	for range loginMaxPerUser {
		wantStatus(t, e.login("admin", "wrong-password-1", false, withRemote(knownAddr)), http.StatusUnauthorized)
	}
	wantStatus(t, e.login("admin", adminPassword, false, withRemote(knownAddr)), http.StatusTooManyRequests)

	for i := range loginMaxPerUser {
		rec := e.login("admin", "wrong-password-1", false, withRemote(fmt.Sprintf("203.0.113.%d:1", i+1)), withCookie(device))
		wantStatus(t, rec, http.StatusUnauthorized)
	}
	rec := e.login("admin", adminPassword, false, withRemote("203.0.113.200:1"), withCookie(device))
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	// Those failures did not count per username.
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("203.0.113.201:1")), http.StatusOK)
}

// Only a right password records a place; a token planted in the browser is
// replaced, never recorded.
func TestWrongPasswordRecordsNothing(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	planted := &http.Cookie{Name: deviceCookieName(1), Value: "planted-token"} //nolint:gosec // a request cookie, sent by a client
	for i := range 3 {
		rec := e.login("admin", "wrong-password-1", false, withRemote(fmt.Sprintf("198.51.100.%d:1", i+1)), withCookie(planted))
		wantStatus(t, rec, http.StatusUnauthorized)
		if len(rec.Header().Values("Set-Cookie")) != 0 {
			t.Errorf("a failure set cookies: %v", rec.Header().Values("Set-Cookie"))
		}
	}
	wantStatus(t, e.login("nobody", "wrong-password-1", false), http.StatusUnauthorized)
	// Setup recorded the admin's network and device (TestSetupRecordsAdminPlace).
	if n := e.count("SELECT count(*) FROM known_logins"); n != 2 {
		t.Fatalf("%d known logins after failures, want 2 (from setup)", n)
	}

	rec := e.login("admin", adminPassword, false, withCookie(planted))
	wantStatus(t, rec, http.StatusOK)
	device := deviceCookieOf(t, rec)
	if device.Value == planted.Value {
		t.Error("the planted token was kept")
	}
	if n := e.count("SELECT count(*) FROM known_logins WHERE login_key = ?", deviceKeyOf(planted.Value)); n != 0 {
		t.Error("the planted token was recorded")
	}
	if n := e.count("SELECT count(*) FROM known_logins"); n != 3 {
		t.Errorf("%d known logins after one success, want 3 (setup's network and device, and a new device)", n)
	}
	// A known token is kept, not replaced.
	if c := deviceCookieOf(t, e.login("admin", adminPassword, false, withCookie(device))); c.Value != device.Value {
		t.Error("a known token was replaced")
	}
}

// A user with many addresses only replaces their own oldest rows, each kind
// within its own quota.
func TestKnownLoginsBoundedPerUser(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
	for i := range 3 * knownNetworksPerUser {
		e.clock = e.clock.Add(time.Second)
		e.forgetSuccesses()
		rec := e.login("alex", userPassword, false, withRemote(fmt.Sprintf("[2001:db8:%x::1]:1", i+1)))
		wantStatus(t, rec, http.StatusOK)
	}
	if n := e.knownLoginsOf("alex"); n != knownNetworksPerUser+knownDevicesPerUser {
		t.Errorf("alex has %d known logins, want %d", n, knownNetworksPerUser+knownDevicesPerUser)
	}
	if n := e.knownLoginsOf("admin"); n != 3 {
		t.Errorf("admin has %d known logins, want 3 (network, setup's device, login's device)", n)
	}
	// The newest are kept.
	last := e.netKey(fmt.Sprintf("2001:db8:%x::/64", 3*knownNetworksPerUser))
	if n := e.count("SELECT count(*) FROM known_logins WHERE login_key = ?", last); n != 1 {
		t.Errorf("the newest network %s was dropped", last)
	}
}

// Rows older than 30 days stop counting at once and are deleted by the
// cleanup.
func TestKnownLoginsExpire(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
	e.clock = e.clock.Add(knownLoginMaxAge - time.Hour)
	wantStatus(t, e.login("alex", userPassword, false), http.StatusOK)
	e.clock = e.clock.Add(time.Hour)

	failFromSixAddresses(e, "admin")
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusTooManyRequests)

	e.srv.deleteOldKnownLogins(t.Context())
	if n := e.knownLoginsOf("alex"); n != 2 {
		t.Errorf("alex has %d known logins after cleanup, want 2", n)
	}
	if n := e.knownLoginsOf("admin"); n != 0 {
		t.Errorf("admin has %d known logins after cleanup, want 0", n)
	}
}

// Known logins live in the database: after a restart (a new server on the same
// database, with empty limiters), the admin's address still skips the limit.
func TestKnownLoginsSurviveRestart(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)

	srv, err := NewServer(Options{
		Logger: e.srv.logger, DB: e.db, MountsDir: e.mounts, PasswordParams: e.srv.params,
		Storage: e.srv.storage, UploadDir: e.srv.uploadDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.now = func() time.Time { return e.clock }
	e.srv, e.h = srv, srv.Handler(testFrontend)

	failFromSixAddresses(e, "admin")
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("203.0.113.99:1")), http.StatusTooManyRequests)
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
}

// lastKnown returns when the user's known login key was last touched, as a
// Unix time, or 0.
func (e *testEnv) lastKnown(key string) int64 {
	e.t.Helper()
	var at int64
	err := e.db.QueryRowContext(e.t.Context(), "SELECT last_login_at FROM known_logins WHERE login_key = ?", key).Scan(&at)
	if err != nil {
		return 0
	}
	return at
}

// An open session refreshes its place once a day on GET /auth/me: a user who
// stays logged in keeps their network and device, and the device cookie gets
// its 60 days again.
func TestSessionRefreshesPlace(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	rec := e.login("admin", adminPassword, true)
	wantStatus(t, rec, http.StatusOK)
	session, device := sessionCookieOf(t, rec), deviceCookieOf(t, rec)
	if device.Path != "/api/v1/auth/" || knownLoginMaxAge != 60*24*time.Hour {
		t.Fatalf("device cookie path %q, max age %v", device.Path, knownLoginMaxAge)
	}
	net := e.netKey(limitIP("192.0.2.1"))
	start := e.clock.Unix()

	// The same day: nothing is written, no cookie is set.
	e.clock = e.clock.Add(sessionTouchAfter - time.Minute)
	rec = e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(session), withCookie(device))
	wantStatus(t, rec, http.StatusOK)
	if got := rec.Header().Values("Set-Cookie"); len(got) != 0 || e.lastKnown(net) != start {
		t.Errorf("same day: Set-Cookie %v, network at %d, want %d", got, e.lastKnown(net), start)
	}

	// A day later: both rows are refreshed, the same token comes back.
	e.clock = e.clock.Add(time.Minute)
	rec = e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(session), withCookie(device))
	wantStatus(t, rec, http.StatusOK)
	again := deviceCookieOf(t, rec)
	if again.Value != device.Value || again.Path != deviceCookiePath || again.MaxAge != int(knownLoginMaxAge.Seconds()) {
		t.Errorf("refreshed device cookie = %+v", again)
	}
	if e.lastKnown(net) != e.clock.Unix() || e.lastKnown(deviceKeyOf(device.Value)) != e.clock.Unix() {
		t.Error("the places were not refreshed")
	}

	// 59 days on, the refreshed places still count; the login of 60 days
	// ago alone would not.
	e.clock = e.clock.Add(knownLoginMaxAge - time.Hour)
	failFromSixAddresses(e, "admin")
	rec = e.login("admin", adminPassword, false, withRemote(knownAddr))
	wantStatus(t, rec, http.StatusOK)
	session = sessionCookieOf(t, rec)

	// A session on a new network records it.
	rec = e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(session), withRemote("203.0.113.7:1"))
	wantStatus(t, rec, http.StatusOK)
	if e.lastKnown(e.netKey("203.0.113.7")) != e.clock.Unix() {
		t.Error("the session's new network was not recorded")
	}
}

// Two people sharing a browser each keep their own device cookie, and a
// cookie of the same name set by a neighbouring domain does not hide the
// right one.
func TestDeviceCookiePerUser(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)
	rec := e.login("admin", adminPassword, false)
	wantStatus(t, rec, http.StatusOK)
	adminDevice := deviceCookieOf(t, rec)
	rec = e.login("alex", userPassword, false, withCookie(adminDevice))
	wantStatus(t, rec, http.StatusOK)
	alexDevice := deviceCookieOf(t, rec)
	if adminDevice.Name != deviceCookieName(1) || alexDevice.Name != deviceCookieName(alexID) {
		t.Fatalf("cookie names %q and %q", adminDevice.Name, alexDevice.Name)
	}

	failFromSixAddresses(e, "admin")
	failFromSixAddresses(e, "alex")
	const away = "203.0.113.50:1"
	neighbour := &http.Cookie{Name: adminDevice.Name, Value: "set-by-a-neighbour"} //nolint:gosec // a request cookie, sent by a client
	both := []reqOpt{withRemote(away), withCookie(neighbour), withCookie(adminDevice), withCookie(alexDevice)}
	rec = e.login("admin", adminPassword, false, both...)
	wantStatus(t, rec, http.StatusOK)
	if c := deviceCookieOf(t, rec); c.Value != adminDevice.Value {
		t.Error("the admin's known token was replaced")
	}
	wantStatus(t, e.login("alex", userPassword, false, both...), http.StatusOK)
	// Only the cookie of the right user counts.
	swapped := &http.Cookie{Name: alexDevice.Name, Value: adminDevice.Value} //nolint:gosec // a request cookie, sent by a client
	wantStatus(t, e.login("alex", userPassword, false, withRemote("203.0.113.51:1"), withCookie(swapped)), http.StatusTooManyRequests)
}

// Networks never evict devices: 25 new networks leave the device known, and
// devices have a quota of their own.
func TestKnownLoginQuotasPerKind(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	rec := e.login("alex", userPassword, false)
	wantStatus(t, rec, http.StatusOK)
	device := deviceCookieOf(t, rec)
	for i := range knownNetworksPerUser + 5 {
		e.clock = e.clock.Add(2 * time.Hour)
		e.forgetSuccesses()
		rec := e.login("alex", userPassword, false, withRemote(fmt.Sprintf("198.51.100.%d:1", i+1)), withCookie(device))
		wantStatus(t, rec, http.StatusOK)
	}
	if n := e.count("SELECT count(*) FROM known_logins WHERE login_key = ?", deviceKeyOf(device.Value)); n != 1 {
		t.Error("networks evicted the device")
	}
	if n := e.count("SELECT count(*) FROM known_logins WHERE user_id = 2 AND login_key LIKE 'net:%'"); n != knownNetworksPerUser {
		t.Errorf("%d networks, want %d", n, knownNetworksPerUser)
	}
	for range knownDevicesPerUser + 5 {
		e.clock = e.clock.Add(2 * time.Hour)
		e.forgetSuccesses()
		wantStatus(t, e.login("alex", userPassword, false), http.StatusOK)
	}
	if n := e.count("SELECT count(*) FROM known_logins WHERE user_id = 2 AND login_key LIKE 'dev:%'"); n != knownDevicesPerUser {
		t.Errorf("%d devices, want %d", n, knownDevicesPerUser)
	}
	if n := e.count("SELECT count(*) FROM known_logins WHERE user_id = 2 AND login_key LIKE 'net:%'"); n != knownNetworksPerUser {
		t.Errorf("devices evicted networks: %d left, want %d", n, knownNetworksPerUser)
	}
}

// forgetSuccesses empties the limits on successful logins: the limiters run
// on the real clock, which tests that log in more than loginOKMax times
// cannot move.
func (e *testEnv) forgetSuccesses() {
	e.srv.loginOKByIP = auth.NewLimiter(loginOKMax, loginWindow, limiterMaxKeys)
	e.srv.loginOKByName = auth.NewLimiter(loginOKMax, loginWindow, limiterMaxKeys)
}

// countHashes counts the password hashes the server verifies.
func (e *testEnv) countHashes() *int {
	n := new(int)
	verify := e.srv.verifyPassword
	e.srv.verifyPassword = func(ctx context.Context, password, hash string) (bool, error) {
		*n++
		return verify(ctx, password, hash)
	}
	return n
}

// Successful logins are limited per address and per username, before the
// hash: with any account's password, an attacker cannot keep argon2 busy. A
// failure gives its slot back.
func TestSuccessfulLoginsAreLimited(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	hashes := e.countHashes()

	for range 3 {
		wantStatus(t, e.login("alex", "wrong-password-1", false), http.StatusUnauthorized)
	}
	for i := range loginOKMax {
		name, password := "admin", adminPassword
		if i%2 == 1 {
			name, password = "alex", userPassword
		}
		wantStatus(t, e.login(name, password, false), http.StatusOK)
	}
	before := *hashes
	rec := e.login("alex", userPassword, false)
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if *hashes != before || rec.Header().Get("Retry-After") == "" {
		t.Errorf("the 31st login from one address ran %d hashes, Retry-After %q", *hashes-before, rec.Header().Get("Retry-After"))
	}

	// Per username, from many unknown addresses: alex has 1 success from an
	// unknown place (the first one above; the next ones came from a known
	// network, which counts on its own).
	for i := range loginOKMax - 1 {
		wantStatus(t, e.login("alex", userPassword, false, withRemote(fmt.Sprintf("198.51.100.%d:1", i+1))), http.StatusOK)
	}
	before = *hashes
	wantStatus(t, e.login("alex", userPassword, false, withRemote("203.0.113.1:1")), http.StatusTooManyRequests)
	if *hashes != before {
		t.Error("a login over the per-username limit ran the hash")
	}
	// Other users are not affected.
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("203.0.113.1:1")), http.StatusOK)
}

// A login rewrites a known place only once it is an hour old.
func TestLoginTouchesPlaceHourly(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	rec := e.login("admin", adminPassword, false)
	wantStatus(t, rec, http.StatusOK)
	device := deviceCookieOf(t, rec)
	net, dev := e.netKey("192.0.2.1"), deviceKeyOf(device.Value)
	first := e.clock.Unix()
	e.clock = e.clock.Add(loginTouchAfter - time.Second)
	wantStatus(t, e.login("admin", adminPassword, false, withCookie(device)), http.StatusOK)
	if e.lastKnown(net) != first || e.lastKnown(dev) != first {
		t.Error("a login within the hour rewrote the places")
	}
	e.clock = e.clock.Add(time.Second)
	wantStatus(t, e.login("admin", adminPassword, false, withCookie(device)), http.StatusOK)
	if e.lastKnown(net) != e.clock.Unix() || e.lastKnown(dev) != e.clock.Unix() {
		t.Error("a login an hour later did not rewrite the places")
	}
}

// A new password forgets the user's known places, in the same transaction as
// their sessions; one's own change (POST /account/password) keeps the device
// of the session.
func TestPasswordChangeForgetsPlaces(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)
	rec := e.login("admin", adminPassword, false)
	wantStatus(t, rec, http.StatusOK)
	session, device := sessionCookieOf(t, rec), deviceCookieOf(t, rec)
	wantStatus(t, e.login("alex", userPassword, false), http.StatusOK)
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("203.0.113.9:1"), withCookie(device)), http.StatusOK)
	if n := e.knownLoginsOf("alex"); n != 2 {
		t.Fatalf("alex has %d known logins, want 2", n)
	}

	rec = e.do(http.MethodPatch, userPath(alexID), map[string]any{"password": adminPassword}, withCookie(session))
	wantStatus(t, rec, http.StatusOK)
	if n := e.knownLoginsOf("alex"); n != 0 {
		t.Errorf("alex has %d known logins after a new password, want 0", n)
	}
	if n := e.knownLoginsOf("admin"); n != 4 {
		t.Errorf("admin has %d known logins, want 4 (untouched)", n)
	}

	rec = e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": adminPassword, "newPassword": userPassword}, withCookie(session))
	wantStatus(t, rec, http.StatusNoContent)
	if n := e.knownLoginsOf("admin"); n != 1 || e.lastKnown(deviceKeyOf(device.Value)) == 0 {
		t.Errorf("admin has %d known logins after changing their password, want only their device", n)
	}
}

// Networks are stored as an HMAC under a random salt kept in the settings,
// never in clear; the salt survives a restart.
func TestNetworksNotStoredInClear(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("[2001:db8:7::1]:1")), http.StatusOK)
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
	if n := e.count("SELECT count(*) FROM known_logins WHERE login_key LIKE '%192.0.2%' OR login_key LIKE '%2001:db8%'"); n != 0 {
		t.Errorf("%d known logins hold an address", n)
	}
	var salt string
	if err := e.db.QueryRowContext(t.Context(), "SELECT value FROM settings WHERE key = 'known_login_salt'").Scan(&salt); err != nil || len(salt) != 64 {
		t.Fatalf("salt %q, %v; want 32 bytes in hex", salt, err)
	}
	if n := e.count("SELECT count(*) FROM known_logins WHERE login_key = ?", e.netKey("192.0.2.1")); n != 1 {
		t.Error("the network key is not the HMAC of the address")
	}
	again, err := e.srv.knownLoginSalt(t.Context(), e.srv.q, false)
	if err != nil || hex.EncodeToString(again) != salt {
		t.Errorf("salt read again = %x, %v; want %s", again, err, salt)
	}
}

// netKey is the known-login key of a client network, "" before the first
// known login.
func (e *testEnv) netKey(network string) string {
	e.t.Helper()
	key, err := e.srv.networkLoginKey(e.t.Context(), e.srv.q, network, false)
	if err != nil {
		e.t.Fatal(err)
	}
	return key
}

// Setup records the admin's network and device, and sets the device cookie:
// failures from elsewhere cannot lock the admin out before a first login.
func TestSetupRecordsAdminPlace(t *testing.T) {
	e := newEnv(t)
	rec := e.do(http.MethodPost, "/api/v1/setup", setupBody("admin"), withRemote("[2001:db8:5::1]:1"))
	wantStatus(t, rec, http.StatusCreated)
	device := deviceCookieOf(t, rec)
	if device.Name != deviceCookieName(1) || device.Path != deviceCookiePath {
		t.Errorf("device cookie = %+v", device)
	}
	if n := e.knownLoginsOf("admin"); n != 2 {
		t.Fatalf("admin has %d known logins after setup, want 2", n)
	}
	if e.count("SELECT count(*) FROM sessions WHERE device_key = ?", deviceKeyOf(device.Value)) != 1 {
		t.Error("the setup session does not name its device")
	}
	failFromSixAddresses(e, "admin")
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("[2001:db8:5::2]:1")), http.StatusOK)
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("203.0.113.3:1"), withCookie(device)), http.StatusOK)
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("203.0.113.4:1")), http.StatusTooManyRequests)
}

// A known login dated in the future (the clock went back) counts as now, and
// the cleanup deletes it.
func TestKnownLoginInTheFuture(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	future := e.clock.Add(10 * 24 * time.Hour).Unix()
	e.exec("UPDATE known_logins SET last_login_at = ?", future)
	known, err := e.srv.knownLogins(t.Context(), e.srv.q, 1)
	if err != nil || len(known) != 2 || !known[0].Last.Equal(e.clock) {
		t.Fatalf("known logins = %+v, %v; want 2 dated now", known, err)
	}
	failFromSixAddresses(e, "admin")
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
	if e.lastKnown(e.netKey("192.0.2.1")) != future {
		t.Fatal("the login rewrote a row it read as an hour old or less")
	}
	e.srv.deleteOldKnownLogins(t.Context())
	if n := e.count("SELECT count(*) FROM known_logins WHERE last_login_at > ?", e.clock.Unix()); n != 0 {
		t.Errorf("%d known logins dated in the future after cleanup, want 0", n)
	}
	if n := e.knownLoginsOf("admin"); n != 1 {
		t.Errorf("admin has %d known logins after cleanup, want 1 (the login's device)", n)
	}
}
