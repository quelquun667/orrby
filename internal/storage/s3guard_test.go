package storage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"

	"github.com/quelquun667/orrby/internal/netguard"
)

const guardKey = "0f0e0d0c-0b0a-4908-8706-050403020100"

// TestS3TransportGuards: the S3 transport ignores the environment's proxy
// and checks the address of every connection with netguard.
func TestS3TransportGuards(t *testing.T) {
	t.Parallel()
	for _, secure := range []bool{false, true} {
		tr := s3Transport(secure)
		if tr.Proxy != nil {
			t.Errorf("secure %v: the transport uses a proxy", secure)
		}
		start := time.Now()
		_, err := tr.DialContext(t.Context(), "tcp", "169.254.169.254:80")
		if !errors.Is(err, netguard.ErrBlocked) || time.Since(start) > time.Second {
			t.Errorf("secure %v: dial to the metadata service = %v after %v, want ErrBlocked at once", secure, err, time.Since(start))
		}
	}
}

// TestS3RedirectsAreNotFollowed: a service that redirects to a blocked
// address (here 127.0.0.1:<port> that the test's Control calls blocked)
// never gets it contacted: minio-go never follows a redirect, nor does the
// reach step, and a direct connection is refused by Control.
func TestS3RedirectsAreNotFollowed(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("X-Amz-Request-Id", "TARGET")
	}))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("X-Amz-Request-Id", "REDIRECT")
		w.Header().Set("Location", target.URL+r.URL.RequestURI())
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()
	blockedAddr := target.Listener.Addr().String()
	control := func(_, address string, _ syscall.RawConn) error {
		if address == blockedAddr {
			return netguard.ErrBlocked
		}
		return nil
	}
	rt := s3TransportWith(false, control)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Transport: rt}).Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, netguard.ErrBlocked) {
		t.Errorf("direct GET of the blocked address = %v, want ErrBlocked", err)
	}

	cfg := fakeConfig(redirector.URL)
	s, err := NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if s.client, err = newS3Client(cfg, rt, 1); err != nil {
		t.Fatal(err)
	}
	s.put = s.client.PutObject
	if _, err := s.Put(t.Context(), guardKey, strings.NewReader("data")); err == nil {
		t.Error("Put through a redirect succeeded")
	}
	if _, err := s.Stat(t.Context(), guardKey); err == nil {
		t.Error("Stat through a redirect succeeded")
	}
	if err := s.Delete(t.Context(), guardKey); err == nil {
		t.Error("Delete through a redirect succeeded")
	}
	// The reach step reads the redirect itself (it carries S3's header here)
	// and the signed steps fail on it: none goes to the target.
	rep := testS3(t.Context(), cfg, s3Probe{now: time.Now, rt: rt})
	for _, st := range rep.Steps[2:] {
		if st.Outcome == S3OK {
			t.Errorf("step through a redirect: %+v", st)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the redirect target was contacted %d times", n)
	}
}

// putRecorder is a fake S3 that records the requests of an abort
// (RemoveIncompleteUpload lists the uploads, then deletes them).
type putRecorder struct {
	mu   sync.Mutex
	reqs []string
}

