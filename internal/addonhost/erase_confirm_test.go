package addonhost

import (
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/api"
)

// Erasing a component's data asks a recent confirmation, with the real
// registry behind the route (owner's decision, 2026-12-03): an erase from a
// session whose confirmation no longer holds is refused whole with 403
// confirm_required, before the copy of the database and before anything
// changes, added or removed; a removal that keeps the data goes on; once
// the session is confirmed again, the same erase goes through.
func TestAdminApplyEraseAsksAConfirmation(t *testing.T) {
	x := &fake{id: "xa", migrations: items("xa", "")}
	e := newAdminEnv(t, routed{x})
	e.want(e.apply(e.admin, `{"changes":[{"id":"xa","action":"add"}]}`), http.StatusOK)
	if _, err := e.db.ExecContext(t.Context(), `INSERT INTO a_xa_items (id) VALUES (1), (2)`); err != nil {
		t.Fatal(err)
	}
	// The setup's sign-in confirmed the session; it no longer holds.
	if _, err := e.db.ExecContext(t.Context(), `UPDATE sessions SET confirmed_at = NULL`); err != nil {
		t.Fatal(err)
	}
	unchanged := func(when, state string, copies int) {
		t.Helper()
		if addonRow(t, e.db, "xa") != state || count(t, e.db, `SELECT count(*) FROM a_xa_items`) != 2 ||
			e.backupCount() != copies {
			t.Fatalf("%s: a refused erase changed something (row %q, %d copies, want %d)",
				when, addonRow(t, e.db, "xa"), e.backupCount(), copies)
		}
	}
	copies := e.backupCount()
	e.wantError(e.apply(e.admin, e.erases(e.erase("xa", "added"))), http.StatusForbidden, "confirm_required")
	unchanged("erase from added", "added", copies)
	if _, state := e.reg.Route("xa"); state != api.AddonRunning || x.stopped.Load() != 0 {
		t.Fatalf("the refused erase stopped the addon (%v)", state)
	}

	// A removal that keeps the data asks nothing.
	e.want(e.apply(e.admin, `{"changes":[{"id":"xa","action":"remove","data":"keep"}]}`), http.StatusOK)
	copies = e.backupCount()
	e.wantError(e.apply(e.admin, e.erases(e.erase("xa", "removed"))), http.StatusForbidden, "confirm_required")
	unchanged("erase from removed", "removed", copies)

	e.want(e.do(http.MethodPost, "/api/v1/auth/confirm", `{"password":"owner-pass-first-1"}`, e.admin),
		http.StatusNoContent)
	e.want(e.apply(e.admin, e.erases(e.erase("xa", "removed"))), http.StatusOK)
	if tableExists(t, e.db, "a_xa_items") || addonRow(t, e.db, "xa") != "" {
		t.Fatal("the confirmed erase left the data")
	}
}
