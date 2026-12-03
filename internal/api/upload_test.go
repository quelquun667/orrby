package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	tusd "github.com/tus/tusd/v2/pkg/handler"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

type uploadEnv struct {
	*filesEnv
	adminC, alexC *http.Cookie
	blobDir       string
}

func newUploadEnv(t *testing.T) *uploadEnv {
	t.Helper()
	f := newFilesEnv(t)
	u := &uploadEnv{filesEnv: f, blobDir: t.TempDir()}
	blobs, err := storage.NewLocal(u.blobDir)
	if err != nil {
		t.Fatal(err)
	}
	f.srv.storage = blobs
	u.adminC = sessionCookieOf(t, f.login("admin", adminPassword, false))
	u.alexC = sessionCookieOf(t, f.login("alex", userPassword, false))
	return u
}

// tusMeta encodes Upload-Metadata from key, value pairs.
func tusMeta(kv ...string) string {
	parts := make([]string, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		parts = append(parts, kv[i]+" "+base64.StdEncoding.EncodeToString([]byte(kv[i+1])))
	}
	return strings.Join(parts, ",")
}

func (u *uploadEnv) alexMeta(name string, extra ...string) string {
	return tusMeta(append([]string{"spaceId", strconv.FormatInt(u.alexSpace, 10), "filename", name}, extra...)...)
}

func tusOpts(c *http.Cookie, opts ...reqOpt) []reqOpt {
	all := []reqOpt{withHeader("Tus-Resumable", "1.0.0")}
	if c != nil {
		all = append(all, withCookie(c))
	}
	return append(all, opts...)
}

func (u *uploadEnv) create(c *http.Cookie, size int, meta string, opts ...reqOpt) *httptest.ResponseRecorder {
	u.t.Helper()
	opts = append([]reqOpt{withHeader("Upload-Length", strconv.Itoa(size)), withHeader("Upload-Metadata", meta)}, opts...)
	return u.do(http.MethodPost, uploadBasePath, nil, tusOpts(c, opts...)...)
}

// mustCreate creates an upload and returns its path.
func (u *uploadEnv) mustCreate(c *http.Cookie, size int, meta string) string {
	u.t.Helper()
	rec := u.create(c, size, meta)
	wantStatus(u.t, rec, http.StatusCreated)
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, uploadBasePath) {
		u.t.Fatalf("Location = %q, want a path under %s", loc, uploadBasePath)
	}
	return loc
}

func (u *uploadEnv) patch(c *http.Cookie, loc string, offset int, data string, opts ...reqOpt) *httptest.ResponseRecorder {
	u.t.Helper()
	opts = append([]reqOpt{
		withHeader("Content-Type", "application/offset+octet-stream"),
		withHeader("Upload-Offset", strconv.Itoa(offset)),
	}, opts...)
	return u.do(http.MethodPatch, loc, data, tusOpts(c, opts...)...)
}

func (u *uploadEnv) head(c *http.Cookie, loc string) *httptest.ResponseRecorder {
	u.t.Helper()
	return u.do(http.MethodHead, loc, nil, tusOpts(c)...)
}

