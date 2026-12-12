//go:build linux

package space

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func stageNames(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for _, n := range dirNames(t, dir) {
		if strings.HasPrefix(n, CopyStagePrefix) {
			out = append(out, n)
		}
	}
	return out
}

func mtime(t *testing.T, p string) time.Time {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.ModTime()
}

// A folder copied into a mounted space: hidden while written, never
// indexed, then renamed whole to its name, with the source's times.
func TestCopyStageCommit(t *testing.T) {
	f := newMountFixture(t)
	f.full()
	must(t, os.MkdirAll(f.abs("dest"), 0o750))
	st, err := f.sp.CopyStage(f.ctx, "dest", "c1")
	if err != nil {
		t.Fatal(err)
	}
	if got := stageNames(t, f.abs("dest")); len(got) != 1 || got[0] != ".orrby-copy-c1" {
		t.Fatalf("dest holds %v, want the stage .orrby-copy-c1", got)
	}
	when := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := st.Mkdir(f.ctx, "", when); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Mkdir(f.ctx, "sub", when.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	e, err := st.Write(f.ctx, "a.txt", strings.NewReader("hello"), when.Add(2*time.Hour))
	if err != nil || e.Size != 5 || e.ID == (FileID{}) || !e.ModTime.Equal(when.Add(2*time.Hour)) {
		t.Fatalf("Write = %+v, %v", e, err)
	}
	if _, err := st.Write(f.ctx, "sub/b.txt", strings.NewReader("world"), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write(f.ctx, "a.txt", strings.NewReader("again"), time.Time{}); !errors.Is(err, ErrExists) {
		t.Errorf("Write over a written name = %v, want ErrExists", err)
	}
	// A rescan neither indexes nor removes the copy being written.
	if err := f.sc.ScanDir(f.ctx, "dest"); err != nil {
		t.Fatal(err)
	}
	if n := f.count(); n != 1 {
		t.Errorf("%d nodes indexed while the copy is written, want 1 (dest)", n)
	}
	if err := st.Commit("Photos"); err != nil {
		t.Fatal(err)
	}
	if got := stageNames(t, f.abs("dest")); len(got) != 0 {
		t.Errorf("dest still holds %v after Commit", got)
	}
	for rel, want := range map[string]string{"dest/Photos/a.txt": "hello", "dest/Photos/sub/b.txt": "world"} {
		if b, err := os.ReadFile(f.abs(rel)); err != nil || string(b) != want {
			t.Errorf("%s = %q, %v; want %q", rel, b, err, want)
		}
	}
	for rel, want := range map[string]time.Time{"dest/Photos": when, "dest/Photos/sub": when.Add(time.Hour)} {
		if got := mtime(t, f.abs(rel)); !got.Equal(want) {
			t.Errorf("%s modified %v, want %v", rel, got, want)
		}
	}
	if err := st.Abort(); err != nil {
		t.Errorf("Abort after Commit = %v", err)
	}
	if _, err := os.Stat(f.abs("dest/Photos/a.txt")); err != nil {
		t.Errorf("Abort after Commit removed the copy: %v", err)
	}
	if _, err := st.Write(f.ctx, "c.txt", strings.NewReader("late"), time.Time{}); err == nil {
		t.Error("Write after Commit succeeded")
	}
}

// Commit never replaces: an empty folder, a file or a full folder at the
// name stays as it was, and the copy stays staged for another name.
func TestCopyStageCommitNeverReplaces(t *testing.T) {
	f := newMountFixture(t)
	f.full()
	must(t, os.MkdirAll(f.abs("dest/Empty"), 0o750))
	must(t, os.MkdirAll(f.abs("dest/Full"), 0o750))
	f.write("dest/Full/keep.txt", "kept")
	f.write("dest/File", "a file")
	st, err := f.sp.CopyStage(f.ctx, "dest", "c2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write(f.ctx, "a.txt", strings.NewReader("copy"), time.Time{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Empty", "Full", "File"} {
		if err := st.Commit(name); err == nil {
			t.Errorf("Commit(%q) over a taken name succeeded", name)
		}
	}
	if err := st.Commit("Empty"); !errors.Is(err, ErrExists) {
		t.Errorf("Commit over an empty folder = %v, want ErrExists", err)
	}
	if names := dirNames(t, f.abs("dest/Empty")); len(names) != 0 {
		t.Errorf("Empty holds %v: replaced by the copy", names)
	}
	if b, _ := os.ReadFile(f.abs("dest/Full/keep.txt")); string(b) != "kept" {
		t.Errorf("Full/keep.txt = %q", b)
	}
	if b, _ := os.ReadFile(f.abs("dest/File")); string(b) != "a file" {
		t.Errorf("File = %q", b)
	}
	if err := st.Commit("Empty (2)"); err != nil {
		t.Fatalf("Commit under a free name after a refusal = %v", err)
	}
	if b, _ := os.ReadFile(f.abs("dest/Empty (2)/a.txt")); string(b) != "copy" {
		t.Errorf("the copy = %q", b)
	}
	if err := st.Commit("other"); err == nil {
		t.Error("a second Commit succeeded")
	}
}

// Abort removes the copy and nothing else, and can be called again.
func TestCopyStageAbortScope(t *testing.T) {
	f := newMountFixture(t)
	f.full()
	must(t, os.MkdirAll(f.abs("dest/Other"), 0o750))
	f.write("dest/other.txt", "stays")
	f.write("dest/Other/in.txt", "stays too")
	st, err := f.sp.CopyStage(f.ctx, "dest", "c3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Mkdir(f.ctx, "deep", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write(f.ctx, "deep/x.bin", strings.NewReader("x"), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := st.Abort(); err != nil {
		t.Fatal(err)
	}
	if err := st.Abort(); err != nil {
		t.Errorf("a second Abort = %v", err)
	}
	names := dirNames(t, f.abs("dest"))
	if strings.Join(names, ",") != "Other,other.txt" {
		t.Errorf("dest holds %v after Abort, want Other, other.txt", names)
	}
	if b, _ := os.ReadFile(f.abs("dest/Other/in.txt")); string(b) != "stays too" {
		t.Errorf("Other/in.txt = %q", b)
	}
	// The id is free again.
	st2, err := f.sp.CopyStage(f.ctx, "dest", "c3")
	if err != nil {
		t.Fatalf("CopyStage after Abort = %v", err)
	}
	must(t, st2.Abort())
}

// No link is ever followed: not at the target folder, not inside the copy,
// not at the name of a file being written.
func TestCopyStageNeverFollowsLinks(t *testing.T) {
	f := newMountFixture(t)
	f.full()
	must(t, os.MkdirAll(f.abs("real"), 0o750))
	outside := t.TempDir()
	must(t, os.Symlink(f.abs("real"), f.abs("link")))
	if _, err := f.sp.CopyStage(f.ctx, "link", "c4"); err == nil {
		t.Error("CopyStage through a link to a folder succeeded")
	}
	if names := dirNames(t, f.abs("real")); len(names) != 0 {
		t.Errorf("real holds %v: the link was followed", names)
	}
	st, err := f.sp.CopyStage(f.ctx, "real", "c4")
	if err != nil {
		t.Fatal(err)
	}
	stage := f.abs("real/.orrby-copy-c4")
	must(t, os.Symlink(outside, stage+"/sub"))
	if _, err := st.Write(f.ctx, "sub/x.txt", strings.NewReader("out"), time.Time{}); err == nil {
		t.Error("Write through a link inside the copy succeeded")
	}
	if _, err := st.Mkdir(f.ctx, "sub/y", time.Time{}); err == nil {
		t.Error("Mkdir through a link inside the copy succeeded")
	}
	must(t, os.WriteFile(outside+"/target.txt", []byte("outside"), 0o600))
	must(t, os.Symlink(outside+"/target.txt", stage+"/a.txt"))
	if _, err := st.Write(f.ctx, "a.txt", strings.NewReader("over"), time.Time{}); err == nil {
		t.Error("Write over a link succeeded")
	}
	if names := dirNames(t, outside); len(names) != 1 {
		t.Errorf("outside holds %v: a link was followed", names)
	}
	if b, _ := os.ReadFile(outside + "/target.txt"); string(b) != "outside" { //nolint:gosec // G304: the test's own folder
		t.Errorf("the link's target = %q: written through the link", b)
	}
	// The stage swapped for a link to another folder: refused.
	must(t, os.Rename(stage, f.abs("real/moved")))
	must(t, os.Symlink(outside, stage))
	if _, err := st.Write(f.ctx, "b.txt", strings.NewReader("out"), time.Time{}); err == nil {
		t.Error("Write into a stage swapped for a link succeeded")
	}
	if err := st.Commit("Done"); err == nil {
		t.Error("Commit of a stage swapped for a link succeeded")
	}
	if names := dirNames(t, outside); len(names) != 1 {
		t.Errorf("outside holds %v", names)
	}
	if err := st.Abort(); err != nil {
		t.Errorf("Abort = %v", err)
	}
	if _, err := os.Stat(outside + "/target.txt"); err != nil {
		t.Errorf("Abort removed what a link named: %v", err)
	}
}

// A rescan never removes a copy being written, however old its folder
// looks, and removes the folder a stopped copy left more than a day ago.
func TestCopyStageRescan(t *testing.T) {
	f := newMountFixture(t)
	f.full()
	st, err := f.sp.CopyStage(f.ctx, "", "live")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write(f.ctx, "a.txt", strings.NewReader("live"), time.Time{}); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	must(t, os.Chtimes(f.abs(".orrby-copy-live"), old, old))
	must(t, os.MkdirAll(f.abs(".orrby-copy-crashed/sub"), 0o750))
	f.write(".orrby-copy-crashed/sub/left.bin", "left by a crash")
	must(t, os.Chtimes(f.abs(".orrby-copy-crashed"), old, old))
	must(t, os.MkdirAll(f.abs(".orrby-copy-recent"), 0o750))
	if err := f.sc.ScanDir(f.ctx, ""); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(stageNames(t, f.root), ","); got != ".orrby-copy-live,.orrby-copy-recent" {
		t.Errorf("root holds stages %s, want .orrby-copy-live,.orrby-copy-recent", got)
	}
	if n := f.count(); n != 0 {
		t.Errorf("%d nodes indexed from the stages, want 0", n)
	}
	if _, err := st.Write(f.ctx, "b.txt", strings.NewReader("more"), time.Time{}); err != nil {
		t.Errorf("Write after the rescan = %v", err)
	}
	if err := st.Commit("Copied"); err != nil {
		t.Fatalf("Commit after the rescan = %v", err)
	}
	if b, _ := os.ReadFile(f.abs("Copied/a.txt")); string(b) != "live" {
		t.Errorf("Copied/a.txt = %q", b)
	}
}

// A copy started again after a restart finds the folder it left and starts
// from an empty one; the same id twice in one process is refused.
func TestCopyStageRestart(t *testing.T) {
	f := newMountFixture(t)
	f.full()
	st, err := f.sp.CopyStage(f.ctx, "", "again")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write(f.ctx, "half.bin", strings.NewReader("half"), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.sp.CopyStage(f.ctx, "", "again"); !errors.Is(err, ErrExists) {
		t.Errorf("CopyStage of an id being written = %v, want ErrExists", err)
	}
	f.open() // a restart: this process writes nothing
	st2, err := f.sp.CopyStage(f.ctx, "", "again")
	if err != nil {
		t.Fatal(err)
	}
	if names := dirNames(t, f.abs(".orrby-copy-again")); len(names) != 0 {
		t.Errorf("the stage holds %v after a restart, want it empty", names)
	}
	must(t, st2.Abort())
}

func TestCopyStageRefusals(t *testing.T) {
	f := newMountFixture(t)
	f.full()
	for _, id := range []string{"", "../x", "a/b", ".x", strings.Repeat("a", 65)} {
		if _, err := f.sp.CopyStage(f.ctx, "", id); err == nil {
			t.Errorf("CopyStage with id %q succeeded", id)
		}
	}
	st, err := f.sp.CopyStage(f.ctx, "", "names")
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"../x", "a//b", ".orrby-part-x", "/abs", "a/.."} {
		if _, err := st.Write(f.ctx, rel, strings.NewReader("x"), time.Time{}); err == nil {
			t.Errorf("Write(%q) succeeded", rel)
		}
	}
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	if _, err := st.Write(ctx, "cut.bin", strings.NewReader("x"), time.Time{}); !errors.Is(err, context.Canceled) {
		t.Errorf("Write with a cancelled context = %v", err)
	}
	pr, pw := io.Pipe()
	_ = pw.CloseWithError(errors.New("source broke"))
	if _, err := st.Write(f.ctx, "broken.bin", pr, time.Time{}); err == nil {
		t.Error("Write from a broken source succeeded")
	}
	if names := dirNames(t, f.abs(".orrby-copy-names")); len(names) != 0 {
		t.Errorf("failed writes left %v", names)
	}
	must(t, st.Abort())
	f.sp.SetFlags(true, false)
	if _, err := f.sp.CopyStage(f.ctx, "", "ro"); !errors.Is(err, ErrReadOnly) {
		t.Errorf("CopyStage in a read-only space = %v, want ErrReadOnly", err)
	}
}
