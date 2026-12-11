package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/inflight"
)

// One's own password (#275): its change from the Account page, and the flag
// of a password found outside the rule at sign-in.

type changePasswordRequest struct {
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
}

// changeOwnPassword answers POST /account/password. The checks, in order:
// a directory account (409 not_local); the new password against the
// accounts' rule (422 fields.newPassword), before any hash; the current
// password (reauth: 403 wrong_password, counted per session, which is closed
// with 401 once it has used its tries; 429 rate_limited past the wide cap of
// the account). Then, in one transaction: the session still there (401
// otherwise) and the hash the current password was checked against still in
// place (409 password_changed otherwise: another change won the race); the
// new hash (which clears the flag of a password outside the rule), every
// other session of the account ended and the caller's renewed (a new
// cookie, same expiry: #329), every API token revoked (owner's
// decision, 2026-11-25), and the known places forgotten but this device. The
// route sits under /account, which an API token never reaches (#276).
func (s *Server) changeOwnPassword(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	user := sess.user
	var req changePasswordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if user.Source != "local" {
		writeError(w, http.StatusConflict, "not_local", "Directory accounts change their password in their directory.")
		return
	}
	rules, err := passwordRules(r.Context(), s.q)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if code := auth.CheckAccountPassword(rules.Accounts, req.NewPassword, user.Username); code != "" {
		writeValidation(w, "Some fields are invalid.", map[string]string{"newPassword": code})
		return
	}
	if !s.reauth(w, r, req.CurrentPassword) {
		return
	}
	if s.passwordCheckedHook != nil {
		s.passwordCheckedHook()
	}
	hash, err := auth.HashPassword(r.Context(), req.NewPassword, s.params)
	if err != nil {
		s.hashFailed(w, r, err)
		return
	}
	now := sql.NullInt64{Int64: s.now().Unix(), Valid: true}
	var renewed *http.Cookie
	err = s.withSQLTx(r.Context(), func(tx *sql.Tx, q *store.Queries) error {
		ctx := r.Context()
		if _, err := q.GetSessionByTokenHash(ctx, store.GetSessionByTokenHashParams{
			TokenHash: sess.tokenHash, Now: s.now().Unix(),
		}); errors.Is(err, sql.ErrNoRows) {
			return &apiError{status: http.StatusUnauthorized, code: "unauthenticated", message: "This session has ended."}
		} else if err != nil {
			return err
		}
		n, err := q.SetOwnPasswordHash(ctx, store.SetOwnPasswordHashParams{
			PasswordHash: sql.NullString{String: hash, Valid: true}, ChangedAt: now, ID: user.ID,
			CheckedHash: user.PasswordHash,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return &apiError{status: http.StatusConflict, code: "password_changed",
				message: "The password was changed meanwhile: sign in again."}
		}
		// The other sessions end, and the requests they or a token let
		// in still in flight with them (#329).
		if err := s.gate.EndSessions(ctx, tx, inflight.Scope{UserID: user.ID, Keep: sess.tokenHash, Tokens: true}); err != nil {
			return err
		}
		// The caller's own session gets a new token (#329): a copy of its
		// cookie stops working too.
		if renewed, err = s.renewSession(ctx, tx, r, sess, now.Int64); err != nil {
			return err
		}
		if err := revokeUserTokens(ctx, q, user.ID, time.Unix(now.Int64, 0)); err != nil {
			return err
		}
		if err := s.audit(ctx, q, r, audit.Event{Action: audit.AuthPasswordChange, Target: userTarget(user)}); err != nil { // #277
			return err
		}
		if _, err = q.DeleteUserKnownLogins(ctx, store.DeleteUserKnownLoginsParams{UserID: user.ID, KeepKey: sess.deviceKey}); err != nil {
			return err
		}
		// #303: the temporary password of `orrby admin reset-password` is
		// replaced.
		return q.ClearMustChangePassword(ctx, user.ID)
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	// The sign-ins waiting for a code proved the old password: they go, as
	// with an admin's reset (#329). openSession compares the hash too.
	s.challenges.dropUser(user.ID)
	s.setSessionCookie(w, r, renewed)
	w.WriteHeader(http.StatusNoContent)
}

// notePasswordRule runs at sign-in, once the password is right (the only
// moment the server sees it): it records that the password no longer
// follows the accounts' rule, or clears that record once it does again (a
// relaxed rule). Both writes hold only while the hash just checked is still
// in place, so a sign-in during a change never flags the new password. It
// never refuses the sign-in: a failure is logged and the user returned as
// it was.
func (s *Server) notePasswordRule(ctx context.Context, user store.User, password string) store.User {
	rules, err := passwordRules(ctx, s.q)
	if err != nil {
		s.logger.ErrorContext(ctx, "password rules unreadable at sign-in", "error", err.Error())
		return user
	}
	mark, clear := auth.RuleChangeAtSignIn(rules.Accounts, password, user.PasswordOutsideRuleAt.Valid)
	switch {
	case mark:
		at := sql.NullInt64{Int64: s.now().Unix(), Valid: true}
		err = s.q.MarkPasswordOutsideRule(ctx, store.MarkPasswordOutsideRuleParams{
			At: at, ID: user.ID, CheckedHash: user.PasswordHash,
		})
		if err == nil {
			user.PasswordOutsideRuleAt = at
		}
	case clear:
		err = s.q.ClearPasswordOutsideRule(ctx, store.ClearPasswordOutsideRuleParams{
			ID: user.ID, CheckedHash: user.PasswordHash,
		})
		if err == nil {
			user.PasswordOutsideRuleAt = sql.NullInt64{}
		}
	}
	if err != nil {
		s.logger.ErrorContext(ctx, "password rule flag not saved", "user_id", user.ID, "error", err.Error())
	}
	return user
}