// files lists the regular files under dir.
func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			out = append(out, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// wantNode checks the node an upload created and its stored content.
func (u *uploadEnv) wantNode(id, name, content, mime string) {
	u.t.Helper()
	n, err := u.srv.q.GetNode(u.t.Context(), id)
	if err != nil {
		u.t.Fatalf("GetNode(%q) error = %v", id, err)
	}
	if n.Name != name || n.Size != int64(len(content)) || n.Mime != mime || n.IsDir || !n.ObjectKey.Valid {
		u.t.Fatalf("node = %+v, want file %q of %d bytes, mime %q", n, name, len(content), mime)
	}
	obj, err := u.srv.storage.Open(u.t.Context(), n.ObjectKey.String)
	if err != nil {
		u.t.Fatal(err)
	}
	defer obj.Close() //nolint:errcheck // test
	got, err := io.ReadAll(obj)
	if err != nil || string(got) != content {
		u.t.Fatalf("stored content = %q (%v), want %q", got, err, content)
	}
	if left := filesIn(u.t, u.srv.uploadDir); len(left) != 0 {
		u.t.Fatalf("upload folder still holds %v", left)
	}
}

func TestUploadWhole(t *testing.T) {
	u := newUploadEnv(t)
	loc := u.mustCreate(u.alexC, 11, u.alexMeta("notes.txt", "filetype", "text/plain; charset=utf-8"))
	rec := u.patch(u.alexC, loc, 0, "hello world")
	wantStatus(t, rec, http.StatusNoContent)
	if off := rec.Header().Get("Upload-Offset"); off != "11" {
		t.Errorf("Upload-Offset = %q, want 11", off)
	}
	u.wantNode(rec.Header().Get(headerNodeID), "notes.txt", "hello world", "text/plain")
	// A finished upload answers like its finish (it was 404 before
	// finished_uploads).
	wantStatus(t, u.head(u.alexC, loc), http.StatusOK)
}

func TestUploadEmptyFileFinishesAtCreation(t *testing.T) {
	u := newUploadEnv(t)
	rec := u.create(u.alexC, 0, u.alexMeta("empty", "filetype", "not a type"))
	wantStatus(t, rec, http.StatusCreated)
	u.wantNode(rec.Header().Get(headerNodeID), "empty", "", "application/octet-stream")
}

func TestUploadResume(t *testing.T) {
	u := newUploadEnv(t)
	loc := u.mustCreate(u.alexC, 10, u.alexMeta("digits.bin"))
	rec := u.patch(u.alexC, loc, 0, "0123")
	wantStatus(t, rec, http.StatusNoContent)
	if id := rec.Header().Get(headerNodeID); id != "" {
		t.Fatalf("unfinished upload answered %s %q", headerNodeID, id)
	}
	rec = u.head(u.alexC, loc)
	wantStatus(t, rec, http.StatusOK)
	if off := rec.Header().Get("Upload-Offset"); off != "4" {
		t.Fatalf("HEAD Upload-Offset = %q, want 4", off)
	}
	rec = u.patch(u.alexC, loc, 4, "456789")
	wantStatus(t, rec, http.StatusNoContent)
	u.wantNode(rec.Header().Get(headerNodeID), "digits.bin", "0123456789", "text/plain")
}

func TestUploadOnlyOwner(t *testing.T) {
	u := newUploadEnv(t)
	// The client cannot claim someone else's upload through the metadata.
	loc := u.mustCreate(u.alexC, 4, u.alexMeta("a.txt", metaOwner, strconv.FormatInt(u.admin.ID, 10)))
	wantStatus(t, u.head(u.adminC, loc), http.StatusNotFound)
	wantError(t, u.patch(u.adminC, loc, 0, "abcd"), http.StatusNotFound, "not_found")
	wantError(t, u.do(http.MethodDelete, loc, nil, tusOpts(u.adminC)...), http.StatusNotFound, "not_found")
	// Nothing changed: the owner carries on, then cancels.
	rec := u.head(u.alexC, loc)
	wantStatus(t, rec, http.StatusOK)
	if off := rec.Header().Get("Upload-Offset"); off != "0" {
		t.Fatalf("Upload-Offset = %q after the other user's PATCH, want 0", off)
	}
	wantStatus(t, u.do(http.MethodDelete, loc, nil, tusOpts(u.alexC)...), http.StatusNoContent)
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Fatalf("upload folder still holds %v", left)
	}
}

func TestUploadNeedsSession(t *testing.T) {
	u := newUploadEnv(t)
	wantError(t, u.create(nil, 4, u.alexMeta("a.txt")), http.StatusUnauthorized, "unauthenticated")
	loc := u.mustCreate(u.alexC, 4, u.alexMeta("a.txt"))
	wantError(t, u.patch(nil, loc, 0, "abcd"), http.StatusUnauthorized, "unauthenticated")
	wantStatus(t, u.head(nil, loc), http.StatusUnauthorized)
}

