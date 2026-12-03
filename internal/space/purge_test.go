package space

import (
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
)

func exists(t *testing.T, p string) bool {
	t.Helper()
	_, err := os.Lstat(p)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

func TestPurgeLaterThenFinish(t *testing.T) {
	f := newMountFixture(t)
	f.write("d/a.txt", "a")
	f.write("d/e/b.txt", "b")
	f.write("t.txt", "t")
	tok, err := f.sp.PurgeLater(f.ctx, "d")
	if err != nil || tok == "" {
		t.Fatalf("PurgeLater = %q, %v", tok, err)
	}
	aside := f.abs(".trash/.purge-" + tok)
	if exists(t, f.abs("d")) || !exists(t, aside+"/e/b.txt") {
		t.Fatal("the folder was not put aside whole")
	}
	if err := f.sp.FinishPurge(f.ctx, tok); err != nil {
		t.Fatal(err)
	}
	if exists(t, aside) {
		t.Error("FinishPurge left the folder")
	}
	if err := f.sp.FinishPurge(f.ctx, tok); err != nil {
		t.Errorf("FinishPurge twice = %v", err)
	}

	// An item of the trash: its batch goes once empty.
	if _, err := f.sp.Trash(f.ctx, Ref{Path: "t.txt"}, "b1"); err != nil {
		t.Fatal(err)
	}
	tok, err = f.sp.PurgeLater(f.ctx, ".trash/b1/t.txt")
	if err != nil || tok == "" {
		t.Fatalf("PurgeLater(trash) = %q, %v", tok, err)
	}
	if exists(t, f.abs(".trash/b1")) {
		t.Error("empty batch kept")
	}
	must(t, f.sp.FinishPurge(f.ctx, tok))

	// Gone already: nothing to do, not an error.
	if tok, err := f.sp.PurgeLater(f.ctx, "nope/x"); tok != "" || err != nil {
		t.Errorf("PurgeLater(gone) = %q, %v", tok, err)
	}
	must(t, f.sp.FinishPurge(f.ctx, ""))
	for _, bad := range []string{"../x", "a/../../b", ".trash", ".orrby-part-x"} {
		if _, err := f.sp.PurgeLater(f.ctx, bad); err == nil {
			t.Errorf("PurgeLater(%q) accepted", bad)
		}
	}
	if err := f.sp.FinishPurge(f.ctx, "../../d"); !errors.Is(err, ErrBadPath) {
		t.Errorf("FinishPurge(bad token) = %v", err)
	}
	f.sp.SetFlags(true, false)
	f.write("ro.txt", "r")
	if _, err := f.sp.PurgeLater(f.ctx, "ro.txt"); !errors.Is(err, ErrReadOnly) {
		t.Errorf("PurgeLater in a read-only space = %v", err)
	}
}

// What a crash leaves aside goes at the next CleanPurges; what this
// process is purging now stays. The rule trusts the in-memory list: a
// second Orrby on the same folder would have its own purges removed under
// it, which only does early what it was doing.
func TestCleanPurges(t *testing.T) {
	f := newMountFixture(t)
	f.write("keep.txt", "k")
	f.write("busy/x", "x")
	f.write(".trash/b1/old.txt", "o")
	left := ".purge-" + uuid.NewString()
	f.write(".trash/"+left+"/deep/file", "crash")
	tok, err := f.sp.PurgeLater(f.ctx, "busy")
	must(t, err)
	n, err := f.sp.CleanPurges(f.ctx)
	if err != nil || n != 1 {
		t.Fatalf("CleanPurges = %d, %v", n, err)
	}
	if exists(t, f.abs(".trash/"+left)) {
		t.Error("crash leftover kept")
	}
	if !exists(t, f.abs(".trash/.purge-"+tok+"/x")) {
		t.Error("a purge in progress was removed")
	}
	if !exists(t, f.abs(".trash/b1/old.txt")) || !exists(t, f.abs("keep.txt")) {
		t.Error("CleanPurges removed something else")
	}
	// After a restart the list is empty: everything aside goes.
	f.open()
	must(t, f.sp.Maintain(f.ctx))
	if exists(t, f.abs(".trash/.purge-"+tok)) {
		t.Error("leftover of the previous run kept")
	}
	// No .trash at all: nothing to do.
	g := newMountFixture(t)
	if n, err := g.sp.CleanPurges(g.ctx); n != 0 || err != nil {
		t.Errorf("CleanPurges without .trash = %d, %v", n, err)
	}
}

func TestCancelPurge(t *testing.T) {
	f := newMountFixture(t)
	f.write("a.txt", "a")
	tok, err := f.sp.PurgeLater(f.ctx, "a.txt")
	must(t, err)
	must(t, f.sp.CancelPurge(f.ctx, tok))
	if !exists(t, f.abs("a.txt")) {
		t.Fatal("not put back")
	}
	// The path was taken meanwhile: never replaced, the item stays aside.
	tok, err = f.sp.PurgeLater(f.ctx, "a.txt")
	must(t, err)
	f.write("a.txt", "new")
	if err := f.sp.CancelPurge(f.ctx, tok); !errors.Is(err, ErrExists) {
		t.Errorf("CancelPurge over a new file = %v", err)
	}
	if b, _ := os.ReadFile(f.abs("a.txt")); string(b) != "new" {
		t.Error("the new file was replaced")
	}
	// The last item of a trash batch comes back into a batch made again.
	if _, err := f.sp.Trash(f.ctx, Ref{Path: "a.txt"}, "b2"); err != nil {
		t.Fatal(err)
	}
	tok, err = f.sp.PurgeLater(f.ctx, ".trash/b2/a.txt")
	must(t, err)
	must(t, f.sp.CancelPurge(f.ctx, tok))
	if !exists(t, f.abs(".trash/b2/a.txt")) {
		t.Error("trash item not put back")
	}
	if err := f.sp.CancelPurge(f.ctx, "unknown"); !errors.Is(err, ErrNotFound) {
		t.Errorf("CancelPurge(unknown) = %v", err)
	}
}
