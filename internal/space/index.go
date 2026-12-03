package space

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/db/store"
)

// StoreIndex is the Index of one mounted space on the database: its live
// nodes with a rel_path. Trashed nodes (deleted_at set) belong to Orrby's
// trash and no scan touches them.
type StoreIndex struct {
	db      *sql.DB
	q       *store.Queries
	spaceID int64
}

var _ Index = (*StoreIndex)(nil)

// NewStoreIndex returns the index of space spaceID in db.
func NewStoreIndex(db *sql.DB, spaceID int64) *StoreIndex {
	return &StoreIndex{db: db, q: store.New(db), spaceID: spaceID}
}

func nullStr(s string, ok bool) sql.NullString { return sql.NullString{String: s, Valid: ok} }
func nullI64(v int64) sql.NullInt64            { return sql.NullInt64{Int64: v, Valid: true} }

// Device and inode numbers are stored as the bits of the unsigned values.
func idBits(v uint64) sql.NullInt64 { return nullI64(int64(v)) } //nolint:gosec // bits kept as is

func indexedOf(n store.Node) Indexed {
	return Indexed{
		NodeID:  n.ID,
		RelPath: n.RelPath.String,
		Dir:     n.IsDir,
		Size:    n.Size,
		ID:      FileID{Dev: uint64(n.FsDev.Int64), Ino: uint64(n.FsIno.Int64)}, //nolint:gosec // bits kept as is
		MtimeNS: n.FsMtimeNs.Int64,
		CtimeNS: n.FsCtimeNs.Int64,
		BirthNS: n.FsBtimeNs.Int64,
	}
}

// mimeOf guesses a file's type from its extension, as managed spaces do
// for names without a declared type.
func mimeOf(name string, dir bool) string {
	if dir {
		return ""
	}
	t := mime.TypeByExtension(strings.ToLower(path.Ext(name)))
	if i := strings.IndexByte(t, ';'); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	return t
}

// parentID returns the node id of the folder at dirRel ("" for the root:
// no node, a NULL parent_id). ErrNotFound when the folder is not indexed.
func parentID(ctx context.Context, q *store.Queries, spaceID int64, dirRel string) (sql.NullString, error) {
	if dirRel == "" {
		return sql.NullString{}, nil
	}
	n, err := q.MountIndexByRelPath(ctx, store.MountIndexByRelPathParams{SpaceID: spaceID, RelPath: nullStr(dirRel, true)})
	if errors.Is(err, sql.ErrNoRows) {
		return sql.NullString{}, fmt.Errorf("%w: folder %q is not indexed", ErrNotFound, dirRel)
	}
	if err != nil {
		return sql.NullString{}, err
	}
	if !n.IsDir {
		return sql.NullString{}, fmt.Errorf("%w: %q is not a folder", ErrNotFound, dirRel)
	}
	return nullStr(n.ID, true), nil
}

// Children returns the live indexed items of the folder at dirRel;
// ErrNotFound when that folder is not indexed.
func (x *StoreIndex) Children(ctx context.Context, dirRel string) ([]Indexed, error) {
	pid, err := parentID(ctx, x.q, x.spaceID, dirRel)
	if err != nil {
		return nil, err
	}
	nodes, err := x.q.MountIndexChildren(ctx, store.MountIndexChildrenParams{SpaceID: x.spaceID, ParentID: pid})
	if err != nil {
		return nil, err
	}
	out := make([]Indexed, len(nodes))
	for i, n := range nodes {
		out[i] = indexedOf(n)
	}
	return out, nil
}

// ByFileID finds the live indexed items with that identity (several for
// hard links).
func (x *StoreIndex) ByFileID(ctx context.Context, id FileID) ([]Indexed, error) {
	nodes, err := x.q.MountIndexByFileID(ctx, store.MountIndexByFileIDParams{
		SpaceID: x.spaceID, FsDev: idBits(id.Dev), FsIno: idBits(id.Ino),
	})
	if err != nil {
		return nil, err
	}
	out := make([]Indexed, len(nodes))
	for i, n := range nodes {
		out[i] = indexedOf(n)
	}
	return out, nil
}

// Lookup returns the live indexed item at rel; ErrNotFound when none.
func (x *StoreIndex) Lookup(ctx context.Context, rel string) (Indexed, error) {
	n, err := x.q.MountIndexByRelPath(ctx, store.MountIndexByRelPathParams{SpaceID: x.spaceID, RelPath: nullStr(rel, true)})
	if errors.Is(err, sql.ErrNoRows) {
		return Indexed{}, fmt.Errorf("%w: %q is not indexed", ErrNotFound, rel)
	}
	if err != nil {
		return Indexed{}, err
	}
	return indexedOf(n), nil
}

