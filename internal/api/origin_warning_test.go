package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// #90: a refusal of checkOrigin may be logged a minute after the last one
// logged, never sooner.
func TestOriginWarnDue(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		last, now time.Time
		want      bool
	}{
		{"none logged yet", time.Time{}, t0, true},
		{"same instant", t0, t0, false},
		{"30 s later", t0, t0.Add(30 * time.Second), false},
		{"59.999 s later", t0, t0.Add(time.Minute - time.Millisecond), false},
		{"a minute later", t0, t0.Add(time.Minute), true},
		{"an hour later", t0, t0.Add(time.Hour), true},
		{"clock gone back", t0, t0.Add(-time.Second), false},
	}
	for _, tt := range tests {
		if got := originWarnDue(tt.last, tt.now); got != tt.want {
			t.Errorf("%s: originWarnDue = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// The warner counts the refusals it does not log, and reports the count on
// the next line it logs, then starts again from 0.
func TestOriginWarnStep(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	st, logIt, n := originWarnStep(originWarnState{}, t0)
	if !logIt || n != 0 {
		t.Fatalf("first refusal: logIt=%v suppressed=%d, want true and 0", logIt, n)
	}
	for i := 1; i <= 3; i++ {
		var l bool
		st, l, _ = originWarnStep(st, t0.Add(time.Duration(i)*10*time.Second))
		if l {
			t.Fatalf("refusal %d s after the line is logged", i*10)
		}
	}
	if st.suppressed != 3 {
		t.Fatalf("suppressed = %d after 3 silent refusals, want 3", st.suppressed)
	}
	st, logIt, n = originWarnStep(st, t0.Add(time.Minute))
	if !logIt || n != 3 {
		t.Fatalf("a minute later: logIt=%v suppressed=%d, want true and 3", logIt, n)
	}
	if st.suppressed != 0 || !st.last.Equal(t0.Add(time.Minute)) {
		t.Fatalf("state after the line = %+v, want the count at 0 and the new time", st)
	}
	_, logIt, n = originWarnStep(st, t0.Add(2*time.Minute))
	if !logIt || n != 0 {
		t.Fatalf("next line with nothing unlogged: logIt=%v suppressed=%d, want true and 0", logIt, n)
	}
}

// A value cut at 255 bytes never ends in half a character.
func TestClipLogKeepsCharacters(t *testing.T) {
	t.Parallel()
	// "é" is 2 bytes: the 255th byte would be the first half of the last one.
	in := strings.Repeat("a", 254) + "é" + "tail"
	got := clipLog(in)
	if want := strings.Repeat("a", 254); got != want {
		t.Errorf("clipLog = %d bytes %q, want 254 letters and no half character", len(got), got[len(got)-3:])
	}
	if !utf8.ValidString(got) {
		t.Error("clipLog returned invalid UTF-8")
	}
	if got := clipLog(strings.Repeat("é", 200)); len(got) != 254 || !utf8.ValidString(got) {
		t.Errorf("200 characters of 2 bytes: %d bytes, valid=%v, want 254 bytes", len(got), utf8.ValidString(got))
	}
	if got := clipLog("short"); got != "short" {
		t.Errorf("clipLog(short) = %q", got)
	}
}

func TestRequestOriginForTheLog(t *testing.T) {
	t.Parallel()
	tests := []struct{ origin, referer, want string }{
		{"http://orrby.home.arpa", "", "http://orrby.home.arpa"},
		{"HTTPS://files.example.com:8443", "", "https://files.example.com:8443"},
		{"", "http://orrby.home.arpa/files/secret-name?token=abc#frag", "http://orrby.home.arpa"},
		{"http://alex:pw@orrby.home.arpa", "", "http://orrby.home.arpa"},
		{"", "", "none"},
		{"null", "", "null"},
		{"not a url", "", "invalid"},
		{"http://" + strings.Repeat("a", 400), "", "http://" + strings.Repeat("a", 248)},
	}
	for _, tt := range tests {
		if got := requestOrigin(tt.origin, tt.referer); got != tt.want {
			t.Errorf("requestOrigin(%q, %q) = %q, want %q", tt.origin, tt.referer, got, tt.want)
		}
	}
}

// originWarning is the line checkOrigin logs on a refusal.
const originWarning = "cross-origin request refused"

// A sign-in behind a proxy that does not pass Host (the Origin is the
// address opened, the Host the proxy's upstream): the answer is the CSRF
// refusal as before, and the log says why and what to set, once a minute
// for the whole server, whatever the requests.
func TestOriginRefusalWarning(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := newEnv(t, func(o *Options) { o.Logger = slog.New(slog.NewTextHandler(&buf, nil)) })
	login := func(opts ...reqOpt) {
		t.Helper()
		d := wantError(t, e.login("nobody", "whatever-password", false, opts...), http.StatusForbidden, "forbidden")
		if d.Message != "Cross-origin request refused." {
			t.Fatalf("message = %q, want the unchanged CSRF refusal", d.Message)
		}
		if d.Reason != "cross_origin" {
			t.Fatalf("reason = %q, want cross_origin", d.Reason)
		}
	}

	// httptest requests have Host example.com.
	login(withHeader("Origin", "http://orrby.home.arpa"))
	out := buf.String()
	if n := strings.Count(out, originWarning); n != 1 {
		t.Fatalf("%d warnings after a refusal, want 1: %s", n, out)
	}
	for _, want := range []string{
		"level=WARN", "ORRBY_BASE_URL", "pass the Host header",
		"origin=http://orrby.home.arpa", "host=example.com", "base_url_set=false", "path=/api/v1/auth/login",
		"suppressed=0", "address bar",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("warning without %q: %s", want, out)
		}
	}

	// Within the minute: other refusals, other origins, other routes; none
	// is logged.
	e.clock = e.clock.Add(30 * time.Second)
	login(withHeader("Origin", "https://evil.example"))
	e.clock = e.clock.Add(29 * time.Second)
	login(withHeader("Origin", "http://orrby.home.arpa"))
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/logout", nil, withHeader("Origin", "https://evil.example")),
		http.StatusForbidden, "forbidden")
	if n := strings.Count(buf.String(), originWarning); n != 1 {
		t.Fatalf("%d warnings within a minute, want 1: %s", n, buf.String())
	}

	// A minute after the first: the next refusal is logged, by its Referer
	// when it has no Origin, without the Referer's path or query.
	e.clock = e.clock.Add(time.Second)
	login(withHeader("Origin", ""), withHeader("Referer", "http://orrby.home.arpa/files/secret-name?token=abc"))
	out = buf.String()
	if n := strings.Count(out, originWarning); n != 2 {
		t.Fatalf("%d warnings a minute later, want 2: %s", n, out)
	}
	// The three refusals of the minute before were not logged: the line says so.
	if !strings.Contains(out, "suppressed=3") {
		t.Errorf("second warning without suppressed=3: %s", out)
	}
	if strings.Contains(out, "secret-name") || strings.Contains(out, "token=abc") {
		t.Errorf("the Referer's path or query is logged: %s", out)
	}

	// An accepted request logs nothing.
	e.clock = e.clock.Add(time.Hour)
	wantError(t, e.login("nobody", "whatever-password", false), http.StatusUnauthorized, "invalid_credentials")
	if n := strings.Count(buf.String(), originWarning); n != 2 {
		t.Errorf("%d warnings after an accepted request, want 2: %s", n, buf.String())
	}
}

// With ORRBY_BASE_URL set, the address opened signs in whatever Host the
// proxy sends, and a refusal says the base URL is set.
func TestOriginRefusalWarningWithBaseURL(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := newEnv(t, func(o *Options) {
		o.Logger = slog.New(slog.NewTextHandler(&buf, nil))
		o.BaseURL = "http://orrby.home.arpa"
	})
	wantError(t, e.login("nobody", "whatever-password", false, withHeader("Origin", "http://orrby.home.arpa")),
		http.StatusUnauthorized, "invalid_credentials")
	if strings.Contains(buf.String(), originWarning) {
		t.Fatalf("warning on an accepted request: %s", buf.String())
	}
	d := wantError(t, e.login("nobody", "whatever-password", false), http.StatusForbidden, "forbidden")
	if d.Message != "Cross-origin request refused." {
		t.Fatalf("message = %q, want the unchanged CSRF refusal", d.Message)
	}
	out := buf.String()
	for _, want := range []string{"origin=http://example.com", "host=example.com", "base_url_set=true"} {
		if !strings.Contains(out, want) {
			t.Errorf("warning without %q: %s", want, out)
		}
	}
}
