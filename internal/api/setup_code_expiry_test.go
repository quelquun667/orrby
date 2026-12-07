package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// expiringSetup is an env whose clock the test moves and whose printed setup
// codes it records, the startup one first.
type expiringSetup struct {
	*testEnv
	mu      sync.Mutex
	clock   time.Time
	printed []string
}

func newExpiringSetup(t *testing.T) *expiringSetup {
	t.Helper()
	x := &expiringSetup{testEnv: newEnv(t), clock: time.Now()}
	x.srv.now = func() time.Time {
		x.mu.Lock()
		defer x.mu.Unlock()
		return x.clock
	}
	x.srv.printSetupCode = func(code string) {
		x.mu.Lock()
		defer x.mu.Unlock()
		x.printed = append(x.printed, code)
	}
	x.srv.PrintSetupCode()
	return x
}

func (x *expiringSetup) wait(d time.Duration) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.clock = x.clock.Add(d)
}

func (x *expiringSetup) lines() []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return append([]string(nil), x.printed...)
}

func (x *expiringSetup) verify(typed, remote string) *httptest.ResponseRecorder {
	return x.do(http.MethodPost, "/api/v1/setup/verify-code", nil,
		withHeader(setupCodeHeader, typed), withRemote(remote))
}

func wantExpired(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	body := rec.Body.String() // wantError reads the body
	wantError(t, rec, http.StatusForbidden, "setup_code_expired")
	const text = "The setup code has expired. Orrby printed a new one in its logs."
	if !strings.Contains(body, text) {
		t.Errorf("body = %s, want the message %q", body, text)
	}
}

// The code is good for an hour after it was printed. The next request after
// that, right code or not, draws a new one, prints it once, and hears 403
// setup_code_expired; the new code then works and the old one never again.
func TestSetupCodeExpiresAfterOneHour(t *testing.T) {
	x := newExpiringSetup(t)
	const client = "192.0.2.10:4000"
	old := x.srv.SetupCode()
	if got := x.lines(); len(got) != 1 || got[0] != old {
		t.Fatalf("printed at startup = %q, want [%s]", got, old)
	}

	x.wait(59 * time.Minute)
	wantStatus(t, x.verify(old, client), http.StatusNoContent)

	x.wait(2 * time.Minute) // 61 minutes
	wantExpired(t, x.verify(old, client))
	lines := x.lines()
	fresh := x.srv.SetupCode()
	if len(lines) != 2 || lines[1] != fresh || fresh == old || fresh == "" {
		t.Fatalf("printed = %q, code in force %q: want one new line with a new code", lines, fresh)
	}

	wantExpired(t, x.verify(old, client))
	wantStatus(t, x.verify(fresh, client), http.StatusNoContent)
	if got := x.lines(); len(got) != 2 {
		t.Fatalf("printed = %q, want no other line: the new code is not expired", got)
	}
	wantError(t, x.do(http.MethodPost, "/api/v1/setup", setupBody("admin"),
		withHeader(setupCodeHeader, old), withRemote(client)), http.StatusForbidden, "setup_code_expired")
	wantStatus(t, x.do(http.MethodPost, "/api/v1/setup", setupBody("admin"),
		withHeader(setupCodeHeader, fresh), withRemote(client)), http.StatusCreated)
	if got := x.srv.SetupCode(); got != "" {
		t.Errorf("SetupCode() after setup = %q, want empty", got)
	}
}

// An idle instance prints nothing: the code is renewed by a request only.
func TestSetupCodeNotRenewedWithoutRequest(t *testing.T) {
	x := newExpiringSetup(t)
	old := x.srv.SetupCode()
	x.wait(5 * time.Hour)
	if got := x.lines(); len(got) != 1 {
		t.Fatalf("printed = %q, want the startup line only", got)
	}
	if got := x.srv.SetupCode(); got != old {
		t.Fatalf("SetupCode() = %q, want %q until a request comes", got, old)
	}
	// A wrong code renews it too, and is answered "expired".
	wantExpired(t, x.verify("AAAA-AAAA-AAAA", "192.0.2.10:4000"))
	if got := x.lines(); len(got) != 2 {
		t.Fatalf("printed = %q, want one new line", got)
	}
}

// Requests that come together after the hour draw a single new code.
func TestSetupCodeRenewedOnceUnderConcurrency(t *testing.T) {
	x := newExpiringSetup(t)
	old := x.srv.SetupCode()
	x.wait(61 * time.Minute)
	const n = 24
	answers := make([]string, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/setup/verify-code", nil)
			r.Header.Set("Origin", testOrigin)
			r.Header.Set(setupCodeHeader, old)
			r.RemoteAddr = fmt.Sprintf("192.0.2.%d:4000", 10+i)
			rec := httptest.NewRecorder()
			x.h.ServeHTTP(rec, r)
			answers[i] = fmt.Sprintf("%d %s", rec.Code, rec.Body.String())
		})
	}
	wg.Wait()
	for i, got := range answers {
		if !strings.HasPrefix(got, "403 ") || !strings.Contains(got, `"setup_code_expired"`) {
			t.Errorf("request %d = %s, want 403 setup_code_expired", i, got)
		}
	}
	if got := x.lines(); len(got) != 2 {
		t.Fatalf("printed %d lines (%q), want 2: the startup one and one renewal", len(got), got)
	}
}

// A renewal leaves the limiter on wrong codes as it was: a client one wrong
// code away from the limit stays there.
func TestSetupCodeRenewalKeepsTheLimiter(t *testing.T) {
	x := newExpiringSetup(t)
	const client, other = "192.0.2.10:4000", "192.0.2.11:4000"
	for range setupCodeMaxPerIP - 1 {
		wantError(t, x.verify("AAAA-AAAA-AAAA", client), http.StatusForbidden, "setup_code_invalid")
	}
	x.wait(61 * time.Minute)
	wantExpired(t, x.verify(x.srv.SetupCode(), other))
	fresh := x.srv.SetupCode()
	wantError(t, x.verify("AAAA-AAAA-AAAA", client), http.StatusForbidden, "setup_code_invalid")
	wantError(t, x.verify(fresh, client), http.StatusTooManyRequests, "rate_limited")
	// The other client sent the expired code, not a wrong one: not counted.
	for range setupCodeMaxPerIP {
		wantStatus(t, x.verify(fresh, other), http.StatusNoContent)
	}
}
