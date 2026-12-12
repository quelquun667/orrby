package api

// The files routes in a mounted space (phase 3bis, builder B). The routes of
// files.go and upload.go resolve ids and check access exactly as in a managed
// space; then, for a mounted space, they reach the disk through the
// space.Space the mounts manager holds open, and keep the index (the nodes
// table) in step with what they did. Every name from a request goes through
// space.Join (the path rules of paths.go) before the disk.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/files"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/space"
)

// errMountNameInvalid refuses a name the path rules of a mounted space
// refuse (.trash at the root, Orrby's own .orrby-* names).
var errMountNameInvalid = &apiError{status: 422, code: "validation",
	message: "This name is reserved in this space.", fields: map[string]string{"name": auth.FieldInvalid}}

// fieldHidden: a name starting with "." in a mounted space that does not
// show hidden files: the item would vanish from Orrby at once (the scanner
// skips it) while it takes room on the disk.
const fieldHidden = "hidden"

// hiddenName refuses (422 name: hidden) a name starting with "." in a
// mounted space whose hidden files are not shown.
func hiddenName(ctx context.Context, q *store.Queries, sp store.Space, name string) error {
	if !isMounted(sp) || !strings.HasPrefix(name, ".") {
		return nil
	}
	m, err := q.GetMount(ctx, sp.ID)
	if err != nil {
		return fmt.Errorf("get the mounts row of %d: %w", sp.ID, err)
	}
	if m.ShowHidden {
		return nil
	}
	return &apiError{status: 422, code: "validation",
		message: "Hidden names (starting with a dot) are not shown in this space.",
		fields:  map[string]string{"name": fieldHidden}}
}

// maxNameTries bounds the "name (2)" tries when the disk holds names the
// index does not know yet.
const maxNameTries = 20

// noMounts is the mounts manager of a server built without one: it knows no
// mounted space, so their files answer 503 and their listings come from the
// index.
type noMounts struct{}

var _ space.Mounts = noMounts{}

func (noMounts) Space(int64) (*space.MountedSpace, error) { return nil, space.ErrNoSuchMount }
func (noMounts) Status(int64) (space.Status, error)       { return space.Status{}, space.ErrNoSuchMount }
func (noMounts) Add(context.Context, int64) error         { return nil }
func (noMounts) Remove(int64) error                       { return nil }
func (noMounts) Rescan(int64, bool) error                 { return space.ErrNoSuchMount }
func (noMounts) RescanDir(context.Context, int64, string) error {
	return nil
}
func (noMounts) Update(int64, bool, bool) error { return nil }

// openMountOf adapts Mounts.Space to the space.Space interface the routes
// use (tests hand their own).
func openMountOf(m space.Mounts) func(int64) (space.Space, error) {
	return func(id int64) (space.Space, error) {
		ms, err := m.Space(id)
		if err != nil {
			return nil, err
		}
		if ms == nil {
			return nil, space.ErrNoSuchMount
		}
		return ms, nil
	}
}

// isMounted reports whether sp is a mounted space.
func isMounted(sp store.Space) bool { return spaceKind(sp) == access.Mounted }

// mountedDecision decides, before any disk access, whether a caller whose
// level is level may do action in a mounted space: 404 without any access
// (as in a managed space), 403 for a change in a read-only space or below
// the level the action needs, 503 when the folder is not available. It is
// pure: the routes call it once they know the level and whether the
// manager holds the space open.
func mountedDecision(level access.Level, action access.Action, readOnly, available bool) error {
	switch {
	case level == access.None:
		return errNodeNotFound
	case readOnly && (action == access.Upload || action == access.Modify || action == access.Manage):
		return errForbidden
	case !access.Allows(level, action):
		return errForbidden
	case !available:
		return errSpaceOffline
	}
	return nil
}

// mountFor returns the open mounted space sp for a caller with level who
// does action, or the answer of mountedDecision.
func (s *Server) mountFor(sp store.Space, level access.Level, action access.Action) (space.Space, error) {
	ms, err := s.openMount(sp.ID)
	if derr := mountedDecision(level, action, sp.ReadOnly, err == nil); derr != nil {
		return nil, derr
	}
	return ms, nil
}

// diskError maps an error of a mounted space to its answer; an error that is
// none of the space errors is wrapped as an internal one.
func diskError(op string, err error) error {
	if err == nil {
		return nil
	}
	if ae := mountError(err); ae != nil {
		return ae
	}
	if errors.Is(err, space.ErrReserved) || errors.Is(err, space.ErrBadName) {
		return errMountNameInvalid
	}
	if errors.Is(err, space.ErrOutside) || errors.Is(err, space.ErrBadPath) || errors.Is(err, os.ErrNotExist) {
		return errNodeNotFound
	}
	return fmt.Errorf("%s: %w", op, err)
}

// relOf is the path of a node of a mounted space ("" for the root, nil).
func relOf(n *store.Node) string {
	if n == nil {
		return ""
	}
	return n.RelPath.String
}