func TestUploadCreateRefusals(t *testing.T) {
	u := newUploadEnv(t)
	u.addNode("adminDocs", u.adminSpace, "", "Docs", true)
	u.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (100, NULL, 'user', ?, 'write')`, u.alex.ID)
	alexSpace := strconv.FormatInt(u.alexSpace, 10)
	adminSpace := strconv.FormatInt(u.adminSpace, 10)

	rec := u.do(http.MethodPost, uploadBasePath, nil, tusOpts(u.alexC, withHeader("Upload-Metadata", u.alexMeta("a.txt")))...)
	wantError(t, rec, http.StatusBadRequest, "bad_request") // no Upload-Length

	d := wantError(t, u.create(u.alexC, 4, u.alexMeta("a/b.txt")), http.StatusUnprocessableEntity, "validation")
	if d.Fields["name"] != auth.FieldInvalid {
		t.Errorf("fields = %v, want name: invalid", d.Fields)
	}
	d = wantError(t, u.create(u.alexC, 4, tusMeta("spaceId", alexSpace)), http.StatusUnprocessableEntity, "validation")
	if d.Fields["name"] != auth.FieldRequired {
		t.Errorf("fields = %v, want name: required", d.Fields)
	}
	wantError(t, u.create(u.alexC, 4, tusMeta("spaceId", adminSpace, "filename", "a.txt")), http.StatusNotFound, "not_found")
	wantError(t, u.create(u.alexC, 4, tusMeta("spaceId", adminSpace, "parentId", "adminDocs", "filename", "a.txt")), http.StatusNotFound, "not_found")
	wantError(t, u.create(u.alexC, 4, tusMeta("spaceId", alexSpace, "parentId", "nope", "filename", "a.txt")), http.StatusNotFound, "not_found")
	wantError(t, u.create(u.alexC, 4, tusMeta("spaceId", "100", "filename", "a.txt")), http.StatusForbidden, "forbidden")
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Fatalf("refused creations left %v", left)
	}
}

func TestUploadQuota(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`UPDATE users SET quota_bytes = 100 WHERE id = ?`, u.alex.ID)
	u.addNode("old", u.alexSpace, "", "old.bin", false)
	u.exec(`UPDATE nodes SET size = 20, deleted_at = 1 WHERE id = 'old'`) // trash counts
	u.mustCreate(u.alexC, 50, u.alexMeta("a.bin"))
	d := wantError(t, u.create(u.alexC, 31, u.alexMeta("b.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	if d.Message == "" {
		t.Error("quota error without a message")
	}
	u.mustCreate(u.alexC, 30, u.alexMeta("c.bin")) // 20 + 50 + 30 = 100
	// The admin, uploading into their own space, is not limited by Alex's quota.
	u.mustCreate(u.adminC, 1000, tusMeta("spaceId", strconv.FormatInt(u.adminSpace, 10), "filename", "big.bin"))
}

func TestUploadUsedNameIsRenamed(t *testing.T) {
	u := newUploadEnv(t)
	u.addNode("cv", u.alexSpace, "", "cv.pdf", false)
	loc := u.mustCreate(u.alexC, 3, u.alexMeta("cv.pdf", "filetype", "application/pdf"))
	rec := u.patch(u.alexC, loc, 0, "pdf")
	wantStatus(t, rec, http.StatusNoContent)
	u.wantNode(rec.Header().Get(headerNodeID), "cv (2).pdf", "pdf", "text/plain") // declared a PDF, but the content is text
}

func TestUploadFolderTrashedMeanwhile(t *testing.T) {
	u := newUploadEnv(t)
	u.addNode("docs", u.alexSpace, "", "Docs", true)
	loc := u.mustCreate(u.alexC, 6, tusMeta("spaceId", strconv.FormatInt(u.alexSpace, 10), "parentId", "docs", "filename", "a.txt"))
	wantStatus(t, u.patch(u.alexC, loc, 0, "abc"), http.StatusNoContent)
	u.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'docs'`)
	rec := u.patch(u.alexC, loc, 3, "def")
	wantError(t, rec, http.StatusNotFound, "not_found")
	if rec.Header().Get(headerNodeID) != "" {
		t.Error("refused upload answered a node id")
	}
	if n := u.count(`SELECT count(*) FROM nodes WHERE NOT is_dir`); n != 0 {
		t.Errorf("%d file nodes, want 0", n)
	}
	if left := filesIn(t, u.blobDir); len(left) != 0 {
		t.Errorf("storage holds %v", left)
	}
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Errorf("upload folder holds %v", left)
	}
}

// setUploadTimes sets the modification time of an upload's .info file
// (written at creation) and of its data file (written by every PATCH).
func (u *uploadEnv) setUploadTimes(loc string, created, lastWrite time.Time) {
	u.t.Helper()
	base := filepath.Join(u.srv.uploadDir, strings.TrimPrefix(loc, uploadBasePath))
	for p, at := range map[string]time.Time{base + ".info": created, base: lastWrite} {
		if err := os.Chtimes(p, at, at); err != nil {
			u.t.Fatal(err)
		}
	}
}

// TestCleanUploads: an upload expires 24 hours after it last received data,
// not after its creation (rule changed on purpose: a big upload on a slow
// line used to be deleted while still sending).
func TestCleanUploads(t *testing.T) {
	u := newUploadEnv(t)
	oldLoc := u.mustCreate(u.alexC, 4, u.alexMeta("old.txt"))
	newLoc := u.mustCreate(u.alexC, 4, u.alexMeta("new.txt"))
	slowLoc := u.mustCreate(u.alexC, 4, u.alexMeta("slow.txt"))
	u.setUploadTimes(oldLoc, u.clock.Add(-25*time.Hour), u.clock.Add(-25*time.Hour))
	u.setUploadTimes(slowLoc, u.clock.Add(-30*time.Hour), u.clock.Add(-time.Minute))
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // one pass
	u.srv.CleanUploads(ctx, time.Hour, 24*time.Hour)
	wantStatus(t, u.head(u.alexC, oldLoc), http.StatusNotFound)
	wantStatus(t, u.head(u.alexC, newLoc), http.StatusOK)
	wantStatus(t, u.head(u.alexC, slowLoc), http.StatusOK)
	if left := filesIn(t, u.srv.uploadDir); len(left) != 4 {
		t.Errorf("upload folder holds %v, want the 2 files of the new and slow uploads", left)
	}
}

