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

// An Orrby that runs without its control socket (here a file that is not
// a socket takes its place; a filesystem without sockets, or a run
// directory left by root, does the same) is still running: a command must
// not save a change for "the next start", which could come weeks later
// and erase what was added meanwhile, and list must not read the live
// database as a stopped one.
func TestRunningWithoutSocketSavesNothing(t *testing.T) {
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
	for _, d := range []string{data, filepath.Join(data, "run"), filepath.Join(dir, "mnt")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(data, "run", "orrby.sock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{"ORRBY_DATA_DIR=" + data, "ORRBY_PORT=" + port, "ORRBY_MOUNTS_DIR=" + filepath.Join(dir, "mnt")}

	server := orrby(t, env)
	log := &syncBuffer{}
	server.Stdout, server.Stderr = log, log
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- server.Wait() }()
	defer func() {
		_ = server.Process.Signal(syscall.SIGTERM)
		select {
		case err := <-done:
			if err != nil {
				t.Logf("server: %v", err)
			}
		case <-time.After(60 * time.Second):
			_ = server.Process.Kill()
			t.Error("the server did not stop")
		}
	}()
	deadline := time.Now().Add(30 * time.Second)
	for !strings.Contains(log.String(), "control socket not started") {
		if time.Now().After(deadline) {
			t.Fatalf("the socket did not fail after 30 s; log:\n%s", log.String())
		}
		time.Sleep(50 * time.Millisecond)
	}

	for _, args := range [][]string{
		{"uninstall", "sample", "--erase", "--confirm", "sample"},
		{"install", "sample"},
	} {
		code, out, errOut := runOrrby(t, env, args...)
		if code != 1 || strings.Contains(out, "saved") || !strings.Contains(errOut, "its control socket") {
			t.Errorf("%q with Orrby running without its socket = %d %q %q", args, code, out, errOut)
		}
	}
	if _, err := os.Lstat(filepath.Join(data, "addons-pending.json")); !os.IsNotExist(err) {
		t.Errorf("a change was saved for the next start although Orrby runs: %v", err)
	}
	code, out, errOut := runOrrby(t, env, "list")
	if code != 1 || strings.Contains(errOut, "not running") || !strings.Contains(errOut, "its control socket") {
		t.Errorf("list with Orrby running without its socket = %d %q %q", code, out, errOut)
	}
}
