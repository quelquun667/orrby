package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/preview"
	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/storage"
)

// ---- Test files ----

func testPNG(t *testing.T, w, h int, alpha uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range w * h {
		img.SetNRGBA(i%w, i/w, color.NRGBA{R: 200, G: 40, B: 90, A: alpha})
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func testJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// testBomb is a PNG announcing 50 000 × 50 000 pixels.
func testBomb() []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], 50_000)
	binary.BigEndian.PutUint32(ihdr[4:], 50_000)
	ihdr[8], ihdr[9] = 8, 6
	_ = binary.Write(&b, binary.BigEndian, uint32(13))
	b.WriteString("IHDR")
	b.Write(ihdr)
	_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte("IHDR"), ihdr...)))
	b.Write(make([]byte, 256))
	return b.Bytes()
}

// thumbStorage is a storage whose thumbnail writes can fail as if S3 were
// down, and which counts the bytes read from the files.
type thumbStorage struct {
	storage.Storage
	down  atomic.Bool
	reads atomic.Int64
}

func (f *thumbStorage) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	if f.down.Load() && strings.HasPrefix(key, storage.ThumbPrefix) {
		return 0, storage.ErrUnavailable
	}
	return f.Storage.Put(ctx, key, r)
}

func (f *thumbStorage) Open(ctx context.Context, key string) (storage.Object, error) {
	obj, err := f.Storage.Open(ctx, key)
	if err != nil {
		return nil, err
	}
	return countedObject{Object: obj, n: &f.reads}, nil
}

type countedObject struct {
	storage.Object
	n *atomic.Int64
}

