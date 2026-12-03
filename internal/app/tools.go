package app

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/tools"
)

// Limits of the local ffmpeg (ORRBY_FFMPEG), which has no container to cap
// it: the same deadline and job count as the Tools container, the memory
// each program may write to (the container has 1 GB for all of them), its
// processor time, and a lower priority than Orrby.
var localTools = tools.Config{
	MaxJobs: 2,
	Timeout: 30 * time.Second,
	Limits:  tools.Limits{Memory: 1 << 30, CPUSeconds: 60, Nice: 10},
	// A conversion may run for the whole of its deadline on two threads.
	ConvertLimits: tools.Limits{CPUSeconds: uint64(2 * tools.DefaultConvertTimeout / time.Second)},
}

// setupTools opens the internal listener and returns the client of the Tools
// service (ORRBY_TOOLS_LISTEN) or of the local ffmpeg (ORRBY_FFMPEG, on a
// listener of the loopback). Neither configured, or a failure (logged): nil.
func setupTools(ctx context.Context, cfg config.Config, logger *slog.Logger) (*tools.Client, net.Listener) {
	addr := cfg.ToolsListen
	if addr == "" && cfg.FFmpeg == "" {
		return nil, nil
	}
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		logger.Error("tools: the internal listener did not start: video previews wait for it",
			"listen", addr, "error", err.Error())
		return nil, nil
	}
	// A name can resolve to every interface (a line of /etc/hosts, a DNS
	// name such as 0.0.0.0.nip.io), which ORRBY_TOOLS_LISTEN's check cannot
	// see: what was bound is checked, and every interface is refused.
	if a, ok := ln.Addr().(*net.TCPAddr); !ok || a.IP.IsUnspecified() {
		_ = ln.Close()
		logger.Error("tools: the internal listener would listen on every interface: not started, video previews wait for it (ORRBY_TOOLS_LISTEN must name Orrby on the internal network only)",
			"listen", addr)
		return nil, nil
	}
	var c *tools.Client
	if cfg.ToolsListen != "" {
		// The URL keeps the configured host: the name the Tools service
		// resolves and checks against its ORRBY_TOOLS_ALLOW.
		// A new secret at each start, in the volume both containers mount.
		// Without it the Tools service refuses every job (401), which the
		// client logs with the reason; Orrby starts anyway.
		secret, serr := tools.WriteSecret(cfg.ToolsSecretFile)
		if serr != nil {
			logger.Error("tools: the shared secret of the Tools container could not be written: the Tools container will refuse Orrby; mount the tools-secret volume (docs/upgrade.md)",
				"file", cfg.ToolsSecretFile, "error", serr.Error())
		}
		c, err = tools.NewClient(tools.ClientConfig{ServiceURL: cfg.ToolsURL, BlobBase: "http://" + cfg.ToolsListen, Secret: secret, Logger: logger})
	} else {
		local := localTools
		local.FFmpeg, local.FFprobe = cfg.FFmpeg, cfg.FFprobe
		c, err = tools.NewLocalClient(tools.ClientConfig{BlobBase: "http://" + ln.Addr().String(), Logger: logger}, local)
	}
	if err != nil {
		_ = ln.Close()
		logger.Error("tools: not started: video previews wait for it", "error", err.Error())
		return nil, nil
	}
	if cfg.ToolsListen != "" {
		logger.Info("tools: internal listener for the Tools service", "addr", ln.Addr().String(), "service", cfg.ToolsURL)
	} else {
		logger.Info("tools: ffmpeg of this machine, run by Orrby", "ffmpeg", cfg.FFmpeg, "ffprobe", cfg.FFprobe,
			"internal_listener", ln.Addr().String())
	}
	return c, ln
}

// serveTools serves h on ln, the internal listener, until the returned stop.
// A request may stream for as long as a token lives.
func serveTools(ln net.Listener, h http.Handler, logger *slog.Logger) (stop func()) {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      tools.ConvertTokenTTL,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 << 10,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("tools: internal listener stopped", "error", err.Error())
		}
	}()
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			_ = srv.Close()
		}
		<-done
	}
}

// toolsGuardIP is the address the main listener must not answer on: the one
// the internal listener of the Tools service is bound to (ORRBY_TOOLS_LISTEN).
// The main listener is on every interface, so without this guard the API
// would also answer on Orrby's address of the `tools` network, where a
// compromised Tools container is, and a trusted proxy range that happens to
// cover that network would make it believe a forged X-Forwarded-For. The
// zero value means no guard: no service configured (the local ffmpeg has a
// listener on the loopback only), or 127.0.0.1 and ::1, where no other
// container comes from and where Orrby's own health check connects.
func toolsGuardIP(cfg config.Config, ln net.Listener) netip.Addr {
	if cfg.ToolsListen == "" || ln == nil {
		return netip.Addr{}
	}
	a, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return netip.Addr{}
	}
	ip, ok := netip.AddrFromSlice(a.IP)
	if !ok || ip.Unmap() == netip.AddrFrom4([4]byte{127, 0, 0, 1}) || ip == netip.IPv6Loopback() || ip.Unmap().IsUnspecified() {
		return netip.Addr{}
	}
	return ip.Unmap()
}

// refuseOnAddr closes, without an answer and without a log line, every
// connection of the main listener that was made to ip, the address of the
// internal listener. A zero ip changes nothing.
func refuseOnAddr(ip netip.Addr, next http.Handler) http.Handler {
	if !ip.IsValid() {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr); ok {
			if local, ok := netip.AddrFromSlice(a.IP); ok && local.Unmap() == ip {
				// net/http closes the connection and logs nothing for this value.
				panic(http.ErrAbortHandler)
			}
		}
		next.ServeHTTP(w, r)
	})
}
