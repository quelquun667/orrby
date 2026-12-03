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
)

// GoneGrace is how long an item missing from its folder stays indexed
// before it is removed, when a single folder was scanned: a move to
// another folder shows as a disappearance in one folder and an appearance
// in the other, and the watcher may scan them in either order. Within the
// grace, the appearance finds the node by identity and keeps its id. A full
// scan keeps them until it has seen every folder.
const GoneGrace = 5 * time.Second

// ErrSuspectEmpty: the root is empty while the index holds files, on the
// same device; nothing is removed until an admin confirms (Rescan with
// confirmEmpty).
var ErrSuspectEmpty = errors.New("space: the folder is empty while files were indexed")

// ErrRootReplaced: the root is another folder than the one indexed (another
// identity) and holds few of the indexed names: a disk unmounted and
// something written in the empty folder left. It is a suspect_empty
// (reason "replaced"): nothing is removed until an admin confirms, and the
// space comes back by itself when the indexed folder does.
var ErrRootReplaced = fmt.Errorf("%w: the folder was replaced", ErrSuspectEmpty)

// KeptShare is the share of the indexed names at the first level that a
// root of another identity must still hold to be taken as the same folder
// (a copy restored from a backup, a disk moved with rsync). A folder written
// in an empty mount point holds a few new names and none of the old ones
// (0 %), a copy nearly all of them (100 %): the two are far apart, and half
// way leaves room for what changed in between. Where it lies: a program
// that recreates the same first-level folders in the empty mount point
// (tested); then its subfolders' content replaces the indexed one.
const KeptShare = 0.5

// keptSample bounds the names checked at the first level.
const keptSample = 1000

type pendingGone struct {
	ix    Indexed
	until time.Time // zero: until the running full scan ends
}

// Scanner indexes one mounted space: a full scan (initial or periodic), or
// one folder (a watcher event, a listing that found the folder's mtime or
// ctime changed). One scan at a time per space; the manager keeps one full
// scan at a time for the whole instance.
type Scanner struct {
	space *MountedSpace
	index Index

	// OnDir is called with each folder indexed or seen again (the watcher
	// watches it); OnMoved with each folder found at a new path.
	OnDir   func(rel string)
	OnMoved func(oldRel, newRel string)
	// Save is called every ProgressEvery during a full scan.
	Save func(Progress)
	// Log receives what a scan decided on its own that an admin should
	// know (access entries removed); discarded when nil.
	Log *slog.Logger
	// OtherRoots returns the root identities of the other mounted spaces:
	// a folder with one of them (a bind mount of another space inside this
	// one) is skipped (SkipOtherSpace). Nil: none.
	OtherRoots func() []FileID

	mu      sync.Mutex // one scan at a time
	pmu     sync.Mutex // guards prog
	prog    Progress
	pending map[string]pendingGone // by node id; guarded by mu
	dirScan bool                   // a ScanDir runs, not a full scan; guarded by mu
	// first: the full scan running started on an empty index; nothing can
	// have moved, items are not looked up by identity. Guarded by mu.
	first bool
	now   func() time.Time
}

// NewScanner returns a scanner of sp into idx.
func NewScanner(sp *MountedSpace, idx Index) *Scanner {
	return &Scanner{
		space: sp, index: idx, now: time.Now,
		prog:    Progress{State: StatePending, Skipped: map[SkipReason]int64{}},
		pending: map[string]pendingGone{},
	}
}

// Progress returns the current progress (a copy).
func (s *Scanner) Progress() Progress {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	p := s.prog
	p.Offline = append([]string(nil), s.prog.Offline...)
	p.Skipped = make(map[SkipReason]int64, len(s.prog.Skipped))
	for k, v := range s.prog.Skipped {
		p.Skipped[k] = v
	}
	return p
}

func (s *Scanner) setState(st State, reason string) {
	s.pmu.Lock()
	s.prog.State, s.prog.Error = st, reason
	if st != StateScanning {
		s.prog.FinishedAt = s.now()
	}
	s.pmu.Unlock()
}

// Run scans the whole space without emptying a suspect_empty one.
func (s *Scanner) Run(ctx context.Context) error { return s.RunFull(ctx, false) }

