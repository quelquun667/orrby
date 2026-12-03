//go:build addontest

package sample_test

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addon/addontest/sample"
	"github.com/quelquun667/orrby/internal/addons/all"
)

// open returns a database with a users table and the sample addon migrated
// into its own goose version table, as the registry will do it.
func open(t *testing.T, a *sample.Addon) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(context.Background(), `CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, a.Migrations(),
		goose.WithTableName(addon.VersionTable(sample.ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(context.Background()); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestSampleIsRegisteredAndValid(t *testing.T) {
	var found *sample.Addon
	for _, a := range all.Addons() {
		if s, ok := a.(*sample.Addon); ok {
			found = s
		}
	}
	if found == nil {
		t.Fatal("all.Addons() has no sample addon with -tags addontest")
	}
	if err := addon.Validate(found.Manifest(), found.Migrations()); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestSampleMigrationsMatchTheManifest(t *testing.T) {
	a := sample.New()
	db := open(t, a)
	m := a.Manifest()
	rows, err := db.QueryContext(context.Background(), `SELECT name FROM sqlite_master WHERE type = 'table' AND substr(name, 1, length(?)) = ?`,
		addon.TablePrefix(m.ID), addon.TablePrefix(m.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	got := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got[name] = true
		if !m.Owns(name) {
			t.Errorf("table %q is in the database but the manifest does not own it", name)
		}
	}
	for _, tb := range m.Tables {
		if !got[tb.Name] {
			t.Errorf("listed table %q is not in the database", tb.Name)
		}
	}
	if !got[addon.VersionTable(m.ID)] {
		t.Errorf("no goose version table %q", addon.VersionTable(m.ID))
	}
}

func TestSampleWorksThroughTheFakeHost(t *testing.T) {
	ctx := context.Background()
	a := sample.New()
	db := open(t, a)
	if _, err := db.ExecContext(context.Background(), `INSERT INTO users (username) VALUES ('alex'), ('sam')`); err != nil {
		t.Fatal(err)
	}
	h := &addontest.Host{
		AddonID:  sample.ID,
		Database: db,
		Accounts: map[addon.UserID]addon.Account{1: {ID: 1, Username: "alex"}, 2: {ID: 2, Username: "sam"}},
		CallerID: 1,
	}
	if err := a.Start(ctx, h); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/items", strings.NewReader(`{"title":"Café meeting"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /items: %d", resp.StatusCode)
	}

	hits, err := a.Search(ctx, 1, "cafe", 10)
	if err != nil || len(hits) != 1 || hits[0].ObjectID != "1" {
		t.Fatalf("Search by its owner = %v, %v", hits, err)
	}
	if hits, _ := a.Search(ctx, 2, "cafe", 10); len(hits) != 0 {
		t.Fatalf("Search by another account found %v", hits)
	}
	if objs, _ := a.LinkedObjects(ctx, 2, []string{"1"}); len(objs) != 0 {
		t.Fatalf("another account sees %v", objs)
	}
	counts, err := a.Manifest().Impact(ctx, db)
	if err != nil || len(counts) != 1 || counts[0].N != 1 {
		t.Fatalf("Impact = %v, %v", counts, err)
	}

	// An account deleted takes its items (ON DELETE CASCADE).
	if _, err := db.ExecContext(context.Background(), `DELETE FROM users WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if counts, _ := a.Manifest().Impact(ctx, db); counts[0].N != 0 {
		t.Fatalf("items left after the account was deleted: %v", counts)
	}

	if err := a.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Search(ctx, 1, "cafe", 10); err == nil {
		t.Fatal("Search after Stop did not fail")
	}
}
