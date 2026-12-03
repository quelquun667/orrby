//go:build linux

package space

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// The system calls of a mounted space that os.Root has no method for. Each
// works on directory descriptors opened through the root and on single
// names (no "/"), so nothing here resolves a path that could leave it.

// changeTime returns a file's ctime.
func changeTime(fi os.FileInfo) time.Time {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return time.Unix(st.Ctim.Sec, st.Ctim.Nsec) //nolint:unconvert // int32 on some arches
	}
	return fi.ModTime()
}

// linkCount returns the number of hard links of a file (1 when unknown).
func linkCount(fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Nlink) //nolint:unconvert // not uint64 on every arch
	}
	return 1
}

// lstatAt describes name in dir without following a final link: an Entry
// and the file type bits.
func lstatAt(dir *os.File, name string) (Entry, fs.FileMode, error) {
	e, mode, _, err := lstatAtN(dir, name)
	return e, mode, err
}

// lstatAtN is lstatAt with the number of hard links. One statx gives the
// birth time too (0 when the file system keeps none); where statx is
// missing (old kernels, a seccomp filter) fstatat answers without it.
func lstatAtN(dir *os.File, name string) (Entry, fs.FileMode, uint64, error) {
	var sx unix.Statx_t
	err := unix.Statx(int(dir.Fd()), name, unix.AT_SYMLINK_NOFOLLOW|unix.AT_STATX_SYNC_AS_STAT,
		unix.STATX_BASIC_STATS|unix.STATX_BTIME, &sx)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EPERM) {
		return fstatAtN(dir, name)
	}
	if err != nil {
		return Entry{}, 0, 0, err
	}
	e, mode := entryOfMode(name, uint32(sx.Mode), int64(sx.Size), //nolint:gosec // a file size fits
		time.Unix(sx.Mtime.Sec, int64(sx.Mtime.Nsec)), time.Unix(sx.Ctime.Sec, int64(sx.Ctime.Nsec)),
		FileID{Dev: unix.Mkdev(sx.Dev_major, sx.Dev_minor), Ino: sx.Ino})
	if sx.Mask&unix.STATX_BTIME != 0 {
		e.BirthNS = sx.Btime.Sec*1_000_000_000 + int64(sx.Btime.Nsec)
	}
	return e, mode, uint64(sx.Nlink), nil
}

// fstatAtN is lstatAtN without a birth time.
func fstatAtN(dir *os.File, name string) (Entry, fs.FileMode, uint64, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return Entry{}, 0, 0, err
	}
	e, mode := entryOfMode(name, st.Mode, st.Size,
		time.Unix(st.Mtim.Sec, st.Mtim.Nsec),     //nolint:unconvert // int32 on some arches
		time.Unix(st.Ctim.Sec, st.Ctim.Nsec),     //nolint:unconvert // int32 on some arches
		FileID{Dev: uint64(st.Dev), Ino: st.Ino}) //nolint:unconvert // Dev is not uint64 on every arch
	return e, mode, uint64(st.Nlink), nil //nolint:unconvert // not uint64 on every arch
}

// entryOfMode builds the Entry and the file type bits of a stat result.
func entryOfMode(name string, stMode uint32, size int64, mtime, ctime time.Time, id FileID) (Entry, fs.FileMode) {
	var mode fs.FileMode
	switch stMode & unix.S_IFMT {
	case unix.S_IFDIR:
		mode = fs.ModeDir
	case unix.S_IFLNK:
		mode = fs.ModeSymlink
	case unix.S_IFREG:
		mode = 0
	default:
		mode = fs.ModeIrregular
	}
	e := Entry{Name: name, Dir: mode == fs.ModeDir, ModTime: mtime, ChangeTime: ctime, ID: id}
	if !e.Dir {
		e.Size = size
	}
	return e, mode
}

// createAt creates name in dir for writing; it fails if name exists, and
// never follows a link.
func createAt(dir *os.File, name string) (*os.File, error) {
	return createAtMode(dir, name, 0o640)
}

// createAtMode is createAt with the file's mode.
func createAtMode(dir *os.File, name string, mode uint32) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name,
		unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, mode)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

