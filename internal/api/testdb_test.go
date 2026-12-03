package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/quelquun667/orrby/internal/db"
)

// templateDir holds the package's migrated template database; TestMain
// removes it once every test has run.
var templateDir string

// templateDB migrates a database once for the whole package; each test
// then gets a copy of it. Migrating took most of a small test's time under
// -race (issue #161).
var templateDB = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "orrby-api-template-")
	if err != nil {
		return "", err
	}
	templateDir = dir
	path := filepath.Join(dir, "orrby.db")
	conn, err := db.Open(path)
	if err != nil {
		return "", err
	}
	if _, err := db.Migrate(context.Background(), conn, filepath.Join(dir, "backups"), nil); err != nil {
		_ = conn.Close()
		return "", err
	}
	// Closing the last connection checkpoints the WAL into the file and
	// removes the -wal file: the file alone is then the whole database.
	if err := conn.Close(); err != nil {
		return "", err
	}
	switch _, err := os.Stat(path + "-wal"); {
	case err == nil:
		return "", errors.New("the template database kept its WAL file")
	case !errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("look for the template's WAL file: %w", err)
	}
	return path, nil
})

func TestMain(m *testing.M) {
	code := m.Run()
	if templateDir != "" {
		_ = os.RemoveAll(templateDir)
	}
	os.Exit(code)
}

// migratedDB opens, for one test, a copy of the migrated template: what
// db.Migrate leaves on a new database (the migrations write no random value).
func migratedDB(t *testing.T) *sql.DB {
	t.Helper()
	src, err := templateDB()
	if err != nil {
		t.Fatalf("migrate the template database: %v", err)
	}
	data, err := os.ReadFile(src) //nolint:gosec // G304: the package's own temporary file
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "orrby.db")
	if err := os.WriteFile(path, data, 0o600); err != nil { //nolint:gosec // G703: the test's own temporary directory
		t.Fatal(err)
	}
	conn, err := db.Open(path)
	if err != nil {
		t.Fatalf("db.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}
