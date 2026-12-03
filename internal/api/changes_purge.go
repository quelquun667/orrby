package api

import (
	"context"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

// PurgeNodeChanges deletes the rows of the change feed (node_changes)
// older than olderThan, in chunks of purgeChunk rows with a pause between
// them, so a writer waiting for the lock gets in. An addon whose cursor
// points before what is left gets ErrCursorExpired from Host.Changes.
func (s *Server) PurgeNodeChanges(ctx context.Context, olderThan time.Duration) {
	before := s.now().Add(-olderThan).Unix()
	var total int64
	chunk := s.purgeChunkSize()
	for ctx.Err() == nil {
		n, err := s.q.PurgeNodeChanges(ctx, store.PurgeNodeChangesParams{Before: before, Chunk: int64(chunk)})
		if err != nil {
			if ctx.Err() == nil {
				s.logger.Error("purge the change feed", "error", err.Error())
			}
			break
		}
		total += n
		if n < int64(chunk) {
			break
		}
		yieldWriters(ctx)
	}
	if total > 0 {
		s.logger.Info("purged the change feed", "rows", total)
	}
}
