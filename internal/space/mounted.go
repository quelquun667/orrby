package space

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/storage"
)

// ErrChanged: a file changed on the disk while Orrby was reading it (another
// program wrote to it). The read stops rather than send bytes from two
// versions; the client asks again (a download is retried, a Range request
// gets the new version).
var ErrChanged = errors.New("space: the file changed while it was being read")

// ErrNoSafeRename: the file system of a mounted space can neither rename
// without replacing (RENAME_NOREPLACE) nor make hard links (CIFS without
// unix extensions, many FUSE file systems), so Orrby cannot write a file
// there without risking to overwrite one another program just made. It is
// not a read-only file system: reads work, and an admin can mount the share
// with other options or mark the space read-only.
var ErrNoSafeRename = errors.New("space: this file system does not allow a safe rename")

// MountConfig is what opening a mounted space needs.
type MountConfig struct {
	SpaceID   int64
	Root      string // spaces.root_path, as saved (not resolved)
	MountsDir string // ORRBY_MOUNTS_DIR
	DataDir   string // ORRBY_DATA_DIR
	ReadOnly  bool   // spaces.read_only
	// ShowHidden indexes names starting with "." (mounts.show_hidden).
	ShowHidden bool
	// RootID is the identity of the root at the last scan (mounts.root_dev,
	// root_ino); zero before the first one. See Offline.
	RootID FileID
	// TrashMark is the secret of the mark file in the root's .trash
	// (mounts.trash_mark, adoptTrash); "" until the manager gives one.
	TrashMark string
}

// tempPart starts the name of a file being written (decision 4 of the
// phase 3bis contract): hidden, reserved, removed by a rescan after a day.
const tempPart = TempPrefix + "part-"

// staleTemp is the age after which a rescan removes a tempPart file left by
// a crash.
const staleTemp = 24 * time.Hour

// MountedSpace is an existing folder of the server. Every access opens an
// os.Root on the folder and goes through it (OpenIn, StatIn, LstatIn, the
// os.Root methods, and the *at system calls of sys_linux.go on folders
// opened through it), never through a path joined by hand. The root is
// opened for each operation rather than held: a held descriptor would keep
// an unmounted disk busy ("target is busy") and would go on reading a
// folder that was replaced at that path.
//
// Before each operation the root's identity (device, inode) is compared
// with the one accepted at the last scan: a different one (a disk
// unmounted, leaving an empty folder of the parent file system; a folder
// swapped for a link) answers ErrOffline and tells the manager, which
// checks the root again (Offline, ResolveRoot) before accepting it.
//
// Writes:
//   - Write copies r into "<dir>/.orrby-part-<uuid>" (same folder: same file
//     system, so the rename is atomic), syncs it, then renames it to name
//     with RENAME_NOREPLACE (unix.Renameat2 on directory descriptors opened
//     through the root; a link, never a plain rename, where that flag is
//     missing). Replace moves the old file to the trash first.
//   - Rename and Move use the same no-replace rename, inside the root.
//   - Trash renames to TrashRel(batch, name), creating .trash/<batch> (mode
//     0700); Restore renames back without replacing; Delete removes for good
//     (os.Root.RemoveAll).
//   - EROFS, EACCES and EPERM on a write become ErrReadOnlyFS; a missing or
//     unmounted root, ErrOffline.
type MountedSpace struct {
	mu     sync.RWMutex
	cfg    MountConfig
	abs    string  // the root, links resolved (ResolveRoot)
	id     FileID  // the root's accepted identity; zero: any
	dataID FileID  // the data directory's identity, to skip it
	data   dataIDs // every folder and secret file of the data directory
	// writing holds the temporary files this process is writing: a rescan
	// never removes one, however old its mtime (a slow upload, a clock set
	// back).
	writing map[string]bool
	// purging maps the tokens of PurgeLater not finished yet to the path the
	// item came from: CleanPurges leaves them alone.
	purging map[string]string
	// keeps tells whether the index still keeps an item at a rel path (live
	// or in the trash): CleanPurges puts back a purge a crash left aside
	// whose transaction never committed. Set by the manager; nil: every
	// purge left aside is removed.
	keeps func(ctx context.Context, rel string) (bool, error)
	// changed is called (once per change) when the root's identity no
	// longer is the accepted one. Set by the manager.
	changed func()
	// trashID is the identity of the root's .trash once found to be
	// Orrby's (trashDir); zero: not checked since the space was opened.
	trashID FileID
	// trashMu makes adoptTrash one at a time: one mark per space.
	trashMu sync.Mutex
	// trashWarned: CleanPurges said once that .trash is not Orrby's.
	trashWarned bool
	// log is where CleanPurges says what it could not remove. Set by the
	// manager; nil: nowhere.
	log *slog.Logger
}

