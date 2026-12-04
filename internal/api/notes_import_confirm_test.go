package api

import (
	"net/http"
	"strings"
	"testing"
)

// An import that replaces a person's own notes asks a recent confirmation
// of anyone, administrator or not, before the addon runs (none runs here):
// without it, 403 confirm_required and the addon is never reached, so
// nothing changes. A merge, which deletes nothing, asks none; nor does an
// export. Escapes in the path change nothing (issue #8).
func TestNotesImportReplaceAsksAnyoneToConfirm(t *testing.T) {
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{"POST", "/import/replace", true},
		{"POST", "/import/merge", false},
		{"GET", "/export", false},
		{"POST", "/import/replace/", false},
	} {
		if got := addonNeedsConfirm(c.method, "notes", c.path); got != c.want {
			t.Errorf("addonNeedsConfirm(%s notes %s) = %v, want %v", c.method, c.path, got, c.want)
		}
	}
	if addonConfirmsAnyone("/password") || !addonConfirmsAnyone("/import/replace") {
		t.Error("addonConfirmsAnyone")
	}

	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "sam", false)
	sam := e.signIn("sam", userPassword)
	e.staleBy()
	for _, who := range []string{"sam", "admin"} {
		cookie := withCookie(sam)
		if who == "admin" {
			cookie = withCookie(admin)
		}
		for _, p := range []string{"/api/v1/addons/notes/import/replace", "/api/v1/addons/notes/import/%72eplace"} {
			wantConfirmRequired(t, e.do(http.MethodPost, p, nil, cookie), confirmByPassword, false)
		}
		for _, p := range []string{"/api/v1/addons/notes/import/merge", "/api/v1/addons/notes/export"} {
			method := http.MethodPost
			if strings.HasSuffix(p, "/export") {
				method = http.MethodGet
			}
			if rec := e.do(method, p, nil, cookie); strings.Contains(rec.Body.String(), "confirm_required") {
				t.Errorf("%s %s as %s asks a confirmation: %d %s", method, p, who, rec.Code, rec.Body)
			}
		}
	}
}