// RunFull scans the whole space, breadth first, one transaction per folder,
// not following links to folders and not crossing into the data directory
// (SkipDataDir). Items missing from their folder are only removed at the
// end, once every folder was seen (a move keeps its node) and the root was
// checked again: a disk unmounted or a folder gone during the scan removes
// nothing. confirmEmpty lets a suspect_empty space empty its index.
//
// Once it ends, the files, folders and bytes shown are the index's totals
// (Totals), not what the scan counted: an offline or suspect_empty space
// keeps showing what its index keeps.
func (s *Scanner) RunFull(ctx context.Context, confirmEmpty bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pmu.Lock()
	last := s.prog
	s.prog = Progress{State: StateScanning, StartedAt: s.now(), Skipped: map[SkipReason]int64{}}
	s.pmu.Unlock()
	err := s.runFull(ctx, confirmEmpty)
	if ctx.Err() != nil {
		return err
	}
	if !s.indexTotals(ctx) && err != nil {
		// No totals from the index: the last ones known rather than what
		// a scan stopped short counted.
		s.pmu.Lock()
		s.prog.Files, s.prog.Dirs, s.prog.Bytes = last.Files, last.Dirs, last.Bytes
		s.pmu.Unlock()
	}
	return err
}

// indexTotals sets the files, folders and bytes of the progress from the
// index (Totals); false when the index cannot count them.
func (s *Scanner) indexTotals(ctx context.Context) bool {
	t, ok := s.index.(interface {
		Totals(context.Context) (int64, int64, int64, error)
	})
	if !ok {
		return false
	}
	f, d, b, err := t.Totals(ctx)
	if err != nil {
		return false
	}
	s.pmu.Lock()
	s.prog.Files, s.prog.Dirs, s.prog.Bytes = f, d, b
	s.pmu.Unlock()
	return true
}

func (s *Scanner) runFull(ctx context.Context, confirmEmpty bool) error {

	rootWas := s.space.RootID()
	abs, rootID, err := s.checkRoot(ctx, confirmEmpty, true)
	if err != nil {
		return s.fail(err)
	}
	s.space.accept(abs, rootID)
	// The data directory's identities may have changed since the last scan
	// (a restore, a new disk), and a crash may have left purges aside.
	if err := s.space.Maintain(ctx); err != nil && ctx.Err() == nil {
		s.log().Warn("mounted space: maintenance before the scan", "error", err)
	}
	count, err := s.index.Count(ctx)
	if err != nil {
		return s.fail(err)
	}
	s.first = count == 0
	defer func() { s.first = false }()
	r, err := s.space.openRoot()
	if err != nil {
		return s.fail(err)
	}
	defer func() { _ = r.Close() }()

	type item struct {
		rel    string
		depth  int
		wasDev uint64
	}
	queue := []item{{"", 0, rootWas.Dev}}
	seen := map[FileID]bool{rootID: true} // a bind mount can show a folder twice
	lastSave := s.now()
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return err // the mounts row stays "scanning": the next start scans again
		}
		it := queue[0]
		queue = queue[1:]
		dirs, err := s.scanDir(ctx, r, it.rel, it.depth, it.wasDev, time.Time{})
		switch {
		case err == nil:
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, ErrNotFound):
			continue // removed meanwhile: its parent's next scan sees it
		case errors.Is(err, fs.ErrPermission):
			s.skip(SkipDenied, 1)
			continue
		default:
			if _, _, rerr := s.checkRoot(ctx, confirmEmpty, false); rerr != nil {
				return s.fail(rerr) // the root went away during the scan
			}
			return s.fail(err)
		}
		for _, d := range dirs {
			if d.ID != (FileID{}) && seen[d.ID] {
				continue
			}
			seen[d.ID] = true
			queue = append(queue, item{joinRel(it.rel, d.Name), it.depth + 1, d.wasDev})
		}
		if s.Save != nil && s.now().Sub(lastSave) >= ProgressEvery {
			lastSave = s.now()
			s.Save(s.Progress())
		}
	}
	// Check the root again before removing anything.
	if _, now, err := s.checkRoot(ctx, confirmEmpty, false); err != nil {
		return s.fail(err)
	} else if now != rootID {
		return s.fail(ErrOffline)
	}
	if err := s.flush(ctx, true); err != nil {
		return s.fail(err)
	}
	s.setState(StateReady, "")
	return nil
}

