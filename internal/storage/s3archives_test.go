package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/minio/minio-go/v7"
)

// These tests run without an S3 service: fakeArchives answers what a
// service answers in each case. s3archives_minio_test.go runs on MinIO.

const fakeETag = "0123456789abcdef0123456789abcdef"

// fakeArchives is a fake S3 for S3Archives: a listing, one object, and the
// answer set for each kind of request (zero: success).
type fakeArchives struct {
	keys       []string // the listing's objects
	folders    []string // the listing's common prefixes
	body       string
	etag       string // "" is fakeETag
	ignoreRng  bool   // answer 200 and the whole object to a Range
	headSize   int    // the size a HEAD gives; -1: len(body)
	getAnswer  fakeAnswer
	delAnswer  fakeAnswer
	mu         sync.Mutex
	reqs       []string
	lastHeader http.Header
}

func (f *fakeArchives) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	f.mu.Lock()
	f.reqs = append(f.reqs, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	f.lastHeader = r.Header.Clone()
	f.mu.Unlock()
	w.Header().Set("X-Amz-Request-Id", "FAKE")
	etag := f.etag
	if etag == "" {
		etag = fakeETag
	}
	var a fakeAnswer
	switch {
	case r.Method == http.MethodGet && r.URL.Query().Has("list-type"):
		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>orrby-bucket</Name><IsTruncated>false</IsTruncated>`)
		for _, k := range f.keys {
			fmt.Fprintf(&b, `<Contents><Key>%s</Key><Size>7</Size><ETag>&quot;%s&quot;</ETag><LastModified>2026-12-01T03:00:00.000Z</LastModified></Contents>`, k, fakeETag)
		}
		for _, p := range f.folders {
			fmt.Fprintf(&b, `<CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes>`, p)
		}
		b.WriteString(`</ListBucketResult>`)
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, b.String())
		return
	case r.Method == http.MethodGet && r.URL.Query().Has("uploads"):
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><ListMultipartUploadsResult><Bucket>orrby-bucket</Bucket><IsTruncated>false</IsTruncated></ListMultipartUploadsResult>`)
		return
	case r.Method == http.MethodHead:
		size := f.headSize
		if size < 0 {
			size = len(f.body)
		}
		w.Header().Set("ETag", `"`+etag+`"`)
		w.Header().Set("Content-Length", fmt.Sprint(size))
		w.Header().Set("Last-Modified", "Tue, 01 Dec 2026 03:00:00 GMT")
		return
	case r.Method == http.MethodGet:
		if a = f.getAnswer; a.status == 0 {
			body := f.body
			w.Header().Set("ETag", `"`+etag+`"`)
			w.Header().Set("Last-Modified", "Tue, 01 Dec 2026 03:00:00 GMT")
			var from int
			if rng := r.Header.Get("Range"); rng != "" && !f.ignoreRng {
				_, _ = fmt.Sscanf(rng, "bytes=%d-", &from)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, len(body)-1, len(body)))
				w.Header().Set("Content-Length", fmt.Sprint(len(body)-from))
				w.WriteHeader(http.StatusPartialContent)
			}
			_, _ = io.WriteString(w, body[from:])
			return
		}
	case r.Method == http.MethodDelete:
		if a = f.delAnswer; a.status == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(a.status)
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>fake</Message><RequestId>FAKE</RequestId></Error>`, a.code)
}

func (f *fakeArchives) count(part string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.reqs {
		if strings.Contains(r, part) {
			n++
		}
	}
	return n
}

func newFakeArchives(t *testing.T, f *fakeArchives) *S3Archives {
	t.Helper()
	ts := httptest.NewServer(f)
	t.Cleanup(ts.Close)
	cfg := fakeConfig(ts.URL)
	cfg.Prefix = "orrby-backups/"
	a, err := NewS3Archives(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

const archiveA = "orrby-backup-20261201T030000Z.orrby"

func TestValidArchiveName(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{
		archiveA: true, "manual.orrby": true, "été 2026.orrby": true, strings.Repeat("a", 249) + ".orrby": true,
		strings.Repeat("a", 250) + ".orrby": false, ".orrby": false, ".hidden.orrby": false, "": false,
		"a.orrby.tmp": false, "a.ORRBY": false, "dir/a.orrby": false, `dir\a.orrby`: false, "../a.orrby": false,
		"a\x00.orrby": false, "a\n.orrby": false, "a\u0085.orrby": false, "a\xff.orrby": false, "a.txt": false,
	} {
		if got := ValidArchiveName(name); got != want {
			t.Errorf("ValidArchiveName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestPrefixesOverlap(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"orrby/", "orrby/", true}, {"orrby/", "orrby/backups/", true}, {"orrby/backups/", "orrby", true},
		{"", "orrby-backups/", true}, {"orrby-backups/", "", true}, {"", "", true}, {" /orrby/ ", "orrby/x/", true},
		{"orrby/", "orrby-backups/", false}, {"files/", "backups/", false}, {"a/b/", "a/c/", false},
	} {
		if got := PrefixesOverlap(c.a, c.b); got != c.want {
			t.Errorf("PrefixesOverlap(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestS3Identity(t *testing.T) {
	t.Parallel()
	got := S3Config{Endpoint: " HTTPS://S3.Example.COM:9000/ ", Bucket: "b", Prefix: "/orrby/files"}.Identity()
	want := S3Identity{Endpoint: "https://s3.example.com:9000", Bucket: "b", Prefix: "orrby/files/"}
	if got != want {
		t.Errorf("Identity = %+v, want %+v", got, want)
	}
	if a, b := (S3Config{Endpoint: "http://minio:9000"}).Identity(), (S3Config{Endpoint: "http://MINIO:9000/"}).Identity(); a != b {
		t.Errorf("%+v != %+v", a, b)
	}
}

// TestS3ArchivesListIsFlat: the listing asks for one level (a delimiter)
// and keeps only plain archive names: no folder, no deeper name a service
// sent anyway, no hidden name, nothing outside the prefix; limit cuts it.
func TestS3ArchivesListIsFlat(t *testing.T) {
	t.Parallel()
	f := &fakeArchives{
		keys: []string{
			"orrby-backups/" + archiveA, "orrby-backups/manual.orrby", "orrby-backups/notes.txt",
			"orrby-backups/.hidden.orrby", "orrby-backups/sub/deep.orrby", "elsewhere.orrby",
			"orrby-backups/orrby-backup-20261202T030000Z.orrby",
		},
		folders: []string{"orrby-backups/sub/"},
	}
	a := newFakeArchives(t, f)
	objs, truncated, err := a.List(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, o := range objs {
		names = append(names, o.Name)
		if o.Size != 7 || o.ETag != fakeETag || o.ModTime.IsZero() {
			t.Errorf("object %+v", o)
		}
	}
	if want := []string{archiveA, "manual.orrby", "orrby-backup-20261202T030000Z.orrby"}; !slices.Equal(names, want) || truncated {
		t.Errorf("List = %v, %v; want %v, false", names, truncated, want)
	}
	if !strings.Contains(f.reqs[0], "delimiter=%2F") || !strings.Contains(f.reqs[0], "prefix=orrby-backups%2F") {
		t.Errorf("the listing is not one level under the prefix: %s", f.reqs[0])
	}
	objs, truncated, err = a.List(t.Context(), 2)
	if err != nil || len(objs) != 2 || !truncated {
		t.Errorf("List(2) = %d objects, %v, %v; want 2, true", len(objs), truncated, err)
	}
	if _, truncated, _ = a.List(t.Context(), 3); truncated {
		t.Error("List(3) of 3 says truncated")
	}
}

// TestS3ArchivesRangeIgnored: from an offset above 0, a 200 with the whole
// object (Range ignored) is refused; at 0 it is the normal answer.
func TestS3ArchivesRangeIgnored(t *testing.T) {
	t.Parallel()
	f := &fakeArchives{body: "0123456789", ignoreRng: true}
	a := newFakeArchives(t, f)
	if body, err := a.OpenAt(t.Context(), archiveA, 4, fakeETag); err == nil {
		_ = body.Close()
		t.Fatal("OpenAt took a 200 to a Range")
	} else if S3Reason(err) != S3ReasonNotS3 || !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v (reason %q); want an S3Error not_s3", err, S3Reason(err))
	}
	body, err := a.OpenAt(t.Context(), archiveA, 0, fakeETag)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(body)
	_ = body.Close()
	if string(b) != "0123456789" {
		t.Errorf("read %q", b)
	}
	f.ignoreRng = false
	body, err = a.OpenAt(t.Context(), archiveA, 4, `"`+fakeETag+`"`)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(body)
	_ = body.Close()
	if string(b) != "456789" || f.lastHeader.Get("Range") != "bytes=4-" || f.lastHeader.Get("If-Match") != `"`+fakeETag+`"` {
		t.Errorf("read %q with Range %q, If-Match %q", b, f.lastHeader.Get("Range"), f.lastHeader.Get("If-Match"))
	}
}

// TestS3ArchivesIfMatch: a 412, or an answer with another ETag (If-Match
// ignored), is ErrArchiveChanged; OpenAt never goes without an ETag.
func TestS3ArchivesIfMatch(t *testing.T) {
	t.Parallel()
	f := &fakeArchives{body: "0123456789", getAnswer: fakeAnswer{http.StatusPreconditionFailed, "PreconditionFailed"}}
	a := newFakeArchives(t, f)
	if _, err := a.OpenAt(t.Context(), archiveA, 3, fakeETag); !errors.Is(err, ErrArchiveChanged) {
		t.Errorf("412: err = %v, want ErrArchiveChanged", err)
	}
	f.getAnswer = fakeAnswer{}
	f.etag = "ffffffffffffffffffffffffffffffff"
	if _, err := a.OpenAt(t.Context(), archiveA, 3, fakeETag); !errors.Is(err, ErrArchiveChanged) {
		t.Errorf("another ETag: err = %v, want ErrArchiveChanged", err)
	}
	if _, err := a.OpenAt(t.Context(), archiveA, 0, ""); err == nil {
		t.Error("OpenAt without an ETag succeeded")
	}
	if _, err := a.OpenAt(t.Context(), "../x.orrby", 0, fakeETag); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("a path: err = %v", err)
	}
}

// TestS3ArchivesRemoveRefused: the provider's refusal is ErrRemoveRefused,
// not "unavailable"; a service down is not a refusal; a missing object is
// success.
func TestS3ArchivesRemoveRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		answer  fakeAnswer
		refused bool
		ok      bool
	}{
		{fakeAnswer{http.StatusForbidden, "AccessDenied"}, true, false},
		{fakeAnswer{http.StatusBadRequest, "ObjectLocked"}, true, false},
		{fakeAnswer{http.StatusServiceUnavailable, "ServiceUnavailable"}, false, false},
		{fakeAnswer{http.StatusForbidden, "InvalidAccessKeyId"}, false, false},
		{fakeAnswer{http.StatusNotFound, "NoSuchKey"}, false, true},
		{fakeAnswer{}, false, true},
	} {
		a := newFakeArchives(t, &fakeArchives{delAnswer: c.answer})
		err := a.Remove(t.Context(), archiveA)
		switch {
		case c.ok && err != nil, !c.ok && err == nil:
			t.Errorf("%s: err = %v", c.answer.code, err)
		case errors.Is(err, ErrRemoveRefused) != c.refused:
			t.Errorf("%s: err = %v, refused want %v", c.answer.code, err, c.refused)
		case err != nil && !c.refused && !errors.Is(err, ErrUnavailable):
			t.Errorf("%s: err = %v, want unavailable", c.answer.code, err)
		}
	}
}

// TestS3ArchivesPutShortObject: an object the bucket holds with another
// size than sent is removed, and Put fails with ErrArchiveSize.
func TestS3ArchivesPutShortObject(t *testing.T) {
	t.Parallel()
	f := &fakeArchives{headSize: 9}
	a := newFakeArchives(t, f)
	a.put = func(context.Context, string, string, io.Reader, int64, minio.PutObjectOptions) (minio.UploadInfo, error) {
		return minio.UploadInfo{Size: 10}, nil
	}
	file := tempArchive(t, 10)
	if err := a.Put(t.Context(), archiveA, file, 10, nil); !errors.Is(err, ErrArchiveSize) {
		t.Fatalf("Put = %v, want ErrArchiveSize", err)
	}
	if f.count("DELETE /orrby-bucket/orrby-backups/"+archiveA) != 1 {
		t.Errorf("the short object was kept: %v", f.reqs)
	}
	f.headSize = 10
	if err := a.Put(t.Context(), archiveA, file, 10, nil); err != nil {
		t.Errorf("Put of the right size = %v", err)
	}
}

// TestS3ArchivesPutFromTheStart: Put sends the file from its first byte,
// whatever its position (a file read before, a second Put of it).
func TestS3ArchivesPutFromTheStart(t *testing.T) {
	t.Parallel()
	f := &fakeArchives{headSize: 10}
	a := newFakeArchives(t, f)
	var got [][]byte
	a.put = func(_ context.Context, _, _ string, r io.Reader, _ int64, _ minio.PutObjectOptions) (minio.UploadInfo, error) {
		b, err := io.ReadAll(r)
		got = append(got, b)
		return minio.UploadInfo{Size: int64(len(b))}, err
	}
	file := tempArchive(t, 10)
	want, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Seek(0, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := a.Put(t.Context(), archiveA, file, 10, nil); err != nil {
			t.Fatal(err)
		}
	}
	for i, b := range got {
		if !bytes.Equal(b, want) {
			t.Errorf("Put %d sent %q, want the whole file %q", i+1, b, want)
		}
	}
}

// TestS3ArchivesPutAborts: a failed Put aborts its multipart upload, even
// with its context cancelled.
func TestS3ArchivesPutAborts(t *testing.T) {
	t.Parallel()
	f := &fakeArchives{headSize: -1}
	a := newFakeArchives(t, f)
	ctx, cancel := context.WithCancel(t.Context())
	a.put = func(context.Context, string, string, io.Reader, int64, minio.PutObjectOptions) (minio.UploadInfo, error) {
		cancel()
		return minio.UploadInfo{}, minio.ErrorResponse{Code: "InternalError", StatusCode: 500}
	}
	if err := a.Put(ctx, archiveA, tempArchive(t, 10), 10, nil); err == nil {
		t.Fatal("Put succeeded")
	}
	if f.count("uploads") == 0 {
		t.Errorf("the failed Put did not abort its upload: %v", f.reqs)
	}
}

// TestS3ArchivesNoRedirect: S3Archives goes by s3Transport: a redirect is
// never followed.
func TestS3ArchivesNoRedirect(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", target.URL+r.URL.RequestURI())
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()
	a, err := NewS3Archives(fakeConfig(redirector.URL))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.List(t.Context(), 0); err == nil {
		t.Error("List through a redirect succeeded")
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the redirect target was contacted %d times", n)
	}
}

func TestS3Reason(t *testing.T) {
	t.Parallel()
	if r := S3Reason(nil); r != "" {
		t.Errorf("nil: %q", r)
	}
	if r := S3Reason(fmt.Errorf("x: %w", &S3Error{Reason: S3ReasonDenied})); r != S3ReasonDenied {
		t.Errorf("wrapped S3Error: %q", r)
	}
	if r := S3Reason(minio.ErrorResponse{Code: "SignatureDoesNotMatch"}); r != S3ReasonSignature {
		t.Errorf("minio error: %q", r)
	}
	if r := S3Reason(errors.New("boom")); r != S3ReasonOther {
		t.Errorf("other: %q", r)
	}
}

func tempArchive(t *testing.T, size int) *os.File {
	t.Helper()
	p := filepath.Join(t.TempDir(), archiveA)
	if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}
