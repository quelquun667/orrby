// Package history is the core's version history (issue #201): the triggers
// of migration 00027 record every change of a managed space; this package
// starts and stops them, keeps what the history holds within its limits,
// and erases it.
package history

// keeper.go, purge.go and usage.go hold the side that writes: Enable,
// Disable, Erase, the hourly purge and the room the old versions take
// (Keeper). Reading the past and judging the rights is another file's work.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
)

const (
	// DefaultRetention is the retention before the first Enable, and when
	// the settings are gone (owner's decision, 2026-11-19: 30 days).
	DefaultRetention = 30 * 24 * time.Hour
	// MinRetention and MaxRetention bound HistorySettings.Retention.
	MinRetention = 24 * time.Hour
	MaxRetention = 365 * 24 * time.Hour
	// DefaultS3UnquotedMaxBytes is the cap of the spaces without a quota on
	// S3, whose size is unknown (owner's decision, 2026-11-19: 50 GB).
	DefaultS3UnquotedMaxBytes int64 = 50_000_000_000
	// DefaultDiskSharePercent is the cap of the spaces without a quota in
	// local storage: this share of the disk that holds the files.
	DefaultDiskSharePercent = 10
)

// keepBlobChunk is how many old contents one transaction of the purge or of
// Erase forgets; keepLineChunk how many history lines one statement
// deletes. Short transactions keep the write lock short (purge_chunks.go).
// Variables so that tests can make them small.
var (
	keepBlobChunk = 500
	keepLineChunk = 5000
	// keepYield is the pause between two chunks, for a waiting writer.
	keepYield = 50 * time.Millisecond
)

// Options are what a Keeper needs from the core.
type Options struct {
	DB *sql.DB
	// Now is the clock of the purge and of the floors (the triggers date
	// their lines with the database clock).
	Now func() time.Time
	// DeleteBlobs deletes objects queued in pending_blob_deletes, once the
	// transaction that queued them is committed (api: deleteQueuedBlobs,
	// which keeps any object still named). Nil: the hourly cleanup does.
	DeleteBlobs func(ctx context.Context, keys []string)
	// DefaultUnquotedMaxBytes is the cap of the spaces without a quota when
	// the settings leave it at 0: 10% of the disk in local storage, 50 GB
	// on S3 (DefaultUnquotedMax). Nil: DefaultS3UnquotedMaxBytes.
	DefaultUnquotedMaxBytes func(ctx context.Context) int64
	Logger                  *slog.Logger
}

// Keeper starts, stops, purges and erases the version history.
type Keeper struct {
	db         *sql.DB
	q          *store.Queries
	now        func() time.Time
	delete     func(ctx context.Context, keys []string)
	defaultCap func(ctx context.Context) int64
	logger     *slog.Logger
	// mu keeps Enable, Disable, Erase and Purge from crossing: an Enable
	// in the middle of an Erase would be erased with it, and leave the
	// history stopped with no settings.
	mu sync.Mutex
}

// NewKeeper returns the Keeper of the database o.DB.
func NewKeeper(o Options) *Keeper {
	k := &Keeper{db: o.DB, q: store.New(o.DB), now: o.Now, delete: o.DeleteBlobs,
		defaultCap: o.DefaultUnquotedMaxBytes, logger: o.Logger}
	if k.now == nil {
		k.now = time.Now
	}
	if k.logger == nil {
		k.logger = slog.New(slog.DiscardHandler)
	}
	return k
}

// DefaultUnquotedMax is the default cap of the spaces without a quota:
// DefaultDiskSharePercent of diskBytes in local storage (s3 false), or
// DefaultS3UnquotedMaxBytes; always within the bounds of the setting.
func DefaultUnquotedMax(s3 bool, diskBytes uint64) int64 {
	if s3 || diskBytes == 0 {
		return DefaultS3UnquotedMaxBytes
	}
	share := diskBytes / 100 * DefaultDiskSharePercent
	if share > math.MaxInt64 {
		share = math.MaxInt64
	}
	return clampCap(int64(share)) //nolint:gosec // G115: bounded just above
}

func clampCap(n int64) int64 {
	return min(max(n, addon.MinUnquotedMaxBytes), addon.MaxUnquotedMaxBytes)
}

// checkSettings validates s: ErrInvalidRequest outside the bounds.
func checkSettings(s addon.HistorySettings) (retention, unquoted int64, err error) {
	r := s.Retention.Truncate(time.Second)
	if r < MinRetention || r > MaxRetention {
		return 0, 0, fmt.Errorf("%w: retention %s is not between 1 and 365 days", addon.ErrInvalidRequest, s.Retention)
	}
	u := s.UnquotedMaxBytes
	if u != 0 && (u < addon.MinUnquotedMaxBytes || u > addon.MaxUnquotedMaxBytes) {
		return 0, 0, fmt.Errorf("%w: cap %d bytes is not between 1 GB and 1 PB", addon.ErrInvalidRequest, u)
	}
	return int64(r / time.Second), u, nil
}

// keeperTx runs fn in a transaction.
func (k *Keeper) keeperTx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := k.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	if err := fn(k.q.WithTx(tx)); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

// deleteBlobs deletes queued objects after their commit.
func (k *Keeper) deleteBlobs(ctx context.Context, keys []string) {
	if len(keys) > 0 && k.delete != nil {
		k.delete(context.WithoutCancel(ctx), keys)
	}
}