func (m *MountedSpace) logger() *slog.Logger {
	if m.log == nil {
		return discardLog
	}
	return m.log
}

var _ Space = (*MountedSpace)(nil)

// OpenMounted checks the root again (ResolveRoot: it may have been swapped
// for a link since the space was added) and returns the space. ErrOffline
// (wrapping the *RootError) when the root is missing or not a folder; a
// *RootError for the other refusals. An unmounted disk is only told apart
// by the scanner, which knows the index (Offline).
func OpenMounted(cfg MountConfig) (*MountedSpace, error) {
	abs, err := ResolveRoot(cfg.Root, cfg.MountsDir, cfg.DataDir)
	if err != nil {
		var re *RootError
		if errors.As(err, &re) && (re.Reason == RootMissing || re.Reason == RootNotDir) {
			return nil, fmt.Errorf("%w: %w", ErrOffline, err)
		}
		return nil, err
	}
	m := &MountedSpace{cfg: cfg, abs: abs, id: cfg.RootID,
		data: readDataIDs(cfg.DataDir), writing: map[string]bool{}, purging: map[string]string{}}
	m.dataID, _ = idOfPath(cfg.DataDir)
	return m, nil
}

// Close releases nothing (the root is opened per operation); it is kept so
// callers can treat every space alike.
func (m *MountedSpace) Close() error { return nil }

// Kind is KindMounted.
func (*MountedSpace) Kind() Kind { return KindMounted }

// ReadOnly is the space's read-only flag.
func (m *MountedSpace) ReadOnly() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.ReadOnly
}

func (m *MountedSpace) showHidden() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.ShowHidden
}

// SetFlags applies a changed read_only or show_hidden flag.
func (m *MountedSpace) SetFlags(readOnly, showHidden bool) {
	m.mu.Lock()
	m.cfg.ReadOnly, m.cfg.ShowHidden = readOnly, showHidden
	m.mu.Unlock()
}

// RootPath is the root with its links resolved.
func (m *MountedSpace) RootPath() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.abs
}

// RootID is the root's accepted identity.
func (m *MountedSpace) RootID() FileID {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.id
}

// accept makes id the root's accepted identity (after Offline said no).
func (m *MountedSpace) accept(abs string, id FileID) {
	m.mu.Lock()
	m.abs, m.id = abs, id
	m.mu.Unlock()
}

// Supports: only the read-only option (no versions, no time machine, no S3).
func (*MountedSpace) Supports(f Feature) bool { return f == ReadOnlyOption }

// openRoot opens the root for one operation and checks it is still the
// accepted folder.
func (m *MountedSpace) openRoot() (*os.Root, error) {
	m.mu.RLock()
	abs, want, changed := m.abs, m.id, m.changed
	m.mu.RUnlock()
	r, err := os.OpenRoot(abs)
	if err != nil {
		if changed != nil {
			changed()
		}
		return nil, fmt.Errorf("%w: %w", ErrOffline, err)
	}
	fi, err := r.Stat(".")
	if err != nil {
		_ = r.Close()
		return nil, fmt.Errorf("%w: %w", ErrOffline, err)
	}
	if id, ok := FileIDOf(fi); ok && want != (FileID{}) && id != want {
		_ = r.Close()
		if changed != nil {
			changed()
		}
		return nil, fmt.Errorf("%w: the folder at %s is not the one indexed", ErrOffline, abs)
	}
	return r, nil
}

// mapErr turns a disk error into the space errors. write says whether the
// operation wrote (EACCES on a read is not a read-only file system).
func mapErr(err error, write bool) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrBadPath), errors.Is(err, ErrOutside), errors.Is(err, ErrReserved),
		errors.Is(err, ErrBadName), errors.Is(err, ErrOffline), errors.Is(err, ErrNotFound),
		errors.Is(err, ErrExists), errors.Is(err, ErrReadOnly), errors.Is(err, ErrReadOnlyFS),
		errors.Is(err, ErrNoSafeRename),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, fs.ErrExist), errors.Is(err, syscall.ENOTEMPTY):
		return fmt.Errorf("%w: %w", ErrExists, err)
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	case write && writeRefused(err):
		return fmt.Errorf("%w: %w", ErrReadOnlyFS, err)
	case strings.Contains(err.Error(), "escapes from parent"):
		// os.Root refused a path through a link that leaves the root.
		return fmt.Errorf("%w: %w", ErrOutside, err)
	}
	return err
}

