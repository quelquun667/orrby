package api

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The reservations of a drop link's uploads (owner's decision, 2026-11-23):
// an upload reserves while it is active (reserve.Holds), a link holds
// at most 10 active uploads and half the free disk, an idle upload takes
// its reservations back before more bytes, the finish checks the quota
// again, and the cleanup deletes what nobody can finish.

// uploadIDOf is the id at the end of an upload's Location.
func uploadIDOf(loc string) string { return loc[strings.LastIndex(loc, "/")+1:] }

// age makes an upload look idle for two hours (its data file's mtime).
func (d *dropTest) age(loc string) {
	d.t.Helper()
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(d.srv.uploadDir, uploadIDOf(loc)), old, old); err != nil {
		d.t.Fatal(err)
	}
}

// alexUpload starts an upload of Alex's own, through /upload.
func (d *dropTest) alexUpload(size int, name string) *httptest.ResponseRecorder {
	d.t.Helper()
	meta := tusMeta("spaceId", strconv.FormatInt(d.alexSpace, 10), "filename", name)
	return d.do(http.MethodPost, uploadBasePath, nil,
		tusOpts(d.alexC, withHeader("Upload-Length", strconv.Itoa(size)), withHeader("Upload-Metadata", meta))...)
}

// held is how many bytes the upload at loc received; -1 once it is gone.
func (d *dropTest) held(loc string) int64 {
	d.t.Helper()
	st, err := os.Stat(filepath.Join(d.srv.uploadDir, uploadIDOf(loc)))
	if errors.Is(err, fs.ErrNotExist) {
		return -1
	}
	if err != nil {
		d.t.Fatal(err)
	}
	return st.Size()
}

func (d *dropTest) usedBytes() int {
	return d.count(`SELECT coalesce(sum(size), 0) FROM nodes WHERE space_id = ? AND is_dir = 0`, d.alexSpace)
}

// An upload of a link left idle an hour, without a byte, reserves no disk
// any more: the owner's own upload passes.
func TestDropIdleUploadReservesNoDisk(t *testing.T) {
	d := newDropTest(t)
	d.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin + 10*gib, nil }
	l := d.dropLink(nil) // no maxFileBytes, Alex has no quota
	loc := d.mustDrop(l.token, int(5*gib), dropMeta("big.bin"))
	d.age(loc)
	wantStatus(t, d.alexUpload(int(9*gib), "mine.bin"), http.StatusCreated)
}

