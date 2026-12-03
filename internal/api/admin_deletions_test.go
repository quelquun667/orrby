package api

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/directory"
)

func TestDeletionBlocks(t *testing.T) {
	running := []userDeletion{{actor: 1, target: 2}}
	for _, c := range []struct {
		name          string
		actor, target int64
		want          bool
	}{
		{"the same target", 3, 2, true},
		// #329, security review of #363: the administrator who deletes is
		// not shielded; the second transaction reads them again.
		{"the deleting administrator", 3, 1, false},
		{"by the deleted account", 2, 3, true},
		{"crossed: the deleted deletes the deleting", 2, 1, true},
		{"another deletion by the same administrator", 1, 3, false},
		{"unrelated", 3, 4, false},
	} {
		if got := deletionBlocks(running, c.actor, c.target); got != c.want {
			t.Errorf("%s: deletionBlocks(%d, %d) = %v, want %v", c.name, c.actor, c.target, got, c.want)
		}
	}
	if deletionBlocks(nil, 1, 2) {
		t.Error("nothing under way blocks")
	}
}

func TestAdminChangeRefusal(t *testing.T) {
	admin := func(id int64) directory.Account {
		return directory.Account{ID: id, Source: directory.SourceLocal, IsAdmin: true, HasPassword: true}
	}
	dirAdmin := func(id int64) directory.Account {
		return directory.Account{ID: id, Source: "ldap", IsAdmin: true}
	}
	for _, c := range []struct {
		name           string
		actor          int64
		target         directory.Account
		admins, rescue int64
		pending        []directory.Account
		want           error
	}{
		{"self", 1, admin(1), 3, 3, nil, errSelfAction},
		{"two admins", 1, dirAdmin(2), 2, 1, nil, nil},
		{"the last admin", 1, dirAdmin(2), 1, 0, nil, errLastAdmin},
		{"another admin deleted meanwhile counts as gone", 1, dirAdmin(2), 2, 0, []directory.Account{dirAdmin(3)}, errLastAdmin},
		{"the last rescue admin", 1, admin(2), 3, 1, nil, errRescueAdmin},
		// #329: two rescue admins, each deleted by a directory admin at the
		// same time; the second deletion is refused at its start, not after
		// its space is emptied.
		{"another rescue admin deleted meanwhile", 1, admin(2), 4, 2, []directory.Account{admin(3)}, errRescueAdmin},
		{"its own deletion is not pending twice", 1, admin(2), 3, 2, []directory.Account{admin(2)}, nil},
		{"a member", 1, directory.Account{ID: 2, Source: directory.SourceLocal}, 1, 1, nil, nil},
	} {
		if got := adminChangeRefusal(c.actor, c.target, c.admins, c.rescue, c.pending); !errors.Is(got, c.want) {
			t.Errorf("%s: adminChangeRefusal = %v, want %v", c.name, got, c.want)
		}
	}
}