// split returns the folder and the name of a live item's rel path.
func split(rel string) (string, string, error) {
	if _, err := CleanRel(rel); err != nil {
		return "", "", err
	}
	if rel == "" {
		return "", "", ErrBadPath // the root has no folder
	}
	dir := path.Dir(rel)
	if dir == "." {
		dir = ""
	}
	return dir, path.Base(rel), nil
}

// openDir opens the folder at rel through r.
func openDir(r *os.Root, rel string) (*os.File, error) {
	f, err := OpenIn(r, rel)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !fi.IsDir() {
		_ = f.Close()
		return nil, fmt.Errorf("%w: %s is not a folder", ErrNotFound, rel)
	}
	return f, nil
}

// openDir opens the folder at rel through r and refuses a folder of the
// data directory (one swapped for a link since it was indexed).
func (m *MountedSpace) openDir(r *os.Root, rel string) (*os.File, error) {
	d, err := openDir(r, rel)
	if err != nil {
		return nil, err
	}
	if fi, err := d.Stat(); err == nil {
		if id, _ := FileIDOf(fi); m.isDataDir(id) {
			_ = d.Close()
			return nil, errDataDir
		}
	}
	return d, nil
}

func (m *MountedSpace) setWriting(name string, on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if on {
		m.writing[name] = true
	} else {
		delete(m.writing, name)
	}
}

func (m *MountedSpace) isWriting(name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.writing[name]
}

func entryOf(name string, fi os.FileInfo) Entry {
	e := Entry{Name: name, Dir: fi.IsDir(), ModTime: fi.ModTime(), ChangeTime: changeTime(fi)}
	if !e.Dir {
		e.Size = fi.Size()
	}
	e.ID, _ = FileIDOf(fi)
	return e
}

// Stat describes the item at ref.Path, with its identity and ctime. No link
// is followed on the way (StatIn): a link at ref.Path is ErrNotFound.
func (m *MountedSpace) Stat(_ context.Context, ref Ref) (Entry, error) {
	r, err := m.openRoot()
	if err != nil {
		return Entry{}, err
	}
	defer func() { _ = r.Close() }()
	fi, err := StatIn(r, ref.Path)
	if err != nil {
		return Entry{}, mapErr(err, false)
	}
	e := entryOf(baseName(ref.Path), fi)
	e.BirthNS = birthOf(r, ref.Path, e.ID)
	return e, nil
}

// birthOf returns the birth time of the item at rel when it is still the
// one whose identity is id (a link describes its target, whose birth time
// is not read here), and 0 otherwise.
func birthOf(r *os.Root, rel string, id FileID) int64 {
	if rel == "" || id == (FileID{}) {
		return 0
	}
	dir := path.Dir(rel)
	if dir == "." {
		dir = ""
	}
	d, err := OpenIn(r, dir)
	if err != nil {
		return 0
	}
	defer func() { _ = d.Close() }()
	e, _, err := lstatAt(d, path.Base(rel))
	if err != nil || e.ID != id {
		return 0
	}
	return e.BirthNS
}

func baseName(rel string) string {
	if rel == "" {
		return ""
	}
	return path.Base(rel)
}

// dirListing is one folder read from the disk.
type dirListing struct {
	Entries []Entry
	Skipped map[SkipReason]int64
	// DataDir: a folder below is Orrby's data directory (an alias).
	DataDir bool
}

// readDir reads the folder d (at rel, depth levels below the root) the way
// the scanner indexes it: names Indexable refuses, special files, every
// symbolic link (wherever it leads), the data directory and
// folders past MaxDepth are left out and counted. Temporary files of a
// write older than a day are removed (when cleanTemp).
func (m *MountedSpace) readDir(r *os.Root, d *os.File, rel string, depth int, cleanTemp bool) (dirListing, error) {
	l := dirListing{Skipped: map[SkipReason]int64{}}
	// The folder itself may be one of the data directory's, reached through
	// a folder swapped for a link since it was indexed.
	if dfi, err := d.Stat(); err != nil {
		return dirListing{}, err
	} else if id, _ := FileIDOf(dfi); m.isDataDir(id) {
		l.Skipped[SkipDataDir]++
		l.DataDir = true
		return l, nil
	}
	show := m.showHidden()
	for {
		// In batches: a folder of a million names is never held whole.
		names, err := d.Readdirnames(readDirBatch)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return dirListing{}, err
		}
		if err := m.readNames(r, d, rel, depth, cleanTemp, show, names, &l); err != nil {
			return dirListing{}, err
		}
	}
	return l, nil
}

