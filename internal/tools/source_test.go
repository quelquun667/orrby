package tools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// curlProbe is an ffprobe that reads its input (its last argument) through
// the job's proxy with curl, then prints a probe if the read went through
// and the file is a "video", else fails as ffprobe does.
func curlProbe(t *testing.T) string {
	t.Helper()
	if _, err := os.Stat("/usr/bin/curl"); err != nil {
		t.Fatal("these tests read through the job's proxy with /usr/bin/curl, which this machine lacks: install curl")
	}
	return script(t, "ffprobe", `for a; do in=$a; done
body=$(/usr/bin/curl -sf "$in") || exit 1
[ "$body" = video ] || exit 1
cat <<'EOF'
`+probeJSON+`
EOF`)
}

// A job whose file Orrby refuses (moved, trashed or changed since the token
// was issued) or cuts short fails with source_failed, not unreadable: the
// file may be fine. A file read in full that the program refuses stays
// unreadable.
func TestAJobWhoseSourceFailsIsNotUnreadable(t *testing.T) {
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/refused":
			http.NotFound(w, r)
		case "/cut":
			w.Header().Set("Content-Length", "1000")
			_, _ = w.Write([]byte("vid"))
			w.(http.Flusher).Flush()    // the answer has begun...
			panic(http.ErrAbortHandler) // ...and the connection closes in the middle
		case "/gone":
			panic(http.ErrAbortHandler) // no answer at all
		case "/garbage":
			_, _ = w.Write([]byte("not a video"))
		default:
			_, _ = w.Write([]byte("video"))
		}
	}))
	t.Cleanup(media.Close)
	host := strings.TrimPrefix(media.URL, "http://")
	ts := newServer(t, "unused", curlProbe(t), func(c *Config) { c.Allow = []string{host} })
	for path, want := range map[string]string{"/refused": "source_failed", "/cut": "source_failed", "/gone": "source_failed", "/garbage": "unreadable", "/ok": ""} {
		resp, b := post(t, ts, "/v1/probe", `{"url":"`+media.URL+path+`"}`)
		switch {
		case want == "" && resp.StatusCode != http.StatusOK:
			t.Errorf("%s: status %d body %s, want 200", path, resp.StatusCode, b)
		case want != "" && errCode(t, b) != want:
			t.Errorf("%s: status %d body %s, want %s", path, resp.StatusCode, b, want)
		case want == "source_failed" && resp.StatusCode != http.StatusConflict:
			t.Errorf("%s: status %d, want 409", path, resp.StatusCode)
		}
	}
}

// A partial answer (206) and a range past the end (416) are answers about
// the file, not a refusal of it: what the program makes of them stays
// unreadable.
func TestAPartialAnswerIsNotARefusedSource(t *testing.T) {
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/partial":
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("not a video"))
		default:
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		}
	}))
	t.Cleanup(media.Close)
	host := strings.TrimPrefix(media.URL, "http://")
	ts := newServer(t, "unused", curlProbe(t), func(c *Config) { c.Allow = []string{host} })
	for _, path := range []string{"/partial", "/past-the-end"} {
		_, b := post(t, ts, "/v1/probe", `{"url":"`+media.URL+path+`"}`)
		if got := errCode(t, b); got != "unreadable" {
			t.Errorf("%s: %s, want unreadable", path, b)
		}
	}
}