// One link holds at most half the free disk at a time, and the server's
// accounts keep the rest.
func TestDropLinkHoldsHalfTheDisk(t *testing.T) {
	d := newDropTest(t)
	d.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin + 10*gib, nil }
	l := d.dropLink(nil)
	wantError(t, d.dropCreate(l.token, int(10*gib), dropMeta("huge.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	d.mustDrop(l.token, int(5*gib), dropMeta("half.bin"))
	wantError(t, d.dropCreate(l.token, int(gib), dropMeta("more.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	wantStatus(t, d.alexUpload(1<<20, "small.bin"), http.StatusCreated)
}

// At most ten uploads in progress under one link; an idle one leaves its
// place.
func TestDropTenUploadsInProgress(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(nil)
	var first string
	for i := range 10 {
		loc := d.mustDrop(l.token, 1, dropMeta("f"+strconv.Itoa(i)+".txt"))
		if i == 0 {
			first = loc
		}
	}
	rec := d.dropCreate(l.token, 1, dropMeta("eleventh.txt"))
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if rec.Header().Get("Retry-After") == "" {
		t.Errorf("429 without Retry-After: %v", rec.Header())
	}
	d.age(first)
	d.mustDrop(l.token, 1, dropMeta("eleventh.txt"))
}

// An idle upload whose quota room went to another upload is refused before
// it takes a byte: the owner's quota is never passed.
func TestDropIdleUploadQuotaRetaken(t *testing.T) {
	d := newDropTest(t)
	d.srv.uploads.quotaStep = 1 // these count single bytes; the rounding has its own test
	d.exec(`UPDATE users SET quota_bytes = 10 WHERE id = ?`, d.alex.ID)
	l := d.dropLink(nil)
	x := d.mustDrop(l.token, 6, dropMeta("x.txt"))
	d.age(x)
	y := d.mustDrop(l.token, 6, dropMeta("y.txt"))
	wantError(t, d.tus(http.MethodPatch, x, 0, "abcdef", nil), http.StatusRequestEntityTooLarge, "quota_exceeded")
	if n := d.held(x); n != 0 {
		t.Errorf("the refused upload holds %d bytes", n)
	}
	wantFinished(t, d.tus(http.MethodPatch, y, 0, "ghijkl", nil), http.StatusNoContent)
	if n := d.usedBytes(); n > 10 {
		t.Fatalf("used %d, quota 10", n)
	}
}

// Under maxFiles, an idle upload whose place another took is refused
// before it sends anything, not after.
func TestDropIdleUploadPlaceRetaken(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(map[string]any{"maxFiles": 1})
	x := d.mustDrop(l.token, 6, dropMeta("x.txt"))
	d.age(x)
	y := d.mustDrop(l.token, 3, dropMeta("y.txt"))
	wantError(t, d.tus(http.MethodPatch, x, 0, "def", nil), http.StatusNotFound, "link_unavailable")
	if n := d.held(x); n != 0 {
		t.Errorf("the refused upload holds %d bytes", n)
	}
	wantFinished(t, d.tus(http.MethodPatch, y, 0, "abc", nil), http.StatusNoContent)
	if n := d.count(`SELECT count(*) FROM nodes WHERE parent_id = 'd1'`); n != 1 {
		t.Fatalf("%d files, maxFiles 1", n)
	}
}

// An idle upload with room takes its place back: a new upload finds the
// link's only place held.
func TestDropIdleUploadResumes(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(map[string]any{"maxFiles": 1})
	x := d.mustDrop(l.token, 6, dropMeta("x.txt"))
	d.age(x)
	wantStatus(t, d.tus(http.MethodPatch, x, 0, "abc", nil), http.StatusNoContent)
	wantError(t, d.dropCreate(l.token, 1, dropMeta("y.txt")), http.StatusNotFound, "link_unavailable")
	wantFinished(t, d.tus(http.MethodPatch, x, 3, "def", nil), http.StatusNoContent)
}

// The finish of a drop link's upload checks the owner's quota again: a
// file that came by another way took the room meanwhile. (An upload of the
// owner's, idle then resumed, now takes its room back first, and is
// refused there: TestAccountIdleUploadQuotaRetaken.)
func TestDropFinishChecksQuota(t *testing.T) {
	d := newDropTest(t)
	d.srv.uploads.quotaStep = 1 // these count single bytes; the rounding has its own test
	d.exec(`UPDATE users SET quota_bytes = 10 WHERE id = ?`, d.alex.ID)
	l := d.dropLink(nil)
	x := d.mustDrop(l.token, 6, dropMeta("x.txt"))
	d.addFile("f-other", d.alexSpace, "", "other.txt", "abcdef")
	wantError(t, d.tus(http.MethodPatch, x, 0, "ghijkl", nil), http.StatusRequestEntityTooLarge, "quota_exceeded")
	if n := d.usedBytes(); n != 6 {
		t.Fatalf("used %d, quota 10", n)
	}
	if n := d.held(x); n != -1 {
		t.Errorf("the refused upload is still there (%d bytes)", n)
	}
}

// The last file a link takes lands, and the visitor's retry (lost answer
// of the last PATCH, or 503 busy then HEAD) is told it finished.
func TestDropLastFileRetryAnswered(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(map[string]any{"maxFiles": 1})
	loc := d.mustDrop(l.token, 2, dropMeta("a.txt"))
	wantFinished(t, d.tus(http.MethodPatch, loc, 0, "ab", nil), http.StatusNoContent)
	wantFinished(t, d.tus(http.MethodHead, loc, 0, "", nil), http.StatusOK)
	wantFinished(t, d.tus(http.MethodPatch, loc, 2, "", nil), http.StatusNoContent)
	// Another id, or a disabled link, is not answered.
	wantError(t, d.tus(http.MethodHead, "/api/v1/public/"+l.token+"/upload/"+strings.Repeat("0", 32), 0, "", nil),
		http.StatusNotFound, "link_unavailable")
	d.exec(`UPDATE share_links SET disabled_at = 1 WHERE id = ?`, l.Link.ID)
	wantError(t, d.tus(http.MethodHead, loc, 0, "", nil), http.StatusNotFound, "link_unavailable")
}

// Orrby stopped between the node of a link's last file and the upload's
// deletion: the retried last PATCH answers it finished, the link's limit
// reached by this very file.
func TestDropLeftoverOfLastFile(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(map[string]any{"maxFiles": 1})
	loc := d.mustDrop(l.token, 2, dropMeta("a.txt"))
	wantStatus(t, d.tus(http.MethodPatch, loc, 0, "a", nil), http.StatusNoContent)
	id := uploadIDOf(loc)
	d.exec(`INSERT INTO finished_uploads (upload_id, user_id, node_id, size, finished_at) VALUES (?, ?, 'd1', 2, 1)`, id, d.alex.ID)
	d.exec(`INSERT INTO link_received (link_id, upload_id, node_id, size, received_at) VALUES (?, ?, 'd1', 2, 1)`, l.Link.ID, id)
	d.exec(`UPDATE share_links SET files_received = 1 WHERE id = ?`, l.Link.ID)
	wantFinished(t, d.tus(http.MethodPatch, loc, 1, "b", nil), http.StatusNoContent)
	if n := d.held(loc); n != -1 {
		t.Errorf("the finished upload is still there (%d bytes)", n)
	}
}

// The cleanup deletes a link's upload idle an hour without a byte, and
// every upload of a link that no longer works; it keeps the others.
func TestDropCleanupIdleAndDeadLinks(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(nil)
	empty := d.mustDrop(l.token, 2, dropMeta("empty.txt"))
	some := d.mustDrop(l.token, 2, dropMeta("some.txt"))
	wantStatus(t, d.tus(http.MethodPatch, some, 0, "a", nil), http.StatusNoContent)
	fresh := d.mustDrop(l.token, 2, dropMeta("fresh.txt"))
	rec := d.alexUpload(2, "mine.txt")
	wantStatus(t, rec, http.StatusCreated)
	own := rec.Header().Get("Location")
	for _, loc := range []string{empty, some, own} {
		d.age(loc)
	}
	off := d.dropLink(nil)
	dead := d.mustDrop(off.token, 2, dropMeta("dead.txt"))
	d.exec(`UPDATE share_links SET disabled_at = 1 WHERE id = ?`, off.Link.ID)

	d.srv.CleanUploadsOnce(context.Background(), 24*time.Hour)
	for loc, want := range map[string]bool{empty: false, some: true, fresh: true, own: true, dead: false} {
		if kept := d.held(loc) >= 0; kept != want {
			t.Errorf("%s: kept %v, want %v", loc, kept, want)
		}
	}
}

// A failed read of the received files answers 503 busy, not 404 (after
// which the client would send the file again).
func TestDropFinishedReadFailsBusy(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(nil)
	loc := d.mustDrop(l.token, 2, dropMeta("a.txt"))
	wantFinished(t, d.tus(http.MethodPatch, loc, 0, "ab", nil), http.StatusNoContent)
	d.exec(`DROP TABLE link_received`)
	rec := d.tus(http.MethodHead, loc, 0, "", nil)
	wantStatus(t, rec, http.StatusServiceUnavailable)
	if rec.Header().Get("Retry-After") == "" {
		t.Errorf("503 without Retry-After: %v", rec.Header())
	}
}
