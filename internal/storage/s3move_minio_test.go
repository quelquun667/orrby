package storage

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"

	"github.com/quelquun667/orrby/internal/secrets"
)

// The tests of the move of the storage (1.10.0) against the test MinIO,
// each in a bucket of its own named moteur1100-…, skipped without it.

func moveBucketConfig(t *testing.T) S3Config {
	t.Helper()
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := S3Config{
		Endpoint: endpoint, Bucket: "moteur1100-" + uuid.NewString()[:8], Prefix: "files/", PathStyle: true,
		AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")),
		SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY")),
	}
	admin := adminClient(t, cfg)
	if err := admin.MakeBucket(t.Context(), cfg.Bucket, minio.MakeBucketOptions{}); err != nil {
		t.Fatalf("make bucket: %v", err)
	}
	t.Cleanup(func() { removeBucket(admin, cfg.Bucket) })
	return cfg
}

// spyRT sees every request sent to the service.
type spyRT struct {
	rt   http.RoundTripper
	mu   sync.Mutex
	reqs []spyReq
}

type spyReq struct {
	method, path, query string
	md5                 bool
}

func (s *spyRT) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	s.reqs = append(s.reqs, spyReq{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Content-Md5") != ""})
	s.mu.Unlock()
	return s.rt.RoundTrip(r)
}

// writes returns the PUT and POST requests about key.
func (s *spyRT) writes(key string) []spyReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []spyReq
	for _, r := range s.reqs {
		if strings.HasSuffix(r.path, key) && (r.method == http.MethodPut || r.method == http.MethodPost) {
			out = append(out, r)
		}
	}
	return out
}

// TestS3PutChecked: objects of 1 KiB and 20 MiB (two parts) arrive whole,
// every part with its Content-MD5, the small one in a single PUT; a reader
// one byte short fails and leaves nothing.
func TestS3PutChecked(t *testing.T) {
	cfg := moveBucketConfig(t)
	spy := &spyRT{rt: s3Transport(false)}
	client, err := newS3Client(cfg, spy, 1)
	if err != nil {
		t.Fatal(err)
	}
	s := &S3{cfg: cfg, client: client, put: client.PutObject, sending: sendingFor(cfg)}
	ctx := t.Context()
	for _, size := range []int{1 << 10, 20 << 20} {
		data := make([]byte, size)
		_, _ = rand.Read(data)
		key := uuid.NewString()
		n, err := s.PutChecked(ctx, key, SizedReader(bytes.NewReader(data), int64(size)), int64(size))
		if err != nil || n != int64(size) {
			t.Fatalf("PutChecked of %d bytes: %d, %v", size, n, err)
		}
		writes := spy.writes(key)
		wantWrites := 1 // a single PUT: the size is known
		if size > 1<<10 {
			wantWrites = 4 // start, two parts, end
		}
		if len(writes) != wantWrites {
			t.Fatalf("%d bytes: %d writes %v, want %d", size, len(writes), writes, wantWrites)
		}
		for _, w := range writes {
			if w.method == http.MethodPut && !w.md5 {
				t.Fatalf("%d bytes: a PUT without Content-Md5: %v", size, w)
			}
		}
		obj, err := s.Open(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(obj)
		_ = obj.Close()
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("%d bytes: read back %d, %v", size, len(got), err)
		}
	}
	key := uuid.NewString()
	data := make([]byte, 1<<10)
	if _, err := s.PutChecked(ctx, key, SizedReader(bytes.NewReader(data[:len(data)-1]), int64(len(data))), int64(len(data))); err == nil {
		t.Fatal("a reader one byte short was stored")
	}
	if _, err := s.Stat(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the short object stayed: %v", err)
	}
	if _, uploads := leftovers(t, adminClient(t, cfg), cfg.Bucket); len(uploads) != 0 {
		t.Fatalf("uploads left: %v", uploads)
	}
}

// TestS3DeleteBatch: the keys given go, absent keys are no error, an
// object not named stays; a missing bucket is an error.
func TestS3DeleteBatch(t *testing.T) {
	cfg := moveBucketConfig(t)
	s, err := NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	var keys []string
	for range 30 {
		k := uuid.NewString()
		if _, err := s.Put(ctx, k, strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k)
	}
	del := append(append([]string(nil), keys[:25]...), uuid.NewString(), uuid.NewString())
	if err := s.DeleteBatch(ctx, del); err != nil {
		t.Fatal(err)
	}
	objects, _ := leftovers(t, adminClient(t, cfg), cfg.Bucket)
	if len(objects) != 5 {
		t.Fatalf("%d objects left, want 5: %v", len(objects), objects)
	}
	for _, k := range keys[25:] {
		if _, err := s.Stat(ctx, k); err != nil {
			t.Fatalf("%s not named, deleted: %v", k, err)
		}
	}
	gone := cfg
	gone.Bucket = "moteur1100-none-" + uuid.NewString()[:8]
	g, err := NewS3(gone)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.DeleteBatch(ctx, keys[:1]); err == nil {
		t.Fatal("a batch on a missing bucket succeeded")
	}
}

// TestS3ProbeThroughput: a rate, and nothing left in the bucket.
func TestS3ProbeThroughput(t *testing.T) {
	cfg := moveBucketConfig(t)
	rate, err := ProbeThroughput(t.Context(), cfg, 1<<20)
	if err != nil || rate <= 0 {
		t.Fatalf("rate %v, %v", rate, err)
	}
	objects, uploads := leftovers(t, adminClient(t, cfg), cfg.Bucket)
	if len(objects)+len(uploads) != 0 {
		t.Fatalf("the probe left %v %v", objects, uploads)
	}
}
