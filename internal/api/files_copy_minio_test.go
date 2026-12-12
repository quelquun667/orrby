package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestS3MinioCopyFolder copies a folder of 3 levels on a real S3 service
// (MinIO in CI) through a proxy that logs the requests: the service copies
// each file itself (CopyObject: a PUT with X-Amz-Copy-Source), Orrby never
// reads an object, and the copies hold the same bytes.
func TestS3MinioCopyFolder(t *testing.T) {
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := storage.S3Config{
		Endpoint: endpoint, Bucket: "orrby-copy-" + fmt.Sprint(time.Now().UnixNano()), Prefix: "orrby/", PathStyle: true,
		AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")),
		SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY")),
	}
	if err := makeBucket(t, cfg); err != nil {
		t.Fatal(err)
	}
	target, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var seen []string
	rp := httputil.NewSingleHostReverseProxy(target) //nolint:gosec // the test's own S3 service
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("X-Amz-Copy-Source"))
		mu.Unlock()
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)
	viaProxy := cfg
	viaProxy.Endpoint = proxy.URL
	s3, err := storage.NewS3(viaProxy)
	if err != nil {
		t.Fatal(err)
	}

	c := newCopyTest(t)
	c.srv.storage = storage.NewHolder(s3, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	c.addNode("docs", c.alexSpace, "", "Docs", true)
	c.addNode("l2", c.alexSpace, "docs", "L2", true)
	c.addNode("l3", c.alexSpace, "l2", "L3", true)
	files := []struct{ id, parent, name, content string }{
		{"fa", "docs", "a.txt", "level one"}, {"fb", "l2", "b.txt", "level two"}, {"fc", "l3", "c.bin", "\x00\x01\xfe\xff three"},
	}
	for _, f := range files {
		c.addFile(f.id, c.alexSpace, f.parent, f.name, f.content)
	}
	mu.Lock()
	seen = nil
	mu.Unlock()

	wantStatus(t, c.post(c.alexC, map[string]any{"ids": []string{"docs"}, "spaceId": c.alexSpace}), http.StatusCreated)
	mu.Lock()
	log := seen
	mu.Unlock()
	copies, reads := 0, 0
	objects := "/" + cfg.Bucket + "/" + cfg.Prefix
	for _, l := range log {
		switch {
		case strings.HasPrefix(l, "PUT "+objects) && !strings.HasSuffix(l, " "):
			copies++
		case strings.HasPrefix(l, "GET "+objects):
			reads++
		}
	}
	if copies != len(files) || reads != 0 {
		t.Errorf("%d server copies, %d objects read; want %d and 0: %q", copies, reads, len(files), log)
	}

	top := c.liveNamed(c.alexSpace, "", "Docs (2)")
	if len(top) != 1 {
		t.Fatalf("copies of Docs: %v", top)
	}
	parent := map[string]string{"docs": top[0]}
	for _, d := range []struct{ id, under, name string }{{"l2", "docs", "L2"}, {"l3", "l2", "L3"}} {
		ids := c.liveNamed(c.alexSpace, parent[d.under], d.name)
		if len(ids) != 1 {
			t.Fatalf("copies of %s: %v", d.name, ids)
		}
		parent[d.id] = ids[0]
	}
	for _, f := range files {
		if got := c.content(c.alexSpace, parent[f.parent], f.name); got != f.content {
			t.Errorf("%s: %q, want %q", f.name, got, f.content)
		}
	}
	if n := c.n(`SELECT count(*) FROM upload_intents`); n != 0 {
		t.Errorf("%d intents left", n)
	}
}
