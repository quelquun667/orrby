package app

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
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
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
)

func restartConfig(t *testing.T) config.Config {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{DataDir: filepath.Join(dir, "data"), MountsDir: filepath.Join(dir, "mnt"), HeavyJobs: 1}
	if err := os.Mkdir(cfg.MountsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// get answers the body of a GET, "" when Orrby does not answer.
func get(t *testing.T, addr, path string) string {
	t.Helper()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 5 * time.Second}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	return b.String()
}

// A restore done restarts Orrby once in the same process (a new run:
// Recover, then the database), and a signal then stops it for good.
func TestServeRestartsOnceThenStopsOnSignal(t *testing.T) {
	cfg := restartConfig(t)
	var mu sync.Mutex
	var addrs []string
	var recovers int
	var restart func()
	logs := &lockedBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	o := Options{
		Config: cfg, Logger: slog.New(slog.NewTextHandler(logs, nil)), Version: "test",
		listen: func() (net.Listener, error) {
			ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
			if err == nil {
				mu.Lock()
				addrs = append(addrs, ln.Addr().String())
				mu.Unlock()
			}
			return ln, err
		},
		recover: func(string, *slog.Logger) (bool, error) {
			mu.Lock()
			defer mu.Unlock()
			recovers++
			return recovers == 2, nil
		},
		onRestart: func(f func()) {
			mu.Lock()
			restart = f
			mu.Unlock()
		},
	}
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, o) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			_ = err // checked by the test when it got this far
		case <-time.After(shutdownGrace):
		}
	})
	addrOf := func(i int) string {
		mu.Lock()
		defer mu.Unlock()
		if i < len(addrs) {
			return addrs[i]
		}
		return ""
	}
	schedtest.EventuallyWithin(t, "the first run to answer", startupWait, func() bool {
		a := addrOf(0)
		return a != "" && get(t, a, "/healthz") != ""
	})
	mu.Lock()
	restart()
	restart() // twice: one restart
	mu.Unlock()
	schedtest.EventuallyWithin(t, "the second run to answer", startupWait, func() bool {
		a := addrOf(1)
		return a != "" && get(t, a, "/healthz") != ""
	})
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve() = %v", err)
		}
	case <-time.After(shutdownGrace + 5*time.Second):
		t.Fatal("Serve did not stop on the signal")
	}
	mu.Lock()
	defer mu.Unlock()
	if recovers != 2 || len(addrs) != 2 {
		t.Errorf("%d runs (Recover), %d listeners: want 2 and 2", recovers, len(addrs))
	}
	out := logs.String()
	restarting := strings.Index(out, "restarting to open the restored server")
	opened := strings.Index(out, "restored server opened")
	ready := strings.LastIndex(out, "database ready")
	if restarting < 0 || opened < 0 || ready < restarting || opened < ready {
		t.Errorf("logs in the wrong order:\n%s", out)
	}
	if strings.Count(out, "restored server opened") != 1 {
		t.Error("the restore is noted at each start")
	}
}

// A signal without a restore stops Orrby after one run.
func TestServeStopsOnSignal(t *testing.T) {
	cfg := restartConfig(t)
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	runs := 0
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, Options{Config: cfg, Logger: slog.New(slog.DiscardHandler), Version: "test", Listener: ln,
			recover: func(string, *slog.Logger) (bool, error) { runs++; return false, nil }})
	}()
	schedtest.EventuallyWithin(t, "Orrby to answer", startupWait, func() bool {
		return get(t, ln.Addr().String(), "/healthz") != ""
	})
	cancel()
	select {
	case err := <-done:
		if err != nil || runs != 1 {
			t.Errorf("Serve() = %v after %d runs", err, runs)
		}
	case <-time.After(shutdownGrace + 5*time.Second):
		t.Fatal("Serve did not stop")
	}
}

// Recover runs before the database is opened: on a new data folder, there
// is no database yet when it runs, and the one it puts in place is the one
// Orrby opens.
func TestRecoverRunsBeforeTheDatabaseOpens(t *testing.T) {
	cfg := restartConfig(t)
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var sawDB error
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{Config: cfg, Logger: slog.New(slog.DiscardHandler), Version: "test", Listener: ln,
			recover: func(dataDir string, _ *slog.Logger) (bool, error) {
				_, sawDB = os.Stat(cfg.DBPath())
				// Put a "restored" database in place: setup done.
				conn, err := db.Open(filepath.Join(dataDir, "orrby.db"))
				if err != nil {
					return false, err
				}
				defer func() { _ = conn.Close() }()
				if _, err := db.Migrate(context.Background(), conn, filepath.Join(dataDir, "backups"), nil); err != nil {
					return false, err
				}
				_, err = conn.ExecContext(context.Background(), `INSERT INTO settings (key, value) VALUES ('setup_done', 'true')`)
				return true, err
			}})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			_ = err // checked by the test when it got this far
		case <-time.After(shutdownGrace):
		}
	})
	schedtest.EventuallyWithin(t, "Orrby to answer", startupWait, func() bool {
		return get(t, ln.Addr().String(), "/healthz") != ""
	})
	if !errors.Is(sawDB, fs.ErrNotExist) {
		t.Errorf("the database existed when Recover ran: %v", sawDB)
	}
	if got := get(t, ln.Addr().String(), "/api/v1/setup/status"); !strings.Contains(got, `"done":true`) {
		t.Errorf("setup status = %s: the database Recover put in place is not the one opened", got)
	}
}

// A Recover that fails stops the start before the database opens.
func TestRecoverErrorStopsTheStart(t *testing.T) {
	cfg := restartConfig(t)
	boom := errors.New("recover failed")
	err := Run(t.Context(), Options{Config: cfg, Logger: slog.New(slog.DiscardHandler), Version: "test",
		recover: func(string, *slog.Logger) (bool, error) { return false, boom }})
	if !errors.Is(err, boom) {
		t.Errorf("Run() = %v", err)
	}
	if _, err := os.Stat(cfg.DBPath()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the database was opened: %v", err)
	}
}
