//go:build addontest

package addonhost

import (
	"net/http"
	"testing"
)

// A component never added that left only a secret (no addons row, no
// table, no link): the erase deletes it, with the copy first (#173).
func TestEraseSecretsOnly(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "never"})
	e.exec(`INSERT INTO secrets (name, value) VALUES ('addon.never.token', x'01'), ('addon.neverx.token', x'02')`)
	copies := e.backupCount()
	e.want(e.apply(e.admin, `{"changes":[{"id":"never","action":"remove","data":"erase","confirmName":"never","from":"removed"}]}`), http.StatusOK)
	if got := dataOf(t, e.db, "never"); got != (addonData{}) {
		t.Fatalf("left of never after its erase: %+v", got)
	}
	if n := count(t, e.db, `SELECT count(*) FROM secrets WHERE name = 'addon.neverx.token'`); n != 1 {
		t.Fatal("the erase of never took the secret of addon.neverx.")
	}
	if e.backupCount() != copies+1 {
		t.Fatalf("%d copies, want %d", e.backupCount(), copies+1)
	}
	// Nothing left: a second erase has nothing to do.
	e.wantError(e.apply(e.admin, `{"changes":[{"id":"never","action":"remove","data":"erase","confirmName":"never","from":"removed"}]}`),
		http.StatusConflict, "addon_no_data")
}
