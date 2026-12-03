package api

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	expslog "golang.org/x/exp/slog"

	"github.com/quelquun667/orrby/internal/auth"
)

// dropTest is a filesTest with a folder "Inbox" (d1) in Alex's space.
type dropTest struct {
	*filesTest
}

func newDropTest(t *testing.T, opts ...func(*Options)) *dropTest {
	t.Helper()
	f := newFilesTest(t, append([]func(*Options){withVault(t)}, opts...)...)
	f.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('d1', ?, NULL, 'Inbox', 1)`, f.alexSpace)
	return &dropTest{f}
}

func (d *dropTest) dropLink(extra map[string]any) createdLink {
	d.t.Helper()
	body := map[string]any{"kind": "drop", "nodeId": "d1"}
	for k, v := range extra {
		body[k] = v
	}
	return d.newLink(d.alexC, body)
}

func dropMeta(name string, extra ...string) string {
	return tusMeta(append([]string{"filename", name}, extra...)...)
}

// dropCreate starts an upload of size bytes through the link token.
func (d *dropTest) dropCreate(token string, size int, meta string, opts ...reqOpt) *httptest.ResponseRecorder {
	d.t.Helper()
	opts = append([]reqOpt{withHeader("Upload-Length", strconv.Itoa(size)), withHeader("Upload-Metadata", meta)}, opts...)
	return d.pub(http.MethodPost, token, "/upload", nil, tusOpts(nil, opts...)...)
}

// mustDrop starts an upload and returns its Location, which stays under
// the link's route.
func (d *dropTest) mustDrop(token string, size int, meta string) string {
	d.t.Helper()
	rec := d.dropCreate(token, size, meta)
	wantStatus(d.t, rec, http.StatusCreated)
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/api/v1/public/"+token+"/upload/") || !uploadIDPattern.MatchString(loc[strings.LastIndex(loc, "/")+1:]) {
		d.t.Fatalf("Location = %q", loc)
	}
	return loc
}

func (d *dropTest) tus(method, loc string, offset int, data string, c *http.Cookie) *httptest.ResponseRecorder {
	d.t.Helper()
	var body any
	opts := []reqOpt{}
	if method == http.MethodPatch {
		body = data
		opts = append(opts, withHeader("Content-Type", "application/offset+octet-stream"), withHeader("Upload-Offset", strconv.Itoa(offset)))
	}
	return d.do(method, loc, body, tusOpts(c, opts...)...)
}

// wantFinished checks a drop link's final answer: complete, no node id.
func wantFinished(t *testing.T, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	wantStatus(t, rec, status)
	if rec.Header().Get(headerUploadComplete) != "1" || rec.Header().Get(headerNodeID) != "" {
		t.Fatalf("headers %v: want %s and no %s", rec.Header(), headerUploadComplete, headerNodeID)
	}
}

func (d *dropTest) received(id int64, c *http.Cookie, cursor string) *httptest.ResponseRecorder {
	d.t.Helper()
	q := ""
	if cursor != "" {
		q = "?cursor=" + cursor
	}
	return d.do(http.MethodGet, "/api/v1/links/"+strconv.FormatInt(id, 10)+"/received"+q, nil, withCookie(c))
}

func TestDropUploadArrives(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(map[string]any{"maxFiles": 5})
	loc := d.mustDrop(l.token, 5, dropMeta("notes.txt", "uploaderName", "  Al\x00ex \n", "filetype", "text/plain"))
	wantFinished(t, d.tus(http.MethodPatch, loc, 0, "hello", nil), http.StatusNoContent)
	// The same name again gets "name (2).ext"; no name typed: null.
	loc2 := d.mustDrop(l.token, 3, dropMeta("notes.txt"))
	wantFinished(t, d.tus(http.MethodPatch, loc2, 0, "bye", nil), http.StatusNoContent)
	// A lost last answer: HEAD says it finished, still without an id.
	wantFinished(t, d.tus(http.MethodHead, loc2, 0, "", nil), http.StatusOK)

	var names []string
	rows, err := d.db.QueryContext(t.Context(), `SELECT name FROM nodes WHERE parent_id = 'd1' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	_ = rows.Close()
	if !slices.Equal(names, []string{"notes (2).txt", "notes.txt"}) {
		t.Fatalf("names = %v", names)
	}

	rec := d.received(l.Link.ID, d.alexC, "")
	wantStatus(t, rec, http.StatusOK)
	got := decodeAs[struct {
		Files  []receivedFileJSON
		Cursor *string
	}](t, rec)
	if len(got.Files) != 2 || got.Cursor != nil || got.Files[0].Node == nil || got.Files[0].Node.Name != "notes (2).txt" ||
		got.Files[0].UploaderName != nil || got.Files[0].Size != 3 ||
		got.Files[1].UploaderName == nil || *got.Files[1].UploaderName != "Alex" || got.Files[1].Node.ParentID == nil {
		t.Fatalf("received = %+v", got)
	}
	var listed []shareLinkJSON
	rec = d.do(http.MethodGet, "/api/v1/links", nil, withCookie(d.alexC))
	listed = decodeAs[struct{ Links []shareLinkJSON }](t, rec).Links
	if len(listed) != 1 || listed[0].FilesReceived != 2 || listed[0].LastReceivedAt == nil {
		t.Fatalf("links = %+v", listed)
	}
	// What the visitor's page reads: the folder's name and the room left.
	rec = d.pub(http.MethodGet, l.token, "/", nil)
	body := decodeAs[map[string]any](t, rec)
	if len(body) != 6 || body["folderName"] != "Inbox" || body["filesLeft"] != float64(3) || body["kind"] != "drop" {
		t.Fatalf("public = %v", body)
	}
}

