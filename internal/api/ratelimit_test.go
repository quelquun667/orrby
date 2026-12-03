package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/quelquun667/orrby/internal/auth"
)

// The attack of issue #73: once a username has used its failures, more than
// maxKeys made-up usernames must not push it out of the limiter and give it a
// fresh window.
func TestLoginNameLimitSurvivesFlood(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	const maxKeys = 40 // limiterMaxKeys, scaled down to keep the test fast
	e.srv.loginByName = auth.NewLimiter(loginMaxPerName, loginWindow, maxKeys)
	addr := 0
	fresh := func() reqOpt { // a new client address for every attempt
		addr++
		return withRemote(fmt.Sprintf("203.0.%d.%d:4000", addr/250, addr%250+1))
	}

	for range loginMaxPerName {
		wantStatus(t, e.login("alex", "wrong-password-1", false, fresh()), http.StatusUnauthorized)
	}
	wantError(t, e.login("alex", userPassword, false, fresh()), http.StatusTooManyRequests, "rate_limited")

	// The flood: one failure on each of 2*maxKeys made-up usernames.
	failed, limited := 0, 0
	for i := range 2 * maxKeys {
		rec := e.login(fmt.Sprintf("nobody%d", i), "wrong-password-1", false, fresh())
		switch rec.Code {
		case http.StatusUnauthorized:
			failed++
		case http.StatusTooManyRequests:
			limited++
			wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
			if rec.Header().Get("Retry-After") == "" {
				t.Error("no Retry-After")
			}
		default:
			t.Fatalf("made-up username %d: status %d", i, rec.Code)
		}
	}
	// maxKeys-1 usernames get their own window next to alex, and the others
	// are counted in the sketch, each with a budget of its own.
	if failed != 2*maxKeys || limited != 0 {
		t.Errorf("flood: %d failures, %d refused; want %d and 0", failed, limited, 2*maxKeys)
	}
	if n := e.srv.loginByName.Len(); n != maxKeys {
		t.Errorf("tracked usernames = %d, want %d", n, maxKeys)
	}

	// alex did not get its failures back, even with the right password.
	wantError(t, e.login("alex", userPassword, false, fresh()), http.StatusTooManyRequests, "rate_limited")
}

// Finding 1 of the review of issue #73: failures on made-up (address,
// username) pairs from many addresses fill the tables; the admin, coming
// from a new address, must still log in, every time.
func TestLoginAfterPairFlood(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	const maxKeys = 40
	e.srv.loginByUser = auth.NewLimiter(loginMaxPerUser, loginWindow, maxKeys)
	e.srv.loginByIP = auth.NewLimiter(loginMaxPerIP, loginWindow, maxKeys)
	e.srv.loginByName = auth.NewLimiter(loginMaxPerName, loginWindow, maxKeys)

	// 6*maxKeys made-up pairs from 12 addresses: the tables fill, then the
	// rest goes to the sketches.
	for i := range 6 * maxKeys {
		remote := withRemote(fmt.Sprintf("198.51.100.%d:4000", i%12+1))
		wantStatus(t, e.login(fmt.Sprintf("nobody%d", i), "wrong-password-1", false, remote), http.StatusUnauthorized)
	}
	if n := e.srv.loginByUser.Len(); n != maxKeys {
		t.Fatalf("tracked pairs = %d, want %d (a full table)", n, maxKeys)
	}
	for i := range 3 {
		remote := withRemote(fmt.Sprintf("203.0.113.%d:4000", i+1))
		wantStatus(t, e.login("admin", adminPassword, false, remote), http.StatusOK)
	}
}

// Successes do not count: one address logs in more times than any limit
// allows failures (loginMaxPerIP, and loginMaxPerName for the username).
// Successes have limits of their own (loginOKMax, see
// TestSuccessfulLoginsAreLimited), emptied here every loginOKMax logins.
func TestLoginSuccessesDoNotCount(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	for i := range loginMaxPerIP + 1 {
		if i%loginOKMax == 0 {
			e.forgetSuccesses()
		}
		if rec := e.login("admin", adminPassword, false); rec.Code != http.StatusOK {
			t.Fatalf("login %d: status %d", i+1, rec.Code)
		}
	}
}

// A success clears the failures of its (address, username): after 4
// failures and a success, the pair has its 5 failures again.
func TestLoginSuccessResetsPair(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	for range loginMaxPerUser - 1 {
		wantStatus(t, e.login("admin", "wrong-password-1", false), http.StatusUnauthorized)
	}
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
	for i := range loginMaxPerUser {
		if rec := e.login("admin", "wrong-password-1", false); rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d after the success: status %d", i+1, rec.Code)
		}
	}
	wantError(t, e.login("admin", adminPassword, false), http.StatusTooManyRequests, "rate_limited")
}

// Finding 2: wrong setup codes from many addresses fill the setup code
// limiter; the installer still gets through with the right code, whether it
// came before the flood (it keeps its place in the table) or after it (the
// sketch gives it a budget of its own).
func TestSetupCodeAfterFlood(t *testing.T) {
	e := newEnv(t)
	const maxKeys = 40
	e.srv.setupCodeByIP = auth.NewLimiter(setupCodeMaxPerIP, setupWindow, maxKeys)
	code := e.srv.SetupCode()
	verify := func(typed, remote string) *httptest.ResponseRecorder {
		return e.do(http.MethodPost, "/api/v1/setup/verify-code", nil,
			withHeader(setupCodeHeader, typed), withRemote(remote))
	}
	const early, late = "192.0.2.10:4000", "192.0.2.11:4000"
	wantStatus(t, verify(code, early), http.StatusNoContent)
	if n := e.srv.setupCodeByIP.Len(); n != 1 {
		t.Fatalf("tracked clients after a right code = %d, want 1", n)
	}

	for i := range 10 * maxKeys {
		remote := fmt.Sprintf("[2001:db8:%x::1]:4000", i)
		for range setupCodeMaxPerIP {
			wantError(t, verify("AAAA-AAAA-AAAA", remote), http.StatusForbidden, "setup_code_invalid")
		}
	}
	if n := e.srv.setupCodeByIP.Len(); n != maxKeys {
		t.Fatalf("tracked clients = %d, want %d (a full table)", n, maxKeys)
	}
	for range 3 * setupCodeMaxPerIP {
		wantStatus(t, verify(code, early), http.StatusNoContent)
		wantStatus(t, verify(code, late), http.StatusNoContent)
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/setup", setupBody("admin"), withRemote(late)), http.StatusCreated)
}