// openAt opens name in dir for reading without following it: a link there
// fails with ELOOP (linkRefused). With pathOnly the descriptor is an O_PATH
// one: it opens nothing (a FIFO does not block) and describes a link
// itself. Without it, only a file or a folder opens: the open is
// non-blocking, so a FIFO (or a device) put at the name, which would wait
// for a writer, answers at once and is refused as ErrNotFound; the flag
// is then taken off, before os.NewFile sees it, so the file reads as any.
func openAt(dir *os.File, name string, pathOnly bool) (*os.File, error) {
	if pathOnly {
		fd, err := unix.Openat(int(dir.Fd()), name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, err
		}
		return os.NewFile(uintptr(fd), name), nil
	}
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err := fileOrFolder(fd, name); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

// fileOrFolder refuses (ErrNotFound) a descriptor that is neither a file
// nor a folder, then takes O_NONBLOCK off it (openAt).
func fileOrFolder(fd int, name string) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if t := st.Mode & unix.S_IFMT; t != unix.S_IFREG && t != unix.S_IFDIR {
		return fmt.Errorf("%w: %s is neither a file nor a folder", ErrNotFound, name)
	}
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		return err
	}
	_, err = unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags&^unix.O_NONBLOCK)
	return err
}

// linkRefused tells whether err is O_NOFOLLOW refusing a final link.
func linkRefused(err error) bool { return errors.Is(err, unix.ELOOP) }

// removeAllAt removes name from dir, a folder with everything inside it,
// following no link at any level: unlinkat removes a link itself, and each
// folder below is opened with O_NOFOLLOW (openDirAt) and emptied through
// its own descriptor, so a folder renamed or swapped for a link meanwhile
// never leads out of the one opened. name is one name of dir, never a path
// ("", ".", ".." and names with "/" are refused). It stops at the first
// error and leaves the rest in place. Like os.RemoveAll it holds one
// descriptor per level of depth, never a path, so a deep folder is no
// trouble for PATH_MAX.
func removeAllAt(dir *os.File, name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') {
		return fmt.Errorf("%w: %q is not one name of the folder", fs.ErrInvalid, name)
	}
	err := unix.Unlinkat(int(dir.Fd()), name, 0)
	if err == nil || (!errors.Is(err, unix.EISDIR) && !errors.Is(err, unix.EPERM)) {
		return err
	}
	if testHookAfterUnlink != nil {
		testHookAfterUnlink(dir, name)
	}
	sub, oerr := openDirAt(dir, name)
	switch {
	case errors.Is(oerr, unix.ENOTDIR), errors.Is(oerr, unix.ELOOP):
		return err // not a folder, or no longer one: the unlink's own error
	case errors.Is(oerr, unix.ENOENT):
		return oerr // gone meanwhile
	case oerr != nil:
		// A folder Orrby may not list (mode 0000, -wx), or no descriptor
		// left: rmdir still removes it when it is empty, as os.RemoveAll
		// does. rmdir never follows a link (ENOTDIR).
		if unix.Unlinkat(int(dir.Fd()), name, unix.AT_REMOVEDIR) == nil {
			return nil
		}
		return oerr
	}
	err = emptyDir(sub)
	_ = sub.Close() // before the rmdir: some network file systems refuse an open one
	if err != nil {
		return err
	}
	return unix.Unlinkat(int(dir.Fd()), name, unix.AT_REMOVEDIR)
}

// emptyDir removes everything in the folder d (removeAllAt). It reads d
// again from its start after each batch, so names removed meanwhile never
// make it skip one; a batch that removes nothing (only names gone
// meanwhile, or listed and never there) ends it, so it never loops: the
// rmdir that follows then says what is left.
func emptyDir(d *os.File) error {
	for {
		if _, err := d.Seek(0, io.SeekStart); err != nil {
			return err
		}
		names, err := d.Readdirnames(readDirBatch)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if testHookListed != nil {
			names = testHookListed(names)
		}
		removed := 0
		for _, n := range names {
			switch err := removeAllAt(d, n); {
			case err == nil:
				removed++
			case !errors.Is(err, unix.ENOENT):
				return err
			}
		}
		if removed == 0 {
			return nil
		}
	}
}

// Test hooks, set by tests only and nil in production. testHookAfterUnlink
// runs in removeAllAt between the unlinkat that found a folder and the
// open of that folder, where a test swaps the folder for a link.
// testHookListed may change the names emptyDir read before it removes
// them, where a test plays a file system that lists a name it then cannot
// find.
var (
	testHookAfterUnlink func(dir *os.File, name string)
	testHookListed      func(names []string) []string
)