func TestDropUploadEmptyFile(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(nil)
	rec := d.dropCreate(l.token, 0, dropMeta("empty.txt"))
	wantFinished(t, rec, http.StatusCreated)
}

func TestDropUploadLimits(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(map[string]any{"maxFiles": 2, "maxFileBytes": 10})
	// maxFileBytes at the creation, before a byte is sent.
	wantError(t, d.dropCreate(l.token, 11, dropMeta("big.bin")), http.StatusRequestEntityTooLarge, "too_large")
	// No deferred length.
	rec := d.pub(http.MethodPost, l.token, "/upload", nil, tusOpts(nil, withHeader("Upload-Defer-Length", "1"),
		withHeader("Upload-Metadata", dropMeta("a.txt")))...)
	wantStatus(t, rec, http.StatusBadRequest)
	// A bad name.
	wantError(t, d.dropCreate(l.token, 1, dropMeta("a/b")), http.StatusUnprocessableEntity, "validation")

	// Five creations at once: the uploads in progress hold their place,
	// so two pass.
	var wg sync.WaitGroup
	codes := make([]int, 5)
	for i := range codes {
		wg.Go(func() {
			codes[i] = d.dropCreate(l.token, 4, dropMeta("f"+strconv.Itoa(i)+".txt")).Code
		})
	}
	wg.Wait()
	slices.Sort(codes)
	if !slices.Equal(codes, []int{http.StatusCreated, http.StatusCreated, http.StatusNotFound, http.StatusNotFound, http.StatusNotFound}) {
		t.Fatalf("codes = %v", codes)
	}
	if n := d.count(`SELECT count(*) FROM nodes WHERE parent_id = 'd1'`); n != 0 {
		t.Fatalf("%d files before any byte", n)
	}
}

func TestDropUploadMaxFilesAfterFinish(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(map[string]any{"maxFiles": 1})
	loc := d.mustDrop(l.token, 2, dropMeta("a.txt"))
	wantFinished(t, d.tus(http.MethodPatch, loc, 0, "ab", nil), http.StatusNoContent)
	// Exhausted: every route of the link stops, the received one too.
	wantError(t, d.dropCreate(l.token, 1, dropMeta("b.txt")), http.StatusNotFound, "link_unavailable")
	wantError(t, d.pub(http.MethodGet, l.token, "/", nil), http.StatusNotFound, "link_unavailable")
}