func (c countedObject) Read(p []byte) (int, error) {
	n, err := c.Object.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// previewEnv is a filesTest whose storage is a thumbStorage.
type previewEnv struct {
	*filesTest
	st *thumbStorage
}

func newPreviewEnv(t *testing.T) *previewEnv {
	t.Helper()
	f := newFilesTest(t)
	st := &thumbStorage{Storage: f.srv.storage}
	f.srv.storage = st
	return &previewEnv{filesTest: f, st: st}
}

// addImage stores data and inserts a file node of type mime for it, as the
// end of an upload does (the trigger queues it).
func (p *previewEnv) addImage(id string, space int64, name string, data []byte, mime string) string {
	p.t.Helper()
	key := uuid.NewString()
	if _, err := p.srv.storage.Put(p.t.Context(), key, bytes.NewReader(data)); err != nil {
		p.t.Fatal(err)
	}
	p.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, object_key, thumb_state) VALUES (?, ?, ?, 0, ?, ?, ?, ?)`,
		id, space, name, len(data), mime, key, initialThumbState(false, mime))
	return key
}

// runJobs runs the due jobs until none is left; it returns how many ran.
func (p *previewEnv) runJobs() int {
	p.t.Helper()
	n := 0
	for {
		worked, err := p.srv.runPreviewJob(p.t.Context())
		if err != nil {
			p.t.Fatalf("runPreviewJob() error = %v", err)
		}
		if !worked {
			return n
		}
		if n++; n > 100 {
			p.t.Fatal("the queue never empties")
		}
	}
}

func (p *previewEnv) node(id string) store.Node {
	p.t.Helper()
	n, err := p.srv.q.GetNode(p.t.Context(), id)
	if err != nil {
		p.t.Fatal(err)
	}
	return n
}

func (p *previewEnv) thumbKeys(id string) []string {
	p.t.Helper()
	rows, err := p.srv.q.ListThumbnails(p.t.Context(), id)
	if err != nil {
		p.t.Fatal(err)
	}
	keys := make([]string, len(rows))
	for i, r := range rows {
		keys[i] = r.ObjectKey
	}
	return keys
}

func (p *previewEnv) objectExists(key string) bool {
	p.t.Helper()
	st, k, err := p.srv.objectStore(key)
	if err != nil {
		p.t.Fatal(err)
	}
	_, err = st.Stat(p.t.Context(), k)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		p.t.Fatal(err)
	}
	return err == nil
}

func thumbURL(id, size string) string {
	u := "/api/v1/nodes/" + id + "/thumbnail"
	if size != "" {
		u += "?size=" + size
	}
	return u
}

// ---- Routes ----

func TestThumbnailRoute(t *testing.T) {
	p := newPreviewEnv(t)
	p.addImage("big", p.alexSpace, "big.png", testPNG(t, 1600, 800, 0xff), preview.PNG)
	p.addImage("small", p.alexSpace, "small.jpg", testJPEG(t, 100, 50), preview.JPEG)
	p.addImage("clear", p.alexSpace, "clear.png", testPNG(t, 300, 300, 0x40), preview.PNG)
	p.addNode("dir", p.alexSpace, "", "Dir", true)

	// Not made yet: pending in the JSON, 404 thumbnail_unavailable.
	// The JSON name web/src/lib/api/types.ts relies on.
	if body := p.do(http.MethodGet, "/api/v1/nodes/big", nil, withCookie(p.alexC)).Body.String(); !strings.Contains(body, `"thumbnail":"pending"`) {
		t.Errorf("node JSON = %s", body)
	}
	j := decodeAs[nodeResponse](t, p.do(http.MethodGet, "/api/v1/nodes/big", nil, withCookie(p.alexC)))
	if j.Node.Thumbnail != preview.StatePending {
		t.Errorf("thumbnail before the worker = %q, want pending", j.Node.Thumbnail)
	}
	wantError(t, p.do(http.MethodGet, thumbURL("big", ""), nil, withCookie(p.alexC)), http.StatusNotFound, "thumbnail_unavailable")

	if n := p.runJobs(); n != 3 {
		t.Fatalf("ran %d jobs, want 3", n)
	}
	j = decodeAs[nodeResponse](t, p.do(http.MethodGet, "/api/v1/nodes/big", nil, withCookie(p.alexC)))
	if j.Node.Thumbnail != preview.StateReady {
		t.Errorf("thumbnail after the worker = %q, want ready", j.Node.Thumbnail)
	}
	if d := decodeAs[nodeResponse](t, p.do(http.MethodGet, "/api/v1/nodes/dir", nil, withCookie(p.alexC))); d.Node.Thumbnail != preview.StateNone {
		t.Errorf("folder thumbnail = %q, want none", d.Node.Thumbnail)
	}

	for _, tt := range []struct {
		id, size, ctype string
		w, h            int
	}{
		{"big", "", "image/jpeg", 256, 128},
		{"big", "256", "image/jpeg", 256, 128},
		{"big", "1024", "image/jpeg", 1024, 512},
		{"small", "1024", "image/jpeg", 100, 50}, // too small for a 1024 one: the 256 one
		{"clear", "256", "image/png", 256, 256},  // transparency: PNG
	} {
		rec := p.do(http.MethodGet, thumbURL(tt.id, tt.size), nil, withCookie(p.alexC))
		wantStatus(t, rec, http.StatusOK)
		h := rec.Header()
		if h.Get("Content-Type") != tt.ctype || h.Get("Cache-Control") != "private, max-age=60" ||
			h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Security-Policy") != contentCSP ||
			!strings.HasPrefix(h.Get("ETag"), `"`) {
			t.Errorf("%s?size=%s headers = %v", tt.id, tt.size, h)
		}
		cfg, _, err := image.DecodeConfig(rec.Body)
		if err != nil || cfg.Width != tt.w || cfg.Height != tt.h {
			t.Errorf("%s?size=%s = %d×%d, %v; want %d×%d", tt.id, tt.size, cfg.Width, cfg.Height, err, tt.w, tt.h)
		}
	}
	// If-None-Match: 304.
	etag := p.do(http.MethodGet, thumbURL("big", ""), nil, withCookie(p.alexC)).Header().Get("ETag")
	rec := p.do(http.MethodGet, thumbURL("big", ""), nil, withCookie(p.alexC), withHeader("If-None-Match", etag))
	wantStatus(t, rec, http.StatusNotModified)

	wantError(t, p.do(http.MethodGet, thumbURL("big", "512"), nil, withCookie(p.alexC)), http.StatusUnprocessableEntity, "validation")
	// Rights are the file's: the admin cannot see alex's personal space.
	wantError(t, p.do(http.MethodGet, thumbURL("big", ""), nil, withCookie(p.adminC)), http.StatusNotFound, "not_found")
	wantError(t, p.do(http.MethodGet, thumbURL("dir", ""), nil, withCookie(p.alexC)), http.StatusNotFound, "not_found")
	wantError(t, p.do(http.MethodGet, thumbURL("nope", ""), nil, withCookie(p.alexC)), http.StatusNotFound, "not_found")
	wantError(t, p.do(http.MethodGet, thumbURL("big", ""), nil), http.StatusUnauthorized, "unauthenticated")
}

