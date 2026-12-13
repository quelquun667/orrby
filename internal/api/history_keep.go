package api

// The version history's Keeper (internal/history), held by the server: the
// core's hourly purge runs it, and the history addon reaches it through
// Host.History (internal/addonhost).

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/history"
	"github.com/quelquun667/orrby/internal/storage"
)

func (s *Server) newHistoryKeeper() *history.Keeper {
	return history.NewKeeper(history.Options{
		DB:                      s.db,
		Now:                     func() time.Time { return s.now() },
		DeleteBlobs:             s.deleteQueuedBlobs,
		DefaultUnquotedMaxBytes: s.historyDefaultCap,
		Logger:                  s.logger,
	})
}

// History returns the Keeper of the version history: Enable, Disable,
// Erase, CountAll, Room, Purge.
func (s *Server) History() *history.Keeper { return s.history }

// PurgeHistory is the core's hourly purge of the version history; it does
// nothing when no history is left.
func (s *Server) PurgeHistory(ctx context.Context) {
	if err := s.history.Purge(ctx); err != nil && ctx.Err() == nil {
		s.logger.Error("purge the version history", "error", err.Error())
	}
}

// historyDefaultCap is the default cap of the old versions of the spaces
// without a quota: 10% of the disk that holds the files in local storage,
// 50 GB on S3 or when the disk cannot be measured.
// It reads the Holder at each purge, so it follows a storage move.
func (s *Server) historyDefaultCap(ctx context.Context) int64 {
	_, st := s.blobs.Current()
	return s.historyCapFor(ctx, st.Kind)
}

// historyCapFor is the default cap of the old versions a storage of kind
// (storage.KindLocal or storage.KindS3) gives: 10% of the disk that holds
// the data for the local disk (the only place a local storage lives), 50 GB
// on S3 or when the disk cannot be measured. The purge reads it for the
// current storage (historyDefaultCap), and the confirmation of a storage
// move for its target (1.10.0). Any kind but S3 is the disk's, as before.
func (s *Server) historyCapFor(ctx context.Context, kind string) int64 {
	if kind == storage.KindS3 {
		return history.DefaultUnquotedMax(true, 0)
	}
	total, _, err := s.statDisk(ctx)
	if err != nil {
		s.logger.Warn("version history: measure the disk for the default cap; 50 GB instead", "error", err.Error())
		return history.DefaultUnquotedMax(true, 0)
	}
	return history.DefaultUnquotedMax(false, total)
}

// forgetOwnedHistory forgets, inside the transaction that deletes the
// account, the followed spaces of the account: from the commit on, nothing
// records them (the triggers need the row), and a refused or failed
// delete leaves the history as it was. It returns their ids: the lines go
// after the commit, by chunks (dropOwnedHistoryLines). The chunks of
// shrinkOwnedSpaces ran while the spaces still recorded and left "gone"
// lines; those go with the rest.
func forgetOwnedHistory(ctx context.Context, q *store.Queries, userID int64) ([]int64, error) {
	ids, err := q.HistoryOwnedSpaceIDs(ctx, sql.NullInt64{Int64: userID, Valid: true})
	if err != nil {
		return nil, fmt.Errorf("list the followed spaces of user %d: %w", userID, err)
	}
	for _, id := range ids {
		if err := q.HistoryDeleteSpace(ctx, id); err != nil {
			return nil, fmt.Errorf("forget the history of space %d: %w", id, err)
		}
	}
	return ids, nil
}

// dropOwnedHistoryLines deletes, after the commit that deleted an account,
// the history lines of its spaces by short statements: nothing of a
// deleted account survives. A failure or a stop leaves lines of a space
// with no row, which the hourly purge deletes (purgeLost).
func (s *Server) dropOwnedHistoryLines(ctx context.Context, spaceIDs []int64) {
	for _, id := range spaceIDs {
		if err := history.DeleteSpaceLines(ctx, s.q, id); err != nil {
			s.logger.Warn("delete the history lines of a deleted account; the hourly purge does the rest",
				"space", id, "error", err.Error())
			return
		}
	}
}

// HistoryStorage is the storage of the managed files, for the history's
// Reader: it serves the content of old versions (ServeVersion).
func (s *Server) HistoryStorage() storage.Storage { return s.storage }

// HistoryDeleteBlobs is deleteQueuedBlobs for the history's Reader: the
// thumbnails a restore drops are deleted right after its commit, not by the
// hourly cleanup.
func (s *Server) HistoryDeleteBlobs(ctx context.Context, keys []string) {
	s.deleteQueuedBlobs(ctx, keys)
}

// HistoryLinkedByMe sets LinkedByMe on a node a restore answers, as the
// file listing does (markLinked): only the core may ask the linking addons.
// The node is one the viewer reaches (the Reader gives no other).
func (s *Server) HistoryLinkedByMe(ctx context.Context, viewer addon.UserID, v *addon.NodeView) error {
	j := nodeJSON{ID: v.ID}
	if err := s.markLinked(ctx, int64(viewer), []*nodeJSON{&j}); err != nil {
		return err
	}
	v.LinkedByMe = j.LinkedByMe
	return nil
}
