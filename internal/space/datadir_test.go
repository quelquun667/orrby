package space

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeData writes a file of the data directory.
func (f *mfix) writeData(rel, content string) string {
	f.t.Helper()
	p := filepath.Join(f.data, rel)
	must(f.t, os.MkdirAll(filepath.Dir(p), 0o750))
	must(f.t, os.WriteFile(p, []byte(content), 0o600))
	return p
}

// bindData makes the mount folder rel play a folder of the data directory
// reached through a bind mount (a real one needs root): its identity joins
// the set the space read from the data directory.
func (f *mfix) bindData(rel string) {
	f.t.Helper()
	fi, err := os.Stat(f.abs(rel))
	must(f.t, err)
	id, _ := FileIDOf(fi)
	f.sp.mu.Lock()
	f.sp.data.dirs[id] = true
	f.sp.mu.Unlock()
}

func (f *mfix) openErr(rel string) error {
	o, err := f.sp.Open(f.ctx, Ref{Path: rel})
	if err == nil {
		_ = o.Close()
	}
	return err
}

func TestReadDataIDs(t *testing.T) {
	f := newMountFixture(t)
	for _, rel := range []string{"orrby.db", "orrby.db-wal", "secret.key", "secret.key.old-1700000000", "backups/2026/a.db", "files/ab/blob"} {
		f.writeData(rel, rel)
	}
	d := readDataIDs(f.data)
	id := func(p string) FileID {
		v, ok := idOfPath(filepath.Join(f.data, p))
		if !ok {
			t.Fatalf("no identity for %s", p)
		}
		return v
	}
	for _, p := range []string{".", "files", "files/ab", "backups", "backups/2026"} {
		if !d.dirs[id(p)] {
			t.Errorf("folder %s not in the set", p)
		}
	}
	for _, p := range []string{"orrby.db", "orrby.db-wal", "secret.key", "secret.key.old-1700000000", "backups/2026/a.db"} {
		if !d.files[id(p)] {
			t.Errorf("file %s not in the set", p)
		}
	}
	if d.files[id("files/ab/blob")] {
		t.Error("a blob is in the secret files (there can be millions)")
	}
}

// A chain of links reaches the data directory bound below the root: the
// first hop stays outside it, the last one lands in it (#1 of the integrity
// review: secret.key was read through x -> y -> alias/secret.key).
func TestDataDirThroughChainOfLinks(t *testing.T) {
	f := newMountFixture(t)
	f.write("alias/secret.key", "k")
	f.write("ok.txt", "fine")
	f.bindData("alias")
	must(t, os.Symlink("alias/secret.key", f.abs("y")))
	must(t, os.Symlink("y", f.abs("x")))
	must(t, os.Symlink("sub/../y", f.abs("z"))) // ".." inside a chain
	must(t, os.Mkdir(f.abs("sub"), 0o750))
	must(t, os.Symlink("ok.txt", f.abs("w")))
	must(t, os.Symlink("w", f.abs("v"))) // a chain that stays clean
	f.full()
	for _, rel := range []string{"x", "y", "z", "alias", "alias/secret.key"} {
		if f.node(rel).ID != "" {
			t.Errorf("%s indexed", rel)
		}
	}
	// A clean chain is not followed either: no link is (#329).
	if f.node("v").ID != "" || f.node("w").ID != "" {
		t.Error("a chain of links was indexed")
	}
	for _, rel := range []string{"x", "y", "z", "alias/secret.key", "v", "w"} {
		if err := f.openErr(rel); !errors.Is(err, ErrNotFound) {
			t.Errorf("Open(%s) = %v, want ErrNotFound", rel, err)
		}
	}
}

// A bind of a folder of the data directory (data/files, data/backups), not
// of the directory itself, is skipped too.
func TestDataSubfolderBoundIsSkipped(t *testing.T) {
	f := newMountFixture(t)
	f.write("films/blob1", "private")
	f.write("keep/a.txt", "a")
	f.bindData("films")
	f.full()
	if f.node("films").ID != "" || f.node("films/blob1").ID != "" {
		t.Error("a folder of the data directory was indexed")
	}
	f.mustNode("keep/a.txt")
	if n := f.sc.Progress().Skipped[SkipDataDir]; n != 1 {
		t.Errorf("skipped[data_dir] = %d, want 1", n)
	}
	// A new folder of the data directory is known after a refresh.
	f.writeData("files/zz/b", "b")
	f.sp.RefreshDataIDs()
	id, _ := idOfPath(filepath.Join(f.data, "files", "zz"))
	if !f.sp.isDataDir(id) {
		t.Error("RefreshDataIDs missed a new folder")
	}
}

