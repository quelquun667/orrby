package history

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
)

// keptSettings are the settings the purge applies.
type keptSettings struct {
	retention int64 // seconds
	unquoted  int64 // the cap in force, the default resolved
}

// Settings returns the settings the last Enable kept, and kept false with
// the defaults (30 days, UnquotedMaxBytes 0) when there are none: the
// history never enabled, or erased. UnquotedMaxBytes 0 is the default cap
// (Room tells the one in force).
func (k *Keeper) Settings(ctx context.Context) (s addon.HistorySettings, kept bool, err error) {
	s.Retention = DefaultRetention
	row, err := k.q.HistorySettings(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return s, false, nil
	case err != nil:
		return s, false, fmt.Errorf("read the history settings: %w", err)
	}
	return addon.HistorySettings{
		Retention: time.Duration(row.RetentionSeconds) * time.Second, UnquotedMaxBytes: row.UnquotedMaxBytes,
	}, true, nil
}

// settings reads the settings Enable kept, the defaults when there are none
// (Erase stopped half way, or a history never enabled).
func (k *Keeper) settings(ctx context.Context) (keptSettings, error) {
	s := keptSettings{retention: int64(DefaultRetention / time.Second)}
	row, err := k.q.HistorySettings(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return s, fmt.Errorf("read the history settings: %w", err)
	default:
		s.retention, s.unquoted = row.RetentionSeconds, row.UnquotedMaxBytes
	}
	if s.unquoted == 0 {
		s.unquoted = DefaultS3UnquotedMaxBytes
		if k.defaultCap != nil {
			s.unquoted = clampCap(k.defaultCap(ctx))
		}
	}
	return s, nil
}

