package api

// #352 (review of #329, finding 2): withdrawing the administrator role ends
// only what the role let in; the person's other requests go on.

import (
	"net/http"
	"testing"
)

// promoteAlex makes alex an administrator; alex's session reads the role
// on each request.
func promoteAlex(t *testing.T, u *uploadEnv, admin bool) {
	t.Helper()
	wantStatus(t, u.do(http.MethodPatch, userPath(u.alex.ID), map[string]any{"isAdmin": admin}, withCookie(u.adminC)), http.StatusOK)
}

// An upload and a folder of a demoted administrator's own space, held
// across the demotion, go on: neither used the role.
func TestSessionClosedDemotionKeepsOtherRequests(t *testing.T) {
	u := newUploadEnv(t)
	promoteAlex(t, u, true)
	loc := u.mustCreate(u.alexC, 4, u.alexMeta("kept.txt"))
	upload := holdRaw(t, u.testEnv, http.MethodPatch, loc, []byte("kept"), map[string]string{
		"Tus-Resumable": "1.0.0", "Content-Type": "application/offset+octet-stream", "Upload-Offset": "0",
	}, u.alexC)
	folder := holdRequest(t, u.testEnv, http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": u.alexSpace, "name": "kept"}, u.alexC)
	promoteAlex(t, u, false)
	if rec := upload(); rec.Code != http.StatusNoContent {
		t.Errorf("upload: status = %d, want 204; body %s", rec.Code, rec.Body.String())
	}
	wantStatus(t, folder(), http.StatusCreated)
	if n := u.count(`SELECT count(*) FROM nodes WHERE name IN ('kept', 'kept.txt')`); n != 2 {
		t.Errorf("%d of the 2 nodes written, want both", n)
	}
	// The session lives on, without the role.
	wantStatus(t, u.do(http.MethodGet, "/api/v1/admin/users", nil, withCookie(u.alexC)), http.StatusForbidden)
}
