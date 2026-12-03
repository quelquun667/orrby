package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
)

// headerNames is the sorted names of a response's headers.
func headerNames(rec *httptest.ResponseRecorder) []string {
	var names []string
	for k := range rec.Header() {
		names = append(names, k)
	}
	slices.Sort(names)
	return names
}

// A HEAD of an upload in progress does not give the keys the server stored
// (the folder's, the space's, the creator's and the link's ids).
func TestDropHeadHidesServerMetadata(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(nil)
	loc := d.mustDrop(l.token, 4, dropMeta("a.txt", "uploaderName", "Alex"))
	wantStatus(t, d.tus(http.MethodPatch, loc, 0, "ab", nil), http.StatusNoContent)
	rec := d.tus(http.MethodHead, loc, 0, "", nil)
	wantStatus(t, rec, http.StatusOK)
	if md := rec.Header().Get("Upload-Metadata"); md != "" {
		t.Errorf("HEAD gives Upload-Metadata to the visitor: %s", md)
	}
	// An account's own HEAD still has it (the whitelist is the link's).
	own := newUploadEnv(t)
	created := own.create(own.alexC, 4, own.alexMeta("mine.txt"))
	wantStatus(t, created, http.StatusCreated)
	head := own.do(http.MethodHead, created.Header().Get("Location"), nil, tusOpts(own.alexC)...)
	if head.Header().Get("Upload-Metadata") == "" {
		t.Errorf("an account's HEAD lost Upload-Metadata: %v", headerNames(head))
	}
}

// The complete list of the headers a visitor gets, for the answers of a
// creation, a HEAD, a PATCH that does not end and the final PATCH.
func TestDropAnswerHeaders(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(nil)
	security := []string{"Content-Security-Policy", "Referrer-Policy", "X-Content-Type-Options", "X-Dns-Prefetch-Control",
		"X-Frame-Options", "X-Robots-Tag"}
	want := func(extra ...string) []string {
		all := append(slices.Clone(security), extra...)
		slices.Sort(all)
		return all
	}
	check := func(name string, rec *httptest.ResponseRecorder, extra ...string) {
		t.Helper()
		if got := headerNames(rec); !slices.Equal(got, want(extra...)) {
			t.Errorf("%s: headers\n got %v\nwant %v", name, got, want(extra...))
		}
	}
	created := d.dropCreate(l.token, 4, dropMeta("a.txt"))
	wantStatus(t, created, http.StatusCreated)
	check("POST", created, "Cache-Control", "Location", "Tus-Resumable")
	loc := created.Header().Get("Location")
	check("HEAD", d.tus(http.MethodHead, loc, 0, "", nil), "Cache-Control", "Content-Length", "Tus-Resumable", "Upload-Length", "Upload-Offset")
	check("PATCH", d.tus(http.MethodPatch, loc, 0, "ab", nil), "Cache-Control", "Tus-Resumable", "Upload-Offset")
	final := d.tus(http.MethodPatch, loc, 2, "cd", nil)
	wantFinished(t, final, http.StatusNoContent)
	check("final PATCH", final, "Cache-Control", "Orrby-Upload-Complete", "Tus-Resumable", "Upload-Offset")
	check("HEAD after the end", d.tus(http.MethodHead, loc, 0, "", nil),
		"Cache-Control", "Orrby-Upload-Complete", "Tus-Resumable", "Upload-Length", "Upload-Offset")
}