// A program that ends without an error but with nothing (ffprobe with an
// empty answer, ffmpeg without a frame) on a file Orrby refused is a
// source_failed too.
func TestAnEmptyResultOfARefusedSourceIsSourceFailed(t *testing.T) {
	if _, err := os.Stat("/usr/bin/curl"); err != nil {
		t.Fatal("these tests read through the job's proxy with /usr/bin/curl, which this machine lacks: install curl")
	}
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/refused" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("video"))
	}))
	t.Cleanup(media.Close)
	host := strings.TrimPrefix(media.URL, "http://")
	probe := script(t, "ffprobe", `for a; do in=$a; done
/usr/bin/curl -s "$in" >/dev/null
echo '{}'`)
	ffmpeg := script(t, "ffmpeg", `while [ $# -gt 0 ]; do [ "$1" = -i ] && in=$2; shift; done
/usr/bin/curl -s "$in" >/dev/null
exit 0`)
	ts := newServer(t, ffmpeg, probe, func(c *Config) { c.Allow = []string{host} })
	for _, route := range []string{"/v1/probe", "/v1/poster"} {
		resp, b := post(t, ts, route, `{"url":"`+media.URL+`/refused"}`)
		if resp.StatusCode != http.StatusConflict || errCode(t, b) != "source_failed" {
			t.Errorf("%s refused: status %d body %s, want 409 source_failed", route, resp.StatusCode, b)
		}
		if resp, b := post(t, ts, route, `{"url":"`+media.URL+`/ok"}`); errCode2(b) == "source_failed" {
			t.Errorf("%s ok: status %d body %s, must not be source_failed", route, resp.StatusCode, b)
		}
	}
}

// ffmpeg that ends without an error and without a frame on a file Orrby
// refused (the probe before it went through) is a source_failed too, and
// the same program on a file that was read is only unreadable.
func TestAPosterWithoutAFrameOfARefusedSourceIsSourceFailed(t *testing.T) {
	if _, err := os.Stat("/usr/bin/curl"); err != nil {
		t.Fatal("these tests read through the job's proxy with /usr/bin/curl, which this machine lacks: install curl")
	}
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/refused" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("video"))
	}))
	t.Cleanup(media.Close)
	host := strings.TrimPrefix(media.URL, "http://")
	probe := script(t, "ffprobe", "cat <<'EOF'\n"+probeJSON+"\nEOF")
	ffmpeg := script(t, "ffmpeg", `while [ $# -gt 0 ]; do [ "$1" = -i ] && in=$2; shift; done
/usr/bin/curl -s "$in" >/dev/null
exit 0`)
	ts := newServer(t, ffmpeg, probe, func(c *Config) { c.Allow = []string{host} })
	for path, want := range map[string]string{"/refused": "source_failed", "/ok": "unreadable"} {
		resp, b := post(t, ts, "/v1/poster", `{"url":"`+media.URL+path+`"}`)
		if errCode(t, b) != want {
			t.Errorf("%s: status %d body %s, want %s", path, resp.StatusCode, b, want)
		}
	}
}

// errCode2 is the error code of a body, "" when it is not an error.
func errCode2(b []byte) string {
	var e struct{ Error string }
	_ = json.Unmarshal(b, &e)
	return e.Error
}

// A redirect from the job's source is not a refusal of the file: the
// program follows it through the job's proxy, which checks its target. A
// target that is not allowed ends as an unreadable file, which is not
// tried again, never as source_failed, which would be every 5 minutes.
func TestARedirectOfTheSourceIsNotARefusal(t *testing.T) {
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://not-allowed.invalid/x.mp4", http.StatusFound)
	}))
	t.Cleanup(media.Close)
	host := strings.TrimPrefix(media.URL, "http://")
	ts := newServer(t, "unused", curlProbe(t), func(c *Config) { c.Allow = []string{host} })
	resp, b := post(t, ts, "/v1/probe", `{"url":"`+media.URL+`/x.mp4"}`)
	if resp.StatusCode != http.StatusUnprocessableEntity || errCode(t, b) != "unreadable" {
		t.Errorf("a source that redirects: status %d body %s, want 422 unreadable", resp.StatusCode, b)
	}
}

// A source that stalls is cut when the job's time is up: the answer is the
// timeout, even though the cut also ends the source's body.
func TestAStallingSourceTimesOut(t *testing.T) {
	release := make(chan struct{})
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write([]byte("vid"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); media.Close() })
	host := strings.TrimPrefix(media.URL, "http://")
	ts := newServer(t, "unused", curlProbe(t), func(c *Config) {
		c.Allow = []string{host}
		c.Timeout = 500 * time.Millisecond
	})
	resp, b := post(t, ts, "/v1/probe", `{"url":"`+media.URL+`/x.mp4"}`)
	if resp.StatusCode != http.StatusGatewayTimeout || errCode(t, b) != "timeout" {
		t.Errorf("a source that stalls: status %d body %s, want 504 timeout", resp.StatusCode, b)
	}
}
