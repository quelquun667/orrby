package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDataDirDefault(t *testing.T) {
	t.Setenv("ORRBY_DATA_DIR", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.DataDir != "/data" {
		t.Errorf("DataDir = %q, want /data", cfg.DataDir)
	}
	if got := cfg.DBPath(); got != "/data/orrby.db" {
		t.Errorf("DBPath() = %q, want /data/orrby.db", got)
	}
	if got := cfg.SecretKeyPath(); got != "/data/secret.key" {
		t.Errorf("SecretKeyPath() = %q, want /data/secret.key", got)
	}
}

func TestLoadDataDirAbsolute(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ORRBY_DATA_DIR", dir)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.DataDir != dir {
		t.Errorf("DataDir = %q, want %q", cfg.DataDir, dir)
	}
	if want := filepath.Join(dir, "orrby.db"); cfg.DBPath() != want {
		t.Errorf("DBPath() = %q, want %q", cfg.DBPath(), want)
	}
}

func TestLoadDataDirRelative(t *testing.T) {
	t.Chdir(t.TempDir())
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORRBY_DATA_DIR", "./data")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if want := filepath.Join(wd, "data"); cfg.DataDir != want {
		t.Errorf("DataDir = %q, want %q", cfg.DataDir, want)
	}
}

func TestPrepareDataDirCreatesMissing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")

	if err := PrepareDataDir(dir); err != nil {
		t.Fatalf("PrepareDataDir() error = %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("data dir not created: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("PrepareDataDir left files behind: %v", entries)
	}
}

func TestPrepareDataDirAcceptsExisting(t *testing.T) {
	if err := PrepareDataDir(t.TempDir()); err != nil {
		t.Errorf("PrepareDataDir(existing dir) error = %v", err)
	}
}

func TestPrepareDataDirRejectsFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := PrepareDataDir(file); err == nil {
		t.Error("PrepareDataDir(a file): want an error, got nil")
	}
}

func TestPrepareDataDirRejectsReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to read-only directories")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // a directory needs its x bit
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // restore so TempDir can clean up

	if err := PrepareDataDir(dir); err == nil {
		t.Error("PrepareDataDir(read-only dir): want an error, got nil")
	}
}
