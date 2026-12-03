//go:build linux

package control

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"
)

// ownerOf is the uid and gid of a file.
func ownerOf(fi os.FileInfo) (uid, gid uint32) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Uid, st.Gid
	}
	return 0, 0
}

// createPrivate creates path 0600 (never a symbolic link followed, never a
// file that exists), whatever the umask.
func createPrivate(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600) //nolint:gosec // the data directory's file
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return f, nil
}

// readOwned reads path, at most limit bytes, only if it is a regular file
// of uid self and at most 0600 (a symbolic link is not followed, a FIFO
// never blocks). os.ErrNotExist when there is none.
func readOwned(path string, self uint32, limit int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) //nolint:gosec // the data directory's file
	if errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if errors.Is(err, syscall.ELOOP) {
		return nil, errors.New("a symbolic link")
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file (%s)", fi.Mode().Type())
	}
	if uid, _ := ownerOf(fi); uid != self {
		return nil, fmt.Errorf("owned by uid %d, not by Orrby's uid %d", uid, self)
	}
	if perm := fi.Mode().Perm(); perm&^0o600 != 0 {
		return nil, fmt.Errorf("mode %04o, wider than 0600", perm)
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("over %d bytes", limit)
	}
	return b, nil
}

// lockDir takes an exclusive flock on the directory dir, waiting up to
// wait (errLockTimeout after). unlock releases it.
func lockDir(dir string, wait time.Duration) (unlock func(), err error) {
	d, err := lockDirFile(dir, wait)
	if err != nil {
		return nil, err
	}
	return func() { releaseDir(d) }, nil
}

// lockDirFile is lockDir keeping the open directory, whose lock a start
// turns shared once it runs (shareDir).
func lockDirFile(dir string, wait time.Duration) (*os.File, error) {
	return flockDir(dir, wait, syscall.LOCK_EX, nil)
}

// flockDir takes the flock how (LOCK_EX or LOCK_SH) on dir, waiting up to
// wait. While another holds it, held (when not nil) is asked what to do:
// a non-nil error ends the wait with it.
func flockDir(dir string, wait time.Duration, how int, held func(fd int) error) (*os.File, error) {
	d, err := os.Open(dir) //nolint:gosec // the data directory
	if err != nil {
		return nil, err
	}
	fd := int(d.Fd()) //nolint:gosec // a file descriptor fits an int
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(fd, how|syscall.LOCK_NB)
		if err == nil {
			return d, nil
		}
		if errors.Is(err, syscall.EWOULDBLOCK) && held != nil {
			err = held(fd)
			if err == nil {
				err = syscall.EWOULDBLOCK
			}
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			_ = d.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, errLockTimeout
			}
			return nil, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func releaseDir(d *os.File) {
	_ = syscall.Flock(int(d.Fd()), syscall.LOCK_UN) //nolint:gosec // a file descriptor fits an int
	_ = d.Close()
}

// flockShared opens dir and takes its lock shared, waiting up to wait.
func flockShared(dir string, wait time.Duration) (*os.File, error) {
	return flockDir(dir, wait, syscall.LOCK_SH, nil)
}

// shareDir turns the exclusive lock of d (lockDirFile) shared, waiting up
// to wait: the lock of a running Orrby. The kernel does not turn it
// atomically: a command may take it exclusive in between, for the moment
// it saves a change.
func shareDir(d *os.File, wait time.Duration) error {
	fd := int(d.Fd()) //nolint:gosec // a file descriptor fits an int
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(fd, syscall.LOCK_SH|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return errLockTimeout
			}
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// heldShared reports whether, on fd (whose exclusive lock was just
// refused), the lock is held shared only: by a running Orrby (a start or a
// command holds it exclusive).
func heldShared(fd int) bool {
	if syscall.Flock(fd, syscall.LOCK_SH|syscall.LOCK_NB) != nil {
		return false
	}
	_ = syscall.Flock(fd, syscall.LOCK_UN)
	return true
}

// lockOrAnswer takes the exclusive lock of dir for a command, waiting up
// to wait. While another holds it, answers is tried first: when Orrby
// answers on its socket, lockOrAnswer returns errAnswered (no lock taken).
// A lock held shared only is a running Orrby whose socket does not answer:
// errRunning at once. Still held exclusive at the end: errLockTimeout.
func lockOrAnswer(dir string, wait time.Duration, answers func() bool) (unlock func(), err error) {
	d, err := flockDir(dir, wait, syscall.LOCK_EX, func(fd int) error {
		switch {
		case answers():
			return errAnswered
		case heldShared(fd):
			return errRunning
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return func() { releaseDir(d) }, nil
}

// runningWithoutSocket reports whether a running Orrby holds dir (its lock
// shared) although its socket did not answer.
func runningWithoutSocket(dir string) bool {
	d, err := os.Open(dir) //nolint:gosec // the data directory
	if err != nil {
		return false
	}
	defer func() { _ = d.Close() }()
	fd := int(d.Fd()) //nolint:gosec // a file descriptor fits an int
	if syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB) == nil {
		_ = syscall.Flock(fd, syscall.LOCK_UN)
		return false
	}
	return heldShared(fd)
}
