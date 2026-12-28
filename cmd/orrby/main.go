// Command orrby runs the Orrby server; `orrby list`, `orrby install` and
// `orrby uninstall` ask the running server to change its components
// (internal/control).
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/quelquun667/orrby/internal/app"
	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/control"
	"github.com/quelquun667/orrby/internal/quota"
	"github.com/quelquun667/orrby/internal/serverzone"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) > 1 {
		os.Exit(command(os.Args[1:]))
	}
	logger := newDefaultLogger(os.Stdout)
	if err := run(logger); err != nil {
		logger.Error("orrby stopped", "error", err.Error())
		os.Exit(1)
	}
}

// newDefaultLogger is newLogger made the default logger too: the lines of
// slog.Warn (internal/storage) and of the log package (net/http) go through
// the same handler, so they follow the server's zone like the others.
func newDefaultLogger(w io.Writer) *slog.Logger {
	logger := newLogger(w)
	slog.SetDefault(logger)
	return logger
}

// newLogger writes JSON lines whose time is in the server's zone
// (serverzone.Current), which an administrator changes without a restart.
// The lines of tusd go through the same handler (internal/api).
func newLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{ReplaceAttr: logTime}))
}

// logTime puts the time of a line (slog.TimeKey, at the top level only) in
// the server's zone: one atomic load per line, nothing slow. A "time"
// inside a group is a value of the line, left as it is.
func logTime(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.TimeKey && a.Value.Kind() == slog.KindTime {
		a.Value = slog.TimeValue(a.Value.Time().In(serverzone.Current()))
	}
	return a
}

// run reads the configuration and runs Orrby (internal/app) until a signal;
// a restore made at setup restarts it in the same process (app.Serve).
func run(logger *slog.Logger) error {
	// The same file types on every machine (the image has no mime.types).
	if err := quota.RegisterMimeTypes(); err != nil {
		return fmt.Errorf("register the file types: %w", err)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	// Created before the migration, so a stop (docker stop) interrupts the
	// copy taken before migrating cleanly instead of killing it half-written.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return app.Serve(ctx, app.Options{Config: cfg, Logger: logger, Version: version})
}

// command runs `orrby <args>` against the running Orrby of the same data
// directory (ORRBY_DATA_DIR) and returns the exit code.
func command(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return control.ExitFailed
	}
	return control.Main(args, control.Env{
		DataDir: cfg.DataDir, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		Terminal: control.IsTerminal(os.Stdin), Lang: control.LangFromEnv(),
		Stopped: app.Stopped(cfg),
	})
}
