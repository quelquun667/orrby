package api

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestV02UnsafeRoutesRefuseAnotherOrigin: every v0.2 route that is not a
// GET, filled or not, refuses the admin's own session from another site
// (CSRF) with 403 before its handler reads anything.
func TestV02UnsafeRoutesRefuseAnotherOrigin(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	admin := e.setupAdmin()
	unsafe := 0
	for _, rt := range v02Routes {
		if rt.method == http.MethodGet || rt.method == http.MethodHead {
			continue
		}
		unsafe++
		t.Run(rt.method+" "+rt.pattern, func(t *testing.T) {
			for _, origin := range []string{"https://evil.example", "null", "http://example.com.evil.example"} {
				d := wantError(t, e.do(rt.method, rt.target, nil, withCookie(admin),
					withHeader("Origin", origin)), http.StatusForbidden, "forbidden")
				if !strings.Contains(d.Message, "Cross-origin") {
					t.Errorf("Origin %s: message = %q, want the CSRF refusal", origin, d.Message)
				}
			}
		})
	}
	if unsafe < 2 {
		t.Fatalf("%d unsafe v0.2 routes, want at least apply and the home layout", unsafe)
	}
}

// adminAddonOf while a change starts or stops the addon: added, without
// the "not started" error, whatever the registry runs at that moment.
func TestAdminAddonOfDuringAChange(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 15, 9, 30, 0, 0, time.UTC)
	for _, live := range []AddonState{AddonAbsent, AddonInError} {
		a := AddonInfo{ID: "notes", Stored: "added", AddedAt: at, Live: live, Reason: "start: boom", Changing: true}
		got := adminAddonOf(a, true)
		if got.State == nil || *got.State != "added" || got.LastError != nil {
			t.Errorf("live %v: state %v, lastError %v", live, got.State, got.LastError)
		}
	}
	// Removed while a change runs: as its row says.
	a := AddonInfo{ID: "notes", Stored: "removed", AddedAt: at, Changing: true}
	if got := adminAddonOf(a, true); got.State == nil || *got.State != "removed" {
		t.Errorf("removed: state %v", got.State)
	}
}
