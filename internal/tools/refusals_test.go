package tools

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// lockedBuffer is a log that the proxy's goroutines write to.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) count(s string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Count(l.b.String(), s)
}

// A program, or a caller without the secret, can repeat a refusal at will:
// the log gets one line per reason, not one per request (security review of
// 2026-11-18).
func TestRepeatedRefusalsAreGroupedInTheLog(t *testing.T) {
	var logs lockedBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	s, err := New(Config{FFmpeg: "a", FFprobe: "b", Allow: []string{allowedHost}, MaxJobs: 1, Timeout: 5 * time.Second, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	raw, stop, err := s.startProxy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	pu, _ := url.Parse(raw)
	good := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}, Timeout: 5 * time.Second}
	wu := *pu
	wu.User = url.UserPassword(proxyUser, "wrong")
	wrong := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(&wu)}, Timeout: 5 * time.Second}
	for range 30 {
		if code, _, _ := get(t, good, "http://other-host:9/x.mp4"); code != http.StatusForbidden {
			t.Fatalf("a host that is not allowed: %d", code)
		}
		if code, _, _ := get(t, wrong, "http://"+allowedHost+"/x.mp4"); code != http.StatusProxyAuthRequired {
			t.Fatalf("a wrong credential: %d", code)
		}
	}
	if n := logs.count("tools proxy refused a request"); n != 2 {
		t.Errorf("%d log lines for 60 refusals of 2 reasons, want 2", n)
	}

	secretFile := t.TempDir() + "/secret"
	if _, err := WriteSecret(secretFile); err != nil {
		t.Fatal(err)
	}
	ts := newServer(t, "unused", "unused", func(c *Config) { c.SecretFile, c.Logger = secretFile, logger })
	for range 30 {
		if code, _ := postWith(t, ts.URL, "Bearer nope"); code != http.StatusUnauthorized {
			t.Fatalf("a wrong secret: %d", code)
		}
	}
	if n := logs.count("a job request was refused"); n != 1 {
		t.Errorf("%d log lines for 30 jobs without the secret, want 1", n)
	}
}
