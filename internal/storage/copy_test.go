package storage

import (
	"bytes"
	"context"
	"crypto/rand"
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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCopyPlan(t *testing.T) {
	t.Parallel()
	cases := []struct {
		size   int64
		server bool
		want   CopyMethod
	}{
		{0, true, CopyServer},
		{1, true, CopyServer},
		{5 << 30, true, CopyServer},
		{5<<30 + 1, true, CopyCompose},
		{10 << 30, true, CopyCompose},
		{1, false, CopyStream},
		{6 << 30, false, CopyStream},
	}
	for _, tc := range cases {
		if got := CopyPlan(tc.size, tc.server); got != tc.want {
			t.Errorf("CopyPlan(%d, %v) = %v, want %v", tc.size, tc.server, got, tc.want)
		}
	}
}

func newLocalStore(t *testing.T) (*Local, string) {
	t.Helper()
	root := t.TempDir()
	l, err := NewLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	return l, root
}

func putBytes(t *testing.T, s Storage, data []byte) string {
	t.Helper()
	key := uuid.NewString()
	if _, err := s.Put(t.Context(), key, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	return key
}

func readAll(t *testing.T, s Storage, key string) []byte {
	t.Helper()
	obj, err := s.Open(t.Context(), key)
	if err != nil {
		t.Fatalf("open %s: %v", key, err)
	}
	defer obj.Close() //nolint:errcheck // read only
	b, err := io.ReadAll(obj)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func tmpNames(t *testing.T, root string) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(root, "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

func TestLocalCopyIdentical(t *testing.T) {
	t.Parallel()
	l, root := newLocalStore(t)
	for _, size := range []int{0, 1, 3<<20 + 7} {
		data := make([]byte, size)
		_, _ = rand.Read(data)
		src := putBytes(t, l, data)
		dst := uuid.NewString()
		n, err := l.Copy(t.Context(), src, dst)
		if err != nil || n != int64(size) {
			t.Fatalf("Copy of %d bytes = %d, %v", size, n, err)
		}
		if got := readAll(t, l, dst); !bytes.Equal(got, data) {
			t.Errorf("copy of %d bytes differs from the source", size)
		}
		if got := readAll(t, l, src); !bytes.Equal(got, data) {
			t.Errorf("source of %d bytes changed", size)
		}
	}
	if names := tmpNames(t, root); len(names) != 0 {
		t.Errorf("tmp holds %v after the copies", names)
	}
}

func TestLocalCopyRefusesExisting(t *testing.T) {
	t.Parallel()
	l, root := newLocalStore(t)
	src := putBytes(t, l, []byte("new bytes"))
	dst := putBytes(t, l, []byte("old"))
	if _, err := l.Copy(t.Context(), src, dst); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("Copy onto an existing key = %v, want fs.ErrExist", err)
	}
	if got := readAll(t, l, dst); string(got) != "old" {
		t.Errorf("existing object = %q after a refused copy, want it intact", got)
	}
	if _, err := l.Copy(t.Context(), src, src); !errors.Is(err, fs.ErrExist) {
		t.Errorf("Copy onto itself = %v, want fs.ErrExist", err)
	}
	if names := tmpNames(t, root); len(names) != 0 {
		t.Errorf("tmp holds %v after refused copies", names)
	}
}

func TestLocalCopyMissingSource(t *testing.T) {
	t.Parallel()
	l, _ := newLocalStore(t)
	dst := uuid.NewString()
	if _, err := l.Copy(t.Context(), uuid.NewString(), dst); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Copy of a missing key = %v, want ErrNotFound", err)
	}
	if _, err := l.Stat(t.Context(), dst); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stat(dst) = %v after a failed copy, want ErrNotFound", err)
	}
	if _, err := l.Copy(t.Context(), "../x", dst); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("Copy of a bad key = %v, want ErrInvalidKey", err)
	}
}

// countdownCtx is live for its first n calls to Err, then cancelled: a copy
// cancelled half way, at a chunk boundary.
type countdownCtx struct {
	context.Context //nolint:containedctx // a test context
	left            atomic.Int32
	calls           atomic.Int32
}

func (c *countdownCtx) Err() error {
	c.calls.Add(1)
	if c.left.Add(-1) < 0 {
		return context.Canceled
	}
	return nil
}

