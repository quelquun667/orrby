package api

// #352 (cross-check of #329): the put-back of a failed "Replace" in a
// mounted space runs even when the session of the request ended meanwhile.

import (
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

// #329: the put-back of the file a failed "Replace" trashed runs although
// the request's session ended: the old file comes back to its place.
func TestSessionClosedUnreplaceMountedStillRuns(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	user, err := m.srv.q.GetUserByID(t.Context(), m.alexID)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := m.srv.openMount(id)
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, m.tusSend(m.alexC, id, "", "old.txt", "OLD"), http.StatusNoContent)
	var nid string
	if err := m.db.QueryRowContext(t.Context(), `SELECT id FROM nodes WHERE space_id = ? AND name = 'old.txt'`, id).Scan(&nid); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, m.do(http.MethodDelete, "/api/v1/nodes/"+nid, nil, withCookie(m.alexC)), http.StatusNoContent)
	ctx := endedCtx(t, m.testEnv, m.alexID, func() {
		wantStatus(t, m.do(http.MethodPatch, userPath(m.alexID), map[string]any{"password": "another-password-2"}, withCookie(m.adminC)), http.StatusOK)
	})
	m.srv.unreplaceMounted(ctx, user, ms, space.Ref{Dir: true}, nid)
	if rel := m.relPath(nid); rel != "old.txt" {
		t.Errorf("the old file is at %q, want it put back at old.txt: the put-back of an ended session was refused", rel)
	}
}