// fail records why a scan stopped.
func (s *Scanner) fail(err error) error {
	var pe *fs.PathError
	switch {
	case errors.Is(err, ErrOffline):
		s.setState(StateOffline, "")
	case errors.Is(err, ErrRootReplaced):
		s.setState(StateSuspectEmpty, "replaced")
	case errors.Is(err, ErrSuspectEmpty):
		s.setState(StateSuspectEmpty, "")
	case errors.Is(err, fs.ErrPermission):
		s.setState(StateError, "denied")
	case errors.As(err, new(*RootError)):
		s.setState(StateError, "root")
	case errors.Is(err, context.Canceled):
	case errors.As(err, &pe):
		s.setState(StateError, "io")
	default:
		s.setState(StateError, "other")
	}
	return err
}

func (s *Scanner) skip(why SkipReason, n int64) {
	s.pmu.Lock()
	s.prog.Skipped[why] += n
	s.pmu.Unlock()
}

// checkRoot decides whether the root can be scanned (Offline): it returns
// its resolved path and identity, or ErrOffline, ErrSuspectEmpty,
// ErrRootReplaced, a *RootError. full runs ResolveRoot again (a root
// swapped for a link that leaves the mounts folder is refused). The root is
// opened once, without following any link, and its identity and content
// come from that descriptor: a folder swapped in meanwhile cannot lend its
// identity to another's content.
//
// A root of another identity that is not empty (the empty case is
// Offline's) is taken as the same folder only when it keeps the inode (a
// network share mounted again gets a new device number) or KeptShare of the
// indexed first-level names; otherwise ErrRootReplaced. confirmEmpty takes
// it as is.
func (s *Scanner) checkRoot(ctx context.Context, confirmEmpty, full bool) (string, FileID, error) {
	m := s.space
	abs := m.RootPath()
	if full {
		var err error
		abs, err = ResolveRoot(m.cfg.Root, m.cfg.MountsDir, m.cfg.DataDir)
		var re *RootError
		if errors.As(err, &re) && (re.Reason == RootMissing || re.Reason == RootNotDir) {
			return "", FileID{}, ErrOffline
		}
		if err != nil {
			return "", FileID{}, err
		}
	}
	d, err := openDirNoFollow(abs)
	if err != nil {
		return "", FileID{}, ErrOffline
	}
	defer func() { _ = d.Close() }()
	fi, err := d.Stat()
	if err != nil || !fi.IsDir() {
		return "", FileID{}, ErrOffline
	}
	id, _ := FileIDOf(fi)
	_, rerr := d.Readdirnames(1)
	empty := errors.Is(rerr, io.EOF)
	if rerr != nil && !empty {
		return "", FileID{}, rerr
	}
	count, err := s.index.Count(ctx)
	if err != nil {
		return "", FileID{}, err
	}
	last := m.RootID()
	switch st, off := Offline(true, true, empty, count, id, last); {
	case !off:
	case st == StateSuspectEmpty && confirmEmpty:
	case st == StateSuspectEmpty:
		return "", FileID{}, ErrSuspectEmpty
	default:
		return "", FileID{}, ErrOffline
	}
	if !confirmEmpty && !empty && count > 0 && last != (FileID{}) && id.Ino != last.Ino {
		kept, err := s.keptAtRoot(ctx, d)
		if err != nil {
			return "", FileID{}, err
		}
		if !kept {
			return "", FileID{}, ErrRootReplaced
		}
	}
	return abs, id, nil
}

// keptAtRoot reports whether the folder d holds KeptShare of the indexed
// first-level names (of the first keptSample).
func (s *Scanner) keptAtRoot(ctx context.Context, d *os.File) (bool, error) {
	kids, err := s.index.Children(ctx, "")
	if err != nil {
		return false, err
	}
	if len(kids) > keptSample {
		kids = kids[:keptSample]
	}
	found := 0
	for _, k := range kids {
		if hasName(d, path.Base(k.RelPath)) {
			found++
		}
	}
	return len(kids) == 0 || float64(found) >= KeptShare*float64(len(kids)), nil
}

