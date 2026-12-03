package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sync"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/directory"
)

// #329: a deletion of an account runs in two transactions, with the
// personal space emptied in chunks between them (shrinkOwnedSpaces). The
// second judges again whether the account may go; nothing may change its
// mind once the space is emptied. userDeletions holds, in memory, the
// deletions under way: no other deletion, demotion or disable of their
// account runs meanwhile, and the account deleted changes no account
// (deletionBlocks); the admin counts of every other change leave out the
// accounts they delete (adminChangeRefusal). The administrator who deletes
// is not shielded: another administrator may disable, demote or delete
// them meanwhile, and the second transaction, which reads them again, then
// refuses (errActorWithdrawn). A shield would let a rogue administrator
// keep their access by deleting accounts in a loop (owner's decision,
// 2026-11-28). Memory is enough: a
// restart ends the deletions with the requests, and the space half emptied
// then goes with the next deletion of the account (owner's decision,
// 2026-11-28).

var errDeletionRunning = &apiError{status: http.StatusConflict, code: "user_deletion_running",
	message: "This account, or yours, is being deleted. Try again once the deletion is done."}

// errActorWithdrawn: the administrator who deletes is no longer an enabled
// administrator when the deletion is written.
var errActorWithdrawn = &apiError{status: http.StatusForbidden, code: "forbidden", message: "Only administrators can do this."}

// userDeletion is a deletion under way: actor deletes target.
type userDeletion struct{ actor, target int64 }

// deletionBlocks reports whether a deletion, demotion or disable of target
// by actor must wait for the deletions under way: target is deleted, or
// actor is deleted. The administrator who deletes is not shielded (see
// above). Pure.
func deletionBlocks(running []userDeletion, actor, target int64) bool {
	for _, d := range running {
		if target == d.target || actor == d.target {
			return true
		}
	}
	return false
}

// adminChangeRefusal is guardAdminChange's decision: actorID may not
// disable, demote or delete themselves (self_action), nor the last enabled
// administrator (last_admin), nor the last rescue administrator
// (rescue_admin). admins and rescue are the counts in the database; the
// accounts of pending, the deletions under way but this one, count as gone
// already. Pure.
func adminChangeRefusal(actorID int64, target directory.Account, admins, rescue int64, pending []directory.Account) error {
	if target.ID == actorID {
		return errSelfAction
	}
	admins, rescue = countsLeft(admins, rescue, target.ID, pending)
	if target.IsAdmin && !target.Disabled && admins <= 1 {
		return errLastAdmin
	}
	// #303: a local administrator with a password always stays (the
	// rescue admin), whatever the directory or the provider does.
	if !directory.KeepsRescueAdmin(rescue, target, nil) {
		return errRescueAdmin
	}
	return nil
}

// countsLeft is admins and rescue, the counts of enabled administrators and
// of rescue administrators in the database, less the accounts of pending,
// the deletions under way, but targetID's. Pure.
func countsLeft(admins, rescue, targetID int64, pending []directory.Account) (int64, int64) {
	for _, p := range pending {
		if p.ID == targetID {
			continue
		}
		if p.IsAdmin && !p.Disabled {
			admins--
		}
		if directory.IsRescueAdmin(p) {
			rescue--
		}
	}
	return admins, rescue
}

// userDeletions is the set of deletions under way.
type userDeletions struct {
	mu  sync.Mutex
	run map[*userDeletion]struct{}
}

// list is the deletions under way but self (nil: all).
func (u *userDeletions) list(self *userDeletion) []userDeletion {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]userDeletion, 0, len(u.run))
	for d := range u.run {
		if d != self {
			out = append(out, *d)
		}
	}
	return out
}

// begin records that actor deletes target. Called in the write transaction
// that judged it (deletionBlocks, guardAdminChange), so no other judgement
// runs between them; end must run once the deletion is over.
func (u *userDeletions) begin(actor, target int64) *userDeletion {
	d := &userDeletion{actor: actor, target: target}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.run == nil {
		u.run = map[*userDeletion]struct{}{}
	}
	u.run[d] = struct{}{}
	return d
}

func (u *userDeletions) end(d *userDeletion) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.run, d)
}

// guardUserChange refuses a deletion, demotion or disable of target by
// actor that waits for a deletion under way (user_deletion_running), then
// asks adminChangeRefusal, the deletions under way but self counted as
// done. In a write transaction.
func (s *Server) guardUserChange(ctx context.Context, q *store.Queries, actor, target store.User, self *userDeletion) error {
	return judgeAdminChange(ctx, q, actor, target, s.deletions.list(self))
}

// guardAdminChange is guardUserChange with no deletion under way.
func guardAdminChange(ctx context.Context, q *store.Queries, actor, target store.User) error {
	return judgeAdminChange(ctx, q, actor, target, nil)
}

func judgeAdminChange(ctx context.Context, q *store.Queries, actor, target store.User, running []userDeletion) error {
	if deletionBlocks(running, actor.ID, target.ID) {
		return errDeletionRunning
	}
	n, err := q.CountEnabledAdmins(ctx)
	if err != nil {
		return err
	}
	rescue, err := q.CountRescueAdmins(ctx)
	if err != nil {
		return err
	}
	pending, err := pendingAccounts(ctx, q, running)
	if err != nil {
		return err
	}
	return adminChangeRefusal(actor.ID, directory.AccountOf(target), n, rescue, pending)
}

// pendingAccounts reads the accounts the deletions of running delete, but
// those gone already.
func pendingAccounts(ctx context.Context, q *store.Queries, running []userDeletion) ([]directory.Account, error) {
	pending := make([]directory.Account, 0, len(running))
	for _, d := range running {
		u, err := q.GetUserByID(ctx, d.target)
		if errors.Is(err, sql.ErrNoRows) {
			continue // deleted already
		}
		if err != nil {
			return nil, err
		}
		pending = append(pending, directory.AccountOf(u))
	}
	return pending, nil
}