// Count is the number of live indexed items.
func (x *StoreIndex) Count(ctx context.Context) (int64, error) {
	return x.q.MountIndexCount(ctx, x.spaceID)
}

// Dirs returns the rel paths of every indexed folder (for the watcher).
func (x *StoreIndex) Dirs(ctx context.Context) ([]string, error) {
	rows, err := x.q.MountIndexDirs(ctx, x.spaceID)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.String)
	}
	return out, nil
}

// Holds tells whether the index still keeps an item at rel: a live one at
// that path, or one in the trash sitting there (trash_rel_path). CleanPurges
// asks it whether a purge a crash left aside was committed.
func (x *StoreIndex) Holds(ctx context.Context, rel string) (bool, error) {
	return x.q.MountIndexHolds(ctx, store.MountIndexHoldsParams{SpaceID: x.spaceID, Rel: nullStr(rel, true)})
}

// Totals counts the indexed files, folders and bytes.
func (x *StoreIndex) Totals(ctx context.Context) (files, dirs, bytes int64, err error) {
	t, err := x.q.MountIndexTotals(ctx, x.spaceID)
	return t.Files, t.Dirs, t.Bytes, err
}

func entryFields(e Entry) (mtime, dev, ino, mns, cns sql.NullInt64) {
	return nullI64(e.ModTime.Unix()), idBits(e.ID.Dev), idBits(e.ID.Ino),
		nullI64(e.ModTime.UnixNano()), nullI64(e.ChangeTime.UnixNano())
}

// birthField stores an unknown birth time (0) as NULL.
func birthField(ns int64) sql.NullInt64 { return sql.NullInt64{Int64: ns, Valid: ns != 0} }

func put(ctx context.Context, q *store.Queries, spaceID int64, pid sql.NullString, rel string, e Found, now int64) (string, error) {
	mt, dev, ino, mns, cns := entryFields(e.Entry)
	size := e.Size
	if e.Dir {
		size = 0
	}
	return q.MountIndexPut(ctx, store.MountIndexPutParams{
		ID: uuid.NewString(), SpaceID: spaceID, ParentID: pid, Name: path.Base(rel), IsDir: e.Dir,
		Size: size, Mime: mimeOf(e.Name, e.Dir), RelPath: nullStr(rel, true), Mtime: mt,
		FsDev: dev, FsIno: ino, FsMtimeNs: mns, FsCtimeNs: cns, FsBtimeNs: birthField(e.BirthNS),
		CreatedAt: now, UpdatedAt: now,
	})
}

// Put indexes the item at rel as e describes it and returns its node id: a
// new node, or the one already at that path, updated. The file routes call
// it after writing through the space (a scan may have seen the item first).
// An e without a birth time keeps the one known while the inode is the
// same, and the next scan fills it in.
func (x *StoreIndex) Put(ctx context.Context, rel string, e Entry) (string, error) {
	dir, _, err := split(rel)
	if err != nil {
		return "", err
	}
	pid, err := parentID(ctx, x.q, x.spaceID, dir)
	if err != nil {
		return "", err
	}
	return put(ctx, x.q, x.spaceID, pid, rel, Found{Entry: e}, time.Now().Unix())
}

// Apply writes one folder's differences. It is tolerant of an index that
// changed since the folder was compared (Orrby wrote, moved or trashed
// meanwhile, or a move seen in another folder of the same scan): a changed
// item whose node is no longer at its path is added, a move whose node left
// its old path is added at the new one, and a move to a path another live
// node holds is skipped (that node is the item there). Nothing it meets
// fails the scan but a database error.
//
// It writes at most applyBatch rows per transaction, so that no transaction
// holds the database for long (a folder of a million files): items gone
// first, then the others; the folder's own dates last, so a scan cut in the
// middle leaves them old and the folder is scanned again.
func (x *StoreIndex) Apply(ctx context.Context, dirRel string, d Diff) error {
	for _, part := range splitDiff(d, applyBatch) {
		if err := x.apply(ctx, dirRel, part); err != nil {
			return err
		}
	}
	return nil
}

// applyBatch is the most rows Apply writes in one transaction.
var applyBatch = 5000