func TestUploadCrossOriginRefused(t *testing.T) {
	u := newUploadEnv(t)
	evil := withHeader("Origin", "http://evil.example")
	wantError(t, u.create(u.alexC, 4, u.alexMeta("a.txt"), evil), http.StatusForbidden, "forbidden")
	loc := u.mustCreate(u.alexC, 4, u.alexMeta("a.txt"))
	wantError(t, u.patch(u.alexC, loc, 0, "abcd", evil), http.StatusForbidden, "forbidden")
	wantError(t, u.do(http.MethodDelete, loc, nil, tusOpts(u.alexC, evil)...), http.StatusForbidden, "forbidden")
	// A PATCH smuggled in a POST is checked too.
	rec := u.do(http.MethodPost, loc, "abcd", tusOpts(u.alexC, evil, withHeader("X-HTTP-Method-Override", "PATCH"),
		withHeader("Content-Type", "application/offset+octet-stream"), withHeader("Upload-Offset", "0"))...)
	wantError(t, rec, http.StatusForbidden, "forbidden")
	wantStatus(t, u.head(u.alexC, loc), http.StatusOK)
	if off := u.head(u.alexC, loc).Header().Get("Upload-Offset"); off != "0" {
		t.Fatalf("Upload-Offset = %q, want 0", off)
	}
}

func TestQuotaAllows(t *testing.T) {
	q := int64(100)
	for _, tc := range []struct {
		quota               *int64
		used, pending, size int64
		want                bool
	}{
		{nil, 1 << 40, 1 << 40, 1 << 40, true},
		{&q, 0, 0, 100, true},
		{&q, 20, 30, 50, true},
		{&q, 20, 30, 51, false},
		{&q, 0, 60, 41, false},
		{&q, 101, 0, 0, false},
		{&q, 0, 0, 1 << 62, false},
	} {
		if got := quotaAllows(tc.quota, tc.used, tc.pending, tc.size); got != tc.want {
			t.Errorf("quotaAllows(%v, %d, %d, %d) = %v, want %v", tc.quota, tc.used, tc.pending, tc.size, got, tc.want)
		}
	}
}

func TestOwnsUploadAndServerMeta(t *testing.T) {
	meta := uploadMetaFor(tusd.MetaData{"filename": "a", metaOwner: "1", metaQuotaUser: "1"}, 7, 0)
	if meta["filename"] != "a" || meta[metaOwner] != "7" {
		t.Errorf("meta = %v", meta)
	}
	if _, ok := meta[metaQuotaUser]; ok {
		t.Errorf("client's %s kept: %v", metaQuotaUser, meta)
	}
	if !ownsUpload(meta, 7) || ownsUpload(meta, 1) || ownsUpload(tusd.MetaData{}, 0) {
		t.Error("ownsUpload gives the wrong owner")
	}
	if m := uploadMetaFor(nil, 3, 9); m[metaQuotaUser] != "9" || m[metaOwner] != "3" {
		t.Errorf("meta = %v", m)
	}
}

