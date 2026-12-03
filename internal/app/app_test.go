package app

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
)

// SIGTERM stops Orrby within the grace time and leaves no goroutine of
// Orrby running: HTTP server, background tasks, mounted spaces, database.
func TestSIGTERMStopsEverything(t *testing.T) {
	before := orrbyGoroutines()
	dir := t.TempDir()
	cfg := config.Config{
		DataDir: filepath.Join(dir, "data"), MountsDir: filepath.Join(dir, "mnt"), HeavyJobs: 1,
	}
	if err := os.Mkdir(cfg.MountsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	done := make(chan error, 1)
	logger := slog.New(slog.NewTextHandler(t.Output(), nil))
	go func() {
		done <- Run(ctx, Options{Config: cfg, Logger: logger, Version: "test", Listener: ln})
	}()
	// Whatever way the test ends, Run is stopped and has returned: a Run left
	// behind would keep logging into this test and count as a leak of the
	// next test of the package.
	t.Cleanup(func() {
		stop()
		select {
		case err := <-done:
			_ = err // already checked by the test when it got this far
		case <-time.After(shutdownGrace):
		}
	})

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
	// The background tasks are running.
	schedtest.Eventually(t, "the background tasks", func() bool {
		return strings.Contains(allStacks(), "internal/scheduler.(*Group).runEvery")
	})

	start := time.Now()
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(shutdownGrace):
		t.Fatalf("still running %s after SIGTERM", shutdownGrace)
	}
	t.Logf("stopped in %s", time.Since(start))
	var leaked []string
	t.Cleanup(func() {
		if t.Failed() && len(leaked) > 0 {
			t.Log(strings.Join(leaked, "\n\n"))
		}
	})
	schedtest.Eventually(t, "every goroutine of Orrby to end", func() bool {
		leaked = newOrrbyGoroutines(before)
		return len(leaked) == 0
	})
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "orrby.db")); err != nil {
		t.Fatal(err)
	}
}

func allStacks() string {
	buf := make([]byte, 4<<20)
	return string(buf[:runtime.Stack(buf, true)])
}

// orrbyGoroutines returns the goroutines running code of Orrby, leaving out
// the tests themselves, by identifier. Goroutines of earlier tests of the
// package (an addon test, a Run that is still ending) are alive here and may
// end at any time: only the identifiers tell them from the ones the test
// starts.
func orrbyGoroutines() map[int]string {
	found := map[int]string{}
	for g := range strings.SplitSeq(allStacks(), "\n\n") {
		if !strings.Contains(g, "github.com/quelquun667/orrby/") || strings.Contains(g, "testing.tRunner") {
			continue
		}
		var id int
		if _, err := fmt.Sscanf(g, "goroutine %d ", &id); err == nil {
			found[id] = g
		}
	}
	return found
}

// newOrrbyGoroutines returns the stacks of the goroutines of Orrby that are
// running now and were not in before.
func newOrrbyGoroutines(before map[int]string) []string {
	var added []string
	for id, g := range orrbyGoroutines() {
		if _, old := before[id]; !old {
			added = append(added, g)
		}
	}
	return added
}

// A goroutine of Orrby that was already running when the test began does not
// count as a leak, whether it is still running or has ended by the end; only
// one that started after does.
func TestNewOrrbyGoroutinesIgnoresTheOnesAlreadyRunning(t *testing.T) {
	stopOld := make(chan struct{})
	oldDone := make(chan struct{})
	go func() { defer close(oldDone); <-stopOld }()
	var before map[int]string
	schedtest.Eventually(t, "the old goroutine to show", func() bool {
		before = orrbyGoroutines()
		return len(before) > 0
	})
	if got := newOrrbyGoroutines(before); len(got) != 0 {
		t.Fatalf("the running goroutine counted as new: %v", got)
	}
	close(stopOld)
	<-oldDone
	stopNew := make(chan struct{})
	go func() { <-stopNew }()
	schedtest.Eventually(t, "the new goroutine to show", func() bool {
		return len(newOrrbyGoroutines(before)) == 1
	})
	close(stopNew)
	schedtest.Eventually(t, "the new goroutine to end", func() bool {
		return len(newOrrbyGoroutines(before)) == 0
	})
}
