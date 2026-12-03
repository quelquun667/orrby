package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// What an idle upload checks when it takes its reservations back (retake),
// and what an active one does not (review of #263).

// mountPatch sends data at off to the upload at loc as the admin of m.
func mountPatch(m *mountEnv, loc string, off int, data string) *httptest.ResponseRecorder {
	return m.do(http.MethodPatch, loc, data, tusOpts(m.adminC,
		withHeader("Content-Type", "application/offset+octet-stream"), withHeader("Upload-Offset", strconv.Itoa(off)))...)
}

// mountIdle makes the upload at loc of m look last written two hours ago.
func mountIdle(t *testing.T, m *mountEnv, loc string) {
	t.Helper()
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(m.srv.uploadDir, uploadIDOf(loc)), old, old); err != nil {
		t.Fatal(err)
	}
}

// An idle upload to a mounted space that received part of its bytes asks
// the mount's disk for its whole size, as its creation did: the finish
// copies the whole file there.
func TestMountRetakeAsksWholeSize(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music")
	m.guarded(id)
	m.srv.uploads.freeSpace = func(dir string) (uint64, error) {
		if dir == fakeMountRoot {
			return uploadDiskMargin + 100, nil
		}
		return 1 << 50, nil
	}
	rec := m.tusCreate(m.adminC, id, "", "a.bin", 60)
	wantStatus(t, rec, http.StatusCreated)
	a := rec.Header().Get("Location")
	wantStatus(t, mountPatch(m, a, 0, strings.Repeat("x", 50)), http.StatusNoContent)
	mountIdle(t, m, a)
	wantStatus(t, m.tusCreate(m.adminC, id, "", "b.bin", 60), http.StatusCreated)
	// The mount has 100 bytes; b holds 60; a needs its 60 there.
	rec = mountPatch(m, a, 50, strings.Repeat("x", 10))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("a retook its place with %d: 60 + 60 bytes promised on a mount of 100", rec.Code)
	}
}

// The space of an idle upload is removed before it comes back: the PATCH
// is 404 (the upload has nowhere to go; its finish would be 404 too after
// every byte), never 500.
func TestRetakeSpaceGone(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music")
	m.guarded(id)
	m.srv.uploads.freeSpace = func(string) (uint64, error) { return 1 << 50, nil }
	rec := m.tusCreate(m.adminC, id, "", "a.bin", 60)
	wantStatus(t, rec, http.StatusCreated)
	a := rec.Header().Get("Location")
	mountIdle(t, m, a)
	m.exec(`DELETE FROM spaces WHERE id = ? AND type = 'mounted'`, id)
	wantError(t, mountPatch(m, a, 0, "abc"), http.StatusNotFound, "not_found")
}

// The PATCH of an active account upload reads no free room (no statfs),
// so a statfs that fails does not refuse it.
func TestActivePatchNoExtraWork(t *testing.T) {
	u := newUploadEnv(t)
	loc := u.mustCreate(u.alexC, 6, u.alexMeta("a.txt"))
	var calls atomic.Int64
	u.srv.uploads.freeSpace = func(string) (uint64, error) {
		calls.Add(1)
		return 0, errors.New("statfs failed")
	}
	wantStatus(t, u.patch(u.alexC, loc, 0, "abc"), http.StatusNoContent)
	if n := calls.Load(); n != 0 {
		t.Errorf("active PATCH called freeSpace %d times, want 0", n)
	}
}

// An idle upload whose disk's free room cannot be read is told to try
// again (503 busy, Retry-After), not 500; it keeps its bytes.
func TestIdleRetakeStatfsErrorIsBusy(t *testing.T) {
	u := newUploadEnv(t)
	loc := u.mustCreate(u.alexC, 6, u.alexMeta("a.txt"))
	wantStatus(t, u.patch(u.alexC, loc, 0, "ab"), http.StatusNoContent)
	u.idle(loc)
	u.srv.uploads.freeSpace = func(string) (uint64, error) { return 0, errors.New("statfs failed") }
	rec := u.patch(u.alexC, loc, 2, "cd")
	wantError(t, rec, http.StatusServiceUnavailable, "busy")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	if n := heldIn(t, u.srv.uploadDir, loc); n != 2 {
		t.Errorf("the upload holds %d bytes, want 2", n)
	}
}

// putCountingStorage counts the files written with Put, and cannot adopt
// a file: every finish sends its file, as to S3.
type putCountingStorage struct {
	storage.Storage
	puts atomic.Int64
}

func (c *putCountingStorage) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	c.puts.Add(1)
	return c.Storage.Put(ctx, key, r)
}

// A finish whose file no longer fits in the quota is refused before the
// file moves to the storage: nothing is written there, and the upload is
// gone.
func TestFinishQuotaRefusedBeforeStorage(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`UPDATE users SET quota_bytes = 10 WHERE id = ?`, u.alex.ID)
	x := u.mustCreate(u.alexC, 6, u.alexMeta("x.txt"))
	u.addFile("f-other", u.alexSpace, "", "other.txt", "abcdef")
	st := &putCountingStorage{Storage: u.srv.storage}
	u.srv.storage = st
	wantError(t, u.patch(u.alexC, x, 0, "ghijkl"), http.StatusRequestEntityTooLarge, "quota_exceeded")
	if n := st.puts.Load(); n != 0 {
		t.Errorf("%d files written to the storage, want 0", n)
	}
	if n := heldIn(t, u.srv.uploadDir, x); n != -1 {
		t.Errorf("the upload is still there (%d bytes)", n)
	}
	// The refusal at the finish counts in upload.refused too (#277). The
	// space is personal: the line keeps the extension, never the name
	// (owner's decision, 2026-11-25).
	if n := u.count(`SELECT count(*) FROM audit_log WHERE action = 'upload.refused'
		AND space_id = ? AND json_extract(details, '$.kind') = '.txt'
		AND json_extract(details, '$.name') IS NULL`, u.alexSpace); n != 1 {
		t.Errorf("refused uploads logged = %d, want 1", n)
	}
}
