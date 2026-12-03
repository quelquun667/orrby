//go:build linux

package control

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A running Orrby keeps the lock of its data directory shared, with or
// without its socket: a command that finds no socket saves nothing and
// says why at once (not after lockWait), and list does not read the
// database as a stopped one's. Once Orrby stopped, the change is saved.
func TestRunningOrrbyWithoutSocketSavesNothing(t *testing.T) {
	dir := shortDir(t)
	lock, ok := LockPending(dir, slog.New(slog.DiscardHandler))
	if !ok {
		t.Fatal("LockPending: not taken")
	}
	release := lock.Running(slog.New(slog.DiscardHandler))
	t.Cleanup(release)
	start := time.Now()
	for _, args := range [][]string{
		{"install", "sample"},
		{"uninstall", "sample", "--erase", "--confirm", "sample"},
		{"list"},
	} {
		code, out, errOut := runAs(dir, "en", nil, "", false, args...)
		if code != ExitFailed || strings.Contains(out, "saved") || !strings.Contains(errOut, "does not answer") {
			t.Errorf("%q with Orrby running without its socket = %d %q %q", args, code, out, errOut)
		}
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("the commands waited %v for a lock held by a running Orrby", d)
	}
	if _, err := os.Lstat(PendingPath(dir)); !os.IsNotExist(err) {
		t.Errorf("a change was saved although Orrby runs: %v", err)
	}
	release()
	if code, out, errOut := runAs(dir, "en", nil, "", false, "install", "sample"); code != ExitOK || !strings.Contains(out, "the change is saved") {
		t.Errorf("install once Orrby stopped = %d %q %q", code, out, errOut)
	}
}

// The command reads the list saved so far as the start does: a file the
// start would refuse (a symbolic link, a mode wider than 0600, a FIFO) is
// never taken into the new list it writes, which the start would accept
// (an erase planted that way would then run by Orrby's uid).
func TestSavingNeverAdoptsARefusedFile(t *testing.T) {
	planted := []byte(`{"v":1,"changes":[{"op":"uninstall","id":"sample","erase":true,"confirm":"sample","uid":0,"at":"2026-11-17T00:00:00Z"}]}`)
	cases := []struct {
		name  string
		plant func(t *testing.T, path string)
	}{
		{"symlink", func(t *testing.T, path string) {
			outside := filepath.Join(t.TempDir(), "elsewhere.json")
			if err := os.WriteFile(outside, planted, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, path); err != nil {
				t.Fatal(err)
			}
		}},
		{"wider than 0600", func(t *testing.T, path string) {
			if err := os.WriteFile(path, planted, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // the mode under test
				t.Fatal(err)
			}
		}},
		{"fifo", func(t *testing.T, path string) {
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	}
	self := uint32(os.Geteuid()) //nolint:gosec // a uid is never negative
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := shortDir(t)
			path := PendingPath(dir)
			c.plant(t, path)
			for _, args := range [][]string{{"install", "sample"}, {"list"}} {
				type result struct {
					code     int
					out, err string
				}
				done := make(chan result, 1)
				go func() {
					code, out, errOut := runAs(dir, "en", nil, "", false, args...)
					done <- result{code, out, errOut}
				}()
				var r result
				select {
				case r = <-done:
				case <-time.After(5 * time.Second):
					t.Errorf("%q blocked on the file", args)
					// Unblock the reader: a writer that opens and closes.
					if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil { //nolint:gosec // the test's FIFO
						_ = f.Close()
					}
					r = <-done
				}
				if r.code != ExitFailed || strings.Contains(r.out, "uninstall sample --erase") {
					t.Errorf("%q over a file the start refuses = %d %q %q", args, r.code, r.out, r.err)
				}
			}
			if _, err := readOwned(path, self, maxPendingSize); err == nil {
				t.Errorf("the command left a file the start accepts")
			}
		})
	}
}
