package storage

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"

	"github.com/quelquun667/orrby/internal/secrets"
)

// The tests below run against a real S3 service (MinIO in CI) when
// ORRBY_TEST_S3_ENDPOINT, ORRBY_TEST_S3_ACCESS_KEY and
// ORRBY_TEST_S3_SECRET_KEY are set, and are skipped otherwise. Each test
// makes its own bucket and removes it.

// minioConfig returns a config for a new, empty bucket on the test service.
func minioConfig(t *testing.T) S3Config {
	t.Helper()
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := S3Config{
		Endpoint: endpoint, Bucket: "orrby-test-" + uuid.NewString()[:8], Prefix: "files/", PathStyle: true,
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

func adminClient(t *testing.T, cfg S3Config) *minio.Client {
	t.Helper()
	c, err := newS3Client(cfg, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func removeBucket(c *minio.Client, bucket string) {
	ctx := context.Background()
	for up := range c.ListIncompleteUploads(ctx, bucket, "", true) {
		_ = c.RemoveIncompleteUpload(ctx, bucket, up.Key)
	}
	for obj := range c.ListObjects(ctx, bucket, minio.ListObjectsOptions{Recursive: true}) {
		_ = c.RemoveObject(ctx, bucket, obj.Key, minio.RemoveObjectOptions{})
	}
	_ = c.RemoveBucket(ctx, bucket)
}

// leftovers lists what the bucket holds: objects and multipart uploads.
func leftovers(t *testing.T, c *minio.Client, bucket string) (objects, uploads []string) {
	t.Helper()
	for obj := range c.ListObjects(t.Context(), bucket, minio.ListObjectsOptions{Recursive: true}) {
		if obj.Err != nil {
			t.Fatal(obj.Err)
		}
		objects = append(objects, obj.Key)
	}
	for up := range c.ListIncompleteUploads(t.Context(), bucket, "", true) {
		if up.Err != nil {
			t.Fatal(up.Err)
		}
		uploads = append(uploads, up.Key)
	}
	return objects, uploads
}

func randomFile(t *testing.T, size int) (string, []byte) {
	t.Helper()
	data := make([]byte, size)
	_, _ = rand.Read(data)
	p := filepath.Join(t.TempDir(), "upload")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p, data
}

// TestS3MinioRoundTrip: a file over the part size goes in parts through
// Holder.Adopt (Put with its size), reads back whole and by range, and is
// deleted; a missing key is ErrNotFound, deleting it again succeeds.
func TestS3MinioRoundTrip(t *testing.T) {
	cfg := minioConfig(t)
	s, err := NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHolder(s, Status{Kind: KindS3, State: StateReady})
	path, data := randomFile(t, s3PartSize+5<<20) // two parts
	key := uuid.NewString()
	n, err := h.Adopt(t.Context(), key, path)
	if err != nil || n != int64(len(data)) {
		t.Fatalf("Adopt = %d, %v; want %d", n, err, len(data))
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the source file is gone after Adopt: %v", err)
	}
	objects, uploads := leftovers(t, adminClient(t, cfg), cfg.Bucket)
	if len(objects) != 1 || objects[0] != cfg.Prefix+key || len(uploads) != 0 {
		t.Fatalf("bucket holds %v and uploads %v, want only %s", objects, uploads, cfg.Prefix+key)
	}

	obj, err := h.Open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer obj.Close() //nolint:errcheck // test
	if obj.Info().Size != int64(len(data)) {
		t.Errorf("Info().Size = %d, want %d", obj.Info().Size, len(data))
	}
	got, err := io.ReadAll(obj)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read whole: %d bytes, %v; want the %d bytes written", len(got), err, len(data))
	}
	// A video player's ranges: the end, then the middle.
	for _, r := range [][2]int64{{int64(len(data)) - 1000, 1000}, {s3PartSize - 10, 20}, {0, 1}} {
		if _, err := obj.Seek(r[0], io.SeekStart); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, r[1])
		if _, err := io.ReadFull(obj, buf); err != nil || !bytes.Equal(buf, data[r[0]:r[0]+r[1]]) {
			t.Fatalf("range %d+%d: %v or different bytes", r[0], r[1], err)
		}
	}
	if end, _ := obj.Seek(0, io.SeekEnd); end != int64(len(data)) {
		t.Errorf("Seek(0, end) = %d, want %d", end, len(data))
	}

	if err := h.Delete(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Stat(t.Context(), key); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stat after Delete = %v, want ErrNotFound", err)
	}
	if _, err := h.Open(t.Context(), key); !errors.Is(err, ErrNotFound) {
		t.Errorf("Open after Delete = %v, want ErrNotFound", err)
	}
	if err := h.Delete(t.Context(), key); err != nil {
		t.Errorf("Delete of a key already gone = %v, want nil (the trash must not block)", err)
	}
}

// TestS3MinioReplacedWhileRead: an object replaced between two ranges fails
// the read instead of mixing two versions (the ETag of Open is required).
func TestS3MinioReplacedWhileRead(t *testing.T) {
	cfg := minioConfig(t)
	s, _ := NewS3(cfg)
	key := uuid.NewString()
	if _, err := s.Put(t.Context(), key, strings.NewReader("first version")); err != nil {
		t.Fatal(err)
	}
	obj, err := s.Open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer obj.Close() //nolint:errcheck // test
	if _, err := s.Put(t.Context(), key, strings.NewReader("other version")); err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(obj); err == nil {
		t.Fatalf("read %q from a replaced object, want an error", b)
	}
}

// TestS3MinioBucketGone: a deleted bucket is "unavailable, no bucket", not
// "file not found", for reads and deletes.
func TestS3MinioBucketGone(t *testing.T) {
	cfg := minioConfig(t)
	cfg.Bucket = "orrby-gone-" + uuid.NewString()[:8]
	s, _ := NewS3(cfg)
	key := uuid.NewString()
	var se *S3Error
	if _, err := s.Stat(t.Context(), key); !errors.As(err, &se) || se.Reason != S3ReasonNoBucket || !errors.Is(err, ErrUnavailable) {
		t.Errorf("Stat = %v, want ErrUnavailable no_bucket", err)
	}
	if err := s.Delete(t.Context(), key); !errors.As(err, &se) || se.Reason != S3ReasonNoBucket {
		t.Errorf("Delete = %v, want ErrUnavailable no_bucket", err)
	}
}

func TestS3MinioTestS3(t *testing.T) {
	cfg := minioConfig(t)
	rep := TestS3(t.Context(), cfg)
	want := "reach:ok: clock:ok: credentials:ok: bucket:ok: write:ok: read:ok: delete:ok:"
	if got := stepsOf(rep); got != want {
		t.Fatalf("steps\n got %s\nwant %s", got, want)
	}
	if !rep.ClockKnown || rep.ClockSkew.Abs() > 5*time.Second {
		t.Errorf("ClockSkew = %v, want about 0 (same machine)", rep.ClockSkew)
	}
	if objects, uploads := leftovers(t, adminClient(t, cfg), cfg.Bucket); len(objects)+len(uploads) != 0 {
		t.Errorf("the test left %v %v", objects, uploads)
	}

	for _, tc := range []struct {
		name   string
		change func(*S3Config)
		want   string
	}{
		{"revoked key", func(c *S3Config) { c.AccessKey = secrets.NewValue("ORRBYREVOKEDKEY") },
			"credentials:failed:access_key"},
		{"wrong secret", func(c *S3Config) { c.SecretKey = secrets.NewValue("not-the-secret") },
			"credentials:failed:signature"},
		{"bucket deleted", func(c *S3Config) { c.Bucket = "orrby-gone-" + uuid.NewString()[:8] },
			"bucket:failed:no_bucket"},
	} {
		c := cfg
		tc.change(&c)
		if got := stepsOf(TestS3(t.Context(), c)); !strings.Contains(got, tc.want) {
			t.Errorf("%s: steps %s, want %s", tc.name, got, tc.want)
		}
	}
}

// cutProxy forwards TCP to the S3 service and can cut it: after cutAfter
// bytes sent to the service, every connection is closed and new ones are
// refused, like a service that stops in the middle of an upload.
type cutProxy struct {
	ln       net.Listener
	target   string
	mu       sync.Mutex
	sent     int64
	cutAfter int64 // 0: never
	down     bool
	conns    []net.Conn
}

func newCutProxy(t *testing.T, target string) *cutProxy {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &cutProxy{ln: ln, target: target}
	t.Cleanup(func() { _ = ln.Close(); p.cut() })
	go p.serve()
	return p
}

func (p *cutProxy) serve() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.mu.Lock()
		down := p.down
		p.mu.Unlock()
		if down {
			_ = c.Close()
			continue
		}
		u, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", p.target)
		if err != nil {
			_ = c.Close()
			continue
		}
		p.mu.Lock()
		p.conns = append(p.conns, c, u)
		p.mu.Unlock()
		go func() { _, _ = io.Copy(c, u); _ = c.Close() }()
		go func() { _, _ = io.Copy(countWriter{p, u}, c); _ = u.Close() }()
	}
}