func TestContentRouteHeaders(t *testing.T) {
	p := newPreviewEnv(t)
	html := "<!doctype html><script>alert(1)</script>"
	svg := `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`
	pngData := testPNG(t, 10, 10, 0xff)
	files := []struct {
		id, name, mime, content string
		ctype, kind             string
	}{
		{"html", "cat.png", preview.HTML, html, "text/plain; charset=utf-8", "inline"},
		{"svg", "logo.svg", preview.SVG, svg, "text/plain; charset=utf-8", "inline"},
		{"code", "main.go", "text/x-go", "package main\n", "text/plain; charset=utf-8", "inline"},
		{"png", "notes.txt", preview.PNG, string(pngData), "image/png", "inline"},
		{"pdf", "doc.pdf", preview.PDF, "%PDF-1.7\n", "application/pdf", "inline"},
		{"heic", "a.heic", preview.HEIC, "\x00\x00\x00\x18ftypheic", "application/octet-stream", "attachment"},
		{"zip", "a.zip", "application/zip", "PK\x03\x04", "application/octet-stream", "attachment"},
		{"xhtml", "a.xhtml", "application/xhtml+xml", html, "text/plain; charset=utf-8", "inline"},
	}
	for _, f := range files {
		p.addImage(f.id, p.alexSpace, f.name, []byte(f.content), f.mime)
	}
	for _, f := range files {
		rec := p.do(http.MethodGet, "/api/v1/nodes/"+f.id+"/content", nil, withCookie(p.alexC))
		wantStatus(t, rec, http.StatusOK)
		h := rec.Header()
		if h.Get("Content-Type") != f.ctype || !strings.HasPrefix(h.Get("Content-Disposition"), f.kind+"; filename=") ||
			h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
			t.Errorf("%s: headers = %v", f.name, h)
		}
		if ct := h.Get("Content-Type"); strings.Contains(ct, "html") || strings.Contains(ct, "svg") {
			t.Errorf("%s served as %q", f.name, ct)
		}
		if rec.Body.String() != f.content {
			t.Errorf("%s: body differs", f.name)
		}
	}
	rec := p.do(http.MethodGet, "/api/v1/nodes/code/content", nil, withCookie(p.alexC), withHeader("Range", "bytes=0-6"))
	wantStatus(t, rec, http.StatusPartialContent)
	if rec.Body.String() != "package" || rec.Header().Get("Content-Range") != "bytes 0-6/13" {
		t.Errorf("range: %q %q", rec.Body.String(), rec.Header().Get("Content-Range"))
	}
	wantError(t, p.do(http.MethodGet, "/api/v1/nodes/html/content", nil, withCookie(p.adminC)), http.StatusNotFound, "not_found")
	p.addNode("dir", p.alexSpace, "", "Dir", true)
	wantError(t, p.do(http.MethodGet, "/api/v1/nodes/dir/content", nil, withCookie(p.alexC)), http.StatusNotFound, "not_found")
}

