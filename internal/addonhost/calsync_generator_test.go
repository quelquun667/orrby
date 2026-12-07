package addonhost

import (
	"database/sql"
	"strconv"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/api"
)

// A new calobj.GeneratorVersion draws a new sync generation, once (#68,
// C-M2): every ETag and token changes, and devices read the new texts.
func TestCheckGeneratorRenewsOncePerVersion(t *testing.T) {
	db, err := sql.Open("sqlite", "file:generator?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	gen := func() string {
		t.Helper()
		v, err := syncGeneration(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	first := gen()
	if _, renewed, err := checkGenerator(ctx, db); err != nil || !renewed {
		t.Fatalf("a database without sync.generator: renewed %v, %v", renewed, err)
	}
	second := gen()
	if second == first {
		t.Fatal("no new generation for a database without sync.generator")
	}
	if _, renewed, err := checkGenerator(ctx, db); err != nil || renewed || gen() != second {
		t.Fatalf("the same version again: renewed %v, %v", renewed, err)
	}
	old := strconv.Itoa(calobj.GeneratorVersion - 1)
	if _, err := db.ExecContext(ctx, `UPDATE settings SET value = ? WHERE key = ?`, old, api.SyncGeneratorSetting); err != nil {
		t.Fatal(err)
	}
	prev, renewed, err := checkGenerator(ctx, db)
	if err != nil || !renewed || prev != old || gen() == second {
		t.Fatalf("a database of the previous version: %q %v %v", prev, renewed, err)
	}
}
