package db

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// M34: a name that would make a valid file name is refused all the same:
// only [a-z][a-z0-9-]{0,39} names a copy.
func TestBackupBeforeRefusesEveryBadName(t *testing.T) {
	conn := openMigrated(t)
	dir := t.TempDir()
	for _, what := range []string{"", "Vault", "vault reset", "-reset", "1reset", "vault_reset", strings.Repeat("a", 41)} {
		if _, err := BackupBefore(t.Context(), conn, dir, what, time.Now(), nil); err == nil {
			t.Errorf("%q accepted", what)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("left %v behind", entries)
	}
	if _, err := BackupBefore(t.Context(), conn, dir, strings.Repeat("a", 40), time.Now(), nil); err != nil {
		t.Errorf("40 characters refused: %v", err)
	}
}

// M35: a copy being written under a name (its .tmp) makes the next copy
// take the next name, and leaves the .tmp alone.
func TestBackupBeforeSkipsANameBeingWritten(t *testing.T) {
	conn := openMigrated(t)
	dir := t.TempDir()
	at := time.Date(2026, 11, 15, 21, 0, 0, 0, time.UTC)
	tmp := filepath.Join(dir, "orrby-before-vault-reset-20261115T210000Z.db.tmp")
	if err := os.WriteFile(tmp, []byte("being written"), 0o600); err != nil {
		t.Fatal(err)
	}
	path, err := BackupBefore(t.Context(), conn, dir, "vault-reset", at, nil)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "orrby-before-vault-reset-20261115T210000Z-2.db" {
		t.Errorf("path = %s", path)
	}
	if b, _ := os.ReadFile(tmp); string(b) != "being written" { //nolint:gosec // a test file
		t.Error("the .tmp was touched")
	}
}

func TestPruneBefore(t *testing.T) {
	dir := t.TempDir()
	names := []string{
		"orrby-before-vault-reset-20260101T000000Z.db",
		"orrby-before-vault-reset-20260102T000000Z.db",
		"orrby-before-vault-reset-20260102T000000Z-2.db",
		"orrby-before-vault-reset-20260102T000000Z-10.db",
		"orrby-before-vault-reset-20260103T000000Z.db",
		// Not this action's copies, or not copies at all: never touched.
		"orrby-before-vault-reset-other-20200101T000000Z.db",
		"orrby-before-vault-20200101T000000Z.db",
		"orrby-1-to-2-20200101T000000Z.db",
		"orrby-before-vault-reset-20200101T000000Z.db.tmp",
		"notes.txt",
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The copy just taken, by a clock that went back: kept anyway.
	protect := filepath.Join(dir, "orrby-before-vault-reset-19700101T000000Z.db")
	if err := os.WriteFile(protect, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "orrby-before-vault-reset-20190101T000000Z.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := PruneBefore(dir, "vault-reset", 3, protect); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	want := []string{
		"notes.txt", "orrby-1-to-2-20200101T000000Z.db",
		"orrby-before-vault-20200101T000000Z.db",
		"orrby-before-vault-reset-19700101T000000Z.db",
		"orrby-before-vault-reset-20190101T000000Z.db", // a directory
		"orrby-before-vault-reset-20200101T000000Z.db.tmp",
		"orrby-before-vault-reset-20260102T000000Z-10.db",
		"orrby-before-vault-reset-20260103T000000Z.db",
		"orrby-before-vault-reset-other-20200101T000000Z.db",
		"orrby-before-vault-reset-20260102T000000Z-2.db",
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("left\n%v\nwant\n%v", got, want)
	}
	if err := PruneBefore(dir, "../x", 3, ""); err == nil {
		t.Error("a bad name was accepted")
	}
}
