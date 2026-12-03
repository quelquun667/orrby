// Package accounts holds what every way of creating an account shares
// (setup, Administration > Users, the directory sync, a directory sign-in on
// the fly, single sign-on): its personal managed space, so the paths never
// drift apart again.
package accounts

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

// The storage mode setting, and the mode without personal spaces.
const (
	settingStorageMode = "storage_mode"
	storageMounted     = "mounted"
)

// HasPersonalSpaces reports whether accounts get a personal managed space:
// in every storage mode but "mounted" (none saved yet: they do).
func HasPersonalSpaces(ctx context.Context, q *store.Queries) (bool, error) {
	mode, err := q.GetSetting(ctx, settingStorageMode)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return mode != storageMounted, nil
}

// CreatePersonalSpace gives the new account userID its personal managed
// space, named after it, followed by the version history from now on while
// the history records. q is the transaction that created the account.
func CreatePersonalSpace(ctx context.Context, q *store.Queries, userID int64, username string, now time.Time) error {
	sp, err := q.CreateSpace(ctx, store.CreateSpaceParams{
		Name: username, Type: "managed", OwnerID: sql.NullInt64{Int64: userID, Valid: true},
	})
	if err != nil {
		return err
	}
	return q.HistoryFollowNewSpace(ctx, store.HistoryFollowNewSpaceParams{SpaceID: sp.ID, FloorAt: now.Unix()})
}

// AfterCreate is what follows the creation of an account outside setup, in
// the same transaction q: its personal space, unless the storage mode is
// "mounted".
func AfterCreate(ctx context.Context, q *store.Queries, userID int64, username string, now time.Time) error {
	personal, err := HasPersonalSpaces(ctx, q)
	if err != nil || !personal {
		return err
	}
	return CreatePersonalSpace(ctx, q, userID, username, now)
}
