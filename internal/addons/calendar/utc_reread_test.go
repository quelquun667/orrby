package calendar

import (
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/quelquun667/orrby/internal/addon"
)

// TestMigration00006 (#135): 00006 creates the table of the pass done,
// empty, so that a database of 1.13 comes to the pass; Down drops it, Up
// creates it empty again.
func TestMigration00006(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	count := func() int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM a_calendar_utc_reread_done`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 0 {
		t.Fatalf("%d rows after the migration, want 0", n)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if v, err := p.GetDBVersion(ctx); err != nil || v != 6 {
		t.Fatalf("version = %d %v, want 6", v, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO a_calendar_utc_reread_done (done_at) VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 5); err != nil {
		t.Fatal(err)
	}
	var tables int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name = 'a_calendar_utc_reread_done'`).
		Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("table after Down: %d %v", tables, err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 0 {
		t.Fatalf("%d rows after Down and Up, want 0", n)
	}
}