func (p *putRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	p.mu.Lock()
	p.reqs = append(p.reqs, r.Method+" "+r.URL.RawQuery)
	p.mu.Unlock()
	w.Header().Set("X-Amz-Request-Id", "FAKE")
	switch {
	case r.Method == http.MethodGet && r.URL.Query().Has("uploads"):
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><ListMultipartUploadsResult><Bucket>orrby-bucket</Bucket><IsTruncated>false</IsTruncated></ListMultipartUploadsResult>`)
	case r.Method == http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (p *putRecorder) count(prefix string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, r := range p.reqs {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func newRecordedS3(t *testing.T) (*S3, *putRecorder) {
	t.Helper()
	rec := &putRecorder{}
	ts := httptest.NewServer(rec)
	t.Cleanup(ts.Close)
	s, err := NewS3(fakeConfig(ts.URL))
	if err != nil {
		t.Fatal(err)
	}
	return s, rec
}

// TestS3PutAbortsWhatItLeft: a Put that fails aborts its multipart upload
// itself, even when its context is cancelled (minio-go's own abort used
// that context and could not run).
func TestS3PutAbortsWhatItLeft(t *testing.T) {
	t.Parallel()
	for _, cancelled := range []bool{false, true} {
		s, rec := newRecordedS3(t)
		ctx, cancel := context.WithCancel(t.Context())
		s.put = func(context.Context, string, string, io.Reader, int64, minio.PutObjectOptions) (minio.UploadInfo, error) {
			if cancelled {
				cancel()
			}
			return minio.UploadInfo{}, minio.ErrorResponse{Code: "InternalError", StatusCode: 500}
		}
		if _, err := s.Put(ctx, guardKey, strings.NewReader("data")); err == nil {
			t.Fatalf("cancelled %v: Put succeeded", cancelled)
		}
		cancel()
		if rec.count("GET ") == 0 {
			t.Errorf("cancelled %v: the failed Put did not abort its upload (requests %v)", cancelled, rec.reqs)
		}
	}
}

// TestS3PutRefusesAShortObject: a service that stores fewer bytes than sent
// fails the Put, and the short object is deleted.
func TestS3PutRefusesAShortObject(t *testing.T) {
	t.Parallel()
	s, rec := newRecordedS3(t)
	s.put = func(_ context.Context, _, _ string, _ io.Reader, size int64, _ minio.PutObjectOptions) (minio.UploadInfo, error) {
		return minio.UploadInfo{Size: size - 1}, nil
	}
	if n, err := s.Put(t.Context(), guardKey, strings.NewReader("data")); err == nil {
		t.Errorf("Put of a short object = %d, nil; want an error", n)
	}
	if rec.count("DELETE") == 0 {
		t.Error("the short object was kept")
	}
}

// TestS3PutMarksItselfSending: a running Put is known to AbortStale, also
// to an S3 built after it on the same endpoint and bucket (Holder.Set after
// the keys are entered again).
func TestS3PutMarksItselfSending(t *testing.T) {
	t.Parallel()
	s, _ := newRecordedS3(t)
	name := s.cfg.Prefix + guardKey
	var during, duringNew bool
	s.put = func(_ context.Context, _, _ string, _ io.Reader, size int64, _ minio.PutObjectOptions) (minio.UploadInfo, error) {
		during = s.isSending(name)
		replaced, err := NewS3(s.cfg)
		if err != nil {
			return minio.UploadInfo{}, err
		}
		duringNew = replaced.isSending(name)
		return minio.UploadInfo{Size: size}, nil
	}
	if _, err := s.Put(t.Context(), guardKey, strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	if !during || !duringNew {
		t.Errorf("during the Put: sending %v, on the S3 that replaced it %v; want both true", during, duringNew)
	}
	if s.isSending(name) {
		t.Error("still sending after the Put")
	}
	other := fakeConfig(s.cfg.Endpoint)
	other.Bucket = "another-bucket"
	o, _ := NewS3(other)
	if o.sending == s.sending {
		t.Error("two buckets share their table")
	}
}

// TestS3ShortReadIsAnError: a body that ends before the object's size is
// an error, never a normal end of file (a truncated download would pass for
// complete).
func TestS3ShortReadIsAnError(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Amz-Request-Id", "FAKE")
		w.Header().Set("ETag", `"0123456789abcdef0123456789abcdef"`)
		w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", "10")
			return
		}
		w.Header().Set("Content-Length", "5")
		w.Header().Set("Content-Range", "bytes 0-4/10")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, "01234")
	}))
	defer ts.Close()
	s, err := NewS3(fakeConfig(ts.URL))
	if err != nil {
		t.Fatal(err)
	}
	obj, err := s.Open(t.Context(), guardKey)
	if err != nil {
		t.Fatal(err)
	}
	defer obj.Close() //nolint:errcheck // test
	got, err := io.ReadAll(obj)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("ReadAll of a short body = %q, %v; want io.ErrUnexpectedEOF", got, err)
	}
}

// lenReader claims a size without holding the bytes.
type lenReader struct{ n int64 }

func (l lenReader) Read([]byte) (int, error) { return 0, io.EOF }
func (l lenReader) Len() int                 { return int(l.n) }

// TestS3PartSize: parts grow past 156.25 GiB so a file fits in 10,000 of
// them; over 5 TiB, ErrTooLarge before anything is sent.
func TestS3PartSize(t *testing.T) {
	t.Parallel()
	const mib, gib = 1 << 20, 1 << 30
	for size, want := range map[int64]uint64{
		-1: 16 * mib, 0: 16 * mib, 100 * gib: 16 * mib, 16 * mib * s3MaxParts: 16 * mib,
		16*mib*s3MaxParts + 1: 17 * mib, 200 * gib: 21 * mib, S3MaxObjectSize: 525 * mib,
	} {
		got := s3PartSizeFor(size)
		if got != want || size > 0 && int64(got)*s3MaxParts < size { //nolint:gosec // small
			t.Errorf("s3PartSizeFor(%d) = %d MiB, want %d MiB", size, got/mib, want/mib)
		}
	}

	s, rec := newRecordedS3(t)
	var asked uint64
	s.put = func(_ context.Context, _, _ string, _ io.Reader, size int64, o minio.PutObjectOptions) (minio.UploadInfo, error) {
		asked = o.PartSize
		return minio.UploadInfo{Size: size}, nil
	}
	if _, err := s.Put(t.Context(), guardKey, lenReader{200 * gib}); err != nil || asked != 21*mib {
		t.Errorf("Put of 200 GiB: %v, part size %d MiB; want 21 MiB", err, asked/mib)
	}
	asked = 0
	if _, err := s.Put(t.Context(), guardKey, lenReader{S3MaxObjectSize + 1}); !errors.Is(err, ErrTooLarge) || asked != 0 {
		t.Errorf("Put over 5 TiB = %v (sent %v), want ErrTooLarge before sending", err, asked != 0)
	}
	if len(rec.reqs) != 0 {
		t.Errorf("requests: %v", rec.reqs)
	}
}

// TestS3RequestErrorsAreNotUnavailable: an argument the service refuses is
// not a service down (503 forever on every retry); too large is ErrTooLarge.
func TestS3RequestErrorsAreNotUnavailable(t *testing.T) {
	t.Parallel()
	s, _ := newRecordedS3(t)
	err := s.wrap(t.Context(), "put", minio.ErrorResponse{Code: "InvalidArgument", Message: "Part size * max_parts"})
	if err == nil || errors.Is(err, ErrUnavailable) {
		t.Errorf("InvalidArgument = %v, want an error that is not ErrUnavailable", err)
	}
	err = s.wrap(t.Context(), "put", minio.ErrorResponse{Code: "EntityTooLarge"})
	if !errors.Is(err, ErrTooLarge) || errors.Is(err, ErrUnavailable) {
		t.Errorf("EntityTooLarge = %v, want ErrTooLarge", err)
	}
	if err := s.wrap(t.Context(), "put", minio.ErrorResponse{Code: "SlowDown"}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("SlowDown = %v, want ErrUnavailable", err)
	}
}

func TestStaleUploadAge(t *testing.T) {
	t.Parallel()
	week := 7 * 24 * time.Hour
	for finish, want := range map[time.Duration]time.Duration{
		0: week, time.Hour: week, 30 * 24 * time.Hour: 30 * 24 * time.Hour,
	} {
		if got := StaleUploadAge(finish); got != want {
			t.Errorf("StaleUploadAge(%v) = %v, want %v", finish, got, want)
		}
	}
}