// readDirBatch is how many names readDir reads at a time.
var readDirBatch = 10000 // a variable for the tests

// readNames adds to l what readDir keeps of names, read from d.
func (m *MountedSpace) readNames(r *os.Root, d *os.File, rel string, depth int, cleanTemp, show bool, names []string, l *dirListing) error {
	for _, name := range names {
		if why := Indexable(rel, name, show); why != SkipNone {
			l.Skipped[why]++
			if cleanTemp && strings.HasPrefix(name, tempPart) && !m.isWriting(name) {
				if e, mode, err := lstatAt(d, name); err == nil && mode.IsRegular() &&
					time.Since(e.ModTime) > staleTemp {
					_ = unlinkAt(d, name, false)
				}
			}
			if cleanTemp && strings.HasPrefix(name, CopyStagePrefix) {
				m.sweepStage(d, name)
			}
			continue
		}
		e, mode, nlink, err := lstatAtN(d, name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue // removed while we read the folder
		case errors.Is(err, fs.ErrPermission):
			l.Skipped[SkipDenied]++
			continue
		case err != nil:
			return err
		}
		switch {
		case mode == fs.ModeSymlink:
			// Never followed, not even to a file that stays in the root:
			// the node's rights would be those of the link's folder, not
			// those of the folder of the file it names (#329).
			l.Skipped[SkipSymlink]++
			continue
		case mode == fs.ModeIrregular:
			l.Skipped[SkipSpecial]++
			continue
		case e.Dir && m.isDataDir(e.ID):
			l.Skipped[SkipDataDir]++
			l.DataDir = true
			continue
		case !e.Dir && m.isDataFile(e.ID, nlink, e.ChangeTime):
			l.Skipped[SkipDataDir]++
			continue
		case e.Dir && depth+1 > MaxDepth:
			l.Skipped[SkipTooDeep]++
			continue
		}
		l.Entries = append(l.Entries, e)
	}
	return nil
}

// sweepStage removes the folder of a copy (CopyStage) that a stopped copy
// left: one older than staleTemp that no copy of this process is writing.
// The lock is held through the removal, so a copy that starts again under
// the same name (CopyStage takes the lock to claim it) never has its new
// folder removed in its place.
func (m *MountedSpace) sweepStage(d *os.File, name string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.writing[name] {
		return
	}
	if e, mode, err := lstatAt(d, name); err == nil && mode.IsDir() && time.Since(e.ModTime) > staleTemp {
		_ = removeAllAt(d, name)
	}
}

// List reads a folder from the disk, leaving out what the scanner leaves out.
func (m *MountedSpace) List(_ context.Context, dir Ref) ([]Entry, error) {
	if _, err := CleanRel(dir.Path); err != nil {
		return nil, err
	}
	r, err := m.openRoot()
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	d, err := m.openDir(r, dir.Path)
	if err != nil {
		return nil, mapErr(err, false)
	}
	defer func() { _ = d.Close() }()
	depth := 0
	if dir.Path != "" {
		depth = strings.Count(dir.Path, "/") + 1
	}
	l, err := m.readDir(r, d, dir.Path, depth, false)
	if err != nil {
		return nil, mapErr(err, false)
	}
	return l.Entries, nil
}

// Open opens a file through the root. The object refuses to go on reading
// once the file changed on the disk (ErrChanged).
func (m *MountedSpace) Open(_ context.Context, ref Ref) (storage.Object, error) {
	if ref.Path == "" {
		return nil, ErrNotFound
	}
	r, err := m.openRoot()
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	f, err := OpenIn(r, ref.Path)
	if err != nil {
		return nil, mapErr(err, false)
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		if err == nil {
			err = fmt.Errorf("%w: not a file", ErrNotFound)
		}
		return nil, mapErr(err, false)
	}
	if err := m.guardData(r, ref.Path, fi); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &mountedObject{f: f, at: entryOf(fi.Name(), fi)}, nil
}

// mountedObject reads a file of a mounted space and checks after each read
// that it is still the version it opened.
type mountedObject struct {
	f  *os.File
	at Entry
}

func (o *mountedObject) Info() storage.Info {
	return storage.Info{Size: o.at.Size, ModTime: o.at.ModTime}
}

