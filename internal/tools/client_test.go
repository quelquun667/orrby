package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const blobContent = "hello video content"

// blobServer is a stand-in for Orrby's internal listener: it serves the
// sample for a sample grant and blobContent for any other live token.
func blobServer(t *testing.T, tokens func() *Tokens, seen func(r *http.Request)) *httptest.Server {
	t.Helper()
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			seen(r)
		}
		token, ok := strings.CutPrefix(r.URL.Path, BlobPath)
		g, live := tokens().Lookup(token)
		if !ok || !live {
			http.NotFound(w, r)
			return
		}
		content := bytes.NewReader([]byte(blobContent))
		if g.Sample {
			content = Sample()
		}
		http.ServeContent(w, r, "", time.Time{}, content)
	}))
	t.Cleanup(ts.Close)
	return ts
}

// fakeService is a stand-in for the Tools service: it hands the URL it was
// given to during, then answers what answer returns.
func fakeService(t *testing.T, during func(url string), answer func(w http.ResponseWriter)) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode the request: %v", err)
		}
		if during != nil {
			during(req.URL)
		}
		answer(w)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func fetch(t *testing.T, url, rng string) (int, string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, url, http.NoBody)
	if rng != "" {
		req.Header.Set("Range", rng)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func newRemote(t *testing.T, service string, now func() time.Time) (*Client, *httptest.Server) {
	t.Helper()
	var c *Client
	blobs := blobServer(t, func() *Tokens { return c.Tokens() }, nil)
	blobs.Start()
	c, err := NewClient(ClientConfig{ServiceURL: service, BlobBase: blobs.URL, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	return c, blobs
}

// A job's token opens the file for many Range requests while the job runs,
// and is revoked when it ends, whether it succeeded or not.
func TestJobTokenLivesForTheJobOnly(t *testing.T) {
	var url string
	var c *Client
	service := fakeService(t, func(u string) {
		url = u
		if code, body := fetch(t, u, "bytes=0-4"); code != http.StatusPartialContent || body != "hello" {
			t.Errorf("first range = %d %q", code, body)
		}
		if code, body := fetch(t, u, "bytes=-7"); code != http.StatusPartialContent || body != "content" {
			t.Errorf("last range = %d %q", code, body)
		}
		if code, body := fetch(t, u, ""); code != http.StatusOK || body != blobContent {
			t.Errorf("whole = %d %q", code, body)
		}
	}, func(w http.ResponseWriter) {
		writeJSON(w, http.StatusOK, Probe{Format: "mov", Streams: []Stream{}})
	})
	c, blobs := newRemote(t, service.URL, nil)
	p, err := c.Probe(t.Context(), Grant{Node: "n1", Version: "v1", Size: int64(len(blobContent))})
	if err != nil || p.Format != "mov" {
		t.Fatalf("Probe() = %+v, %v", p, err)
	}
	if !strings.HasPrefix(url, blobs.URL+BlobPath) || len(strings.TrimPrefix(url, blobs.URL+BlobPath)) != tokenLen {
		t.Fatalf("the service got %q, want %s%s<43 characters>", url, blobs.URL, BlobPath)
	}
	if code, _ := fetch(t, url, ""); code != http.StatusNotFound {
		t.Errorf("after the job: %d, want 404", code)
	}
	if c.Tokens().Len() != 0 {
		t.Errorf("%d tokens left after the job", c.Tokens().Len())
	}
}

func TestJobErrorsKeepTheirCodeAndRevokeTheToken(t *testing.T) {
	var url string
	service := fakeService(t, func(u string) { url = u }, func(w http.ResponseWriter) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "busy", "message": "all job slots are in use"})
	})
	c, _ := newRemote(t, service.URL, nil)
	_, err := c.Poster(t.Context(), Grant{Node: "n1"}, PosterOptions{Width: 320})
	var te *Error
	if !errors.As(err, &te) || te.Code != "busy" || te.Status != http.StatusServiceUnavailable {
		t.Fatalf("Poster() error = %v, want the busy code", err)
	}
	if code, _ := fetch(t, url, ""); code != http.StatusNotFound || c.Tokens().Len() != 0 {
		t.Errorf("the token outlived a failed job (%d, %d tokens)", code, c.Tokens().Len())
	}
	var nilClient *Client
	if _, err := nilClient.Probe(t.Context(), Grant{}); !errors.Is(err, ErrNotConfigured) || nilClient.Available(t.Context()) {
		t.Errorf("a nil client: %v", err)
	}
}

