// Command orrby-tools is the server of the Tools container: it runs ffmpeg on
// media that Orrby serves over its internal listener. See internal/tools.
//
// "orrby-tools healthcheck" asks the running server whether it is up (the
// image has no shell, no busybox and no wget): it exits 0 when it is.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/quelquun667/orrby/internal/sysmem"
	"github.com/quelquun667/orrby/internal/tools"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("orrby-tools stopped", "error", err.Error())
		os.Exit(1)
	}
}

func listenAddr() string {
	if v := os.Getenv("ORRBY_TOOLS_LISTEN"); v != "" {
		return v
	}
	return ":8081"
}

// serverConfig is the configuration of the Tools container, from its
// environment.
func serverConfig(logger *slog.Logger) (tools.Config, error) {
	// One job at a time: every program of the container runs as the same
	// user, so a job beside another could read its environment (the proxy's
	// credential) and its file; and a sweep before and after each job stops
	// whatever a crafted file left running (tools.Config.Sweep).
	if v := os.Getenv("ORRBY_TOOLS_MAX_JOBS"); v != "" && v != "1" {
		logger.Warn("ORRBY_TOOLS_MAX_JOBS is ignored: the Tools container runs one job at a time", "value", v)
	}
	seconds, err := intEnv("ORRBY_TOOLS_TIMEOUT_SECONDS", 30)
	if err != nil {
		return tools.Config{}, err
	}
	return tools.Config{
		FFmpeg:  envOr("ORRBY_TOOLS_FFMPEG", "/usr/bin/ffmpeg"),
		FFprobe: envOr("ORRBY_TOOLS_FFPROBE", "/usr/bin/ffprobe"),
		Allow:   strings.Split(os.Getenv("ORRBY_TOOLS_ALLOW"), ","),
		MaxJobs: 1,
		Timeout: time.Duration(seconds) * time.Second,
		Logger:  logger,
		Sweep:   true,
		// The container's memory (mem_limit), which caps the pictures a
		// conversion takes.
		ConvertMemory: sysmem.Total(),
		// Written by Orrby at each start into the tools-secret volume.
		SecretFile: envOr("ORRBY_TOOLS_SECRET_FILE", tools.DefaultSecretFile),
	}, nil
}

func run(logger *slog.Logger) error {
	cfg, err := serverConfig(logger)
	if err != nil {
		return err
	}
	srv, err := tools.New(cfg)
	if err != nil {
		return err
	}
	httpSrv := &http.Server{
		Addr:              listenAddr(),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      srv.LongestTimeout() + 10*time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() { errc <- httpSrv.ListenAndServe() }()
	logger.Info("orrby-tools started", "version", version, "addr", httpSrv.Addr, "max_jobs", cfg.MaxJobs, "timeout_seconds", int(cfg.Timeout/time.Second))
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), srv.Timeout()+5*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func healthcheck() int {
	_, port, err := net.SplitHostPort(listenAddr())
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck:", err)
		return 1
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/healthz") //nolint:noctx // a one-shot command with a client timeout
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck:", err)
		return 1
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return 1
	}
	return 0
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func intEnv(key string, def int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s must be a whole number of at least 1", key)
	}
	return n, nil
}
