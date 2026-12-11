package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/directory"
)

// F5: the routes a session that must change its temporary password
// reaches, and only those.
func TestPasswordChangeReaches(t *testing.T) {
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{http.MethodGet, "/api/v1/auth/me", true},
		{http.MethodPost, "/api/v1/auth/logout", true},
		{http.MethodPost, "/api/v1/account/password", true},
		{http.MethodPost, "/api/v1/auth/me", false},
		{http.MethodGet, "/api/v1/account/password", false},
		{http.MethodGet, "/api/v1/home", false},
		{http.MethodGet, "/api/v1/admin/users", false},
		{http.MethodPost, "/api/v1/auth/login", false},
		{http.MethodGet, "/api/v1/auth/password-rules", true},
		{http.MethodPost, "/api/v1/auth/password-rules", false},
		{http.MethodGet, "/api/v1/auth/me/", false},
		{http.MethodGet, "/auth/me", true},
	} {
		if got := passwordChangeReaches(c.method, c.path); got != c.want {
			t.Errorf("%s %s = %v, want %v", c.method, c.path, got, c.want)
		}
	}
}

// F5: after `orrby admin reset-password`, the session of the temporary
// password reaches /auth/me, /auth/logout and /account/password, and gets
// 403 password_change_required anywhere else, until the change.
func TestTemporaryPasswordReachesOnlyTheChange(t *testing.T) {
	e, _ := newDirEnv(t, &fakeDirectory{})
	pw, _, err := e.srv.ResetPassword(t.Context(), "test", "admin", false)
	if err != nil {
		t.Fatal(err)
	}
	c := sessionCookieOf(t, e.login("admin", pw, false))
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(c)), http.StatusOK)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/password-rules", nil, withCookie(c)), http.StatusOK)
	for _, target := range [][2]string{
		{http.MethodGet, "/api/v1/home"},
		{http.MethodGet, "/api/v1/admin/users"},
		{http.MethodGet, "/api/v1/auth/2fa"},
	} {
		rec := e.do(target[0], target[1], nil, withCookie(c))
		wantStatus(t, rec, http.StatusForbidden)
		if !strings.Contains(rec.Body.String(), `"password_change_required"`) {
			t.Errorf("%s %s: %s", target[0], target[1], rec.Body.String())
		}
	}

	// The sign-out is reached: a second session of the temporary password
	// ends.
	other := sessionCookieOf(t, e.login("admin", pw, false))
	if rec := e.do(http.MethodPost, "/api/v1/auth/logout", nil, withCookie(other)); rec.Code >= 400 {
		t.Fatalf("logout: %d %s", rec.Code, rec.Body.String())
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(other)), http.StatusUnauthorized)

	// The change is reached, and lifts the restriction.
	changed := e.do(http.MethodPost, "/api/v1/account/password",
		map[string]string{"currentPassword": pw, "newPassword": "Fresh-Pass-2026-x"}, withCookie(c))
	wantStatus(t, changed, http.StatusNoContent)
	keepRenewed(t, c, changed) // Adapted (#329): the session is renewed
	wantStatus(t, e.do(http.MethodGet, "/api/v1/home", nil, withCookie(c)), http.StatusOK)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/admin/users", nil, withCookie(c)), http.StatusOK)
}

// F6: `orrby admin reset-password` refuses an account an administrator
// disabled, unless enable, which says it enabled it; the account is then
// enabled and signs in with the temporary password.
func TestResetPasswordRefusesAnAdminDisabledAccount(t *testing.T) {
	e, admin := newDirEnv(t, &fakeDirectory{})
	id := e.createUser(admin, "alex", false)
	e.exec(`UPDATE users SET disabled = 1, disabled_by = ? WHERE id = ?`, directory.ByAdmin, id)
	if _, _, err := e.srv.ResetPassword(t.Context(), "test", "alex", false); !errors.Is(err, ErrUserDisabled) {
		t.Fatalf("a disabled account without enable: %v, want ErrUserDisabled", err)
	}
	if e.count(`SELECT count(*) FROM users WHERE id = ? AND disabled = 1 AND must_change_password = 0`, id) != 1 {
		t.Error("a refused reset changed the account")
	}
	wantStatus(t, e.login("alex", userPassword, false), http.StatusUnauthorized)

	pw, enabled, err := e.srv.ResetPassword(t.Context(), "test", "alex", true)
	if err != nil || !enabled {
		t.Fatalf("with enable: %v, enabled %v", err, enabled)
	}
	if e.count(`SELECT count(*) FROM users WHERE id = ? AND disabled = 0 AND must_change_password = 1`, id) != 1 {
		t.Error("the account is not enabled with a temporary password")
	}
	wantStatus(t, e.login("alex", pw, false), http.StatusOK)

	// An enabled account: enable changes nothing and says nothing.
	if _, enabled, err := e.srv.ResetPassword(t.Context(), "test", "alex", true); err != nil || enabled {
		t.Errorf("an enabled account: %v, enabled %v", err, enabled)
	}
}

// F8: 300 SSO starts per 15 minutes per address (60 before the owner's
// decision of 2026-11-26), an IPv6 one counted by its /64: the 301st from another host of the same /64 is refused, another /64
// still starts.
func TestSSOStartsLimitedPerAddress(t *testing.T) {
	e, _ := newDirEnv(t, &fakeDirectory{})
	e.srv.envBaseURL = "https://orrby.example"
	// Adapted: a refused start goes back to the sign-in page (owner's
	// decision, 2026-11-27); 429 stands for "/login?sso=busy".
	start := func(remote string) int {
		return ssoStartCode(e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil, withRemote(remote)))
	}
	for i := range ssoMaxPerIP {
		if code := start(fmt.Sprintf("[2001:db8:1:2::%x]:443", i+1)); code != http.StatusFound {
			t.Fatalf("start %d: %d", i+1, code)
		}
	}
	if ssoMaxPerIP != 300 {
		t.Errorf("ssoMaxPerIP = %d, want 300", ssoMaxPerIP)
	}
	if code := start("[2001:db8:1:2:ffff::1]:443"); code != http.StatusTooManyRequests {
		t.Errorf("same /64 past the limit: %d", code)
	}
	if code := start("[2001:db8:1:3::1]:443"); code != http.StatusFound {
		t.Errorf("another /64: %d", code)
	}
	// The kept sign-ins of the /64 stay at PendingPerKey.
	if n := e.srv.ssoPending.Len(); n != directory.PendingPerKey+1 {
		t.Errorf("%d sign-ins kept, want %d", n, directory.PendingPerKey+1)
	}
}

// F8: the callbacks are not counted: a start and its callback use one
// count, so 60 sign-ins end within the window.
func TestSSOCallbacksAreNotCounted(t *testing.T) {
	e, _ := newDirEnv(t, &fakeDirectory{})
	e.srv.envBaseURL = "https://orrby.example"
	for i := range ssoMaxPerIP * 2 {
		rec := e.do(http.MethodGet, "/api/v1/auth/sso/callback?state=x&code=y", nil, withRemote("192.0.2.7:443"))
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("callback %d refused by the limit", i+1)
		}
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil, withRemote("192.0.2.7:443")), http.StatusFound)
}
