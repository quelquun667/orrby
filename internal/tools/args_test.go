package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// argsScript stands in for ffprobe: it keeps its own arguments as the kernel
// has them (/proc/$$/cmdline) and its http_proxy, asks the proxy for its
// input without the job's credential and with a wrong one, then reads it
// with the credential of its environment, as ffmpeg does (curl is given it by
// -x: it would not use http_proxy for 127.0.0.1).
func argsScript(t *testing.T) string {
	t.Helper()
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("curl is needed to stand in for ffprobe")
	}
	b64, err := exec.LookPath("base64")
	if err != nil {
		t.Skip("base64 is needed to stand in for ffprobe")
	}
	// The local mode forbids writing a file (RLIMIT_FSIZE 0): what the script
	// saw goes back in the format name of its answer, base64 or digits only.
	return script(t, "ffprobe", `url=""
while [ $# -gt 0 ]; do
  case "$1" in -i) url="$2"; shift ;; esac
  shift
done
cmdline=$(`+b64+` -w0 /proc/$$/cmdline)
proxy=$(printf '%s' "$http_proxy" | `+b64+` -w0)
bare=$(`+curl+` -s -o /dev/null -w '%{http_code}' -x "http://${http_proxy##*@}" "$url")
wrong=$(`+curl+` -s -o /dev/null -w '%{http_code}' -x "http://job:wrong@${http_proxy##*@}" "$url")
body=$(`+curl+` -sf -x "$http_proxy" -r 0-4 "$url") || { echo "read of $url failed" >&2; exit 1; }
[ "$body" = hello ] || { echo "read $body" >&2; exit 1; }
printf '{"format":{"format_name":"%s %s %s %s","duration":"20"},"streams":[]}' "$cmdline" "$proxy" "$bare" "$wrong"`)
}

// tokenRecorder is a blob server that keeps the paths it was asked for.
type tokenRecorder struct {
	mu    sync.Mutex
	paths []string
}

func (r *tokenRecorder) seen(req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.paths = append(r.paths, req.URL.Path)
}

func (r *tokenRecorder) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.paths...)
}

