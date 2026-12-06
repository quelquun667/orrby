package app

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/quelquun667/orrby/internal/serverbackup"
)

// A mark that cannot be removed (the folder refuses it) does not pause the
// copy, nor note the restore, at every start: the pause records the id of
// the mark, the next starts only try to remove it again, and a copy an
// administrator turned on again stays on.
func TestRunPausesOnceWhenTheMarkCannotBeRemoved(t *testing.T) {
	cfg := restartConfig(t)
	staging := filepath.Join(cfg.DataDir, serverbackup.StagingDir)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	writeServerDB(t, filepath.Join(staging, "orrby.db"), offsiteOn)
	if err := os.WriteFile(filepath.Join(staging, "ready"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	opts := Options{Config: cfg, Logger: slog.New(slog.DiscardHandler), Version: "test"}
	// The first start puts the restore in place and stops before the pause.
	stop := errors.New("stopped after Recover")
	first := opts
	first.recover = func(dataDir string, logger *slog.Logger) (bool, error) {
		if _, err := serverbackup.Recover(dataDir, logger); err != nil {
			t.Errorf("Recover() = %v", err)
		}
		return true, stop
	}
	if err := Run(t.Context(), first); !errors.Is(err, stop) {
		t.Fatalf("first start: %v", err)
	}

	tries := 0
	clearPausePending = func(string) error { tries++; return errors.New("read-only folder") }
	t.Cleanup(func() { clearPausePending = serverbackup.ClearPausePending })

	for i := 2; i <= 4; i++ {
		if err := serveOnce(t, opts); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		if n := restoreNotes(t, cfg.DBPath()); n != 1 {
			t.Errorf("after start %d: %d restore lines, want 1", i, n)
		}
		if pending, err := serverbackup.PausePending(cfg.DataDir); err != nil || !pending {
			t.Errorf("after start %d: the mark is gone (%v, %v)", i, pending, err)
		}
		if i == 2 {
			if enabled, paused := offsiteOf(t, cfg.DBPath()); enabled || !paused {
				t.Fatalf("after the pause: enabled %v, paused_after_restore %v", enabled, paused)
			}
			// An administrator turns the copy on again.
			writeServerDB(t, cfg.DBPath(), offsiteOn)
			continue
		}
		if enabled, paused := offsiteOf(t, cfg.DBPath()); !enabled || paused {
			t.Errorf("after start %d: enabled %v, paused_after_restore %v; the copy was turned on again", i, enabled, paused)
		}
	}
	if tries != 3 {
		t.Errorf("the mark was tried %d times, want 3 (once per start)", tries)
	}

	clearPausePending = serverbackup.ClearPausePending
	if err := serveOnce(t, opts); err != nil {
		t.Fatalf("start 5: %v", err)
	}
	if pending, err := serverbackup.PausePending(cfg.DataDir); err != nil || pending {
		t.Errorf("the mark stays once removable: %v, %v", pending, err)
	}
	if enabled, paused := offsiteOf(t, cfg.DBPath()); !enabled || paused {
		t.Errorf("after the mark went: enabled %v, paused_after_restore %v", enabled, paused)
	}
	if n := restoreNotes(t, cfg.DBPath()); n != 1 {
		t.Errorf("%d restore lines, want 1", n)
	}
}
