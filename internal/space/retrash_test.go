//go:build linux

package space

import (
	"errors"
	"testing"
)

// Retrash undoes a Restore whose index change did not commit (#112): the
// item goes back to the very place in .trash it came from, under its trash
// name, the batch folder made again when the Restore removed it as empty.
// It never replaces anything, and takes only a path inside the trash.
func TestMountedRetrash(t *testing.T) {
	f := newMountFixture(t)
	f.write("docs/a.txt", "a")
	f.write("b.txt", "b")

	// Back under another name: the restore removed the empty batch folder.
	tr, err := f.sp.Trash(f.ctx, Ref{Path: "b.txt"}, "b1")
	must(t, err)
	got, err := f.sp.Restore(f.ctx, tr, Ref{}, "b (2).txt")
	must(t, err)
	if exists(t, f.abs(".trash/b1")) {
		t.Fatal("the restore left the empty batch folder; this test needs it gone")
	}
	if err := f.sp.Retrash(f.ctx, got, tr); err != nil {
		t.Fatalf("Retrash = %v", err)
	}
	if !exists(t, f.abs(".trash/b1/b.txt")) || exists(t, f.abs("b (2).txt")) {
		t.Error("b (2).txt is not back at .trash/b1/b.txt")
	}

	// An item below a trashed folder goes back inside it.
	dr, err := f.sp.Trash(f.ctx, Ref{Path: "docs", Dir: true}, "b2")
	must(t, err)
	inner := Ref{Path: dr.Path + "/a.txt"}
	got, err = f.sp.Restore(f.ctx, inner, Ref{}, "a.txt")
	must(t, err)
	if err := f.sp.Retrash(f.ctx, got, inner); err != nil {
		t.Fatalf("Retrash below a trashed folder = %v", err)
	}
	if !exists(t, f.abs(".trash/b2/docs/a.txt")) || exists(t, f.abs("a.txt")) {
		t.Error("a.txt is not back at .trash/b2/docs/a.txt")
	}

	// Never over what took its place meanwhile.
	got, err = f.sp.Restore(f.ctx, inner, Ref{}, "a.txt")
	must(t, err)
	f.write(".trash/b2/docs/a.txt", "other")
	if err := f.sp.Retrash(f.ctx, got, inner); !errors.Is(err, ErrExists) {
		t.Errorf("Retrash onto a taken place = %v, want ErrExists", err)
	}
	if readFile(t, f.abs(".trash/b2/docs/a.txt")) != "other" || readFile(t, f.abs("a.txt")) != "a" {
		t.Error("a refused Retrash changed a file")
	}

	// Only to a place inside the trash.
	if err := f.sp.Retrash(f.ctx, got, Ref{Path: "docs2/a.txt"}); !errors.Is(err, ErrBadPath) {
		t.Errorf("Retrash outside the trash = %v, want ErrBadPath", err)
	}
	if !exists(t, f.abs("a.txt")) {
		t.Error("a refused Retrash moved a.txt")
	}
}
