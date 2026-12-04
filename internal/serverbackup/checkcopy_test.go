package serverbackup

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/quelquun667/orrby/internal/db"
)

// A database with the core and every addon of this build migrated, as Orrby
// leaves it, passes the schema check of a restore; without the addons'
// migrations, their tables are unknown.
func TestCheckCopyTakesTheAddonsOfThisBuild(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "orrby.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Migrate(t.Context(), conn, filepath.Join(dir, "backups"), nil); err != nil {
		t.Fatal(err)
	}
	sets := addonMigrations()
	if len(sets) == 0 {
		t.Fatal("no addon has migrations")
	}
	for _, s := range sets {
		p, err := goose.NewProvider(goose.DialectSQLite3, conn, s.FS,
			goose.WithTableName(s.Table), goose.WithDisableGlobalRegistry(true))
		if err != nil {
			t.Fatalf("%s: %v", s.Table, err)
		}
		if _, err := p.Up(t.Context()); err != nil {
			t.Fatalf("%s: %v", s.Table, err)
		}
	}
	if _, err := conn.ExecContext(t.Context(), `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CheckCopy(t.Context(), path, sets...); err != nil {
		t.Errorf("with the addons: %v", err)
	}
	if _, err := db.CheckCopy(t.Context(), path); !errors.Is(err, db.ErrNotOrrby) {
		t.Errorf("without the addons: %v", err)
	}
}
