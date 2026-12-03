package api

import (
	"net/http"
	"testing"
	"time"
)

// An admin sees every shared space; demoted, they stop seeing the ones they
// have no right to at once, not after the memo's time: the admin flag is in
// the memo's key. The clock stands still, and the admin has no quota, so
// nothing else of the key changes.
func TestHomeMemoAdminDemoted(t *testing.T) {
	f := newFilesTest(t)
	now := time.Now()
	f.srv.now = func() time.Time { return now }
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.addFile("plan", 200, "", "plan.txt", "p")
	danaID := f.createUser(f.adminC, "dana", true)
	danaC := sessionCookieOf(t, f.login("dana", userPassword, false))
	recent := func() string {
		t.Helper()
		return recentNames(decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home", nil, withCookie(danaC))).Recent)
	}
	if got := recent(); got != "plan.txt" {
		t.Fatalf("admin: recent = %q, want plan.txt", got)
	}
	wantStatus(t, f.do(http.MethodPatch, userPath(danaID), map[string]any{"isAdmin": false}, withCookie(f.adminC)), http.StatusOK)
	if got := recent(); got != "" {
		t.Errorf("demoted: recent = %q, want nothing", got)
	}
}
