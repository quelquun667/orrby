//go:build linux

package space

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// A .trash replaced by a link, or a file, is not Orrby's trash: trashing a
// file there says so (ErrTrashTaken) instead of "not found", and nothing
// moves (review of #357, point 4).
func TestMountedTrashLinkOrFileIsTaken(t *testing.T) {
	for _, kind := range []string{"link", "file"} {
		t.Run(kind, func(t *testing.T) {
			f := newMountFixture(t)
			f.write("Commun/keep.txt", "k")
			f.write("a.txt", "a")
			if kind == "link" {
				must(t, os.Symlink("Commun", f.abs(".trash")))
			} else {
				f.write(".trash", "x")
			}
			if _, err := f.sp.Trash(f.ctx, Ref{Path: "a.txt"}, "b1"); !errors.Is(err, ErrTrashTaken) {
				t.Errorf("Trash with .trash a %s = %v, want ErrTrashTaken", kind, err)
			}
			if _, err := f.sp.PurgeLater(f.ctx, "a.txt"); !errors.Is(err, ErrTrashTaken) {
				t.Errorf("PurgeLater with .trash a %s = %v, want ErrTrashTaken", kind, err)
			}
			if !exists(t, f.abs("a.txt")) || exists(t, f.abs("Commun/b1")) {
				t.Error("an item moved")
			}
			if p := ProbeMount(f.ctx, f.cfg()); !p.TrashTaken {
				t.Errorf("ProbeMount with .trash a %s: TrashTaken false", kind)
			}
		})
	}
}

// Orrby's .trash holds the space's mark. One made again on the disk, named
// exactly .trash, by someone who removed Orrby's once the trash was emptied,
// holds none: it is refused for trashing and for every reader, after a
// restart too, and the checkup says so (review of #357, point 3).
func TestMountedTrashMadeAgainOnTheDiskIsRefused(t *testing.T) {
	f := newMountFixture(t)
	saved := []string{f.cfg().TrashMark} // given when the space opened (adoptTrash)
	f.write("a.txt", "a")
	f.write("b.txt", "b")
	ref, err := f.sp.Trash(f.ctx, Ref{Path: "a.txt"}, "b1")
	must(t, err)
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(saved[0]) {
		t.Fatalf("mark saved = %q, want 64 hex digits", saved[0])
	}
	if b, _ := os.ReadFile(f.abs(".trash/" + trashMarkName)); string(b) != saved[0] {
		t.Fatalf("mark file %q, saved mark %q", b, saved[0])
	}
	tok, err := f.sp.PurgeLater(f.ctx, ref.Path) // the trash emptied
	must(t, err)
	must(t, f.sp.FinishPurge(f.ctx, tok))

	must(t, os.RemoveAll(f.abs(".trash")))
	must(t, os.Mkdir(f.abs(".trash"), 0o777)) //nolint:gosec // the folder someone else makes
	if _, err := f.sp.Trash(f.ctx, Ref{Path: "b.txt"}, "b2"); !errors.Is(err, ErrTrashTaken) {
		t.Errorf("Trash into a .trash made again on the disk = %v, want ErrTrashTaken", err)
	}
	if _, err := f.sp.PurgeLater(f.ctx, "b.txt"); !errors.Is(err, ErrTrashTaken) {
		t.Errorf("PurgeLater into a .trash made again on the disk = %v, want ErrTrashTaken", err)
	}
	if !exists(t, f.abs("b.txt")) || exists(t, f.abs(".trash/b2")) {
		t.Error("an item moved into the .trash made again")
	}
	if got := f.cfg().TrashMark; got != saved[0] {
		t.Errorf("mark saved after the refusals = %q, want the first one %q", got, saved[0])
	}

	cfg := f.cfg() // as the manager opens it after a restart
	sp, err := OpenMounted(cfg)
	must(t, err)
	if _, err := sp.Trash(f.ctx, Ref{Path: "b.txt"}, "b3"); !errors.Is(err, ErrTrashTaken) {
		t.Errorf("after a restart, Trash = %v, want ErrTrashTaken", err)
	}
	if p := ProbeMount(f.ctx, cfg); !p.TrashTaken {
		t.Error("ProbeMount of the .trash made again: TrashTaken false")
	}
	must(t, os.Remove(f.abs(".trash"))) // the administrator removes it
	if _, err := sp.Trash(f.ctx, Ref{Path: "b.txt"}, "b3"); err != nil {
		t.Fatalf("Trash once it is gone = %v", err)
	}
	if b, _ := os.ReadFile(f.abs(".trash/" + trashMarkName)); string(b) != saved[0] {
		t.Errorf("mark of the .trash made again by Orrby %q, want the saved one", b)
	}
	if p := ProbeMount(f.ctx, cfg); p.TrashTaken {
		t.Error("ProbeMount of Orrby's own .trash: TrashTaken true")
	}
}

