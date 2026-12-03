package api

import (
	"net/http"
	"testing"
)

// TestAdminSettingsLinkCreation: the server's default of the permission
// "Create links" (#245): the audience of the setup picks it while the key is
// never written, and an admin changes it with PATCH /admin/settings.
func TestAdminSettingsLinkCreation(t *testing.T) {
	f := newFilesTest(t)
	const path = "/api/v1/admin/settings"
	get := func() string {
		rec := f.do(http.MethodGet, path, nil, withCookie(f.adminC))
		wantStatus(t, rec, http.StatusOK)
		return decodeAs[adminSettingsJSON](t, rec).LinkCreation
	}

	// The test installation's audience is "personal".
	if got := get(); got != linkCreationEveryone {
		t.Errorf("personal audience: linkCreation = %q, want %q", got, linkCreationEveryone)
	}
	f.exec(`UPDATE settings SET value = 'team' WHERE key = 'audience'`)
	if got := get(); got != linkCreationAllowedOnly {
		t.Errorf("team audience: linkCreation = %q, want %q", got, linkCreationAllowedOnly)
	}

	rec := f.do(http.MethodPatch, path, map[string]any{"linkCreation": linkCreationEveryone}, withCookie(f.adminC))
	wantStatus(t, rec, http.StatusOK)
	if got := get(); got != linkCreationEveryone {
		t.Errorf("after PATCH: linkCreation = %q, want %q", got, linkCreationEveryone)
	}

	for _, bad := range []any{"nobody", "", 1, true, nil} {
		rec := f.do(http.MethodPatch, path, map[string]any{"linkCreation": bad}, withCookie(f.adminC))
		d := wantError(t, rec, http.StatusUnprocessableEntity, "validation")
		if d.Fields["linkCreation"] != "invalid" {
			t.Errorf("linkCreation %v: fields = %v, want linkCreation invalid", bad, d.Fields)
		}
	}
	if got := get(); got != linkCreationEveryone {
		t.Errorf("a refused PATCH changed linkCreation to %q", got)
	}
}