// Purge is the core's hourly task: it does nothing when no history is left;
// otherwise it forgets what outlived its space, then what is past the
// retention, then the oldest old contents of each space with a quota past
// QuotaSharePercent of it, then those of the spaces without a quota past
// their common cap (from the space that holds the most first), and last
// compacts the lines before each floor. Each step runs in short
// transactions, and each object is deleted after the commit that forgot
// it. A quota or a cap lowered applies here. It runs with the history
// addon added, removed with its data kept, or in error.
func (k *Keeper) Purge(ctx context.Context) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	has, err := k.q.HistoryHasData(ctx)
	if err != nil {
		return fmt.Errorf("look for history data: %w", err)
	}
	if has == 0 {
		return nil
	}
	s, err := k.settings(ctx)
	if err != nil {
		return err
	}
	cutoff := k.now().Unix() - s.retention
	for _, step := range []func(context.Context) error{
		k.purgeLost,
		func(ctx context.Context) error { return k.purgeAge(ctx, cutoff) },
		k.purgeQuotaCaps,
		func(ctx context.Context) error { return k.purgeUnquotedCap(ctx, s.unquoted) },
		k.compact,
	} {
		if err := step(ctx); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

// purgeLost forgets the history of the spaces that are gone (normally done
// with the deletion of the account; this catches what a failure left).
func (k *Keeper) purgeLost(ctx context.Context) error {
	ids, err := k.q.HistoryLostSpaceIDs(ctx)
	if err != nil {
		return fmt.Errorf("list the lost spaces of the history: %w", err)
	}
	for _, id := range ids {
		for {
			var keys []string
			n := 0
			err := k.keeperTx(ctx, func(q *store.Queries) error {
				ks, err := q.HistorySpaceBlobKeys(ctx, store.HistorySpaceBlobKeysParams{SpaceID: id, MaxRows: int64(keepBlobChunk)})
				if err != nil {
					return err
				}
				n = len(ks)
				rows := make([]store.HistoryBlob, len(ks))
				for i, key := range ks {
					rows[i] = store.HistoryBlob{ObjectKey: key, SpaceID: id}
				}
				keys, err = forgetBlobs(ctx, q, rows, k.now().Unix(), false)
				return err
			})
			if err != nil {
				return fmt.Errorf("forget the old contents of lost space %d: %w", id, err)
			}
			k.deleteBlobs(ctx, keys)
			if n < keepBlobChunk {
				break
			}
			keeperPause(ctx)
		}
		if err := k.deleteSpaceLines(ctx, id); err != nil {
			return err
		}
		if err := k.q.HistoryDeleteSpace(ctx, id); err != nil {
			return fmt.Errorf("forget lost space %d: %w", id, err)
		}
	}
	return nil
}

// deleteSpaceLines deletes every line of a space, by chunks.
func (k *Keeper) deleteSpaceLines(ctx context.Context, spaceID int64) error {
	return DeleteSpaceLines(ctx, k.q, spaceID)
}

// DeleteSpaceLines deletes every history line of a space, by chunks of
// short statements, pausing between them: never inside a transaction. The
// deletion of an account calls it after the commit that forgot its spaces
// (nothing of it survives).
func DeleteSpaceLines(ctx context.Context, q *store.Queries, spaceID int64) error {
	for {
		n, err := q.HistoryDeleteSpaceLines(ctx, store.HistoryDeleteSpaceLinesParams{SpaceID: spaceID, MaxRows: int64(keepLineChunk)})
		if err != nil {
			return fmt.Errorf("delete the history lines of space %d: %w", spaceID, err)
		}
		if n < int64(keepLineChunk) {
			return nil
		}
		keeperPause(ctx)
	}
}

// purgeAge forgets the old contents replaced before cutoff, then moves the
// floor of every space to cutoff.
func (k *Keeper) purgeAge(ctx context.Context, cutoff int64) error {
	for {
		var keys []string
		n := 0
		err := k.keeperTx(ctx, func(q *store.Queries) error {
			rows, err := q.HistoryBlobsReleasedBefore(ctx, store.HistoryBlobsReleasedBeforeParams{
				Before: cutoff, MaxRows: int64(keepBlobChunk),
			})
			if err != nil {
				return err
			}
			n = len(rows)
			keys, err = forgetBlobs(ctx, q, rows, k.now().Unix(), true)
			return err
		})
		if err != nil {
			return fmt.Errorf("purge the old contents past the retention: %w", err)
		}
		k.deleteBlobs(ctx, keys)
		if n < keepBlobChunk {
			break
		}
		keeperPause(ctx)
	}
	spaces, err := k.q.HistorySpaces(ctx)
	if err != nil {
		return fmt.Errorf("list the spaces of the history: %w", err)
	}
	for _, sp := range spaces {
		if err := k.q.HistoryAdvanceFloor(ctx, store.HistoryAdvanceFloorParams{FloorAt: cutoff, SpaceID: sp.SpaceID}); err != nil {
			return fmt.Errorf("move the floor of space %d: %w", sp.SpaceID, err)
		}
	}
	return nil
}

// quotaCap is the cap of the old contents of a space with a quota.
func quotaCap(quota int64) int64 {
	// Split so that neither a small quota rounds to 0 nor a huge one
	// overflows.
	return quota/100*addon.QuotaSharePercent + quota%100*addon.QuotaSharePercent/100
}

// purgeQuotaCaps forgets, in each space with a quota, its oldest old
// contents while they take more than quotaCap. The room is read once, out
// of any transaction (an aggregate of every old content: about a second on
// a million), then counted down chunk by chunk: each write transaction
// only reads its chunk. A version added meanwhile waits for the next purge.
func (k *Keeper) purgeQuotaCaps(ctx context.Context) error {
	usage, err := k.q.HistoryUsage(ctx)
	if err != nil {
		return fmt.Errorf("read the room of the history: %w", err)
	}
	if usage, err = effectiveQuotas(ctx, k.q, usage); err != nil {
		return err
	}
	for _, u := range usage {
		if !u.QuotaBytes.Valid {
			continue
		}
		bytes, limit := u.Bytes, quotaCap(u.QuotaBytes.Int64)
		for bytes > limit {
			var keys []string
			left, last := bytes, false
			err := k.keeperTx(ctx, func(q *store.Queries) error {
				rows, err := q.HistoryBlobsOldestInSpace(ctx, store.HistoryBlobsOldestInSpaceParams{
					SpaceID: u.SpaceID, MaxRows: int64(keepBlobChunk),
				})
				if err != nil {
					return err
				}
				left, last = bytes, len(rows) < keepBlobChunk
				take := 0
				for take < len(rows) && left > limit {
					left -= rows[take].Size
					take++
				}
				keys, err = forgetBlobs(ctx, q, rows[:take], k.now().Unix(), true)
				return err
			})
			if err != nil {
				return fmt.Errorf("purge space %d to its cap: %w", u.SpaceID, err)
			}
			k.deleteBlobs(ctx, keys)
			bytes = left
			if last {
				break
			}
			if bytes > limit {
				keeperPause(ctx)
			}
		}
	}
	return nil
}

// purgeUnquotedCap forgets old contents of the spaces without a quota while
// they take more than limit together: each time from the space that holds
// the most (in bytes, then the lowest id), its oldest first. As in
// purgeQuotaCaps, the room is read once and counted down.
func (k *Keeper) purgeUnquotedCap(ctx context.Context, limit int64) error {
	spaces, err := k.q.HistoryUnquotedSpacesBySize(ctx)
	if err != nil {
		return fmt.Errorf("read the room of the spaces without a quota: %w", err)
	}
	var total int64
	for _, sp := range spaces {
		total += sp.Bytes
	}
	for total > limit {
		var keys []string
		var picked []store.HistoryBlob
		next := slices.Clone(spaces)
		left := total
		err := k.keeperTx(ctx, func(q *store.Queries) error {
			copy(next, spaces)
			left, picked = total, picked[:0]
			queues := map[int64][]store.HistoryBlob{}
			for left > limit && len(picked) < keepBlobChunk {
				i := largestSpace(next)
				if i < 0 {
					break
				}
				id := next[i].SpaceID
				if _, ok := queues[id]; !ok {
					rows, err := q.HistoryBlobsOldestInSpace(ctx, store.HistoryBlobsOldestInSpaceParams{
						SpaceID: id, MaxRows: int64(keepBlobChunk),
					})
					if err != nil {
						return err
					}
					queues[id] = rows
				}
				if len(queues[id]) == 0 {
					// Counted but gone meanwhile (a deletion for good): the
					// space no longer counts.
					left -= next[i].Bytes
					next[i].Bytes = 0
					continue
				}
				b := queues[id][0]
				queues[id] = queues[id][1:]
				picked = append(picked, b)
				next[i].Bytes -= b.Size
				left -= b.Size
			}
			var err error
			keys, err = forgetBlobs(ctx, q, picked, k.now().Unix(), true)
			return err
		})
		if err != nil {
			return fmt.Errorf("purge the spaces without a quota to their cap: %w", err)
		}
		k.deleteBlobs(ctx, keys)
		if len(picked) == 0 {
			break
		}
		spaces, total = next, left
		if total > limit {
			keeperPause(ctx)
		}
	}
	return nil
}

// largestSpace returns the index of the space that holds the most, the
// lowest id on a tie; -1 when none holds anything.
func largestSpace(spaces []store.HistoryUnquotedSpacesBySizeRow) int {
	best := -1
	var bestBytes, bestID int64
	for i, sp := range spaces {
		if sp.Bytes <= 0 {
			continue
		}
		if best < 0 || sp.Bytes > bestBytes || (sp.Bytes == bestBytes && sp.SpaceID < bestID) {
			best, bestBytes, bestID = i, sp.Bytes, sp.SpaceID
		}
	}
	return best
}

// compact deletes, in each space, the lines nothing after its floor needs,
// from its compacted_at (the floor of the last compaction that finished;
// 0 for a space started again) to its floor, then moves compacted_at to
// the floor. A purge stopped before (an error, Orrby stopped) leaves
// compacted_at where it was: the next one does that period too.
func (k *Keeper) compact(ctx context.Context) error {
	spaces, err := k.q.HistorySpaces(ctx)
	if err != nil {
		return fmt.Errorf("list the spaces of the history: %w", err)
	}
	for _, sp := range spaces {
		if sp.CompactedAt >= sp.FloorAt {
			continue
		}
		for {
			n, err := k.q.HistoryCompact(ctx, store.HistoryCompactParams{
				SpaceID: sp.SpaceID, FromAt: sp.CompactedAt, FloorAt: sp.FloorAt, MaxRows: int64(keepLineChunk),
			})
			if err != nil {
				return fmt.Errorf("compact the history of space %d: %w", sp.SpaceID, err)
			}
			if n < int64(keepLineChunk) {
				break
			}
			keeperPause(ctx)
		}
		if err := k.q.HistorySetCompacted(ctx, store.HistorySetCompactedParams{
			CompactedAt: sp.FloorAt, SpaceID: sp.SpaceID, FromAt: sp.CompactedAt,
		}); err != nil {
			return fmt.Errorf("compact the history of space %d: %w", sp.SpaceID, err)
		}
	}
	return nil
}