func (o *mountedObject) Read(p []byte) (int, error) {
	n, err := o.f.Read(p)
	fi, serr := o.f.Stat()
	if serr != nil {
		return 0, serr
	}
	// A write between the open and now changed the size, the mtime or the
	// ctime (a tool can set the mtime back, not the ctime): the bytes just
	// read may mix two versions, so none are given. The inode's change
	// counter (i_version, STATX_CHANGE_COOKIE) would also catch two writes
	// within one ctime tick, but Linux keeps it to itself (NFS export
	// only): statx gives user space no such field. Where this lies: a
	// same-size write within the file system's timestamp granularity
	// (coarse on some, a jiffy on ext4 without fine-grained timestamps).
	if fi.Size() != o.at.Size || !fi.ModTime().Equal(o.at.ModTime) || !changeTime(fi).Equal(o.at.ChangeTime) {
		return 0, ErrChanged
	}
	return n, err
}

func (o *mountedObject) Seek(offset int64, whence int) (int64, error) {
	return o.f.Seek(offset, whence)
}

func (o *mountedObject) Close() error { return o.f.Close() }

type ctxReader struct {
	ctx context.Context //nolint:containedctx // a reader bound to one call
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func (m *MountedSpace) writable() error {
	if m.ReadOnly() {
		return ErrReadOnly
	}
	return nil
}

// Write: see the type's comment.
func (m *MountedSpace) Write(ctx context.Context, dir Ref, name string, src io.Reader, opts WriteOptions) (Ref, Entry, error) {
	if err := m.writable(); err != nil {
		return Ref{}, Entry{}, err
	}
	rel, err := Join(dir.Path, name)
	if err != nil {
		return Ref{}, Entry{}, err
	}
	r, err := m.openRoot()
	if err != nil {
		return Ref{}, Entry{}, err
	}
	defer func() { _ = r.Close() }()
	d, err := m.openDir(r, dir.Path)
	if err != nil {
		return Ref{}, Entry{}, mapErr(err, false)
	}
	defer func() { _ = d.Close() }()
	if opts.Replace {
		if _, _, err := lstatAt(d, name); err == nil {
			if _, err := m.trashAt(r, d, name, opts.TrashBatch); err != nil {
				return Ref{}, Entry{}, err
			}
		}
	}
	tmp := tempPart + uuid.NewString()
	m.setWriting(tmp, true)
	defer m.setWriting(tmp, false)
	f, err := createAt(d, tmp)
	if err != nil {
		return Ref{}, Entry{}, mapErr(err, true)
	}
	_, err = io.Copy(f, ctxReader{ctx: ctx, r: src})
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = renameNoReplace(d, tmp, d, name)
	}
	if err != nil {
		_ = unlinkAt(d, tmp, false)
		return Ref{}, Entry{}, mapErr(err, true)
	}
	_ = d.Sync() // the rename itself survives a power cut
	e, _, err := lstatAt(d, name)
	if err != nil {
		return Ref{}, Entry{}, mapErr(err, false)
	}
	return Ref{Path: rel}, e, nil
}

// Mkdir creates a folder (mode 0750).
func (m *MountedSpace) Mkdir(_ context.Context, dir Ref, name string) (Ref, error) {
	if err := m.writable(); err != nil {
		return Ref{}, err
	}
	rel, err := Join(dir.Path, name)
	if err != nil {
		return Ref{}, err
	}
	r, err := m.openRoot()
	if err != nil {
		return Ref{}, err
	}
	defer func() { _ = r.Close() }()
	d, err := m.openDir(r, dir.Path)
	if err != nil {
		return Ref{}, mapErr(err, false)
	}
	defer func() { _ = d.Close() }()
	if err := mkdirAt(d, name, 0o750); err != nil {
		return Ref{}, mapErr(err, true)
	}
	return Ref{Path: rel, Dir: true}, nil
}

// Rename renames an item in its folder without replacing anything.
func (m *MountedSpace) Rename(ctx context.Context, ref Ref, name string) (Ref, error) {
	parent, _, err := split(ref.Path)
	if err != nil {
		return Ref{}, err
	}
	return m.Move(ctx, ref, Ref{Path: parent, Dir: true}, name)
}

