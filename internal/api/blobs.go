package api

// Stored objects whose nodes are gone, or that no node ever pointed to,
// are deleted from the storage even across a crash or a storage (S3) that
// is down:
//   - deleting nodes queues their objects in pending_blob_deletes, in the
//     same transaction; an object leaves the queue once deleted;
//   - a finish names its object in upload_intents before sending it, and
//     removes the row in the transaction that creates the node; an intent
//     whose finish no longer runs becomes a pending delete;
//   - the cleanup (cleanBlobs, at start and every hour) does both.

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

const (
	// blobDeleteWait is how long a request that deleted nodes waits for
	// their objects to go before it answers; the deletes go on behind it,
	// and the queue keeps what is left.
	blobDeleteWait = time.Second
	// blobDeleteBatch is how many pending deletes the cleanup reads at once.
	blobDeleteBatch = 500
)

// queueBlobDeletes queues the delete of keys, inside the transaction that
// deletes the nodes pointing to them.
func queueBlobDeletes(ctx context.Context, q *store.Queries, keys []string, now time.Time) error {
	for _, key := range keys {
		if err := q.InsertPendingBlobDelete(ctx, store.InsertPendingBlobDeleteParams{ObjectKey: key, Since: now.Unix()}); err != nil {
			return err
		}
	}
	return nil
}

// deleteQueuedBlobs deletes queued objects, waiting at most blobDeleteWait:
// a storage that does not answer (S3 retries a call for minutes) does not
// hold the request. It stops at the first storage.ErrUnavailable; the
// cleanup tries the rest later.
func (s *Server) deleteQueuedBlobs(ctx context.Context, keys []string) {
	s.deleteQueuedBlobsWithin(ctx, keys, blobDeleteWait)
}

// deleteQueuedBlobsWithin is deleteQueuedBlobs waiting at most wait.
func (s *Server) deleteQueuedBlobsWithin(ctx context.Context, keys []string, wait time.Duration) {
	keys = slices.Clone(keys)
	slices.Sort(keys)
	keys = slices.Compact(keys)
	if len(keys) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, key := range keys {
			if err := s.deleteQueuedBlob(ctx, key); err != nil {
				if errors.Is(err, errDeletesHeld) {
					return // a backup holds them: the queue keeps them
				}
				s.logBlobDelete(ctx, key, err)
				if errors.Is(err, storage.ErrUnavailable) {
					return
				}
			}
		}
	}()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	}
}

// deleteQueuedBlob deletes one queued object, then its row. An object a node
// or a thumbnail still points to is kept (and its row dropped): it is not an
// orphan, whatever queued it. While a backup of the server holds the
// deletes (backup_hold.go), it does nothing and returns errDeletesHeld:
// the row stays in the queue.
func (s *Server) deleteQueuedBlob(ctx context.Context, key string) error {
	end, ok := s.deleteHold.begin()
	if !ok {
		return errDeletesHeld
	}
	defer end()
	// A thumbnail the preview worker is writing: its commit drops the row.
	if s.previews.isStoring(key) {
		return nil
	}
	n, err := s.q.BlobKeyInUse(ctx, sql.NullString{String: key, Valid: true})
	if err != nil {
		return err
	}
	if n > 0 {
		s.logger.ErrorContext(ctx, "an object queued for delete is still in use; it is kept", slog.String("key", key))
		return s.q.DeletePendingBlobDelete(ctx, key)
	}
	st, skey, err := s.objectStore(key)
	if err != nil {
		return err
	}
	if err := st.Delete(ctx, skey); err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	return s.q.DeletePendingBlobDelete(ctx, key)
}

// blobRetryAfter is how long after a storage failure the queue of deletes
// is tried again (retryBlobDeletesLater). Tests lower it.
var blobRetryAfter = 5 * time.Minute

// retryBlobDeletesLater tries the pending deletes again blobRetryAfter from
// now, once for however many failures ask for it meanwhile: a storage back
// within minutes has its orphans deleted then, not at the next hourly
// cleanup (12 objects of a copy stayed up to an hour, ESS98). Nothing runs
// once the server is closed.
func (s *Server) retryBlobDeletesLater() {
	if !s.blobRetry.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(blobRetryAfter, func() {
		s.blobRetry.Store(false)
		ctx, leave, ok := s.life.enter()
		if !ok {
			return
		}
		defer leave()
		s.drainBlobDeletes(ctx)
	})
}

func (s *Server) logBlobDelete(ctx context.Context, key string, err error) {
	if errors.Is(err, storage.ErrUnavailable) {
		s.logger.WarnContext(ctx, "delete object: storage unavailable, the cleanup tries again every hour",
			slog.String("key", key), slog.String("error", err.Error()))
		return
	}
	s.logger.ErrorContext(ctx, "delete object", slog.String("key", key), slog.String("error", err.Error()))
}

