//go:build linux

package space

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// The scanner's own system calls: the root opened without following links.

// openDirNoFollow opens the folder at the absolute path abs without
// following a link anywhere on the way (openat2 RESOLVE_NO_SYMLINKS, or one
// openat per component where openat2 is missing): the identity and the
// listing then come from the same folder, whatever is renamed meanwhile.
func openDirNoFollow(abs string) (*os.File, error) {
	how := unix.OpenHow{Flags: unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS}
	fd, err := unix.Openat2(unix.AT_FDCWD, abs, &how)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EPERM) { // no openat2, or a seccomp filter
		return openDirChain(abs)
	}
	if err != nil {
		return nil, &os.PathError{Op: "openat2", Path: abs, Err: err}
	}
	return os.NewFile(uintptr(fd), abs), nil
}

// openDirChain is openDirNoFollow with one openat per component, each
// refusing a link (O_NOFOLLOW).
func openDirChain(abs string) (*os.File, error) {
	if !strings.HasPrefix(abs, "/") {
		return nil, &os.PathError{Op: "open", Path: abs, Err: unix.EINVAL}
	}
	parts := strings.FieldsFunc(abs, func(r rune) bool { return r == '/' })
	flags := unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC
	if len(parts) == 0 {
		flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC
	}
	fd, err := unix.Open("/", flags, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: "/", Err: err}
	}
	for i, p := range parts {
		flags := unix.O_PATH | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		if i == len(parts)-1 {
			flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		}
		next, err := unix.Openat(fd, p, flags, 0)
		_ = unix.Close(fd)
		if err != nil {
			return nil, &os.PathError{Op: "openat", Path: abs, Err: err}
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), abs), nil
}

// hasName reports whether name exists in dir (a link counts, unfollowed).
func hasName(dir *os.File, name string) bool {
	var st unix.Stat_t
	return unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil
}