// A mount made before marks adopts the .trash it finds, items and all, when
// it opens: refusing it would block every deletion there.
func TestMountedTrashMarkAdoptsTheTrashOfAnOlderMount(t *testing.T) {
	f := newMountFixture(t)
	f.unmark()
	f.write(".trash/b0/old.txt", "o")
	f.write("a.txt", "a")
	f.open() // as the manager opens it after the update
	saved := f.cfg().TrashMark
	if b, _ := os.ReadFile(f.abs(".trash/" + trashMarkName)); len(saved) != trashMarkLen || string(b) != saved {
		t.Fatalf("mark saved %q, mark file %q; want one, written in .trash", saved, b)
	}
	if _, err := f.sp.Trash(f.ctx, Ref{Path: "a.txt"}, "b1"); err != nil {
		t.Fatalf("first Trash of an older mount = %v", err)
	}
	if _, err := f.sp.Restore(f.ctx, Ref{Path: ".trash/b0/old.txt"}, Ref{}, "old.txt"); err != nil {
		t.Errorf("Restore of an item trashed before marks = %v", err)
	}
}

// CleanPurges never removes the .purge-* items of a .trash Orrby did not
// make: here one without the space's mark (review of #357, point 2).
func TestCleanPurgesLeavesATrashOrrbyDidNotMake(t *testing.T) {
	f := newMountFixture(t)
	cfg := f.cfg()
	cfg.TrashMark = strings.Repeat("a", trashMarkLen)
	sp, err := OpenMounted(cfg)
	must(t, err)
	left := ".purge-" + uuid.NewString()
	f.write(".trash/"+left+"/theirs.txt", "t")
	if n, err := sp.CleanPurges(f.ctx); n != 0 || err != nil {
		t.Errorf("CleanPurges of a .trash without the mark = %d, %v; want 0, nil", n, err)
	}
	if !exists(t, f.abs(".trash/"+left+"/theirs.txt")) {
		t.Error("CleanPurges removed a .purge item of a .trash Orrby did not make")
	}
	if _, err := sp.Restore(f.ctx, Ref{Path: ".trash/" + left + "/theirs.txt"}, Ref{}, "x.txt"); err == nil {
		t.Error("Restore out of a .trash Orrby did not make succeeded")
	}
	f.write(".trash/"+trashMarkName, cfg.TrashMark) // with it, it is Orrby's
	if n, err := sp.CleanPurges(f.ctx); n != 1 || err != nil {
		t.Errorf("CleanPurges of Orrby's .trash = %d, %v; want 1, nil", n, err)
	}
}

// unmark clears the saved trash mark, as for a mount made before marks.
func (f *mfix) unmark() {
	f.t.Helper()
	if _, err := f.db.ExecContext(f.ctx, `UPDATE mounts SET trash_mark = NULL WHERE space_id = ?`, f.spaceID); err != nil {
		f.t.Fatal(err)
	}
}

// marksFunc is a markStore made of two functions, to play a database that
// fails or one read before another adoption saved.
type marksFunc struct {
	load func(context.Context) (string, error)
	save func(context.Context, string) (string, error)
}

func (s marksFunc) trashMark(ctx context.Context) (string, error) { return s.load(ctx) }
func (s marksFunc) setTrashMark(ctx context.Context, mark string) (string, error) {
	return s.save(ctx, mark)
}

