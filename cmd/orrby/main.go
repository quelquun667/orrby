// Command orrby runs the Orrby server; `orrby list`, `orrby install` and
// `orrby uninstall` ask the running server to change its components
// (internal/control).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/quelquun667/orrby/internal/app"
	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/control"
	"github.com/quelquun667/orrby/internal/quota"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) > 1 {
		os.Exit(command(os.Args[1:]))
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("orrby stopped", "error", err.Error())
		os.Exit(1)
	}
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
