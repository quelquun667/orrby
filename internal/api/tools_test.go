package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/tools"
)

const clipContent = "0123456789 a short clip, its index at the end: MOOV"

// toolsEnv is a files environment with the internal listener running and a
// Tools client whose service is a stand-in that calls during with the URL
// it was given.
type toolsEnv struct {
	*filesEnv
	internal *httptest.Server
	client   *tools.Client
	during   func(url string)
	mu       sync.Mutex
	clock    time.Time
	logs     *bytes.Buffer
}

func newToolsEnv(t *testing.T) *toolsEnv {
	t.Helper()
	te := &toolsEnv{filesEnv: newFilesEnv(t), clock: time.Unix(1_700_000_000, 0), logs: &bytes.Buffer{}}
	logger := slog.New(slog.NewJSONHandler(te.logs, nil))
	te.srv.logger = logger
	te.internal = httptest.NewServer(te.srv.ToolsHandler())
	t.Cleanup(te.internal.Close)
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ URL string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		if te.during != nil {
			te.during(req.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"format":"mov","duration":1,"streams":[]}`))
	}))
	t.Cleanup(service.Close)
	var err error
	te.client, err = tools.NewClient(tools.ClientConfig{
		ServiceURL: service.URL, BlobBase: te.internal.URL, Logger: logger,
		Now: func() time.Time { te.mu.Lock(); defer te.mu.Unlock(); return te.clock },
	})
	if err != nil {
		t.Fatal(err)
	}
	te.srv.tools = te.client
	te.h = te.srv.Handler(testFrontend)
	te.addFile("clip", te.adminSpace, "", "clip.mp4", clipContent)
	te.addFile("other", te.adminSpace, "", "other.mp4", "another file")
	return te
}

// issue returns the blob URL of a live token for the current version of node.
func (te *toolsEnv) issue(node string) string {
	te.t.Helper()
	g, err := te.srv.toolGrant(te.t.Context(), node)
	if err != nil {
		te.t.Fatal(err)
	}
	token, revoke, err := te.client.Tokens().Issue(g)
	if err != nil {
		te.t.Fatal(err)
	}
	te.t.Cleanup(revoke)
	return te.internal.URL + tools.BlobPath + token
}

func (te *toolsEnv) advance(d time.Duration) {
	te.mu.Lock()
	te.clock = te.clock.Add(d)
	te.mu.Unlock()
}

func blobGet(t *testing.T, method, url string, header ...string) (int, string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(context.Background(), method, url, http.NoBody) //nolint:gosec // G704: the URL of this test's own server
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // G704: the URL of this test's own server
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// During a job the token opens its file for many Range requests; once the
// job ends, it opens nothing.
func TestToolsBlobDuringTheJobOnly(t *testing.T) {
	te := newToolsEnv(t)
	var url string
	te.during = func(u string) {
		url = u
		for _, c := range []struct{ rng, want string }{
			{"bytes=-4", "MOOV"}, {"bytes=0-9", "0123456789"}, {"bytes=11-15", "a sho"},
		} {
			if code, body := blobGet(t, http.MethodGet, u, "Range", c.rng); code != http.StatusPartialContent || body != c.want {
				t.Errorf("Range %s = %d %q, want 206 %q", c.rng, code, body, c.want)
			}
		}
		if code, body := blobGet(t, http.MethodGet, u); code != http.StatusOK || body != clipContent {
			t.Errorf("whole file = %d %q", code, body)
		}
		if code, _ := blobGet(t, http.MethodHead, u); code != http.StatusOK {
			t.Errorf("HEAD = %d", code)
		}
	}
	p, _, err := te.srv.ProbeMedia(t.Context(), "clip")
	if err != nil || p.Format != "mov" {
		t.Fatalf("ProbeMedia() = %+v, %v", p, err)
	}
	if code, _ := blobGet(t, http.MethodGet, url); code != http.StatusNotFound {
		t.Errorf("after the job ended: %d, want 404", code)
	}
	if te.client.Tokens().Len() != 0 {
		t.Error("a token outlived its job")
	}
	if _, _, err := te.srv.ProbeMedia(t.Context(), "nope"); !errors.Is(err, errNodeNotFound) {
		t.Errorf("ProbeMedia() of no file = %v", err)
	}
}

// A token opens one file at one version, for two minutes, and nothing else.
func TestToolsBlobRefusals(t *testing.T) {
	te := newToolsEnv(t)
	ctx := t.Context()

	url := te.issue("clip")
	if code, body := blobGet(t, http.MethodGet, url); code != http.StatusOK || body != clipContent {
		t.Fatalf("a live token = %d %q", code, body)
	}
	for _, c := range []struct {
		name, method, url string
		header            []string
	}{
		{"another node by path", http.MethodGet, url + "/other", nil},
		{"another node by query", http.MethodGet, url + "?node=other", nil},
		{"a token cut short", http.MethodGet, url[:len(url)-1], nil},
		{"a forged token", http.MethodGet, te.internal.URL + tools.BlobPath + strings.Repeat("A", 43), nil},
		{"another route", http.MethodGet, te.internal.URL + "/api/v1/nodes/other/download", nil},
		{"the app", http.MethodGet, te.internal.URL + "/", nil},
		{"a write", http.MethodPost, url, nil},
		{"a delete", http.MethodDelete, url, nil},
		{"through a reverse proxy", http.MethodGet, url, []string{"X-Forwarded-For", "203.0.113.9"}},
		{"through a Forwarded proxy", http.MethodGet, url, []string{"Forwarded", "for=203.0.113.9"}},
		{"through a Via proxy", http.MethodGet, url, []string{"Via", "1.1 proxy"}},
	} {
		if code, body := blobGet(t, c.method, c.url, c.header...); code != http.StatusNotFound || strings.Contains(body, "clip") {
			t.Errorf("%s: %d %q, want 404", c.name, code, body)
		}
	}

	// The file changes: a new upload is a new object key.
	te.exec(`UPDATE nodes SET object_key = (SELECT object_key FROM nodes WHERE id = 'other'), size = 12 WHERE id = 'clip'`)
	if code, body := blobGet(t, http.MethodGet, url); code != http.StatusNotFound {
		t.Errorf("after the file changed: %d %q, want 404", code, body)
	}
	// Same key, another size (or time) in the index: another version.
	url = te.issue("clip")
	te.exec(`UPDATE nodes SET mtime = 42 WHERE id = 'clip'`)
	if code, _ := blobGet(t, http.MethodGet, url); code != http.StatusNotFound {
		t.Errorf("after the file's time changed: %d, want 404", code)
	}
	// In the trash.
	url = te.issue("other")
	te.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'other'`)
	if code, _ := blobGet(t, http.MethodGet, url); code != http.StatusNotFound {
		t.Errorf("a trashed file: %d, want 404", code)
	}
	te.exec(`UPDATE nodes SET deleted_at = NULL WHERE id = 'other'`)

	// The content opened is not the size of the version (a mounted file
	// changed on disk before the index saw it).
	te.exec(`UPDATE nodes SET size = size + 1 WHERE id = 'other'`)
	url = te.issue("other")
	if code, _ := blobGet(t, http.MethodGet, url); code != http.StatusNotFound {
		t.Errorf("content of another size than the version: %d, want 404", code)
	}
	te.exec(`UPDATE nodes SET size = size - 1 WHERE id = 'other'`)

	// Two minutes.
	url = te.issue("other")
	te.advance(tools.TokenTTL - time.Second)
	if code, _ := blobGet(t, http.MethodGet, url); code != http.StatusOK {
		t.Errorf("before two minutes: %d, want 200", code)
	}
	te.advance(time.Second)
	if code, _ := blobGet(t, http.MethodGet, url); code != http.StatusNotFound {
		t.Errorf("after two minutes: %d, want 404", code)
	}
	if _, err := te.srv.toolGrant(ctx, te.adminSpaceRoot()); !errors.Is(err, errNodeNotFound) {
		t.Errorf("a token for a folder: %v", err)
	}
}