// The mark written in .trash but not saved (the database fails, Orrby stops
// first): the space keeps no mark, so trashing waits without moving
// anything, and the next try (the manager's next check, or the next start)
// adopts the same .trash with a new mark, items and all.
func TestTrashMarkWrittenButNotSaved(t *testing.T) {
	f := newMountFixture(t)
	f.unmark()
	f.write(".trash/b0/old.txt", "o")
	f.write("a.txt", "a")
	sp, err := OpenMounted(f.cfg())
	must(t, err)
	row := mountRow{q: f.q, spaceID: f.spaceID}
	broken := errors.New("database is locked")
	failing := marksFunc{load: row.trashMark, save: func(context.Context, string) (string, error) { return "", broken }}
	if err := sp.adoptTrash(f.ctx, failing); !errors.Is(err, broken) || sp.trashMark() != "" {
		t.Fatalf("adoptTrash with a failing save = %v, mark %q; want the error and no mark", err, sp.trashMark())
	}
	written, _ := os.ReadFile(f.abs(".trash/" + trashMarkName))
	if len(written) != trashMarkLen || f.cfg().TrashMark != "" {
		t.Fatalf("mark file %q, saved %q; want one written, none saved", written, f.cfg().TrashMark)
	}
	if _, err := sp.Trash(f.ctx, Ref{Path: "a.txt"}, "b1"); !errors.Is(err, errTrashUnmarked) {
		t.Errorf("Trash without a saved mark = %v, want errTrashUnmarked", err)
	}
	if _, err := sp.PurgeLater(f.ctx, "a.txt"); !errors.Is(err, errTrashUnmarked) {
		t.Errorf("PurgeLater without a saved mark = %v, want errTrashUnmarked", err)
	}
	if !exists(t, f.abs("a.txt")) {
		t.Fatal("a.txt moved without a saved mark")
	}

	must(t, sp.adoptTrash(f.ctx, row)) // the next check
	saved := f.cfg().TrashMark
	if b, _ := os.ReadFile(f.abs(".trash/" + trashMarkName)); len(saved) != trashMarkLen || string(b) != saved || saved == string(written) {
		t.Fatalf("after the next try: saved %q, mark file %q, first written %q; want a new one, saved and written", saved, b, written)
	}
	if _, err := sp.Trash(f.ctx, Ref{Path: "a.txt"}, "b1"); err != nil {
		t.Errorf("Trash once the mark is saved = %v", err)
	}
	if _, err := sp.Restore(f.ctx, Ref{Path: ".trash/b0/old.txt"}, Ref{}, "old.txt"); err != nil {
		t.Errorf("Restore of an item trashed before = %v", err)
	}
}

// The mark saved with no .trash on the disk (a space opened before its
// first trash): the first trash makes .trash with the mark in it as one
// step, so no .trash is ever left without it; the hidden folder a crash
// leaves in the middle of that step blocks nothing.
func TestTrashMarkSavedBeforeTheTrashIsMade(t *testing.T) {
	f := newMountFixture(t)
	mark := f.cfg().TrashMark
	if len(mark) != trashMarkLen || exists(t, f.abs(".trash")) {
		t.Fatalf("after the open: mark %q, .trash there %v; want a saved mark and no .trash", mark, exists(t, f.abs(".trash")))
	}
	crashed := TempPrefix + "trash-new-0123456789abcdef"
	f.write(crashed+"/"+trashMarkName, mark)
	f.write("a.txt", "a")
	if _, err := f.sp.Trash(f.ctx, Ref{Path: "a.txt"}, "b1"); err != nil {
		t.Fatalf("first Trash = %v", err)
	}
	if b, _ := os.ReadFile(f.abs(".trash/" + trashMarkName)); string(b) != mark {
		t.Errorf("mark file of the .trash made %q, want the saved one", b)
	}
	entries, err := os.ReadDir(f.root)
	must(t, err)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), TempPrefix+"trash-new-") && e.Name() != crashed {
			t.Errorf("left at the root after making .trash: %s", e.Name())
		}
	}
}

