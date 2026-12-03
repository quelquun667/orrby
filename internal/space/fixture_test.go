package space

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
)

// mfix is a mounted space on a real disk with a real, migrated database.
type mfix struct {
	t       *testing.T
	ctx     context.Context //nolint:containedctx // test mfix
	db      *sql.DB
	q       *store.Queries
	mounts  string
	data    string
	root    string
	spaceID int64
	sp      *MountedSpace
	idx     *StoreIndex
	sc      *Scanner
}

func newMountFixture(t *testing.T) *mfix {
	t.Helper()
	base := t.TempDir()
	f := &mfix{t: t, ctx: context.Background(), mounts: filepath.Join(base, "mnt"), data: filepath.Join(base, "data")}
	f.root = filepath.Join(f.mounts, "disk")
	for _, d := range []string{f.root, f.data} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := db.Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := db.Migrate(f.ctx, conn, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	f.db, f.q = conn, store.New(conn)
	sp, err := f.q.CreateSpace(f.ctx, store.CreateSpaceParams{
		Name: "Disk", Type: "mounted", RootPath: sql.NullString{String: f.root, Valid: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.spaceID = sp.ID
	if err := f.q.CreateMount(f.ctx, store.CreateMountParams{SpaceID: sp.ID}); err != nil {
		t.Fatal(err)
	}
	f.open()
	return f
}

// cfg is the space's config, with the trash mark of its mounts row, as the
// manager opens it.
func (f *mfix) cfg() MountConfig {
	mark := ""
	if mt, err := f.q.GetMount(f.ctx, f.spaceID); err == nil {
		mark = mt.TrashMark.String
	}
	return MountConfig{SpaceID: f.spaceID, Root: f.root, MountsDir: f.mounts, DataDir: f.data, TrashMark: mark}
}

// open opens the space and a fresh scanner, as after a restart.
func (f *mfix) open() {
	f.t.Helper()
	sp, err := OpenMounted(f.cfg())
	if err != nil {
		f.t.Fatal(err)
	}
	row := mountRow{q: f.q, spaceID: f.spaceID}
	if err := sp.adoptTrash(f.ctx, row); err != nil { // as the manager does (giveMark)
		f.t.Fatal(err)
	}
	f.sp, f.idx = sp, NewStoreIndex(f.db, f.spaceID)
	f.sc = NewScanner(sp, f.idx)
}

// orrbyTrash makes the root's .trash as a trash does, with the space's
// mark (makeTrash), when it is missing and the space has a mark.
func (f *mfix) orrbyTrash() {
	f.t.Helper()
	mark := f.cfg().TrashMark
	if _, err := os.Lstat(filepath.Join(f.root, TrashDir)); mark == "" || !errors.Is(err, fs.ErrNotExist) {
		return
	}
	rd, err := os.Open(f.root)
	if err == nil {
		err = makeTrash(rd, mark)
		_ = rd.Close()
	}
	if err != nil {
		f.t.Fatal(err)
	}
}

// write writes a file on the disk as another program would. The first
// item written under .trash/ makes .trash as a trash does, with the space's
// mark (makeTrash): what a crash leaves there is in Orrby's own .trash. A
// test of a .trash Orrby did not make makes it by hand, or before the space
// has a mark.
func (f *mfix) write(rel, content string) {
	f.t.Helper()
	if strings.HasPrefix(rel, TrashDir+"/") {
		f.orrbyTrash()
	}
	p := filepath.Join(f.root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *mfix) abs(rel string) string { return filepath.Join(f.root, rel) }

func (f *mfix) full() {
	f.t.Helper()
	if err := f.sc.RunFull(f.ctx, false); err != nil {
		f.t.Fatalf("RunFull: %v", err)
	}
}

// node returns the live node at rel, or a zero one.
func (f *mfix) node(rel string) store.Node {
	f.t.Helper()
	n, err := f.q.MountIndexByRelPath(f.ctx, store.MountIndexByRelPathParams{
		SpaceID: f.spaceID, RelPath: sql.NullString{String: rel, Valid: true},
	})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		f.t.Fatal(err)
	}
	return n
}

func (f *mfix) mustNode(rel string) store.Node {
	f.t.Helper()
	n := f.node(rel)
	if n.ID == "" {
		f.t.Fatalf("no node at %q", rel)
	}
	return n
}

func (f *mfix) count() int64 {
	f.t.Helper()
	n, err := f.idx.Count(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return n
}

// grant gives a user read access to a node, as the access page would.
func (f *mfix) grant(nodeID string) {
	f.t.Helper()
	u, err := f.q.CreateUser(f.ctx, store.CreateUserParams{Username: "u" + nodeID[:8], Source: "local"})
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.db.ExecContext(f.ctx, `INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
		VALUES (?, ?, 'user', ?, 'read')`, f.spaceID, nodeID, u.ID); err != nil {
		f.t.Fatal(err)
	}
}

// grants counts the access entries on a node.
func (f *mfix) grants(nodeID string) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM acl_entries WHERE node_id = ?`, nodeID).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// later moves the scanner's clock forward.
func (f *mfix) later(d time.Duration) {
	now := f.sc.now()
	f.sc.now = func() time.Time { return now.Add(d) }
}

// reuse gives the node nodeID the identity of the item at rel, as when ext4
// handed the item the freed inode of the node's file; births false also
// forgets the node's birth time (a file system without one).
func (f *mfix) reuse(nodeID, rel string, births bool) {
	f.t.Helper()
	fi, err := os.Lstat(f.abs(rel))
	if err != nil {
		f.t.Fatal(err)
	}
	id, _ := FileIDOf(fi)
	q := `UPDATE nodes SET fs_dev = ?, fs_ino = ? WHERE id = ?`
	if !births {
		q = `UPDATE nodes SET fs_dev = ?, fs_ino = ?, fs_btime_ns = NULL WHERE id = ?`
	}
	if _, err := f.db.ExecContext(f.ctx, q, idBits(id.Dev), idBits(id.Ino), nodeID); err != nil {
		f.t.Fatal(err)
	}
}