// The end of an upload reads the type from the file, not from its name or
// what the client declared.
func TestDetectFileMime(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, uuid.NewString())
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if got := detectFileMime(write("x", []byte("<html><body>hi</body></html>")), "cat.png"); got != preview.HTML {
		t.Errorf("HTML named cat.png = %q", got)
	}
	if got := detectFileMime(write("y", testPNG(t, 2, 2, 0xff)), "notes.txt"); got != preview.PNG {
		t.Errorf("PNG named notes.txt = %q", got)
	}
	if got := detectFileMime(filepath.Join(dir, "missing"), "a.go"); got != "text/x-go" {
		t.Errorf("missing file = %q", got)
	}
}

// ---- The worker's failures ----

func TestPreviewFailuresAreQuiet(t *testing.T) {
	p := newPreviewEnv(t)
	full := testPNG(t, 400, 300, 0xff)
	p.addImage("bomb", p.alexSpace, "bomb.png", testBomb(), preview.PNG)
	p.addImage("cut", p.alexSpace, "cut.png", full[:len(full)/2], preview.PNG)
	p.addImage("liar", p.alexSpace, "liar.png", []byte("<html>not a picture</html>"), preview.PNG)
	p.runJobs()
	for id, want := range map[string][2]string{
		"bomb": {preview.PNG, preview.StateFailed},
		"cut":  {preview.PNG, preview.StateFailed},
		"liar": {preview.HTML, preview.StateNone}, // the type is corrected from the content
	} {
		if n := p.node(id); n.Mime != want[0] || n.ThumbState != want[1] {
			t.Errorf("%s: mime %q state %q, want %v", id, n.Mime, n.ThumbState, want)
		}
		wantError(t, p.do(http.MethodGet, thumbURL(id, ""), nil, withCookie(p.alexC)), http.StatusNotFound, "thumbnail_unavailable")
	}
}

// A huge file is never read whole: over MaxSourceBytes, only its first
// bytes are read (the type), and it gets no thumbnail.
func TestPreviewHugeFileIsNotRead(t *testing.T) {
	p := newPreviewEnv(t)
	p.srv.previews.limits.MaxSourceBytes = 64 << 10
	data := testPNG(t, 2000, 2000, 0xff)
	data = append(data, make([]byte, 256<<10)...) // past the limit, whatever the compression
	p.addImage("huge", p.alexSpace, "huge.png", data, preview.PNG)
	p.addImage("text", p.alexSpace, "long.txt", bytes.Repeat([]byte("words "), 200_000), preview.PNG) // queued
	p.st.reads.Store(0)
	p.runJobs()
	if r := p.st.reads.Load(); r > 2*preview.HeadSize {
		t.Errorf("read %d bytes of the files, want at most %d", r, 2*preview.HeadSize)
	}
	if n := p.node("huge"); n.ThumbState != preview.StateFailed {
		t.Errorf("huge: state %q, want failed", n.ThumbState)
	}
	if n := p.node("text"); n.Mime != preview.Text || n.ThumbState != preview.StateNone {
		t.Errorf("text: %q %q", n.Mime, n.ThumbState)
	}
}

// S3 down: the thumbnail stays pending, the job waits without counting the
// attempt, and runs once the storage is back.
func TestPreviewStorageDown(t *testing.T) {
	p := newPreviewEnv(t)
	p.addImage("img", p.alexSpace, "img.png", testPNG(t, 300, 300, 0xff), preview.PNG)
	p.st.down.Store(true)
	for range previewMaxAttempts + 2 {
		p.runJobs()
		p.clock = p.clock.Add(previewLater + time.Second)
	}
	if n := p.node("img"); n.ThumbState != preview.StatePending {
		t.Fatalf("state with the storage down = %q, want pending", n.ThumbState)
	}
	if c := p.count(`SELECT count(*) FROM preview_jobs WHERE node_id = 'img' AND running = 0`); c != 1 {
		t.Fatalf("job rows = %d, want 1 waiting", c)
	}
	if c := p.count(`SELECT count(*) FROM pending_blob_deletes`); c != 0 {
		// Each failed try queued its keys and deleted them again at once.
		p.srv.drainBlobDeletes(t.Context())
		if c := p.count(`SELECT count(*) FROM pending_blob_deletes`); c != 0 {
			t.Errorf("pending deletes left = %d", c)
		}
	}
	p.st.down.Store(false)
	p.clock = p.clock.Add(previewLater + time.Second)
	p.runJobs()
	if n := p.node("img"); n.ThumbState != preview.StateReady || len(p.thumbKeys("img")) != 2 {
		t.Errorf("after the storage came back: %q, %d thumbnails", n.ThumbState, len(p.thumbKeys("img")))
	}
}

