package space

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// casefoldChild marks the run of a test inside the user and mount
// namespace made by inMountNamespace.
const casefoldChild = "ORRBY_TEST_IN_MOUNT_NS"

// fsCasefoldFL is FS_CASEFOLD_FL of linux/fs.h (chattr +F).
const fsCasefoldFL = 0x40000000

// inMountNamespace runs the test name again, alone, inside a new user and
// mount namespace (unshare -rm), where it may mount a tmpfs; it reports
// true when the caller is that run. It skips, with the reason, when the
// namespace cannot be made.
func inMountNamespace(t *testing.T, name string) bool {
	t.Helper()
	if os.Getenv(casefoldChild) != "" {
		return true
	}
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		t.Skip("needs unshare (util-linux) to mount a casefold tmpfs in a user namespace")
	}
	cmd := exec.CommandContext(t.Context(), unshare, "-rm", os.Args[0], "-test.run=^"+name+"$", "-test.count=1", "-test.v", "-test.timeout=2m") //nolint:gosec // the test binary itself
	cmd.Env = append(os.Environ(), casefoldChild+"=1")
	out, err := cmd.CombinedOutput()
	text := string(out)
	switch {
	case !strings.Contains(text, "=== RUN   "+name):
		t.Skipf("cannot make a user and mount namespace (%v): %s", err, strings.TrimSpace(text))
	case err != nil:
		t.Fatalf("in a mount namespace: %v\n%s", err, text)
	case strings.Contains(text, "--- SKIP: "+name):
		t.Skipf("in a mount namespace:\n%s", text)
	case !strings.Contains(text, "--- PASS: "+name):
		t.Fatalf("the test did not pass in a mount namespace:\n%s", text)
	}
	t.Logf("ran on a casefold tmpfs in a mount namespace:\n%s", text)
	return false
}