// Move moves an item to another folder of the space without replacing anything.
func (m *MountedSpace) Move(_ context.Context, ref Ref, dir Ref, name string) (Ref, error) {
	if err := m.writable(); err != nil {
		return Ref{}, err
	}
	parent, base, err := split(ref.Path)
	if err != nil {
		return Ref{}, err
	}
	rel, err := Join(dir.Path, name)
	if err != nil {
		return Ref{}, err
	}
	if dir.Path == ref.Path || strings.HasPrefix(dir.Path, ref.Path+"/") {
		return Ref{}, ErrBadPath // a folder into itself
	}
	if rel == ref.Path {
		return ref, nil
	}
	r, err := m.openRoot()
	if err != nil {
		return Ref{}, err
	}
	defer func() { _ = r.Close() }()
	sd, err := m.openDir(r, parent)
	if err != nil {
		return Ref{}, mapErr(err, false)
	}
	defer func() { _ = sd.Close() }()
	dd, err := m.openDir(r, dir.Path)
	if err != nil {
		return Ref{}, mapErr(err, false)
	}
	defer func() { _ = dd.Close() }()
	if err := renameNoReplace(sd, base, dd, name); err != nil {
		return Ref{}, mapErr(err, true)
	}
	return Ref{Path: rel, Dir: ref.Dir}, nil
}

// Trash moves an item to .trash/<batch>/<name>.
func (m *MountedSpace) Trash(_ context.Context, ref Ref, batch string) (Ref, error) {
	if err := m.writable(); err != nil {
		return Ref{}, err
	}
	parent, base, err := split(ref.Path)
	if err != nil {
		return Ref{}, err
	}
	r, err := m.openRoot()
	if err != nil {
		return Ref{}, err
	}
	defer func() { _ = r.Close() }()
	d, err := m.openDir(r, parent)
	if err != nil {
		return Ref{}, mapErr(err, false)
	}
	defer func() { _ = d.Close() }()
	rel, err := m.trashAt(r, d, base, batch)
	if err != nil {
		return Ref{}, err
	}
	return Ref{Path: rel, Dir: ref.Dir}, nil
}

// trashAt moves name of the folder d to .trash/<batch>/<name>. Every folder
// of the way is opened without following links: a .trash swapped for a
// link is refused.
func (m *MountedSpace) trashAt(r *os.Root, d *os.File, name, batch string) (string, error) {
	rel, err := TrashRel(batch, name)
	if err != nil {
		return "", err
	}
	bd, err := m.openTrash(r, batch, true)
	if err != nil {
		return "", mapErr(err, true)
	}
	defer func() { _ = bd.Close() }()
	if err := renameNoReplace(d, name, bd, name); err != nil {
		return "", mapErr(err, true)
	}
	return rel, nil
}