// The mark file is replaced in one step (writeTrashMark): a crash while a
// mark is written again, here at the next try after a save that failed,
// leaves the mark there before, whole, and a hidden temporary file that
// blocks nothing; the try after it adopts the .trash, items and all.
func TestTrashMarkWriteCutLeavesTheMarkBefore(t *testing.T) {
	f := newMountFixture(t)
	f.unmark()
	f.write(".trash/b0/old.txt", "o")
	f.write("a.txt", "a")
	sp, err := OpenMounted(f.cfg())
	must(t, err)
	row := mountRow{q: f.q, spaceID: f.spaceID}
	broken := errors.New("database is locked")
	failing := marksFunc{load: row.trashMark, save: func(context.Context, string) (string, error) { return "", broken }}
	if err := sp.adoptTrash(f.ctx, failing); !errors.Is(err, broken) {
		t.Fatalf("adoptTrash with a failing save = %v, want the error", err)
	}
	before, _ := os.ReadFile(f.abs(".trash/" + trashMarkName))

	type crash struct{}
	var atCut []byte
	t.Cleanup(func() { testHookBeforeMarkRename = nil })
	testHookBeforeMarkRename = func(*os.File, string) {
		atCut, _ = os.ReadFile(f.abs(".trash/" + trashMarkName))
		panic(crash{})
	}
	crashed := false
	func() {
		defer func() {
			testHookBeforeMarkRename = nil
			if r := recover(); r != nil {
				if _, ok := r.(crash); !ok {
					panic(r)
				}
				crashed = true
			}
		}()
		_ = sp.adoptTrash(f.ctx, row) // the next check, cut by a crash
	}()
	if !crashed {
		t.Fatal("the write of the mark never reached its rename")
	}
	if len(before) != trashMarkLen || string(atCut) != string(before) {
		t.Fatalf("at the cut the mark file holds %q, want the mark before, whole, %q", atCut, before)
	}
	if b, _ := os.ReadFile(f.abs(".trash/" + trashMarkName)); string(b) != string(before) || f.cfg().TrashMark != "" {
		t.Fatalf("after the crash: mark file %q, saved %q; want the mark before and none saved", b, f.cfg().TrashMark)
	}
	entries, err := os.ReadDir(f.abs(".trash"))
	must(t, err)
	left := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), TempPrefix+"trash-mark-new-") {
			left++
			if !IsReserved(TrashDir, e.Name()) {
				t.Errorf("the file the crash left, %s, is not reserved", e.Name())
			}
		}
	}
	if left != 1 {
		t.Errorf("the crash left %d temporary mark files, want 1", left)
	}

	sp2, err := OpenMounted(f.cfg()) // the start after the crash
	must(t, err)
	must(t, sp2.adoptTrash(f.ctx, row))
	if saved, b := f.cfg().TrashMark, readFile(t, f.abs(".trash/"+trashMarkName)); len(saved) != trashMarkLen || b != saved {
		t.Fatalf("after the crash, adoption: saved %q, mark file %q", saved, b)
	}
	if _, err := sp2.Trash(f.ctx, Ref{Path: "a.txt"}, "b1"); err != nil {
		t.Errorf("Trash after the crash = %v", err)
	}
	if _, err := sp2.Restore(f.ctx, Ref{Path: ".trash/b0/old.txt"}, Ref{}, "old.txt"); err != nil {
		t.Errorf("Restore of an item trashed before = %v", err)
	}
}

