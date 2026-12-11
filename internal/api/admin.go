package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/directory"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/sharing"
)

var (
	errUserNotFound = &apiError{status: http.StatusNotFound, code: "not_found", message: "No such user."}
	errSelfAction   = &apiError{status: http.StatusConflict, code: "self_action",
		message: "You cannot disable, demote or delete your own account."}
	errLastAdmin = &apiError{status: http.StatusConflict, code: "last_admin",
		message: "The last enabled administrator cannot be disabled, demoted or deleted."}
)

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.q.ListUsers(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	usage, err := s.q.ListUsedBytes(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	used := make(map[int64]int64, len(usage))
	for _, u := range usage {
		used[u.UserID] = u.UsedBytes
	}
	twoFactor, err := s.q.ListTwoFactorUserIDs(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	on := make(map[int64]bool, len(twoFactor))
	for _, id := range twoFactor {
		on[id] = true
	}
	out := make([]userJSON, 0, len(users))
	for _, u := range users {
		j := toUserJSON(u, used[u.ID])
		j.TwoFactor = on[u.ID]
		perm, err := linkPermissionOf(r.Context(), s.q, u)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		j.LinkPermission = &perm
		if err := fillUserTeams(r.Context(), s.q, u, &j, true); err != nil {
			s.internalError(w, r, err)
			return
		}
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, map[string][]userJSON{"users": out})
}

type createUserRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	IsAdmin  *bool  `json:"isAdmin"`
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var req createUserRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	fields := map[string]string{}
	if code := auth.ValidateUsername(req.Username); code != "" {
		fields["username"] = code
	}
	if code, err := checkUserPassword(r.Context(), s.q, req.Password, req.Username); err != nil {
		s.internalError(w, r, err)
		return
	} else if code != "" {
		fields["password"] = code
	}
	if req.IsAdmin == nil {
		fields["isAdmin"] = auth.FieldRequired
	}
	if len(fields) > 0 {
		writeValidation(w, "Some fields are invalid.", fields)
		return
	}

	hash, err := auth.HashPassword(r.Context(), req.Password, s.params)
	if err != nil {
		s.hashFailed(w, r, err)
		return
	}
	var user store.User
	err = s.withTx(r.Context(), func(q *store.Queries) error {
		// Usernames are unique ignoring case (COLLATE NOCASE).
		if _, err := q.GetUserByUsername(r.Context(), req.Username); err == nil {
			return &apiError{message: "This username is taken.", fields: map[string]string{"username": auth.FieldTaken}}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		personal, err := hasPersonalSpaces(r.Context(), q)
		if err != nil {
			return err
		}
		user, err = createLocalUser(r.Context(), q, req.Username, hash, *req.IsAdmin, personal)
		if err != nil {
			return err
		}
		return s.audit(r.Context(), q, r, audit.Event{Action: audit.UserCreate, Target: userTarget(user), Details: map[string]any{"level": roleOf(user.IsAdmin)}}) // #277
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	resp, err := s.adminUserResponse(r.Context(), user)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

type updateUserRequest struct {
	Disabled *bool   `json:"disabled"`
	IsAdmin  *bool   `json:"isAdmin"`
	Password *string `json:"password"`
	// TwoFactor false removes the account's two-step sign-in (it lost its
	// phone and its recovery codes); true is refused: only the person turns
	// it on. An admin turns their own off from their account page.
	TwoFactor *bool `json:"twoFactor"`
	// LinkPermission is the person's own setting of "Create links"
	// (sharelinks.go): default, allowed or forbidden.
	LinkPermission *string `json:"linkPermission"`
	// v0.6: each field below is read by the hook of its issue, in its own
	// file, so that the issues never edit the same lines (issue #271).
	// GroupIDs: applyUserGroups, admin_user_groups.go (#272).
	GroupIDs json.RawMessage `json:"groupIds"`
	// Quota: applyUserQuota, admin_user_quota.go (#274).
	Quota json.RawMessage `json:"quota"`
}

// fieldSent says whether a field of a request was sent with a value (JSON
// null counts as not sent).
func fieldSent(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

// fillUserTeams adds the fields of v0.6 to a user's JSON, one hook per issue
// (admin_user_*.go): admin is true for the pages of Administration, false
// for the person's own view (GET /auth/me, sign-in, setup).
func fillUserTeams(ctx context.Context, q *store.Queries, u store.User, j *userJSON, admin bool) error {
	if err := fillUserGroups(ctx, q, u, j, admin); err != nil {
		return err
	}
	if err := fillUserQuota(ctx, q, u, j, admin); err != nil {
		return err
	}
	return fillUserPassword(ctx, q, u, j, admin)
}

// adminUserResponse is userResponse with the fields of the administration.
func (s *Server) adminUserResponse(ctx context.Context, u store.User) (map[string]userJSON, error) {
	resp, err := s.userResponse(ctx, u)
	if err != nil {
		return nil, err
	}
	j := resp["user"]
	if err := fillUserTeams(ctx, s.q, u, &j, true); err != nil {
		return nil, err
	}
	resp["user"] = j
	return resp, nil
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	id, ok := userID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "No such user.")
		return
	}
	var req updateUserRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Password != nil && !adminMayResetPassword(currentSession(r).user.ID, id) {
		writeError(w, http.StatusForbidden, "forbidden",
			"Change your own password from Account, with your current password.")
		return
	}
	var hash string
	if req.Password != nil {
		// The password is checked against the account's name before the
		// slow hash. This request never renames, and no route renames a
		// local account (the directory renames only its own accounts, which
		// have no password here: refused in the transaction).
		target, err := s.q.GetUserByID(r.Context(), id)
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "not_found", "No such user.")
			return
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		code, err := checkUserPassword(r.Context(), s.q, *req.Password, target.Username)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if code != "" {
			writeValidation(w, "Some fields are invalid.", map[string]string{"password": code})
			return
		}
		if hash, err = auth.HashPassword(r.Context(), *req.Password, s.params); err != nil {
			s.hashFailed(w, r, err)
			return
		}
	}

	if req.TwoFactor != nil && *req.TwoFactor {
		writeValidation(w, "Some fields are invalid.", map[string]string{"twoFactor": auth.FieldInvalid})
		return
	}
	var linkSetting sharing.Setting
	if req.LinkPermission != nil {
		var ok bool
		if linkSetting, ok = sharing.ParseSetting(*req.LinkPermission); !ok {
			writeValidation(w, "Some fields are invalid.", map[string]string{"linkPermission": auth.FieldInvalid})
			return
		}
	}

	actor := currentSession(r).user
	var updated store.User
	// removed says whether the account had two-step sign-in to remove.
	removed := false
	// disabledNow: this change disables the account (dropUser after).
	disabledNow := false
	err := s.withSQLTx(r.Context(), func(tx *sql.Tx, q *store.Queries) error {
		ctx := r.Context()
		target, err := q.GetUserByID(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return errUserNotFound
		}
		if err != nil {
			return err
		}
		before, err := readUserAudit(ctx, q, target) // #277
		if err != nil {
			return err
		}
		if req.Password != nil && target.Source != "local" {
			return &apiError{message: "Directory accounts have no password here.",
				fields: map[string]string{"password": auth.FieldInvalid}}
		}
		// An administrator who disables an account the directory disabled
		// takes it over: the directory never enables it again (F4).
		disabling := req.Disabled != nil && *req.Disabled && directory.AdminTakesOver(directory.AccountOf(target))
		disabledNow = disabling
		demoting := req.IsAdmin != nil && !*req.IsAdmin && target.IsAdmin
		if disabling || demoting {
			if err := s.guardUserChange(ctx, q, actor, target, nil); err != nil {
				return err
			}
		}

		if req.TwoFactor != nil {
			if target.ID == actor.ID {
				return &apiError{status: http.StatusConflict, code: "self_two_factor",
					message: "Turn off your own two-step sign-in from your account page."}
			}
			// Its sessions all end: whoever holds one may be who took the phone.
			switch err := removeTwoFactorTx(ctx, s, tx, q, id, nil); {
			case err == nil:
				removed = true
			case !errors.Is(err, errTwoFactorOff):
				return err
			}
		}
		// #303: one path to disable an account, shared with the directory's
		// sync (directory.DisableAccount: sessions, tokens; the links follow
		// their creator's state).
		switch {
		case disabling:
			if err := directory.DisableAccount(ctx, s.gate, tx, id, directory.ByAdmin, s.now()); err != nil {
				return err
			}
		case req.Disabled != nil && !*req.Disabled && target.Disabled:
			if err := directory.EnableAccount(ctx, q, id); err != nil {
				return err
			}
		}
		// Saved at once; the user's links follow at their next request.
		if req.LinkPermission != nil {
			if err := setLinkPermission(ctx, q, id, linkSetting); err != nil {
				return err
			}
		}
		// A demoted administrator's requests in flight that the role let
		// in end, with 403; the others and the sessions stay (#329, #352).
		if demoting {
			if err := s.gate.AccountChanged(ctx, tx, inflight.Scope{UserID: id, AdminOnly: true}); err != nil {
				return err
			}
		}
		if req.IsAdmin != nil {
			if _, err := q.SetUserAdmin(ctx, store.SetUserAdminParams{IsAdmin: *req.IsAdmin, ID: id}); err != nil {
				return err
			}
		}
		if req.Password != nil {
			if _, err := q.SetUserPasswordHash(ctx, store.SetUserPasswordHashParams{
				PasswordHash: sql.NullString{String: hash, Valid: true}, ID: id,
			}); err != nil {
				return err
			}
			if err := applyUserPassword(ctx, q, target, s.now()); err != nil {
				return err
			}
		}
		// v0.6: one hook per issue, each in its own file (admin_user_*.go).
		if err := applyUserGroups(ctx, q, target, req.GroupIDs); err != nil {
			return err
		}
		if err := applyUserQuota(ctx, q, target, req.Quota); err != nil {
			return err
		}
		// A reset password or a disabled account revokes every API token of
		// the account (owner's decision, 2026-11-25).
		if disabling || req.Password != nil {
			if err := revokeUserTokens(ctx, q, id, s.now()); err != nil {
				return err
			}
		}
		// A new password forgets the user's known places (issue #86). It is
		// never the admin's own (adminMayResetPassword): that one goes
		// through POST /account/password.
		if req.Password != nil {
			if _, err := q.DeleteUserKnownLogins(ctx, store.DeleteUserKnownLoginsParams{UserID: id}); err != nil {
				return err
			}
		}
		// A disabled account or a reset password ends every session.
		if disabling || req.Password != nil {
			if err := s.gate.EndSessions(ctx, tx, inflight.Scope{UserID: id, Tokens: true}); err != nil {
				return err
			}
		}
		if err := s.auditUserAfter(ctx, q, r, before, removed); err != nil { // #277
			return err
		}
		updated, err = q.GetUserByID(ctx, id)
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	// The sign-ins waiting for a code proved the old password: a new one
	// drops them, as does a removed two-step sign-in.
	// A disabled account's too, so they do not come back with it (#329).
	if req.Password != nil || req.TwoFactor != nil || disabledNow {
		s.challenges.dropUser(id)
	}
	// New groups change the team spaces the person reaches (#272).
	if req.GroupIDs != nil {
		s.homeMemo.forget(id)
	}
	if removed {
		s.logger.WarnContext(r.Context(), "two-step sign-in removed", "user_id", id, "by_user_id", actor.ID)
	}
	resp, err := s.adminUserResponse(r.Context(), updated)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// deleteUser deletes a user with their personal space, if any, and its nodes (their
// sessions and access entries go with them), then their unfinished uploads.
func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) {
	id, ok := userID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "No such user.")
		return
	}
	actor := currentSession(r).user
	// The blobs of the personal space are queued with the rows, then go once
	// the transaction is committed.
	//
	// A big personal space goes first, in short transactions (shrinkSpace):
	// one over 100,000 nodes would hold the write lock past busy_timeout and
	// make every other writer fail. A refusal is judged before that, so that
	// a refused delete deletes nothing; the transaction below judges again.
	//
	// From the first transaction to the end, the deletion is under way
	// (s.deletions, #329): nothing that would change the second judgement
	// runs meanwhile, and its line in the log (user.delete_started) is
	// written before the space is emptied, so an emptied space always
	// leaves a trace, even when the deletion fails or is refused after.
	var running *userDeletion
	defer func() {
		if running != nil {
			s.deletions.end(running)
		}
	}()
	err := s.withTx(r.Context(), func(q *store.Queries) error {
		target, err := q.GetUserByID(r.Context(), id)
		if errors.Is(err, sql.ErrNoRows) {
			return errUserNotFound
		}
		if err != nil {
			return err
		}
		if err := s.guardUserChange(r.Context(), q, actor, target, nil); err != nil {
			return err
		}
		if err := s.audit(r.Context(), q, r, audit.Event{Action: audit.UserDeleteStarted, Target: userTarget(target)}); err != nil {
			return err
		}
		if running == nil {
			running = s.deletions.begin(actor.ID, id)
		}
		return nil
	})
	if err != nil && running != nil {
		// The transaction did not commit: nothing is under way.
		s.deletions.end(running)
		running = nil
	}
	if err == nil && s.testHookDeleteBetween != nil {
		s.testHookDeleteBetween()
	}
	var keys []string
	if err == nil {
		keys, err = s.shrinkOwnedSpaces(context.WithoutCancel(r.Context()), id)
		if err != nil {
			// The chunks that committed took their files with them.
			s.deleteQueuedBlobs(context.WithoutCancel(r.Context()), keys)
		}
	}
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	var historySpaces []int64
	err = s.withSQLTx(r.Context(), func(tx *sql.Tx, q *store.Queries) error {
		ctx := r.Context()
		target, err := q.GetUserByID(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return errUserNotFound
		}
		if err != nil {
			return err
		}
		// The administrator who deletes is read again, as requireAdmin
		// reads them at each request: demoted, disabled or deleted since
		// the first transaction, they delete nothing more.
		cur, err := q.GetUserByID(ctx, actor.ID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (!cur.IsAdmin || cur.Disabled) {
			return errActorWithdrawn
		}
		if err != nil {
			return err
		}
		if err := s.guardUserChange(ctx, q, cur, target, running); err != nil {
			return err
		}
		owner := sql.NullInt64{Int64: id, Valid: true}
		left, err := q.OwnedSpaceBlobKeys(ctx, owner)
		if err != nil {
			return err
		}
		// Their thumbnails too: the cascade queues them (a trigger), and
		// they go now with the files rather than at the next cleanup.
		thumbs, err := q.OwnedSpaceThumbKeys(ctx, owner)
		if err != nil {
			return err
		}
		left = append(left, thumbs...)
		// Queued with the rows that point to them: a crash or S3 down after
		// the commit leaves them to the cleanup, never orphaned.
		if err := queueBlobDeletes(ctx, q, left, s.now()); err != nil {
			return err
		}
		keys = append(keys, left...)
		// Nothing of its version history survives (the old versions are in
		// left; the followed spaces go here, their lines after the commit).
		if historySpaces, err = forgetOwnedHistory(ctx, q, id); err != nil {
			return err
		}
		if _, err := q.DeleteOwnedSpaces(ctx, owner); err != nil {
			return err
		}
		// The links the account made go with it, in the same transaction:
		// the objects they name (its notes) are deleted by the cascade on
		// users, and a link left behind would name an object that no longer
		// exists, with no author left to tell whose it was.
		if _, err := q.DeleteLinksMadeBy(ctx, owner); err != nil {
			return err
		}
		// Its secrets (the TOTP one) go in the same transaction, even from a
		// locked vault, which can delete without the key.
		if s.secrets != nil {
			if _, err := s.secrets.DeletePrefixTx(ctx, tx, userVaultPrefix(id)); err != nil {
				return err
			}
		}
		// The addresses of its share and drop links go too: the rows stay
		// (they answer as broken links), with no token left in the vault.
		if _, err := q.DeleteLinkSecretsMadeBy(ctx, id); err != nil {
			return err
		}
		if err := s.audit(ctx, q, r, audit.Event{Action: audit.UserDelete, Target: userTarget(target)}); err != nil { // #277
			return err
		}
		// Its sessions and the requests in flight in its name end first
		// (#329); the cascade would delete the sessions only.
		if err := s.gate.EndSessions(ctx, tx, inflight.Scope{UserID: id, Tokens: true}); err != nil {
			return err
		}
		_, err = q.DeleteUser(ctx, id)
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	// Its answers of GET /home go (issue #75).
	s.homeMemo.forget(id)
	ctx := context.WithoutCancel(r.Context())
	// Ids are never given out again (issue #75), so a token left behind
	// could not sign anyone in; it goes all the same.
	s.challenges.dropUser(id)
	s.dropUserUploads(ctx, id)
	s.deleteQueuedBlobs(ctx, keys)
	s.dropOwnedHistoryLines(ctx, historySpaces)
	// Its tasks went with it: the passphrases of its imports too.
	s.forgetEndedImports(ctx)
	w.WriteHeader(http.StatusNoContent)
}

func userID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id, err == nil && id > 0
}
