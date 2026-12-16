package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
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
	// slowRenew, when set, makes every reading of the clock by renewSetupCode
	// take slowCheck, which gives concurrent requests time to overlap in it
	// (see TestSetupCodeRenewedOnceUnderConcurrency).
	slowRenew atomic.Bool
}

// inRenewSetupCode reports whether the clock is read by renewSetupCode.
func inRenewSetupCode() bool {
	pc, _, _, ok := runtime.Caller(2) // the clock closure, then its caller
	if !ok {
		return false
	}
	return strings.HasSuffix(runtime.FuncForPC(pc).Name(), ".renewSetupCode")
}

// slowCheck is long enough for every request of a concurrent test to be in the
// renewal by the time the first one leaves it, unless a lock holds them back.
const slowCheck = 20 * time.Millisecond

func newExpiringSetup(t *testing.T) *expiringSetup {
	t.Helper()
	x := &expiringSetup{testEnv: newEnv(t), clock: time.Now()}
	x.srv.now = func() time.Time {
		if x.slowRenew.Load() && inRenewSetupCode() {
			time.Sleep(slowCheck)
		}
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

	x.wait(61 * time.Minute) // 61 minutes after the last use, at 59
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
	const client = "192.0.2.10:4000"
	wantExpired(t, x.verify("AAAA-AAAA-AAAA", client))
	if got := x.lines(); len(got) != 2 {
		t.Fatalf("printed = %q, want one new line", got)
	}
	// That wrong code stays counted: it is neither the replaced code nor the
	// new one, so one try fewer is left before the limiter answers 429.
	for range setupCodeMaxPerIP - 1 {
		wantError(t, x.verify("AAAA-AAAA-AAAA", client), http.StatusForbidden, "setup_code_invalid")
	}
	wantError(t, x.verify("AAAA-AAAA-AAAA", client), http.StatusTooManyRequests, "rate_limited")
}

// Requests that come together after the hour draw a single new code.
func TestSetupCodeRenewedOnceUnderConcurrency(t *testing.T) {
	x := newExpiringSetup(t)
	old := x.srv.SetupCode()
	x.wait(61 * time.Minute)
	x.slowRenew.Store(true) // every reading of the clock by the renewal lasts: with no lock, requests overlap in it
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

// The replaced code gives its count back like a right one: an installer whose
// browser, or second tab, keeps sending it is never locked out of the new code.
func TestSetupCodeReplacedCodeIsNotCounted(t *testing.T) {
	x := newExpiringSetup(t)
	const client = "192.0.2.10:4000"
	old := x.srv.SetupCode()
	x.wait(61 * time.Minute)
	wantExpired(t, x.verify(old, client)) // renews the code
	fresh := x.srv.SetupCode()
	for range setupCodeMaxPerIP {
		wantExpired(t, x.verify(old, client))
	}
	wantStatus(t, x.verify(fresh, client), http.StatusNoContent)
}

// The hour counts from the last request that sent the right code, not only
// from the line Orrby printed: a long upload keeps its code alive with every
// PATCH.
func TestSetupCodeHourStartsAgainWithEachRightCode(t *testing.T) {
	x := newExpiringSetup(t)
	const client = "192.0.2.10:4000"
	code := x.srv.SetupCode()

	x.wait(50 * time.Minute)
	wantStatus(t, x.verify(code, client), http.StatusNoContent)
	x.wait(50 * time.Minute) // 100 minutes after the line, 50 after the last use
	wantStatus(t, x.verify(code, client), http.StatusNoContent)
	if got := x.lines(); len(got) != 1 {
		t.Fatalf("printed = %q, want the startup line only", got)
	}

	// A wrong code does not start the hour again: only the right one does.
	x.wait(59 * time.Minute)
	wantError(t, x.verify("AAAA-AAAA-AAAA", client), http.StatusForbidden, "setup_code_invalid")
	x.wait(2 * time.Minute) // 61 minutes after the last right code
	wantExpired(t, x.verify(code, client))
	if got := x.lines(); len(got) != 2 {
		t.Fatalf("printed = %q, want one new line", got)
	}
}

// While a restore download from a bucket runs, the code does not expire, and
// its hour starts again when the download ends, with no request in between.
func TestSetupCodeDoesNotExpireDuringARestoreDownload(t *testing.T) {
	re, f := s3Env(t)
	f.put(goodBackup, "good", "etag-1")
	f.stall, f.stallAfter = true, 1
	wantStatus(t, re.download(goodBackup), http.StatusAccepted)
	<-f.stalled
	code := re.srv.SetupCode()

	re.clock = re.clock.Add(2 * time.Hour)
	wantStatus(t, re.do(http.MethodGet, "/api/v1/setup/restore", nil), http.StatusOK)
	if got := re.srv.SetupCode(); got != code {
		t.Fatalf("the code was replaced during a download: %q, want %q", got, code)
	}

	// The download ends two hours after the last request.
	re.clock = re.clock.Add(2 * time.Hour)
	re.srv.stopDownload("")
	re.srv.setupMu.Lock()
	at := re.srv.setupCodeAt
	re.srv.setupMu.Unlock()
	if !at.Equal(re.clock) {
		t.Fatalf("the hour started again at %v, want the end of the download, %v", at, re.clock)
	}
	re.clock = re.clock.Add(59 * time.Minute)
	wantStatus(t, re.do(http.MethodGet, "/api/v1/setup/restore", nil), http.StatusOK)
	re.clock = re.clock.Add(61 * time.Minute)
	wantExpired(t, re.do(http.MethodGet, "/api/v1/setup/restore", nil))
}

// During a restore download, a wrong code and a request with no code at all
// do not start the hour again: the code is returned as it is, setupCodeAt
// stays where it was, and the end of the download starts the hour.
func TestSetupCodeWrongCodeDuringADownloadKeepsTheHour(t *testing.T) {
	re, f := s3Env(t)
	f.put(goodBackup, "good", "etag-1")
	f.stall, f.stallAfter = true, 1
	wantStatus(t, re.download(goodBackup), http.StatusAccepted)
	<-f.stalled
	code := re.srv.SetupCode()
	hour := func() time.Time {
		re.srv.setupMu.Lock()
		defer re.srv.setupMu.Unlock()
		return re.srv.setupCodeAt
	}
	before := hour()

	re.clock = re.clock.Add(90 * time.Minute)
	wantError(t, re.do(http.MethodGet, "/api/v1/setup/restore", nil, withHeader(setupCodeHeader, "AAAA-AAAA-AAAA")),
		http.StatusForbidden, "setup_code_invalid")
	wantError(t, re.do(http.MethodGet, "/api/v1/setup/restore", nil, withHeader(setupCodeHeader, "")),
		http.StatusForbidden, "setup_code_invalid")
	if got := hour(); !got.Equal(before) {
		t.Fatalf("a wrong code or none moved setupCodeAt to %v, want %v", got, before)
	}
	if got := re.srv.SetupCode(); got != code {
		t.Fatalf("the code was replaced during a download: %q, want %q", got, code)
	}

	// The download ends: the hour starts from there, with no request.
	re.srv.stopDownload("")
	if got := hour(); !got.Equal(re.clock) {
		t.Fatalf("the hour started again at %v, want the end of the download, %v", got, re.clock)
	}
}

// The end of a restore download starts the code's hour before the download
// stops counting as running: a request right after it, two hours after the
// last right code, still gets the same code and no "expired".
func TestSetupCodeHourStartsBeforeTheDownloadIsOver(t *testing.T) {
	re, f := s3Env(t)
	f.put(goodBackup, "good", "etag-1")
	f.stall, f.stallAfter = true, 1
	wantStatus(t, re.download(goodBackup), http.StatusAccepted)
	<-f.stalled
	code := re.srv.SetupCode()

	re.clock = re.clock.Add(2 * time.Hour)
	var got string
	var expired bool
	re.srv.testHookDownloadSettled = func() {
		var err error
		got, expired, err = re.srv.renewSetupCode()
		if err != nil {
			t.Error(err)
		}
	}
	re.srv.stopDownload("")
	if expired || got != code {
		t.Fatalf("a request right after the download renewed the code: %q (expired %v), want %q kept", got, expired, code)
	}
}
