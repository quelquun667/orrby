package api

import (
	"fmt"
	"net/http"
	"testing"
)

// A rescan without confirmEmpty (or with an empty body) must not carry the
// admin's confirmation: a folder that looks emptied stays suspect until the
// admin says so (found by mutation).
func TestMountRescanDoesNotConfirmByDefault(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music")
	for _, body := range []map[string]any{{"confirmEmpty": false}, nil} {
		rec := m.do(http.MethodPost, mountPath(id)+"/rescan", body, withCookie(m.adminC))
		wantStatus(t, rec, http.StatusAccepted)
	}
	if m.fm.called(fmt.Sprintf("rescan:%d:true", id)) {
		t.Errorf("a rescan without confirmEmpty reached the manager as confirmed: %v", m.fm.calls)
	}
	if !m.fm.called(fmt.Sprintf("rescan:%d:false", id)) {
		t.Errorf("the rescan did not reach the manager: %v", m.fm.calls)
	}
}