// Something else than a file at the mark's name in the .trash an older
// mount adopts (a folder or a link someone made there, or a folder made
// while the mark is written): Orrby removes nothing, and the adoption ends
// with the mark saved and that .trash refused (ErrTrashTaken, the
// checkup's line), not with an error tried again at every check for good
// (review of #357, point B).
func TestTrashMarkSlotNotAFileIsTaken(t *testing.T) {
	for _, kind := range []string{"folder", "link", "folder made meanwhile"} {
		t.Run(kind, func(t *testing.T) {
			f := newMountFixture(t)
			f.unmark()
			f.write(".trash/b0/old.txt", "o")
			f.write("a.txt", "a")
			slot := f.abs(".trash/" + trashMarkName)
			switch kind {
			case "folder":
				must(t, os.Mkdir(slot, 0o750))
			case "link":
				must(t, os.Symlink("b0/old.txt", slot))
			default:
				t.Cleanup(func() { testHookBeforeMarkRename = nil })
				testHookBeforeMarkRename = func(*os.File, string) { must(t, os.Mkdir(slot, 0o750)) }
			}
			sp, err := OpenMounted(f.cfg())
			must(t, err)
			if err := sp.adoptTrash(f.ctx, mountRow{q: f.q, spaceID: f.spaceID}); err != nil {
				t.Fatalf("adoptTrash with a %s at the mark's name = %v, want nil: taken, not tried again", kind, err)
			}
			testHookBeforeMarkRename = nil
			if len(sp.trashMark()) != trashMarkLen || f.cfg().TrashMark != sp.trashMark() {
				t.Fatalf("mark of the space %q, saved %q; want one, saved", sp.trashMark(), f.cfg().TrashMark)
			}
			fi, err := os.Lstat(slot)
			must(t, err)
			if (kind == "link") != (fi.Mode()&os.ModeSymlink != 0) || (kind != "link") != fi.IsDir() {
				t.Errorf("the %s at the mark's name was replaced: mode %s", kind, fi.Mode())
			}
			if readFile(t, f.abs(".trash/b0/old.txt")) != "o" {
				t.Error("the file the link points at changed")
			}
			if _, err := sp.Trash(f.ctx, Ref{Path: "a.txt"}, "b1"); !errors.Is(err, ErrTrashTaken) {
				t.Errorf("Trash with a %s at the mark's name = %v, want ErrTrashTaken", kind, err)
			}
			if !exists(t, f.abs("a.txt")) {
				t.Error("a.txt moved")
			}
			if p := ProbeMount(f.ctx, f.cfg()); !p.TrashTaken {
				t.Errorf("ProbeMount with a %s at the mark's name: TrashTaken false", kind)
			}
			entries, err := os.ReadDir(f.abs(".trash"))
			must(t, err)
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), TempPrefix+"trash-mark-new-") {
					t.Errorf("left in .trash: %s", e.Name())
				}
			}
		})
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p) //nolint:gosec // a path of the test's own fixture
	must(t, err)
	return string(b)
}

// Two adoptions of one space, the second having read the row before the
// first saved: the first mark saved is kept, and the mark file is written
// again with it, so the disk and the database never keep two secrets; an
// open after them takes the saved mark without writing.
func TestTrashMarkTwoAdoptionsKeepOne(t *testing.T) {
	f := newMountFixture(t)
	f.unmark()
	f.write(".trash/b0/old.txt", "o")
	f.write("a.txt", "a")
	row := mountRow{q: f.q, spaceID: f.spaceID}
	cfg := f.cfg()
	one, err := OpenMounted(cfg)
	must(t, err)
	two, err := OpenMounted(cfg)
	must(t, err)
	must(t, one.adoptTrash(f.ctx, row))
	first := f.cfg().TrashMark
	early := marksFunc{load: func(context.Context) (string, error) { return "", nil }, save: row.setTrashMark}
	must(t, two.adoptTrash(f.ctx, early))
	if b, _ := os.ReadFile(f.abs(".trash/" + trashMarkName)); string(b) != first || two.trashMark() != first || f.cfg().TrashMark != first {
		t.Fatalf("after two adoptions: mark file %q, second space %q, saved %q; want the first %q everywhere",
			b, two.trashMark(), f.cfg().TrashMark, first)
	}
	if _, err := one.Trash(f.ctx, Ref{Path: "a.txt"}, "b1"); err != nil {
		t.Errorf("Trash by the first space = %v", err)
	}
	three, err := OpenMounted(cfg)
	must(t, err)
	must(t, three.adoptTrash(f.ctx, marksFunc{load: row.trashMark, save: func(context.Context, string) (string, error) {
		t.Error("an open with a saved mark saved another")
		return "", nil
	}}))
	if three.trashMark() != first {
		t.Errorf("an open after them: mark %q, want the saved one", three.trashMark())
	}
}
