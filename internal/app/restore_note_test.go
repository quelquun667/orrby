package app

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/serverbackup"
)

// restoreNotes counts the "restore done" lines of the audit log in the
// database at path.
func restoreNotes(t *testing.T, path string) int {
	t.Helper()
	conn, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	var n int
	err = conn.QueryRowContext(context.Background(),
		`SELECT count(*) FROM audit_log WHERE action = ?`, string(audit.BackupRestore)).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// "restore done" goes with the pause, not with what Recover told the
// start: a first start that stops after Recover put the restore in place
// writes nothing, the next one writes it, and the one after it does not
// write it again.
func TestRunNotesTheRestoreOnceAfterAnInterruptedFirstStart(t *testing.T) {
	cfg := restartConfig(t)
	staging := filepath.Join(cfg.DataDir, serverbackup.StagingDir)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	writeServerDB(t, filepath.Join(staging, "orrby.db"), offsiteOn)
	if err := os.WriteFile(filepath.Join(staging, "ready"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stopped after Recover")
	err := Run(t.Context(), Options{Config: cfg, Logger: slog.New(slog.DiscardHandler), Version: "test",
		recover: func(dataDir string, logger *slog.Logger) (bool, error) {
			restored, err := serverbackup.Recover(dataDir, logger)
			if err != nil || !restored {
				t.Errorf("Recover() = %v, %v", restored, err)
			}
			return restored, stop
		}})
	if !errors.Is(err, stop) {
		t.Fatalf("first start: %v", err)
	}
	if n := restoreNotes(t, cfg.DBPath()); n != 0 {
		t.Fatalf("after the interrupted start: %d restore lines, want 0", n)
	}
	for i, want := range []int{1, 1} {
		if err := serveOnce(t, Options{Config: cfg, Logger: slog.New(slog.DiscardHandler), Version: "test"}); err != nil {
			t.Fatalf("start %d: %v", i+2, err)
		}
		if n := restoreNotes(t, cfg.DBPath()); n != want {
			t.Errorf("after start %d: %d restore lines, want %d", i+2, n, want)
		}
	}
}

// A first start that runs to its end writes "restore done" once.
func TestRunNotesTheRestoreOnce(t *testing.T) {
	cfg := restartConfig(t)
	err := serveOnce(t, Options{Config: cfg, Logger: slog.New(slog.DiscardHandler), Version: "test",
		recover: func(dataDir string, _ *slog.Logger) (bool, error) {
			writeServerDB(t, filepath.Join(dataDir, "orrby.db"), offsiteOn)
			return true, nil
		}})
	if err != nil {
		t.Fatalf("Run() = %v", err)
	}
	if err := serveOnce(t, Options{Config: cfg, Logger: slog.New(slog.DiscardHandler), Version: "test"}); err != nil {
		t.Fatalf("second start: %v", err)
	}
	if n := restoreNotes(t, cfg.DBPath()); n != 1 {
		t.Errorf("%d restore lines, want 1", n)
	}
}
