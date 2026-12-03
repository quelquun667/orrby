package api

import (
	"context"
	"database/sql"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

// The API tokens of a person (#276). This file belongs to #276 alone.

// revokeUserTokens revokes every API token of the account, in the
// transaction of the change that calls it: an administrator's reset, the
// disabling of the account (updateUser), and the person's own change of
// password (changeOwnPassword). Always, with no box to tick (owner's
// decision, 2026-11-25). It is the only path that revokes the tokens of an
// account (TestRevokeUserTokensOnePath), dated by the server's clock.
func revokeUserTokens(ctx context.Context, q *store.Queries, userID int64, now time.Time) error {
	_, err := q.RevokeAPITokensOfUser(ctx, store.RevokeAPITokensOfUserParams{
		RevokedAt: sql.NullInt64{Int64: now.Unix(), Valid: true}, UserID: userID,
	})
	return err
}