// Not parallel: it changes localCopyChunk.
func TestLocalCopyCancelledHalfWay(t *testing.T) {
	l, root := newLocalStore(t)
	old := localCopyChunk
	localCopyChunk = 4096
	t.Cleanup(func() { localCopyChunk = old })
	data := make([]byte, 64<<10)
	_, _ = rand.Read(data)
	src := putBytes(t, l, data)
	dst := uuid.NewString()
	ctx := &countdownCtx{Context: t.Context()}
	ctx.left.Store(5)
	if _, err := l.Copy(ctx, src, dst); !errors.Is(err, context.Canceled) {
		t.Fatalf("Copy with a context cancelled half way = %v, want context.Canceled", err)
	}
	if c := ctx.calls.Load(); c != 6 {
		t.Errorf("the context was checked %d times, want 6 (5 chunks copied, then cancelled)", c)
	}
	if _, err := l.Stat(t.Context(), dst); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stat(dst) = %v after a cancelled copy, want ErrNotFound", err)
	}
	if names := tmpNames(t, root); len(names) != 0 {
		t.Errorf("tmp holds %v after a cancelled copy", names)
	}
}

// Not parallel: it replaces syncPath. The copy is synced before it gets
// its name: a power cut never leaves an object with missing bytes.
func TestLocalCopySyncsBeforePlacing(t *testing.T) {
	l, root := newLocalStore(t)
	src := putBytes(t, l, []byte("bytes to keep"))
	dst := uuid.NewString()
	dstPath, _ := l.path(dst)
	type call struct {
		path      string
		dstExists bool
	}
	var calls []call
	old := syncPath
	syncPath = func(p string) error {
		_, err := os.Lstat(dstPath)
		calls = append(calls, call{p, err == nil})
		return old(p)
	}
	t.Cleanup(func() { syncPath = old })
	if _, err := l.Copy(t.Context(), src, dst); err != nil {
		t.Fatal(err)
	}
	var fileSynced bool
	for _, c := range calls {
		if filepath.Dir(c.path) == filepath.Join(root, "tmp") {
			fileSynced = true
			if c.dstExists {
				t.Errorf("the copy was synced after it got its name")
			}
		}
	}
	if !fileSynced {
		t.Errorf("the copy's file was never synced (synced: %v)", calls)
	}
	if last := calls[len(calls)-1]; last.path != filepath.Dir(dstPath) && last.path != filepath.Dir(filepath.Dir(dstPath)) {
		t.Errorf("last sync = %s, want the folder of the copy", last.path)
	}
}

// plainStorage hides every method but Storage's: a storage that cannot
// copy by itself.
type plainStorage struct{ Storage }

func TestHolderCopy(t *testing.T) {
	t.Parallel()
	l, _ := newLocalStore(t)
	for _, tc := range []struct {
		name string
		s    Storage
	}{{"local", l}, {"no Copier", plainStorage{l}}} {
		h := NewHolder(tc.s, Status{})
		src := putBytes(t, h, []byte("holder bytes"))
		dst := uuid.NewString()
		if n, err := h.Copy(t.Context(), src, dst); err != nil || n != 12 {
			t.Fatalf("%s: Copy = %d, %v", tc.name, n, err)
		}
		if got := readAll(t, h, dst); string(got) != "holder bytes" {
			t.Errorf("%s: copy = %q", tc.name, got)
		}
		if _, err := h.Copy(t.Context(), src, dst); !errors.Is(err, fs.ErrExist) {
			t.Errorf("%s: Copy onto an existing key = %v, want fs.ErrExist", tc.name, err)
		}
		if _, err := h.Copy(t.Context(), uuid.NewString(), uuid.NewString()); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: Copy of a missing key = %v, want ErrNotFound", tc.name, err)
		}
	}
	h := NewHolder(Unavailable{State: StateKeysMissing}, Status{})
	if _, err := h.Copy(t.Context(), uuid.NewString(), uuid.NewString()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Copy on an unavailable storage = %v, want ErrUnavailable", err)
	}
}

// copyFake is an S3 service that answers what S3.Copy sends: HEAD, the
// copy requests (CopyObject, and the multipart upload of ComposeObject),
// and GET/PUT/DELETE for the copy that reads and writes. It counts them.
type copyFake struct {
	mu      sync.Mutex
	content map[string][]byte // small objects, by name
	sizes   map[string]int64  // objects only described (no bytes), by name
	// headFail answers a HEAD on these names with this status.
	headFail map[string]int
	// copyCode and copyErr, when set, answer every copy request.
	copyCode int
	copyErr  string
	// counts
	copies, partCopies, completes, gets, puts, deletes int
	putSizes                                           []int64
}

func newCopyFake() *copyFake {
	return &copyFake{content: map[string][]byte{}, sizes: map[string]int64{}, headFail: map[string]int{}}
}

