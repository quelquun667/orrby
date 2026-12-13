package history

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/quelquun667/orrby/internal/db/store"
)

// PrunedAtCap is the bytes of old versions the purge would delete under
// the common cap capBytes of the spaces without a quota, for the
// confirmation of a storage move whose default cap changes (1.10.0): 10% of
// the disk in local storage, 50 GB on S3 (DefaultUnquotedMax).
//
// The cap is common to all the spaces without a quota together, not one per
// space (purgeUnquotedCap); a space with a quota has its own cap, a share of
// its quota, which no storage changes. capBytes is a default: when the
// settings hold a cap of their own, the purge keeps it whatever the
// storage, and it is the one counted here.
//
// It plays purgeUnquotedCap without writing: each time the oldest old
// content of the space that holds the most, until the total is within the
// cap, whole versions (so up to one version past the cap). It reads the
// database as it is, outside the purge's lock: the other steps of the
// purge (retention, quotas) are not counted. 0 when no history is left.
func (k *Keeper) PrunedAtCap(ctx context.Context, capBytes int64) (int64, error) {
	has, err := k.q.HistoryHasData(ctx)
	if err != nil {
		return 0, fmt.Errorf("look for history data: %w", err)
	}
	if has == 0 {
		return 0, nil
	}
	limit := clampCap(capBytes)
	row, err := k.q.HistorySettings(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return 0, fmt.Errorf("read the history settings: %w", err)
	case row.UnquotedMaxBytes != 0:
		limit = row.UnquotedMaxBytes
	}
	spaces, err := k.q.HistoryUnquotedSpacesBySize(ctx)
	if err != nil {
		return 0, fmt.Errorf("read the room of the spaces without a quota: %w", err)
	}
	var total int64
	for _, sp := range spaces {
		total += sp.Bytes
	}
	// queue is a space's oldest old contents read so far; all when the
	// read returned fewer than asked (the space has no more).
	type queue struct {
		rows []store.HistoryBlob
		next int
		all  bool
	}
	queues := map[int64]*queue{}
	var pruned int64
	for left := total; left > limit; {
		i := largestSpace(spaces)
		if i < 0 {
			break
		}
		id := spaces[i].SpaceID
		q := queues[id]
		if q == nil || (q.next == len(q.rows) && !q.all) {
			n, next := keepBlobChunk, 0
			if q != nil {
				n, next = 2*len(q.rows), q.next
			}
			rows, err := k.q.HistoryBlobsOldestInSpace(ctx, store.HistoryBlobsOldestInSpaceParams{
				SpaceID: id, MaxRows: int64(n),
			})
			if err != nil {
				return 0, fmt.Errorf("read the old contents of space %d: %w", id, err)
			}
			q = &queue{rows: rows, next: min(next, len(rows)), all: len(rows) < n}
			queues[id] = q
		}
		if q.next >= len(q.rows) {
			// Counted but gone meanwhile, as in purgeUnquotedCap: the space
			// no longer counts.
			left -= spaces[i].Bytes
			spaces[i].Bytes = 0
			continue
		}
		b := q.rows[q.next]
		q.next++
		spaces[i].Bytes -= b.Size
		left -= b.Size
		pruned += b.Size
	}
	return pruned, nil
}
