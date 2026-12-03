package setup

import "syscall"

// stRdonly is ST_RDONLY of statfs(2): the file system is mounted read-only.
const stRdonly = 0x1

// readOnlyFS reports whether the file system holding path is mounted
// read-only (a "ro" Docker volume, a read-only NFS export).
func readOnlyFS(path string) bool {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return false
	}
	return st.Flags&stRdonly != 0
}