func (f *copyFake) size(name string) (int64, bool) {
	if b, ok := f.content[name]; ok {
		return int64(len(b)), true
	}
	n, ok := f.sizes[name]
	return n, ok
}

func (f *copyFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// A PUT's body may come from a GET of this same service (the copy that
	// reads and writes): read it before taking the lock.
	var body int64
	if r.Method == http.MethodPut && r.Header.Get("X-Amz-Copy-Source") == "" {
		body, _ = io.Copy(io.Discard, r.Body)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	name := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/orrby-bucket"), "/")
	q := r.URL.Query()
	xml := func(code int, body string) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+body) //nolint:gosec // G705: a fake service's answer to a test
	}
	const date = "2026-12-11T10:00:00.000Z"
	copySrc := r.Header.Get("X-Amz-Copy-Source")
	switch {
	case name == "" && r.Method == http.MethodHead:
		w.WriteHeader(http.StatusOK)
	case name == "" && q.Has("uploads"):
		xml(200, `<ListMultipartUploadsResult><Bucket>orrby-bucket</Bucket><IsTruncated>false</IsTruncated></ListMultipartUploadsResult>`)
	case r.Method == http.MethodHead && f.headFail[name] != 0:
		w.WriteHeader(f.headFail[name])
	case r.Method == http.MethodHead:
		size, ok := f.size(name)
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.Header().Set("ETag", `"etag-`+name+`"`)
		w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPut && copySrc != "":
		if q.Has("partNumber") {
			f.partCopies++
		} else {
			f.copies++
		}
		if f.copyCode != 0 {
			xml(f.copyCode, `<Error><Code>`+f.copyErr+`</Code><Message>no</Message></Error>`)
			return
		}
		if q.Has("partNumber") {
			xml(200, `<CopyPartResult><LastModified>`+date+`</LastModified><ETag>"part"</ETag></CopyPartResult>`)
			return
		}
		src := strings.TrimPrefix(strings.TrimPrefix(copySrc, "/"), "orrby-bucket/")
		if b, ok := f.content[src]; ok {
			f.content[name] = bytes.Clone(b)
		} else {
			f.sizes[name] = f.sizes[src]
		}
		xml(200, `<CopyObjectResult><LastModified>`+date+`</LastModified><ETag>"copy"</ETag></CopyObjectResult>`)
	case r.Method == http.MethodPost && q.Has("uploads"):
		xml(200, `<InitiateMultipartUploadResult><Bucket>orrby-bucket</Bucket><Key>`+name+`</Key><UploadId>up-1</UploadId></InitiateMultipartUploadResult>`)
	case r.Method == http.MethodPost && q.Has("uploadId"):
		f.completes++
		_, _ = io.Copy(io.Discard, r.Body)
		xml(200, `<CompleteMultipartUploadResult><Bucket>orrby-bucket</Bucket><Key>`+name+`</Key><ETag>"done"</ETag></CompleteMultipartUploadResult>`)
	case r.Method == http.MethodDelete && q.Has("uploadId"):
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut:
		f.puts++
		n, _ := strconv.ParseInt(r.Header.Get("X-Amz-Decoded-Content-Length"), 10, 64)
		if n == 0 {
			n = body
		}
		f.putSizes = append(f.putSizes, n)
		f.sizes[name] = n
		w.Header().Set("ETag", `"put"`)
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodGet:
		f.gets++
		b, ok := f.content[name]
		if !ok {
			xml(404, `<Error><Code>NoSuchKey</Code><Message>no</Message></Error>`)
			return
		}
		var start, end int64 = 0, int64(len(b)) - 1
		if rg := r.Header.Get("Range"); rg != "" {
			_, _ = fmt.Sscanf(rg, "bytes=%d-%d", &start, &end)
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(b)))
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		w.Header().Set("ETag", `"etag-`+name+`"`)
		w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(b[start : end+1])
	case r.Method == http.MethodDelete:
		f.deletes++
		delete(f.content, name)
		delete(f.sizes, name)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