// newArgsClient returns a client of a Tools server that runs ffprobe: the
// container's (NewClient, over HTTP) or Orrby's own (NewLocalClient).
func newArgsClient(t *testing.T, local bool, ffprobe string, rec *tokenRecorder) (*Client, string) {
	t.Helper()
	var c *Client
	blobs := blobServer(t, func() *Tokens { return c.Tokens() }, rec.seen)
	blobs.Start()
	host := strings.TrimPrefix(blobs.URL, "http://")
	var err error
	if local {
		c, err = NewLocalClient(ClientConfig{BlobBase: blobs.URL}, Config{
			FFmpeg: "unused", FFprobe: ffprobe, MaxJobs: 1, Timeout: 10 * time.Second,
			Limits: Limits{Memory: 1 << 30, CPUSeconds: 60, Nice: 10},
		})
	} else {
		var s *Server
		s, err = New(Config{FFmpeg: "unused", FFprobe: ffprobe, Allow: []string{host}, MaxJobs: 1, Timeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		service := httptest.NewServer(s.Handler())
		t.Cleanup(service.Close)
		c, err = NewClient(ClientConfig{ServiceURL: service.URL, BlobBase: blobs.URL})
	}
	if err != nil {
		t.Fatal(err)
	}
	return c, host
}

// Any local account can read a process's arguments: they hold neither the
// job's token nor the proxy's credential, in either mode. The program reads
// its input through the proxy, which adds the token, and only with the
// credential of its environment: without it, or with a wrong one, 407.
func TestNoTokenNorCredentialInTheProgramsArguments(t *testing.T) {
	for _, mode := range []struct {
		name  string
		local bool
	}{{"tools container", false}, {"local ffmpeg", true}} {
		t.Run(mode.name, func(t *testing.T) {
			rec := &tokenRecorder{}
			c, host := newArgsClient(t, mode.local, argsScript(t), rec)
			p, err := c.Probe(t.Context(), Grant{Node: "n1", Version: "v1", Size: int64(len(blobContent))})
			if err != nil {
				t.Fatalf("Probe() = %v", err)
			}
			seen := map[string]string{}
			for i, f := range strings.Fields(p.Format) {
				name := []string{"cmdline", "proxy", "bare", "wrong"}[min(i, 3)]
				if b, err := base64.StdEncoding.DecodeString(f); err == nil && i < 2 {
					f = string(b)
				}
				seen[name] = f
			}
			read := func(name string) string { return seen[name] }
			argv := strings.Split(strings.TrimSuffix(read("cmdline"), "\x00"), "\x00")
			cmdline := strings.Join(argv, " ")

			// The token reached the blob server, through the proxy only.
			paths := rec.all()
			if len(paths) != 1 || len(strings.TrimPrefix(paths[0], BlobPath)) != 43 {
				t.Fatalf("the blob server saw %q, want one request with a token", paths)
			}
			token := strings.TrimPrefix(paths[0], BlobPath)
			if strings.Contains(cmdline, token) {
				t.Errorf("the token is in the program's arguments: %s", cmdline)
			}
			if m := tokenInText.FindString(cmdline); m != "" {
				t.Errorf("a token is in the program's arguments: %s", m)
			}

			// The proxy and its credential are in the environment only.
			proxy, err := url.Parse(read("proxy"))
			if err != nil || proxy.User == nil || proxy.User.Username() != "job" || !strings.HasPrefix(proxy.Host, "127.0.0.1:") {
				t.Fatalf("http_proxy = %q, want http://job:<secret>@127.0.0.1:<port>", read("proxy"))
			}
			secret, _ := proxy.User.Password()
			if len(secret) < 43 {
				t.Errorf("the job's secret is %d characters, want 256 bits", len(secret))
			}
			if strings.Contains(cmdline, secret) || strings.Contains(cmdline, "http_proxy") {
				t.Errorf("the proxy or its credential is in the program's arguments: %s", cmdline)
			}
			want := "http://" + host + BlobPath + "job"
			if !strings.Contains(cmdline, " -i "+want+" ") && !strings.HasSuffix(cmdline, " -i "+want) {
				t.Errorf("the input is not %s: %s", want, cmdline)
			}

			// Without the credential, or with a wrong one: 407, and the blob
			// server is never asked (one request above).
			if got := read("bare"); got != "407" {
				t.Errorf("a request without the job's credential = %s, want 407", got)
			}
			if got := read("wrong"); got != "407" {
				t.Errorf("a request with a wrong credential = %s, want 407", got)
			}
			if c.Tokens().Len() != 0 {
				t.Error("the token outlived the job")
			}
			// The proxy is gone with the job.
			if conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(t.Context(), "tcp", proxy.Host); err == nil {
				_ = conn.Close()
				t.Error("the proxy outlived the job")
			}
		})
	}
}

// ffprobeEnvScript stands in for ffprobe: it reads through the proxy of its
// environment (http_proxy), twice (the first and the last bytes), and prints a
// probe whose format names its resource limits.
func ffprobeEnvScript(t *testing.T) string {
	t.Helper()
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("curl is needed to stand in for ffprobe")
	}
	return script(t, "ffprobe", `url=""
while [ $# -gt 0 ]; do
  case "$1" in -i) url="$2"; shift ;; esac
  shift
done
head=$(`+curl+` -sf -x "$http_proxy" -r 0-4 "$url") || { echo "first read of $url failed" >&2; exit 1; }
tail=$(`+curl+` -sf -x "$http_proxy" -r -7 "$url") || { echo "last read of $url failed" >&2; exit 1; }
[ "$head $tail" = "hello content" ] || { echo "read $head $tail from $url" >&2; exit 1; }
lim=$(grep -E "Max (data size|cpu time|file size|core file size)" /proc/$$/limits | tr -s ' ' | tr '\n' ';')
printf '{"format":{"format_name":"%s","duration":"20"},"streams":[]}' "$lim"`)
}

// Without Docker, Orrby runs the Tools server itself: the program reads the
// file only through the job's proxy (told by its environment), with its limits set.
func TestLocalClientReadsThroughTheEnvironmentsProxyWithLimits(t *testing.T) {
	c := newLocal(t, ffprobeEnvScript(t), io.Discard, nil)
	p, err := c.Probe(t.Context(), Grant{Node: "n1", Version: "v1", Size: int64(len(blobContent))})
	if err != nil || p.Duration == nil || *p.Duration != 20 {
		t.Fatalf("Probe() = %+v, %v", p, err)
	}
	for _, want := range []string{
		"Max data size 1073741824 1073741824 bytes",
		"Max cpu time 60 60 seconds",
		"Max file size 0 0 bytes",
		"Max core file size 0 0 bytes",
	} {
		if !strings.Contains(p.Format, want) {
			t.Errorf("the program ran without %q: %s", want, p.Format)
		}
	}
	if c.Tokens().Len() != 0 {
		t.Error("the token outlived the local job")
	}
}

// No byte of the file, and no 407 either, before the limits are set.
func TestTheEnvironmentsProxyWaitsForTheLimits(t *testing.T) {
	var limitedAt, firstRead atomic.Int64
	orig := applyLimits
	t.Cleanup(func() { applyLimits = orig })
	applyLimits = func(pid int, l Limits) error {
		time.Sleep(300 * time.Millisecond)
		limitedAt.Store(time.Now().UnixNano())
		return orig(pid, l)
	}
	c := newLocal(t, ffprobeEnvScript(t), io.Discard, func(*http.Request) {
		firstRead.CompareAndSwap(0, time.Now().UnixNano())
	})
	if _, err := c.Probe(t.Context(), Grant{Node: "n1"}); err != nil {
		t.Fatal(err)
	}
	if firstRead.Load() == 0 || firstRead.Load() < limitedAt.Load() {
		t.Errorf("the file was read %v before the limits were set", time.Duration(limitedAt.Load()-firstRead.Load()))
	}
	firstRead.Store(0)
	applyLimits = func(int, Limits) error { return errors.New("no prlimit here") }
	if _, err := c.Probe(t.Context(), Grant{Node: "n1"}); err == nil || firstRead.Load() != 0 {
		t.Errorf("Probe() with limits that failed = %v, read at %d", err, firstRead.Load())
	}
}

// The proxy of a job answers 407 to a request without its credential, and
// asks for Basic; with it, the job's input URL reads the target, token
// included, and another allowed URL is read as it is.
func TestTheJobsProxyWantsItsCredential(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader("0123456789"))
	}))
	t.Cleanup(media.Close)
	host := strings.TrimPrefix(media.URL, "http://")
	s, err := New(Config{FFmpeg: "a", FFprobe: "b", Allow: []string{host}, MaxJobs: 1, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	target := media.URL + BlobPath + "the-token"
	input, err := jobInput(target)
	if err != nil || input != media.URL+BlobPath+"job" {
		t.Fatalf("jobInput() = %q, %v", input, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	raw, stop, err := s.startJobProxy(ctx, &jobProxy{input: input, target: target})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	withAuth, _ := url.Parse(raw)
	bare := *withAuth
	bare.User = nil
	wrong := *withAuth
	wrong.User = url.UserPassword("job", "not-the-secret")
	through := func(p *url.URL) *http.Client {
		return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(p)}, Timeout: 5 * time.Second}
	}

	for name, p := range map[string]*url.URL{"no credential": &bare, "a wrong one": &wrong} {
		code, _, h := get(t, through(p), input)
		if code != http.StatusProxyAuthRequired || !strings.HasPrefix(h.Get("Proxy-Authenticate"), "Basic ") {
			t.Errorf("%s: status %d, Proxy-Authenticate %q; want 407 and Basic", name, code, h.Get("Proxy-Authenticate"))
		}
	}
	mu.Lock()
	if len(paths) != 0 {
		t.Errorf("the upstream was asked without the credential: %q", paths)
	}
	mu.Unlock()

	code, body, _ := get(t, through(withAuth), input, "Range", "bytes=2-4")
	if code != http.StatusPartialContent || body != "234" {
		t.Errorf("the input with the credential: %d %q", code, body)
	}
	code, _, _ = get(t, through(withAuth), media.URL+"/other")
	if code != http.StatusOK {
		t.Errorf("another allowed URL with the credential: %d", code)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{BlobPath + "the-token", "/other"}; strings.Join(paths, " ") != strings.Join(want, " ") {
		t.Errorf("the upstream saw %q, want %q (the token added to the input only)", paths, want)
	}
	if bytes.Contains([]byte(input), []byte("the-token")) {
		t.Errorf("the input URL holds the token: %s", input)
	}
}
