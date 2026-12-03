package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

// purgeChunk is how many nodes one transaction deletes when a whole space
// or a big folder goes. The triggers of the name index, the change feed and
// the links make each delete cost about twice what it did before 0.2; one
// transaction over 100,000 nodes held the write lock for 6 s and made every
// other writer fail after busy_timeout (5 s). A variable so that tests can
// make it small.
var purgeChunk = 5000

// purgeChunkSize is the chunk size of this server: the field a test sets
// to run in parallel with the others, else purgeChunk.
func (s *Server) purgeChunkSize() int {
	if s.chunkOverride > 0 {
		return s.chunkOverride
	}
	return purgeChunk
}

// purgeYield is the pause between two chunks. A writer that waits for the
// lock sleeps between its tries (SQLite's busy handler backs off up to
// 100 ms); chunks one right after the other would let it miss the gap every
// time (measured: a write waited 2.9 s during 20 chunks of 5,000 nodes).
var purgeYield = 100 * time.Millisecond

// yieldWriters pauses between two chunks, so that a waiting writer gets in.
func yieldWriters(ctx context.Context) {
	if purgeYield <= 0 {
		return
	}
	t := time.NewTimer(purgeYield)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// deleteNodeBatches deletes the nodes in batches of idBatch, queueing the
// blobs of the files, thumbnails and old versions among them in the same
// transaction. It
// returns their keys, to delete once the transaction is committed.
func deleteNodeBatches(ctx context.Context, q *store.Queries, ids []string, now time.Time) ([]string, error) {
	var keys []string
	for batch := range slices.Chunk(ids, idBatch) {
		objects, err := q.NodesObjectKeys(ctx, batch)
		if err != nil {
			return nil, fmt.Errorf("list the blobs of %d nodes: %w", len(batch), err)
		}
		thumbs, err := q.NodesThumbKeys(ctx, batch)
		if err != nil {
			return nil, fmt.Errorf("list the thumbnails of %d nodes: %w", len(batch), err)
		}
		// Their old versions go with them (owner's decision, 2026-11-19):
		// the trigger history_blobs_node_gone queues them too; listed here,
		// they are deleted right after the commit.
		versions, err := q.NodesHistoryBlobKeys(ctx, batch)
		if err != nil {
			return nil, fmt.Errorf("list the old versions of %d nodes: %w", len(batch), err)
		}
		batchKeys := append(append(objects, thumbs...), versions...)
		if err := queueBlobDeletes(ctx, q, batchKeys, now); err != nil {
			return nil, fmt.Errorf("queue the blobs of %d nodes: %w", len(batch), err)
		}
		if _, err := q.DeleteNodes(ctx, batch); err != nil {
			return nil, fmt.Errorf("delete %d nodes: %w", len(batch), err)
		}
		keys = append(keys, batchKeys...)
	}
	return keys, nil
}

// shrinkSpace deletes the nodes of a space in short transactions of
// purgeChunk nodes (the leaves first, then the folders they emptied), so
// that deleting the space itself afterwards is quick. Nothing is done for a
// space of at most purgeChunk nodes. It returns the keys of the blobs
// queued so far, to delete once the caller is done (also when it fails: the
// queue keeps them for the cleanup).
//
// The caller has decided the space goes: a failure in the middle leaves the
// space with part of its nodes, and the same request, repeated, finishes.
func (s *Server) shrinkSpace(ctx context.Context, spaceID int64) ([]string, error) {
	return s.shrinkSpaceWhile(ctx, spaceID, nil)
}

// shrinkSpaceWhile is shrinkSpace that, when still is not nil, reads the
// space again in the transaction of each chunk and stops, deleting nothing
// more, once the space is gone or still says it must no longer be deleted (a
// team space restored meanwhile, say after the clock went back, #272).
func (s *Server) shrinkSpaceWhile(ctx context.Context, spaceID int64, still func(store.Space) bool) ([]string, error) {
	chunk := s.purgeChunkSize()
	total, err := s.q.SpaceNodeCount(ctx, spaceID)
	if err != nil {
		return nil, fmt.Errorf("count the nodes of space %d: %w", spaceID, err)
	}
	if total <= int64(chunk) {
		return nil, nil
	}
	var keys []string
	for {
		var done []string
		var n int
		err := s.withTx(ctx, func(q *store.Queries) error {
			if still != nil {
				sp, err := q.GetSpaceAny(ctx, spaceID)
				if errors.Is(err, sql.ErrNoRows) {
					return nil
				}
				if err != nil {
					return fmt.Errorf("get space %d: %w", spaceID, err)
				}
				if !still(sp) {
					return nil
				}
			}
			ids, err := q.SpaceLeafIDs(ctx, store.SpaceLeafIDsParams{SpaceID: spaceID, MaxRows: int64(chunk)})
			if err != nil {
				return fmt.Errorf("list the leaves of space %d: %w", spaceID, err)
			}
			n = len(ids)
			done, err = deleteNodeBatches(ctx, q, ids, s.now())
			return err
		})
		if err != nil {
			return keys, err
		}
		keys = append(keys, done...)
		if n == 0 {
			return keys, nil
		}
		yieldWriters(ctx)
	}
}

// shrinkTree deletes, in short transactions, all the nodes of the tree under
// root except the purgeChunk shallowest ones (root included), deepest first:
// the transaction that then deletes the item for good (deleteTree) has little
// left to do. Each transaction first reads root again and stops when it is
// gone or when still says it must no longer be deleted (restored meanwhile).
// A tree of at most purgeChunk nodes is left alone. It returns the keys of
// the blobs queued so far, to delete after the caller's transaction.
func (s *Server) shrinkTree(ctx context.Context, root string, still func(store.Node) bool) ([]string, error) {
	chunk := s.purgeChunkSize()
	rows, err := s.q.SubtreeNodes(ctx, root)
	if err != nil {
		return nil, fmt.Errorf("list the subtree of %s: %w", root, err)
	}
	if len(rows) <= chunk {
		return nil, nil
	}
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[len(rows)-1-i] = row.Node.ID // deepest first
	}
	ids = ids[:len(ids)-chunk]
	var keys []string
	for part := range slices.Chunk(ids, chunk) {
		var k []string
		stop := false
		err := s.withTx(ctx, func(q *store.Queries) error {
			n, err := q.GetNode(ctx, root)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && !still(n)) {
				stop = true
				return nil
			}
			if err != nil {
				return fmt.Errorf("get node %s: %w", root, err)
			}
			k, err = deleteNodeBatches(ctx, q, part, s.now())
			return err
		})
		if err != nil {
			return keys, err
		}
		keys = append(keys, k...)
		if stop {
			break
		}
		yieldWriters(ctx)
	}
	return keys, nil
}