func TestPlausibleMime(t *testing.T) {
	for in, want := range map[string]string{
		"image/PNG":                 "image/png",
		"text/plain; charset=utf-8": "text/plain",
		"":                          "",
		"png":                       "",
		"a/b/c":                     "",
		"/x":                        "",
		"text/":                     "",
		"text/plain; =":             "",
	} {
		if got := plausibleMime(in); got != want {
			t.Errorf("plausibleMime(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUploadAllowed(t *testing.T) {
	managed := store.Space{Type: "managed"}
	for _, tc := range []struct {
		name  string
		space store.Space
		level access.Level
		want  bool
	}{
		{"drop", managed, access.Drop, true},
		{"write", managed, access.Write, true},
		{"none", managed, access.None, false},
		{"read only: reading is not changing", managed, access.Read, false},
		{"read-only space", store.Space{Type: "mounted", ReadOnly: true}, access.Read, false},
		{"writable mounted space", store.Space{Type: "mounted"}, access.Full, true}, // phase 3bis (was the stub's 501)
	} {
		if got := uploadAllowed(folderAccess{Space: tc.space, Level: tc.level}) == nil; got != tc.want {
			t.Errorf("%s: allowed = %v, want %v", tc.name, got, tc.want)
		}
	}
	// Like creating a folder: allowed in a writable mounted space (phase
	// 3bis; the contract's stub answered 501), 403 in a read-only one or
	// below Upload.
	if e := uploadAllowed(folderAccess{Space: store.Space{Type: "mounted"}, Level: access.Full}); e != nil {
		t.Errorf("writable mounted space: %v, want allowed", e)
	}
	if e := uploadAllowed(folderAccess{Space: store.Space{Type: "mounted"}, Level: access.Read}); e == nil || e.status != http.StatusForbidden {
		t.Errorf("mounted space, read level: %v, want 403", e)
	}
}

func TestUploadIntoWritableMountedSpace(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`UPDATE spaces SET read_only = 0 WHERE id = 100`)
	u.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (100, NULL, 'user', ?, 'write')`, u.alex.ID)
	// Phase 3bis: allowed, but no mounts manager holds this space open
	// (the contract's stub answered 501).
	wantError(t, u.create(u.alexC, 4, tusMeta("spaceId", "100", "filename", "a.txt")), http.StatusServiceUnavailable, "space_offline")
}

// TestUploadOutlivesServerTimeouts sends a PATCH slower than the server's
// read and write timeouts: the upload routes extend them.
func TestUploadOutlivesServerTimeouts(t *testing.T) {
	u := newUploadEnv(t)
	loc := u.mustCreate(u.alexC, 6, u.alexMeta("slow.txt"))
	ts := httptest.NewUnstartedServer(u.h)
	ts.Config.ReadTimeout = 300 * time.Millisecond
	ts.Config.WriteTimeout = 300 * time.Millisecond
	ts.Start()
	defer ts.Close()

	pr, pw := io.Pipe()
	go func() {
		for _, b := range []string{"ab", "cd", "ef"} {
			time.Sleep(250 * time.Millisecond)
			_, _ = pw.Write([]byte(b))
		}
		_ = pw.Close()
	}()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, ts.URL+loc, pr)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = 6
	req.Header.Set("Origin", ts.URL)
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("Content-Type", "application/offset+octet-stream")
	req.Header.Set("Upload-Offset", "0")
	req.AddCookie(u.alexC)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("slow PATCH: %v", err)
	}
	defer resp.Body.Close() //nolint:errcheck // test
	if resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("slow PATCH status = %d %s", resp.StatusCode, body)
	}
	u.wantNode(resp.Header.Get(headerNodeID), "slow.txt", "abcdef", "text/plain")
}

// flakyStorage fails its next fails Puts, like a disk hiccup.
type flakyStorage struct {
	storage.Storage
	fails int
}

func (f *flakyStorage) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	if f.fails > 0 {
		f.fails--
		return 0, errors.New("disk hiccup")
	}
	return f.Storage.Put(ctx, key, r)
}

// TestUploadFinishFailureKeepsTheTransfer: a finish that fails for a reason
// that may pass keeps the complete upload, and the client's next request
// (HEAD, as tus-js-client sends when it resumes, or the retried last PATCH)
// finishes it and answers the node id.
func TestUploadFinishFailureKeepsTheTransfer(t *testing.T) {
	for _, retry := range []string{http.MethodHead, http.MethodPatch} {
		t.Run(retry, func(t *testing.T) {
			u := newUploadEnv(t)
			u.srv.storage = &flakyStorage{Storage: u.srv.storage, fails: 1}
			loc := u.mustCreate(u.alexC, 5, u.alexMeta("kept.txt"))
			wantError(t, u.patch(u.alexC, loc, 0, "kept!"), http.StatusInternalServerError, "internal")
			if n := u.count(`SELECT count(*) FROM nodes WHERE NOT is_dir`); n != 0 {
				t.Fatalf("%d file nodes after a failed finish, want 0", n)
			}
			if left := filesIn(t, u.blobDir); len(left) != 0 {
				t.Fatalf("storage holds %v after a failed finish", left)
			}
			var rec *httptest.ResponseRecorder
			if retry == http.MethodHead {
				rec = u.head(u.alexC, loc)
				wantStatus(t, rec, http.StatusOK)
				if rec.Header().Get("Upload-Length") != "5" {
					t.Errorf("HEAD Upload-Length = %q, want 5", rec.Header().Get("Upload-Length"))
				}
			} else {
				rec = u.patch(u.alexC, loc, 5, "")
				wantStatus(t, rec, http.StatusNoContent)
			}
			if off := rec.Header().Get("Upload-Offset"); off != "5" {
				t.Errorf("Upload-Offset = %q, want 5", off)
			}
			u.wantNode(rec.Header().Get(headerNodeID), "kept.txt", "kept!", "text/plain")
			// Finished: HEAD answers the node again (it was 404 before
			// finished_uploads).
			again := u.head(u.alexC, loc)
			wantStatus(t, again, http.StatusOK)
			if again.Header().Get(headerNodeID) != rec.Header().Get(headerNodeID) {
				t.Errorf("HEAD after the finish: node %q, want %q", again.Header().Get(headerNodeID), rec.Header().Get(headerNodeID))
			}
		})
	}
}

// TestUploadFinishWaitsForBusyDatabase holds the database's write lock for
// longer than busy_timeout (5 s) during the last PATCH: the finish tries
// again instead of failing.
func TestUploadFinishWaitsForBusyDatabase(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	loc := u.mustCreate(u.alexC, 4, u.alexMeta("busy.txt"))
	conn, err := u.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close() //nolint:errcheck // test
	if _, err := conn.ExecContext(t.Context(), `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(6 * time.Second)
		_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
	}()
	rec := u.patch(u.alexC, loc, 0, "busy")
	<-released
	wantStatus(t, rec, http.StatusNoContent)
	u.wantNode(rec.Header().Get(headerNodeID), "busy.txt", "busy", "text/plain")
}

// patchWhile sends a whole-upload PATCH in two parts and runs between once
// the server is reading it: the request's session is already loaded.
func (u *uploadEnv) patchWhile(c *http.Cookie, loc, first, rest string, between func()) *httptest.ResponseRecorder {
	u.t.Helper()
	pr, pw := io.Pipe()
	r := httptest.NewRequestWithContext(u.t.Context(), http.MethodPatch, loc, pr)
	r.ContentLength = int64(len(first) + len(rest))
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("Tus-Resumable", "1.0.0")
	r.Header.Set("Content-Type", "application/offset+octet-stream")
	r.Header.Set("Upload-Offset", "0")
	r.AddCookie(c)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		u.h.ServeHTTP(rec, r)
	}()
	_, _ = pw.Write([]byte(first)) // returns once the server has read it
	between()
	_, _ = pw.Write([]byte(rest))
	_ = pw.Close()
	<-done
	return rec
}

