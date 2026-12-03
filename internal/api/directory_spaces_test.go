package api

import (
	"net/http"
	"testing"
)

// A password of spaces only is never sent to the directory (owner's
// decision, 2026-11-26): the core refuses it like an empty one.
func TestDirectorySignInNeverSendsSpaces(t *testing.T) {
	f := &fakeDirectory{verify: dirOK("g-lou", "lou", true)}
	e, _ := newDirEnv(t, f)
	n := f.calls.Load()
	wantStatus(t, e.login("lou", "   ", false), http.StatusUnauthorized)
	if f.calls.Load() != n {
		t.Errorf("the directory was asked %d times for a password of spaces", f.calls.Load()-n)
	}
}
