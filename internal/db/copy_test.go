package db

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCopyTo(t *testing.T) {
	conn := openTest(t)
	mustExec(t, conn, `INSERT INTO settings (key, value) VALUES ('setup_done', 'true')`)
	dir := filepath.Join(t.TempDir(), "copies")
	path, err := CopyTo(t.Context(), conn, dir, "snapshot.db")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("copy: %v, %v", info, err)
	}
	if d, err := os.Stat(dir); err != nil || d.Mode().Perm() != 0o700 {
		t.Errorf("folder: %v, %v", d, err)
	}
	schema, err := CheckCopy(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	var want int64
	if err := conn.QueryRowContext(t.Context(), `SELECT max(version_id) FROM goose_db_version`).Scan(&want); err != nil || schema != want {
		t.Errorf("schema %d, want %d (%v)", schema, want, err)
	}
	if _, err := os.Lstat(path + "-wal"); !errors.Is(err, os.ErrNotExist) {
		t.Error("CheckCopy wrote next to the copy")
	}
	if _, err := CopyTo(t.Context(), conn, dir, "snapshot.db"); err == nil {
		t.Error("an existing copy was overwritten")
	}
	for _, bad := range []string{"", "../x.db", "a/b.db", ".hidden.db", "a?b.db"} {
		if _, err := CopyTo(t.Context(), conn, dir, bad); err == nil {
			t.Errorf("name %q accepted", bad)
		}
	}
}

// Not enough room: ErrNoSpace, for CopyTo and the copies that existed
// before it, with their message unchanged.
func TestCopiesWithoutRoomAreErrNoSpace(t *testing.T) {
	conn := openTest(t)
	old := freeSpace
	t.Cleanup(func() { freeSpace = old })
	freeSpace = func(string) (uint64, error) { return 10, nil }
	dir := t.TempDir()
	_, err := CopyTo(t.Context(), conn, dir, "snapshot.db")
	if !errors.Is(err, ErrNoSpace) {
		t.Errorf("CopyTo: %v", err)
	}
	_, err = BackupBefore(t.Context(), conn, dir, "vault-reset", time.Now(), nil)
	if !errors.Is(err, ErrNoSpace) {
		t.Errorf("BackupBefore: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("left %v behind", entries)
	}
}

func TestCheckCopyRefusals(t *testing.T) {
	dir := t.TempDir()
	foreign := filepath.Join(dir, "foreign.db")
	conn, err := sql.Open("sqlite", foreign)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), `CREATE TABLE photos (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if _, err := CheckCopy(t.Context(), foreign); !errors.Is(err, ErrNotOrrby) {
		t.Errorf("foreign: %v", err)
	}
	empty := filepath.Join(dir, "empty.db")
	conn, err = sql.Open("sqlite", empty)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), `CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY, version_id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if _, err := CheckCopy(t.Context(), empty); !errors.Is(err, ErrNotOrrby) {
		t.Errorf("no migration: %v", err)
	}
	garbage := filepath.Join(dir, "garbage.db")
	if err := os.WriteFile(garbage, []byte("SQLite format 3\x00 and then nothing that holds"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckCopy(t.Context(), garbage); err == nil {
		t.Error("a damaged file passed")
	}
}