// splitDiff cuts d in parts of at most n rows, in Apply's order.
func splitDiff(d Diff, n int) []Diff {
	var out []Diff
	var cur Diff
	size := 0
	next := func() {
		if size == n {
			out = append(out, cur)
			cur, size = Diff{}, 0
		}
		size++
	}
	for _, g := range d.Gone {
		next()
		cur.Gone = append(cur.Gone, g)
	}
	for _, r := range d.Replaced {
		next()
		cur.Replaced = append(cur.Replaced, r)
	}
	for _, m := range d.Moved {
		next()
		cur.Moved = append(cur.Moved, m)
	}
	for _, e := range d.Changed {
		next()
		cur.Changed = append(cur.Changed, e)
	}
	for _, e := range d.Added {
		next()
		cur.Added = append(cur.Added, e)
	}
	cur.Self = d.Self
	return append(out, cur)
}

func (x *StoreIndex) apply(ctx context.Context, dirRel string, d Diff) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Each statement prepared once for the whole transaction: the triggers
	// on nodes are compiled with it (txStmts).
	q := store.New(newTxStmts(tx))
	now := time.Now().Unix()

	for _, g := range d.Gone {
		if _, err := q.MountIndexForget(ctx, store.MountIndexForgetParams{ID: g.NodeID, RelPath: nullStr(g.RelPath, true)}); err != nil {
			return err
		}
	}
	for _, r := range d.Replaced {
		if _, err := q.MountIndexForget(ctx, store.MountIndexForgetParams{ID: r.Old.NodeID, RelPath: nullStr(r.Old.RelPath, true)}); err != nil {
			return err
		}
	}
	if d.Self != nil && dirRel == "" {
		// The root has no node: its dates are kept in its mounts row.
		if err := q.SetMountRootTimes(ctx, store.SetMountRootTimesParams{
			RootMtimeNs: nullI64(d.Self.ModTime.UnixNano()), RootCtimeNs: nullI64(d.Self.ChangeTime.UnixNano()),
			SpaceID: x.spaceID,
		}); err != nil {
			return err
		}
	}
	if d.Self != nil && dirRel != "" {
		if err := q.MountIndexTouch(ctx, store.MountIndexTouchParams{
			Mtime: nullI64(d.Self.ModTime.Unix()), FsMtimeNs: nullI64(d.Self.ModTime.UnixNano()),
			FsCtimeNs: nullI64(d.Self.ChangeTime.UnixNano()), SpaceID: x.spaceID, RelPath: nullStr(dirRel, true),
			FsDev: idBits(d.Self.ID.Dev), FsIno: idBits(d.Self.ID.Ino),
		}); err != nil {
			return err
		}
	}
	if len(d.Added)+len(d.Changed)+len(d.Moved)+len(d.Replaced) == 0 {
		return tx.Commit()
	}
	pid, err := parentID(ctx, q, x.spaceID, dirRel)
	if err != nil {
		return err
	}
	added := make([]Found, 0, len(d.Added)+len(d.Replaced))
	added = append(added, d.Added...)
	for _, r := range d.Replaced {
		added = append(added, r.New)
	}
	for _, mv := range d.Moved {
		_, err := q.MountIndexByRelPath(ctx, store.MountIndexByRelPathParams{SpaceID: x.spaceID, RelPath: nullStr(mv.NewRel, true)})
		switch {
		case err == nil:
			continue // another live node is the item there (or this one already is)
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		mt, dev, ino, mns, cns := entryFields(mv.Entry.Entry)
		n, err := q.MountIndexMove(ctx, store.MountIndexMoveParams{
			ParentID: pid, Name: path.Base(mv.NewRel), NewRel: nullStr(mv.NewRel, true),
			Size: mv.Entry.Size, Mtime: mt, FsDev: dev, FsIno: ino, FsMtimeNs: mns, FsCtimeNs: cns,
			FsBtimeNs: birthField(mv.Entry.BirthNS), UpdatedAt: now, ID: mv.NodeID, OldRel: nullStr(mv.OldRel, true),
		})
		if err != nil {
			return err
		}
		if n == 0 { // the node left its old path meanwhile: index what is on the disk
			added = append(added, mv.Entry)
			continue
		}
		if mv.Entry.Dir {
			if err := q.MountIndexRewritePaths(ctx, store.MountIndexRewritePathsParams{
				NewPrefix: nullStr(mv.NewRel, true), OldPrefix: mv.OldRel, SpaceID: x.spaceID,
			}); err != nil {
				return err
			}
		}
		if mv.Revoke {
			if _, err := q.MountIndexRevoke(ctx, store.MountIndexRevokeParams{SpaceID: x.spaceID, Rel: nullStr(mv.NewRel, true)}); err != nil {
				return err
			}
		}
	}
	for _, e := range d.Changed {
		rel := joinRel(dirRel, e.Name)
		n, err := q.MountIndexByRelPath(ctx, store.MountIndexByRelPathParams{SpaceID: x.spaceID, RelPath: nullStr(rel, true)})
		if errors.Is(err, sql.ErrNoRows) {
			added = append(added, e) // its node left meanwhile
			continue
		}
		if err != nil {
			return err
		}
		mt, dev, ino, mns, cns := entryFields(e.Entry)
		if err := q.MountIndexUpdate(ctx, store.MountIndexUpdateParams{
			Size: e.Size, Mtime: mt, FsDev: dev, FsIno: ino, FsMtimeNs: mns, FsCtimeNs: cns,
			FsBtimeNs: birthField(e.BirthNS), UpdatedAt: now, ID: n.ID,
		}); err != nil {
			return err
		}
	}
	if err := putMany(ctx, q, x.spaceID, pid, dirRel, added, now); err != nil {
		return err
	}
	return tx.Commit()
}

