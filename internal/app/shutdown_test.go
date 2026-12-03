package app

import (
	"context"
	"database/sql"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/scheduler"
)

// startRun starts Run on a cancellable context (the signal of a test) and
// returns the cancel function, Run's result, and the address it serves on.
func startRun(t *testing.T, o Options) (cancel context.CancelFunc, done chan error, addr string) {
	t.Helper()
	dir := t.TempDir()
	o.Config = config.Config{
		DataDir: filepath.Join(dir, "data"), MountsDir: filepath.Join(dir, "mnt"), HeavyJobs: 1,
	}
	if err := os.Mkdir(o.Config.MountsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	o.Listener = ln
	o.Logger = slog.New(slog.NewTextHandler(t.Output(), nil))
	o.Version = "test"
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done = make(chan error, 1)
	go func() { done <- Run(ctx, o) }()
	return cancel, done, ln.Addr().String()
}

// startupWait bounds the start of Orrby in the tests of this package: a new
// database runs every migration first, which takes more than the 5 s of
// schedtest.Eventually under -race on a busy CI runner (#337).
const startupWait = time.Minute

// waitServing waits until Orrby answers: it is started, and so are the
// tasks added by afterTasks. The listener accepts connections before that,
// so connecting is not enough.
func waitServing(t *testing.T, addr string) {
	t.Helper()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 5 * time.Second}
	deadline := time.Now().Add(startupWait)
	for {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/healthz", nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp, err := client.Do(req); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for Orrby to answer (%v)", startupWait)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// On the signal the background tasks are cancelled at once, not after the
// HTTP server has drained: a client that keeps a request half sent holds
// the drain for seconds.
func TestSignalCancelsTasksBeforeTheDrainEnds(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	cancel, done, addr := startRun(t, Options{afterTasks: func(sched *scheduler.Scheduler, _ *sql.DB) {
		err := sched.Group("probe").Go("probe", func(ctx context.Context) {
			close(started)
			<-ctx.Done()
			close(cancelled)
		})
		if err != nil {
			t.Error(err)
		}
	}})
	waitServing(t, addr)
	<-started

	// Half a request: the server waits for the rest.
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte("GET /healthz HTTP/1.1\r\nHost: orrby\r\n")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // the server has read it

	cancel()
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("the background tasks were not cancelled by the signal while the server drained")
	}
	select {
	case err := <-done:
		t.Fatalf("Run returned (%v) before the half-sent request was given up: the test proves nothing", err)
	default:
	}
	_ = conn.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(shutdownGrace):
		t.Fatal("Run did not return once the client left")
	}
}

// The order of the stop: the background tasks end before the database
// closes (a task still writing during its stop must find the database).
func TestTasksStopBeforeTheDatabaseCloses(t *testing.T) {
	result := make(chan error, 1)
	started := make(chan struct{})
	cancel, done, addr := startRun(t, Options{afterTasks: func(sched *scheduler.Scheduler, database *sql.DB) {
		err := sched.Group("probe").Go("probe", func(ctx context.Context) {
			close(started)
			<-ctx.Done()
			// A last write while stopping, after a pause: the database is
			// still open only if Stop waits for this task before closing it.
			time.Sleep(150 * time.Millisecond)
			_, err := database.ExecContext(context.Background(), "SELECT 1")
			result <- err
		})
		if err != nil {
			t.Error(err)
		}
	}})
	waitServing(t, addr)
	<-started
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(shutdownGrace):
		t.Fatal("Run did not stop")
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("the task found the database closed: %v", err)
		}
	default:
		t.Fatal("Run returned before the task finished")
	}
}

// A task that ignores its context does not hold the shutdown past the
// bound: the database closes anyway.
func TestStopOfTasksIsBounded(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	t.Cleanup(func() { close(release) })
	cancel, done, addr := startRun(t, Options{tasksWait: 100 * time.Millisecond,
		afterTasks: func(sched *scheduler.Scheduler, _ *sql.DB) {
			if err := sched.Group("probe").Go("stuck", func(context.Context) {
				close(started)
				<-release
			}); err != nil {
				t.Error(err)
			}
		}})
	waitServing(t, addr)
	<-started
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a task that ignores its context held the shutdown")
	}
}
