package space

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// The tests of #329: inside a mounted space, Orrby never reads nor writes
// through a symbolic link, not even one that stays in the root. A node's
// rights are those of the folders above it; a link in a folder everyone
// reads (Commun) to a file of a folder few read (RH/Paie) would otherwise
// give that file, with the rights of Commun, to everyone who sees Commun.

const payroll = "secret payroll"

// restricted sets up Commun (open to all) and RH/Paie (closed) on the disk.
func restricted(t *testing.T) *mfix {
	t.Helper()
	f := newMountFixture(t)
	f.write("RH/Paie/salaires.txt", payroll)
	f.write("Commun/note.txt", "hello")
	return f
}

// readAll opens rel through the space and reads it whole.
func (f *mfix) readAll(rel string) (string, error) {
	o, err := f.sp.Open(f.ctx, Ref{Path: rel})
	if err != nil {
		return "", err
	}
	defer func() { _ = o.Close() }()
	b, err := io.ReadAll(o)
	return string(b), err
}

// The probe of review #329, now a test: the link is skipped by the scan and
// counted, never a node of Commun, and Open refuses it.
func TestLinkIntoRestrictedFolderIsNeverANode(t *testing.T) {
	f := restricted(t)
	must(t, os.Symlink("../RH/Paie/salaires.txt", f.abs("Commun/x.txt")))
	f.full()
	if n := f.node("Commun/x.txt"); n.ID != "" {
		t.Errorf("Commun/x.txt indexed (size %d) with the rights of Commun", n.Size)
	}
	if got := f.sc.Progress().Skipped[SkipSymlink]; got != 1 {
		t.Errorf("skipped[symlink] = %d, want 1", got)
	}
	if got, err := f.readAll("Commun/x.txt"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Open(Commun/x.txt) = %q, %v; want ErrNotFound", got, err)
	}
	if _, err := f.sp.Stat(f.ctx, Ref{Path: "Commun/x.txt"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stat(Commun/x.txt) = %v, want ErrNotFound", err)
	}
	list, err := f.sp.List(f.ctx, Ref{Path: "Commun", Dir: true})
	must(t, err)
	for _, e := range list {
		if e.Name == "x.txt" {
			t.Error("List(Commun) shows the link")
		}
	}
}

// A file indexed as a plain one, then swapped for a link (after the scan,
// before any rescan): neither Open nor Stat follows it.
func TestFileSwappedForLinkAfterScan(t *testing.T) {
	f := restricted(t)
	f.full()
	f.mustNode("Commun/note.txt")
	must(t, os.Remove(f.abs("Commun/note.txt")))
	must(t, os.Symlink("../RH/Paie/salaires.txt", f.abs("Commun/note.txt")))
	if got, err := f.readAll("Commun/note.txt"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Open of the swapped file = %q, %v; want ErrNotFound", got, err)
	}
	if _, err := f.sp.Stat(f.ctx, Ref{Path: "Commun/note.txt"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stat of the swapped file = %v, want ErrNotFound", err)
	}
	// A replacing write moves the link itself to the trash (rename never
	// follows its last name) and leaves the file it names alone.
	_, _, err := f.sp.Write(f.ctx, Ref{Path: "Commun", Dir: true}, "note.txt", strings.NewReader("new"),
		WriteOptions{Replace: true, TrashBatch: "b1"})
	must(t, err)
	if b, _ := os.ReadFile(f.abs("RH/Paie/salaires.txt")); string(b) != payroll {
		t.Errorf("the file the link named now holds %q", b)
	}
	if fi, err := os.Lstat(f.abs("Commun/note.txt")); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("after the replace, Commun/note.txt: %v, %v", fi, err)
	}
}

// A folder indexed as a plain one, then swapped for a link to another folder
// of the root: no read, listing, write, move, trash or delete goes through it.
// Each operation runs on its own fixture, so that each one is shown on its
// own (on the code before #329, Move took the file the later ones aimed at).
func TestFolderSwappedForLinkInsideRoot(t *testing.T) {
	file := Ref{Path: "Commun/sub/salaires.txt"}
	keep := Ref{Path: "Commun/sub/keep.txt"}
	sub := Ref{Path: "Commun/sub", Dir: true}
	commun := Ref{Path: "Commun", Dir: true}
	// Each returns nil when the operation went through; Delete may answer
	// nil for an item it does not find, the disk below tells.
	ops := []struct {
		name     string
		mayBeNil bool
		do       func(f *mfix) error
	}{
		{"open", false, func(f *mfix) error {
			got, err := f.readAll(file.Path)
			if err == nil || strings.Contains(got, "payroll") {
				return nil
			}
			return err
		}},
		{"stat", false, func(f *mfix) error { _, err := f.sp.Stat(f.ctx, file); return notFound(err) }},
		{"list", false, func(f *mfix) error { _, err := f.sp.List(f.ctx, sub); return notFound(err) }},
		{"write", false, func(f *mfix) error {
			_, _, err := f.sp.Write(f.ctx, sub, "new.txt", strings.NewReader("n"), WriteOptions{})
			return err
		}},
		{"replace", false, func(f *mfix) error {
			_, _, err := f.sp.Write(f.ctx, sub, "salaires.txt", strings.NewReader("n"),
				WriteOptions{Replace: true, TrashBatch: "b1"})
			return err
		}},
		{"mkdir", false, func(f *mfix) error { _, err := f.sp.Mkdir(f.ctx, sub, "made"); return err }},
		{"move", false, func(f *mfix) error { _, err := f.sp.Move(f.ctx, file, commun, "taken.txt"); return err }},
		{"rename", false, func(f *mfix) error { _, err := f.sp.Rename(f.ctx, keep, "renamed.txt"); return err }},
		{"trash", false, func(f *mfix) error { _, err := f.sp.Trash(f.ctx, file, "b1"); return err }},
		{"delete file", true, func(f *mfix) error { return f.sp.Delete(f.ctx, file) }},
		{"delete keep", true, func(f *mfix) error { return f.sp.Delete(f.ctx, keep) }},
	}
	for _, op := range ops {
		t.Run(op.name, func(t *testing.T) {
			f := swappedSub(t)
			if err := op.do(f); err == nil && !op.mayBeNil {
				t.Errorf("%s went through the swapped folder", op.name)
			}
			paie, err := os.ReadDir(f.abs("RH/Paie"))
			must(t, err)
			var names []string
			for _, e := range paie {
				names = append(names, e.Name())
			}
			if got := strings.Join(names, ","); got != "keep.txt,salaires.txt" {
				t.Errorf("RH/Paie after %s through the link: %s", op.name, got)
			}
			for rel, want := range map[string]string{"RH/Paie/salaires.txt": payroll, "RH/Paie/keep.txt": "kept"} {
				if b, err := os.ReadFile(f.abs(rel)); err != nil || string(b) != want {
					t.Errorf("%s after %s through the link: %q, %v", rel, op.name, b, err)
				}
			}
			if exists(t, f.abs("Commun/taken.txt")) {
				t.Errorf("Commun/taken.txt made by %s through the link", op.name)
			}
		})
	}
	// A rescan of Commun counts the link, never indexes RH/Paie under it.
	t.Run("rescan", func(t *testing.T) {
		f := swappedSub(t)
		must(t, f.sc.ScanDir(f.ctx, "Commun"))
		if f.node("Commun/sub/keep.txt").ID != "" {
			t.Error("the rescan indexed the linked folder's content under Commun/sub")
		}
		// Commun/sub itself stays indexed for GoneGrace (a move would keep
		// its node); every read through it is refused above.
	})
}

// swappedSub indexes Commun/sub, then swaps it for a link to RH/Paie.
func swappedSub(t *testing.T) *mfix {
	t.Helper()
	f := restricted(t)
	f.write("Commun/sub/salaires.txt", "decoy")
	f.write("RH/Paie/keep.txt", "kept")
	f.full()
	f.mustNode("Commun/sub/salaires.txt")
	must(t, os.RemoveAll(f.abs("Commun/sub")))
	must(t, os.Symlink("../RH/Paie", f.abs("Commun/sub")))
	return f
}

// notFound is nil when err is not ErrNotFound: the refusal these reads must
// give is that one.
func notFound(err error) error {
	if errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

// The purge goes through .trash without following it: a .trash swapped for
// a link to a folder of the root never has a name removed there.
func TestPurgeNeverFollowsTrashLink(t *testing.T) {
	f := restricted(t)
	token := uuid.NewString()
	f.write("RH/Paie/"+purgePrefix+token, "kept")
	f.write("RH/Paie/"+purgePrefix+token+fromSuffix, "RH/Paie/salaires.txt")
	must(t, os.RemoveAll(f.abs(TrashDir)))
	must(t, os.Symlink("RH/Paie", f.abs(TrashDir)))
	_ = f.sp.FinishPurge(f.ctx, token)
	if _, err := f.sp.CleanPurges(f.ctx); err == nil {
		t.Log("CleanPurges found no .trash folder")
	}
	_ = f.sp.Delete(f.ctx, Ref{Path: TrashDir + "/b1/" + purgePrefix + token})
	for _, rel := range []string{"RH/Paie/" + purgePrefix + token, "RH/Paie/" + purgePrefix + token + fromSuffix, "RH/Paie/salaires.txt"} {
		if !exists(t, f.abs(rel)) {
			t.Errorf("%s removed through the .trash link", rel)
		}
	}
}