type countWriter struct {
	p *cutProxy
	w io.Writer
}

func (cw countWriter) Write(b []byte) (int, error) {
	cw.p.mu.Lock()
	cw.p.sent += int64(len(b))
	cut := cw.p.cutAfter > 0 && cw.p.sent >= cw.p.cutAfter
	cw.p.mu.Unlock()
	if cut {
		cw.p.cut()
		return 0, io.ErrClosedPipe
	}
	return cw.w.Write(b)
}

func (p *cutProxy) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = true
	for _, c := range p.conns {
		_ = c.Close()
	}
	p.conns = nil
}

func (p *cutProxy) restore() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down, p.cutAfter = false, 0
}

func (p *cutProxy) endpoint() string { return "http://" + p.ln.Addr().String() }

// TestS3MinioCutDuringPut: the service stops in the middle of a multipart
// Put. The Put fails with ErrUnavailable, no object appears, the source
// file stays; parts the abort could not reach are aborted by AbortStale
// once the service is back; then the same file is sent again.
func TestS3MinioCutDuringPut(t *testing.T) {
	cfg := minioConfig(t)
	admin := adminClient(t, cfg)
	proxy := newCutProxy(t, strings.TrimPrefix(cfg.Endpoint, "http://"))
	pcfg := cfg
	pcfg.Endpoint = proxy.endpoint()
	s, err := NewS3(pcfg)
	if err != nil {
		t.Fatal(err)
	}
	path, data := randomFile(t, 2*s3PartSize+1<<20)
	proxy.mu.Lock()
	proxy.cutAfter = s3PartSize + 4<<20 // after the first part, inside the second
	proxy.mu.Unlock()
	key := uuid.NewString()
	h := NewHolder(s, Status{Kind: KindS3, State: StateReady})
	if _, err := h.Adopt(t.Context(), key, path); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Adopt through a cut = %v, want ErrUnavailable", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the source file is gone after a failed Put: %v", err)
	}
	if objects, _ := leftovers(t, admin, cfg.Bucket); len(objects) != 0 {
		t.Fatalf("objects %v after a failed Put, want none", objects)
	}

	proxy.restore()
	if _, err := s.AbortStale(t.Context(), -time.Hour); err != nil {
		t.Fatal(err)
	}
	if objects, uploads := leftovers(t, admin, cfg.Bucket); len(objects)+len(uploads) != 0 {
		t.Fatalf("after AbortStale: objects %v, uploads %v, want none", objects, uploads)
	}
	if n, err := h.Adopt(t.Context(), key, path); err != nil || n != int64(len(data)) {
		t.Fatalf("Adopt again = %d, %v", n, err)
	}
	obj, err := s.Open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer obj.Close() //nolint:errcheck // test
	if got, err := io.ReadAll(obj); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read back: %d bytes, %v", len(got), err)
	}
}