// TestUploadFinishRereadsTheUploader: who may finish is decided with the
// user as they are at the finish, not as they were when the PATCH started.
func TestUploadFinishRereadsTheUploader(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`INSERT INTO spaces (id, name, type, read_only) VALUES (200, 'Team', 'managed', 0)`)

	// The admin reaches the shared space only as an admin.
	loc := u.mustCreate(u.adminC, 4, tusMeta("spaceId", "200", "filename", "admin.txt"))
	rec := u.patchWhile(u.adminC, loc, "ab", "cd", func() {
		u.exec(`UPDATE users SET is_admin = 0 WHERE id = ?`, u.admin.ID)
	})
	wantError(t, rec, http.StatusNotFound, "not_found")
	u.exec(`UPDATE users SET is_admin = 1 WHERE id = ?`, u.admin.ID)

	loc = u.mustCreate(u.alexC, 4, u.alexMeta("alex.txt"))
	rec = u.patchWhile(u.alexC, loc, "ab", "cd", func() {
		u.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, u.alex.ID)
	})
	wantError(t, rec, http.StatusForbidden, "forbidden")

	if n := u.count(`SELECT count(*) FROM nodes WHERE NOT is_dir`); n != 0 {
		t.Errorf("%d file nodes, want 0", n)
	}
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Errorf("refused uploads left %v", left)
	}
	if left := filesIn(t, u.blobDir); len(left) != 0 {
		t.Errorf("storage holds %v", left)
	}
}

// uploadInfoFile reads the .info file of the upload at loc.
func (u *uploadEnv) uploadInfoFile(loc string) []byte {
	u.t.Helper()
	data, err := os.ReadFile(filepath.Join(u.srv.uploadDir, strings.TrimPrefix(loc, uploadBasePath)+".info"))
	if err != nil {
		u.t.Fatal(err)
	}
	return data
}

// TestUploadMetadataIsBounded: only the keys Orrby reads are stored, they
// are capped at 4 KiB, and one person has at most 100 unfinished uploads.
func TestUploadMetadataIsBounded(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`UPDATE users SET quota_bytes = 100 WHERE id = ?`, u.alex.ID)
	padding := strings.Repeat("x", 600<<10)
	loc := u.mustCreate(u.alexC, 1, u.alexMeta("a.txt", "padding", padding))
	if info := u.uploadInfoFile(loc); len(info) > 2<<10 || strings.Contains(string(info), "padding") {
		t.Errorf(".info holds %d bytes, with the client's padding", len(info))
	}
	d := wantError(t, u.create(u.alexC, 1, u.alexMeta("b.txt", "filetype", "text/"+strings.Repeat("x", 4<<10))),
		http.StatusBadRequest, "bad_request")
	if d.Message == "" {
		t.Error("metadata error without a message")
	}
	for i := 1; i < maxUnfinishedUploads; i++ {
		u.mustCreate(u.alexC, 1, u.alexMeta("n"+strconv.Itoa(i)))
	}
	wantError(t, u.create(u.alexC, 1, u.alexMeta("one-too-many")), http.StatusTooManyRequests, "rate_limited")
	// Someone else is not limited by Alex's uploads.
	u.mustCreate(u.adminC, 1, tusMeta("spaceId", strconv.FormatInt(u.adminSpace, 10), "filename", "a.txt"))
	// Cancelling one makes room.
	wantStatus(t, u.do(http.MethodDelete, loc, nil, tusOpts(u.alexC)...), http.StatusNoContent)
	u.mustCreate(u.alexC, 1, u.alexMeta("again"))
}

