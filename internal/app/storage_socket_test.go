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
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/control"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
)

// orrby storage status and orrby storage cancel through the real control
// socket of a running Orrby: the Admin it serves is a control.StorageMover,
// so both answer instead of "the storage move is not available" (a test with
// a fake Admin passed while the real binary refused both).
func TestStorageCommandsThroughTheSocket(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{
		DataDir: filepath.Join(dir, "data"), MountsDir: filepath.Join(dir, "mnt"), HeavyJobs: 1,
	}
	if err := os.MkdirAll(cfg.MountsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{Config: cfg, Logger: slog.New(slog.NewTextHandler(t.Output(), nil)), Version: "test", Listener: ln})
	}()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-done:
			if err != nil {
				t.Logf("orrby stopped: %v", err)
			}
		case <-time.After(shutdownGrace):
		}
	})
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 5 * time.Second}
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

	storage := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := control.Main(append([]string{"storage"}, args...), control.Env{
			DataDir: cfg.DataDir, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Lang: "en",
			Getenv: func(string) string { return "" },
		})
		return code, stdout.String(), stderr.String()
	}

	code, stdout, stderr := storage("status")
	if code != control.ExitOK || strings.TrimSpace(stdout) != "Storage move: no storage move" {
		t.Errorf("orrby storage status: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	code, stdout, stderr = storage("cancel", "--yes")
	if code != control.ExitFailed || !strings.Contains(stderr, "No storage move to cancel") {
		t.Errorf("orrby storage cancel --yes without a move: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	for _, out := range []string{stdout, stderr} {
		if strings.Contains(out, "not available") {
			t.Errorf("the running Orrby does not serve the storage move: %q", out)
		}
	}
}
