package app

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

// TestStopServerWaitsForHandlers: a request still running past the grace
// period (an upload sending) has its connection closed, and stopServer
// returns only once its handler has returned (it may still be finishing the
// upload), so the database is not closed under it.
func TestStopServerWaitsForHandlers(t *testing.T) {
	handlers := &handlerTracker{}
	started := make(chan struct{})
	var finished atomic.Bool
	srv := &http.Server{
		Handler: handlers.wrap(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			close(started)
			_, _ = io.Copy(io.Discard, r.Body) // until the connection closes
			time.Sleep(300 * time.Millisecond) // the finish
			finished.Store(true)
		})),
		ReadHeaderTimeout: time.Second,
	}
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()

	pr, pw := io.Pipe()
	defer pw.Close() //nolint:errcheck // test
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, "http://"+ln.Addr().String()+"/", pr)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = 1 << 20
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
	}()
	go func() { _, _ = pw.Write([]byte("first bytes")) }()
	<-started

	var logs bytes.Buffer
	start := time.Now()
	stopServer(srv, handlers, slog.New(slog.NewJSONHandler(&logs, nil)), 100*time.Millisecond, 5*time.Second)
	if !finished.Load() {
		t.Fatal("stopServer returned while a handler was still running")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("stopServer took %v", d)
	}
	if !handlers.wait(0) {
		t.Error("handlers still counted after the stop")
	}
}

func TestHandlerTrackerWaitTimesOut(t *testing.T) {
	handlers := &handlerTracker{}
	release := make(chan struct{})
	running := make(chan struct{})
	go handlers.wrap(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(running)
		<-release
	})).ServeHTTP(nil, nil)
	<-running
	if handlers.wait(50 * time.Millisecond) {
		t.Error("wait() = true while a handler runs")
	}
	close(release)
	if !handlers.wait(time.Second) {
		t.Error("wait() = false once the handler returned")
	}
}

func TestLogSetupCode(t *testing.T) {
	cases := []struct {
		name, code, baseURL string
		want                map[string]string // nil: nothing logged
	}{
		{name: "setup done", code: "", baseURL: "https://files.example.com"},
		{
			name: "no base URL", code: "K7QM-4XJ2-PR8T",
			want: map[string]string{"level": "WARN", "setup_code": "K7QM-4XJ2-PR8T"},
		},
		{
			name: "with base URL", code: "K7QM-4XJ2-PR8T", baseURL: "https://files.example.com",
			want: map[string]string{
				"level":      "WARN",
				"setup_code": "K7QM-4XJ2-PR8T",
				"setup_url":  "https://files.example.com/setup#code=K7QM-4XJ2-PR8T",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			logSetupCode(slog.New(slog.NewJSONHandler(&buf, nil)), c.code, c.baseURL)
			if c.want == nil {
				if buf.Len() != 0 {
					t.Fatalf("logged %s, want nothing", buf.String())
				}
				return
			}
			var line map[string]any
			if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
				t.Fatalf("log line %q: %v", buf.String(), err)
			}
			for key, value := range c.want {
				if line[key] != value {
					t.Errorf("%s = %v, want %q", key, line[key], value)
				}
			}
			if _, ok := line["setup_url"]; ok && c.baseURL == "" {
				t.Errorf("setup_url logged without a base URL: %v", line["setup_url"])
			}
			if line["msg"] == "" {
				t.Error("empty message")
			}
		})
	}
}