// dirRef is the ref of a folder of a mounted space.
func dirRef(folder *store.Node) space.Ref { return space.Ref{Path: relOf(folder), Dir: true} }

// nodeRef is the ref of a live node of a mounted space.
func nodeRef(n store.Node) space.Ref { return space.Ref{Path: n.RelPath.String, Dir: n.IsDir} }

// fsColumns are a disk entry's identity as the nodes table keeps it.
func fsColumns(e space.Entry) (dev, ino, mtime, ctime sql.NullInt64) {
	dev = sql.NullInt64{Int64: int64(e.ID.Dev), Valid: e.ID != (space.FileID{})} //nolint:gosec // the bits, see migration 7
	ino = sql.NullInt64{Int64: int64(e.ID.Ino), Valid: e.ID != (space.FileID{})} //nolint:gosec // the bits, see migration 7
	mtime = sql.NullInt64{Int64: e.ModTime.UnixNano(), Valid: !e.ModTime.IsZero()}
	ctime = sql.NullInt64{Int64: e.ChangeTime.UnixNano(), Valid: !e.ChangeTime.IsZero()}
	return dev, ino, mtime, ctime
}

// folderChanged reports whether a folder of the index looks changed on the
// disk (decision 3 of the contract): its mtime or ctime differ. A folder's
// times move when entries are added, removed or renamed in it, not when a
// file inside is rewritten: the watcher or the rescan catch that.
func folderChanged(n store.Node, e space.Entry) bool {
	return !n.FsMtimeNs.Valid || !n.FsCtimeNs.Valid ||
		n.FsMtimeNs.Int64 != e.ModTime.UnixNano() || n.FsCtimeNs.Int64 != e.ChangeTime.UnixNano()
}

// rescanGap is the least time between two scans of one folder asked by
// listings: a client listing in a loop costs one readdir every 5 s, not one
// per request. The watcher and the hourly rescan see the rest.
const rescanGap = 5 * time.Second

// listScansMax bounds the folders listScans remembers; past it, the ones
// scanned more than rescanGap ago are forgotten.
const listScansMax = 4096

// dirKey names a folder of a mounted space.
type dirKey struct {
	spaceID int64
	rel     string
}

// listScans gates the scans listings ask for: one at a time per folder (the
// others wait for it), and at most one per rescanGap.
type listScans struct {
	mu      sync.Mutex
	running map[dirKey]chan struct{}
	last    map[dirKey]time.Time
}

// begin reports whether the caller scans key now; when not, it has waited
// for the scan already running, or the last one is recent enough. done
// must be called after a scan begun.
func (l *listScans) begin(ctx context.Context, key dirKey, now time.Time) (bool, func()) {
	l.mu.Lock()
	if l.running == nil {
		l.running, l.last = map[dirKey]chan struct{}{}, map[dirKey]time.Time{}
	}
	if ch, ok := l.running[key]; ok {
		l.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
		}
		return false, nil
	}
	if t, ok := l.last[key]; ok && now.Sub(t) < rescanGap && now.Sub(t) > -rescanGap {
		l.mu.Unlock()
		return false, nil
	}
	if len(l.last) >= listScansMax {
		for k, t := range l.last {
			if now.Sub(t) >= rescanGap {
				delete(l.last, k)
			}
		}
	}
	ch := make(chan struct{})
	l.running[key], l.last[key] = ch, now
	l.mu.Unlock()
	return true, func() {
		l.mu.Lock()
		delete(l.running, key)
		l.mu.Unlock()
		close(ch)
	}
}

// refreshListing scans a folder of a mounted space before it is listed when
// the disk says it changed: its mtime or ctime differ from the ones the
// index keeps (the root's are in its mounts row). The scan is gated by
// listScans and records the folder's times itself (Index.Apply, as read
// before the folder's content). The times taken here, before the scan, are
// recorded again only once the folder was really scanned: a manager that
// skipped it (space.ErrScanBusy: a full scan runs and may have passed it)
// leaves it to look changed. Recording older times than the scan's costs
// one more scan at the next listing, never a missed change. It never fails
// the listing: an offline space is listed from the index.
func (s *Server) refreshListing(ctx context.Context, fa folderAccess) {
	ms, err := s.openMount(fa.Space.ID)
	if err != nil {
		return
	}
	rel := relOf(fa.Folder)
	e, err := ms.Stat(ctx, dirRef(fa.Folder))
	if err != nil {
		return
	}
	if fa.Folder != nil {
		if !folderChanged(*fa.Folder, e) {
			return
		}
	} else {
		m, err := s.q.GetMount(ctx, fa.Space.ID)
		if err != nil || !folderChanged(store.Node{FsMtimeNs: m.RootMtimeNs, FsCtimeNs: m.RootCtimeNs}, e) {
			return
		}
	}
	scan, done := s.listScans.begin(ctx, dirKey{fa.Space.ID, rel}, s.now())
	if !scan {
		return
	}
	defer done()
	if err := s.mounts.RescanDir(ctx, fa.Space.ID, rel); err != nil {
		if ctx.Err() == nil && !errors.Is(err, space.ErrScanBusy) {
			s.logger.WarnContext(ctx, "mounted space: scan a listed folder", "space", fa.Space.ID,
				"error", err.Error())
		}
		return
	}
	_, _, mtime, ctime := fsColumns(e)
	if fa.Folder != nil {
		err = s.q.SetMountedDirTimes(ctx, store.SetMountedDirTimesParams{FsMtimeNs: mtime, FsCtimeNs: ctime, ID: fa.Folder.ID})
	} else {
		err = s.q.SetMountRootTimes(ctx, store.SetMountRootTimesParams{RootMtimeNs: mtime, RootCtimeNs: ctime, SpaceID: fa.Space.ID})
	}
	if err != nil && ctx.Err() == nil {
		s.logger.WarnContext(ctx, "mounted space: record the times of a listed folder", "space", fa.Space.ID,
			"error", err.Error())
	}
}