// TestS3MinioAbortStaleSparesRunningPuts: a multipart upload this process is
// sending is not aborted, even when told that everything is stale.
func TestS3MinioAbortStaleSparesRunningPuts(t *testing.T) {
	cfg := minioConfig(t)
	s, _ := NewS3(cfg)
	core := minio.Core{Client: adminClient(t, cfg)}
	running := cfg.Prefix + uuid.NewString()
	left := cfg.Prefix + uuid.NewString()
	// Another application's uploads in the same bucket: never aborted.
	foreign, notOurs := "other-app/"+uuid.NewString(), cfg.Prefix+"notes.txt"
	for _, name := range []string{running, left, foreign, notOurs} {
		if _, err := core.NewMultipartUpload(t.Context(), cfg.Bucket, name, minio.PutObjectOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	s.markSending(running, 1)
	n, err := s.AbortStale(t.Context(), -time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("AbortStale = %d, %v; want 1", n, err)
	}
	_, uploads := leftovers(t, core.Client, cfg.Bucket)
	slices.Sort(uploads)
	want := []string{running, notOurs, foreign}
	slices.Sort(want)
	if !slices.Equal(uploads, want) {
		t.Fatalf("uploads left %v, want %v (the running one and the foreign ones)", uploads, want)
	}
}

// The service copies the object itself: same bytes, nothing replaced,
// nothing left behind.
func TestS3MinioCopy(t *testing.T) {
	t.Parallel()
	cfg := minioConfig(t)
	s, err := NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 3<<20+5)
	_, _ = rand.Read(data)
	src := uuid.NewString()
	if _, err := s.Put(t.Context(), src, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	dst := uuid.NewString()
	if n, err := s.Copy(t.Context(), src, dst); err != nil || n != int64(len(data)) {
		t.Fatalf("Copy = %d, %v", n, err)
	}
	if got := readAll(t, s, dst); !bytes.Equal(got, data) {
		t.Error("the copy differs from the source")
	}
	if _, err := s.Copy(t.Context(), src, dst); !errors.Is(err, os.ErrExist) {
		t.Errorf("Copy onto an existing key = %v, want fs.ErrExist", err)
	}
	if _, err := s.Copy(t.Context(), uuid.NewString(), uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Errorf("Copy of a missing key = %v, want ErrNotFound", err)
	}
	objects, uploads := leftovers(t, adminClient(t, cfg), cfg.Bucket)
	if len(objects) != 2 || len(uploads) != 0 {
		t.Errorf("bucket holds %v and uploads %v, want the source and the copy", objects, uploads)
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// TestS3MinioCopyMeasure measures the copies of the 1.8.0 contract on a
// real service: 2,000 objects of 16 KiB copied 4 at a time, then one object
// of 6 GiB, copied in parts (above CopyObject's 5 GiB). Long and heavy: only
// with ORRBY_TEST_S3_COPY_MEASURE=1 (the 6 GiB object takes 6 GiB of the
// service's disk twice, unless it compresses).
func TestS3MinioCopyMeasure(t *testing.T) {
	if os.Getenv("ORRBY_TEST_S3_COPY_MEASURE") == "" {
		t.Skip("ORRBY_TEST_S3_COPY_MEASURE is not set: the long copy measures are skipped")
	}
	cfg := minioConfig(t)
	s, err := NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	run := func(keys []string, workers int, do func(i int, key string) error) {
		var wg sync.WaitGroup
		next := make(chan int)
		var mu sync.Mutex
		var first error
		for range workers {
			wg.Go(func() {
				for i := range next {
					if err := do(i, keys[i]); err != nil {
						mu.Lock()
						first = cmp.Or(first, err)
						mu.Unlock()
					}
				}
			})
		}
		for i := range keys {
			next <- i
		}
		close(next)
		wg.Wait()
		if first != nil {
			t.Fatal(first)
		}
	}
	keys := make([]string, 2000)
	for i := range keys {
		keys[i] = uuid.NewString()
	}
	small := make([]byte, 16<<10)
	_, _ = rand.Read(small)
	run(keys, 8, func(_ int, key string) error {
		_, err := s.Put(ctx, key, bytes.NewReader(small))
		return err
	})
	copies := make([]string, len(keys))
	for i := range copies {
		copies[i] = uuid.NewString()
	}
	start := time.Now()
	run(keys, 4, func(i int, key string) error {
		_, err := s.Copy(ctx, key, copies[i])
		return err
	})
	t.Logf("measure: Copy of 2,000 objects of 16 KiB (CopyObject), 4 at a time: %v", time.Since(start).Round(time.Millisecond))
	if got := readAll(t, s, copies[1999]); !bytes.Equal(got, small) {
		t.Error("a small copy differs from its source")
	}
	start = time.Now()
	run(keys, 4, func(_ int, key string) error { _, err := s.Stat(ctx, key); return err })
	t.Logf("measure: one HEAD on each of the 2,000 objects, 4 at a time (a copy makes two: source, and a free key): %v",
		time.Since(start).Round(time.Millisecond))

	const size = 6 << 30
	big, bigCopy := uuid.NewString(), uuid.NewString()
	start = time.Now()
	if _, err := s.Put(ctx, big, &sizedReader{r: io.LimitReader(zeroReader{}, size), left: size}); err != nil {
		t.Fatal(err)
	}
	t.Logf("measure: Put of 6 GiB: %v", time.Since(start).Round(time.Millisecond))
	start = time.Now()
	n, err := s.Copy(ctx, big, bigCopy)
	if err != nil || n != size {
		t.Fatalf("Copy of 6 GiB = %d, %v", n, err)
	}
	t.Logf("measure: Copy of 6 GiB (ComposeObject): %v", time.Since(start).Round(time.Millisecond))
	oi, err := s.client.StatObject(ctx, cfg.Bucket, cfg.Prefix+bigCopy, minio.StatObjectOptions{})
	if err != nil || oi.Size != size || !strings.Contains(oi.ETag, "-") {
		t.Errorf("the 6 GiB copy: size %d, ETag %q, %v; want %d and a multipart ETag", oi.Size, oi.ETag, err, size)
	}
	obj, err := s.Open(ctx, bigCopy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := obj.Seek(size-(1<<20), io.SeekStart); err != nil {
		t.Fatal(err)
	}
	tail, err := io.ReadAll(obj)
	_ = obj.Close()
	if err != nil || !bytes.Equal(tail, make([]byte, 1<<20)) {
		t.Errorf("the last MiB of the copy: %d bytes, %v", len(tail), err)
	}
	for _, k := range []string{big, bigCopy} {
		if err := s.Delete(context.WithoutCancel(ctx), k); err != nil {
			t.Error(err)
		}
	}
}