// A file deleted while its thumbnails are made: nothing is recorded, and
// the objects written go.
func TestPreviewFileDeletedMeanwhile(t *testing.T) {
	p := newPreviewEnv(t)
	p.addImage("img", p.alexSpace, "img.png", testPNG(t, 300, 300, 0xff), preview.PNG)
	p.srv.previews.afterMake = func(store.PreviewJob) {
		p.exec(`DELETE FROM nodes WHERE id = 'img'`)
	}
	p.runJobs()
	if c := p.count(`SELECT count(*) FROM thumbnails`); c != 0 {
		t.Errorf("thumbnails = %d, want 0", c)
	}
	p.srv.drainBlobDeletes(t.Context())
	if c := p.count(`SELECT count(*) FROM pending_blob_deletes`); c != 0 {
		t.Errorf("pending deletes = %d, want 0", c)
	}
	if c := p.count(`SELECT count(*) FROM preview_jobs`); c != 0 {
		t.Errorf("jobs = %d, want 0", c)
	}
}

// A file changed while its thumbnails are made: they are thrown away, and
// the new content gets its own. The job holding the highest id is the one
// replaced: an id given out again would let the old job pass for the new
// one (the AUTOINCREMENT of preview_jobs).
func TestPreviewFileChangedMeanwhile(t *testing.T) {
	p := newPreviewEnv(t)
	p.addImage("img", p.alexSpace, "img.png", testPNG(t, 300, 300, 0xff), preview.PNG)
	newKey := uuid.NewString()
	if _, err := p.srv.storage.Put(t.Context(), newKey, bytes.NewReader(testPNG(t, 120, 60, 0xff))); err != nil {
		t.Fatal(err)
	}
	var first int64
	p.srv.previews.afterMake = func(job store.PreviewJob) {
		if first == 0 {
			first = job.ID
			p.exec(`UPDATE nodes SET object_key = ?, size = 1 WHERE id = 'img'`, newKey)
		}
	}
	p.runJobs()
	var second int64
	if err := p.db.QueryRowContext(t.Context(), `SELECT seq FROM sqlite_sequence WHERE name = 'preview_jobs'`).Scan(&second); err != nil {
		t.Fatal(err)
	}
	if second == first {
		t.Errorf("the replacing job got the id %d of the replaced one", first)
	}
	keys := p.thumbKeys("img")
	if len(keys) != 1 {
		t.Fatalf("thumbnails = %v, want only the 256 one of the new 120×60 content", keys)
	}
	rec := p.do(http.MethodGet, thumbURL("img", ""), nil, withCookie(p.alexC))
	if cfg, _, err := image.DecodeConfig(rec.Body); err != nil || cfg.Width != 120 {
		t.Errorf("thumbnail = %d wide, %v; want 120 (the new content)", cfg.Width, err)
	}
}