// cleanBlobs is the hourly cleanup of stored objects: abandoned intents
// become pending deletes, pending deletes are tried, finished uploads older
// than finishedUploadRetention are forgotten.
func (s *Server) cleanBlobs(ctx context.Context) {
	s.sweepIntents(ctx)
	s.drainBlobDeletes(ctx)
	n, err := s.q.DeleteOldFinishedUploads(ctx, s.now().Add(-finishedUploadRetention).Unix())
	if err != nil && ctx.Err() == nil {
		s.logger.Error("forget old finished uploads", "error", err.Error())
	} else if n > 0 {
		s.logger.Info("forgot old finished uploads", "count", n)
	}
}

// sweepIntents turns the upload intents that no finish of this process is
// storing (isStoring) into pending deletes. Only one Orrby runs on a
// database, so such an intent is abandoned whatever its age: its finish
// failed without cleaning, or Orrby stopped during it. A finish whose intent
// was taken does not create its node (errIntentGone).
func (s *Server) sweepIntents(ctx context.Context) {
	intents, err := s.q.ListUploadIntents(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.Error("list upload intents", "error", err.Error())
		}
		return
	}
	n := 0
	for _, in := range intents {
		if s.isStoring(in.ObjectKey) {
			continue
		}
		err := s.withTx(ctx, func(q *store.Queries) error { return intentToPendingDelete(ctx, q, in.ObjectKey, s.now()) })
		if err != nil {
			if ctx.Err() == nil {
				s.logger.Error("queue the object of an abandoned upload", "key", in.ObjectKey, "error", err.Error())
			}
			return
		}
		n++
	}
	if n > 0 {
		s.logger.Info("queued the objects of abandoned uploads for delete", "count", n)
	}
}

// drainBlobDeletes tries every pending delete, oldest first, and stops at
// the first storage.ErrUnavailable (S3 down: the next hour tries again).
func (s *Server) drainBlobDeletes(ctx context.Context) {
	deleted := 0
	defer func() {
		if deleted > 0 {
			s.logger.Info("deleted queued objects", "count", deleted)
		}
	}()
	for ctx.Err() == nil {
		rows, err := s.q.ListPendingBlobDeletes(ctx, blobDeleteBatch)
		if err != nil {
			if ctx.Err() == nil {
				s.logger.Error("list pending object deletes", "error", err.Error())
			}
			return
		}
		failed := false
		for _, row := range rows {
			if err := s.deleteQueuedBlob(ctx, row.ObjectKey); err != nil {
				if errors.Is(err, errDeletesHeld) {
					return // a backup holds them: its end drains the queue
				}
				s.logBlobDelete(ctx, row.ObjectKey, err)
				if errors.Is(err, storage.ErrUnavailable) || ctx.Err() != nil {
					return
				}
				failed = true
				continue
			}
			deleted++
		}
		// A key that keeps failing for another reason would come back
		// first in the next batch: stop until the next hour.
		if failed || len(rows) < blobDeleteBatch {
			return
		}
	}
}

// fileCryptError is the answer to an error of an encrypted object (1.12.0,
// contract "Codes d'erreur des fichiers"), nil for any other error: an
// object that does not authenticate is never served (R5).
func fileCryptError(err error) *apiError {
	switch {
	case errors.Is(err, filecrypt.ErrKeyLocked):
		return errCryptKeyLocked
	case errors.Is(err, filecrypt.ErrUnknownKey):
		return &apiError{status: http.StatusInternalServerError, code: "files_key_unknown",
			message: "This file was encrypted with a key this server does not have."}
	case errors.Is(err, filecrypt.ErrDamaged), errors.Is(err, filecrypt.ErrNotOurs):
		return &apiError{status: http.StatusInternalServerError, code: "file_damaged",
			message: "This file is damaged in the storage: it cannot be read."}
	case errors.Is(err, storage.ErrObjectChanged):
		return &apiError{status: http.StatusServiceUnavailable, code: "storage_unavailable",
			message: "The file changed while it was read. Try again.", retryAfter: "1"}
	}
	return nil
}

// writeFileCryptError answers err when fileCryptError knows it, with a Warn
// line that names the request, never a file's name (R2): the error names
// the object's key only.
func (s *Server) writeFileCryptError(w http.ResponseWriter, r *http.Request, err error) bool {
	ae := fileCryptError(err)
	if ae == nil {
		return false
	}
	attrs := []any{
		slog.String("request_id", middleware.GetReqID(r.Context())),
		slog.String("path", redactPath(r.URL.Path)),
		slog.String("code", ae.code),
		slog.String("error", err.Error()),
	}
	// The object's name at the provider, to find it in the bucket.
	var oe *storage.ObjectError
	if errors.As(err, &oe) {
		attrs = append(attrs, slog.String("object", oe.Name))
	}
	s.logger.WarnContext(r.Context(), "encrypted object refused", attrs...)
	if ae.retryAfter != "" {
		w.Header().Set("Retry-After", ae.retryAfter)
	}
	writeError(w, ae.status, ae.code, ae.message)
	return true
}