// casefoldTempDir mounts a tmpfs with casefold, makes a case-insensitive
// folder in it (chattr +F) and points TMPDIR at it, so the t.TempDir of
// the fixture made next is on that disk. It skips where the kernel has no
// casefold tmpfs (before 6.13, or without CONFIG_UNICODE).
func casefoldTempDir(t *testing.T) {
	t.Helper()
	mp, err := os.MkdirTemp("", "orrby-casefold-")
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Mount("none", mp, "tmpfs", 0, "casefold,size=64m"); err != nil {
		_ = os.Remove(mp)
		t.Skipf("no tmpfs with casefold here (kernel 6.13 or later with CONFIG_UNICODE): %v", err)
	}
	t.Cleanup(func() {
		_ = unix.Unmount(mp, 0)
		_ = os.Remove(mp)
	})
	dir := filepath.Join(mp, "c")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		t.Fatal(err)
	}
	flags, err := unix.IoctlGetUint32(fd, unix.FS_IOC_GETFLAGS)
	if err == nil {
		err = unix.IoctlSetPointerInt(fd, unix.FS_IOC_SETFLAGS, int(flags|fsCasefoldFL))
	}
	_ = unix.Close(fd)
	if err != nil {
		t.Skipf("chattr +F on the casefold tmpfs: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "Probe"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "PROBE")); err != nil {
		t.Fatalf("the casefold folder is case-sensitive: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "probe")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", dir)
}

// TestMountedTrashCaseInsensitiveDisk (#329): on a case-insensitive disk,
// a folder ".Trash" at the root of a mounted space is what the name .trash
// opens. Before the fix, a person with the right to make folders at the
// root made one; Orrby then put what everyone trashed (a payslip of
// RH/Paie) in it, and the scanner indexed it as an ordinary folder of the
// root, readable with the root's rights. Now no spelling of .trash can be
// made by a person, a .Trash that Orrby did not make is neither the trash
// nor indexed, and Orrby's own .trash swapped on the disk for another
// spelling is refused too. It runs on a real casefold tmpfs, in a user and
// mount namespace.
func TestMountedTrashCaseInsensitiveDisk(t *testing.T) {
	if !inMountNamespace(t, "TestMountedTrashCaseInsensitiveDisk") {
		return
	}
	casefoldTempDir(t)
	f := newMountFixture(t)
	f.sp.SetFlags(false, true) // Administration: show hidden files
	f.write("RH/Paie/salaires.txt", "secret payroll")
	f.write("RH/note.txt", "note")
	f.full()
	payslip := Ref{Path: "RH/Paie/salaires.txt"}

	// A person cannot make any spelling of .trash at the root, nor of
	// TempPrefix anywhere.
	for _, name := range []string{".Trash", ".TRASH", ".tra\u017fh", ".tr\u200dash"} {
		if _, err := f.sp.Mkdir(f.ctx, Ref{Path: "", Dir: true}, name); !errors.Is(err, ErrReserved) {
			t.Errorf("Mkdir(root, %q) = %v, want ErrReserved", name, err)
		}
	}
	if _, err := f.sp.Mkdir(f.ctx, Ref{Path: "RH", Dir: true}, ".ORRBY-part-x"); !errors.Is(err, ErrReserved) {
		t.Errorf("Mkdir(RH, .ORRBY-part-x) = %v, want ErrReserved", err)
	}

	// Someone makes .Trash on the disk itself (a Windows user of the
	// share). Orrby puts nothing in it, and does not index it.
	foreign := filepath.Join(f.root, ".Trash")
	if err := os.Mkdir(foreign, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := f.sp.Trash(f.ctx, payslip, "b1"); !errors.Is(err, ErrTrashTaken) {
		t.Fatalf("Trash with a foreign .Trash at the root = %v, want ErrTrashTaken", err)
	}
	if _, err := f.sp.PurgeLater(f.ctx, payslip.Path); !errors.Is(err, ErrTrashTaken) {
		t.Fatalf("PurgeLater with a foreign .Trash at the root = %v, want ErrTrashTaken", err)
	}
	if left, _ := os.ReadDir(foreign); len(left) != 0 {
		t.Fatalf("the foreign .Trash holds %v", left)
	}
	if _, err := os.Stat(filepath.Join(f.root, payslip.Path)); err != nil {
		t.Fatalf("the payslip left its folder: %v", err)
	}
	f.full()
	if n := f.node(".Trash"); n.ID != "" {
		t.Fatalf("the foreign .Trash is indexed as node %s", n.ID)
	}

	// Once that folder is gone, Orrby makes its own .trash and uses it;
	// nothing in it is indexed.
	if err := os.Remove(foreign); err != nil {
		t.Fatal(err)
	}
	ref, err := f.sp.Trash(f.ctx, payslip, "b1")
	if err != nil || ref.Path != ".trash/b1/salaires.txt" {
		t.Fatalf("Trash = %q, %v", ref.Path, err)
	}
	if _, err := os.Lstat(filepath.Join(f.root, ".trash")); err != nil {
		t.Fatal(err)
	}
	ref2, err := f.sp.Trash(f.ctx, Ref{Path: "RH/note.txt"}, "b2") // the kept identity
	if err != nil || ref2.Path != ".trash/b2/note.txt" {
		t.Fatalf("second Trash = %q, %v", ref2.Path, err)
	}
	f.full()
	for _, p := range []string{".trash", ".Trash", ".trash/b1/salaires.txt", ".Trash/b1/salaires.txt"} {
		if n := f.node(p); n.ID != "" {
			t.Fatalf("%s is indexed as node %s", p, n.ID)
		}
	}
	if _, err := f.sp.Restore(f.ctx, ref2, Ref{Path: "RH", Dir: true}, "note.txt"); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	// Orrby's .trash swapped on the disk for a .TRASH of someone else: the
	// identity kept from the last trash does not vouch for it.
	if err := os.RemoveAll(filepath.Join(f.root, ".trash")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(f.root, ".TRASH"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := f.sp.Trash(f.ctx, Ref{Path: "RH/note.txt"}, "b3"); !errors.Is(err, ErrTrashTaken) {
		t.Fatalf("Trash with .trash swapped for .TRASH = %v, want ErrTrashTaken", err)
	}

	// The data folder reached through another spelling of the root is still
	// refused: ResolveRoot compares identities, not names.
	if err := os.Mkdir(filepath.Join(f.root, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	var re *RootError
	if _, err := ResolveRoot(f.root, f.mounts, filepath.Join(f.mounts, "DISK", "data")); !errors.As(err, &re) {
		t.Fatalf("ResolveRoot with the data folder in DISK/data = %v, want a RootError", err)
	}
	t.Logf("data folder through DISK/data: %s", re.Reason)
}

// TestMountedTrashCaseInsensitiveDiskUnmarked: a space with no trash mark
// yet (a database updated from 0.7, before marks) on a case-insensitive
// disk, with a ".Trash" someone made on the disk. The open adopts no
// .trash but one named exactly so (exactTrash): the .Trash gets no mark,
// nothing is put in it, and the checkup says the trash is taken. It runs on
// a real casefold tmpfs, in a user and mount namespace.
func TestMountedTrashCaseInsensitiveDiskUnmarked(t *testing.T) {
	if !inMountNamespace(t, "TestMountedTrashCaseInsensitiveDiskUnmarked") {
		return
	}
	casefoldTempDir(t)
	f := newMountFixture(t)
	f.unmark()
	f.write("RH/Paie/salaires.txt", "secret payroll")
	foreign := filepath.Join(f.root, ".Trash")
	must(t, os.Mkdir(foreign, 0o750))
	must(t, os.WriteFile(filepath.Join(foreign, "theirs.txt"), []byte("t"), 0o600))

	f.open() // as the manager opens it after the update (giveMark)
	if _, err := os.Lstat(filepath.Join(foreign, trashMarkName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the foreign .Trash got a mark file (%v): it was adopted", err)
	}
	payslip := Ref{Path: "RH/Paie/salaires.txt"}
	if _, err := f.sp.Trash(f.ctx, payslip, "b1"); !errors.Is(err, ErrTrashTaken) {
		t.Fatalf("Trash with a foreign .Trash and no mark before = %v, want ErrTrashTaken", err)
	}
	if left, _ := os.ReadDir(foreign); len(left) != 1 || left[0].Name() != "theirs.txt" {
		t.Fatalf("the foreign .Trash holds %v, want theirs.txt only", left)
	}
	if !exists(t, filepath.Join(f.root, payslip.Path)) {
		t.Fatal("the payslip left its folder")
	}
	if p := ProbeMount(f.ctx, f.cfg()); !p.TrashTaken {
		t.Error("ProbeMount with a foreign .Trash: TrashTaken false")
	}
}
