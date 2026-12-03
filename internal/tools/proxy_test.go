package tools

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// proxied returns the proxy of a server that may read only the hosts of allow,
// and a client that goes through it, as ffmpeg does.
func proxied(t *testing.T, allow ...string) *http.Client {
	t.Helper()
	s, err := New(Config{FFmpeg: "a", FFprobe: "b", Allow: allow, MaxJobs: 1, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	raw, stop, err := s.startProxy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	pu, _ := url.Parse(raw)
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}, Timeout: 5 * time.Second}
}

func get(t *testing.T, c *http.Client, u string, header ...string) (int, string, http.Header) {
	t.Helper()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, u, http.NoBody)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

// A redirect from an allowed host to a host that is not allowed must not be
// followed: the proxy sees the second hop and refuses it.
func TestProxyRefusesARedirectToAHostThatIsNotAllowed(t *testing.T) {
	var otherHits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		otherHits.Add(1)
		_, _ = w.Write([]byte("secret"))
	}))
	t.Cleanup(other.Close)
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, other.URL+"/secret", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("video"))
	}))
	t.Cleanup(media.Close)
	c := proxied(t, strings.TrimPrefix(media.URL, "http://"))

	if code, body, _ := get(t, c, media.URL+"/v.mp4"); code != 200 || body != "video" {
		t.Fatalf("the allowed host: status %d body %q", code, body)
	}
	// The client follows the 302 through the proxy, as ffmpeg does.
	if code, body, _ := get(t, c, media.URL+"/redirect"); code != http.StatusForbidden || strings.Contains(body, "secret") {
		t.Errorf("redirect to another host: status %d body %q", code, body)
	}
	if n := otherHits.Load(); n != 0 {
		t.Errorf("the host that is not allowed was reached %d time(s)", n)
	}
}

// A redirect between two allowed hosts is checked at each hop and works.
func TestProxyFollowsARedirectBetweenAllowedHosts(t *testing.T) {
	final := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("final")) }))
	t.Cleanup(final.Close)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, final.URL+"/x", http.StatusFound)
	}))
	t.Cleanup(first.Close)
	c := proxied(t, strings.TrimPrefix(first.URL, "http://"), strings.TrimPrefix(final.URL, "http://"))
	if code, body, _ := get(t, c, first.URL+"/a"); code != 200 || body != "final" {
		t.Errorf("status %d body %q", code, body)
	}
}

func TestProxyPassesRangesAndRefusesOtherRequests(t *testing.T) {
	var hits atomic.Int32
	var gotRange atomic.Value
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotRange.Store(r.Header.Get("Range"))
		http.ServeContent(w, r, "v.bin", time.Time{}, strings.NewReader("0123456789"))
	}))
	t.Cleanup(media.Close)
	host := strings.TrimPrefix(media.URL, "http://")
	c := proxied(t, host)

	code, body, h := get(t, c, media.URL+"/v.bin", "Range", "bytes=2-4")
	if code != http.StatusPartialContent || body != "234" || h.Get("Content-Range") != "bytes 2-4/10" || gotRange.Load() != "bytes=2-4" {
		t.Errorf("range: status %d body %q header %v", code, body, h)
	}
	before := hits.Load()
	// Not GET or HEAD: refused before the upstream is asked.
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, media.URL+"/v.bin", strings.NewReader("x"))
	resp, err := c.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
	if err != nil || resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST: %v %v", resp, err)
	}
	// CONNECT (what ffmpeg would send for https) is refused too.
	conn, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", mustProxyAddr(t, c))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = conn.Write([]byte("CONNECT " + host + " HTTP/1.1\r\nHost: " + host + "\r\n\r\n"))
	buf := make([]byte, 64)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _ := conn.Read(buf)
	if !strings.HasPrefix(string(buf[:n]), "HTTP/1.1 4") {
		t.Errorf("CONNECT: %q", buf[:n])
	}
	if hits.Load() != before {
		t.Error("the upstream was asked for a refused request")
	}
}

func mustProxyAddr(t *testing.T, c *http.Client) string {
	t.Helper()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://x:1/", http.NoBody)
	u, err := c.Transport.(*http.Transport).Proxy(req)
	if err != nil || u == nil {
		t.Fatal(err)
	}
	return u.Host
}

func TestPosterRefusesAnyVideoStreamOverTheLimit(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	ffmpeg := script(t, "ffmpeg", `touch `+marker)
	// A small first stream and a huge second one: ffmpeg would decode the second.
	two := script(t, "ffprobe", `echo '{"format":{"format_name":"mov"},"streams":[`+
		`{"index":0,"codec_type":"video","width":320,"height":240},`+
		`{"index":1,"codec_type":"video","width":12000,"height":12000}]}'`)
	ts := newServer(t, ffmpeg, two)
	resp, b := post(t, ts, "/v1/poster", `{"url":"`+okURL+`"}`)
	if resp.StatusCode != http.StatusUnprocessableEntity || errCode(t, b) != "too_large" {
		t.Errorf("status %d body %s", resp.StatusCode, b)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("ffmpeg ran for a file with a video stream over the limit")
	}
}

func TestPosterDecodesTheFirstVideoStreamOnly(t *testing.T) {
	args := filepath.Join(t.TempDir(), "args")
	ffprobe := script(t, "ffprobe", "cat <<'EOF'\n"+probeJSON+"\nEOF")
	fileWritesAllowed(t)
	ffmpeg := script(t, "ffmpeg", `printf '%s\n' "$@" > `+args+"\nprintf 'JPEG'")
	ts := newServer(t, ffmpeg, ffprobe)
	post(t, ts, "/v1/poster", `{"url":"`+okURL+`"}`)
	got, _ := os.ReadFile(args) //nolint:gosec // G304: a path of this test
	if !strings.Contains(string(got), "-map\n0:v:0\n") {
		t.Errorf("ffmpeg is not told which stream to decode:\n%s", got)
	}
}
