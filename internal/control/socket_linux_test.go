//go:build linux

package control

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
)

// shortDir is a data directory whose socket path fits in 107 bytes.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ctl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// withUmask runs the test under umask 0, where a socket bound without its
// mode set first would be 0777. The tests of this package are not parallel.
func withUmask(t *testing.T) {
	old := syscall.Umask(0)
	t.Cleanup(func() { syscall.Umask(old) })
}

func TestSocketIs0600AndItsDirectory0700(t *testing.T) {
	withUmask(t)
	path := SocketPath(shortDir(t))
	ln, err := listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Type() != os.ModeSocket || fi.Mode().Perm() != 0o600 {
		t.Errorf("socket mode = %v, want a socket 0600", fi.Mode())
	}
	di, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Errorf("run directory mode = %v, want 0700", di.Mode().Perm())
	}
}

// The file is created with its final mode: a watcher that reads its mode
// as fast as it can, while it is created again and again, never sees it
// wider than 0600.
func TestSocketNeverExistsWider(t *testing.T) {
	withUmask(t)
	path := SocketPath(shortDir(t))
	var stop atomic.Bool
	var seen, wider atomic.Int64
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stop.Load() {
			if fi, err := os.Lstat(path); err == nil {
				seen.Add(1)
				if fi.Mode().Perm()&0o077 != 0 {
					wider.Add(1)
				}
			}
		}
	}()
	for range 300 {
		ln, err := listen(path)
		if err != nil {
			t.Fatal(err)
		}
		_ = ln.Close()
		_ = os.Remove(path)
	}
	stop.Store(true)
	wg.Wait()
	if wider.Load() != 0 {
		t.Errorf("the socket was seen wider than 0600 %d times (of %d)", wider.Load(), seen.Load())
	}
	if seen.Load() == 0 {
		t.Log("the watcher never saw the socket; the check above proves nothing this run")
	}
}

func TestRunDirectoryNarrowedAndChecked(t *testing.T) {
	dir := shortDir(t)
	run := filepath.Join(dir, "run")
	if err := os.Mkdir(run, 0o755); err != nil { //nolint:gosec // wider on purpose: listen narrows it
		t.Fatal(err)
	}
	if err := os.Chmod(run, 0o755); err != nil { //nolint:gosec // wider on purpose
		t.Fatal(err)
	}
	ln, err := listen(SocketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	if fi, _ := os.Lstat(run); fi.Mode().Perm() != 0o700 {
		t.Errorf("run directory mode = %v, want narrowed to 0700", fi.Mode().Perm())
	}

	// A link in place of the directory is refused, not followed.
	other := shortDir(t)
	linked := shortDir(t)
	if err := os.Symlink(other, filepath.Join(linked, "run")); err != nil {
		t.Fatal(err)
	}
	if _, err := listen(SocketPath(linked)); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Errorf("listen with run as a link: %v, want refused", err)
	}
}

func TestStaleSocketRemovedLiveOneAndFileRefused(t *testing.T) {
	dir := shortDir(t)
	path := SocketPath(dir)
	// A socket left behind by an Orrby that stopped without removing it.
	ln, err := listen(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("the stale socket should still be there: %v", err)
	}
	ln, err = listen(path)
	if err != nil {
		t.Fatalf("listen over a stale socket: %v", err)
	}
	// One that answers is another Orrby.
	if _, err := listen(path); !errors.Is(err, ErrAnswering) {
		t.Errorf("listen over a live socket: %v, want ErrAnswering", err)
	}
	_ = ln.Close()
	_ = os.Remove(path)
	// A file that is not a socket is left alone.
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := listen(path); err == nil || !strings.Contains(err.Error(), "is not a socket") {
		t.Errorf("listen over a file: %v, want refused", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "x" { //nolint:gosec // the test's own file
		t.Error("the file was changed")
	}
}

func TestPathOver107BytesRefused(t *testing.T) {
	long := "/" + strings.Repeat("d", 120) + "/run/orrby.sock"
	_, err := listen(long)
	if err == nil || !strings.Contains(err.Error(), "107") {
		t.Errorf("listen(%d bytes) = %v, want an error naming 107", len(long), err)
	}
}

func TestAllowedUIDs(t *testing.T) {
	for _, tc := range []struct {
		peer, self uint32
		want       bool
	}{
		{1000, 1000, true},
		{0, 1000, true},
		{1001, 1000, false},
		{65534, 1000, false},
		// The overflow uid is refused even to a server running as it.
		{65534, 65534, false},
		{0, 0, true},
		{1000, 0, false},
	} {
		if got := allowed(tc.peer, tc.self); got != tc.want {
			t.Errorf("allowed(peer %d, self %d) = %v, want %v", tc.peer, tc.self, got, tc.want)
		}
	}
}

// /dev/null is a character device, not a terminal: an erase from a script
// whose stdin is /dev/null must not wait at a prompt.
func TestDevNullIsNotATerminal(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if IsTerminal(f) {
		t.Error("IsTerminal(/dev/null) = true")
	}
}

func TestPeerUIDIsTheCallers(t *testing.T) {
	path := SocketPath(shortDir(t))
	ln, err := listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		c, err := (&net.Dialer{}).DialContext(context.Background(), "unix", path)
		if err == nil {
			defer func() { _ = c.Close() }()
			_, _ = c.Read(make([]byte, 1))
		}
	}()
	c, err := ln.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	uid, err := peerUID(c)
	if err != nil {
		t.Fatal(err)
	}
	if int(uid) != os.Geteuid() {
		t.Errorf("peerUID = %d, want %d", uid, os.Geteuid())
	}
}
