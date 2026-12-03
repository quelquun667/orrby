package history

import (
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// A request made with an API token of an administrator never has the source
// "admin": in the shared space 2 (an entry for Sam only) the administrator
// reaches the file with the session, and not with the token. Each reading
// method of the Reader goes through person(), so one covers the door.
func TestWithoutAdminDropsTheAdministratorSource(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	if _, err := f.r.Versions(ctx, admID, idF1); err != nil {
		t.Fatalf("session of the administrator: Versions = %v", err)
	}
	tok := WithoutAdmin(ctx, admID)
	if _, err := f.r.Versions(tok, admID, idF1); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("token of the administrator: Versions = %v, want ErrNotFound", err)
	}
	if _, err := f.r.Children(tok, admID, 0, idA, at(2500)); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("token of the administrator: Children = %v, want ErrNotFound", err)
	}
	if _, err := f.r.RestoreVersion(tok, admID, idF1, "x"); err == nil {
		t.Error("token of the administrator: RestoreVersion = nil, want a refusal")
	}
	// The token of another account does not take the flag away.
	if _, err := f.r.Versions(WithoutAdmin(ctx, samID), admID, idF1); err != nil {
		t.Errorf("token of someone else: Versions = %v", err)
	}
}