func keeperPause(ctx context.Context) {
	if keepYield <= 0 {
		return
	}
	t := time.NewTimer(keepYield)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// Enable keeps the settings s and starts recording every managed space not
// recording yet: one "baseline" line per node and the floor at now, in one
// transaction. A space already recording is left as it is (only s
// applies). ErrInvalidRequest when s is out of bounds.
func (k *Keeper) Enable(ctx context.Context, s addon.HistorySettings) error {
	retention, unquoted, err := checkSettings(s)
	if err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	now := k.now().Unix()
	return k.keeperTx(ctx, func(q *store.Queries) error {
		if err := q.HistorySetSettings(ctx, store.HistorySetSettingsParams{
			RetentionSeconds: retention, UnquotedMaxBytes: unquoted,
		}); err != nil {
			return fmt.Errorf("keep the history settings: %w", err)
		}
		ids, err := q.HistoryManagedSpaceIDs(ctx)
		if err != nil {
			return fmt.Errorf("list the managed spaces: %w", err)
		}
		for _, id := range ids {
			n, err := q.HistoryStartSpace(ctx, store.HistoryStartSpaceParams{SpaceID: id, FloorAt: now})
			if err != nil {
				return fmt.Errorf("start the history of space %d: %w", id, err)
			}
			if n == 0 {
				continue // already recording
			}
			if _, err := q.HistoryBaseline(ctx, store.HistoryBaselineParams{At: now, SpaceID: id}); err != nil {
				return fmt.Errorf("write the starting state of space %d: %w", id, err)
			}
		}
		return nil
	})
}

// Disable stops recording every space. What is kept stays, and the purge
// keeps ageing it under the last settings.
func (k *Keeper) Disable(ctx context.Context) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.disable(ctx)
}

func (k *Keeper) disable(ctx context.Context) error {
	if err := k.q.HistoryStopRecording(ctx); err != nil {
		return fmt.Errorf("stop the history: %w", err)
	}
	return nil
}

// Erase calls Disable, then forgets every old content (queued for delete
// by chunks, deleted after each commit), every history line, every space
// row and the settings. Run again after an error, it does the rest.
func (k *Keeper) Erase(ctx context.Context) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.disable(ctx); err != nil {
		return err
	}
	for {
		var keys []string
		n := 0
		err := k.keeperTx(ctx, func(q *store.Queries) error {
			rows, err := q.HistoryBlobsReleasedBefore(ctx, store.HistoryBlobsReleasedBeforeParams{
				Before: math.MaxInt64, MaxRows: int64(keepBlobChunk),
			})
			if err != nil {
				return fmt.Errorf("list the old contents: %w", err)
			}
			n = len(rows)
			keys, err = forgetBlobs(ctx, q, rows, k.now().Unix(), false)
			return err
		})
		if err != nil {
			return fmt.Errorf("erase the old contents: %w", err)
		}
		k.deleteBlobs(ctx, keys)
		if n < keepBlobChunk {
			break
		}
		keeperPause(ctx)
	}
	for {
		n, err := k.q.HistoryEraseLines(ctx, int64(keepLineChunk))
		if err != nil {
			return fmt.Errorf("erase the history lines: %w", err)
		}
		if n < int64(keepLineChunk) {
			break
		}
		keeperPause(ctx)
	}
	return k.keeperTx(ctx, func(q *store.Queries) error {
		if err := q.HistoryEraseSpaces(ctx); err != nil {
			return fmt.Errorf("forget the followed spaces: %w", err)
		}
		if err := q.HistoryDeleteSettings(ctx); err != nil {
			return fmt.Errorf("forget the history settings: %w", err)
		}
		return nil
	})
}

// CountAll counts everything Erase would delete (Manifest.EraseImpact).
func (k *Keeper) CountAll(ctx context.Context) (addon.HistoryCounts, error) {
	c, err := k.q.HistoryCountAll(ctx)
	if err != nil {
		return addon.HistoryCounts{}, fmt.Errorf("count the history: %w", err)
	}
	return addon.HistoryCounts{Versions: c.Versions, Bytes: c.Bytes, Lines: c.Lines}, nil
}

// forgetBlobs forgets old contents inside the caller's transaction: each
// row goes, its key is queued in pending_blob_deletes (the object is
// deleted after the commit, by the caller), and with floor set, the floor
// of its space moves past the date it was replaced: the timeline never
// shows a version that is no longer kept. It returns the keys to delete.
func forgetBlobs(ctx context.Context, q *store.Queries, rows []store.HistoryBlob, now int64, floor bool) ([]string, error) {
	keys := make([]string, 0, len(rows))
	for _, b := range rows {
		n, err := q.HistoryDeleteBlob(ctx, b.ObjectKey)
		if err != nil {
			return nil, fmt.Errorf("forget old content %s: %w", b.ObjectKey, err)
		}
		if n == 0 {
			continue // gone meanwhile (its node deleted for good)
		}
		if err := q.InsertPendingBlobDelete(ctx, store.InsertPendingBlobDeleteParams{ObjectKey: b.ObjectKey, Since: now}); err != nil {
			return nil, fmt.Errorf("queue old content %s: %w", b.ObjectKey, err)
		}
		if floor {
			if err := q.HistoryAdvanceFloor(ctx, store.HistoryAdvanceFloorParams{
				FloorAt: b.ReleasedAt + 1, SpaceID: b.SpaceID,
			}); err != nil {
				return nil, fmt.Errorf("move the floor of space %d: %w", b.SpaceID, err)
			}
			if err := q.HistoryRecompactFrom(ctx, store.HistoryRecompactFromParams{
				At: b.ReleasedAt, SpaceID: b.SpaceID,
			}); err != nil {
				return nil, fmt.Errorf("compact space %d again: %w", b.SpaceID, err)
			}
		}
		keys = append(keys, b.ObjectKey)
	}
	return keys, nil
}
