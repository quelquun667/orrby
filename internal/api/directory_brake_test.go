package api

import (
	"net/http"
	"slices"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/directory"
)

// #329 (composants-2, high): with a too wide administrators group, the sync
// is held for "admins", but each member who signed in for the first time
// became an administrator, past the brake. A first sign-in now makes an
// ordinary account (owner's decision, 2026-11-28); the role comes from the
// next sync, which the brake counts.
func TestDirectoryFirstSignInNeverGrantsAdmin(t *testing.T) {
	names := []string{"ana", "ben", "cyd"}
	snap := addon.Snapshot{AdminGroupSet: true}
	for _, n := range names {
		snap.Users = append(snap.Users, addon.DirectoryUser{ExternalID: "g-" + n, Username: n, Admin: true})
	}
	if held := directory.HoldReasons(directory.PlanSync(directory.KindLDAP, snap, nil, nil, nil), 0, 0, false); !slices.Contains(held, addon.HoldAdmins) {
		t.Fatalf("premise: a sync of the three is not held for admins: %v", held)
	}
	f := &fakeDirectory{verify: func(req addon.VerifyRequest) (addon.VerifyResult, error) {
		return addon.VerifyResult{Status: addon.VerifyOK, Active: true, Member: true, AdminGroupSet: true,
			User: &addon.DirectoryUser{ExternalID: "g-" + req.Username, Username: req.Username, Admin: true}}, nil
	}}
	e, _ := newDirEnv(t, f)
	for _, n := range names {
		wantStatus(t, e.login(n, "Directory-pass1", false), http.StatusOK)
	}
	if got := e.count(`SELECT count(*) FROM users WHERE source = 'ldap' AND is_admin = 1`); got != 0 {
		t.Fatalf("%d directory administrators created by first sign-ins, want 0", got)
	}
	if got := e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.admin_granted'`); got != 0 {
		t.Errorf("%d grants written to the journal by first sign-ins", got)
	}
	// The sync that follows sees three administrators to make: held.
	rep, err := e.srv.DirectoryLayer().ApplySync(t.Context(), snap)
	if err != nil || !rep.Held || !slices.Contains(rep.HeldFor, addon.HoldAdmins) {
		t.Fatalf("the next sync: %+v, %v; want held for admins", rep, err)
	}
	if got := e.count(`SELECT count(*) FROM users WHERE source = 'ldap' AND is_admin = 1`); got != 0 {
		t.Errorf("%d administrators after a held sync", got)
	}
	// One administrator in the directory: the sync gives that one the role.
	snap.Users[1].Admin, snap.Users[2].Admin = false, false
	if rep, err = e.srv.DirectoryLayer().ApplySync(t.Context(), snap); err != nil || rep.Held {
		t.Fatalf("one administrator: %+v, %v", rep, err)
	}
	if e.count(`SELECT count(*) FROM users WHERE username = 'ana' AND is_admin = 1`) != 1 ||
		e.count(`SELECT count(*) FROM users WHERE source = 'ldap' AND is_admin = 1`) != 1 {
		t.Error("the sync did not make ana, and only ana, an administrator")
	}
}

// #329 (composants-2, low 3): a first sign-in whose SID another account
// already carries (one gone from the directory, kept disabled) answered
// 500 on every try. It is refused as a wrong password and listed "To link",
// as the sync does.
func TestDirectoryFirstSignInWithATakenSIDIsAConflict(t *testing.T) {
	const sid = "S-1-5-21-1-2-3-1104"
	f := &fakeDirectory{verify: func(req addon.VerifyRequest) (addon.VerifyResult, error) {
		return addon.VerifyResult{Status: addon.VerifyOK, Active: true, Member: true,
			User: &addon.DirectoryUser{ExternalID: "g-noe", Username: "noe", SID: sid}}, nil
	}}
	e, _ := newDirEnv(t, f)
	e.exec(`INSERT INTO users (username, source, external_id, directory_sid, disabled, disabled_by)
		VALUES ('old', 'ldap', 'g-old', ?, 1, 'directory')`, sid)
	holder := e.count(`SELECT id FROM users WHERE username = 'old'`)
	for range 2 {
		wantStatus(t, e.login("noe", "Directory-pass1", false), http.StatusUnauthorized)
	}
	if e.count(`SELECT count(*) FROM users WHERE username = 'noe'`) != 0 {
		t.Fatal("an account was created with a SID another one carries")
	}
	if got := e.count(`SELECT count(*) FROM directory_conflicts WHERE kind = 'user' AND source = 'ldap'
		AND external_id = 'g-noe' AND wanted_name = 'noe' AND local_id = ?`, holder); got != 1 {
		t.Errorf("%d conflicts To link for noe, want 1 that names the account that carries the SID", got)
	}
}
