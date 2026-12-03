package api

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// An account's upload reserves its room only while it is active
// (reserve.Holds, owner's decision, 2026-11-23): an idle one gives the disk
// back, takes its reservations back before more bytes, and its file is
// checked against the quota again when it is made (#260, #255).

// heldIn is how many bytes the upload at loc received in the upload folder
// dir; -1 once it is gone.
func heldIn(t *testing.T, dir, loc string) int64 {
	t.Helper()
	st, err := os.Stat(filepath.Join(dir, uploadIDOf(loc)))
	if errors.Is(err, fs.ErrNotExist) {
		return -1
	}
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

// idle makes the upload at loc look created and last written two hours ago.
func (u *uploadEnv) idle(loc string) {
	u.t.Helper()
	u.setUploadTimes(loc, u.clock.Add(-2*time.Hour), u.clock.Add(-2*time.Hour))
}

func (u *uploadEnv) adminMeta(name string) string {
	return tusMeta("spaceId", strconv.FormatInt(u.adminSpace, 10), "filename", name)
}

// A disk of 10 GiB free past the margin.
func (u *uploadEnv) tenGiBFree() {
	u.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin + 10*gib, nil }
}

// An account without quota announces 10 GiB and sends nothing: two hours
// later, it holds no disk, and another account's 1 MiB passes. Taking its
// room back is refused while the room is short, without writing a byte,
// and accepted once the room is there.
func TestAccountIdleUploadReservesNoDisk(t *testing.T) {
	u := newUploadEnv(t)
	u.tenGiBFree()
	big := u.mustCreate(u.alexC, int(10*gib), u.alexMeta("big.bin"))
	u.idle(big)
	u.mustCreate(u.adminC, 1<<20, u.adminMeta("small.bin"))
	rec := u.patch(u.alexC, big, 0, "abc")
	body := rec.Body.String()
	wantError(t, rec, http.StatusRequestEntityTooLarge, "quota_exceeded")
	// Told as at its creation: an account without quota reads the disk.
	if !strings.Contains(body, errDiskFull.message) {
		t.Errorf("refusal %s, want the disk's message", body)
	}
	if n := heldIn(t, u.srv.uploadDir, big); n != 0 {
		t.Fatalf("the refused upload holds %d bytes", n)
	}
	u.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin + 20*gib, nil }
	wantStatus(t, u.patch(u.alexC, big, 0, "abc"), http.StatusNoContent)
	if n := heldIn(t, u.srv.uploadDir, big); n != 3 {
		t.Fatalf("the resumed upload holds %d bytes, want 3", n)
	}
	// Active again: it holds the disk once more.
	wantError(t, u.create(u.adminC, int(11*gib), u.adminMeta("more.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
}

// An active upload keeps its reservation: one created two hours ago that
// received bytes half an hour ago still holds the disk.
func TestAccountActiveUploadKeepsTheDisk(t *testing.T) {
	u := newUploadEnv(t)
	u.tenGiBFree()
	fresh := u.mustCreate(u.alexC, int(10*gib), u.alexMeta("fresh.bin"))
	wantError(t, u.create(u.adminC, 1<<20, u.adminMeta("small.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	wantStatus(t, u.patch(u.alexC, fresh, 0, "abc"), http.StatusNoContent)
	u.setUploadTimes(fresh, u.clock.Add(-2*time.Hour), u.clock.Add(-30*time.Minute))
	wantError(t, u.create(u.adminC, 1<<20, u.adminMeta("small.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
}

// #260: quota 10, X of 6 idle two hours, Y of 6 accepted; Y finishes, and
// X, which comes back, is refused before it writes a byte: 12 bytes never
// land in a quota of 10.
func TestAccountIdleUploadQuotaRetaken(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`UPDATE users SET quota_bytes = 10 WHERE id = ?`, u.alex.ID)
	x := u.mustCreate(u.alexC, 6, u.alexMeta("x.txt"))
	u.idle(x)
	y := u.mustCreate(u.alexC, 6, u.alexMeta("y.txt"))
	wantStatus(t, u.patch(u.alexC, y, 0, "ghijkl"), http.StatusNoContent)
	wantError(t, u.patch(u.alexC, x, 0, "abcdef"), http.StatusRequestEntityTooLarge, "quota_exceeded")
	if n := heldIn(t, u.srv.uploadDir, x); n != 0 {
		t.Errorf("the refused upload holds %d bytes", n)
	}
	if n := u.count(`SELECT count(*) FROM nodes WHERE space_id = ? AND is_dir = 0`, u.alexSpace); n != 1 {
		t.Fatalf("%d files, want 1", n)
	}
}

// The finish of an account's upload checks the quota again (#260): a file
// that came by another way took the room; the refusal is final, nothing
// is created and the upload is deleted.
func TestAccountFinishChecksQuota(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`UPDATE users SET quota_bytes = 10 WHERE id = ?`, u.alex.ID)
	x := u.mustCreate(u.alexC, 6, u.alexMeta("x.txt"))
	u.addFile("f-other", u.alexSpace, "", "other.txt", "abcdef")
	wantError(t, u.patch(u.alexC, x, 0, "ghijkl"), http.StatusRequestEntityTooLarge, "quota_exceeded")
	if n := u.count(`SELECT coalesce(sum(size), 0) FROM nodes WHERE space_id = ? AND is_dir = 0`, u.alexSpace); n != 6 {
		t.Fatalf("used %d, quota 10", n)
	}
	if n := heldIn(t, u.srv.uploadDir, x); n != -1 {
		t.Errorf("the refused upload is still there (%d bytes)", n)
	}
}

// An idle upload to a mounted space owes nothing on either disk: a second
// upload passes, and the first is refused when it comes back to a disk
// that has no room left for it.
func TestAccountIdleMountUploadOwesNothing(t *testing.T) {
	for _, c := range []struct{ name, full string }{{"data disk", "data"}, {"mount disk", fakeMountRoot}} {
		t.Run(c.name, func(t *testing.T) {
			m := newMountEnv(t)
			id := m.mount("music")
			m.guarded(id)
			m.srv.uploads.freeSpace = func(dir string) (uint64, error) {
				if (c.full == fakeMountRoot) == (dir == fakeMountRoot) {
					return uploadDiskMargin + 100, nil
				}
				return 1 << 50, nil
			}
			rec := m.tusCreate(m.adminC, id, "", "a.bin", 60)
			wantStatus(t, rec, http.StatusCreated)
			a := rec.Header().Get("Location")
			old := time.Now().Add(-2 * time.Hour)
			if err := os.Chtimes(filepath.Join(m.srv.uploadDir, uploadIDOf(a)), old, old); err != nil {
				t.Fatal(err)
			}
			wantStatus(t, m.tusCreate(m.adminC, id, "", "b.bin", 60), http.StatusCreated)
			rec = m.do(http.MethodPatch, a, strings.Repeat("x", 60), tusOpts(m.adminC,
				withHeader("Content-Type", "application/offset+octet-stream"), withHeader("Upload-Offset", "0"))...)
			wantError(t, rec, http.StatusRequestEntityTooLarge, "quota_exceeded")
			if n := heldIn(t, m.srv.uploadDir, a); n != 0 {
				t.Errorf("the refused upload holds %d bytes", n)
			}
		})
	}
}

// An idle upload that replaces a file in place takes its room back with
// the replaced file's credit, as at its creation: 60 replaced by 70 fits
// in a quota of 100.
func TestAccountIdleReplaceKeepsItsCredit(t *testing.T) {
	r := newReplaceEnv(t)
	r.exec(`UPDATE users SET quota_bytes = 100 WHERE id = ?`, r.alex.ID)
	r.record(1)
	id := r.send("big.bin", strings.Repeat("a", 60), "")
	loc := r.mustCreate(r.alexC, 70, r.alexMeta("big.bin", metaReplace, id))
	r.idle(loc)
	rec := r.patch(r.alexC, loc, 0, strings.Repeat("b", 70))
	wantStatus(t, rec, http.StatusNoContent)
	if got := rec.Header().Get(headerNodeID); got != id {
		t.Fatalf("node %q, want %q replaced in place", got, id)
	}
}
