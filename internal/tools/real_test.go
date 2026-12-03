package tools

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestRealFFmpegReadsThroughTheJobsProxy runs the real ffprobe and ffmpeg in
// Orrby's local mode (NewLocalClient, with its limits): they read the sample
// video (index at the end, several Range requests) through the job's proxy,
// whose credential they find in their environment after a 407, and their
// arguments, read in /proc as the job starts, hold neither the token nor the
// credential. tools/test-with-orrby.sh runs it inside the Tools image:
//
//	ORRBY_TEST_FFPROBE  the path of ffprobe (/usr/bin/ffprobe)
//	ORRBY_TEST_FFMPEG   the path of ffmpeg (/usr/bin/ffmpeg)
func TestRealFFmpegReadsThroughTheJobsProxy(t *testing.T) {
	ffprobe, ffmpeg := os.Getenv("ORRBY_TEST_FFPROBE"), os.Getenv("ORRBY_TEST_FFMPEG")
	if ffprobe == "" || ffmpeg == "" {
		t.Skip("ORRBY_TEST_FFPROBE and ORRBY_TEST_FFMPEG are not set: run tools/test-with-orrby.sh")
	}
	type started struct{ cmdline, environ string }
	var mu sync.Mutex
	var jobs []started
	orig := applyLimits
	t.Cleanup(func() { applyLimits = orig })
	applyLimits = func(pid int, l Limits) error {
		// The program has read nothing yet: the proxy waits for this to
		// return. Its exec may still be finishing: the kernel closes the
		// descriptor Start waits on before it sets up the new arguments and
		// environment, and /proc reads them as empty until then. Wait for
		// both, so that an empty read never passes the checks below.
		var cmd, env []byte
		var err1, err2 error
		for deadline := time.Now().Add(5 * time.Second); ; {
			cmd, err1 = os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
			env, err2 = os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
			if err1 != nil || err2 != nil || (len(cmd) > 0 && len(env) > 0) || time.Now().After(deadline) {
				break
			}
			time.Sleep(time.Millisecond)
		}
		if err1 != nil || err2 != nil || len(cmd) == 0 || len(env) == 0 {
			t.Errorf("read /proc of the program: %d bytes of arguments (%v), %d of environment (%v)", len(cmd), err1, len(env), err2)
		}
		mu.Lock()
		jobs = append(jobs, started{string(bytes.ReplaceAll(cmd, []byte{0}, []byte{' '})), string(env)})
		mu.Unlock()
		return orig(pid, l)
	}

	var requests sync.Map // token -> count
	var c *Client
	blobs := blobServer(t, func() *Tokens { return c.Tokens() }, func(r *http.Request) {
		n, _ := requests.LoadOrStore(strings.TrimPrefix(r.URL.Path, BlobPath), new(int))
		mu.Lock()
		*n.(*int)++
		mu.Unlock()
	})
	blobs.Start()
	var logs bytes.Buffer
	var logMu sync.Mutex
	logger := slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		logMu.Lock()
		defer logMu.Unlock()
		return logs.Write(p)
	}), &slog.HandlerOptions{Level: slog.LevelDebug}))
	var err error
	c, err = NewLocalClient(ClientConfig{BlobBase: blobs.URL, Logger: logger}, Config{
		FFmpeg: ffmpeg, FFprobe: ffprobe, MaxJobs: 2, Timeout: 30 * time.Second,
		Limits: Limits{Memory: 1 << 30, CPUSeconds: 60, Nice: 10},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := c.Check(t.Context()); err != nil {
		t.Fatalf("Check() with the real ffprobe = %v\n%s", err, logs.String())
	}
	img, err := c.Poster(t.Context(), Grant{Sample: true}, PosterOptions{Width: 32})
	if err != nil || !bytes.HasPrefix(img, []byte{0xFF, 0xD8, 0xFF}) {
		t.Fatalf("Poster() = %d bytes, %v; want a JPEG\n%s", len(img), err, logs.String())
	}

	mu.Lock()
	defer mu.Unlock()
	tokens := 0
	requests.Range(func(k, v any) bool {
		tokens++
		t.Logf("token %s...: %d requests to the blob server", k.(string)[:6], *v.(*int))
		return true
	})
	if len(jobs) < 3 || tokens != 2 {
		t.Fatalf("%d programs started for %d tokens, want 3 (probe, then probe and frame) for 2", len(jobs), tokens)
	}
	for _, j := range jobs {
		requests.Range(func(k, _ any) bool {
			if strings.Contains(j.cmdline, k.(string)) {
				t.Errorf("a token is in the arguments: %s", j.cmdline)
			}
			return true
		})
		var proxy string
		for _, kv := range strings.Split(j.environ, "\x00") {
			if v, ok := strings.CutPrefix(kv, "http_proxy="); ok {
				proxy = v
			}
		}
		u, err := url.Parse(proxy)
		secret, _ := u.User.Password()
		if err != nil || secret == "" {
			t.Fatalf("no credential in the environment: %q", j.environ)
		}
		if strings.Contains(j.cmdline, secret) || strings.Contains(j.cmdline, "http_proxy") {
			t.Errorf("the credential is in the arguments: %s", j.cmdline)
		}
		// Checked above: no token in them.
		t.Logf("arguments: %s", j.cmdline)
	}
	logMu.Lock()
	asked := strings.Count(logs.String(), "asked for the job's credential")
	refused := strings.Count(logs.String(), "tools proxy refused")
	logMu.Unlock()
	t.Logf("the proxies answered 407 to %d requests without the credential; %d refusals", asked, refused)
	if asked == 0 {
		t.Log("ffmpeg sent the credential at once (no 407)")
	}
	if refused != 0 {
		t.Errorf("the proxy refused requests of the programs:\n%s", logs.String())
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

var _ io.Writer = writerFunc(nil)
