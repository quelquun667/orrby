package api

import (
	"archive/zip"
	"bytes"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/archive"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// requestLog counts the requests that go through a proxy, by method.
type requestLog struct {
	mu   sync.Mutex
	seen []string
}

func (l *requestLog) add(r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen = append(l.seen, r.Method+" "+r.Header.Get("Range"))
}

func (l *requestLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.seen
	l.seen = nil
	return out
}

// TestArchiveS3MinioRequests lists ZIPs stored on a real S3 service through
// a proxy that counts the requests: the tail, then the central directory,
// at most 3 GETs (#130), however large the archive.
func TestArchiveS3MinioRequests(t *testing.T) {
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := storage.S3Config{
		Endpoint: endpoint, Bucket: "orrby-archive-" + fmt.Sprint(time.Now().UnixNano()), Prefix: "orrby/", PathStyle: true,
		AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")),
		SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY")),
	}
	if err := makeBucket(t, cfg); err != nil {
		t.Fatal(err)
	}
	// The proxy keeps the Host header the client signed.
	target, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	log := &requestLog{}
	rp := httputil.NewSingleHostReverseProxy(target) //nolint:gosec // the test's own S3 service
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)
	viaProxy := cfg
	viaProxy.Endpoint = proxy.URL
	s3, err := storage.NewS3(viaProxy)
	if err != nil {
		t.Fatal(err)
	}

	f := newFilesTest(t)
	f.srv.storage = storage.NewHolder(s3, storage.Status{Kind: storage.KindS3, State: storage.StateReady})

	// 3,000 entries of incompressible data: a 3 MiB file whose directory
	// (about 200 KiB) is far from the tail; and a small ZIP read whole in
	// the first GET.
	rng := rand.NewChaCha8([32]byte{7, 13})
	var big bytes.Buffer
	w := zip.NewWriter(&big)
	for i := range 3000 {
		fw, err := w.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("Documents/rapport-%04d-%s.pdf", i, strings.Repeat("x", 20)), Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		chunk := make([]byte, 1000)
		_, _ = rng.Read(chunk)
		if _, err := fw.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		data    []byte
		entries int
		gets    int
	}{
		{"big.zip", big.Bytes(), 3000, 2},
		{"small.zip", testZip(t, "a.txt", "b/c.txt"), 2, 1},
	} {
		key := uuid.NewString()
		if _, err := s3.Put(t.Context(), key, bytes.NewReader(tc.data)); err != nil {
			t.Fatal(err)
		}
		id := "n-" + tc.name
		f.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, object_key) VALUES (?, ?, ?, 0, ?, 'application/zip', ?)`,
			id, f.alexSpace, tc.name, len(tc.data), key)
		log.take()

		l := f.listing(f.alexC, id)
		seen := log.take()
		gets := 0
		for _, s := range seen {
			if strings.HasPrefix(s, http.MethodGet) {
				gets++
			}
		}
		t.Logf("%s (%d bytes): %v", tc.name, len(tc.data), seen)
		if len(l.Entries) != tc.entries || l.Truncated || l.Format != archive.ZIP {
			t.Errorf("%s: %d entries, truncated %v", tc.name, len(l.Entries), l.Truncated)
		}
		if gets != tc.gets || gets > 3 {
			t.Errorf("%s: %d GET requests (%v), want %d", tc.name, gets, seen, tc.gets)
		}
	}
}