func TestDropUploadQuota(t *testing.T) {
	d := newDropTest(t)
	d.srv.uploads.quotaStep = 1 // these count single bytes; the rounding has its own test
	d.exec(`UPDATE users SET quota_bytes = 10 WHERE id = ?`, d.alex.ID)
	l := d.dropLink(nil)
	wantError(t, d.dropCreate(l.token, 11, dropMeta("a.txt")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	loc := d.mustDrop(l.token, 6, dropMeta("a.txt"))
	// The upload in progress counts in the owner's quota.
	wantError(t, d.dropCreate(l.token, 6, dropMeta("b.txt")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	wantFinished(t, d.tus(http.MethodPatch, loc, 0, "abcdef", nil), http.StatusNoContent)
	// Both refusals count in upload.refused, the visitor's: no actor, the
	// link as the target, the visitor's address (#277).
	if n := d.count(`SELECT count(*) FROM audit_log WHERE action = 'upload.refused' AND actor_id IS NULL
		AND target_kind = 'link' AND target_id = ? AND ip <> ''
		AND json_extract(details, '$.reason') = 'quota'`, strconv.FormatInt(l.Link.ID, 10)); n != 2 {
		t.Errorf("refused uploads logged = %d, want 2", n)
	}
}

// The link is checked again at every request: POST, HEAD, PATCH, DELETE.
func TestDropUploadLinkCheckedEveryRequest(t *testing.T) {
	cases := map[string]func(d *dropTest, l createdLink){
		"disabled": func(d *dropTest, l createdLink) {
			wantStatus(t, d.do(http.MethodPost, "/api/v1/links/"+strconv.FormatInt(l.Link.ID, 10)+"/disable", nil, withCookie(d.alexC)), http.StatusNoContent)
		},
		"expired": func(d *dropTest, l createdLink) {
			d.exec(`UPDATE share_links SET expires_at = ? WHERE id = ?`, d.clock.Add(-time.Second).Unix(), l.Link.ID)
		},
		"folder in the trash": func(d *dropTest, _ createdLink) {
			d.exec(`UPDATE nodes SET deleted_at = ? WHERE id = 'd1'`, d.clock.Unix())
		},
		"creator disabled": func(d *dropTest, _ createdLink) {
			d.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, d.alex.ID)
		},
		"creator without the permission": func(d *dropTest, _ createdLink) {
			if err := setLinkPermission(t.Context(), d.srv.q, d.alex.ID, "forbidden"); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, stop := range cases {
		t.Run(name, func(t *testing.T) {
			d := newDropTest(t)
			l := d.dropLink(nil)
			// 6 bytes: the PATCH below does not finish it, so only the
			// check of the link at that very request refuses it.
			loc := d.mustDrop(l.token, 6, dropMeta("a.txt"))
			wantStatus(t, d.tus(http.MethodPatch, loc, 0, "ab", nil), http.StatusNoContent)
			stop(d, l)
			wantError(t, d.dropCreate(l.token, 1, dropMeta("b.txt")), http.StatusNotFound, "link_unavailable")
			for _, m := range []string{http.MethodHead, http.MethodPatch, http.MethodDelete} {
				rec := d.tus(m, loc, 2, "cd", nil)
				if rec.Code != http.StatusNotFound || (m != http.MethodHead && !strings.Contains(rec.Body.String(), "link_unavailable")) {
					t.Errorf("%s: %d %s", m, rec.Code, rec.Body)
				}
			}
			if n := d.count(`SELECT count(*) FROM nodes WHERE parent_id = 'd1'`); n != 0 {
				t.Errorf("%d files arrived", n)
			}
		})
	}
}

// A visitor resumes only the uploads made under the same link.
func TestDropUploadResumedOnlyUnderItsLink(t *testing.T) {
	d := newDropTest(t)
	a, b := d.dropLink(nil), d.dropLink(nil)
	loc := d.mustDrop(a.token, 4, dropMeta("a.txt"))
	id := loc[strings.LastIndex(loc, "/")+1:]
	wantStatus(t, d.tus(http.MethodPatch, loc, 0, "ab", nil), http.StatusNoContent)
	other := "/api/v1/public/" + b.token + "/upload/" + id
	for _, m := range []string{http.MethodHead, http.MethodPatch, http.MethodDelete} {
		// Through another link of the same creator, and through /upload
		// with the creator's own session.
		wantStatus(t, d.tus(m, other, 2, "cd", nil), http.StatusNotFound)
		wantStatus(t, d.tus(m, uploadBasePath+id, 2, "cd", d.alexC), http.StatusNotFound)
	}
	// An upload of /upload is not reached through a link.
	u := &uploadEnv{filesEnv: d.filesEnv}
	own := u.mustCreate(d.alexC, 4, u.alexMeta("own.txt"))
	ownID := own[strings.LastIndex(own, "/")+1:]
	for _, m := range []string{http.MethodHead, http.MethodPatch, http.MethodDelete} {
		wantStatus(t, d.tus(m, "/api/v1/public/"+a.token+"/upload/"+ownID, 0, "ab", nil), http.StatusNotFound)
	}
	// Its own link still finishes it; then the finished answer stays its own.
	wantFinished(t, d.tus(http.MethodPatch, loc, 2, "cd", nil), http.StatusNoContent)
	wantStatus(t, d.tus(http.MethodHead, other, 0, "", nil), http.StatusNotFound)
	wantStatus(t, d.tus(http.MethodHead, uploadBasePath+id, 0, "", d.alexC), http.StatusNotFound)
	wantFinished(t, d.tus(http.MethodHead, loc, 0, "", nil), http.StatusOK)
}

func TestDropUploadRateLimited(t *testing.T) {
	d := newDropTest(t)
	// Creations refused for their size (not malformed ones: those are given
	// back, see TestDropMalformedCreationsAreNotCounted) use up what one
	// address may do on the link (the link's own limit counts only the
	// accepted ones, see TestDropLinkNotClosedByOneAddress).
	l := d.dropLink(map[string]any{"maxFileBytes": 1})
	for range dropMaxPerNetLink {
		wantStatus(t, d.dropCreate(l.token, 2, dropMeta("a.txt")), http.StatusRequestEntityTooLarge)
	}
	rec := d.dropCreate(l.token, 1, dropMeta("a.txt"))
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	// Per address, for all links.
	d.srv.dropByNetLink = auth.NewLimiter(1000, dropWindow, limiterMaxKeys)
	for range dropMaxPerIP - dropMaxPerNetLink {
		d.dropCreate(l.token, 2, dropMeta("a.txt"))
	}
	wantError(t, d.dropCreate(d.dropLink(nil).token, 1, dropMeta("a.txt")), http.StatusTooManyRequests, "rate_limited")
}

func TestDropLinkShowsNothing(t *testing.T) {
	d := newDropTest(t)
	d.addFile("f1", d.alexSpace, "d1", "secret.txt", "hidden")
	l := d.dropLink(nil)
	for _, rest := range []string{"/children", "/children?folder=d1", "/download?node=f1", "/zip", "/thumbnail?node=f1&size=256", "/content?node=f1"} {
		wantError(t, d.pub(http.MethodGet, l.token, rest, nil), http.StatusNotFound, "link_unavailable")
	}
	if body := d.pub(http.MethodGet, l.token, "/", nil).Body.String(); strings.Contains(body, "secret") || strings.Contains(body, "f1") {
		t.Errorf("public answer tells the content: %s", body)
	}
}

func TestLinkReceivedOwnerOnly(t *testing.T) {
	d := newDropTest(t)
	d.addFile("f1", d.alexSpace, "", "notes.txt", "x")
	share := d.newLink(d.alexC, map[string]any{"kind": "share", "nodeId": "f1"})
	wantError(t, d.received(share.Link.ID, d.alexC, ""), http.StatusUnprocessableEntity, "validation")
	l := d.dropLink(nil)
	wantError(t, d.received(l.Link.ID, d.adminC, ""), http.StatusNotFound, "not_found")
	wantError(t, d.received(l.Link.ID, d.alexC, "x"), http.StatusUnprocessableEntity, "validation")

	for i := range receivedPage + 1 {
		loc := d.mustDrop(l.token, 1, dropMeta("f"+strconv.Itoa(i)+".txt"))
		wantFinished(t, d.tus(http.MethodPatch, loc, 0, "z", nil), http.StatusNoContent)
		// Past what one address may create on a link: a new hour.
		if i%dropMaxPerNetLink == dropMaxPerNetLink-1 {
			d.srv.dropByLink = auth.NewLimiter(dropMaxPerLink, dropWindow, limiterMaxKeys)
			d.srv.dropByNetLink = auth.NewLimiter(dropMaxPerNetLink, dropWindow, limiterMaxKeys)
			d.srv.dropByIP = auth.NewLimiter(dropMaxPerIP, dropWindow, limiterMaxKeys)
		}
	}
	page := decodeAs[struct {
		Files  []receivedFileJSON
		Cursor *string
	}](t, d.received(l.Link.ID, d.alexC, ""))
	if len(page.Files) != receivedPage || page.Cursor == nil || page.Files[0].Node.Name != "f100.txt" {
		t.Fatalf("first page: %d files, cursor %v", len(page.Files), page.Cursor)
	}
	// The first file deleted for good: listed without its node.
	d.exec(`DELETE FROM nodes WHERE name = 'f0.txt'`)
	last := decodeAs[struct {
		Files  []receivedFileJSON
		Cursor *string
	}](t, d.received(l.Link.ID, d.alexC, *page.Cursor))
	if len(last.Files) != 1 || last.Cursor != nil || last.Files[0].Node != nil || last.Files[0].Size != 1 {
		t.Fatalf("last page: %+v", last)
	}
}

// The token never reaches the logs, the upload routes included.
func TestDropTokenNotLogged(t *testing.T) {
	var buf bytes.Buffer
	d := newDropTest(t, func(o *Options) {
		o.Logger = slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	l := d.dropLink(nil)
	loc := d.mustDrop(l.token, 4, dropMeta("a.txt", "uploaderName", "Zorglub"))
	d.tus(http.MethodPatch, loc, 0, "abcd", nil)
	d.tus(http.MethodHead, loc, 0, "", nil)
	d.tus(http.MethodPatch, loc, 9, "x", nil)
	logged := buf.String()
	if strings.Contains(logged, l.token) || strings.Contains(logged, "Zorglub") || !strings.Contains(logged, "/public/[redacted]/upload/") {
		t.Fatalf("logs: %s", logged)
	}
	// tusd's own records go through the same redaction.
	buf.Reset()
	lg := expslog.New(tusdLogHandler{slog.NewJSONHandler(&buf, nil)})
	lg.WarnContext(context.Background(), "x", "path", "/api/v1/public/"+l.token+"/upload/abc")
	lg.With("url", "/api/v1/public/"+l.token+"/upload/def").Warn("y")
	if strings.Contains(buf.String(), l.token) {
		t.Fatalf("tusd log: %s", buf.String())
	}
}

// A file sent through a link into a mounted space counts in nobody's quota,
// not in the quota of the link's creator (quotaUserFor).
func TestDropUploadMountedNoQuota(t *testing.T) {
	m := newMountEnv(t, withVault(t))
	if err := os.MkdirAll(filepath.Join(m.mounts, "drops", "inbox"), 0o750); err != nil {
		t.Fatal(err)
	}
	id := m.mount("drops", map[string]any{"userId": m.alexID, "level": "write"})
	folder := m.index(id, "", "inbox", true)
	m.exec(`UPDATE users SET quota_bytes = 1 WHERE id = ?`, m.alexID)
	rec := m.do(http.MethodPost, "/api/v1/links", map[string]any{"kind": "drop", "nodeId": folder}, withCookie(m.alexC))
	wantStatus(t, rec, http.StatusCreated)
	c := decodeAs[createdLink](t, rec)
	token := c.URL[strings.LastIndex(c.URL, "/s/")+3:]
	rec = m.do(http.MethodPost, "/api/v1/public/"+token+"/upload", nil,
		tusOpts(nil, withHeader("Upload-Length", "5"), withHeader("Upload-Metadata", dropMeta("hello.txt")))...)
	wantStatus(t, rec, http.StatusCreated)
	rec = m.do(http.MethodPatch, rec.Header().Get("Location"), "hello",
		tusOpts(nil, withHeader("Content-Type", "application/offset+octet-stream"), withHeader("Upload-Offset", "0"))...)
	wantFinished(t, rec, http.StatusNoContent)
	if b, err := os.ReadFile(filepath.Join(m.mounts, "drops", "inbox", "hello.txt")); err != nil || string(b) != "hello" {
		t.Errorf("file in the mount = %q, %v", b, err)
	}
}