// A visitor cannot tell the quota's room from one byte to the next: the
// room is rounded down to 64 MiB for a link (sharing.ShownQuotaRoom), not
// for a signed-in person.
func TestDropQuotaRoomIsRounded(t *testing.T) {
	const mib = 1 << 20
	d := newDropTest(t)
	d.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin + 100*gib, nil }
	// 663 bytes of room over 192 MiB (200 MiB + 663 of quota, 337 stored).
	d.exec(`UPDATE users SET quota_bytes = ? WHERE id = ?`, 200*mib+1000, d.alex.ID)
	d.addFile("f1", d.alexSpace, "d1", "stored.txt", strings.Repeat("x", 337))
	l := d.dropLink(nil)
	probe := func(when string) {
		t.Helper()
		rec := d.dropCreate(l.token, 192*mib, dropMeta("fits.bin"))
		wantStatus(t, rec, http.StatusCreated) // a multiple of 64 MiB that fits
		wantStatus(t, d.tus(http.MethodDelete, rec.Header().Get("Location"), 0, "", nil), http.StatusNoContent)
		wantError(t, d.dropCreate(l.token, 192*mib+1, dropMeta("over.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
		wantError(t, d.dropCreate(l.token, 192*mib+600, dropMeta("over.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
		_ = when
	}
	probe("663 bytes of room")
	d.addFile("f2", d.alexSpace, "d1", "other.txt", "12345") // 658 bytes of room now
	probe("658 bytes of room")
	// The same quota for the owner's own upload: exact to the byte.
	wantStatus(t, d.alexUpload(200*mib+653, "mine.bin"), http.StatusCreated)
	wantError(t, d.alexUpload(200*mib+659, "mine2.bin"), http.StatusRequestEntityTooLarge, "quota_exceeded")
	// Under one step of room, a link takes nothing.
	d.exec(`UPDATE users SET quota_bytes = ? WHERE id = ?`, 63*mib, d.alex.ID)
	wantError(t, d.dropCreate(l.token, 1, dropMeta("tiny.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
}

// Only a malformed creation (422, 400) gives its try back to the limiters:
// one that is refused for room (413) keeps it.
func TestDropMalformedCreationsAreNotCounted(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(nil)
	for range dropMaxPerLink + 5 {
		wantStatus(t, d.dropCreate(l.token, 1, dropMeta("")), http.StatusUnprocessableEntity)
		// No length at all: 400.
		wantStatus(t, d.pub(http.MethodPost, l.token, "/upload", nil,
			tusOpts(nil, withHeader("Upload-Defer-Length", "1"), withHeader("Upload-Metadata", dropMeta("a.txt")))...), http.StatusBadRequest)
	}
	// 130 refused tries are over the address's 120 an hour too: not counted.
	wantStatus(t, d.dropCreate(l.token, 1, dropMeta("a.txt")), http.StatusCreated)

	// A 413 keeps its try in what one address may do on the link
	// (dropMaxPerNetLink; the link's own limit counts only the accepted
	// creations, see TestDropLinkNotClosedByOneAddress).
	big := d.dropLink(map[string]any{"maxFileBytes": 1})
	for range dropMaxPerNetLink {
		wantError(t, d.dropCreate(big.token, 2, dropMeta("a.txt")), http.StatusRequestEntityTooLarge, "too_large")
	}
	wantError(t, d.dropCreate(big.token, 1, dropMeta("a.txt")), http.StatusTooManyRequests, "rate_limited")
}

// mountedDrop is a drop link on a folder of a mounted space, which the
// fake manager can put off line.
type mountedDrop struct {
	*mountEnv
	spaceID int64
	token   string
}

func newMountedDrop(t *testing.T) *mountedDrop {
	t.Helper()
	m := newMountEnv(t, withVault(t))
	if err := os.MkdirAll(filepath.Join(m.mounts, "drops", "inbox"), 0o750); err != nil {
		t.Fatal(err)
	}
	id := m.mount("drops", map[string]any{"userId": m.alexID, "level": "write"})
	m.guarded(id)
	folder := m.index(id, "", "inbox", true)
	rec := m.do(http.MethodPost, "/api/v1/links", map[string]any{"kind": "drop", "nodeId": folder}, withCookie(m.alexC))
	wantStatus(t, rec, http.StatusCreated)
	c := decodeAs[createdLink](t, rec)
	return &mountedDrop{m, id, c.URL[strings.LastIndex(c.URL, "/s/")+3:]}
}

func (m *mountedDrop) create(size int, name string) *httptest.ResponseRecorder {
	return m.do(http.MethodPost, "/api/v1/public/"+m.token+"/upload", nil,
		tusOpts(nil, withHeader("Upload-Length", strconv.Itoa(size)), withHeader("Upload-Metadata", dropMeta(name)))...)
}

// A name the mounted space refuses reads as any invalid name; an off-line
// space reads as a link that does not work.
func TestDropMountedRefusalsTellNothing(t *testing.T) {
	m := newMountedDrop(t)
	invalid := wantError(t, m.create(1, "a/b.txt"), http.StatusUnprocessableEntity, "validation")
	for _, name := range []string{".hidden", ".env", ".orrby-tmp", ".orrby-x.txt"} {
		got := wantError(t, m.create(1, name), http.StatusUnprocessableEntity, "validation")
		if got.Message != invalid.Message || got.Fields["name"] != auth.FieldInvalid {
			t.Errorf("%q: %+v, want the message %q and name %q", name, got, invalid.Message, auth.FieldInvalid)
		}
	}
	m.fm.mu.Lock()
	m.fm.offline[m.spaceID] = true
	m.fm.mu.Unlock()
	wantError(t, m.create(1, "a.txt"), http.StatusNotFound, "link_unavailable")
	// The account keeps its own words.
	wantError(t, m.tusCreate(m.alexC, m.spaceID, "", "a.txt", 3), http.StatusServiceUnavailable, "space_offline")
}

func TestDropFolderError(t *testing.T) {
	other := errors.New("disk exploded")
	for _, c := range []struct{ in, want error }{
		{errNodeNotFound, errLinkUnavailable}, {errForbidden, errLinkUnavailable}, {errUploadForbidden, errLinkUnavailable},
		{errSpaceOffline, errLinkUnavailable}, {errMountNotFound, errLinkUnavailable},
		{errMountNameInvalid, errDropName},
		{&apiError{status: 422, code: "validation", fields: map[string]string{"name": fieldHidden}}, errDropName},
		{errDiskFull, errQuotaExceeded},
		{errQuotaExceeded, errQuotaExceeded}, {other, other}, {fmt.Errorf("wrapped: %w", errSpaceOffline), errLinkUnavailable},
	} {
		if got := dropFolderError(c.in); !errors.Is(got, c.want) {
			t.Errorf("dropFolderError(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

// An upload that sat idle into a mounted space, continued after another
// took the room of that space's disk, is refused: the disk of the space is
// checked again (the data disk is roomy).
func TestDropResumeChecksTheMountedDisk(t *testing.T) {
	m := newMountedDrop(t)
	m.srv.uploads.freeSpace = func(dir string) (uint64, error) {
		if dir == fakeMountRoot {
			return uploadDiskMargin + 10*gib, nil
		}
		return 1 << 50, nil
	}
	first := m.create(int(5*gib), "a.bin")
	wantStatus(t, first, http.StatusCreated)
	loc := first.Header().Get("Location")
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(m.srv.uploadDir, uploadIDOf(loc)), old, old); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, m.create(int(9*gib), "b.bin"), http.StatusCreated) // takes the room the idle one gave back
	rec := m.do(http.MethodPatch, loc, "x", tusOpts(nil, withHeader("Content-Type", "application/offset+octet-stream"),
		withHeader("Upload-Offset", "0"))...)
	wantError(t, rec, http.StatusRequestEntityTooLarge, "quota_exceeded")
}

// A failed read of the finished uploads is "busy, ask again", not "no such
// upload", which would make the client send its file again.
func TestAnswerFinishedReadErrorIsBusy(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(nil)
	loc := d.mustDrop(l.token, 2, dropMeta("a.txt"))
	wantFinished(t, d.tus(http.MethodPatch, loc, 0, "ab", nil), http.StatusNoContent)
	d.exec(`ALTER TABLE finished_uploads RENAME TO finished_uploads_gone`)
	for _, method := range []string{http.MethodHead, http.MethodPatch} {
		rec := d.tus(method, loc, 2, "", nil)
		wantError(t, rec, http.StatusServiceUnavailable, "busy")
		if rec.Header().Get("Retry-After") == "" {
			t.Errorf("%s: no Retry-After", method)
		}
	}
}

// A file named with a backslash is an entry whose name has none (an
// extractor of Windows takes it for a separator).
func TestZipBackslashName(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	f.addFile("x", f.alexSpace, "docs", `..\..\x.txt`, "x")
	got := readZip(t, f.zipFetch(f.alexC, "docs"))
	if zipNames(got) != "Docs/,Docs/.._.._x.txt" || got["Docs/.._.._x.txt"] != "x" {
		t.Errorf("zip = %v", got)
	}
}
