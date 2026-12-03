package app

import (
	"bytes"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/tools"
)

func TestSetupTools(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))

	if c, ln := setupTools(t.Context(), config.Config{}, logger); c != nil || ln != nil {
		t.Fatal("a client without ORRBY_TOOLS_LISTEN nor ORRBY_FFMPEG")
	}

	// The local ffmpeg reads through a listener of the loopback only.
	c, ln := setupTools(t.Context(), config.Config{FFmpeg: "/usr/bin/ffmpeg", FFprobe: "/usr/bin/ffprobe"}, logger)
	if c == nil || ln == nil {
		t.Fatalf("local ffmpeg: no client:\n%s", logs.String())
	}
	if ip := ln.Addr().(*net.TCPAddr).IP; !ip.IsLoopback() {
		t.Errorf("the local internal listener is on %v, not the loopback", ip)
	}
	stop := serveTools(ln, http.NotFoundHandler(), logger)
	stop()

	// The Tools service: the listener is where ORRBY_TOOLS_LISTEN says.
	c, ln = setupTools(t.Context(), config.Config{ToolsListen: "127.0.0.1:0", ToolsURL: config.DefaultToolsURL}, logger)
	if c == nil || ln == nil {
		t.Fatalf("Tools service: no client:\n%s", logs.String())
	}
	_ = ln.Close()

	// A listener that cannot start is logged, and Orrby goes on without.
	logs.Reset()
	if c, ln := setupTools(t.Context(), config.Config{ToolsListen: "orrby-nowhere.invalid:8090", ToolsURL: config.DefaultToolsURL}, logger); c != nil || ln != nil {
		t.Fatal("a client without its listener")
	}
	if !strings.Contains(logs.String(), "internal listener did not start") {
		t.Errorf("the failure was not logged:\n%s", logs.String())
	}
	var none *tools.Client
	if none.Available(t.Context()) {
		t.Error("no client is available")
	}
}