// #329, review finding 1: two administrators delete each other at the same
// time. While the first deletion runs (between its transactions, where the
// personal space is emptied), the other's deletion and demotion of the
// first are refused with 409, and the first goes to its end.
func TestDeleteUsersCrossedRefused(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	adminID := int64(e.count(`SELECT id FROM users WHERE username = 'admin'`))
	alexID := e.createUser(admin, "alex", true)
	alex := sessionCookieOf(t, e.login("alex", userPassword, false))
	ran := false
	e.srv.testHookDeleteBetween = func() {
		e.srv.testHookDeleteBetween = nil
		ran = true
		wantError(t, e.do(http.MethodDelete, userPath(adminID), nil, withCookie(alex)), http.StatusConflict, "user_deletion_running")
		wantError(t, e.do(http.MethodPatch, userPath(adminID), map[string]any{"isAdmin": false}, withCookie(alex)),
			http.StatusConflict, "user_deletion_running")
		wantError(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"disabled": true}, withCookie(admin)),
			http.StatusConflict, "user_deletion_running")
	}
	wantStatus(t, e.do(http.MethodDelete, userPath(alexID), nil, withCookie(admin)), http.StatusNoContent)
	if !ran {
		t.Fatal("the hook between the transactions did not run")
	}
	if n := e.count(`SELECT count(*) FROM users WHERE id = ?`, adminID); n != 1 {
		t.Error("the deleting administrator was deleted")
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action IN ('user.delete_started', 'user.delete')`); n != 2 {
		t.Errorf("%d lines of the deletion, want 2 (started, delete)", n)
	}
	// Once over, the deletions under way are forgotten.
	if n := len(e.srv.deletions.list(nil)); n != 0 {
		t.Errorf("%d deletions still under way", n)
	}
}

// #329: the second transaction fails (the database refuses): the account
// stays, and the line written before the space was emptied is there.
func TestDeleteUserSecondTransactionFailsLeavesItsLine(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)
	e.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size) SELECT 'n1', id, 'a.txt', 0, 100 FROM spaces WHERE owner_id = ?`, alexID)
	e.srv.testHookDeleteBetween = func() {
		e.exec(`CREATE TRIGGER refuse_delete BEFORE DELETE ON users BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	}
	wantError(t, e.do(http.MethodDelete, userPath(alexID), nil, withCookie(admin)), http.StatusInternalServerError, "internal")
	if n := e.count(`SELECT count(*) FROM users WHERE id = ?`, alexID); n != 1 {
		t.Fatal("the account went although the transaction failed")
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'user.delete_started' AND target_id = ?`, alexID); n != 1 {
		t.Errorf("%d user.delete_started lines, want 1: the emptied space left no trace", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'user.delete'`); n != 0 {
		t.Errorf("%d user.delete lines for a deletion that failed", n)
	}
	if n := len(e.srv.deletions.list(nil)); n != 0 {
		t.Errorf("%d deletions still under way after a failure", n)
	}
}

// #329: the deleting administrator demoted between the transactions (in
// the database, as a path the gate does not follow would): the second
// transaction reads them again and deletes nothing.
func TestDeleteUserActorDemotedBetweenRefused(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	adminID := int64(e.count(`SELECT id FROM users WHERE username = 'admin'`))
	alexID := e.createUser(admin, "alex", false)
	e.srv.testHookDeleteBetween = func() {
		e.exec(`UPDATE users SET is_admin = 0 WHERE id = ?`, adminID)
	}
	wantError(t, e.do(http.MethodDelete, userPath(alexID), nil, withCookie(admin)), http.StatusForbidden, "forbidden")
	if n := e.count(`SELECT count(*) FROM users WHERE id = ?`, alexID); n != 1 {
		t.Error("a demoted administrator deleted the account")
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'user.delete_started'`); n != 1 {
		t.Errorf("%d user.delete_started lines, want 1", n)
	}
}

// #329, security review of #363: a deletion under way does not shield the
// administrator who makes it. While admin deletes alex, admin may start
// another deletion, and bob, another administrator, demotes or disables
// admin: the deletion of alex is then refused (demoted: 403, by the second
// transaction, which reads admin again; disabled: 401, the session is
// closed), alex stays, and the line written before the space was emptied
// is there.
func TestDeleteUserDeletingAdminNotShielded(t *testing.T) {
	for _, c := range []struct {
		change map[string]any
		status int
		code   string
	}{
		{map[string]any{"isAdmin": false}, http.StatusForbidden, "forbidden"},
		{map[string]any{"disabled": true}, http.StatusUnauthorized, "unauthenticated"},
	} {
		t.Run(fmt.Sprint(c.change), func(t *testing.T) {
			deletingAdminNotShielded(t, c.change, c.status, c.code)
		})
	}
}

func deletingAdminNotShielded(t *testing.T, change map[string]any, status int, code string) {
	e := newEnv(t)
	admin := e.setupAdmin()
	adminID := int64(e.count(`SELECT id FROM users WHERE username = 'admin'`))
	alexID := e.createUser(admin, "alex", false)
	danaID := e.createUser(admin, "dana", false)
	e.createUser(admin, "bob", true)
	bob := sessionCookieOf(t, e.login("bob", userPassword, false))
	ran := false
	e.srv.testHookDeleteBetween = func() {
		e.srv.testHookDeleteBetween = nil
		ran = true
		wantStatus(t, e.do(http.MethodDelete, userPath(danaID), nil, withCookie(admin)), http.StatusNoContent)
		if res := e.do(http.MethodPatch, userPath(adminID), change, withCookie(bob)); res.Code != http.StatusOK {
			t.Errorf("changing the deleting administrator: status %d, want 200 (the deletion shields them)", res.Code)
		}
	}
	wantError(t, e.do(http.MethodDelete, userPath(alexID), nil, withCookie(admin)), status, code)
	if !ran {
		t.Fatal("the hook between the transactions did not run")
	}
	if n := e.count(`SELECT count(*) FROM users WHERE id = ?`, alexID); n != 1 {
		t.Error("a disabled administrator deleted the account")
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'user.delete_started' AND target_id = ?`, alexID); n != 1 {
		t.Errorf("%d user.delete_started lines for alex, want 1", n)
	}
	if n := len(e.srv.deletions.list(nil)); n != 0 {
		t.Errorf("%d deletions still under way", n)
	}
}

// #329: the account being deleted changes no other account meanwhile, even
// one that has nothing to do with the deletion (409); the deletion then
// goes to its end.
func TestDeleteUserDeletedAccountActsRefused(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	bobID := e.createUser(admin, "bob", true)
	bob := sessionCookieOf(t, e.login("bob", userPassword, false))
	danaID := e.createUser(admin, "dana", false)
	ran := false
	e.srv.testHookDeleteBetween = func() {
		e.srv.testHookDeleteBetween = nil
		ran = true
		wantError(t, e.do(http.MethodPatch, userPath(danaID), map[string]any{"disabled": true}, withCookie(bob)),
			http.StatusConflict, "user_deletion_running")
		wantError(t, e.do(http.MethodDelete, userPath(danaID), nil, withCookie(bob)), http.StatusConflict, "user_deletion_running")
	}
	wantStatus(t, e.do(http.MethodDelete, userPath(bobID), nil, withCookie(admin)), http.StatusNoContent)
	if !ran {
		t.Fatal("the hook between the transactions did not run")
	}
	if n := e.count(`SELECT count(*) FROM users WHERE id = ? AND disabled = 0`, danaID); n != 1 {
		t.Error("the account being deleted changed dana")
	}
}

// #329, contre-verification of #363: the deletions under way count as gone
// in the administrator counts of every other change, in the judgement
// itself (judgeAdminChange), not only in the pure adminChangeRefusal. Two
// rescue administrators (admin, alex) and bob, an administrator with no
// password. While bob deletes alex, bob's demotion or disable of admin
// would leave no rescue administrator once alex goes: refused with 409
// rescue_admin. Without the deletion under way counted, the database still
// holds two of them and the change would go through.
func TestDeletionUnderWayCountsInTheAdminJudgement(t *testing.T) {
	for _, c := range []struct {
		name   string
		change map[string]any
	}{
		{"demote", map[string]any{"isAdmin": false}},
		{"disable", map[string]any{"disabled": true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			admin := e.setupAdmin()
			adminID := int64(e.count(`SELECT id FROM users WHERE username = 'admin'`))
			alexID := e.createUser(admin, "alex", true)
			e.createUser(admin, "bob", true)
			bob := sessionCookieOf(t, e.login("bob", userPassword, false))
			bobID := int64(e.count(`SELECT id FROM users WHERE username = 'bob'`))
			// bob keeps the session he has but is no rescue administrator
			// (no password here: as a directory administrator).
			e.exec(`UPDATE users SET password_hash = NULL WHERE id = ?`, bobID)
			ran := false
			e.srv.testHookDeleteBetween = func() {
				e.srv.testHookDeleteBetween = nil
				ran = true
				wantError(t, e.do(http.MethodPatch, userPath(adminID), c.change, withCookie(bob)), http.StatusConflict, "rescue_admin")
				if n := e.count(`SELECT count(*) FROM users WHERE id = ? AND is_admin = 1 AND disabled = 0`, adminID); n != 1 {
					t.Error("the last rescue administrator was changed while the other was being deleted")
				}
			}
			wantStatus(t, e.do(http.MethodDelete, userPath(alexID), nil, withCookie(bob)), http.StatusNoContent)
			if !ran {
				t.Fatal("the hook between the transactions did not run")
			}
			if n := e.count(`SELECT count(*) FROM users WHERE id = ?`, alexID); n != 0 {
				t.Error("alex was not deleted")
			}
		})
	}
}

func TestCountsLeft(t *testing.T) {
	rescue := func(id int64) directory.Account {
		return directory.Account{ID: id, Source: directory.SourceLocal, IsAdmin: true, HasPassword: true}
	}
	off := rescue(4)
	off.Disabled = true
	pending := []directory.Account{rescue(2), {ID: 3, Source: "ldap", IsAdmin: true}, off, {ID: 5, Source: directory.SourceLocal}}
	if a, r := countsLeft(5, 3, 9, pending); a != 3 || r != 2 {
		t.Errorf("countsLeft(5, 3) = %d, %d, want 3, 2: an enabled admin less per deletion, a rescue admin less per rescue one", a, r)
	}
	// The account judged is never taken off twice.
	if a, r := countsLeft(5, 3, 2, pending); a != 4 || r != 3 {
		t.Errorf("countsLeft(target pending) = %d, %d, want 4, 3", a, r)
	}
	if a, r := countsLeft(5, 3, 9, nil); a != 5 || r != 3 {
		t.Errorf("countsLeft(nothing under way) = %d, %d, want 5, 3", a, r)
	}
}

// #329, security review of #363: linking a directory conflict turns a
// local account into a directory one, so it may take away a rescue
// administrator. It waits for the deletions under way, as a demotion does.
func TestDirectoryLinkWaitsForDeletions(t *testing.T) {
	setup := func(t *testing.T) (*testEnv, *http.Cookie, int64, int64, string) {
		f := &fakeDirectory{verify: dirOK("g-boss", "boss", true)}
		e, admin := newDirEnv(t, f)
		e.exec(`INSERT INTO users (username, source, external_id, is_admin) VALUES ('boss', 'ldap', 'g-boss', 1)`)
		boss := sessionCookieOf(t, e.login("boss", "Directory-pass1", false))
		adminID := int64(e.count(`SELECT id FROM users WHERE username = 'admin'`))
		alexID := e.createUser(admin, "alex", true) // a second rescue administrator
		e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at) VALUES ('user', 'ldap', 'g-alex', 'alex', ?, 1)`, alexID)
		cid := e.count(`SELECT id FROM directory_conflicts WHERE wanted_name = 'alex'`)
		return e, boss, adminID, alexID, "/api/v1/admin/directory/conflicts/" + dirItoa(cid) + "/link"
	}
	t.Run("the other rescue administrator", func(t *testing.T) {
		e, boss, adminID, alexID, link := setup(t)
		ran := false
		e.srv.testHookDeleteBetween = func() {
			e.srv.testHookDeleteBetween = nil
			ran = true
			wantError(t, e.do(http.MethodPost, link, map[string]any{"confirmName": "alex"}, withCookie(boss)), http.StatusConflict, "rescue_admin")
		}
		wantStatus(t, e.do(http.MethodDelete, userPath(adminID), nil, withCookie(boss)), http.StatusNoContent)
		if !ran {
			t.Fatal("the hook between the transactions did not run")
		}
		if n := e.count(`SELECT count(*) FROM users WHERE id = ?`, adminID); n != 0 {
			t.Error("the deletion did not go to its end")
		}
		if n := e.count(`SELECT count(*) FROM users WHERE id = ? AND source = 'local' AND password_hash IS NOT NULL`, alexID); n != 1 {
			t.Error("the last rescue administrator was linked to the directory")
		}
	})
	t.Run("the account being deleted", func(t *testing.T) {
		e, boss, _, alexID, link := setup(t)
		ran := false
		e.srv.testHookDeleteBetween = func() {
			e.srv.testHookDeleteBetween = nil
			ran = true
			wantError(t, e.do(http.MethodPost, link, map[string]any{"confirmName": "alex"}, withCookie(boss)), http.StatusConflict, "user_deletion_running")
		}
		wantStatus(t, e.do(http.MethodDelete, userPath(alexID), nil, withCookie(boss)), http.StatusNoContent)
		if !ran {
			t.Fatal("the hook between the transactions did not run")
		}
		if n := e.count(`SELECT count(*) FROM users WHERE id = ?`, alexID); n != 0 {
			t.Error("alex was not deleted")
		}
	})
	t.Run("by an administrator being deleted", func(t *testing.T) {
		e, boss, _, alexID, link := setup(t)
		bossID := int64(e.count(`SELECT id FROM users WHERE username = 'boss'`))
		admin := sessionCookieOf(t, e.login("admin", adminPassword, false))
		ran := false
		e.srv.testHookDeleteBetween = func() {
			e.srv.testHookDeleteBetween = nil
			ran = true
			wantError(t, e.do(http.MethodPost, link, map[string]any{"confirmName": "alex"}, withCookie(boss)), http.StatusConflict, "user_deletion_running")
		}
		wantStatus(t, e.do(http.MethodDelete, userPath(bossID), nil, withCookie(admin)), http.StatusNoContent)
		if !ran {
			t.Fatal("the hook between the transactions did not run")
		}
		if n := e.count(`SELECT count(*) FROM users WHERE id = ? AND source = 'local'`, alexID); n != 1 {
			t.Error("an administrator being deleted linked an account")
		}
	})
	t.Run("nothing under way", func(t *testing.T) {
		e, boss, _, alexID, link := setup(t)
		wantStatus(t, e.do(http.MethodPost, link, map[string]any{"confirmName": "alex"}, withCookie(boss)), http.StatusNoContent)
		if n := e.count(`SELECT count(*) FROM users WHERE id = ? AND source = 'ldap'`, alexID); n != 1 {
			t.Error("alex was not linked")
		}
	})
}
