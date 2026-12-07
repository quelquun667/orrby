package addonhost

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addons/history"
)

// Administration is not closed (#78), across the guard and the routes of
// Administration: an administrator left out of a component's rule no longer
// sees it in /auth/me, and still reads and saves its settings and its rule,
// finds it in the list of components and in a person's components, and can
// let everyone in again from the same session.
func TestAddonAccessLeavesTheAdministrationOpen(t *testing.T) {
	e := newHistoryEnv(t)
	mustApply(t, e.reg, Change{ID: history.ID})
	sam, admin := e.idOf("sam"), e.idOf("admin")
	e.want(e.putAccess(history.ID, ruleBody(false, []int64{sam}, nil)), http.StatusOK)

	listed := func() bool {
		t.Helper()
		rec := e.do(http.MethodGet, "/api/v1/auth/me", "", e.admin)
		e.want(rec, http.StatusOK)
		return strings.Contains(rec.Body.String(), `"id":"history"`)
	}
	if listed() {
		t.Fatal("/auth/me lists the component closed to the administrator")
	}
	e.want(e.do(http.MethodGet, "/api/v1/admin/addons/history/settings", "", e.admin), http.StatusOK)
	e.want(e.do(http.MethodPut, "/api/v1/admin/addons/history/settings",
		`{"retentionDays":30,"unquotedMaxBytes":2000000000}`, e.admin), http.StatusOK)
	if got := e.accessOf(history.ID).summary(); got != "chosen u:sam g: 1" {
		t.Fatalf("the rule, read by an administrator left out: %s", got)
	}
	e.want(e.do(http.MethodGet, "/api/v1/admin/addons/history/access/preview?everyone=true", "", e.admin), http.StatusOK)
	rec := e.do(http.MethodGet, "/api/v1/admin/addons", "", e.admin)
	e.want(rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"id":"history"`) {
		t.Fatalf("GET /admin/addons misses the closed component: %s", rec.Body)
	}
	rec = e.do(http.MethodGet, "/api/v1/admin/users/"+strconv.FormatInt(admin, 10)+"/addons", "", e.admin)
	e.want(rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `{"id":"history","allowed":false}`) {
		t.Fatalf("the administrator's own components: %s", rec.Body)
	}

	e.want(e.putAccess(history.ID, ruleBody(true, nil, nil)), http.StatusOK)
	if !listed() {
		t.Fatal("/auth/me misses the component opened again")
	}
}
