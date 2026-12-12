package api

import (
	"context"
	"database/sql"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
)

// The password rule of accounts on the Users page (#275). This file belongs
// to #275 alone: updateUser and the user's JSON call these hooks, wired
// once by #271.

// checkUserPassword gives the field code of a password an administrator
// sets for the account username ("" when it follows the accounts' rule:
// auth.CheckAccountPassword), before any transaction.
func checkUserPassword(ctx context.Context, q *store.Queries, password, username string) (string, error) {
	rules, err := passwordRules(ctx, q)
	if err != nil {
		return "", err
	}
	return auth.CheckAccountPassword(rules.Accounts, password, username), nil
}

// applyUserPassword runs in the transaction of a reset, after the new hash
// is saved: the password follows the rule (checked before), so its flag is
// cleared, and the date of the change is kept (now is the server's clock). The account's API tokens
// are revoked by revokeUserTokens (#276), which updateUser calls next.
func applyUserPassword(ctx context.Context, q *store.Queries, target store.User, now time.Time) error {
	u, err := q.GetUserByID(ctx, target.ID)
	if err != nil {
		return err
	}
	_, err = q.SetUserPasswordHashNow(ctx, store.SetUserPasswordHashNowParams{
		PasswordHash: u.PasswordHash, ChangedAt: sql.NullInt64{Int64: now.Unix(), Valid: true}, ID: u.ID,
	})
	return err
}

// fillUserPassword sets `passwordChangeAsked` in the person's JSON (the
// administration, and GET /auth/me for the caller's own): the password was
// found outside the rule at a sign-in, and the server asks for a change.
// For the person's own view (sign-in, GET /auth/me), a rule that cannot be
// read never fails the answer: the error comes back as a softFillError, the
// caller logs it and the flag stays false.
func fillUserPassword(ctx context.Context, q *store.Queries, u store.User, j *userJSON, admin bool) error {
	if !u.PasswordOutsideRuleAt.Valid {
		return nil
	}
	rules, err := passwordRules(ctx, q)
	if err != nil {
		if !admin {
			return &softFillError{err: err}
		}
		return err
	}
	j.PasswordChangeAsked = auth.ChangeAsked(rules, true)
	return nil
}

// softFillError is a field of the person's own view that could not be
// filled: logged, never a 500.
type softFillError struct{ err error }

func (e *softFillError) Error() string { return e.err.Error() }
func (e *softFillError) Unwrap() error { return e.err }

// adminMayResetPassword says whether an administrator may set a password
// through PATCH /admin/users/{id}: never their own, which goes through
// POST /account/password and its current password, so a stolen admin
// session cannot replace it (owner's decision, 2026-11-25).
func adminMayResetPassword(actorID, targetID int64) bool {
	return actorID != targetID
}
