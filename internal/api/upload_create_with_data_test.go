package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// createWithData sends a whole small file in its creation request
// (tus creation-with-upload), as the web client does for small files.
func (u *uploadEnv) createWithData(c *http.Cookie, data, meta string) *httptest.ResponseRecorder {
	u.t.Helper()
	return u.do(http.MethodPost, uploadBasePath, data, tusOpts(c,
		withHeader("Upload-Length", strconv.Itoa(len(data))),
		withHeader("Upload-Metadata", meta),
		withHeader("Content-Type", "application/offset+octet-stream"),
	)...)
}

func TestCreateWithDataFinishesInOneRequest(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	rec := u.createWithData(u.alexC, "hello", u.alexMeta("one-trip.txt"))
	wantStatus(t, rec, http.StatusCreated)
	if rec.Header().Get(headerNodeID) == "" {
		t.Fatalf("no %s on the creation that carried the whole file", headerNodeID)
	}
	if got := rec.Header().Get("Upload-Offset"); got != "5" {
		t.Errorf("Upload-Offset = %q, want 5", got)
	}
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Errorf("upload files left after the finish: %v", left)
	}
}

// A finish that fails without a refusal keeps the upload: the error then
// carries its Location, so the client finishes it with HEAD instead of
// sending the file again as a second upload.
func TestCreateWithDataKeptUploadGivesItsLocation(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	working := u.srv.storage
	u.srv.storage = &downStorage{Storage: working}
	rec := u.createWithData(u.alexC, "abc", u.alexMeta("down.txt"))
	wantError(t, rec, http.StatusServiceUnavailable, "storage_unavailable")
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, uploadBasePath) || len(loc) == len(uploadBasePath) {
		t.Fatalf("Location = %q, want the kept upload under %s", loc, uploadBasePath)
	}
	u.srv.storage = working
	head := u.head(u.alexC, loc)
	wantStatus(t, head, http.StatusOK)
	if head.Header().Get(headerNodeID) == "" {
		t.Errorf("the HEAD that finished the kept upload gave no %s", headerNodeID)
	}
}

// A refusal deletes the upload: no Location to come back to.
func TestCreateWithDataRefusedGivesNoLocation(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	rec := u.createWithData(u.alexC, "abc", u.alexMeta("bad/name.txt"))
	if rec.Code < http.StatusBadRequest {
		t.Fatalf("status = %d, want a refusal", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Errorf("Location = %q on a refusal, want none", loc)
	}
}

// leavingBody gives the first bytes of a request body, then leaves: it cancels
// the request, as a browser does when the person cancels the upload, and fails.
type leavingBody struct {
	first  string
	cancel context.CancelFunc
	read   bool
}

func (b *leavingBody) Read(p []byte) (int, error) {
	if !b.read {
		b.read = true
		return copy(p, b.first), nil
	}
	b.cancel()
	return 0, io.ErrUnexpectedEOF
}

// A client that leaves while the file is on its way in the creation request
// leaves nothing in the upload folder or in the index of uploads.
func TestCreateWithDataLeftHalfwayLeavesNothing(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	leave := func(r *http.Request) {
		r.Body = &leavingBody{first: "he", cancel: cancel}
		*r = *r.WithContext(ctx)
	}
	u.do(http.MethodPost, uploadBasePath, nil, tusOpts(u.alexC,
		withHeader("Upload-Length", "5000"),
		withHeader("Upload-Metadata", u.alexMeta("half.txt")),
		withHeader("Content-Type", "application/offset+octet-stream"),
		leave,
	)...)
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Errorf("upload files left after the client left: %v", left)
	}
	u.srv.uploads.mu.Lock()
	n := len(u.srv.uploads.pending)
	u.srv.uploads.mu.Unlock()
	if n != 0 {
		t.Errorf("%d uploads still in the index, want 0", n)
	}
}

func (b *leavingBody) Close() error { return nil }

// leaveOnAnswer cancels the request as soon as its status is written: a
// client that got the answer, then left before the request ended.
type leaveOnAnswer struct {
	http.ResponseWriter
	leave context.CancelFunc
}

func (w leaveOnAnswer) WriteHeader(code int) {
	w.ResponseWriter.WriteHeader(code)
	w.leave()
}

