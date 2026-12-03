package main

import (
	"bytes"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// TestMain runs main() instead of the tests when the test binary is started
// by the tests below as the orrby binary.
func TestMain(m *testing.M) {
	if os.Getenv("ORRBY_TEST_RUN_MAIN") == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// orrby is this test binary run as `orrby <args>` with env.
func orrby(t *testing.T, env []string, args ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, args...) //nolint:gosec // the test binary itself
	cmd.Env = append(os.Environ(), append([]string{"ORRBY_TEST_RUN_MAIN=1", "LANG=C", "LC_ALL=", "LC_MESSAGES="}, env...)...)
	return cmd
}

// runOrrby runs `orrby <args>` to its end.
func runOrrby(t *testing.T, env []string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	cmd := orrby(t, env, args...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), out.String(), errOut.String()
}

// The binary with its control socket: not running, then a server and the
// commands against it (with the sample addon when built with addontest),
// then stopped.
func TestCommandsAgainstTheBinary(t *testing.T) {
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
	if err := os.Mkdir(filepath.Join(dir, "mnt"), 0o700); err != nil {
		t.Fatal(err)
	}
	env := []string{"ORRBY_DATA_DIR=" + filepath.Join(dir, "data"), "ORRBY_PORT=" + port,
		"ORRBY_MOUNTS_DIR=" + filepath.Join(dir, "mnt")}
	sock := filepath.Join(dir, "data", "run", "orrby.sock")

	// Stopped, `orrby list` is not an error: it says so and lists the states
	// the database kept (#119).
	code, _, errOut := runOrrby(t, env, "list")
	if code != 0 || !strings.HasPrefix(errOut, "Orrby is not running: the states below") {
		t.Fatalf("list before the start = %d %q", code, errOut)
	}

	server := orrby(t, env)
	var log syncBuffer
	server.Stdout, server.Stderr = &log, &log
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- server.Wait() }()
	t.Cleanup(func() {
		if server.ProcessState == nil {
			_ = server.Process.Kill()
			if err := <-done; err != nil {
				t.Logf("server killed: %v", err)
			}
		}
	})
	deadline := time.Now().Add(30 * time.Second)
	for !strings.Contains(log.String(), "control socket ready") {
		if time.Now().After(deadline) {
			t.Fatalf("no control socket after 30 s; log:\n%s", log.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	fi, err := os.Lstat(sock)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket: %v %v, want 0600", fi, err)
	}

	code, out, errOut := runOrrby(t, env, "list")
	if code != 0 || (!strings.Contains(out, "No component in this build.") && !strings.Contains(out, "COMPONENT")) {
		t.Fatalf("list = %d %q %q", code, out, errOut)
	}
	if sampleBuilt {
		sampleCommands(t, env, dir, &log)
	}

	if err := server.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("server: %v; log:\n%s", err, log.String())
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the server did not stop")
	}
	if _, err := os.Lstat(sock); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("socket after the stop: %v", err)
	}
	if code, _, errOut := runOrrby(t, env, "list"); code != 0 || !strings.HasPrefix(errOut, "Orrby is not running: the states below") {
		t.Errorf("list after the stop = %d %q", code, errOut)
	}
}

func TestUsageAndHelp(t *testing.T) {
	env := []string{"ORRBY_DATA_DIR=/nonexistent-orrby"}
	if code, out, _ := runOrrby(t, env, "--help"); code != 0 || !strings.Contains(out, "orrby install <name>") {
		t.Errorf("--help = %d %q", code, out)
	}
	if code, _, errOut := runOrrby(t, env, "serve"); code != 2 || !strings.Contains(errOut, `Unknown command "serve"`) {
		t.Errorf("serve = %d %q", code, errOut)
	}
	if code, _, errOut := runOrrby(t, append(env, "LANG=fr_FR.UTF-8"), "list"); code != 0 || !strings.HasPrefix(errOut, "Orrby n'est pas en marche : voici les états") {
		t.Errorf("list in French = %d %q", code, errOut)
	}
}
