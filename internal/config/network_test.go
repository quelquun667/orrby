package config

import "testing"

func TestLoadNetworkSettings(t *testing.T) {
	t.Setenv("ORRBY_MOUNTS_DIR", "")
	t.Setenv("ORRBY_BASE_URL", "")
	t.Setenv("ORRBY_TRUSTED_PROXIES", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.MountsDir != "/mnt" || cfg.BaseURL != "" || len(cfg.TrustedProxies) != 0 {
		t.Errorf("defaults = %q, %q, %v; want /mnt, empty, none", cfg.MountsDir, cfg.BaseURL, cfg.TrustedProxies)
	}

	t.Setenv("ORRBY_MOUNTS_DIR", "/srv/shares/")
	t.Setenv("ORRBY_BASE_URL", "https://files.example.com/")
	t.Setenv("ORRBY_TRUSTED_PROXIES", "10.0.0.0/8, 192.168.1.10")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.MountsDir != "/srv/shares" || cfg.BaseURL != "https://files.example.com" || len(cfg.TrustedProxies) != 2 {
		t.Errorf("got %q, %q, %v", cfg.MountsDir, cfg.BaseURL, cfg.TrustedProxies)
	}

	t.Setenv("ORRBY_BASE_URL", "files.example.com")
	if _, err := Load(); err == nil {
		t.Error("Load() accepted a base URL without a scheme")
	}
	t.Setenv("ORRBY_BASE_URL", "")
	t.Setenv("ORRBY_TRUSTED_PROXIES", "10.0.0.300")
	if _, err := Load(); err == nil {
		t.Error("Load() accepted a bad trusted proxy")
	}
}

func TestParseBaseURL(t *testing.T) {
	good := map[string]string{
		"https://files.example.com":   "https://files.example.com",
		"https://files.example.com/":  "https://files.example.com",
		"http://192.168.1.5:8080":     "http://192.168.1.5:8080",
		"https://[2001:db8::1]:8443/": "https://[2001:db8::1]:8443",
		// Default ports are dropped: browsers leave them out of Origin.
		"https://files.example.com:443": "https://files.example.com",
		"http://192.168.1.5:80":         "http://192.168.1.5",
		"https://[2001:db8::1]:443":     "https://[2001:db8::1]",
		"http://files.example.com:443":  "http://files.example.com:443",
	}
	for in, want := range good {
		if got, err := ParseBaseURL(in); err != nil || got != want {
			t.Errorf("ParseBaseURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"files.example.com", "ftp://x", "https://", "https://x/sub", "https://x?a=1", "https://u:p@x", "https://x#f"} {
		if _, err := ParseBaseURL(in); err == nil {
			t.Errorf("ParseBaseURL(%q) accepted", in)
		}
	}
}

func TestParseTrustedProxies(t *testing.T) {
	got, err := ParseTrustedProxies(" 10.1.2.3/8 ,192.168.1.10,, ::1, ::ffff:172.16.0.1, fd00::/8 ")
	if err != nil {
		t.Fatalf("ParseTrustedProxies() error = %v", err)
	}
	want := []string{"10.0.0.0/8", "192.168.1.10/32", "::1/128", "172.16.0.1/32", "fd00::/8"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Errorf("prefix %d = %s, want %s", i, got[i], want[i])
		}
	}
	for _, in := range []string{"10.0.0.1/33", "nope", "fe80::1%eth0", "10.0.0.0/"} {
		if _, err := ParseTrustedProxies(in); err == nil {
			t.Errorf("ParseTrustedProxies(%q) accepted", in)
		}
	}
}