// A creation without bytes gives its Location before it ends: a client that
// leaves right after it keeps its upload, and sends the file to it.
func TestCreateWithoutDataKeptWhenTheClientLeavesAfterItsLocation(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, uploadBasePath, nil)
	r.Header.Set("Origin", testOrigin)
	for _, opt := range tusOpts(u.alexC,
		withHeader("Upload-Length", "4"),
		withHeader("Upload-Metadata", u.alexMeta("later.txt")),
	) {
		opt(r)
	}
	rec := httptest.NewRecorder()
	u.h.ServeHTTP(leaveOnAnswer{ResponseWriter: rec, leave: cancel}, r)
	wantStatus(t, rec, http.StatusCreated)
	if ctx.Err() == nil {
		t.Fatal("the client did not leave")
	}
	p := u.patch(u.alexC, rec.Header().Get("Location"), 0, "abcd")
	wantStatus(t, p, http.StatusNoContent)
	if p.Header().Get(headerNodeID) == "" {
		t.Errorf("the PATCH after the creation gave no %s", headerNodeID)
	}
}

// shortBody gives its bytes, then fails as a cut line does, while the
// request itself stays.
type shortBody struct {
	data string
	done bool
}

func (b *shortBody) Read(p []byte) (int, error) {
	if !b.done {
		b.done = true
		return copy(p, b.data), nil
	}
	return 0, io.ErrUnexpectedEOF
}

func (b *shortBody) Close() error { return nil }

