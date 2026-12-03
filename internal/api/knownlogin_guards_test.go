package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
)

// Tests for guards of the known logins (issue #86) that no other test held:
// each fails when its guard is removed.

// An attempt refused by the per-username limit gives back what it took from
// the per-pair and per-address limits: 50 refusals from one address leave it
// both budgets.
func TestNameRefusalGivesBackAddressLimits(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	device := deviceCookieOf(t, e.login("admin", adminPassword, false))
	failFromSixAddresses(e, "admin")
	const away = "203.0.113.60:1"
	for i := range loginMaxPerIP {
		d := wantError(t, e.login("admin", adminPassword, false, withRemote(away)), http.StatusTooManyRequests, "rate_limited")
		if !strings.Contains(d.Message, "new places") {
			t.Fatalf("attempt %d refused by another limit: %q", i+1, d.Message)
		}
	}
	wantStatus(t, e.login("admin", adminPassword, false, withRemote(away), withCookie(device)), http.StatusOK)
}

// A success clears the failures counted on its device: after 4 failures and
// a success, the device has its 5 failures again.
func TestSuccessResetsDeviceFailures(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	device := deviceCookieOf(t, e.login("admin", adminPassword, false))
	for i := range loginMaxPerUser - 1 {
		rec := e.login("admin", "wrong-password-1", false, withRemote(fmt.Sprintf("203.0.113.%d:1", i+1)), withCookie(device))
		wantStatus(t, rec, http.StatusUnauthorized)
	}
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("203.0.113.100:1"), withCookie(device)), http.StatusOK)
	for i := range loginMaxPerUser {
		rec := e.login("admin", "wrong-password-1", false, withRemote(fmt.Sprintf("203.0.113.%d:1", i+20)), withCookie(device))
		wantStatus(t, rec, http.StatusUnauthorized)
	}
}

// A device token of maxDeviceTokenLen bytes is read; a longer one is not.
func TestDeviceTokenMaxLength(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	long := strings.Repeat("a", maxDeviceTokenLen)
	for _, token := range []string{long, long + "a"} {
		e.exec("INSERT INTO known_logins (user_id, login_key, last_login_at) VALUES (1, ?, ?)", deviceKeyOf(token), e.clock.Unix())
	}
	failFromSixAddresses(e, "admin")
	cookie := func(v string) reqOpt {
		return withCookie(&http.Cookie{Name: deviceCookieName(1), Value: v}) //nolint:gosec // a request cookie, sent by a client
	}
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("203.0.113.70:1"), cookie(long)), http.StatusOK)
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("203.0.113.71:1"), cookie(long+"a")), http.StatusTooManyRequests)
}

// At most maxDeviceCookies device cookies of one name are read.
func TestDeviceCookiesReadAreBounded(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	device := deviceCookieOf(t, e.login("admin", adminPassword, false))
	failFromSixAddresses(e, "admin")
	junk := make([]reqOpt, 0, maxDeviceCookies)
	for i := range maxDeviceCookies {
		junk = append(junk, withCookie(&http.Cookie{Name: device.Name, Value: fmt.Sprintf("junk-%d", i)})) //nolint:gosec // a request cookie, sent by a client
	}
	rec := e.login("admin", adminPassword, false, append([]reqOpt{withRemote("203.0.113.90:1")}, append(junk, withCookie(device))...)...)
	wantStatus(t, rec, http.StatusTooManyRequests)
	rec = e.login("admin", adminPassword, false, append([]reqOpt{withRemote("203.0.113.91:1"), withCookie(device)}, junk...)...)
	wantStatus(t, rec, http.StatusOK)
}

// The cleanup of known logins runs in the CleanSessions loop.
func TestCleanSessionsDeletesOldKnownLogins(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	e.clock = e.clock.Add(knownLoginMaxAge)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		e.srv.CleanSessions(ctx, time.Hour)
		close(done)
	}()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if e.knownLoginsOf("admin") == 0 {
			break
		}
	}
	cancel()
	<-done
	if n := e.knownLoginsOf("admin"); n != 0 {
		t.Errorf("admin has %d known logins after the cleanup loop, want 0", n)
	}
}

// Trimming a user's rows keeps their own most recent ones, whatever other
// users did since: the admin logs in last, after alex filled their quotas.
func TestTrimCountsOnlyTheUsersRows(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	for i := range knownNetworksPerUser + 5 {
		e.clock = e.clock.Add(time.Second)
		e.forgetSuccesses()
		wantStatus(t, e.login("alex", userPassword, false, withRemote(fmt.Sprintf("198.51.100.%d:1", i+1))), http.StatusOK)
	}
	e.clock = e.clock.Add(time.Second)
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("203.0.113.80:1")), http.StatusOK)
	if n := e.knownLoginsOf("admin"); n != 4 {
		t.Errorf("admin has %d known logins, want 4 (2 networks, 2 devices)", n)
	}
	if e.lastKnown(e.netKey("192.0.2.1")) == 0 {
		t.Error("the admin's setup network was trimmed")
	}
}

// A device token whose row is knownLoginMaxAge old is replaced at login.
func TestOldDeviceTokenIsReplaced(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	device := deviceCookieOf(t, e.login("admin", adminPassword, false))
	e.clock = e.clock.Add(knownLoginMaxAge)
	if c := deviceCookieOf(t, e.login("admin", adminPassword, false, withCookie(device))); c.Value == device.Value {
		t.Error("a token too old to count was kept")
	}
}

// An attempt refused by the success limits gives back what it took from the
// failure limits.
func TestSuccessLimitGivesBackFailureCounts(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	for range loginOKMax {
		wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
	}
	for range loginMaxPerUser + 1 {
		wantStatus(t, e.login("admin", adminPassword, false), http.StatusTooManyRequests)
	}
	e.forgetSuccesses()
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
}

// A login that could not hash (busy) gives back its success slot.
func TestBusyGivesBackSuccessSlot(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	verify := e.srv.verifyPassword
	e.srv.verifyPassword = func(context.Context, string, string) (bool, error) { return false, auth.ErrBusy }
	for range loginOKMax {
		wantStatus(t, e.login("admin", adminPassword, false), http.StatusServiceUnavailable)
	}
	e.srv.verifyPassword = verify
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
}

// Only recording a place creates the salt: on a database that has users but
// no salt yet (an upgrade), a failed login writes nothing.
func TestFailedLoginCreatesNoSalt(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	e.exec("DELETE FROM settings WHERE key = ?", settingKnownLoginSalt)
	e.srv.loginSalt.Store(nil)
	wantStatus(t, e.login("admin", "wrong-password-1", false), http.StatusUnauthorized)
	if n := e.count("SELECT count(*) FROM settings WHERE key = ?", settingKnownLoginSalt); n != 0 {
		t.Errorf("a failed login created the salt")
	}
}

// A session whose browser lost its device cookie gets a new one on /auth/me,
// and the session remembers it: changing one's own password keeps it.
func TestSessionLearnsNewDevice(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	session := sessionCookieOf(t, e.login("admin", adminPassword, true))
	e.clock = e.clock.Add(sessionTouchAfter)
	rec := e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(session))
	wantStatus(t, rec, http.StatusOK)
	fresh := deviceCookieOf(t, rec)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": adminPassword, "newPassword": userPassword}, withCookie(session)), http.StatusNoContent)
	if n := e.knownLoginsOf("admin"); n != 1 || e.lastKnown(deviceKeyOf(fresh.Value)) == 0 {
		t.Errorf("admin has %d known logins, want only the session's new device", n)
	}
}
