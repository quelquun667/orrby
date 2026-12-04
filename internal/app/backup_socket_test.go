package app

import (
	"bytes"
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
	"github.com/quelquun667/orrby/internal/control"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
	"github.com/quelquun667/orrby/internal/serverbackup"
)

const socketBackupPass = "a quiet river at dawn" //nolint:gosec // a test passphrase

// orrby backup --out through the real control socket of a running Orrby:
// the file it writes passes serverbackup.Check. A .tmp left by a command
// stopped on the way is refused with its name and the command to run
// again, and left as it was. At start, the database copies a stopped
// backup left in <data>/backups are removed (serverbackup.RemoveSnapshots),
// and nothing else there.
func TestBackupCommandThroughTheSocket(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{
		DataDir: filepath.Join(dir, "data"), MountsDir: filepath.Join(dir, "mnt"), HeavyJobs: 1,
	}
	if err := os.MkdirAll(cfg.MountsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	copies := filepath.Join(cfg.DataDir, "backups")
	if err := os.MkdirAll(copies, 0o700); err != nil {
		t.Fatal(err)
	}
	left := []string{
		"orrby-server-backup-20261204T221138Z-0123456789ab.db",
		"orrby-server-backup-20261204T221138Z-0123456789ab.db.tmp",
	}
	kept := "orrby-20261204T221138Z.db" // a copy before a migration: not the backup's
	for _, name := range append(left, kept) {
		if err := os.WriteFile(filepath.Join(copies, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{Config: cfg, Logger: slog.New(slog.NewTextHandler(t.Output(), nil)), Version: "test", Listener: ln})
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
	for _, name := range left {
		if _, err := os.Lstat(filepath.Join(copies, name)); !os.IsNotExist(err) {
			t.Errorf("%s is still there after the start: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(copies, kept)); err != nil {
		t.Errorf("%s was removed: %v", kept, err)
	}

	backup := func(out string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := control.Main([]string{"backup", "--out", out}, control.Env{
			DataDir: cfg.DataDir, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Lang: "en",
			Getenv: func(k string) string {
				if k == control.BackupPassphraseEnv {
					return socketBackupPass
				}
				return ""
			},
		})
		return code, stdout.String(), stderr.String()
	}
	outDir := t.TempDir()
	out := filepath.Join(outDir, "server.orrby")
	code, stdout, stderr := backup(out)
	if code != control.ExitOK {
		t.Fatalf("orrby backup: exit %d\n%s\n%s", code, stdout, stderr)
	}
	fi, err := os.Stat(out)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the backup: %v %v", fi, err)
	}
	f, err := os.Open(out) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	m, end, err := serverbackup.Check(t.Context(), f, socketBackupPass, nil)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if m.Schema == 0 || end.MissingCount != 0 {
		t.Errorf("manifest %+v, end %+v", m, end)
	}
	if tmps, _ := filepath.Glob(filepath.Join(outDir, "*.tmp")); len(tmps) != 0 {
		t.Errorf("left: %v", tmps)
	}

	// A .tmp left by a command stopped on the way.
	again := filepath.Join(outDir, "again.orrby")
	if err := os.WriteFile(again+".tmp", []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = backup(again)
	if code != control.ExitFailed {
		t.Fatalf("exit %d with a .tmp left", code)
	}
	for _, want := range []string{again + ".tmp is left by a backup that was stopped", "rm " + again + ".tmp", "orrby backup --out " + again} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr %q lacks %q", stderr, want)
		}
	}
	if b, err := os.ReadFile(again + ".tmp"); err != nil || string(b) != "half" { //nolint:gosec // the test's own file
		t.Errorf("the .tmp left: %q %v", b, err)
	}
	if _, err := os.Lstat(again); !os.IsNotExist(err) {
		t.Errorf("%s was written: %v", again, err)
	}
}