// A creation whose body stops short keeps a partial upload and gives its
// Location: HEAD tells its offset, a PATCH sends the rest, one node.
func TestCreateWithDataCutShortIsResumedFromItsOffset(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	rec := u.do(http.MethodPost, uploadBasePath, nil, tusOpts(u.alexC,
		withHeader("Upload-Length", "5"),
		withHeader("Upload-Metadata", u.alexMeta("cut.txt")),
		withHeader("Content-Type", "application/offset+octet-stream"),
		func(r *http.Request) { r.Body = &shortBody{data: "abc"}; r.ContentLength = 5 },
	)...)
	t.Logf("creation cut short: status %d", rec.Code)
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, uploadBasePath) || len(loc) == len(uploadBasePath) {
		t.Fatalf("status %d, Location %q: want the partial upload's", rec.Code, loc)
	}
	head := u.head(u.alexC, loc)
	wantStatus(t, head, http.StatusOK)
	if off := head.Header().Get("Upload-Offset"); off != "3" {
		t.Fatalf("Upload-Offset = %q, want 3", off)
	}
	p := u.patch(u.alexC, loc, 3, "de")
	wantStatus(t, p, http.StatusNoContent)
	if p.Header().Get(headerNodeID) == "" {
		t.Errorf("the PATCH that ended the upload gave no %s", headerNodeID)
	}
	var n int
	if err := u.db.QueryRowContext(t.Context(), `SELECT count(*) FROM nodes WHERE name = 'cut.txt'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("%d nodes, want 1", n)
	}
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Errorf("upload files left: %v", left)
	}
}

// keptCreation sends a whole file in its creation while the storage is down:
// the upload is kept, and the error gives its Location. It returns it with
// the working storage, to put back.
func (u *uploadEnv) keptCreation(name, data string) (string, storage.Storage) {
	u.t.Helper()
	working := u.srv.storage
	u.srv.storage = &downStorage{Storage: working}
	rec := u.createWithData(u.alexC, data, u.alexMeta(name))
	wantError(u.t, rec, http.StatusServiceUnavailable, "storage_unavailable")
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, uploadBasePath) || len(loc) == len(uploadBasePath) {
		u.t.Fatalf("Location = %q, want the kept upload's", loc)
	}
	return loc, working
}

// A kept upload its client never takes back goes with the uploads that
// received nothing for a day, and stops counting in the quota. A complete
// upload sent by PATCH whose finish failed stays kept for days, as before.
func TestCreateWithDataKeptNeverTakenBackIsCleanedAfterADay(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	u.exec(`UPDATE users SET quota_bytes = 10 WHERE id = ?`, u.alex.ID)
	loc, working := u.keptCreation("kept.txt", "abcdef") // 6 of the 10 bytes
	patched := u.mustCreate(u.alexC, 3, u.alexMeta("patched.txt"))
	u.srv.storage = &downStorage{Storage: working}
	wantError(t, u.patch(u.alexC, patched, 0, "abc"), http.StatusServiceUnavailable, "storage_unavailable")
	u.srv.storage = working
	cleanAt := func(age time.Duration) {
		at := u.clock.Add(-age)
		u.setUploadTimes(loc, at, at)
		u.setUploadTimes(patched, at, at)
		u.srv.CleanUploadsOnce(t.Context(), 24*time.Hour)
	}
	kept := func(loc string) bool {
		_, err := os.Stat(filepath.Join(u.srv.uploadDir, strings.TrimPrefix(loc, uploadBasePath)+".info"))
		return err == nil
	}
	cleanAt(23 * time.Hour)
	if !kept(loc) || !kept(patched) {
		t.Fatalf("after 23 hours: kept upload there %v, patched one %v; want both", kept(loc), kept(patched))
	}
	cleanAt(25 * time.Hour)
	if kept(loc) || !kept(patched) {
		t.Fatalf("after 25 hours: kept upload there %v, patched one %v; want the patched one only", kept(loc), kept(patched))
	}
	// 3 bytes held by the patched upload: the kept one's 6 are free again.
	u.mustCreate(u.alexC, 7, u.alexMeta("after.bin"))
	head := u.head(u.alexC, patched)
	wantStatus(t, head, http.StatusOK)
	if head.Header().Get(headerNodeID) == "" {
		t.Errorf("the patched upload was not kept: no %s", headerNodeID)
	}
}

// countedBody counts the bytes read from a request body.
type countedBody struct {
	r io.Reader
	n *atomic.Int64
}

func (b countedBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.n.Add(int64(n))
	return n, err
}

func (b countedBody) Close() error { return nil }

// The quota and the name are checked before a single byte of the file in a
// creation is read.
func TestCreateWithDataRefusedBeforeAnyByte(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	u.exec(`UPDATE users SET quota_bytes = 100 WHERE id = ?`, u.alex.ID)
	var read atomic.Int64
	rec := u.do(http.MethodPost, uploadBasePath, nil, tusOpts(u.alexC,
		withHeader("Upload-Length", "150"),
		withHeader("Upload-Metadata", u.alexMeta("big.bin")),
		withHeader("Content-Type", "application/offset+octet-stream"),
		func(r *http.Request) {
			r.Body = countedBody{strings.NewReader(strings.Repeat("x", 150)), &read}
			r.ContentLength = 150
		},
	)...)
	wantError(t, rec, http.StatusRequestEntityTooLarge, "quota_exceeded")
	if read.Load() != 0 {
		t.Errorf("%d bytes read before the quota refusal", read.Load())
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Errorf("Location %q on a quota refusal", loc)
	}
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Errorf("upload files left: %v", left)
	}
	read.Store(0)
	rec = u.do(http.MethodPost, uploadBasePath, nil, tusOpts(u.alexC,
		withHeader("Upload-Length", "3"),
		withHeader("Upload-Metadata", u.alexMeta("a/b.txt")),
		withHeader("Content-Type", "application/offset+octet-stream"),
		func(r *http.Request) { r.Body = countedBody{strings.NewReader("abc"), &read}; r.ContentLength = 3 },
	)...)
	if rec.Code < http.StatusBadRequest || read.Load() != 0 {
		t.Errorf("bad name: status %d, %d bytes read", rec.Code, read.Load())
	}
}

// Only its creator takes a kept upload back.
func TestCreateWithDataKeptUploadOnlyForItsOwner(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	loc, working := u.keptCreation("k.txt", "abc")
	u.srv.storage = working
	wantStatus(t, u.head(u.adminC, loc), http.StatusNotFound)
	wantStatus(t, u.patch(u.adminC, loc, 3, ""), http.StatusNotFound)
	wantStatus(t, u.do(http.MethodDelete, loc, nil, tusOpts(u.adminC)...), http.StatusNotFound)
	h := u.head(u.alexC, loc)
	wantStatus(t, h, http.StatusOK)
	if h.Header().Get(headerNodeID) == "" {
		t.Fatalf("the owner's HEAD gave no %s", headerNodeID)
	}
}

// A kept upload counts once in the quota, kept or taken back.
func TestCreateWithDataKeptUploadCountsOnce(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	u.exec(`UPDATE users SET quota_bytes = 10 WHERE id = ?`, u.alex.ID)
	loc, working := u.keptCreation("k.txt", "abcdef")
	wantError(t, u.create(u.alexC, 5, u.alexMeta("x.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	u.srv.storage = working
	h1 := u.head(u.alexC, loc)
	wantStatus(t, h1, http.StatusOK)
	h2 := u.head(u.alexC, loc)
	wantStatus(t, h2, http.StatusOK)
	if a, b := h1.Header().Get(headerNodeID), h2.Header().Get(headerNodeID); a == "" || a != b {
		t.Fatalf("node ids %q then %q, want the same one", a, b)
	}
	u.mustCreate(u.alexC, 4, u.alexMeta("y.bin"))
	wantError(t, u.create(u.alexC, 1, u.alexMeta("z.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	var n int
	if err := u.db.QueryRowContext(t.Context(), `SELECT count(*) FROM nodes WHERE name = 'k.txt'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("%d nodes for the kept file, want 1", n)
	}
}

