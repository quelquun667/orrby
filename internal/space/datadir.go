package space

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// errDataDir: an item of a mounted space is Orrby's data directory, one of
// its folders or one of its secret files, reached under another name (a
// bind mount, a Docker volume, a symbolic or a hard link). It is wrapped in
// ErrNotFound: for the people of the space, it does not exist.
var errDataDir = fmt.Errorf("%w: in Orrby's data folder", ErrNotFound)

// dataIDs is what a mounted space knows of Orrby's data directory to keep
// it out of the index and out of downloads, whatever name it is reached by.
//
// Folders are compared by identity (device, inode): a bind mount shows the
// same folder with the same identity, so every folder of the data directory
// is in dirs (not only the directory itself: "/srv/orrby/files:/mnt/x/f"
// binds one of them). Files cannot be bound inside a mount root without a
// folder, but they can be hard linked: a hard link is the same inode, so
// the secret files (orrby.db*, secret.key, secret.key.old-*, backups/*) are
// in files. The blobs of managed spaces (files/) and unfinished uploads are
// not: there can be millions; see "what stays fragile" in the phase 3bis
// notes.
type dataIDs struct {
	dirs  map[FileID]bool
	files map[FileID]bool
	dev   uint64 // the data directory's device; 0: unknown
	// filesAt is when files was read. A secret file born, renamed or hard
	// linked later has a newer ctime (link and rename change it), so a
	// candidate with a ctime at or after filesAt makes files be read again.
	filesAt time.Time
}

// readDataIDs reads the identities of the data directory. A missing data
// directory gives empty sets (nothing to protect yet).
func readDataIDs(dataDir string) dataIDs {
	d := dataIDs{dirs: map[FileID]bool{}}
	if dataDir == "" {
		d.files = map[FileID]bool{}
		return d
	}
	if id, ok := idOfPath(dataDir); ok {
		d.dev = id.Dev
	}
	_ = filepath.WalkDir(dataDir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || !e.IsDir() {
			return nil //nolint:nilerr // an unreadable folder: keep what can be read
		}
		if id, ok := idOfPath(p); ok {
			d.dirs[id] = true
		}
		return nil
	})
	d.files, d.filesAt = readDataFiles(dataDir), time.Now()
	return d
}

// readDataFiles reads the identities of the data directory's secret files.
func readDataFiles(dataDir string) map[FileID]bool {
	files := map[FileID]bool{}
	add := func(p string) {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			if id, ok := FileIDOf(fi); ok {
				files[id] = true
			}
		}
	}
	names, _ := os.ReadDir(dataDir)
	for _, n := range names {
		switch name := n.Name(); {
		case strings.HasPrefix(name, "orrby.db"), name == "secret.key", strings.HasPrefix(name, "secret.key.old-"):
			add(filepath.Join(dataDir, name))
		}
	}
	_ = filepath.WalkDir(filepath.Join(dataDir, "backups"), func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			add(p)
		}
		return nil //nolint:nilerr // keep what can be read
	})
	return files
}

// RefreshDataIDs reads the identities of the data directory's folders and
// secret files again. OpenMounted reads them once; the full scan calls this
// first, so a folder made in the data directory since is known.
//
// The folders already known are kept: a folder of the data directory that
// cannot be reached by its path now (a bind mount gone from the data
// directory's side, an unreadable folder) stays refused. The cost is on the
// safe side: a folder removed from the data directory whose inode a new
// folder of the space reuses is skipped as data_dir until a restart.
func (m *MountedSpace) RefreshDataIDs() {
	d := readDataIDs(m.cfg.DataDir)
	m.mu.Lock()
	for id := range m.data.dirs {
		d.dirs[id] = true
	}
	m.data = d
	m.mu.Unlock()
}

// isDataDir reports a folder of the data directory.
func (m *MountedSpace) isDataDir(id FileID) bool {
	if id == (FileID{}) {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return id == m.dataID || m.data.dirs[id]
}

// isDataFile reports a regular file that is one of the data directory's
// secret files under another name (a hard link). Only a file with more than
// one link on the data directory's device can be one.
func (m *MountedSpace) isDataFile(id FileID, nlink uint64, ctime time.Time) bool {
	if nlink < 2 || id == (FileID{}) {
		return false
	}
	m.mu.RLock()
	dev, known, at := m.data.dev, m.data.files[id], m.data.filesAt
	m.mu.RUnlock()
	if known {
		return true
	}
	if (dev != 0 && id.Dev != dev) || ctime.Before(at.Add(-time.Second)) {
		return false
	}
	files := readDataFiles(m.cfg.DataDir)
	m.mu.Lock()
	m.data.files, m.data.filesAt = files, time.Now()
	m.mu.Unlock()
	return files[id]
}

// finalTarget resolves every symbolic link of rel through r, the way os.Root
// follows them, and returns the path of what rel names in the end (no link
// left in it). Absolute targets and ".." above the root are refused, as
// os.Root refuses them.
func finalTarget(r *os.Root, rel string) (string, error) {
	parts := strings.Split(rel, "/")
	var done []string
	hops := 0
	for len(parts) > 0 {
		p := parts[0]
		parts = parts[1:]
		switch p {
		case "", ".":
			continue
		case "..":
			if len(done) == 0 {
				return "", ErrOutside
			}
			done = done[:len(done)-1]
			continue
		}
		cur := path.Join(append(append([]string{}, done...), p)...)
		fi, err := r.Lstat(cur)
		if err != nil {
			return "", err
		}
		if fi.Mode()&fs.ModeSymlink == 0 {
			done = append(done, p)
			continue
		}
		if hops++; hops > 40 { // the kernel's own limit (ELOOP)
			return "", ErrOutside
		}
		t, err := r.Readlink(cur)
		if err != nil {
			return "", err
		}
		if t == "" || path.IsAbs(t) {
			return "", ErrOutside
		}
		parts = append(strings.Split(t, "/"), parts...)
	}
	return path.Join(done...), nil
}

// guardData refuses (errDataDir) the item fi opened at rel through r when it
// is a secret file of the data directory (a hard link), or when the item it
// finally names, links followed, is in a folder of the data directory. The
// item at the resolved path must be the one opened (same identity):
// otherwise a link was swapped between the open and the check, and the
// item is refused too.
func (m *MountedSpace) guardData(r *os.Root, rel string, fi os.FileInfo) error {
	id, _ := FileIDOf(fi)
	if fi.Mode().IsRegular() && m.isDataFile(id, linkCount(fi), changeTime(fi)) {
		return errDataDir
	}
	if rel == "" {
		return nil
	}
	final, err := finalTarget(r, rel)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	lfi, err := r.Lstat(final)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	if lid, _ := FileIDOf(lfi); lid != id {
		return fmt.Errorf("%w: %s changed while it was opened", ErrNotFound, rel)
	}
	if fi.IsDir() && m.isDataDir(id) {
		return errDataDir
	}
	for dir := path.Dir(final); dir != "." && dir != ""; dir = path.Dir(dir) {
		dfi, err := r.Lstat(dir)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrNotFound, err)
		}
		if did, _ := FileIDOf(dfi); m.isDataDir(did) {
			return errDataDir
		}
	}
	return nil
}