func newFakeS3Store(t *testing.T, f *copyFake) *S3 {
	t.Helper()
	ts := httptest.NewServer(f)
	t.Cleanup(ts.Close)
	s, err := NewS3(fakeConfig(ts.URL))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// One CopyObject up to 5 GiB, a copy in parts above: S3 refuses a
// CopyObject of a bigger source.
func TestS3CopyAroundFiveGiB(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		size             int64
		copies, complete int
		parts            bool
	}{
		{5 << 30, 1, 0, false},
		{5<<30 + 1, 0, 1, true},
	} {
		f := newCopyFake()
		s := newFakeS3Store(t, f)
		src, dst := uuid.NewString(), uuid.NewString()
		f.sizes[src] = tc.size
		n, err := s.Copy(t.Context(), src, dst)
		if err != nil || n != tc.size {
			t.Fatalf("Copy of %d bytes = %d, %v", tc.size, n, err)
		}
		f.mu.Lock()
		if f.copies != tc.copies || f.completes != tc.complete || (f.partCopies > 0) != tc.parts {
			t.Errorf("%d bytes: %d CopyObject, %d part copies, %d completes; want %d, parts %v, %d",
				tc.size, f.copies, f.partCopies, f.completes, tc.copies, tc.parts, tc.complete)
		}
		if f.gets != 0 || f.puts != 0 {
			t.Errorf("%d bytes: %d GET and %d PUT: the bytes went through Orrby", tc.size, f.gets, f.puts)
		}
		f.mu.Unlock()
	}
}

// A service without copies (NotImplemented) gets the bytes read and put
// back, and is not asked again.
func TestS3CopyFallsBackOnNotImplemented(t *testing.T) {
	t.Parallel()
	f := newCopyFake()
	f.copyCode, f.copyErr = http.StatusNotImplemented, "NotImplemented"
	s := newFakeS3Store(t, f)
	src := uuid.NewString()
	f.content[src] = []byte("hello")
	for i := range 2 {
		dst := uuid.NewString()
		n, err := s.Copy(t.Context(), src, dst)
		if err != nil || n != 5 {
			t.Fatalf("copy %d = %d, %v", i, n, err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.copies != 1 {
		t.Errorf("%d copy requests, want 1 (the service said NotImplemented once)", f.copies)
	}
	if f.gets != 2 || f.puts != 2 || f.putSizes[0] != 5 || f.putSizes[1] != 5 {
		t.Errorf("%d GET, %d PUT of %v; want 2 and 2 of 5 bytes", f.gets, f.puts, f.putSizes)
	}
}

// Any other refusal fails the copy: reading and putting the bytes would
// hide a service that is down or keys that may not copy.
func TestS3CopyNoFallbackOnOtherErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		code int
		err  string
	}{{http.StatusForbidden, "AccessDenied"}, {http.StatusBadRequest, "InvalidRequest"}} {
		f := newCopyFake()
		f.copyCode, f.copyErr = tc.code, tc.err
		s := newFakeS3Store(t, f)
		src, dst := uuid.NewString(), uuid.NewString()
		f.content[src] = []byte("hello")
		_, err := s.Copy(t.Context(), src, dst)
		if !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: Copy = %v, want ErrUnavailable", tc.err, err)
		}
		f.mu.Lock()
		if f.gets != 0 || f.puts != 0 {
			t.Errorf("%s: %d GET, %d PUT: fell back to reading the bytes", tc.err, f.gets, f.puts)
		}
		if _, ok := f.size(dst); ok {
			t.Errorf("%s: an object stays at dst after a failed copy", tc.err)
		}
		f.mu.Unlock()
		if s.noServerCopy.Load() {
			t.Errorf("%s: the S3 stopped copying by itself after a refusal", tc.err)
		}
	}
}

func TestS3CopyRefusesExisting(t *testing.T) {
	t.Parallel()
	f := newCopyFake()
	s := newFakeS3Store(t, f)
	src, dst := uuid.NewString(), uuid.NewString()
	f.content[src] = []byte("new")
	f.content[dst] = []byte("old")
	if _, err := s.Copy(t.Context(), src, dst); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("Copy onto an existing key = %v, want fs.ErrExist", err)
	}
	if _, err := s.Copy(t.Context(), uuid.NewString(), uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Errorf("Copy of a missing key = %v, want ErrNotFound", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.copies != 0 || string(f.content[dst]) != "old" {
		t.Errorf("%d copy requests, dst = %q; want none and dst intact", f.copies, f.content[dst])
	}
}

// A failed check of the copy's key (the service refuses the HEAD) never
// lets the copy through as if the key were free.
func TestS3CopyKeyCheckFails(t *testing.T) {
	t.Parallel()
	f := newCopyFake()
	s := newFakeS3Store(t, f)
	src, dst := uuid.NewString(), uuid.NewString()
	f.content[src] = []byte("hello")
	f.headFail[dst] = http.StatusForbidden
	if _, err := s.Copy(t.Context(), src, dst); err == nil {
		t.Fatal("Copy with a refused check of the copy's key succeeded")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.copies != 0 || f.puts != 0 {
		t.Errorf("%d copy requests and %d PUT after a refused check, want none", f.copies, f.puts)
	}
}