// scanDir reads the folder rel from the disk, compares it with the index
// and applies the difference. Items missing go to the pending list until
// goneUntil (zero: until the full scan ends). It returns the folders found.
//
// Items are matched by name first, then the others by identity
// (findMoved): a node found at its own path in this folder is never also
// proposed as moved (a backup made by renaming, "mv a.txt a.txt~" then a
// new a.txt, keeps the node at a.txt).
//
// A subfolder that was another device than this folder when indexed
// (wasDev: this folder's device then, 0 unknown) and is now an empty folder
// on this folder's device is a disk unmounted below the root: its subtree
// is left as indexed (Progress.Offline), not scanned, nothing removed.
func (s *Scanner) scanDir(ctx context.Context, r *os.Root, rel string, depth int, wasDev uint64, goneUntil time.Time) ([]subDir, error) {
	d, err := openDir(r, rel)
	if err != nil {
		return nil, mapErr(err, false)
	}
	var here FileID
	var self Entry
	if fi, err := d.Stat(); err == nil {
		here, _ = FileIDOf(fi)
		self = entryOf(path.Base(rel), fi)
	}
	l, err := s.space.readDir(r, d, rel, depth, !s.space.ReadOnly())
	if err != nil {
		_ = d.Close()
		return nil, mapErr(err, false)
	}
	found := make([]Found, len(l.Entries))
	for i, e := range l.Entries {
		found[i] = Found{Entry: e}
	}
	_ = d.Close()
	children, err := s.index.Children(ctx, rel)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]Indexed, len(children))
	for _, c := range children {
		byName[path.Base(c.RelPath)] = c
	}
	var diff Diff
	var dirs []subDir
	var movedDirs [][2]string
	claimed := map[string]bool{} // nodes matched in this folder, by name or identity
	var unknown []Found
	var files, nDirs, bytes int64
	for _, e := range found {
		if e.Dir && s.otherRoot(e.ID) {
			s.skip(SkipOtherSpace, 1)
			continue
		}
		ix, ok := byName[e.Name]
		if ok && s.unmountedBelow(r, rel, wasDev, here, ix, e) {
			delete(byName, e.Name)
			claimed[ix.NodeID] = true
			delete(s.pending, ix.NodeID)
			continue
		}
		if e.Dir {
			dirs = append(dirs, subDir{Entry: e.Entry, wasDev: ix.ID.Dev})
			nDirs++
		} else {
			files++
			bytes += e.Size
		}
		if !ok {
			unknown = append(unknown, e)
			continue
		}
		delete(byName, e.Name)
		claimed[ix.NodeID] = true
		delete(s.pending, ix.NodeID) // back where it was
		switch {
		case ix.Dir != e.Dir:
			diff.Replaced = append(diff.Replaced, Replace{Old: ix, New: e}) // a file became a folder: a new item
		case !Same(ix, e.Entry) || ix.BirthNS != e.BirthNS:
			diff.Changed = append(diff.Changed, e)
		}
	}
	for _, e := range unknown {
		if s.first {
			diff.Added = append(diff.Added, e)
			continue
		}
		mv, ok, err := s.findMoved(ctx, r, joinRel(rel, e.Name), e, claimed)
		if err != nil {
			return nil, err
		}
		if !ok {
			diff.Added = append(diff.Added, e)
			continue
		}
		if mv.Revoke {
			s.log().Warn("mounted space: folder found again by its inode only, its access entries are removed",
				"from", mv.OldRel, "to", mv.NewRel)
		}
		diff.Moved = append(diff.Moved, mv)
		claimed[mv.NodeID] = true
		delete(s.pending, mv.NodeID)
		if e.Dir {
			movedDirs = append(movedDirs, [2]string{mv.OldRel, mv.NewRel})
		}
	}
	for _, ix := range byName {
		if !claimed[ix.NodeID] {
			s.pending[ix.NodeID] = pendingGone{ix: ix, until: goneUntil}
		}
	}
	if (s.dirScan || rel == "") && self.ID != (FileID{}) {
		// The folder's own dates, which listings compare with the disk. A
		// full scan updates a subfolder's from its parent; the root has none.
		diff.Self = &self
	}
	if len(diff.Added)+len(diff.Changed)+len(diff.Gone)+len(diff.Moved)+len(diff.Replaced) > 0 || diff.Self != nil {
		if err := s.index.Apply(ctx, rel, diff); err != nil {
			return nil, err
		}
	}
	s.pmu.Lock()
	if !s.dirScan {
		// A full scan's own count while it runs; a folder scan's totals
		// come from the index once it ends (scanDirs).
		s.prog.Files += files
		s.prog.Dirs += nDirs
		s.prog.Bytes += bytes
	}
	for k, v := range l.Skipped {
		s.prog.Skipped[k] += v
	}
	s.pmu.Unlock()
	if s.OnMoved != nil {
		for _, m := range movedDirs {
			s.OnMoved(m[0], m[1])
		}
	}
	if s.OnDir != nil {
		s.OnDir(rel)
	}
	return dirs, nil
}