// scanOf is where the index of a mounted space stands, for GET /spaces and
// the listings; nil for another kind.
func (s *Server) scanOf(sp store.Space) *spaceScanJSON {
	if !isMounted(sp) {
		return nil
	}
	st, err := s.mounts.Status(sp.ID)
	switch {
	case err == nil:
		return &spaceScanJSON{State: st.Progress.State, Files: st.Progress.Files}
	case errors.Is(err, space.ErrOffline):
		return &spaceScanJSON{State: space.StateOffline}
	}
	return &spaceScanJSON{State: space.StatePending}
}

// usedNames returns the names of the live items of a folder.
func usedNames(ctx context.Context, q *store.Queries, spaceID int64, parentID string) (map[string]bool, error) {
	names, err := q.ListChildNames(ctx, store.ListChildNamesParams{SpaceID: spaceID, ParentID: nullID(parentID)})
	if err != nil {
		return nil, fmt.Errorf("list names in %q: %w", parentID, err)
	}
	used := make(map[string]bool, len(names))
	for _, n := range names {
		used[n] = true
	}
	return used, nil
}

// onDisk runs a disk operation under name in a folder, taking the next
// "name (2)" while the name is taken (in the index or on the disk) when
// rename is set; otherwise a taken name is 422 name: taken. Every name goes
// through space.Join first.
func onDisk(dirRel, name string, isDir, rename bool, used map[string]bool, op func(name string) error) (string, error) {
	if used[name] {
		if !rename {
			return "", errNameTaken
		}
		name = files.UniqueName(name, isDir, func(s string) bool { return used[s] })
	}
	for range maxNameTries {
		if _, err := space.Join(dirRel, name); err != nil {
			return "", diskError("check the name", err)
		}
		err := op(name)
		if !errors.Is(err, space.ErrExists) {
			return name, diskError("write to the disk", err)
		}
		if !rename {
			return "", errNameTaken
		}
		used[name] = true
		name = files.UniqueName(name, isDir, func(s string) bool { return used[s] })
	}
	return "", errNameTaken
}

// indexMounted records an item a route made on the disk, in the caller's
// transaction: the same upsert as space.StoreIndex.Put (MountIndexPut), so
// the node the scanner may have made for that path meanwhile is updated
// with what the route wrote and keeps its id, or a new one is created. Put
// itself runs on the database handle, outside the transaction: inside a
// write transaction it would wait for the lock this transaction holds. The
// creation is recorded only for a new node.
func indexMounted(ctx context.Context, q *store.Queries, n newNode, rel string, e space.Entry) (store.Node, error) {
	relPath := sql.NullString{String: rel, Valid: true}
	_, err := q.GetLiveNodeByRelPath(ctx, store.GetLiveNodeByRelPathParams{SpaceID: n.SpaceID, RelPath: relPath})
	known := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return store.Node{}, fmt.Errorf("find %q in the index: %w", rel, err)
	}
	dev, ino, mtimeNs, ctimeNs := fsColumns(e)
	size := n.Size
	if n.IsDir {
		size = 0
	}
	now := n.Now.Unix()
	id, err := q.MountIndexPut(ctx, store.MountIndexPutParams{
		ID: uuid.NewString(), SpaceID: n.SpaceID, ParentID: nullID(n.ParentID), Name: n.Name,
		IsDir: n.IsDir, Size: size, Mime: n.Mime, RelPath: relPath,
		Mtime: sql.NullInt64{Int64: e.ModTime.Unix(), Valid: !e.ModTime.IsZero()},
		FsDev: dev, FsIno: ino, FsMtimeNs: mtimeNs, FsCtimeNs: ctimeNs,
		FsBtimeNs: sql.NullInt64{Int64: e.BirthNS, Valid: e.BirthNS != 0}, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		return store.Node{}, fmt.Errorf("index %q: %w", rel, err)
	}
	node, err := q.GetNode(ctx, id)
	if err != nil {
		return store.Node{}, fmt.Errorf("get the indexed node %s: %w", id, err)
	}
	if known {
		return node, nil
	}
	return node, recordEvent(ctx, q, nodeEvent{Node: node, Type: "create", UserID: n.UserID, At: n.Now})
}