// shrinkTrashItem is shrinkTree for a trash item the user may delete for
// good: it judges access and the writability of its space as the delete
// itself will, and leaves everything to that delete when either refuses.
func (s *Server) shrinkTrashItem(ctx context.Context, u store.User, id string, still func(store.Node) bool) ([]string, error) {
	item, err := accessTrashItem(ctx, s.q, u, id)
	if err != nil {
		return nil, err
	}
	if _, err := s.purgeTarget(item.Space, item.Node); err != nil {
		return nil, nil //nolint:nilnil // the delete reports it (or skips the item)
	}
	return s.shrinkTree(ctx, item.Node.ID, still)
}

// shrinkPurgeable is shrinkTree for a node of the trash purge: only when it
// is old enough and its space writable. A failure is logged and left to the
// delete, which then does it all (or fails the same way).
func (s *Server) shrinkPurgeable(ctx context.Context, id string, before int64) []string {
	n, err := s.q.GetNode(ctx, id)
	if err != nil || !purgeable(n, before) {
		return nil
	}
	sp, err := s.q.GetSpace(ctx, n.SpaceID)
	if err != nil {
		return nil
	}
	if _, err := s.purgeTarget(sp, n); err != nil {
		return nil
	}
	keys, err := s.shrinkTree(ctx, id, func(n store.Node) bool { return purgeable(n, before) })
	if err != nil && ctx.Err() == nil {
		s.logger.Error("purge the trash: delete a big folder in chunks", "node", id, "error", err.Error())
	}
	return keys
}

// shrinkOwnedSpaces is shrinkSpace for each personal space of a user.
func (s *Server) shrinkOwnedSpaces(ctx context.Context, userID int64) ([]string, error) {
	ids, err := s.q.OwnedSpaceIDs(ctx, sql.NullInt64{Int64: userID, Valid: true})
	if err != nil {
		return nil, fmt.Errorf("list the spaces of user %d: %w", userID, err)
	}
	var keys []string
	for _, id := range ids {
		k, err := s.shrinkSpace(ctx, id)
		keys = append(keys, k...)
		if err != nil {
			return keys, err
		}
	}
	return keys, nil
}