// subDir is a folder found by scanDir, with its device when indexed (0: new).
type subDir struct {
	Entry
	wasDev uint64
}

// unmountedBelow reports whether the indexed folder ix, found as e in the
// folder rel (device here now, wasDev when indexed), is a disk unmounted
// below the root: it was another device than its folder, it now is an
// empty folder on its folder's device. It records it in Progress.Offline.
func (s *Scanner) unmountedBelow(r *os.Root, rel string, wasDev uint64, here FileID, ix Indexed, e Found) bool {
	if !ix.Dir || !e.Dir || wasDev == 0 || ix.ID.Dev == wasDev || ix.ID.Dev == e.ID.Dev || e.ID.Dev != here.Dev {
		return false
	}
	child := joinRel(rel, e.Name)
	d, err := openDir(r, child)
	if err != nil {
		return false
	}
	_, rerr := d.Readdirnames(1)
	_ = d.Close()
	if !errors.Is(rerr, io.EOF) {
		return false
	}
	s.log().Warn("mounted space: a disk below the root is not mounted, its folder is kept as indexed", "folder", child)
	s.pmu.Lock()
	s.prog.Offline = append(s.prog.Offline, child)
	s.pmu.Unlock()
	return true
}

// findMoved looks for the node of an item found at an unknown path: a live
// node with the same identity and kind whose own path no longer holds it
// (decision 1 of the phase 3bis contract), and that no other item of this
// folder claimed.
//
// The inode alone lies: ext4 hands a freed inode out again at once, so a
// new item can get the inode of one just deleted, and would take its access
// entries and links (and, for a folder, its content's through the paths
// below it). The birth time (statx btime) tells them apart: equal birth
// times are required when both are known. Then a file renamed and edited
// keeps its node. Without a birth time (NFS v3, vfat, some FUSE):
//   - a file must also have kept its size and its mtime (a rename keeps
//     both, a new file has a new mtime); a file renamed then edited is a
//     new file (its links are lost, never given to another file);
//   - a folder is taken over by its inode, but loses its access entries
//     (Move.Revoke, logged): a folder created on a reused inode gets
//     nobody's rights.
func (s *Scanner) findMoved(ctx context.Context, r *os.Root, newRel string, e Found, claimed map[string]bool) (Move, bool, error) {
	if e.ID == (FileID{}) {
		return Move{}, false, nil
	}
	cands, err := s.index.ByFileID(ctx, e.ID)
	if err != nil {
		return Move{}, false, err
	}
	for _, c := range cands {
		if claimed[c.NodeID] || c.RelPath == newRel || c.Dir != e.Dir {
			continue
		}
		births := c.BirthNS != 0 && e.BirthNS != 0
		switch {
		case births && c.BirthNS != e.BirthNS:
			continue // a new item on a reused inode
		case !births && !e.Dir && (c.Size != e.Size || c.MtimeNS != e.ModTime.UnixNano()):
			continue
		}
		// The item itself, never through a link: a link put at the old path
		// is not the file (it is never indexed), so the file moved.
		fi, err := LstatIn(r, c.RelPath)
		if err == nil {
			if id, _ := FileIDOf(fi); id == e.ID {
				continue // still there: a hard link
			}
		} else if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			continue // cannot tell: do not move
		}
		return Move{NodeID: c.NodeID, OldRel: c.RelPath, NewRel: newRel, Entry: e, Revoke: e.Dir && !births}, true, nil
	}
	return Move{}, false, nil
}

