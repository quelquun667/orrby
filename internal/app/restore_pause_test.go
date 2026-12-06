package app

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/serverbackup"
)

// offsiteOn is the setting of an off-site copy that is on, as the old
// server's backup brings it.
const offsiteOn = `{"enabled":true,"endpoint":"https://s3.example.org","region":"us-east-1",` +
	`"bucket":"alex-copies","prefix":"orrby-backups/","path_style":false,"keep":2}`

// writeServerDB writes at path a migrated database, set up, with the
// off-site copy's setting.
func writeServerDB(t *testing.T, path, offsite string) {
	t.Helper()
	ctx := context.Background()
	conn, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := db.Migrate(ctx, conn, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ('setup_done', 'true'), `+
		`('backup.offsite', ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, offsite); err != nil {
		t.Fatal(err)
	}
}

// offsiteOf reads the off-site copy's setting of the database at path.
func offsiteOf(t *testing.T, path string) (enabled, paused bool) {
	t.Helper()
	conn, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	var raw string
	if err := conn.QueryRowContext(context.Background(), `SELECT value FROM settings WHERE key = 'backup.offsite'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var set struct {
		Enabled bool `json:"enabled"`
		Paused  bool `json:"paused_after_restore"`
	}
	if err := json.Unmarshal([]byte(raw), &set); err != nil {
		t.Fatal(err)
	}
	return set.Enabled, set.Paused
}

// serveOnce runs Orrby with o until it answers, then stops it: the error
// of Run.
func serveOnce(t *testing.T, o Options) error {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	o.Listener = ln
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, o) }()
	served := false
	deadline := time.Now().Add(startupWait)
	for !served && time.Now().Before(deadline) {
		select {
		case err := <-done:
			return err
		case <-time.After(20 * time.Millisecond):
		}
		served = get(t, ln.Addr().String(), "/healthz") != ""
	}
	if !served {
		t.Fatal("Orrby did not answer")
	}
	cancel()
	select {
	case err := <-done:
		return err
	case <-time.After(shutdownGrace + 5*time.Second):
		t.Fatal("Run did not stop")
		return nil
	}
}

// The first start of a restored server (Recover reports it) turns off the
// off-site copy the restored database brings, before it serves.
func TestRunPausesTheOffsiteCopyOfARestoredServer(t *testing.T) {
	cfg := restartConfig(t)
	err := serveOnce(t, Options{Config: cfg, Logger: slog.New(slog.DiscardHandler), Version: "test",
		recover: func(dataDir string, _ *slog.Logger) (bool, error) {
			writeServerDB(t, filepath.Join(dataDir, "orrby.db"), offsiteOn)
			return true, nil
		}})
	if err != nil {
		t.Fatalf("Run() = %v", err)
	}
	if enabled, paused := offsiteOf(t, cfg.DBPath()); enabled || !paused {
		t.Errorf("after the first start: enabled %v, paused_after_restore %v; want off and paused", enabled, paused)
	}
}

// A first start that stops after Recover put the restore in place (here a
// stop right after it, as a failed migration or a killed process would)
// leaves the mark: the next start, which Recover tells nothing, pauses the
// copy, then removes the mark, and the start after it leaves alone a copy
// an administrator turned on again.
func TestRunPausesAfterAnInterruptedFirstStart(t *testing.T) {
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
	if _, err := os.Stat(staging); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the staging folder is left: %v", err)
	}
	if enabled, _ := offsiteOf(t, cfg.DBPath()); !enabled {
		t.Fatal("the copy is off before any start paused it")
	}

	if err := serveOnce(t, Options{Config: cfg, Logger: slog.New(slog.DiscardHandler), Version: "test"}); err != nil {
		t.Fatalf("second start: %v", err)
	}
	if enabled, paused := offsiteOf(t, cfg.DBPath()); enabled || !paused {
		t.Errorf("after the second start: enabled %v, paused_after_restore %v; want off and paused", enabled, paused)
	}
	if pending, err := serverbackup.PausePending(cfg.DataDir); err != nil || pending {
		t.Errorf("the mark stays after the pause: %v, %v", pending, err)
	}

	writeServerDB(t, cfg.DBPath(), offsiteOn)
	if err := serveOnce(t, Options{Config: cfg, Logger: slog.New(slog.DiscardHandler), Version: "test"}); err != nil {
		t.Fatalf("third start: %v", err)
	}
	if enabled, paused := offsiteOf(t, cfg.DBPath()); !enabled || paused {
		t.Errorf("a copy turned on again after the pause: enabled %v, paused_after_restore %v", enabled, paused)
	}
}