// openTrash opens .trash/<batch>, creating both (mode 0700) when create.
// Creating is for putting an item in it: .trash must then be Orrby's own
// (trashDir), never a folder the disk only takes for it (#329). Reading
// and taking items out of a batch goes through readTrash: never in a
// .trash Orrby did not make either.
func (m *MountedSpace) openTrash(r *os.Root, batch string, create bool) (*os.File, error) {
	rd, err := OpenIn(r, "")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rd.Close() }()
	var td *os.File
	if create {
		td, err = m.trashDir(rd)
	} else {
		td, err = m.readTrash(rd)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = td.Close() }()
	if create {
		if err := mkdirAt(td, batch, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	return openDirAt(td, batch)
}

// openTrashParent opens the folder holding a trashed item, walking from
// .trash/<batch> one name at a time without following links.
func (m *MountedSpace) openTrashParent(r *os.Root, parts []string) (*os.File, error) {
	d, err := m.openTrash(r, parts[1], false)
	if err != nil {
		return nil, err
	}
	for _, p := range parts[2 : len(parts)-1] {
		next, err := openDirAt(d, p)
		_ = d.Close()
		if err != nil {
			return nil, err
		}
		d = next
	}
	return d, nil
}

// removeEmptyBatch removes .trash/<batch> once nothing is left in it.
func (m *MountedSpace) removeEmptyBatch(r *os.Root, batch string) {
	rd, err := OpenIn(r, "")
	if err != nil {
		return
	}
	defer func() { _ = rd.Close() }()
	td, err := m.readTrash(rd)
	if err != nil {
		return
	}
	defer func() { _ = td.Close() }()
	_ = unlinkAt(td, batch, true) // fails while not empty: fine
}

// Restore moves a trashed item back to dir under name, without replacing.
func (m *MountedSpace) Restore(_ context.Context, trashed Ref, dir Ref, name string) (Ref, error) {
	if err := m.writable(); err != nil {
		return Ref{}, err
	}
	if _, err := CleanTrashRel(trashed.Path); err != nil {
		return Ref{}, err
	}
	rel, err := Join(dir.Path, name)
	if err != nil {
		return Ref{}, err
	}
	parts := strings.Split(trashed.Path, "/")
	r, err := m.openRoot()
	if err != nil {
		return Ref{}, err
	}
	defer func() { _ = r.Close() }()
	sd, err := m.openTrashParent(r, parts)
	if err != nil {
		return Ref{}, mapErr(err, false)
	}
	defer func() { _ = sd.Close() }()
	dd, err := m.openDir(r, dir.Path)
	if err != nil {
		return Ref{}, mapErr(err, false)
	}
	defer func() { _ = dd.Close() }()
	if err := renameNoReplace(sd, parts[len(parts)-1], dd, name); err != nil {
		return Ref{}, mapErr(err, true)
	}
	m.removeEmptyBatch(r, parts[1])
	return Ref{Path: rel, Dir: trashed.Dir}, nil
}

// Retrash moves the item at ref back to trashed, where a Restore took it
// from, without replacing. .trash/<batch> is made again when the Restore
// removed it as empty; the folders below it were left in place.
func (m *MountedSpace) Retrash(_ context.Context, ref Ref, trashed Ref) error {
	if err := m.writable(); err != nil {
		return err
	}
	if _, err := CleanTrashRel(trashed.Path); err != nil {
		return err
	}
	parent, base, err := split(ref.Path)
	if err != nil {
		return err
	}
	parts := strings.Split(trashed.Path, "/")
	r, err := m.openRoot()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	d, err := m.openDir(r, parent)
	if err != nil {
		return mapErr(err, false)
	}
	defer func() { _ = d.Close() }()
	td, err := m.openTrash(r, parts[1], true)
	if err != nil {
		return mapErr(err, true)
	}
	for _, p := range parts[2 : len(parts)-1] {
		next, err := openDirAt(td, p)
		_ = td.Close()
		if err != nil {
			return mapErr(err, false)
		}
		td = next
	}
	defer func() { _ = td.Close() }()
	return mapErr(renameNoReplace(d, base, td, parts[len(parts)-1]), true)
}

// Delete removes an item for good, a folder with what is inside. A trashed
// item (a .trash/... ref) is removed from the trash.
func (m *MountedSpace) Delete(_ context.Context, ref Ref) error {
	if err := m.writable(); err != nil {
		return err
	}
	if ref.Path == "" {
		return ErrBadPath
	}
	name, err := relName(ref.Path)
	if err != nil {
		return err
	}
	r, err := m.openRoot()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	// Not os.Root.RemoveAll: it follows a folder of the way swapped for a
	// link that stays in the root, and would remove the same name there.
	parts := strings.Split(name, "/")
	d, err := m.openParent(r, parts, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // gone already, with its folder
	}
	if err != nil {
		return mapErr(err, false)
	}
	err = removeAllAt(d, parts[len(parts)-1])
	_ = d.Close()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return mapErr(err, true)
	}
	if parts := strings.Split(name, "/"); parts[0] == TrashDir {
		m.removeEmptyBatch(r, parts[1])
	}
	return nil
}

var _ WrittenRemover = (*MountedSpace)(nil)

// DeleteWritten removes the file Write wrote at ref and described as
// written (WrittenRemover), and nothing else: the name must still be a
// file with written's identity, removed by one unlinkat that never removes
// a folder. A folder, or another file, put at that name since is left
// (ErrExists); a name already gone is not an error. The file is never
// looked for in the trash: Write never writes there.
func (m *MountedSpace) DeleteWritten(_ context.Context, ref Ref, written Entry) error {
	if err := m.writable(); err != nil {
		return err
	}
	if ref.Path == "" || ref.Dir || written.Dir || written.ID == (FileID{}) {
		return ErrBadPath
	}
	name, err := relName(ref.Path)
	if err != nil {
		return err
	}
	parts := strings.Split(name, "/")
	if parts[0] == TrashDir {
		return ErrBadPath
	}
	r, err := m.openRoot()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	d, err := m.openDir(r, path.Join(parts[:len(parts)-1]...))
	if errors.Is(err, fs.ErrNotExist) {
		return nil // gone already, with its folder
	}
	if err != nil {
		return mapErr(err, false)
	}
	defer func() { _ = d.Close() }()
	last := parts[len(parts)-1]
	e, mode, err := lstatAt(d, last)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return mapErr(err, false)
	}
	if mode.Type() != 0 || e.ID != written.ID {
		return fmt.Errorf("%w: %s is no longer the file written there, it is left", ErrExists, ref.Path)
	}
	if err := unlinkAt(d, last, false); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return mapErr(err, true)
	}
	return nil
}

