package addonhost

import (
	"context"
	"errors"
	"testing"
	"testing/fstest"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
)

// An erase drops two tables of the addon tied by a foreign key, the parent
// first in the order of the names (a_fk_lists before a_fk_lists_items): the
// key is checked at the commit, once both are gone, not at each drop.
func TestApplyEraseWithAForeignKeyBetweenItsTables(t *testing.T) {
	database := testDB(t)
	migrations := fstest.MapFS{"00001_lists.sql": {Data: []byte(`-- +goose Up
CREATE TABLE a_fk_lists (id INTEGER PRIMARY KEY);
CREATE TABLE a_fk_lists_items (id INTEGER PRIMARY KEY, list_id INTEGER NOT NULL REFERENCES a_fk_lists (id));
-- +goose Down
DROP TABLE a_fk_lists_items;
DROP TABLE a_fk_lists;
`)}}
	fk := &tabled{fake: &fake{id: "fk", migrations: migrations},
		tables: []addon.Table{{Name: "a_fk_lists"}, {Name: "a_fk_lists_items"}}}
	reg := applyRegistry(t, database, t.TempDir(), time.Second, fk)
	mustApply(t, reg, Change{ID: "fk"})
	for _, q := range []string{
		`INSERT INTO a_fk_lists (id) VALUES (1)`,
		`INSERT INTO a_fk_lists_items (id, list_id) VALUES (1, 1)`,
	} {
		if _, err := database.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	mustApply(t, reg, Change{ID: "fk", Remove: true, Erase: true})
	if tableExists(t, database, "a_fk_lists") || tableExists(t, database, "a_fk_lists_items") || addonRow(t, database, "fk") != "" {
		t.Fatal("the erase left a table or the row")
	}
}

// Schema objects named with the addon's prefix that it does not own make
// the erase refused before anything changes: an index or a trigger on a
// core table, a view.
func TestApplyEraseRefusesWhatItDoesNotOwn(t *testing.T) {
	for name, stmt := range map[string]string{
		"index on a core table":   `CREATE INDEX a_items_x ON node_links (addon_id)`,
		"trigger on a core table": `CREATE TRIGGER a_items_t AFTER INSERT ON addons BEGIN SELECT 1; END`,
		"view":                    `CREATE VIEW a_items_v AS SELECT 1 AS one`,
	} {
		t.Run(name, func(t *testing.T) {
			database := testDB(t)
			dir := t.TempDir()
			f := &fake{id: "items", migrations: items("items", "")}
			reg := applyRegistry(t, database, dir, time.Second, f)
			mustApply(t, reg, Change{ID: "items"})
			if _, err := database.ExecContext(t.Context(), stmt); err != nil {
				t.Fatal(err)
			}
			copies := len(backups(t, dir))
			if _, err := reg.Apply(t.Context(), Plan{Changes: []Change{{ID: "items", Remove: true, Erase: true}}}); !errors.Is(err, ErrUnknownTables) {
				t.Fatalf("erase: %v, want ErrUnknownTables", err)
			}
			if _, state := reg.Route("items"); state != api.AddonRunning || f.stopped.Load() != 0 ||
				addonRow(t, database, "items") != "added" || !tableExists(t, database, "a_items_items") ||
				len(backups(t, dir)) != copies {
				t.Fatalf("a refused erase changed something: %v, stopped %d", state, f.stopped.Load())
			}
		})
	}
}

// A table named like the addon's that appears after the plan was checked
// (here between the check and the erase transaction) is found again inside
// the transaction: the erase is refused and drops nothing, the removal
// before it is done.
func TestApplyEraseChecksTheSchemaAgainInItsTransaction(t *testing.T) {
	database := testDB(t)
	f := &fake{id: "items", migrations: items("items", "")}
	reg := applyRegistry(t, database, t.TempDir(), time.Second, f)
	mustApply(t, reg, Change{ID: "items"})
	testHookBeforeErase = func() {
		if _, err := database.ExecContext(context.Background(), `CREATE TABLE a_items_late (id INTEGER)`); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { testHookBeforeErase = nil })

	out, err := reg.Apply(t.Context(), Plan{Changes: []Change{{ID: "items", Remove: true, Erase: true}}})
	if !errors.Is(err, ErrUnknownTables) {
		t.Fatalf("erase: %v, want ErrUnknownTables", err)
	}
	if len(out.Results) != 1 || out.Results[0].State != api.AddonAbsent || out.Backup == "" {
		t.Fatalf("outcome %+v", out)
	}
	if !tableExists(t, database, "a_items_items") || !tableExists(t, database, "a_items_late") ||
		addonRow(t, database, "items") != "removed" || f.stopped.Load() != 1 {
		t.Fatalf("after the refused erase: row %q, stopped %d", addonRow(t, database, "items"), f.stopped.Load())
	}
}

// A plan, once checked, runs to its end even when the caller's context is
// already cancelled: a migration or an erase is never cut by a client that
// left.
func TestApplyGoesOnWithACancelledContext(t *testing.T) {
	database := testDB(t)
	f := &fake{id: "items", migrations: items("items", "")}
	reg := applyRegistry(t, database, t.TempDir(), time.Second, f)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := reg.Apply(ctx, Plan{Changes: []Change{{ID: "items"}}}); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, state := reg.Route("items"); state != api.AddonRunning || !tableExists(t, database, "a_items_items") {
		t.Fatalf("add with a cancelled context: %v", state)
	}
	if _, err := reg.Apply(ctx, Plan{Changes: []Change{{ID: "items", Remove: true, Erase: true}}}); err != nil {
		t.Fatalf("erase: %v", err)
	}
	if tableExists(t, database, "a_items_items") || addonRow(t, database, "items") != "" {
		t.Fatal("the erase with a cancelled context left something")
	}
}