// A folder indexed as a plain one, then swapped for a link to the data
// directory: neither a download nor a listing nor a write goes through it.
func TestDataDirSwappedInAfterScan(t *testing.T) {
	f := newMountFixture(t)
	f.write("d/secret.key", "plain")
	f.write("alias/secret.key", "k")
	f.bindData("alias")
	f.full()
	f.mustNode("d/secret.key")
	must(t, os.RemoveAll(f.abs("d")))
	must(t, os.Symlink("alias", f.abs("d")))
	if err := f.openErr("d/secret.key"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Open through the swapped folder = %v", err)
	}
	if _, err := f.sp.List(f.ctx, Ref{Path: "d", Dir: true}); !errors.Is(err, ErrNotFound) {
		t.Errorf("List through the swapped folder = %v", err)
	}
	if _, err := f.sp.Mkdir(f.ctx, Ref{Path: "d", Dir: true}, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Mkdir through the swapped folder = %v", err)
	}
	// The scanner opens the folder itself (openDir, no data check there):
	// readDir refuses to read it.
	f.write("alias/only-in-alias.txt", "secret")
	must(t, f.sc.ScanDir(f.ctx, "d"))
	if f.node("d/only-in-alias.txt").ID != "" {
		t.Error("the scanner read the data directory through the swapped folder")
	}
}

// A hard link of a secret file of the data directory, made inside the
// mount, is neither indexed nor opened (#2 of the integrity review).
func TestDataHardLinksRefused(t *testing.T) {
	f := newMountFixture(t)
	key := f.writeData("secret.key", "k")
	db := f.writeData("orrby.db", "db")
	f.writeData("backups/b1.db", "backup")
	f.open() // reads the data directory's identities
	must(t, os.Link(key, f.abs("k.txt")))
	must(t, os.Mkdir(f.abs("sub"), 0o750))
	must(t, os.Link(db, f.abs("sub/db.bin")))
	must(t, os.Link(filepath.Join(f.data, "backups/b1.db"), f.abs("b.bin")))
	// Two names of an ordinary file of the mount are fine.
	f.write("a.txt", "a")
	must(t, os.Link(f.abs("a.txt"), f.abs("a2.txt")))
	f.full()
	for _, rel := range []string{"k.txt", "sub/db.bin", "b.bin"} {
		if f.node(rel).ID != "" {
			t.Errorf("%s indexed", rel)
		}
		if err := f.openErr(rel); !errors.Is(err, ErrNotFound) {
			t.Errorf("Open(%s) = %v", rel, err)
		}
	}
	f.mustNode("a.txt")
	f.mustNode("a2.txt")
	if n := f.sc.Progress().Skipped[SkipDataDir]; n != 3 {
		t.Errorf("skipped[data_dir] = %d, want 3", n)
	}
	// A secret file born after the space was opened (a key rotation, a new
	// backup): its ctime is newer than the set, which is read again.
	newKey := f.writeData("secret.key.old-2", "old")
	must(t, os.Link(newKey, f.abs("late.txt")))
	if err := f.openErr("late.txt"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Open(late.txt) = %v", err)
	}
}

// Where the ctime rule lies: a clock that says the set was read after the
// link was made (a network file system with its own clock, a clock set
// back) leaves a new secret file unknown until the next full scan.
func TestDataHardLinkClockLies(t *testing.T) {
	f := newMountFixture(t)
	key := f.writeData("secret.key.old-3", "old")
	f.sp.mu.Lock()
	f.sp.data.files = map[FileID]bool{}
	f.sp.data.filesAt = time.Now().Add(time.Hour)
	f.sp.mu.Unlock()
	must(t, os.Link(key, f.abs("k.txt")))
	if err := f.openErr("k.txt"); err != nil {
		t.Errorf("Open = %v: the lie is gone, update this test", err)
	}
	f.sp.RefreshDataIDs() // what the full scan does first
	if err := f.openErr("k.txt"); !errors.Is(err, ErrNotFound) {
		t.Errorf("after a refresh: Open = %v", err)
	}
}