// mkdirMounted creates a folder in a mounted space, on the disk then in the
// index, in the caller's transaction.
func (s *Server) mkdirMounted(ctx context.Context, q *store.Queries, fa folderAccess, n newNode) (store.Node, error) {
	ms, err := s.mountFor(fa.Space, fa.Level, access.Modify)
	if err != nil {
		return store.Node{}, err
	}
	if err := hiddenName(ctx, q, fa.Space, n.Name); err != nil {
		return store.Node{}, err
	}
	used, err := usedNames(ctx, q, n.SpaceID, n.ParentID)
	if err != nil {
		return store.Node{}, err
	}
	var ref space.Ref
	n.Name, err = onDisk(relOf(fa.Folder), n.Name, true, n.Rename, used, func(name string) (err error) {
		ref, err = ms.Mkdir(ctx, dirRef(fa.Folder), name)
		return err
	})
	if err != nil {
		return store.Node{}, err
	}
	e, err := ms.Stat(ctx, ref)
	if err != nil {
		return store.Node{}, diskError("stat the new folder", err)
	}
	return indexMounted(ctx, q, n, ref.Path, e)
}

// placeMounted renames or moves a node of a mounted space on the disk, then
// gives it and everything under it their new paths in the index. to is the
// folder it ends in.
//
// The disk does not roll back with the transaction (#105): placeMounted
// returns what moves the item back, for the caller to run when the
// transaction does not commit. When the index refuses here, it moves the
// item back itself before it returns the error.
func (s *Server) placeMounted(ctx context.Context, q *store.Queries, na nodeAccess, to folderAccess, name string, moved bool) (func(context.Context), error) {
	ms, err := s.checkPlaceMounted(ctx, q, na, to, name)
	if err != nil {
		return nil, err
	}
	var ref space.Ref
	if moved {
		ref, err = ms.Move(ctx, nodeRef(na.Node), dirRef(to.Folder), name)
	} else {
		ref, err = ms.Rename(ctx, nodeRef(na.Node), name)
	}
	if err != nil {
		return nil, diskError("move on the disk", err)
	}
	back := func(ctx context.Context) { s.placeBackMounted(ctx, ms, na, ref) }
	_, err = q.MoveMountedPaths(ctx, store.MoveMountedPathsParams{
		NewRel: sql.NullString{String: ref.Path, Valid: true}, OldRel: na.Node.RelPath.String, SpaceID: na.Node.SpaceID})
	if err != nil {
		back(ctx)
		return nil, fmt.Errorf("move the paths under %s: %w", na.Node.ID, err)
	}
	return back, nil
}

// placeBackMounted moves back on the disk an item placeMounted put at ref,
// once the index has not followed (#105): to the folder it was in, under its
// name, which the index still gives it. Like every move on the disk it
// replaces nothing. When it fails, the log says where the item is now and
// where the index has it; the next scan of the space finds it at its new
// place.
func (s *Server) placeBackMounted(ctx context.Context, ms space.Space, na nodeAccess, ref space.Ref) {
	if _, err := ms.Move(ctx, ref, dirRef(na.Parent.Folder), na.Node.Name); err != nil {
		s.logger.ErrorContext(ctx, "mounted space: a move the index did not record stays on the disk",
			slog.String("node", na.Node.ID), slog.String("on_disk", ref.Path),
			slog.String("in_index", na.Node.RelPath.String), slog.String("error", err.Error()))
	}
}

// checkPlaceMounted checks, before anything moves, what placeMounted would
// refuse in na's mounted space: the space open for changes, and name in
// the folder to (the path rules, a hidden name). A move that replaces runs
// it before the replaced item goes to the trash (#96).
func (s *Server) checkPlaceMounted(ctx context.Context, q *store.Queries, na nodeAccess, to folderAccess, name string) (space.Space, error) {
	ms, err := s.mountFor(na.Parent.Space, na.Level, access.Modify)
	if err != nil {
		return nil, err
	}
	if _, err := space.Join(relOf(to.Folder), name); err != nil {
		return nil, diskError("check the name", err)
	}
	if err := hiddenName(ctx, q, na.Parent.Space, name); err != nil {
		return nil, err
	}
	return ms, nil
}

// trashMounted moves a node of a mounted space into its .trash folder, and
// records where the batch now sits. Run after setDeletedAt stamped batch.
//
// The disk does not roll back with the transaction (#105, #111):
// trashMounted returns what brings the item back from .trash, for the
// caller to run when the transaction does not commit. When the index
// refuses here, it brings the item back itself before it returns the error.
func (s *Server) trashMounted(ctx context.Context, q *store.Queries, na nodeAccess, batch string) (func(context.Context), error) {
	ms, err := s.mountFor(na.Parent.Space, na.Level, access.Modify)
	if err != nil {
		return nil, err
	}
	ref, err := ms.Trash(ctx, nodeRef(na.Node), batch)
	if err != nil {
		return nil, diskError("move to the trash", err)
	}
	back := func(ctx context.Context) { s.untrashBackMounted(ctx, ms, na, ref) }
	_, err = q.TrashMountedPaths(ctx, store.TrashMountedPathsParams{
		TrashRel: sql.NullString{String: ref.Path, Valid: true}, OldRel: na.Node.RelPath.String,
		SpaceID: na.Node.SpaceID, TrashBatch: sql.NullString{String: batch, Valid: true}})
	if err != nil {
		back(ctx)
		return nil, fmt.Errorf("record the trash paths of %s: %w", na.Node.ID, err)
	}
	return back, nil
}