// putItem is one item of MountIndexPutMany: what put writes.
type putItem struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsDir     bool   `json:"is_dir"`
	Size      int64  `json:"size"`
	Mime      string `json:"mime"`
	RelPath   string `json:"rel_path"`
	Mtime     int64  `json:"mtime"`
	FsDev     int64  `json:"fs_dev"`
	FsIno     int64  `json:"fs_ino"`
	FsMtimeNs int64  `json:"fs_mtime_ns"`
	FsCtimeNs int64  `json:"fs_ctime_ns"`
	FsBtimeNs *int64 `json:"fs_btime_ns"` // nil: NULL
}

// putMany is put for the items found in the folder dirRel, in one
// statement and in their order (MountIndexPutMany).
func putMany(ctx context.Context, q *store.Queries, spaceID int64, pid sql.NullString, dirRel string, found []Found, now int64) error {
	if len(found) == 0 {
		return nil
	}
	for _, e := range found {
		if !utf8.ValidString(joinRel(dirRel, e.Name)) {
			// JSON would carry U+FFFD in place of the bytes that are not
			// UTF-8, and index a path that is not on the disk: put keeps
			// the bytes. The scanner skips such names (Indexable); this
			// keeps putMany equal to put if one ever comes this way.
			for _, e := range found {
				if _, err := put(ctx, q, spaceID, pid, joinRel(dirRel, e.Name), e, now); err != nil {
					return err
				}
			}
			return nil
		}
	}
	items := make([]putItem, len(found))
	for i, e := range found {
		rel := joinRel(dirRel, e.Name)
		mt, dev, ino, mns, cns := entryFields(e.Entry)
		size := e.Size
		if e.Dir {
			size = 0
		}
		it := putItem{
			ID: uuid.NewString(), Name: path.Base(rel), IsDir: e.Dir, Size: size, Mime: mimeOf(e.Name, e.Dir),
			RelPath: rel, Mtime: mt.Int64, FsDev: dev.Int64, FsIno: ino.Int64, FsMtimeNs: mns.Int64, FsCtimeNs: cns.Int64,
		}
		if b := birthField(e.BirthNS); b.Valid {
			it.FsBtimeNs = &b.Int64
		}
		items[i] = it
	}
	js, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return q.MountIndexPutMany(ctx, store.MountIndexPutManyParams{
		SpaceID: spaceID, ParentID: pid, Now: now, Items: string(js),
	})
}

func joinRel(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// mountRow reads and writes the mounts row of a space.
type mountRow struct {
	q       *store.Queries
	spaceID int64
}

func (r mountRow) start(ctx context.Context, at time.Time) error {
	return r.q.StartMountScan(ctx, store.StartMountScanParams{ScanStartedAt: nullI64(at.Unix()), SpaceID: r.spaceID})
}

// trashMark reads the space's saved trash mark, "" when none is.
func (r mountRow) trashMark(ctx context.Context) (string, error) {
	mt, err := r.q.GetMount(ctx, r.spaceID)
	return mt.TrashMark.String, err
}

// setTrashMark saves the space's trash mark (adoptTrash), only where none
// is saved: a mark never changes once saved. It returns the mark saved,
// mark or the one saved first.
func (r mountRow) setTrashMark(ctx context.Context, mark string) (string, error) {
	n, err := r.q.SetMountTrashMark(ctx, store.SetMountTrashMarkParams{
		TrashMark: sql.NullString{String: mark, Valid: true}, SpaceID: r.spaceID})
	if err != nil || n == 1 {
		return mark, err
	}
	kept, err := r.trashMark(ctx)
	if err == nil && kept == "" {
		err = fmt.Errorf("space %d: no mounts row to save the trash mark in", r.spaceID)
	}
	return kept, err
}

func (r mountRow) state(ctx context.Context, st State, reason string) error {
	return r.q.SetMountState(ctx, store.SetMountStateParams{State: string(st), Error: reason, SpaceID: r.spaceID})
}
