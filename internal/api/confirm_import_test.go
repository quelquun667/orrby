package api

import (
	"net/http"
	"strings"
	"testing"
)

// An import that replaces all of a person's events or reminders asks a
// recent confirmation of everyone, not only of an administrator; merging
// asks none (owner's decision, 2026-12-04).
func TestConfirmImportReplace(t *testing.T) {
	for _, id := range []string{"calendar", "reminders"} {
		if !addonNeedsConfirm(http.MethodPost, id, "/import/replace") {
			t.Errorf("POST %s /import/replace asks no confirmation", id)
		}
		if addonNeedsConfirm(http.MethodPost, id, "/import/merge") || addonNeedsConfirm(http.MethodGet, id, "/export") {
			t.Errorf("%s: a merge or an export asks a confirmation", id)
		}
		if confirmAdminOnly(addonRoute, id) {
			t.Errorf("%s: the confirmation is asked of administrators only", id)
		}
	}
	if !confirmAdminOnly(addonRoute, "sso") || !confirmAdminOnly(addonRoute, "ldap") ||
		!confirmAdminOnly("/admin/users", "") || confirmAdminOnly("/account/tokens", "") {
		t.Error("confirmAdminOnly moved for the routes that were there before")
	}

	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "sam", false)
	sam := e.signIn("sam", userPassword)
	e.staleBy()
	for _, path := range []string{"/api/v1/addons/calendar/import/replace", "/api/v1/addons/reminders/import/replace",
		"/api/v1/addons/calendar/%69mport/replace"} {
		wantConfirmRequired(t, e.do(http.MethodPost, path, nil, withCookie(sam)), confirmByPassword, false)
		wantConfirmRequired(t, e.do(http.MethodPost, path, nil, withCookie(admin)), confirmByPassword, false)
	}
	for _, path := range []string{"/api/v1/addons/calendar/import/merge", "/api/v1/addons/reminders/import/merge"} {
		if rec := e.do(http.MethodPost, path, nil, withCookie(sam)); strings.Contains(rec.Body.String(), "confirm_required") {
			t.Errorf("%s asks a confirmation", path)
		}
	}
}
