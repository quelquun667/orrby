package addonhost

import (
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addons/entra"
	"github.com/quelquun667/orrby/internal/addons/sso"
)

// The SSO is saved without an access group nor domains only when Entra ID
// is added, its sync being the gate (owner's decision, 2026-12-15): alone,
// it is refused as before (addon_sso_settings_open); with Entra ID added
// before or in the same plan, taken; with Entra ID removed, refused again.
func TestSSOSettingsOpenOnlyWithEntra(t *testing.T) {
	const open = `{"issuer":"https://login.microsoftonline.com/abcdef01-2222-3333-4444-555555555555/v2.0","clientId":"c","accessGroup":"","allowedDomains":[]}`
	put := func(e *historyEnv, want int) {
		t.Helper()
		e.want(e.do(http.MethodPut, "/api/v1/admin/addons/sso/settings", open, e.admin), want)
	}
	t.Run("alone", func(t *testing.T) {
		e := newHistoryEnvWith(t, sso.New(), entra.New())
		mustApply(t, e.reg, Change{ID: sso.ID})
		res := e.do(http.MethodPut, "/api/v1/admin/addons/sso/settings", open, e.admin)
		e.want(res, http.StatusUnprocessableEntity)
		if body := res.Body.String(); !strings.Contains(body, "addon_sso_settings_open") {
			t.Fatalf("body %s", body)
		}
	})
	t.Run("entra added after", func(t *testing.T) {
		e := newHistoryEnvWith(t, sso.New(), entra.New())
		mustApply(t, e.reg, Change{ID: sso.ID})
		mustApply(t, e.reg, Change{ID: entra.ID})
		put(e, http.StatusOK)
		mustApply(t, e.reg, Change{ID: entra.ID, Remove: true})
		put(e, http.StatusUnprocessableEntity)
	})
	t.Run("same plan", func(t *testing.T) {
		e := newHistoryEnvWith(t, sso.New(), entra.New())
		mustApply(t, e.reg, Change{ID: sso.ID}, Change{ID: entra.ID})
		put(e, http.StatusOK)
	})
}
