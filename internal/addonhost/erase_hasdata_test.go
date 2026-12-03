//go:build addontest

package addonhost

import (
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/addon/addontest/sample"
	"github.com/quelquun667/orrby/internal/api"
)

// Each part of what an erase finds to do (#173: the addons row, the objects
// of the schema, the links, the secrets) is enough by itself: the erase
// goes through when only that part is left, and takes it.

// A component with no table, secret or link, removed with its data kept:
// only its addons row and its settings are left, and the erase takes them.
func TestEraseRowOnly(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "bare"})
	e.want(e.apply(e.admin, `{"changes":[{"id":"bare","action":"add"}]}`), http.StatusOK)
	e.exec(`UPDATE addons SET settings = '{"color":"blue"}' WHERE id = 'bare'`)
	e.want(e.apply(e.admin, `{"changes":[{"id":"bare","action":"remove","data":"keep"}]}`), http.StatusOK)
	if got := dataOf(t, e.db, "bare"); got != (addonData{Row: "removed", Settings: `{"color":"blue"}`}) {
		t.Fatalf("bare once removed: %+v", got)
	}
	e.want(e.apply(e.admin, e.erases(e.erase("bare", "removed"))), http.StatusOK)
	if got := dataOf(t, e.db, "bare"); got != (addonData{}) {
		t.Fatalf("left of bare after its erase: %+v", got)
	}
	e.wantError(e.apply(e.admin, e.erases(e.erase("bare", "removed"))), http.StatusConflict, "addon_no_data")
}

// The tables of a component left without any addons row, secret or link
// (what a cut erase leaves): the erase is not refused as without data, and
// takes the tables.
func TestEraseTablesOnly(t *testing.T) {
	e := newAdminEnv(t, sample.New())
	schemaBefore := schema(t, e.db)
	e.want(e.apply(e.admin, `{"changes":[{"id":"sample","action":"add"}]}`), http.StatusOK)
	e.want(e.do(http.MethodPost, "/api/v1/addons/sample/items", `{"title":"un"}`, e.admin), http.StatusCreated)
	e.want(e.apply(e.admin, `{"changes":[{"id":"sample","action":"remove","data":"keep"}]}`), http.StatusOK)
	e.exec(`DELETE FROM addons WHERE id = 'sample'`)
	left := dataOf(t, e.db, "sample")
	if left.Objects == 0 || left.Row != "" || left.Links != 0 || left.Secrets != 0 {
		t.Fatalf("sample once its row is gone: %+v", left)
	}
	copies := e.backupCount()
	e.want(e.apply(e.admin, e.erases(e.erase("sample", "removed"))), http.StatusOK)
	if got := dataOf(t, e.db, "sample"); got != (addonData{}) {
		t.Fatalf("left of sample after its erase: %+v", got)
	}
	if got := schema(t, e.db); len(got) != len(schemaBefore) {
		t.Fatalf("schema after the erase:\n%q\nwant\n%q", got, schemaBefore)
	}
	if e.backupCount() != copies+1 {
		t.Fatalf("%d copies, want %d", e.backupCount(), copies+1)
	}
}

// A single link left for a component, with no addons row and nothing else.
// The foreign key of node_links.addon_id forbids it, so the link is made on
// a connection with the keys off: the erase still goes through and takes it
// (the guard holds even if a database was ever written without the keys).
func TestEraseLinkOnly(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "bare"})
	conn, err := e.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	_, err = conn.ExecContext(t.Context(), `INSERT INTO node_links (addon_id, object_id, space_id, node_gone_at) VALUES ('bare', 'o1', 1, 1)`)
	if _, onErr := conn.ExecContext(t.Context(), `PRAGMA foreign_keys = ON`); onErr != nil {
		t.Fatal(onErr)
	}
	if closeErr := conn.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if got := dataOf(t, e.db, "bare"); got != (addonData{Links: 1}) {
		t.Fatalf("bare with one link: %+v", got)
	}
	e.want(e.apply(e.admin, e.erases(e.erase("bare", "removed"))), http.StatusOK)
	if got := dataOf(t, e.db, "bare"); got != (addonData{}) {
		t.Fatalf("left of bare after its erase: %+v", got)
	}
	if n := count(t, e.db, `SELECT count(*) FROM node_links`); n != 0 {
		t.Fatalf("%d links left", n)
	}
}

// The impact of a component never added tells whether an erase has
// anything to do: not with nothing left of it, yes with anything.
func TestImpactNoData(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "never"})
	imp, err := e.reg.Impact(t.Context(), "never")
	if err != nil || !imp.NoData || imp.From != api.AddonFromRemoved {
		t.Fatalf("impact of never with nothing left: %+v, %v", imp, err)
	}
	e.exec(`INSERT INTO secrets (name, value) VALUES ('addon.never.token', x'01')`)
	imp, err = e.reg.Impact(t.Context(), "never")
	if err != nil || imp.NoData {
		t.Fatalf("impact of never with a secret left: %+v, %v", imp, err)
	}
}
