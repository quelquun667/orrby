package db

import (
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openMigrated(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := Migrate(t.Context(), conn, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), "INSERT INTO settings (key, value) VALUES ('marker', 'kept')"); err != nil {
		t.Fatal(err)
	}
	return conn
}

func TestBackupBeforeWritesAWholeCopy(t *testing.T) {
	conn := openMigrated(t)
	dir := filepath.Join(t.TempDir(), "backups")
	at := time.Date(2026, 11, 15, 21, 0, 0, 0, time.UTC)
	path, err := BackupBefore(t.Context(), conn, dir, "vault-reset", at, nil)
	if err != nil {
		t.Fatalf("BackupBefore() error = %v", err)
	}
	if filepath.Base(path) != "orrby-before-vault-reset-20261115T210000Z.db" {
		t.Errorf("path = %s", path)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("copy %v, mode %v", err, info)
	}
	if d, _ := os.Stat(dir); d.Mode().Perm() != 0o700 {
		t.Errorf("backup dir mode = %v, want 0700", d.Mode().Perm())
	}
	cp, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cp.Close() }()
	var v string
	if err := cp.QueryRowContext(t.Context(), "SELECT value FROM settings WHERE key = 'marker'").Scan(&v); err != nil || v != "kept" {
		t.Errorf("copy holds marker %q, %v", v, err)
	}
	// Migrate's list of copies, and so its pruning, ignore it.
	if copies, _ := listCopies(dir); len(copies) != 0 {
		t.Errorf("listCopies sees %v", copies)
	}
}

// The time in the names lies when the clock goes back or two copies fall in
// the same second: the copy already there is never replaced.
func TestBackupBeforeNeverOverwrites(t *testing.T) {
	conn := openMigrated(t)
	dir := t.TempDir()
	at := time.Date(2026, 11, 15, 21, 0, 0, 0, time.UTC)
	taken := filepath.Join(dir, "orrby-before-vault-reset-20261115T210000Z.db")
	if err := os.WriteFile(taken, []byte("older copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	path, err := BackupBefore(t.Context(), conn, dir, "vault-reset", at, nil)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "orrby-before-vault-reset-20261115T210000Z-2.db" {
		t.Errorf("path = %s", path)
	}
	if b, _ := os.ReadFile(taken); string(b) != "older copy" { //nolint:gosec // a test file
		t.Errorf("the older copy was replaced")
	}
}

func TestBackupBeforeRefusals(t *testing.T) {
	conn := openMigrated(t)
	dir := t.TempDir()
	if _, err := BackupBefore(t.Context(), conn, dir, "../x", time.Now(), nil); err == nil {
		t.Error("a name with a path was accepted")
	}
	old := freeSpace
	t.Cleanup(func() { freeSpace = old })
	freeSpace = func(string) (uint64, error) { return 10, nil }
	_, err := BackupBefore(t.Context(), conn, dir, "vault-reset", time.Now(), nil)
	if err == nil || !strings.Contains(err.Error(), "free") {
		t.Errorf("error = %v, want a free space error", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("left %v behind", entries)
	}
}

func TestUnfinishedBackupBeforeCopiesAreRemoved(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{
		"orrby-before-vault-reset-20261115T210000Z.db.tmp",
		"orrby-before-vault-reset-20261115T210000Z-2.db.tmp-journal",
		"orrby-before-vault-reset-20261115T210000Z.db", // a finished copy stays
		"orrby-before-x.db.tmp",                        // not a name Orrby writes
	} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removeUnfinishedCopies(dir, slog.New(slog.DiscardHandler))
	entries, _ := os.ReadDir(dir)
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if strings.Join(left, " ") != "orrby-before-vault-reset-20261115T210000Z.db orrby-before-x.db.tmp" {
		t.Errorf("left %v", left)
	}
}