// A file whose content changes gets new thumbnails (and a new ETag), and the
// old ones are deleted; deleting the file for good deletes them too.
func TestPreviewRemadeAndDeletedWithTheFile(t *testing.T) {
	p := newPreviewEnv(t)
	p.addImage("img", p.alexSpace, "img.png", testPNG(t, 300, 300, 0xff), preview.PNG)
	p.runJobs()
	old := p.thumbKeys("img")
	etag := p.do(http.MethodGet, thumbURL("img", ""), nil, withCookie(p.alexC)).Header().Get("ETag")
	newKey := uuid.NewString()
	if _, err := p.srv.storage.Put(t.Context(), newKey, bytes.NewReader(testPNG(t, 500, 100, 0xff))); err != nil {
		t.Fatal(err)
	}
	// Same second, same size: only the blob changes.
	p.exec(`UPDATE nodes SET object_key = ? WHERE id = 'img'`, newKey)
	if n := p.node("img"); n.ThumbState != preview.StatePending {
		t.Errorf("state after the change = %q, want pending", n.ThumbState)
	}
	p.runJobs()
	if e := p.do(http.MethodGet, thumbURL("img", ""), nil, withCookie(p.alexC)).Header().Get("ETag"); e == etag || e == "" {
		t.Errorf("ETag after the change = %q (before %q)", e, etag)
	}
	for _, k := range old {
		if p.objectExists(k) {
			t.Errorf("old thumbnail %s still stored", k)
		}
	}
	current := p.thumbKeys("img")
	wantStatus(t, p.do(http.MethodDelete, "/api/v1/nodes/img", nil, withCookie(p.alexC)), http.StatusNoContent)
	wantStatus(t, p.do(http.MethodDelete, "/api/v1/trash/img", nil, withCookie(p.alexC)), http.StatusNoContent)
	if c := p.count(`SELECT count(*) FROM thumbnails`); c != 0 {
		t.Errorf("thumbnail rows left = %d", c)
	}
	p.srv.drainBlobDeletes(t.Context())
	for _, k := range current {
		if p.objectExists(k) {
			t.Errorf("thumbnail %s of the deleted file still stored", k)
		}
	}
}

// A restart with jobs in the queue: jobs a crashed run held are freed and
// run; a job that was taken too many times (an image that crashes Orrby)
// is given up on.
func TestPreviewRestart(t *testing.T) {
	p := newPreviewEnv(t)
	p.addImage("a", p.alexSpace, "a.png", testPNG(t, 300, 300, 0xff), preview.PNG)
	p.addImage("b", p.alexSpace, "b.png", testPNG(t, 300, 300, 0xff), preview.PNG)
	p.exec(`UPDATE preview_jobs SET running = 1, attempts = 1 WHERE node_id = 'a'`)
	p.exec(`UPDATE preview_jobs SET running = 1, attempts = ? WHERE node_id = 'b'`, previewMaxAttempts)
	if p.runJobs() != 0 {
		t.Fatal("a held job ran before the restart")
	}
	srv, err := NewServer(Options{Logger: p.srv.logger, DB: p.db, Storage: p.st, UploadDir: t.TempDir(),
		PasswordParams: p.srv.params})
	if err != nil {
		t.Fatal(err)
	}
	srv.now = p.srv.now
	srv.storage = p.st
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); srv.RunPreviews(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for p.count(`SELECT count(*) FROM preview_jobs`) > 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
	if n := p.node("a"); n.ThumbState != preview.StateReady {
		t.Errorf("a after the restart = %q, want ready", n.ThumbState)
	}
	if n := p.node("b"); n.ThumbState != preview.StateFailed {
		t.Errorf("b after too many attempts = %q, want failed", n.ThumbState)
	}
}

// A job delayed by a clock that has since gone back (not_before years
// ahead) does not wait for that date.
func TestPreviewClockWentBack(t *testing.T) {
	p := newPreviewEnv(t)
	p.addImage("a", p.alexSpace, "a.png", testPNG(t, 30, 30, 0xff), preview.PNG)
	p.exec(`UPDATE preview_jobs SET not_before = ?`, p.clock.AddDate(10, 0, 0).Unix())
	if p.runJobs() != 1 {
		t.Error("the job did not run")
	}
	// A delay within previewMaxDelay is kept.
	p.addImage("b", p.alexSpace, "b.png", testPNG(t, 30, 30, 0xff), preview.PNG)
	p.exec(`UPDATE preview_jobs SET not_before = ?`, p.clock.Add(time.Minute).Unix())
	if p.runJobs() != 0 {
		t.Error("a delayed job ran early")
	}
}

func TestPreviewWorkers(t *testing.T) {
	for cpus, want := range map[int]int{1: 1, 2: 1, 3: 2, 4: 2, 64: 2} {
		if got := previewWorkers(cpus); got != want {
			t.Errorf("previewWorkers(%d) = %d, want %d", cpus, got, want)
		}
	}
}

