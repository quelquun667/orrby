package app

import (
	"bytes"
	"context"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
)

type fakeListener struct{ addr net.Addr }

func (f fakeListener) Accept() (net.Conn, error) { return nil, net.ErrClosed }
func (f fakeListener) Close() error              { return nil }
func (f fakeListener) Addr() net.Addr            { return f.addr }

func TestToolsGuardIP(t *testing.T) {
	at := func(ip string) net.Listener {
		return fakeListener{&net.TCPAddr{IP: net.ParseIP(ip), Port: 8090}}
	}
	set := config.Config{ToolsListen: "orrby-internal:8090"}
	for _, c := range []struct {
		name string
		cfg  config.Config
		ln   net.Listener
		want string
	}{
		{"the tools network", set, at("172.20.0.2"), "172.20.0.2"},
		{"an IPv6 address", set, at("fd00::2"), "fd00::2"},
		{"no Tools service configured", config.Config{}, at("172.20.0.2"), ""},
		{"local ffmpeg", config.Config{FFmpeg: "/usr/bin/ffmpeg"}, at("127.0.0.1"), ""},
		{"no listener", set, nil, ""},
		{"127.0.0.1 is where the health check connects", set, at("127.0.0.1"), ""},
		{"::1 too", set, at("::1"), ""},
		{"another loopback address", set, at("127.0.0.2"), "127.0.0.2"},
	} {
		got := ""
		if ip := toolsGuardIP(c.cfg, c.ln); ip.IsValid() {
			got = ip.String()
		}
		if got != c.want {
			t.Errorf("%s: guard on %q, want %q", c.name, got, c.want)
		}
	}
}

// The main listener answers on every address of the machine; a connection
// made to the address of the internal listener is closed with nothing said
// and nothing logged, the others are served.
func TestRefuseOnAddr(t *testing.T) {
	served := 0
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { served++; w.WriteHeader(http.StatusNoContent) })
	var serverLog bytes.Buffer
	ts := httptest.NewUnstartedServer(refuseOnAddr(netip.MustParseAddr("127.0.0.2"), next))
	ts.Config.ErrorLog = log.New(&serverLog, "", 0)
	ts.Listener = mustListen(t, "0.0.0.0:0")
	ts.Start()
	defer ts.Close()
	port := strconv.Itoa(ts.Listener.Addr().(*net.TCPAddr).Port)
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 5 * time.Second}

	get := func(host string) (int, error) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/api/anything", nil)
		if err != nil {
			return 0, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		_ = resp.Body.Close()
		return resp.StatusCode, nil
	}
	if code, err := get("127.0.0.1"); err != nil || code != http.StatusNoContent {
		t.Fatalf("through 127.0.0.1: %d, %v", code, err)
	}
	for range 3 {
		if code, err := get("127.0.0.2"); err == nil {
			t.Fatalf("through the address of the internal listener: answered %d", code)
		}
	}
	if served != 1 {
		t.Errorf("the handler ran %d times, want 1", served)
	}
	if serverLog.Len() != 0 {
		t.Errorf("a refusal was logged: %q", serverLog.String())
	}
	// No guard: nothing is refused.
	if h := refuseOnAddr(netip.Addr{}, next); h == nil {
		t.Fatal("no handler")
	}
}

func mustListen(t *testing.T, addr string) net.Listener {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

// The whole Orrby: with ORRBY_TOOLS_LISTEN naming one address of the machine,
// the API answers on the others and not on that one, which only serves the
// tokens of the Tools service (404 for anything else).
func TestRunDoesNotServeTheAPIOnTheToolsAddress(t *testing.T) {
	tl := mustListen(t, "127.0.0.2:0")
	toolsPort := tl.Addr().(*net.TCPAddr).Port
	_ = tl.Close()
	dir := t.TempDir()
	cfg := config.Config{
		DataDir: filepath.Join(dir, "data"), MountsDir: filepath.Join(dir, "mnt"), HeavyJobs: 1,
		ToolsListen: net.JoinHostPort("127.0.0.2", strconv.Itoa(toolsPort)), ToolsURL: config.DefaultToolsURL,
	}
	if err := os.Mkdir(cfg.MountsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	ln := mustListen(t, "0.0.0.0:0")
	mainPort := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	logger := slog.New(slog.NewTextHandler(t.Output(), nil))
	go func() { done <- Run(ctx, Options{Config: cfg, Logger: logger, Version: "test", Listener: ln}) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run: %v", err)
			}
		case <-time.After(shutdownGrace + 10*time.Second):
			t.Error("Orrby did not stop")
		}
	}()

	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 5 * time.Second}
	status := func(addr, path string) (int, error) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+path, nil)
		if err != nil {
			return 0, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		_ = resp.Body.Close()
		return resp.StatusCode, nil
	}
	// Adapted (#337): the start is not what this test checks; a loaded
	// CI runner took more than 5 s (startupWait, as in shutdown_test.go).
	schedtest.EventuallyWithin(t, "Orrby to answer", startupWait, func() bool {
		code, err := status("127.0.0.1:"+mainPort, "/healthz")
		return err == nil && code == http.StatusOK
	})
	if code, err := status("127.0.0.2:"+mainPort, "/healthz"); err == nil {
		t.Errorf("the API answered %d on the address of the internal listener", code)
	}
	// The internal listener itself is up, and refuses what is not a token.
	toolsAddr := net.JoinHostPort("127.0.0.2", strconv.Itoa(toolsPort))
	if code, err := status(toolsAddr, "/healthz"); err != nil || code != http.StatusNotFound {
		t.Errorf("internal listener: %d, %v", code, err)
	}
}