// Probe is what the checkup asks a mounted space (mount.<n>.*). It never
// writes to a read-only space.
type Probe struct {
	// Root is the problem with the root itself (ResolveRoot), "" if none.
	Root RootReason
	// Offline: the root is there but looks unmounted (Offline).
	Offline bool
	// Readable: the root can be listed. ReadErr is the errno name if not.
	Readable bool
	ReadErr  string
	// Writable: a test file .orrby-write-test-<uuid> could be created,
	// synced and removed at the root. Not tried in a read-only space.
	WriteTried bool
	Writable   bool
	WriteErr   string
	// FSType is the file system ("ext4", "nfs", "cifs", "fuse"...), from
	// statfs; Network is true for those fsnotify cannot watch.
	FSType  string
	Network bool
	// FSReadOnly: the file system is mounted read-only (ST_RDONLY).
	FSReadOnly bool
	// DataDirInside: the data directory is below the root through an alias
	// (looked for in the first probeDirs folders).
	DataDirInside bool
	// TrashTaken: the root holds a .trash Orrby did not make (readTrash:
	// another spelling, a link, a file, or a folder without the space's
	// mark), so nothing can be put in the trash of the space until it is
	// renamed on the disk. Not looked at in a read-only space.
	TrashTaken bool
}

// probeDirs bounds the folders ProbeMount looks through for the data
// directory; the scanner looks everywhere (Progress.Skipped[SkipDataDir]).
const probeDirs = 2000

// ProbeMount checks a mounted space for the checkup.
func ProbeMount(ctx context.Context, cfg MountConfig) Probe {
	var p Probe
	m, err := OpenMounted(cfg)
	if err != nil {
		var re *RootError
		if errors.As(err, &re) {
			p.Root = re.Reason
		} else {
			p.ReadErr = errnoName(err)
		}
		return p
	}
	abs := m.RootPath()
	p.FSType, p.Network, p.FSReadOnly, _ = fsInfo(abs)
	r, err := os.OpenRoot(abs)
	if err != nil {
		p.ReadErr = errnoName(err)
		return p
	}
	defer func() { _ = r.Close() }()
	rd, err := OpenIn(r, "")
	if err != nil {
		p.ReadErr = errnoName(err)
		return p
	}
	defer func() { _ = rd.Close() }()
	names, err := rd.Readdirnames(1)
	if err != nil && !errors.Is(err, io.EOF) {
		p.ReadErr = errnoName(err)
		return p
	}
	p.Readable = true
	if fi, err := r.Stat("."); err == nil && cfg.RootID != (FileID{}) {
		id, _ := FileIDOf(fi)
		st, _ := Offline(true, true, len(names) == 0, 1, id, cfg.RootID)
		p.Offline = st == StateOffline
	}
	if !cfg.ReadOnly && !p.Offline {
		p.WriteTried = true
		name := TempPrefix + "write-test-" + uuid.NewString()
		f, err := createAt(rd, name)
		if err == nil {
			_, err = f.WriteString("orrby")
			if err == nil {
				err = f.Sync()
			}
			_ = f.Close()
			if rerr := unlinkAt(rd, name, false); err == nil {
				err = rerr
			}
		}
		p.Writable = err == nil
		if err != nil {
			p.WriteErr = errnoName(err)
		}
	}
	if !cfg.ReadOnly && !p.Offline {
		p.TrashTaken = m.trashTaken(r)
	}
	p.DataDirInside = m.findDataDir(ctx, r)
	return p
}

// trashTaken tells whether the root's .trash is one Orrby did not make
// (readTrash), never making one.
func (m *MountedSpace) trashTaken(r *os.Root) bool {
	rd, err := OpenIn(r, "")
	if err != nil {
		return false
	}
	defer func() { _ = rd.Close() }()
	td, err := m.readTrash(rd)
	if err == nil {
		_ = td.Close()
	}
	return errors.Is(err, ErrTrashTaken)
}

// findDataDir looks breadth first through the first probeDirs folders for
// the data directory.
func (m *MountedSpace) findDataDir(ctx context.Context, r *os.Root) bool {
	if m.dataID == (FileID{}) {
		return false
	}
	queue, seen := []string{""}, 0
	for len(queue) > 0 && seen < probeDirs && ctx.Err() == nil {
		rel := queue[0]
		queue = queue[1:]
		seen++
		d, err := openDir(r, rel)
		if err != nil {
			continue
		}
		l, err := m.readDir(r, d, rel, strings.Count(rel, "/"), false)
		_ = d.Close()
		if err != nil {
			continue
		}
		if l.DataDir {
			return true
		}
		for _, e := range l.Entries {
			if e.Dir {
				queue = append(queue, strings.TrimPrefix(rel+"/"+e.Name, "/"))
			}
		}
	}
	return false
}