// ---- Mounted spaces ----

// In a mounted space, the worker reads the type of new files from their
// content and keeps their thumbnails in Orrby's data folder, never in the
// person's folder. A file that changes while it is read is tried later.
func TestPreviewMounted(t *testing.T) {
	m := newMountEnv(t)
	m.write("photos/real.jpg", string(testPNG(t, 300, 200, 0xff))) // a PNG named .jpg
	m.write("photos/page.png", "<html>hello</html>")
	m.write("photos/notes.txt", "some notes\n")
	id := m.mount("photos")
	ms, err := m.srv.openMount(id)
	if err != nil {
		t.Fatal(err)
	}
	index := func(name, mime string) string {
		e, err := ms.Stat(t.Context(), space.Ref{Path: name})
		if err != nil {
			t.Fatal(err)
		}
		nid := uuid.NewString()
		m.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, rel_path, fs_mtime_ns, fs_ctime_ns)
			VALUES (?, ?, ?, 0, ?, ?, ?, ?, ?)`, nid, id, name, e.Size, mime, name, e.ModTime.UnixNano(), e.ChangeTime.UnixNano())
		return nid
	}
	real := index("real.jpg", preview.JPEG)
	page := index("page.png", preview.PNG)
	notes := index("notes.txt", preview.Text)
	before, _ := os.ReadDir(filepath.Join(m.mounts, "photos"))

	p := &previewEnv{filesTest: &filesTest{filesEnv: &filesEnv{testEnv: m.testEnv}}}
	p.runJobs()
	for nid, want := range map[string][2]string{
		real:  {preview.PNG, preview.StateReady},
		page:  {preview.HTML, preview.StateNone},
		notes: {preview.Text, preview.StateNone},
	} {
		if n := p.node(nid); n.Mime != want[0] || n.ThumbState != want[1] {
			t.Errorf("%s: %q %q, want %v", n.Name, n.Mime, n.ThumbState, want)
		}
	}
	keys := p.thumbKeys(real)
	if len(keys) != 2 || !strings.HasPrefix(keys[0], mountedThumbPrefix) {
		t.Fatalf("thumbnail keys = %v", keys)
	}
	for _, k := range keys {
		if !p.objectExists(k) {
			t.Errorf("%s not stored", k)
		}
	}
	if _, err := os.Stat(filepath.Join(m.data, "previews", "thumbs")); err != nil {
		t.Errorf("no thumbnails in the data folder: %v", err)
	}
	if after, _ := os.ReadDir(filepath.Join(m.mounts, "photos")); len(after) != len(before) {
		t.Errorf("the mounted folder changed: %d entries, then %d", len(before), len(after))
	}

	// Changed on the disk after the scan: no thumbnail from a file that is
	// not the indexed one; the job waits.
	m.write("photos/late.png", string(testPNG(t, 50, 50, 0xff)))
	late := index("late.png", preview.PNG)
	m.write("photos/late.png", string(testPNG(t, 60, 60, 0xff))+"more")
	p.runJobs()
	if n := p.node(late); n.ThumbState != preview.StatePending || len(p.thumbKeys(late)) != 0 {
		t.Errorf("changed file: %q, %d thumbnails", n.ThumbState, len(p.thumbKeys(late)))
	}
	var nb int64
	if err := m.db.QueryRowContext(t.Context(), `SELECT not_before FROM preview_jobs WHERE node_id = ?`, late).Scan(&nb); err != nil || nb <= m.clock.Unix() {
		t.Errorf("changed file's job: not_before %d, %v", nb, err)
	}

	// Forgotten by a scan (gone from the disk): its thumbnails go too.
	if _, err := m.srv.q.MountIndexForget(t.Context(), store.MountIndexForgetParams{ID: real, RelPath: sql.NullString{String: "real.jpg", Valid: true}}); err != nil {
		t.Fatal(err)
	}
	m.srv.drainBlobDeletes(t.Context())
	for _, k := range keys {
		if p.objectExists(k) {
			t.Errorf("%s of a forgotten file still stored", k)
		}
	}
}