// openDirAt opens the folder name in dir, refusing a link.
func openDirAt(dir *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name,
		unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func mkdirAt(dir *os.File, name string, mode uint32) error {
	return unix.Mkdirat(int(dir.Fd()), name, mode)
}

func unlinkAt(dir *os.File, name string, isDir bool) error {
	flags := 0
	if isDir {
		flags = unix.AT_REMOVEDIR
	}
	return unix.Unlinkat(int(dir.Fd()), name, flags)
}

// renameAt renames name to newName in dir, replacing what newName is unless
// it is a folder (EISDIR), in one step; it follows a link at neither name.
func renameAt(dir *os.File, name, newName string) error {
	return unix.Renameat(int(dir.Fd()), name, int(dir.Fd()), newName)
}

// renameNoReplace renames without ever replacing what is at the target
// (RENAME_NOREPLACE). Where the file system lacks the flag (EINVAL), a file
// is linked then unlinked (a link never replaces); a folder cannot be
// linked, so it is renamed after a check, with a short race left. A file
// system that has neither the flag nor hard links (CIFS without unix
// extensions, many FUSE ones: EPERM, EOPNOTSUPP or ENOSYS from linkat)
// answers ErrNoSafeRename, not a read-only file system.
func renameNoReplace(src *os.File, srcName string, dst *os.File, dstName string) error {
	return renameNoReplaceWith(src, srcName, dst, dstName, unix.Renameat2, unix.Linkat)
}

// linkUnsupported reports a linkat refused because the file system has no
// hard links, not because of the file's rights.
func linkUnsupported(err error) bool {
	return errors.Is(err, unix.EPERM) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOSYS)
}

// renameNoReplaceWith is renameNoReplace with the two system calls given,
// so tests can play a file system that lacks them.
func renameNoReplaceWith(src *os.File, srcName string, dst *os.File, dstName string,
	renameat2 func(int, string, int, string, uint) error, linkat func(int, string, int, string, int) error,
) error {
	sfd, dfd := int(src.Fd()), int(dst.Fd())
	err := renameat2(sfd, srcName, dfd, dstName, unix.RENAME_NOREPLACE)
	if !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOSYS) {
		return err
	}
	e, _, err := lstatAt(src, srcName)
	if err != nil {
		return err
	}
	if !e.Dir {
		if err := linkat(sfd, srcName, dfd, dstName, 0); err != nil {
			if linkUnsupported(err) {
				return fmt.Errorf("%w: %w", ErrNoSafeRename, err)
			}
			return err
		}
		return unix.Unlinkat(sfd, srcName, 0)
	}
	if _, _, err := lstatAt(dst, dstName); err == nil {
		return unix.EEXIST
	}
	return unix.Renameat(sfd, srcName, dfd, dstName)
}

// File system magic numbers (statfs f_type) that matter here.
var fsTypes = map[int64]string{
	0xEF53:     "ext4",
	0x58465342: "xfs",
	0x9123683e: "btrfs",
	0x01021994: "tmpfs",
	0x2fc12fc1: "zfs",
	0x794c7630: "overlay",
	0x4d44:     "vfat",
	0x5346544e: "ntfs",
	0x2011bab0: "exfat",
	0x6969:     "nfs",
	0xff534d42: "cifs",
	0xfe534d42: "smb2",
	0x517b:     "smb",
	0x65735546: "fuse",
	0x01021997: "9p",
	0x00c36400: "ceph",
	0x47504653: "gpfs",
}

// networkFS lists the file systems inotify cannot watch fully: it only sees
// the changes made through this machine (virtiofs reports the FUSE magic).
var networkFS = map[string]bool{"nfs": true, "cifs": true, "smb2": true, "smb": true, "fuse": true, "9p": true, "ceph": true, "gpfs": true}

// fsInfo returns the file system of the folder at path, whether it is a
// network or FUSE one, and whether it is mounted read-only.
func fsInfo(path string) (fsType string, network, readOnly bool, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return "", false, false, err
	}
	t := int64(st.Type) //nolint:unconvert // not int64 on every arch
	name, ok := fsTypes[t]
	if !ok {
		name = fmt.Sprintf("0x%x", t)
	}
	return name, networkFS[name], st.Flags&unix.ST_RDONLY != 0, nil
}

// errnoName is the short name of a system error, for the checkup.
func errnoName(err error) string {
	var en syscall.Errno
	if errors.As(err, &en) {
		if n := unix.ErrnoName(en); n != "" {
			return n
		}
	}
	return "other"
}

// writeRefused reports a file system that refuses writes.
func writeRefused(err error) bool {
	return errors.Is(err, unix.EROFS) || errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM)
}
