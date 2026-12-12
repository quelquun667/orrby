package api

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

// SameOrigin, the addons' check of a WebSocket upgrade, follows the rule
// of the changes: ORRBY_BASE_URL when set (the Host is then ignored), and
// X-Forwarded-Host only from a trusted proxy.
func TestSameOrigin(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	cases := []struct {
		name, base, remote, host, fwd, origin string
		want                                  bool
	}{
		{"same host", "", "192.0.2.1:5", "orrby.lan", "", "http://orrby.lan", true},
		{"no origin", "", "192.0.2.1:5", "orrby.lan", "", "", false},
		{"another site", "", "192.0.2.1:5", "orrby.lan", "", "https://evil.example", false},
		{"forwarded host from anyone", "", "192.0.2.1:5", "orrby.lan", "evil.example", "https://evil.example", false},
		{"forwarded host from a trusted proxy", "", "10.0.0.2:5", "backend:8080", "files.example", "https://files.example", true},
		{"first of several forwarded hosts", "", "10.0.0.2:5", "backend:8080", "files.example, other", "https://files.example", true},
		{"trusted proxy, the Host is not the origin then", "", "10.0.0.2:5", "files.example", "other.example", "https://files.example", false},
		{"base URL", "https://files.example", "192.0.2.1:5", "anything", "", "https://files.example", true},
		{"base URL, Origin on the Host", "https://files.example", "192.0.2.1:5", "evil.example", "", "https://evil.example", false},
		{"base URL, forwarded host from a trusted proxy", "https://files.example", "10.0.0.2:5", "x", "evil.example", "https://evil.example", false},
		{"base URL, downgrade", "https://files.example", "192.0.2.1:5", "files.example", "", "http://files.example", false},
	}
	for _, c := range cases {
		s := &Server{envBaseURL: c.base, trusted: trusted}
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/v1/addons/devices/ws", nil)
		r.RemoteAddr, r.Host = c.remote, c.host
		if c.fwd != "" {
			r.Header.Set("X-Forwarded-Host", c.fwd)
		}
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if got := s.SameOrigin(r); got != c.want {
			t.Errorf("%s: SameOrigin = %v, want %v", c.name, got, c.want)
		}
	}
}
