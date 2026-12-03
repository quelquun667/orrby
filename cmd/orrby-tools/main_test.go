package main

import (
	"io"
	"log/slog"
	"testing"
)

// The container runs one job at a time and sweeps stray processes around
// each, whatever ORRBY_TOOLS_MAX_JOBS says.
func TestServerConfigOneJobWithSweep(t *testing.T) {
	t.Setenv("ORRBY_TOOLS_MAX_JOBS", "4")
	t.Setenv("ORRBY_TOOLS_ALLOW", "orrby-internal:8090")
	cfg, err := serverConfig(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxJobs != 1 || !cfg.Sweep {
		t.Fatalf("MaxJobs %d, Sweep %v: want 1 and true", cfg.MaxJobs, cfg.Sweep)
	}
}

// The API asks for Orrby's shared secret by default: no setting turns it off.
func TestServerConfigAsksForTheSecret(t *testing.T) {
	t.Setenv("ORRBY_TOOLS_SECRET_FILE", "")
	cfg, err := serverConfig(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SecretFile != "/tools-secret/secret" {
		t.Fatalf("SecretFile %q", cfg.SecretFile)
	}
}
