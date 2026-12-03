package addonhost

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/inflight"
)

// #329, cross-check of #363: the data an addon keeps outside its tables
// (its Erase hook: the version history's lines and old contents) goes only
// for a request still alive. The administrator demoted once the addon is
// stopped, just before that data is erased: the hook is not called and what
// it would erase stays, the addon's tables too.
func TestApplyOfADemotedAdministratorKeepsTheDataOutsideTheTables(t *testing.T) {
	database := testDB(t)
	ctx := t.Context()
	admin, err := store.New(database).CreateUser(ctx, store.CreateUserParams{Username: "alex", Source: "local", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `CREATE TABLE kept_outside (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO kept_outside (id) VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	hookCalls := 0
	f := &fake{id: "items", migrations: items("items", ""), erase: func(ctx context.Context, _ addon.Host) error {
		hookCalls++
		_, err := database.ExecContext(ctx, `DELETE FROM kept_outside`)
		return err
	}}
	reg := applyRegistry(t, database, t.TempDir(), time.Second, f)
	mustApply(t, reg, Change{ID: "items"})

	g := inflight.New()
	req, leave := g.Enter(context.Background(), g.Ticket(), admin.ID, []byte("a session"))
	defer leave()
	if !inflight.UseAdmin(req) {
		t.Fatal("the request was not let in as an administrator")
	}
	testHookBeforeErase = func() {
		testHookBeforeErase = nil
		if err := g.RunTx(context.Background(), database, func(tx *sql.Tx) error {
			return g.AccountChanged(context.Background(), tx, inflight.Scope{UserID: admin.ID, AdminOnly: true})
		}); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { testHookBeforeErase = nil })
	_, err = reg.Apply(req, Plan{Changes: []Change{{ID: "items", Remove: true, Erase: true}}})
	if !errors.Is(err, inflight.ErrAdminWithdrawn) {
		t.Fatalf("Apply: err = %v, want ErrAdminWithdrawn", err)
	}
	if hookCalls != 0 {
		t.Errorf("the erase hook ran %d times for a request that ended", hookCalls)
	}
	if n := count(t, database, `SELECT count(*) FROM kept_outside`); n != 1 {
		t.Errorf("%d rows kept outside the tables, want 1: the erase went on", n)
	}
	if !tableExists(t, database, "a_items_items") || addonRow(t, database, "items") != "removed" {
		t.Errorf("after the refused erase: row %q, table there: %v", addonRow(t, database, "items"), tableExists(t, database, "a_items_items"))
	}
	if _, state := reg.Route("items"); state == api.AddonRunning {
		t.Error("the addon is running again")
	}
}

// #329, cross-check of #363: a plan that ran to its end prunes the copies
// older than the keepBackups newest, the one it just took among them (as
// before #329).
func TestApplyPrunesOlderCopiesOnceDone(t *testing.T) {
	database := testDB(t)
	dir := t.TempDir()
	for i := 0; i < keepBackups+3; i++ {
		p := filepath.Join(dir, fmt.Sprintf("orrby-before-%s-2020010%dT000000Z.db", backupWhat, i+1))
		if err := os.WriteFile(p, []byte("an old copy"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := &fake{id: "items", migrations: items("items", "")}
	reg := applyRegistry(t, database, dir, time.Second, f)
	out := mustApply(t, reg, Change{ID: "items"})
	if out.Backup == "" {
		t.Fatal("the plan took no copy")
	}
	got := backups(t, dir)
	if len(got) != keepBackups {
		t.Errorf("%d copies left, want %d: %v", len(got), keepBackups, got)
	}
	if _, err := os.Stat(out.Backup); err != nil {
		t.Errorf("the copy just taken went: %v", err)
	}
}
