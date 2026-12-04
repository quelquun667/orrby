package db

import (
	"context"
	"path/filepath"
	"testing"
)

// KnownSchema is the version a new database reaches once migrated.
func TestKnownSchemaIsTheLastMigration(t *testing.T) {
	known, err := KnownSchema()
	if err != nil {
		t.Fatal(err)
	}
	d, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	v, err := Migrate(context.Background(), d, filepath.Join(t.TempDir(), "backups"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if known != v || known < 38 {
		t.Errorf("KnownSchema() = %d, a migrated database is at %d", known, v)
	}
}