func (s *Scanner) otherRoot(id FileID) bool {
	if s.OtherRoots == nil || id == (FileID{}) {
		return false
	}
	for _, o := range s.OtherRoots() {
		if o == id {
			return true
		}
	}
	return false
}

func (s *Scanner) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return discardLog
}

var discardLog = slog.New(slog.NewTextHandler(io.Discard, nil))

// flush removes the pending items whose grace is over (every one when
// all), after checking the root: an unmounted disk or an emptied root
// removes nothing.
func (s *Scanner) flush(ctx context.Context, all bool) error {
	if len(s.pending) == 0 {
		return nil
	}
	now := s.now()
	var gone []Indexed
	for id, p := range s.pending {
		if all || (!p.until.IsZero() && now.After(p.until)) {
			gone = append(gone, p.ix)
			delete(s.pending, id)
		}
	}
	if len(gone) == 0 {
		return nil
	}
	if !all {
		if _, _, err := s.checkRoot(ctx, false, false); err != nil {
			for _, ix := range gone { // keep them for later
				s.pending[ix.NodeID] = pendingGone{ix: ix, until: now.Add(GoneGrace)}
			}
			return err
		}
	}
	return s.index.Apply(ctx, "", Diff{Gone: gone})
}

// FlushGone removes the items missing for longer than GoneGrace (the
// manager calls it now and then).
func (s *Scanner) FlushGone(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flush(ctx, false)
}

// ScanDir scans one folder, and the folders it finds that the index does
// not know yet, for the watcher while it sees every change (WatchOn): an
// item missing is removed after GoneGrace, by when the watcher has scanned
// the folder it went to. A folder that is gone, or not indexed yet, scans
// its parent instead.
func (s *Scanner) ScanDir(ctx context.Context, dirRel string) error {
	return s.scanDirs(ctx, dirRel, false)
}

// ScanDirListed is ScanDir when nothing says the folder an item went to will
// be scanned soon: a listing that found the folder changed, or a watcher
// that does not see every change (a network share, inotify full). An item
// missing stays indexed until the next full scan, which finds it wherever
// it went (its node, access entries and links follow it).
func (s *Scanner) ScanDirListed(ctx context.Context, dirRel string) error {
	return s.scanDirs(ctx, dirRel, true)
}

// Probe checks the root the way a full scan starts (nil: a full scan would
// go on). It returns nil without looking while a scan runs.
func (s *Scanner) Probe(ctx context.Context) error {
	if !s.mu.TryLock() {
		return nil
	}
	defer s.mu.Unlock()
	_, _, err := s.checkRoot(ctx, false, true)
	return err
}

func (s *Scanner) scanDirs(ctx context.Context, dirRel string, hold bool) error {
	if _, err := CleanRel(dirRel); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.space.openRoot()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	until := s.now().Add(GoneGrace)
	if hold {
		until = time.Time{} // until the next full scan
	}
	s.dirScan = true
	defer func() { s.dirScan = false }()
	defer func() {
		if ctx.Err() == nil {
			s.indexTotals(ctx)
		}
	}()
	queue := []string{dirRel}
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		rel := queue[0]
		queue = queue[1:]
		known := map[string]bool{}
		kids, err := s.index.Children(ctx, rel)
		switch {
		case errors.Is(err, ErrNotFound) && rel != "":
			queue = append(queue, parentRel(rel))
			continue
		case err != nil:
			return err
		}
		for _, k := range kids {
			known[k.RelPath] = true
		}
		depth := 0
		if rel != "" {
			depth = strings.Count(rel, "/") + 1
		}
		var wasDev uint64
		if rel == "" {
			wasDev = s.space.RootID().Dev
		} else if ix, err := s.index.Lookup(ctx, rel); err == nil {
			wasDev = ix.ID.Dev
		}
		dirs, err := s.scanDir(ctx, r, rel, depth, wasDev, until)
		if errors.Is(err, ErrNotFound) && rel != "" {
			queue = append(queue, parentRel(rel))
			continue
		}
		if err != nil {
			return err
		}
		for _, d := range dirs {
			if c := joinRel(rel, d.Name); !known[c] {
				queue = append(queue, c)
			}
		}
	}
	return s.flush(ctx, false)
}

func parentRel(rel string) string {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return rel[:i]
	}
	return ""
}
