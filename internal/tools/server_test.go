package tools

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const allowedHost = "orrby:8081"
const okURL = "http://orrby:8081/media/v.mp4"

// script writes an executable shell script and returns its path.
func script(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil { //nolint:gosec // a script must be executable
		t.Fatal(err)
	}
	return p
}

// fileWritesAllowed lets the fake programs of a test record what they were
// given in a file: applyLimits forbids every program to write one
// (RLIMIT_FSIZE 0), and these tests check something else. Its limits are
// tested in limits_linux_test.go.
func fileWritesAllowed(t *testing.T) {
	t.Helper()
	orig := applyLimits
	t.Cleanup(func() { applyLimits = orig })
	applyLimits = func(int, Limits) error { return nil }
}

const probeJSON = `{"format":{"format_name":"mov,mp4,m4a,3gp,3g2,mj2","duration":"20.000000","size":"1234","bit_rate":"N/A"},
"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":1280,"height":720,"duration":"20.0","avg_frame_rate":"30000/1001","side_data_list":[{"rotation":-90}]},
{"index":1,"codec_type":"audio","codec_name":"aac","sample_rate":"48000","channels":2,"duration":"N/A","avg_frame_rate":"0/0"}]}`

func newServer(t *testing.T, ffmpeg, ffprobe string, mutate ...func(*Config)) *httptest.Server {
	t.Helper()
	cfg := Config{FFmpeg: ffmpeg, FFprobe: ffprobe, Allow: []string{allowedHost}, MaxJobs: 2, Timeout: 5 * time.Second}
	for _, m := range mutate {
		m(&cfg)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

// reply is what a call answered; the body is already read and closed.
type reply struct {
	StatusCode int
	Header     http.Header
}

func post(t *testing.T, ts *httptest.Server, route, body string) (reply, []byte) {
	t.Helper()
	resp, err := http.Post(ts.URL+route, "application/json", strings.NewReader(body)) //nolint:noctx // test
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	_ = resp.Body.Close()
	return reply{StatusCode: resp.StatusCode, Header: resp.Header}, buf.Bytes()
}

func errCode(t *testing.T, b []byte) string {
	t.Helper()
	var e struct{ Error string }
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatalf("not an error body: %q", b)
	}
	return e.Error
}

func TestNewRejectsBadConfig(t *testing.T) {
	good := Config{FFmpeg: "a", FFprobe: "b", Allow: []string{"orrby:8081"}, MaxJobs: 1, Timeout: time.Second}
	if _, err := New(good); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Config){
		"no allow list":     func(c *Config) { c.Allow = nil },
		"empty entry":       func(c *Config) { c.Allow = []string{""} },
		"host without port": func(c *Config) { c.Allow = []string{"orrby"} },
		"url as entry":      func(c *Config) { c.Allow = []string{"http://orrby:8081"} },
		"no jobs":           func(c *Config) { c.MaxJobs = 0 },
		"no timeout":        func(c *Config) { c.Timeout = 0 },
		"no ffmpeg":         func(c *Config) { c.FFmpeg = "" },
	} {
		c := good
		mutate(&c)
		if _, err := New(c); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestURLsOutsideTheAllowListAreRefused(t *testing.T) {
	// A program that must never run: it would leave a marker.
	marker := filepath.Join(t.TempDir(), "ran")
	prog := script(t, "p", `touch `+marker)
	ts := newServer(t, prog, prog)
	for _, u := range []string{
		"http://evil:8081/x.mp4",
		"http://orrby:9999/x.mp4",
		"http://orrby/x.mp4",
		"https://orrby:8081/x.mp4",
		"file:///etc/passwd",
		"http://user:pw@orrby:8081/x.mp4",
		"http://orrby:8081@evil:80/x.mp4",
		"http://orrby:8081/x.mp4#frag",
		"http://orrby:8081/x\n.mp4",
		"-i http://orrby:8081/x.mp4",
		"",
	} {
		for _, route := range []string{"/v1/probe", "/v1/poster"} {
			body, _ := json.Marshal(map[string]string{"url": u})
			resp, b := post(t, ts, route, string(body))
			if resp.StatusCode != http.StatusForbidden || errCode(t, b) != "url_not_allowed" {
				t.Errorf("%s %q: status %d body %s", route, u, resp.StatusCode, b)
			}
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a program ran for a refused URL")
	}
}

func TestBadRequests(t *testing.T) {
	prog := script(t, "p", `exit 1`)
	ts := newServer(t, prog, prog)
	big := `{"url":"` + okURL + `","pad":"` + strings.Repeat("a", 8000) + `"}`
	for name, body := range map[string]string{
		"not json":      `nope`,
		"unknown field": `{"url":"` + okURL + `","extra":1}`,
		"too big":       big,
		"negative at":   `{"url":"` + okURL + `","at":-1}`,
		"wide":          `{"url":"` + okURL + `","width":99999}`,
	} {
		resp, b := post(t, ts, "/v1/poster", body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d body %s", name, resp.StatusCode, b)
		}
	}
}

func TestProbeAnswersASubset(t *testing.T) {
	args := filepath.Join(t.TempDir(), "args")
	fileWritesAllowed(t)
	ffprobe := script(t, "ffprobe", `printf '%s\n' "$@" > `+args+"\ncat <<'EOF'\n"+probeJSON+"\nEOF")
	ts := newServer(t, "unused", ffprobe)
	resp, b := post(t, ts, "/v1/probe", `{"url":"`+okURL+`"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, b)
	}
	var p Probe
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if p.Format != "mov,mp4,m4a,3gp,3g2,mj2" || p.Duration == nil || *p.Duration != 20 || p.Size == nil || *p.Size != 1234 || p.BitRate != nil {
		t.Errorf("format: %+v", p)
	}
	if len(p.Streams) != 2 {
		t.Fatalf("streams: %+v", p.Streams)
	}
	v, a := p.Streams[0], p.Streams[1]
	if v.Type != "video" || v.Width != 1280 || v.Height != 720 || v.FrameRate == nil || *v.FrameRate != 29.97 || v.Rotation == nil || *v.Rotation != -90 {
		t.Errorf("video: %+v", v)
	}
	if a.Type != "audio" || a.SampleHz == nil || *a.SampleHz != 48000 || a.Channels != 2 || a.Duration != nil || a.FrameRate != nil {
		t.Errorf("audio: %+v", a)
	}
	got, _ := os.ReadFile(args) //nolint:gosec // G304: a path of this test
	for _, want := range []string{"-protocol_whitelist\nhttp,tcp\n", "-format_whitelist\n", "-rw_timeout\n", "-i\n" + okURL + "\n"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("ffprobe args lack %q:\n%s", want, got)
		}
	}
}

func TestProbeLimitsStreamsAndRefusesGarbage(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"format":{"format_name":"mpegts"},"streams":[`)
	for i := 0; i < 40; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`{"index":` + strconv.Itoa(i) + `,"codec_type":"data"}`)
	}
	sb.WriteString(`]}`)
	many := script(t, "ffprobe", "cat <<'EOF'\n"+sb.String()+"\nEOF")
	ts := newServer(t, "unused", many)
	_, b := post(t, ts, "/v1/probe", `{"url":"`+okURL+`"}`)
	var p Probe
	if err := json.Unmarshal(b, &p); err != nil || len(p.Streams) != maxStreams || !p.Truncated {
		t.Errorf("streams %d truncated %v err %v", len(p.Streams), p.Truncated, err)
	}

	for name, body := range map[string]string{
		"not json":  "echo hello",
		"no format": `echo '{"streams":[]}'`,
		"exit 1":    "echo 'moov atom not found' >&2; exit 1",
	} {
		ts := newServer(t, "unused", script(t, "ffprobe", body))
		resp, b := post(t, ts, "/v1/probe", `{"url":"`+okURL+`"}`)
		if resp.StatusCode != http.StatusUnprocessableEntity || errCode(t, b) != "unreadable" {
			t.Errorf("%s: status %d body %s", name, resp.StatusCode, b)
		}
		if strings.Contains(string(b), "moov") {
			t.Errorf("%s: the program's stderr reached the client: %s", name, b)
		}
	}
}

// alive reports whether a process exists.
func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestDeadlineKillsTheWholeProcessGroupAndTheServerKeepsServing(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	// The child starts a grandchild, as a crafted file could not but a bug might.
	fileWritesAllowed(t)
	slow := script(t, "ffprobe", `sleep 60 & echo $! > `+pidFile+"\nwait")
	ts := newServer(t, "unused", slow, func(c *Config) { c.Timeout = 400 * time.Millisecond })
	start := time.Now()
	resp, b := post(t, ts, "/v1/probe", `{"url":"`+okURL+`"}`)
	if resp.StatusCode != http.StatusGatewayTimeout || errCode(t, b) != "timeout" {
		t.Fatalf("status %d body %s", resp.StatusCode, b)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("took %s", d)
	}
	raw, err := os.ReadFile(pidFile) //nolint:gosec // G304: a path of this test
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	deadline := time.Now().Add(2 * time.Second)
	for alive(pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if alive(pid) {
		t.Fatal("the grandchild survived the deadline")
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	// Still serving: the next job (a bad URL, no program) and a health check.
	if resp, _ := post(t, ts, "/v1/probe", `{"url":"http://x:1/"}`); resp.StatusCode != http.StatusForbidden {
		t.Errorf("after the timeout: status %d", resp.StatusCode)
	}
	hz, err := http.Get(ts.URL + "/healthz") //nolint:noctx // test
	if err != nil {
		t.Fatal(err)
	}
	_ = hz.Body.Close()
	if hz.StatusCode != http.StatusNoContent {
		t.Errorf("healthz: status %d", hz.StatusCode)
	}
}

func TestOutputOverTheCapStopsTheProgram(t *testing.T) {
	probe := script(t, "ffprobe", "cat <<'EOF'\n"+probeJSON+"\nEOF")
	// 8 MiB of output, then it would sleep: it must be killed, not waited for.
	flood := script(t, "ffmpeg", `head -c 8388608 /dev/zero; sleep 30`)
	ts := newServer(t, flood, probe)
	start := time.Now()
	resp, b := post(t, ts, "/v1/poster", `{"url":"`+okURL+`"}`)
	if resp.StatusCode != http.StatusUnprocessableEntity || errCode(t, b) != "too_large" {
		t.Fatalf("status %d body %.200s", resp.StatusCode, b)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("took %s", d)
	}
}

func TestBusyWhenAllSlotsAreTaken(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started")
	slow := script(t, "ffprobe", `touch `+started+"\nsleep 1\necho '{\"format\":{\"format_name\":\"mov\"},\"streams\":[]}'")
	ts := newServer(t, "unused", slow, func(c *Config) { c.MaxJobs = 1 })
	first := make(chan int)
	go func() {
		resp, _ := post(t, ts, "/v1/probe", `{"url":"`+okURL+`"}`)
		first <- resp.StatusCode
	}()
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(started); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	resp, b := post(t, ts, "/v1/probe", `{"url":"`+okURL+`"}`)
	if resp.StatusCode != http.StatusServiceUnavailable || errCode(t, b) != "busy" || resp.Header.Get("Retry-After") == "" {
		t.Errorf("second job: status %d body %s", resp.StatusCode, b)
	}
	if code := <-first; code != 200 {
		t.Errorf("first job: status %d", code)
	}
	// The slot is free again.
	if resp, _ := post(t, ts, "/v1/probe", `{"url":"`+okURL+`"}`); resp.StatusCode != 200 {
		t.Errorf("after the first job: status %d", resp.StatusCode)
	}
}

func TestPosterPicksTheFrameAndScales(t *testing.T) {
	args := filepath.Join(t.TempDir(), "args")
	ffprobe := script(t, "ffprobe", "cat <<'EOF'\n"+probeJSON+"\nEOF")
	fileWritesAllowed(t)
	ffmpeg := script(t, "ffmpeg", `printf '%s\n' "$@" > `+args+"\nprintf 'JPEGBYTES'")
	ts := newServer(t, ffmpeg, ffprobe)
	resp, b := post(t, ts, "/v1/poster", `{"url":"`+okURL+`","width":320}`)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/jpeg" || string(b) != "JPEGBYTES" {
		t.Fatalf("status %d type %q body %q", resp.StatusCode, resp.Header.Get("Content-Type"), b)
	}
	got, _ := os.ReadFile(args) //nolint:gosec // G304: a path of this test
	for _, want := range []string{"-ss\n2.000\n", "min(320,iw)", "-frames:v\n1\n", "-protocol_whitelist\nhttp,tcp\n", "-an\n", "-threads\n1\n", "-i\n" + okURL + "\n"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("ffmpeg args lack %q:\n%s", want, got)
		}
	}
	// An explicit position wins, and one past the end falls back to the start.
	post(t, ts, "/v1/poster", `{"url":"`+okURL+`","at":7.5}`)
	got, _ = os.ReadFile(args) //nolint:gosec // G304: a path of this test
	if !strings.Contains(string(got), "-ss\n7.500\n") || !strings.Contains(string(got), "min(640,iw)") {
		t.Errorf("explicit position:\n%s", got)
	}
	post(t, ts, "/v1/poster", `{"url":"`+okURL+`","at":99}`)
	got, _ = os.ReadFile(args) //nolint:gosec // G304: a path of this test
	if !strings.Contains(string(got), "-ss\n0.000\n") {
		t.Errorf("past the end:\n%s", got)
	}
}

func TestPosterRetriesAtTheStartWhenTheSeekGivesNothing(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	ffprobe := script(t, "ffprobe", "cat <<'EOF'\n"+probeJSON+"\nEOF")
	// Nothing for a seek, a picture for the start.
	fileWritesAllowed(t)
	ffmpeg := script(t, "ffmpeg", `echo "$@" >> `+calls+"\ncase \"$*\" in *'-ss 0.000'*) printf 'FIRSTFRAME';; esac")
	ts := newServer(t, ffmpeg, ffprobe)
	_, b := post(t, ts, "/v1/poster", `{"url":"`+okURL+`"}`)
	if string(b) != "FIRSTFRAME" {
		t.Fatalf("body %q", b)
	}
	if raw, _ := os.ReadFile(calls); strings.Count(string(raw), "\n") != 2 { //nolint:gosec // G304: a path of this test
		t.Errorf("calls:\n%s", raw)
	}
	// Nothing at all: unreadable, not an empty 200.
	empty := script(t, "ffmpeg", `true`)
	ts = newServer(t, empty, ffprobe)
	resp, b := post(t, ts, "/v1/poster", `{"url":"`+okURL+`"}`)
	if resp.StatusCode != http.StatusUnprocessableEntity || errCode(t, b) != "unreadable" {
		t.Errorf("status %d body %s", resp.StatusCode, b)
	}
}

func TestPosterRefusesFramesTooBigAndFilesWithoutVideo(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	ffmpeg := script(t, "ffmpeg", `touch `+marker)
	huge := script(t, "ffprobe", `echo '{"format":{"format_name":"mov"},"streams":[{"index":0,"codec_type":"video","width":65535,"height":65535}]}'`)
	ts := newServer(t, ffmpeg, huge)
	resp, b := post(t, ts, "/v1/poster", `{"url":"`+okURL+`"}`)
	if resp.StatusCode != http.StatusUnprocessableEntity || errCode(t, b) != "too_large" {
		t.Errorf("huge: status %d body %s", resp.StatusCode, b)
	}
	audio := script(t, "ffprobe", `echo '{"format":{"format_name":"mp3"},"streams":[{"index":0,"codec_type":"audio"}]}'`)
	ts = newServer(t, ffmpeg, audio)
	resp, b = post(t, ts, "/v1/poster", `{"url":"`+okURL+`"}`)
	if resp.StatusCode != http.StatusUnprocessableEntity || errCode(t, b) != "unreadable" {
		t.Errorf("audio: status %d body %s", resp.StatusCode, b)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("ffmpeg ran for a frame over the limit or a file without video")
	}
}

func TestProgramsRunWithAnEmptyEnvironment(t *testing.T) {
	t.Setenv("ORRBY_TOOLS_SECRET", "leak")
	out := filepath.Join(t.TempDir(), "env")
	fileWritesAllowed(t)
	ffprobe := script(t, "ffprobe", `env > `+out+"\necho '{\"format\":{\"format_name\":\"mov\"},\"streams\":[]}'")
	ts := newServer(t, "unused", ffprobe)
	post(t, ts, "/v1/probe", `{"url":"`+okURL+`"}`)
	raw, _ := os.ReadFile(out) //nolint:gosec // G304: a path of this test
	if strings.Contains(string(raw), "leak") {
		t.Errorf("the environment reached the program: %s", raw)
	}
}