// adminSpaceRoot adds a folder and returns its id.
func (te *toolsEnv) adminSpaceRoot() string {
	te.addNode("folder", te.adminSpace, "", "Films", true)
	return "folder"
}

// The main listener never serves the route, a declared proxy included, and
// a token sent there is not logged.
func TestToolsBlobIsNotOnTheMainListener(t *testing.T) {
	te := newToolsEnv(t)
	te.srv.trusted = []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}
	te.h = te.srv.Handler(testFrontend)
	url := te.issue("clip")
	path := strings.TrimPrefix(url, te.internal.URL)
	for _, c := range []struct {
		name, method, target string
		opts                 []reqOpt
	}{
		{"GET", http.MethodGet, path, nil},
		{"HEAD", http.MethodHead, path, nil},
		{"through the declared proxy", http.MethodGet, path, []reqOpt{withRemote("192.0.2.1:4000"), withHeader("X-Forwarded-For", "10.0.0.7")}},
		{"the prefix", http.MethodGet, "/internal", nil},
		{"another internal path", http.MethodGet, "/internal/tools/", nil},
	} {
		rec := te.do(c.method, c.target, nil, c.opts...)
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "clip") || strings.Contains(rec.Body.String(), "<!doctype") {
			t.Errorf("%s %s on the main listener = %d %q, want 404", c.name, c.target, rec.Code, rec.Body.String())
		}
	}
	if code, _ := blobGet(t, http.MethodGet, url); code != http.StatusOK {
		t.Fatalf("the same token on the internal listener = %d, want 200", code)
	}
	if rec := te.do(http.MethodGet, "/files", nil); rec.Code != http.StatusOK {
		t.Errorf("the app itself = %d", rec.Code)
	}

	// Refusals on the internal listener are logged too, without the token.
	blobGet(t, http.MethodGet, url, "X-Forwarded-For", "203.0.113.9")
	logs := te.logs.String()
	if !strings.Contains(logs, tools.BlobPath+"[redacted]") || !strings.Contains(logs, "forwarded by a proxy") {
		t.Fatalf("the requests were not logged:\n%s", logs)
	}
	if m := regexp.MustCompile(regexp.QuoteMeta(tools.BlobPath) + `[A-Za-z0-9_-]{43}`).FindString(logs); m != "" {
		t.Errorf("a token is in the logs: %s", m)
	}
}
