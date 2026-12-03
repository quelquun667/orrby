package api

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// The rules of an idle upload that takes its reservations back (retake)
// are the creation's: the link's share of the disk, the disk, the rounded
// quota room.

func TestDropRetakeKeepsTheLinkShare(t *testing.T) {
	d := newDropTest(t)
	d.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin + 10*gib, nil }
	l := d.dropLink(nil)
	a := d.mustDrop(l.token, int(5*gib), dropMeta("a.bin"))
	d.age(a)
	d.mustDrop(l.token, int(5*gib), dropMeta("b.bin")) // takes the link's half
	wantError(t, d.tus(http.MethodPatch, a, 0, "x", nil), http.StatusRequestEntityTooLarge, "quota_exceeded")
	if n := d.held(a); n != 0 {
		t.Errorf("the refused upload holds %d bytes", n)
	}
}

func TestDropRetakeChecksTheDisk(t *testing.T) {
	d := newDropTest(t)
	d.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin + 10*gib, nil }
	l := d.dropLink(nil)
	a := d.mustDrop(l.token, int(4*gib), dropMeta("a.bin"))
	d.age(a)
	wantStatus(t, d.alexUpload(int(9*gib), "mine.bin"), http.StatusCreated) // the disk goes to Alex
	wantError(t, d.tus(http.MethodPatch, a, 0, "x", nil), http.StatusRequestEntityTooLarge, "quota_exceeded")
}

func TestDropRetakeQuotaIsRounded(t *testing.T) {
	const mib = 1 << 20
	d := newDropTest(t)
	d.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin + 100*gib, nil }
	d.exec(`UPDATE users SET quota_bytes = ? WHERE id = ?`, 128*mib+1000, d.alex.ID)
	l := d.dropLink(nil)
	x := d.mustDrop(l.token, 100*mib+5, dropMeta("x.bin"))
	d.age(x)
	d.addFile("f1", d.alexSpace, "d1", "stored.bin", strings.Repeat("y", 28*mib)) // 100 MiB + 1000 of room: shown as 64
	wantError(t, d.tus(http.MethodPatch, x, 0, "x", nil), http.StatusRequestEntityTooLarge, "quota_exceeded")
}

// An upload of a link that is gone is deleted by the cleanup, even one that
// received bytes.
func TestDropCleanupDeletesUploadsOfAGoneLink(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(nil)
	x := d.mustDrop(l.token, 2, dropMeta("x.txt"))
	wantStatus(t, d.tus(http.MethodPatch, x, 0, "a", nil), http.StatusNoContent)
	d.exec(`DELETE FROM share_links WHERE id = ?`, l.Link.ID)
	d.srv.CleanUploadsOnce(t.Context(), 24*time.Hour)
	if n := d.held(x); n != -1 {
		t.Errorf("the upload of a gone link is still there (%d bytes)", n)
	}
}

// A link that reached its limit answers "finished" only for what it took.
func TestDropFinishedAskedOnlyUnderItsLink(t *testing.T) {
	d := newDropTest(t)
	la := d.dropLink(map[string]any{"maxFiles": 1})
	lb := d.dropLink(map[string]any{"maxFiles": 1})
	a := d.mustDrop(la.token, 2, dropMeta("a.txt"))
	wantFinished(t, d.tus(http.MethodPatch, a, 0, "ab", nil), http.StatusNoContent)
	b := d.mustDrop(lb.token, 2, dropMeta("b.txt"))
	wantFinished(t, d.tus(http.MethodPatch, b, 0, "cd", nil), http.StatusNoContent)
	// Both exhausted: A's upload asked through B's token is not answered.
	other := strings.Replace(a, la.token, lb.token, 1)
	wantError(t, d.tus(http.MethodHead, other, 0, "", nil), http.StatusNotFound, "link_unavailable")
}
