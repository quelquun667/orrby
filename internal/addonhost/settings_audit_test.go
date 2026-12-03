package addonhost

import (
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/addons/history"
	"github.com/quelquun667/orrby/internal/addons/sso"
)

// A setting that was absent from the stored settings and is saved at its
// default value is no change: the journal compares the settings as the
// component reads them (addon.SettingsNormalizer), so the first save after an
// update that added a setting writes no line for it (#325).
func TestSettingsSaveJournalsNoLineForAFieldAtItsDefault(t *testing.T) {
	e := newHistoryEnvWith(t, sso.New())
	mustApply(t, e.reg, Change{ID: sso.ID})
	put := func(body string) {
		t.Helper()
		e.want(e.do(http.MethodPut, "/api/v1/admin/addons/sso/settings", body, e.admin), http.StatusOK)
	}
	updates := func() int { return e.n(`SELECT count(*) FROM audit_log WHERE action = 'addon.update'`) }
	// Stored without linkedNoPassword and without the default scopes.
	put(`{"issuer":"https://idp.example","clientId":"c","accessGroup":"orrby"}`)
	base := updates()
	put(`{"issuer":"https://idp.example","clientId":"c","accessGroup":"orrby","linkedNoPassword":false,
		"scopes":["openid","profile","email"],"allowedDomains":[]}`)
	if n := updates(); n != base {
		t.Fatalf("the fields at their default value wrote %d lines", n-base)
	}
	put(`{"issuer":"https://idp.example","clientId":"c","accessGroup":"orrby","linkedNoPassword":true}`)
	if n := updates(); n != base+1 {
		t.Fatalf("turning the option on wrote %d lines, want 1", n-base)
	}
	if n := e.n(`SELECT count(*) FROM audit_log WHERE action = 'addon.update' AND json_extract(details, '$.setting') = 'linkedNoPassword'`); n != 1 {
		t.Errorf("%d lines name linkedNoPassword, want 1", n)
	}
}

// A settings save writes one addon.update line per setting that changed,
// not one per setting sent: the same save twice leaves no new line, and a
// save that moves one setting leaves one (#277, the trial of the SSO).
func TestSettingsSaveJournalsOnlyWhatChanged(t *testing.T) {
	e := newHistoryEnv(t)
	mustApply(t, e.reg, Change{ID: history.ID})
	put := func(body string) {
		t.Helper()
		e.want(e.do(http.MethodPut, "/api/v1/admin/addons/history/settings", body, e.admin), http.StatusOK)
	}
	lines := func(setting string) int {
		return e.n(`SELECT count(*) FROM audit_log WHERE action = 'addon.update' AND json_extract(details, '$.setting') = ?`, setting)
	}
	// 30 days and the default cap are stored: sending them again changes nothing.
	put(`{"retentionDays":30,"unquotedMaxBytes":2000000000}`)
	base := e.n(`SELECT count(*) FROM audit_log WHERE action = 'addon.update'`)
	put(`{"unquotedMaxBytes":2000000000, "retentionDays":30}`)
	if n := e.n(`SELECT count(*) FROM audit_log WHERE action = 'addon.update'`); n != base {
		t.Fatalf("an identical save wrote %d lines", n-base)
	}
	put(`{"retentionDays":90,"unquotedMaxBytes":2000000000}`)
	if n := e.n(`SELECT count(*) FROM audit_log WHERE action = 'addon.update'`); n != base+1 {
		t.Fatalf("a save of one changed setting wrote %d lines, want 1", n-base)
	}
	if lines("retentionDays") == 0 {
		t.Error("the changed setting has no line")
	}
}