// gateStorage holds the first Put until release is closed.
type gateStorage struct {
	storage.Storage
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

func (g *gateStorage) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	g.once.Do(func() { close(g.entered) })
	<-g.release
	return g.Storage.Put(ctx, key, r)
}

// A DELETE while the last PATCH finishes, or after it, answers 404; the file
// is whole, and HEAD on the same address tells its node, so the client can
// tell a finished upload from a cancelled one.
func TestUploadDeleteDuringTheFinishThenHeadTellsTheNode(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	loc := u.mustCreate(u.alexC, 3, u.alexMeta("race.txt"))
	g := &gateStorage{Storage: u.srv.storage, entered: make(chan struct{}), release: make(chan struct{})}
	u.srv.storage = g
	var recP, recD *httptest.ResponseRecorder
	var wg sync.WaitGroup
	wg.Go(func() { recP = u.patch(u.alexC, loc, 0, "abc") })
	<-g.entered
	wg.Go(func() { recD = u.do(http.MethodDelete, loc, nil, tusOpts(u.alexC)...) })
	// Gives the DELETE time to wait for the upload's lock; a slower one
	// comes after the finish, which this test checks too.
	time.Sleep(300 * time.Millisecond)
	close(g.release)
	wg.Wait()
	wantStatus(t, recP, http.StatusNoContent)
	nodeID := recP.Header().Get(headerNodeID)
	if nodeID == "" {
		t.Fatalf("the PATCH gave no %s", headerNodeID)
	}
	wantStatus(t, recD, http.StatusNotFound)
	wantStatus(t, u.do(http.MethodDelete, loc, nil, tusOpts(u.alexC)...), http.StatusNotFound)
	head := u.head(u.alexC, loc)
	wantStatus(t, head, http.StatusOK)
	if got := head.Header().Get(headerNodeID); got != nodeID {
		t.Errorf("HEAD after the DELETE: %s %q, want %q", headerNodeID, got, nodeID)
	}
	var n int
	if err := u.db.QueryRowContext(t.Context(), `SELECT count(*) FROM nodes WHERE name = 'race.txt' AND id = ?`, nodeID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("%d nodes %s, want 1", n, nodeID)
	}
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Errorf("upload files left: %v", left)
	}
}

// Ten creations with the file at a time, for two people: each file once,
// nothing left behind.
func TestCreateWithDataManyAtOnceForTwoPeople(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	codes := make([]int, 40)
	var wg sync.WaitGroup
	for i := range codes {
		name := "p" + strconv.Itoa(i) + ".txt"
		c, meta := u.alexC, u.alexMeta(name)
		if i%2 == 1 {
			c, meta = u.adminC, tusMeta("spaceId", strconv.FormatInt(u.adminSpace, 10), "filename", name)
		}
		wg.Go(func() { codes[i] = u.createWithData(c, strings.Repeat("d", 2048), meta).Code })
		if i%10 == 9 {
			wg.Wait()
		}
	}
	wg.Wait()
	for i, c := range codes {
		if c != http.StatusCreated {
			t.Errorf("upload %d: status %d", i, c)
		}
	}
	var n int
	if err := u.db.QueryRowContext(t.Context(), `SELECT count(*) FROM nodes WHERE name LIKE 'p%.txt'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != len(codes) {
		t.Errorf("%d nodes, want %d", n, len(codes))
	}
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Errorf("upload files left: %v", left)
	}
}
