//go:build linux

package control

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// overflowUID is the uid the kernel shows for a uid that does not map into
// this user namespace (rootless Docker, a user namespace of another
// container): never trusted, even when the server runs as it.
const overflowUID = 65534

// ErrAnswering: another Orrby answers on the socket (two servers on one
// data directory).
var ErrAnswering = errors.New("another Orrby answers on the control socket")

// allowed reports whether a caller of uid peer may use the socket of a
// server running as self: the same uid or root, never the overflow uid.
func allowed(peer, self uint32) bool {
	if peer == overflowUID {
		return false
	}
	return peer == self || peer == 0
}

// prepareRunDir creates dir 0700, or checks that the existing one is a
// directory (not a link) of this uid, and narrows it to 0700.
func prepareRunDir(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory: remove it, then start Orrby again", dir)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("%s belongs to uid %d, not to the uid Orrby runs as (%d)", dir, st.Uid, os.Geteuid())
	}
	if fi.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // a directory: x is needed to reach the socket
			return fmt.Errorf("narrow %s to 0700: %w", dir, err)
		}
	}
	return nil
}

// clearStale removes a socket left at path by an Orrby that stopped without
// removing it. A socket that answers is another Orrby (ErrAnswering); a
// file that is not a socket is left alone (an error).
func clearStale(path string) error {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode().Type() != fs.ModeSocket {
		return fmt.Errorf("%s exists and is not a socket: remove it, then start Orrby again", path)
	}
	if c, err := (&net.Dialer{Timeout: time.Second}).DialContext(context.Background(), "unix", path); err == nil {
		_ = c.Close()
		return fmt.Errorf("%w (%s)", ErrAnswering, path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the stale socket %s: %w", path, err)
	}
	return nil
}

// listen creates the socket at path, mode 0600 from its creation: the mode
// is set on the socket itself before bind, and bind gives the file that
// mode (less the umask, which only narrows it). The process umask is not
// touched: it is shared by every thread, and a directory created meanwhile
// by another goroutine would lose its x bits.
func listen(path string) (*net.UnixListener, error) {
	if len(path) > maxPath {
		return nil, fmt.Errorf("the control socket path %s is %d bytes, over the %d a Unix socket allows: use a shorter ORRBY_DATA_DIR",
			path, len(path), maxPath)
	}
	if err := prepareRunDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	if err := clearStale(path); err != nil {
		return nil, err
	}
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("control socket: %w", err)
	}
	f := os.NewFile(uintptr(fd), path)
	defer func() { _ = f.Close() }()
	if err := syscall.Fchmod(fd, 0o600); err != nil {
		return nil, fmt.Errorf("control socket: set its mode: %w", err)
	}
	if err := syscall.Bind(fd, &syscall.SockaddrUnix{Name: path}); err != nil {
		return nil, fmt.Errorf("control socket: bind %s: %w", path, err)
	}
	// Checked, not assumed: a kernel that ignored the mode set before bind
	// would leave a socket others could reach.
	if fi, err := os.Lstat(path); err != nil || fi.Mode().Perm()&0o177 != 0 {
		_ = os.Remove(path)
		if err == nil {
			err = fmt.Errorf("its mode is %v, not 0600", fi.Mode().Perm())
		}
		return nil, fmt.Errorf("control socket %s: %w", path, err)
	}
	if err := syscall.Listen(fd, 8); err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("control socket: listen: %w", err)
	}
	ln, err := net.FileListener(f)
	if err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("control socket: %w", err)
	}
	ul, ok := ln.(*net.UnixListener)
	if !ok {
		_ = ln.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("control socket: not a Unix listener")
	}
	// Server.Close removes the file itself.
	ul.SetUnlinkOnClose(false)
	return ul, nil
}

// IsTerminal reports whether f is a terminal (the erase prompt can then be
// answered). A character device is not enough: /dev/null is one.
func IsTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS) //nolint:gosec // a descriptor fits in an int
	return err == nil
}

// peerUID is the uid of the process at the other end of c (SO_PEERCRED:
// taken by the kernel when the caller connected, not something it sends).
func peerUID(c *net.UnixConn) (uint32, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if credErr != nil {
		return 0, credErr
	}
	return cred.Uid, nil
}
