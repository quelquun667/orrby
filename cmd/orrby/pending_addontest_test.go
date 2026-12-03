//go:build addontest

package main

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Orrby stopped: install and an erase are saved for the next start, list
// reads the database without writing it, and each start applies the saved
// changes by "pending file uid=<n>", then removes the file.
func TestChangesSavedWhileStopped(t *testing.T) {
	dir, err := os.MkdirTemp("", "orrby")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	_ = ln.Close()
	data := filepath.Join(dir, "data")
	for _, d := range []string{data, filepath.Join(dir, "mnt")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"ORRBY_DATA_DIR=" + data, "ORRBY_PORT=" + port, "ORRBY_MOUNTS_DIR=" + filepath.Join(dir, "mnt")}
	pending := filepath.Join(data, "addons-pending.json")
	uid := "pending file uid=" + strconv.Itoa(os.Geteuid())

	// start runs the server until the socket listens, and returns its stop.
	start := func() (log *syncBuffer, stop func()) {
		server := orrby(t, env)
		log = &syncBuffer{}
		server.Stdout, server.Stderr = log, log
		if err := server.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- server.Wait() }()
		deadline := time.Now().Add(30 * time.Second)
		for !strings.Contains(log.String(), "control socket ready") {
			if time.Now().After(deadline) {
				_ = server.Process.Kill()
				t.Fatalf("no control socket after 30 s; log:\n%s", log.String())
			}
			time.Sleep(50 * time.Millisecond)
		}
		return log, func() {
			_ = server.Process.Signal(syscall.SIGTERM)
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("server: %v; log:\n%s", err, log.String())
				}
			case <-time.After(60 * time.Second):
				_ = server.Process.Kill()
				t.Fatal("the server did not stop")
			}
		}
	}

	code, out, errOut := runOrrby(t, env, "install", "sample")
	if code != 0 || out != "Orrby is not running: the change is saved and will be applied at the next start.\n" {
		t.Fatalf("install while stopped = %d %q %q", code, out, errOut)
	}
	code, out, errOut = runOrrby(t, env, "list")
	if code != 0 || !listedAs(out, "sample", "not added") || !strings.Contains(out, "  orrby install sample (uid ") ||
		!strings.Contains(errOut, "Orrby is not running") {
		t.Fatalf("list while stopped, never started = %d %q %q", code, out, errOut)
	}

	log, stop := start()
	if !strings.Contains(log.String(), `"msg":"pending addon change applied","by":"`+uid+`","change":"install sample"`) {
		t.Fatalf("not applied at the start; log:\n%s", log.String())
	}
	if _, err := os.Lstat(pending); !os.IsNotExist(err) {
		t.Fatalf("pending file after the start: %v", err)
	}
	if code, out, _ := runOrrby(t, env, "list"); code != 0 || !listedAs(out, "sample", "added") {
		t.Fatalf("list after the start = %d %q", code, out)
	}
	stop()

	// Stopped again: list reads the database (no -wal or -shm created), and
	// an erase is saved with the name typed.
	code, out, _ = runOrrby(t, env, "list")
	if code != 0 || !listedAs(out, "sample", "added") {
		t.Fatalf("list while stopped = %d %q", code, out)
	}
	for _, f := range []string{"orrby.db-wal", "orrby.db-shm"} {
		if _, err := os.Lstat(filepath.Join(data, f)); err == nil {
			t.Errorf("%s exists after a list while stopped", f)
		}
	}
	// An erase saved when sample was removed: sample is added now, so the
	// start refuses it, logs it, and erases nothing (#173).
	stale := `{"v":1,"changes":[{"op":"uninstall","id":"sample","erase":true,"confirm":"sample","from":"removed","uid":` +
		strconv.Itoa(os.Geteuid()) + `,"at":"2026-11-18T00:00:00Z"}]}`
	if err := os.WriteFile(pending, []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	log, stop = start()
	if l := log.String(); !strings.Contains(l, `"msg":"pending addon change not applied","by":"`+uid+`","change":"uninstall sample --erase"`) ||
		!strings.Contains(l, "added or removed since the change was chosen") {
		t.Fatalf("a stale erase not refused at the start; log:\n%s", l)
	}
	if code, out, _ := runOrrby(t, env, "list"); code != 0 || !listedAs(out, "sample", "added") {
		t.Fatalf("list after a refused erase = %d %q", code, out)
	}
	stop()

	code, out, _ = runOrrby(t, env, "uninstall", "sample", "--erase", "--confirm", "sample")
	if code != 0 || !strings.Contains(out, "will be counted when it starts") || !strings.Contains(out, "the change is saved") {
		t.Fatalf("erase while stopped = %d %q", code, out)
	}
	if b, err := os.ReadFile(pending); err != nil || !strings.Contains(string(b), `"from": "added"`) { //nolint:gosec // the test's own file
		t.Fatalf("the erase saved without the state read: %s %v", b, err)
	}
	log, stop = start()
	defer stop()
	if !strings.Contains(log.String(), `"msg":"pending addon change applied","by":"`+uid+`","change":"uninstall sample --erase"`) {
		t.Fatalf("erase not applied at the start; log:\n%s", log.String())
	}
	if code, out, _ := runOrrby(t, env, "list"); code != 0 || !listedAs(out, "sample", "not added") {
		t.Fatalf("list after the erase = %d %q", code, out)
	}
}
