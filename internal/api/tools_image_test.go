package api

import (
	"bytes"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/tools"
)

// TestToolsImage runs a real job against the Tools image: ffprobe and
// ffmpeg read a video of a managed space through a job token on this
// process's internal listener. tools/test-with-orrby.sh sets it up (the
// Tools container on an internal network, this test binary next to it) and
// gives:
//
//	ORRBY_TEST_TOOLS_URL       the Tools service (http://orrby-tools:8081)
//	ORRBY_TEST_TOOLS_LISTEN    this listener as Tools reaches it (orrby-test:8090)
//	ORRBY_TEST_TOOLS_SECRET    the shared secret the container reads
//	ORRBY_TEST_TOOLS_VIDEO     a video file
//	ORRBY_TEST_TOOLS_DURATION  its duration in seconds
func TestToolsImage(t *testing.T) {
	service := os.Getenv("ORRBY_TEST_TOOLS_URL")
	if service == "" {
		t.Skip("ORRBY_TEST_TOOLS_URL is not set: run tools/test-with-orrby.sh")
	}
	listen := os.Getenv("ORRBY_TEST_TOOLS_LISTEN")
	video, err := os.ReadFile(os.Getenv("ORRBY_TEST_TOOLS_VIDEO")) //nolint:gosec // G703: the video tools/test-with-orrby.sh made
	if err != nil {
		t.Fatal(err)
	}
	duration, err := strconv.ParseFloat(os.Getenv("ORRBY_TEST_TOOLS_DURATION"), 64)
	if err != nil {
		t.Fatal(err)
	}
	f := newFilesEnv(t)
	f.addFile("video", f.adminSpace, "", "clip.mp4", string(video))

	_, port, _ := net.SplitHostPort(listen)
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", ":"+port) //nolint:gosec // G102: the test container is on an internal network only
	if err != nil {
		t.Fatal(err)
	}
	var seen atomic.Int32
	h := f.srv.ToolsHandler()
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Add(1)
		h.ServeHTTP(w, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	c, err := tools.NewClient(tools.ClientConfig{ServiceURL: service, BlobBase: "http://" + listen, Secret: os.Getenv("ORRBY_TEST_TOOLS_SECRET"), Logger: f.srv.logger})
	if err != nil {
		t.Fatal(err)
	}
	f.srv.tools = c
	if err := c.Check(t.Context()); err != nil {
		t.Fatalf("Check() with the sample video = %v", err)
	}
	if !f.srv.ToolsAvailable(t.Context()) {
		t.Fatal("ToolsAvailable() = false")
	}

	seen.Store(0)
	p, _, err := f.srv.ProbeMedia(t.Context(), "video")
	if err != nil {
		t.Fatalf("ProbeMedia() = %v", err)
	}
	if p.Duration == nil || math.Abs(*p.Duration-duration) > 0.1 || len(p.Streams) == 0 || p.Streams[0].Type != "video" {
		t.Fatalf("ProbeMedia() = %+v, want a video of %.1f s", p, duration)
	}
	t.Logf("ffprobe read %.3f s, %d streams (%s), in %d requests to the internal listener", *p.Duration, len(p.Streams), p.Format, seen.Load())

	at := 1.0
	img, _, err := f.srv.MediaPoster(t.Context(), "video", tools.PosterOptions{At: &at, Width: 160})
	if err != nil || !bytes.HasPrefix(img, []byte{0xFF, 0xD8, 0xFF}) {
		t.Fatalf("MediaPoster() = %d bytes, %v; want a JPEG", len(img), err)
	}
	t.Logf("poster: %d bytes of JPEG", len(img))
	if c.Tokens().Len() != 0 {
		t.Errorf("%d tokens left after the jobs", c.Tokens().Len())
	}
}
