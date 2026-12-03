package app

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
)

// lockedBuffer is a log destination written by several goroutines.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// Orrby without the Tools container (no ORRBY_TOOLS_LISTEN: the binary with
// systemd, which has no /tools-secret folder, or Docker without the outils
// profile) starts and stops without one error line, and writes no shared
// secret, even with a secret file in its configuration.
func TestRunWithoutToolsWritesNoSecretAndLogsNoError(t *testing.T) {
	dir := t.TempDir()
	secretDir := filepath.Join(dir, "tools-secret") // missing, as on systemd
	cfg := config.Config{
		DataDir: filepath.Join(dir, "data"), MountsDir: filepath.Join(dir, "mnt"), HeavyJobs: 1,
		ToolsSecretFile: filepath.Join(secretDir, "secret"),
	}
	if err := os.Mkdir(cfg.MountsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var logs lockedBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{Config: cfg, Logger: logger, Version: "test", Listener: ln})
	}()

	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 5 * time.Second}
	// Adapted (#337): the start is not what this test checks; a loaded
	// CI runner took more than 5 s (startupWait, as in shutdown_test.go).
	schedtest.EventuallyWithin(t, "Orrby to answer", startupWait, func() bool {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String()+"/healthz", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(shutdownGrace):
		t.Fatalf("still running %s after the cancel", shutdownGrace)
	}

	if _, err := os.Stat(secretDir); !os.IsNotExist(err) {
		t.Errorf("without the Tools service the secret's folder exists (%v)", err)
	}
	out := logs.String()
	if strings.Contains(out, `"level":"ERROR"`) {
		t.Errorf("an error line without the Tools service:\n%s", out)
	}
	if strings.Contains(out, "shared secret") {
		t.Errorf("a line about the shared secret without the Tools service:\n%s", out)
	}
}
