package api

import (
	"net/http"
	"testing"
)

// A link made after the administration changed the links' rule follows the
// new rule, end to end: refused under it, accepted once it holds (#275).
func TestLinkPasswordFollowsTheRuleOfTheAdministration(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "notes.txt", "hello world")
	body := func(password string) map[string]any {
		return map[string]any{"kind": "share", "nodeId": "f1", "password": password}
	}
	// 8 characters of the 4 kinds follow the default rule of links.
	wantStatus(t, f.do(http.MethodPost, "/api/v1/links", body("Abcd-123"), withCookie(f.alexC)), http.StatusCreated)

	// The administration asks for 12 characters.
	wantStatus(t, f.do(http.MethodPatch, "/api/v1/admin/password-rules",
		map[string]any{"links": rule(12, true, true, true, true)}, withCookie(f.adminC)), http.StatusOK)

	d := wantError(t, f.do(http.MethodPost, "/api/v1/links", body("Abcd-123"), withCookie(f.alexC)),
		http.StatusUnprocessableEntity, "validation")
	if d.Fields["password"] != "too_short" {
		t.Errorf("under the new rule: fields %v", d.Fields)
	}
	wantStatus(t, f.do(http.MethodPost, "/api/v1/links", body("Abcd-123-Efgh"), withCookie(f.alexC)), http.StatusCreated)

	// The rule is read again from the administration's setting at each
	// creation: going back to the default accepts the short one.
	wantStatus(t, f.do(http.MethodPatch, "/api/v1/admin/password-rules",
		map[string]any{"links": rule(8, true, true, true, true)}, withCookie(f.adminC)), http.StatusOK)
	wantStatus(t, f.do(http.MethodPost, "/api/v1/links", body("Abcd-123"), withCookie(f.alexC)), http.StatusCreated)
}
