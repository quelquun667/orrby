//go:build !linux

package control

import (
	"errors"
	"net"
	"os"
	"time"
)

// The control socket needs SO_PEERCRED and a socket mode set before bind,
// which only Linux gives (Orrby is released for Linux only).
var errNotLinux = errors.New("the control socket needs Linux")

// ErrAnswering: another Orrby answers on the control socket.
var ErrAnswering = errors.New("another Orrby answers on the control socket")

func allowed(peer, self uint32) bool { return false }

// IsTerminal is false: the erase then needs --confirm.
func IsTerminal(f *os.File) bool { return false }

func listen(path string) (*net.UnixListener, error) { return nil, errNotLinux }

func peerUID(c *net.UnixConn) (uint32, error) { return 0, errNotLinux }

func ownerOf(fi os.FileInfo) (uid, gid uint32) { return 0, 0 }

func createPrivate(path string) (*os.File, error) { return nil, errNotLinux }

func readOwned(path string, self uint32, limit int64) ([]byte, error) { return nil, errNotLinux }

func lockDir(dir string, wait time.Duration) (func(), error) { return nil, errNotLinux }

func lockDirFile(dir string, wait time.Duration) (*os.File, error) { return nil, errNotLinux }

func releaseDir(d *os.File) {}

func flockShared(dir string, wait time.Duration) (*os.File, error) { return nil, errNotLinux }

func shareDir(d *os.File, wait time.Duration) error { return errNotLinux }

func lockOrAnswer(dir string, wait time.Duration, answers func() bool) (func(), error) {
	return nil, errNotLinux
}

func runningWithoutSocket(dir string) bool { return false }
