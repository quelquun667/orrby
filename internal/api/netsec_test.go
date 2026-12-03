package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"testing/fstest"
)

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	tests := []struct {
		name, remote string
		xff          []string
		trusted      []netip.Prefix
		want         string
	}{
		{"no proxy", "203.0.113.5:1234", nil, nil, "203.0.113.5"},
		{"no proxy ignores XFF", "203.0.113.5:1234", []string{"1.2.3.4"}, nil, "203.0.113.5"},
		{"untrusted peer ignores XFF", "203.0.113.5:1234", []string{"1.2.3.4"}, trusted, "203.0.113.5"},
		{"IPv6 peer", "[2001:db8::7]:443", nil, nil, "2001:db8::7"},
		{"mapped IPv4 peer", "[::ffff:192.0.2.1]:80", nil, nil, "192.0.2.1"},
		{"trusted proxy", "10.0.0.2:1234", []string{"198.51.100.4"}, trusted, "198.51.100.4"},
		{"right-most untrusted hop", "10.0.0.2:1234", []string{"1.2.3.4, 198.51.100.4, 10.0.0.9"}, trusted, "198.51.100.4"},
		{"several headers", "10.0.0.2:1234", []string{"1.2.3.4", "198.51.100.4"}, trusted, "198.51.100.4"},
		{"all hops trusted", "10.0.0.2:1234", []string{"10.0.0.7"}, trusted, "10.0.0.7"},
		{"no XFF from proxy", "10.0.0.2:1234", nil, trusted, "10.0.0.2"},
		{"malformed hop", "10.0.0.2:1234", []string{"1.2.3.4, junk, 10.0.0.9"}, trusted, "10.0.0.9"},
		{"IPv6 proxy", "[::1]:8080", []string{"2001:db8::1"}, trusted, "2001:db8::1"},
		{"hop with port", "10.0.0.2:1234", []string{"198.51.100.4:5555"}, trusted, "198.51.100.4"},
		{"IPv6 hop with port", "10.0.0.2:1234", []string{"[2001:db8::1]:443"}, trusted, "2001:db8::1"},
		{"trusted hop with port", "10.0.0.2:1234", []string{"198.51.100.4, 10.0.0.9:80"}, trusted, "198.51.100.4"},
		{"mapped hop with port", "10.0.0.2:1234", []string{"[::ffff:198.51.100.4]:80"}, trusted, "198.51.100.4"},
		{"unclosed bracket", "10.0.0.2:1234", []string{"[2001:db8::1:443"}, trusted, "10.0.0.2"},
		{"empty port", "10.0.0.2:1234", []string{"198.51.100.4:"}, trusted, "10.0.0.2"},
		{"bare address", "203.0.113.5", nil, nil, "203.0.113.5"},
		{"unparsable peer", "pipe", nil, trusted, "pipe"},
	}
	for _, tt := range tests {
		if got := clientIP(tt.remote, tt.xff, tt.trusted); got != tt.want {
			t.Errorf("%s: clientIP() = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestForwardedForWarning(t *testing.T) {
	var buf bytes.Buffer
	e := newEnv(t, func(o *Options) {
		o.Logger = slog.New(slog.NewTextHandler(&buf, nil))
		o.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	})
	login := func(opts ...reqOpt) { e.login("nobody", "whatever-password", false, opts...) }
	login(withRemote("10.0.0.2:5000"), withHeader("X-Forwarded-For", "203.0.113.9"))
	login(withRemote("203.0.113.9:5000"))
	if strings.Contains(buf.String(), "ORRBY_TRUSTED_PROXIES") {
		t.Fatalf("warning without an untrusted X-Forwarded-For: %s", buf.String())
	}
	for range 3 {
		login(withRemote("203.0.113.9:5000"), withHeader("X-Forwarded-For", "198.51.100.1"))
	}
	if n := strings.Count(buf.String(), "ORRBY_TRUSTED_PROXIES"); n != 1 {
		t.Errorf("%d warnings, want 1: %s", n, buf.String())
	}
}

func TestOriginAllowed(t *testing.T) {
	const host, base = "orrby.lan:8080", "https://files.example.com"
	type tc struct {
		origin, referer string
		want            bool
	}
	// Without a base URL: the request's host.
	for _, tt := range []tc{
		{"http://orrby.lan:8080", "", true},
		{"https://orrby.lan:8080", "", true},
		{"http://ORRBY.lan:8080", "", true},
		{"", "http://orrby.lan:8080/admin/users?x=1", true},
		{"", "", false},
		{"null", "http://orrby.lan:8080/", false},
		{"http://orrby.lan", "", false},
		{"http://orrby.lan:8080.evil.example", "", false},
		{"https://files.example.com", "", false},
		{"https://evil.example", "http://orrby.lan:8080/", false},
		{"", "https://evil.example/?http://orrby.lan:8080", false},
		{"ftp://orrby.lan:8080", "", false},
		{"http://user@orrby.lan:8080", "", false},
		{"orrby.lan:8080", "", false},
	} {
		if got := originAllowed(tt.origin, tt.referer, host, ""); got != tt.want {
			t.Errorf("no base URL: originAllowed(%q, %q) = %v, want %v", tt.origin, tt.referer, got, tt.want)
		}
	}
	// With a base URL: its origin only, whatever the Host header says.
	for _, tt := range []tc{
		{"https://files.example.com", "", true},
		{"https://FILES.example.com", "", true},
		{"", "https://files.example.com/login", true},
		{"http://orrby.lan:8080", "", false},
		{"https://orrby.lan:8080", "", false},
		{"", "http://orrby.lan:8080/admin/users", false},
		{"http://files.example.com", "", false}, // base URL is https
		{"https://files.example.com:8443", "", false},
		{"https://files.example.com.evil.example", "", false},
		{"", "", false},
	} {
		if got := originAllowed(tt.origin, tt.referer, host, base); got != tt.want {
			t.Errorf("base URL: originAllowed(%q, %q) = %v, want %v", tt.origin, tt.referer, got, tt.want)
		}
	}
	// An http base URL behind a TLS proxy: the browser sends an https Origin.
	// The upgrade is accepted; another host or a downgrade is not.
	const httpBase = "http://files.example.com"
	for _, tt := range []tc{
		{"http://files.example.com", "", true},
		{"https://files.example.com", "", true},
		{"https://evil.example", "", false},
	} {
		if got := originAllowed(tt.origin, tt.referer, host, httpBase); got != tt.want {
			t.Errorf("http base URL: originAllowed(%q, %q) = %v, want %v", tt.origin, tt.referer, got, tt.want)
		}
	}
	// A Host header that matches the Origin does not help.
	if originAllowed("https://evil.example", "", "evil.example", base) {
		t.Error("a matching Host and Origin passed although they differ from the base URL")
	}
}

func TestContentSecurityPolicy(t *testing.T) {
	boot := "\n\t\t\t\t{ kit.start(); }\n\t\t\t"
	sum := sha256.Sum256([]byte(boot))
	bootHash := "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
	shell := "<!doctype html><script src=\"/theme-init.js\"></script>" +
		"<div style=\"display: contents\"><script>" + boot + "</script></div>"
	h := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), fstest.MapFS{
		"200.html": {Data: []byte(shell)},
		"app.js":   {Data: []byte("x")},
	})

	rec := serve(t, h, http.MethodGet, "/files")
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{
		"default-src 'self'", "script-src 'self' '" + bootHash + "';", "style-src 'self';",
		"object-src 'none'", "base-uri 'none'", "frame-ancestors 'none'", "img-src 'self' data: blob:",
	} {
		if !strings.Contains(csp, want) {
			t.Errorf("shell CSP %q lacks %q", csp, want)
		}
	}
	if strings.Contains(csp, "unsafe-eval") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Errorf("shell CSP allows unsafe scripts: %q", csp)
	}

	for _, target := range []string{"/app.js", "/healthz", "/api/v1/nope"} {
		rec := serve(t, h, http.MethodGet, target)
		if got := rec.Header().Get("Content-Security-Policy"); !strings.Contains(got, "script-src 'self';") {
			t.Errorf("%s CSP = %q, want scripts from 'self' only", target, got)
		}
	}
}

func TestInlineScriptHashes(t *testing.T) {
	page := []byte(`<script src="/a.js"></script><SCRIPT type="module">one</SCRIPT><script>two</script><script async src=x></script>`)
	got := inlineScriptHashes(page)
	if len(got) != 2 {
		t.Fatalf("hashes = %v, want 2", got)
	}
	sum := sha256.Sum256([]byte("two"))
	if got[1] != "sha256-"+base64.StdEncoding.EncodeToString(sum[:]) {
		t.Errorf("hash = %q", got[1])
	}
}