// untrashBackMounted brings back from .trash on the disk an item
// trashMounted put at trashed, once the index has not followed: to the
// folder it was in, under its name, which the index still gives it. Like
// every move on the disk it replaces nothing. When it fails, the log says
// where the item is now and where the index has it; the next scan of the
// space, which does not look into .trash, forgets it.
func (s *Server) untrashBackMounted(ctx context.Context, ms space.Space, na nodeAccess, trashed space.Ref) {
	if _, err := ms.Restore(ctx, trashed, dirRef(na.Parent.Folder), na.Node.Name); err != nil {
		s.logger.ErrorContext(ctx, "mounted space: a trash the index did not record stays on the disk",
			slog.String("node", na.Node.ID), slog.String("on_disk", trashed.Path),
			slog.String("in_index", na.Node.RelPath.String), slog.String("error", err.Error()))
	}
}

// restoreUndo sends an item restoreMounted brought back to the .trash batch
// it came from, on the disk, once the transaction that should have recorded
// the restore did not commit (#112).
type restoreUndo struct {
	ms       space.Space
	restored space.Ref // where the item is now
	trashed  space.Ref // where it was in .trash, and goes back to
	batch    string
}

// restoreMounted brings a trashed node of a mounted space back into the
// folder fa under a free name, and moves its batch's paths. Run before the
// batch is cleared. It returns the name used, and what puts the item back in
// its .trash when the transaction does not commit (nil when nothing was
// moved on the disk).
func (s *Server) restoreMounted(ctx context.Context, q *store.Queries, fa folderAccess, n store.Node, target string) (string, *restoreUndo, error) {
	if !n.TrashRelPath.Valid {
		// Trashed with its folder, but recorded nowhere in .trash: nothing
		// on the disk to bring back.
		return "", nil, errNodeNotFound
	}
	ms, err := s.mountFor(fa.Space, fa.Level, access.Modify)
	if err != nil {
		return "", nil, err
	}
	used, err := usedNames(ctx, q, n.SpaceID, target)
	if err != nil {
		return "", nil, err
	}
	trashed := space.Ref{Path: n.TrashRelPath.String, Dir: n.IsDir}
	var ref space.Ref
	var undo *restoreUndo
	name, err := onDisk(relOf(fa.Folder), n.Name, n.IsDir, true, used, func(name string) (err error) {
		ref, err = ms.Restore(ctx, trashed, dirRef(fa.Folder), name)
		if err != nil {
			return err
		}
		// Recorded once the paths below are the index's: until then, the
		// disk may have to take the item back as it was.
		undo = &restoreUndo{ms: ms, restored: ref, trashed: trashed, batch: n.TrashBatch.String}
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	_, err = q.RestoreMountedPaths(ctx, store.RestoreMountedPathsParams{
		NewRel: sql.NullString{String: ref.Path, Valid: true}, OldRel: n.RelPath.String,
		SpaceID: n.SpaceID, TrashBatch: n.TrashBatch})
	if err != nil {
		return "", undo, fmt.Errorf("restore the paths of %s: %w", n.ID, err)
	}
	return name, undo, nil
}

// undoRestore puts an item restoreMounted brought back to the .trash batch it
// came from, when the restore does not commit: the index then still has it in
// the trash, and the disk must agree (#112). It runs outside the transaction
// that failed, and never fails the request: when the disk refuses too, the
// item stays where the restore left it, and the log names both paths.
func (s *Server) undoRestore(ctx context.Context, u *restoreUndo) {
	if u == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	goesBack := fmt.Sprintf("%s/%s", space.TrashDir, u.batch)
	if _, err := u.ms.Trash(ctx, u.restored, u.batch); err != nil {
		s.logger.ErrorContext(ctx, "mounted space: restore: the item stays restored on the disk",
			slog.String("path", u.restored.Path),
			slog.String("trash", u.trashed.Path),
			slog.String("back to", goesBack),
			slog.String("error", err.Error()))
	}
}

// purge is a delete for good left to do once its transaction is committed.
// A mounted space is a space.Purger: PurgeLater only renames the item to
// .trash/.purge-<token> (fast, inside the transaction, which holds the write
// lock of the whole instance) and FinishPurge removes it after the commit;
// a .purge-* a crash left behind goes at the next Maintain. Only a space
// that is no Purger (none in production) is deleted from after the commit.
type purge struct {
	pg    space.Purger
	token string      // from PurgeLater
	del   space.Space // a space that is no Purger: Delete after the commit
	ref   space.Ref
}

// purgeTarget returns the open mounted space a trashed node is deleted from
// for good, nil when there is nothing to do on a disk (another kind of
// space, an item with no place in the trash folder), or the refusal of
// mountFor (offline, read-only: skipUnwritable keeps the item for later).
func (s *Server) purgeTarget(sp store.Space, n store.Node) (space.Space, error) {
	if !isMounted(sp) || !n.TrashRelPath.Valid {
		return nil, nil //nolint:nilnil // nothing to delete on a disk
	}
	return s.mountFor(sp, access.Write, access.Modify)
}

// setAside sets a trashed node of ms aside for deletion: the last step of
// the transaction that deletes its nodes, so a failure before it leaves
// the disk untouched. Nothing for a nil ms.
func setAside(ctx context.Context, ms space.Space, n store.Node) (*purge, error) {
	if ms == nil {
		return nil, nil //nolint:nilnil // nothing to delete on a disk
	}
	ref := space.Ref{Path: n.TrashRelPath.String, Dir: n.IsDir}
	pg, ok := ms.(space.Purger)
	if !ok {
		return &purge{del: ms, ref: ref}, nil
	}
	token, err := pg.PurgeLater(ctx, ref.Path)
	if err != nil {
		return nil, diskError("set aside for deletion", err)
	}
	return &purge{pg: pg, token: token}, nil
}

// purgeTx runs fn in a transaction; fn deletes nodes and ends with setAside,
// whose purge it returns. Once committed, the purge is finished; when the
// transaction fails after setAside (the commit itself), what was set aside
// is put back where it was (CancelPurge), so the disk matches the index.
func (s *Server) purgeTx(ctx context.Context, fn func(q *store.Queries) (*purge, error)) error {
	var p *purge
	err := s.withTx(ctx, func(q *store.Queries) error {
		var err error
		p, err = fn(q)
		return err
	})
	if err != nil {
		s.cancelPurge(ctx, p)
		return err
	}
	s.finishPurges(ctx, p)
	return nil
}

// cancelPurge puts back what a failed transaction set aside. A failure is
// logged: the item then stays aside and the next Maintain removes it.
func (s *Server) cancelPurge(ctx context.Context, p *purge) {
	if p == nil || p.token == "" {
		return
	}
	ctx = context.WithoutCancel(ctx)
	c, ok := p.pg.(space.PurgeCanceler)
	if !ok {
		s.logger.WarnContext(ctx, "mounted space: cannot put back an item set aside for deletion")
		return
	}
	if err := c.CancelPurge(ctx, p.token); err != nil {
		s.logger.WarnContext(ctx, "mounted space: put back an item set aside for deletion", slog.String("error", err.Error()))
	}
}

// finishPurges deletes from the disk what committed transactions set
// aside, outside any transaction and whatever happens to the request. A
// failure is logged: Maintain finishes a .purge-* left behind.
func (s *Server) finishPurges(ctx context.Context, list ...*purge) {
	ctx = context.WithoutCancel(ctx)
	for _, p := range list {
		if p == nil {
			continue
		}
		var err error
		switch {
		case p.pg != nil:
			err = p.pg.FinishPurge(ctx, p.token)
		case p.del != nil:
			err = p.del.Delete(ctx, p.ref)
		}
		if err != nil {
			s.logger.WarnContext(ctx, "mounted space: delete for good", slog.String("error", err.Error()))
		}
	}
}

// openMounted opens a file of a mounted space for a download.
func (s *Server) openMounted(ctx context.Context, na nodeAccess) (io.ReadSeekCloser, error) {
	ms, err := s.mountFor(na.Parent.Space, na.Level, access.View)
	if err != nil {
		return nil, err
	}
	obj, err := ms.Open(ctx, nodeRef(na.Node))
	if err != nil {
		return nil, diskError("open", err)
	}
	return obj, nil
}

// storeMountedUpload finishes an upload into a mounted space (decision 4):
// the received file is written by the space (a hidden file, then a rename
// that replaces nothing), then indexed. If the node cannot be committed
// (the space was removed meanwhile, the uploader lost access), the written
// file is deleted again. Mounted spaces count in no quota.
//
// recheck, when set, runs first in the transaction that indexes the file,
// with its queries: a derived file checks there again that its original
// may still be read (derivedTarget).
func (s *Server) storeMountedUpload(ctx context.Context, user store.User, uploadID, dataPath string, size int64, target uploadTarget,
	recheck func(ctx context.Context, q *store.Queries) error) (store.Node, error) {
	fa, err := accessFolder(ctx, s.q, user, target.SpaceID, target.ParentID)
	if err != nil {
		return store.Node{}, err
	}
	ms, err := s.mountFor(fa.Space, fa.Level, access.Upload)
	if err != nil {
		return store.Node{}, err
	}
	// The file type rules (#329): each caller checks them before the file
	// reaches the disk (storeUpload, which logs the refusal; derived.go and
	// addon_blobs.go, which answer ErrFileTypeBlocked), and the check where
	// the file is indexed, below, decides; a file it refuses leaves the disk
	// again. No second check here: no test could tell it from the callers'.
	used, err := usedNames(ctx, s.q, target.SpaceID, target.ParentID)
	if err != nil {
		return store.Node{}, err
	}
	f, err := os.Open(dataPath) //nolint:gosec // the upload's own data file
	if err != nil {
		return store.Node{}, fmt.Errorf("upload %s: open the data: %w", uploadID, err)
	}
	defer func() { _ = f.Close() }()
	var ref space.Ref
	var e space.Entry
	name, err := onDisk(relOf(fa.Folder), target.Name, false, true, used, func(name string) (err error) {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		ref, e, err = ms.Write(ctx, dirRef(fa.Folder), name, f, space.WriteOptions{})
		return err
	})
	if err != nil {
		return store.Node{}, err
	}
	if e.Size != size {
		s.undoWrite(ctx, ms, ref, e)
		return store.Node{}, fmt.Errorf("upload %s: wrote %d bytes, expected %d", uploadID, e.Size, size)
	}
	var replaced string // the node "Replace" put in the trash, if any
	if target.ReplaceID != "" {
		if ref, name, replaced, err = s.replaceMounted(ctx, user, ms, target, ref, name); err != nil {
			s.undoWrite(ctx, ms, ref, e)
			return store.Node{}, err
		}
	}
	tctx, cancel := context.WithTimeout(ctx, uploadFinishTimeout)
	defer cancel()
	var node store.Node
	err = s.withTxRetry(tctx, func(q *store.Queries) error {
		if recheck != nil {
			if err := recheck(tctx, q); err != nil {
				return err
			}
		}
		u, err := finishAllowed(tctx, q, user.ID, target)
		if err != nil {
			return err
		}
		if err := s.checkFileTypeIn(tctx, q, target.SpaceID, target.Name); err != nil {
			return err
		}
		node, err = indexMounted(tctx, q, newNode{SpaceID: target.SpaceID, ParentID: target.ParentID,
			Name: name, Size: size, Mime: target.Mime, UserID: u.ID, Now: s.now()}, ref.Path, e)
		if err != nil {
			return err
		}
		if err := s.recordDrop(tctx, q, uploadID, size, node.ID); err != nil {
			return err
		}
		return q.InsertFinishedUpload(tctx, store.InsertFinishedUploadParams{
			UploadID: uploadID, UserID: u.ID, NodeID: node.ID, Size: size, FinishedAt: s.now().Unix(),
		})
	})
	if err != nil {
		s.undoWrite(ctx, ms, ref, e)
		if replaced != "" {
			s.unreplaceMounted(ctx, user, ms, dirRef(fa.Folder), replaced)
		}
		return store.Node{}, err
	}
	return node, nil
}

// undoWrite removes again the file ms.Write wrote at ref (described by e)
// when its upload cannot finish, and only that file: never Delete, which
// would remove, with what is inside, a folder put at that name meanwhile
// on the share (space.WrittenRemover). A space that cannot tell what it
// would remove keeps the file; either way the reason is logged.
func (s *Server) undoWrite(ctx context.Context, ms space.Space, ref space.Ref, e space.Entry) {
	ctx = context.WithoutCancel(ctx) // the upload's request may be gone
	err := fmt.Errorf("%w: it cannot remove a written file safely", space.ErrUnsupported)
	if w, ok := ms.(space.WrittenRemover); ok {
		err = w.DeleteWritten(ctx, ref, e)
	}
	if err != nil {
		s.logger.ErrorContext(ctx, "upload: delete a file whose node failed", slog.String("path", ref.Path),
			slog.String("error", err.Error()))
	}
}

// replaceMounted is "Replace" in a mounted space (#292; metaReplace),
// once the new file is whole on the disk at ref, under the free name
// written: the file target.ReplaceID names, when it is still the one of
// that name in that folder (replaceFor), goes to the space's trash as a
// DELETE would put it there, then the new file takes its name. A mounted
// space keeps no history, so the old content stays in the trash. It
// returns where the new file now is, its name and the id of the node it
// put in the trash; when nothing is replaced (the named file was renamed,
// moved or trashed meanwhile), ref and written as they were, and no id.
//
// The old file goes first, in its own transaction, as trashNode does: a
// failure of the indexing next puts it back (unreplaceMounted), or leaves
// it in the trash when even that fails, never lost. When
// the new file cannot take its name (a file the index does not know yet
// appeared there), it keeps the free one: saved, numbered.
func (s *Server) replaceMounted(ctx context.Context, user store.User, ms space.Space, target uploadTarget,
	ref space.Ref, written string) (space.Ref, string, string, error) {
	if written == target.Name {
		return ref, written, "", nil // the name was free: nothing to replace
	}
	ctx = context.WithoutCancel(ctx) // the disk and the index move together
	replaced := ""
	var back func(context.Context) // brings the old file back when the trash does not commit
	err := s.withTx(ctx, func(q *store.Queries) error {
		replaced, back = "", nil
		na, mode, err := replaceFor(ctx, q, user, target)
		if err != nil || mode == replaceNothing {
			return err
		}
		now := s.now()
		batch := uuid.NewString()
		err = setDeletedAt(ctx, q, []string{na.Node.ID}, sql.NullInt64{Int64: now.Unix(), Valid: true},
			sql.NullString{String: batch, Valid: true})
		if err != nil {
			return err
		}
		if back, err = s.trashMounted(ctx, q, na, batch); err != nil {
			return err
		}
		replaced = na.Node.ID
		return recordEvent(ctx, q, nodeEvent{Node: na.Node, Type: "delete", UserID: user.ID, At: now})
	})
	if err != nil && back != nil {
		back(ctx)
	}
	if err != nil || replaced == "" {
		return ref, written, "", err
	}
	moved, err := ms.Rename(ctx, ref, target.Name)
	if err != nil {
		s.logger.WarnContext(ctx, "mounted space: the replacing file keeps a free name",
			slog.String("name", written), slog.String("error", err.Error()))
		return ref, written, replaced, nil
	}
	return moved, target.Name, replaced, nil
}

// unreplaceMounted undoes replaceMounted once the new file could not be
// indexed and was deleted (#297): the node id it put in the trash goes back
// to its place in the folder dir, under its name, as a restore from the
// trash would bring it. The index moves first and the disk last, in one
// transaction: when the disk refuses, nothing moves. When it cannot (the
// name is taken again, the node left the trash meanwhile, the disk
// refuses), the old file stays in the space's trash, restorable, and the
// reason is logged.
func (s *Server) unreplaceMounted(ctx context.Context, user store.User, ms space.Space, dir space.Ref, id string) {
	// A cleanup of a failed write: it runs even when the request's session
	// ended meanwhile, and the disk and the index move together (#352).
	ctx = inflight.Cleanup(ctx)
	err := s.withTx(ctx, func(q *store.Queries) error {
		n, err := q.GetNode(ctx, id)
		if err != nil {
			return fmt.Errorf("get node %s: %w", id, err)
		}
		if !n.DeletedAt.Valid || !n.TrashRelPath.Valid || !n.RelPath.Valid {
			return errors.New("it left the trash meanwhile")
		}
		// Before anything moves: the disk puts the file under dir, so dir
		// must be the folder the node is recorded in.
		want, err := space.Join(dir.Path, n.Name)
		if err != nil {
			return fmt.Errorf("join %q and %q: %w", dir.Path, n.Name, err)
		}
		if want != n.RelPath.String {
			return fmt.Errorf("it would come back at %q, not at %q", want, n.RelPath.String)
		}
		names, err := q.ListChildNames(ctx, store.ListChildNamesParams{SpaceID: n.SpaceID, ParentID: n.ParentID})
		if err != nil {
			return fmt.Errorf("list names: %w", err)
		}
		if slices.Contains(names, n.Name) {
			return errors.New("its name is taken")
		}
		below, err := q.TrashedWithIDs(ctx, store.TrashedWithIDsParams{ID: nullID(n.ID), TrashBatch: n.TrashBatch})
		if err != nil {
			return fmt.Errorf("list what was trashed with %s: %w", n.ID, err)
		}
		if err := setDeletedAt(ctx, q, below, sql.NullInt64{}, sql.NullString{}); err != nil {
			return err
		}
		_, err = q.RestoreMountedPaths(ctx, store.RestoreMountedPathsParams{
			NewRel: n.RelPath, OldRel: n.RelPath.String, SpaceID: n.SpaceID, TrashBatch: n.TrashBatch})
		if err != nil {
			return fmt.Errorf("restore the paths of %s: %w", n.ID, err)
		}
		restored, err := q.RestoreNode(ctx, store.RestoreNodeParams{ParentID: n.ParentID, Name: n.Name, ID: n.ID})
		if err != nil {
			return fmt.Errorf("restore node %s: %w", n.ID, err)
		}
		if err := recordEvent(ctx, q, nodeEvent{Node: restored, Type: "restore", UserID: user.ID, At: s.now()}); err != nil {
			return err
		}
		// The disk last: when it refuses, the transaction undoes the rest.
		if _, err := ms.Restore(ctx, space.Ref{Path: n.TrashRelPath.String, Dir: n.IsDir}, dir, n.Name); err != nil {
			return diskError("restore from the trash", err)
		}
		return nil
	})
	if err != nil {
		s.logger.ErrorContext(ctx, "upload: the replaced file stays in the trash",
			slog.String("node", id), slog.String("error", err.Error()))
	}
}

// skipUnwritable turns the refusals of a mounted space that cannot be
// written now (offline, read-only) into nil, for the cleanups that keep the
// item for later; any other error stays.
func skipUnwritable(err error) error {
	if errors.Is(err, errSpaceOffline) || errors.Is(err, errForbidden) {
		return nil
	}
	return err
}
