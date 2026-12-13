package api

import (
	"net/http"
	"testing"
)

// The move's actions that take no field (pause, resume, retry,
// remind-later) refuse an unknown one, like every other route (1.10.0
// review, F-2); no body and an empty object stay accepted.
func TestMoveActionsRefuseUnknownFields(t *testing.T) {
	e, admin, _, _ := newMoveEnv(t)
	c := withCookie(admin)
	for _, p := range []string{"move/pause", "move/resume", "move/retry", "old/remind-later"} {
		route := "/api/v1/admin/storage/" + p
		wantError(t, e.do(http.MethodPost, route, map[string]any{"zz": 1}, c), http.StatusBadRequest, "bad_request")
		none := e.do(http.MethodPost, route, nil, c)
		empty := e.do(http.MethodPost, route, map[string]any{}, c)
		if none.Code == http.StatusBadRequest || empty.Code != none.Code {
			t.Errorf("%s: no body = %d, {} = %d; want the same answer, not 400", p, none.Code, empty.Code)
		}
	}
}