// TestUploadIndexIsRebuilt: the index of unfinished uploads, used for the
// quota, is rebuilt from the upload folder (as at start).
func TestUploadIndexIsRebuilt(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`UPDATE users SET quota_bytes = 100 WHERE id = ?`, u.alex.ID)
	u.mustCreate(u.alexC, 60, u.alexMeta("a.bin"))
	u.srv.uploads.mu.Lock()
	u.srv.uploads.pending, u.srv.uploads.loaded = nil, false
	u.srv.uploads.mu.Unlock()
	wantError(t, u.create(u.alexC, 41, u.alexMeta("b.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	u.mustCreate(u.alexC, 40, u.alexMeta("c.bin"))
}

// TestUploadQuotaIgnoresAbandonedUploads: an unfinished upload that
// received nothing for an hour stops counting in the quota.
func TestUploadQuotaIgnoresAbandonedUploads(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`UPDATE users SET quota_bytes = 100 WHERE id = ?`, u.alex.ID)
	abandoned := u.mustCreate(u.alexC, 60, u.alexMeta("abandoned.bin"))
	wantStatus(t, u.patch(u.alexC, abandoned, 0, "some"), http.StatusNoContent)
	wantError(t, u.create(u.alexC, 60, u.alexMeta("b.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	u.setUploadTimes(abandoned, u.clock.Add(-3*time.Hour), u.clock.Add(-time.Hour-time.Minute))
	u.mustCreate(u.alexC, 60, u.alexMeta("b.bin"))
	// The new one is active: it still counts.
	wantError(t, u.create(u.alexC, 41, u.alexMeta("c.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
}

// TestUploadToSharedSpaceIsBounded: an upload into a team space counts in
// the space's own quota (never the uploader's, owner's decision,
// 2026-11-25), and no upload may fill the disk.
func TestUploadToSharedSpaceIsBounded(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`INSERT INTO spaces (id, name, type, read_only) VALUES (200, 'Team', 'managed', 0)`)
	u.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'drop')`, u.alex.ID)
	u.exec(`UPDATE spaces SET quota_bytes = 100 WHERE id = 200`)
	team := func(name string) string { return tusMeta("spaceId", "200", "filename", name) }
	wantError(t, u.create(u.alexC, 1<<40, team("huge.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	loc := u.mustCreate(u.alexC, 70, team("a.bin"))
	if !strings.Contains(string(u.uploadInfoFile(loc)), metaQuotaUser) {
		t.Errorf(".info does not name the quota user")
	}
	wantError(t, u.create(u.alexC, 31, team("b.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")

	// The admin has no quota, but the disk is the limit.
	// a.bin, created above with nothing sent, still owes its 70 bytes (point 5
	// of the phase 3bis security review): the room left is 10 bytes.
	u.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin + 70 + 10, nil }
	admin := tusMeta("spaceId", strconv.FormatInt(u.adminSpace, 10), "filename", "big.bin")
	d := wantError(t, u.create(u.adminC, 11, admin), http.StatusRequestEntityTooLarge, "quota_exceeded")
	if d.Message == errQuotaExceeded.message {
		t.Error("a full disk is reported as the person's quota")
	}
	u.mustCreate(u.adminC, 10, admin)
}

// TestDeletedUserLeavesNoUploads: user ids are reused, so the uploads of a
// deleted user go with them, including those charged to their quota.
func TestDeletedUserLeavesNoUploads(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`INSERT INTO spaces (id, name, type, read_only) VALUES (200, 'Team', 'managed', 0)`)
	u.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'drop')`, u.alex.ID)
	mine := u.mustCreate(u.alexC, 60, u.alexMeta("mine.bin"))
	wantStatus(t, u.patch(u.alexC, mine, 0, "some"), http.StatusNoContent)
	u.mustCreate(u.alexC, 30, tusMeta("spaceId", "200", "filename", "team.bin"))
	wantStatus(t, u.do(http.MethodDelete, userPath(u.alex.ID), nil, withCookie(u.adminC)), http.StatusNoContent)
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Fatalf("the deleted user's uploads left %v", left)
	}

	samID := u.createUser(u.adminC, "sam", false)
	if samID != u.alex.ID {
		t.Skipf("sam got id %d, not the deleted user's %d", samID, u.alex.ID)
	}
	samC := sessionCookieOf(t, u.login("sam", userPassword, false))
	wantStatus(t, u.head(samC, mine), http.StatusNotFound)
	u.exec(`UPDATE users SET quota_bytes = 100 WHERE id = ?`, samID)
	sp, err := u.srv.q.GetPersonalSpace(t.Context(), sql.NullInt64{Int64: samID, Valid: true})
	if err != nil {
		t.Fatal(err)
	}
	u.mustCreate(samC, 100, tusMeta("spaceId", strconv.FormatInt(sp.ID, 10), "filename", "full.bin"))
}

// TestUserDeletedDuringCreation: a creation that passed its checks when its
// user is deleted leaves no upload once tusd has written it.
func TestUserDeletedDuringCreation(t *testing.T) {
	u := newUploadEnv(t)
	if err := os.MkdirAll(u.srv.uploadDir, 0o750); err != nil {
		t.Fatal(err)
	}
	slot := &createSlot{}
	if err := u.srv.registerUpload(t.Context(), slot, u.alex.ID, u.alex.ID, 4); err != nil {
		t.Fatal(err)
	}
	u.srv.dropUserUploads(t.Context(), u.alex.ID)
	files := u.srv.uploadFiles(slot.id)
	for _, p := range files.Storage { // what tusd writes once the hook returns
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	u.srv.endCreation(slot)
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Fatalf("upload folder holds %v", left)
	}
}

func TestDiskAllowsAndQuotaUser(t *testing.T) {
	for _, tc := range []struct {
		free uint64
		size int64
		want bool
	}{
		{uploadDiskMargin + 10, 10, true},
		{uploadDiskMargin + 10, 11, false},
		{uploadDiskMargin - 1, 0, false},
		{1 << 62, -1, false},
	} {
		if got := diskAllows(tc.free, tc.size); got != tc.want {
			t.Errorf("diskAllows(%d, %d) = %v, want %v", tc.free, tc.size, got, tc.want)
		}
	}
	if quotaUserFor(store.Space{OwnerID: sql.NullInt64{Int64: 3, Valid: true}}, 7) != 3 || quotaUserFor(store.Space{ID: 5}, 7) != -5 {
		t.Error("quotaUserFor charges the wrong user")
	}
}

func TestClientUploadMeta(t *testing.T) {
	meta, ok := clientUploadMeta(tusd.MetaData{"filename": "a", "spaceId": "1", "parentId": "p", "filetype": "t", "x": "y", metaOwner: "9"})
	if !ok || len(meta) != 4 || meta["x"] != "" || meta[metaOwner] != "" {
		t.Errorf("clientUploadMeta = %v, %v", meta, ok)
	}
	if _, ok := clientUploadMeta(tusd.MetaData{"filename": strings.Repeat("a", maxUploadMetaBytes-len("filename"))}); !ok {
		t.Error("metadata of exactly the cap refused")
	}
	if _, ok := clientUploadMeta(tusd.MetaData{"filename": strings.Repeat("a", maxUploadMetaBytes-len("filename")+1)}); ok {
		t.Error("metadata over the cap accepted")
	}
}

func TestUploaderStillAllowed(t *testing.T) {
	if uploaderStillAllowed(store.User{ID: 1}, nil) != nil {
		t.Error("an active user is refused")
	}
	if err := uploaderStillAllowed(store.User{}, sql.ErrNoRows); !errors.Is(err, errNodeNotFound) {
		t.Errorf("deleted user: %v, want not found", err)
	}
	if err := uploaderStillAllowed(store.User{Disabled: true}, nil); !errors.Is(err, errUploadForbidden) {
		t.Errorf("disabled user: %v, want forbidden", err)
	}
	if err := uploaderStillAllowed(store.User{}, errors.New("disk")); err == nil || finishIsFinal(err) {
		t.Errorf("read error: %v, want a passing error", err)
	}
}

func TestFinishIsFinal(t *testing.T) {
	if !finishIsFinal(errNodeNotFound) || !finishIsFinal(fmt.Errorf("tx: %w", errQuotaExceeded)) {
		t.Error("a refusal is not final")
	}
	if finishIsFinal(errors.New("database is closed")) || finishIsFinal(nil) {
		t.Error("a passing error is final")
	}
	if isBusy(errors.New("database is locked")) || isBusy(nil) {
		t.Error("isBusy matches a plain error")
	}
}