// Check reads the sample through a token, the way ffprobe would, and
// Available keeps its answer a minute (ten seconds after a failure).
func TestCheckAndAvailable(t *testing.T) {
	var probes atomic.Int32
	misread := atomic.Bool{}
	service := fakeService(t, func(u string) {
		probes.Add(1)
		code, body := fetch(t, u, "")
		if code != http.StatusOK || body != string(sampleVideo) {
			t.Errorf("the sample read through the token = %d, %d bytes", code, len(body))
		}
	}, func(w http.ResponseWriter) {
		d := sampleSeconds
		if misread.Load() {
			d = 3
		}
		writeJSON(w, http.StatusOK, Probe{Format: "mov", Duration: &d, Streams: []Stream{}})
	})
	clock := time.Unix(1_700_000_000, 0)
	var mu sync.Mutex
	now := func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	advance := func(d time.Duration) { mu.Lock(); clock = clock.Add(d); mu.Unlock() }
	c, _ := newRemote(t, service.URL, now)

	first, second := c.Available(t.Context()), c.Available(t.Context())
	if !first || !second || probes.Load() != 1 {
		t.Fatalf("Available() twice: %d probes, want 1 (kept a minute)", probes.Load())
	}
	misread.Store(true)
	advance(freshOK - time.Second)
	if !c.Available(t.Context()) || probes.Load() != 1 {
		t.Fatalf("checked again before a minute")
	}
	advance(time.Second)
	if c.Available(t.Context()) || probes.Load() != 2 {
		t.Fatalf("a misread sample still counts as available (%d probes)", probes.Load())
	}
	misread.Store(false)
	advance(freshFailed - time.Second)
	if c.Available(t.Context()) {
		t.Fatalf("a failure was checked again before ten seconds")
	}
	advance(time.Second)
	if !c.Available(t.Context()) || probes.Load() != 3 {
		t.Fatalf("not available again after the service healed (%d probes)", probes.Load())
	}

	down, _ := newRemote(t, "http://127.0.0.1:1", now)
	if err := down.Check(t.Context()); err == nil {
		t.Error("Check() of a service that does not run = nil")
	}
}

// Cached never waits for a check (#301): `orrby install` waited for the health
// check of an absent Tools container, a DNS lookup that timed out. The test
// holds the service's answer, so a Cached that waited would block until the
// check gives up (checkTimeout) and then answer false, which a "want false"
// alone cannot tell from a Cached that did not wait. The limit is therefore
// well under checkTimeout, and still far above the speed of the machine.
func TestCachedDoesNotWaitForACheck(t *testing.T) {
	var gate atomic.Pointer[chan struct{}]
	hold := make(chan struct{})
	gate.Store(&hold)
	released := make(chan struct{})
	service := fakeService(t, nil, func(w http.ResponseWriter) {
		select {
		case <-*gate.Load():
		case <-released:
		}
		d := sampleSeconds
		writeJSON(w, http.StatusOK, Probe{Format: "mov", Duration: &d, Streams: []Stream{}})
	})
	// A failure while a check is held must not leave the answer blocked: the
	// server's Close, a cleanup that runs after this one, waits for it.
	t.Cleanup(func() { close(released) })
	clock := time.Unix(1_700_000_000, 0)
	var mu sync.Mutex
	now := func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	c, _ := newRemote(t, service.URL, now)

	cached := func(want bool, when string) {
		t.Helper()
		got := make(chan bool, 1)
		go func() { got <- c.Cached() }()
		select {
		case ok := <-got:
			if ok != want {
				t.Fatalf("%s: Cached() = %v, want %v", when, ok, want)
			}
		case <-time.After(checkTimeout / 3):
			t.Fatalf("%s: Cached() waited for the check", when)
		}
	}
	cached(false, "nothing learnt yet, the check is held")
	cached(false, "a second call during the check")
	close(hold)
	if !c.Available(t.Context()) {
		t.Fatal("Available() = false once the service answers")
	}
	cached(true, "after the check")

	// A stale answer is returned at once, and checked again in the background.
	next := make(chan struct{})
	gate.Store(&next)
	mu.Lock()
	clock = clock.Add(freshOK)
	mu.Unlock()
	cached(true, "stale, the new check is held")
	close(next)
	if !c.Available(t.Context()) {
		t.Fatal("Available() = false after the background check")
	}

	var nilClient *Client
	if nilClient.Cached() {
		t.Error("a nil client is cached as available")
	}
}

func newLocal(t *testing.T, ffprobe string, logs io.Writer, seen func(*http.Request)) *Client {
	t.Helper()
	var c *Client
	blobs := blobServer(t, func() *Tokens { return c.Tokens() }, seen)
	blobs.Start()
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	c, err := NewLocalClient(ClientConfig{BlobBase: blobs.URL, Logger: logger}, Config{
		FFmpeg: "unused", FFprobe: ffprobe, MaxJobs: 1, Timeout: 10 * time.Second,
		Limits: Limits{Memory: 1 << 30, CPUSeconds: 60, Nice: 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var tokenInText = regexp.MustCompile(regexp.QuoteMeta(BlobPath) + `[A-Za-z0-9_-]{43}`)

// ffmpeg names its input in its errors: what is logged has no token.
func TestTokensAreNotLogged(t *testing.T) {
	var logs bytes.Buffer
	ffprobe := script(t, "ffprobe", `for a in "$@"; do echo "$a: Invalid data found when processing input" >&2; done; exit 1`)
	c := newLocal(t, ffprobe, &logs, nil)
	_, err := c.Probe(t.Context(), Grant{Node: "n1"})
	var te *Error
	if !errors.As(err, &te) || te.Code != "unreadable" {
		t.Fatalf("Probe() error = %v, want unreadable", err)
	}
	if !strings.Contains(logs.String(), BlobPath+"[redacted]") {
		t.Fatalf("the program's stderr was not logged:\n%s", logs.String())
	}
	if m := tokenInText.FindString(logs.String()); m != "" {
		t.Errorf("a token is in the logs: %s", m)
	}
}
