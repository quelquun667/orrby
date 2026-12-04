package app

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
)

// startWithBackupDir runs Orrby with ORRBY_BACKUP_DIR set to backupDir until
// it answers /healthz, and returns its log.
func startWithBackupDir(t *testing.T, backupDir string) *lockedBuffer {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{
		DataDir: filepath.Join(dir, "data"), MountsDir: filepath.Join(dir, "mnt"), HeavyJobs: 1, BackupDir: backupDir,
	}
	if err := os.MkdirAll(cfg.MountsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	logs := &lockedBuffer{}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{Config: cfg, Logger: slog.New(slog.NewTextHandler(logs, nil)), Version: "test", Listener: ln})
	}()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-done:
			if err != nil {
				t.Logf("orrby stopped: %v", err)
			}
		case <-time.After(shutdownGrace):
		}
	})
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 5 * time.Second}
	schedtest.EventuallyWithin(t, "Orrby to answer", startupWait, func() bool {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String()+"/healthz", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	return logs
}

// The folder of the server backups exists once Orrby has started, before
// any automatic backup: orrby backup --out can write there at once.
func TestStartCreatesTheBackupFolder(t *testing.T) {
	backups := filepath.Join(t.TempDir(), "elsewhere", "server-backups")
	startWithBackupDir(t, backups)
	fi, err := os.Stat(backups)
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the backup folder after the start: %v, %v", fi, err)
	}
}

// A backup folder that cannot be created does not stop Orrby: a warning.
func TestStartWarnsWhenTheBackupFolderCannotBeCreated(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := startWithBackupDir(t, filepath.Join(file, "server-backups"))
	if out := logs.String(); !strings.Contains(out, "level=WARN") ||
		!strings.Contains(out, "the folder of the server backups cannot be created") {
		t.Errorf("no warning in the log:\n%s", out)
	}
}
