package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/archive"
	"github.com/quelquun667/orrby/internal/storage"
)

const (
	// archiveTimeout bounds a listing, the wait for a slot included.
	archiveTimeout = 2 * time.Second
	// maxArchiveListings is how many listings run at once: each holds up
	// to a few MiB (names, buffers) and a core for 2 seconds at most.
	maxArchiveListings = 4
	// maxArchiveListingsPerUser is how many of them one account holds: with
	// all of them, a script looping on a 512 MiB TAR.GZ kept every core
	// busy and every other account waiting for a 503.
	maxArchiveListingsPerUser = 2
)

// archiveUsers are the listings each account runs or waits for: its own
// slots, so that one account takes at most maxArchiveListingsPerUser of
// archiveSlots. An account's entry goes when its last listing ends.
type archiveUsers struct {
	mu    sync.Mutex
	slots map[int64]*archiveUser
}

type archiveUser struct {
	slots chan struct{}
	refs  int
}

// archiveSlot waits for a slot of the account, then for one of the
// server, until ctx is done (errArchiveBusy). release gives both back.
func (s *Server) archiveSlot(ctx context.Context, userID int64) (release func(), err error) {
	return takeSlot(ctx, &s.archiveUsers, s.archiveSlots, maxArchiveListingsPerUser, userID)
}

// takeSlot waits for one of the perUser slots of the account in q, then for
// one of total, until ctx is done (errArchiveBusy). release gives both back.
func takeSlot(ctx context.Context, q *archiveUsers, total chan struct{}, perUser int, userID int64) (release func(), err error) {
	q.mu.Lock()
	if q.slots == nil {
		q.slots = map[int64]*archiveUser{}
	}
	u := q.slots[userID]
	if u == nil {
		u = &archiveUser{slots: make(chan struct{}, perUser)}
		q.slots[userID] = u
	}
	u.refs++
	q.mu.Unlock()
	done := func() {
		q.mu.Lock()
		if u.refs--; u.refs == 0 {
			delete(q.slots, userID)
		}
		q.mu.Unlock()
	}

	select {
	case u.slots <- struct{}{}:
	case <-ctx.Done():
		done()
		return nil, errArchiveBusy
	}
	select {
	case total <- struct{}{}:
	case <-ctx.Done():
		<-u.slots
		done()
		return nil, errArchiveBusy
	}
	return func() {
		<-total
		<-u.slots
		done()
	}, nil
}

var (
	errArchiveUnsupported = &apiError{status: http.StatusUnsupportedMediaType, code: "archive_unsupported",
		message: "This file is not a ZIP, TAR or TAR.GZ archive Orrby can list."}
	errArchiveTooLarge = &apiError{status: http.StatusRequestEntityTooLarge, code: "archive_too_large",
		message: "The index of this archive is too large to list."}
	// errArchiveBusy: every slot stayed taken until the deadline.
	errArchiveBusy = errors.New("archive listings busy")
)

// archiveLimits are the limits of a listing; tests lower them.
var archiveLimits = archive.DefaultLimits

// nodeArchive: GET /nodes/{id}/archive (ArchiveListing). The entries of a
// ZIP, TAR or TAR.GZ file, read from its index or its headers, nothing
// extracted; the same read access as the file's content, 404 without it.
func (s *Server) nodeArchive(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), archiveTimeout)
	defer cancel()
	listing, err := s.listArchive(ctx, r)
	if errors.Is(err, errArchiveBusy) {
		writeBusy(w)
		return
	}
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	writeJSON(w, http.StatusOK, listing)
}

func (s *Server) listArchive(ctx context.Context, r *http.Request) (archive.Listing, error) {
	na, err := accessNode(r.Context(), s.q, currentSession(r).user, chi.URLParam(r, "id"))
	if err != nil {
		return archive.Listing{}, err
	}
	n := na.Node
	mounted := isMounted(na.Parent.Space)
	switch {
	case !access.Allows(na.Level, access.View), !n.IsDir && !n.ObjectKey.Valid && !mounted:
		// Drop only, or a file without content: nothing to read.
		return archive.Listing{}, errNodeNotFound
	case n.IsDir:
		return archive.Listing{}, errArchiveUnsupported
	}
	format, ok := archive.Detect(n.Name, n.Mime)
	if !ok {
		return archive.Listing{}, errArchiveUnsupported
	}

	release, err := s.archiveSlot(ctx, currentSession(r).user.ID)
	if err != nil {
		return archive.Listing{}, err
	}
	defer release()

	var obj storage.Object
	if mounted {
		ms, err := s.mountFor(na.Parent.Space, na.Level, access.View)
		if err != nil {
			return archive.Listing{}, err
		}
		if obj, err = ms.Open(ctx, nodeRef(n)); err != nil {
			return archive.Listing{}, diskError("open", err)
		}
	} else {
		if obj, err = s.openReopening(ctx, n.ObjectKey.String); err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				s.logger.ErrorContext(ctx, "blob missing", slog.String("node", n.ID), slog.String("key", n.ObjectKey.String))
				return archive.Listing{}, errNodeNotFound
			}
			return archive.Listing{}, fmt.Errorf("open blob of %s: %w", n.ID, err)
		}
	}
	defer func() { _ = obj.Close() }()

	start := time.Now()
	listing, err := archive.List(ctx, obj, obj.Info().Size, format, archiveLimits)
	switch {
	case errors.Is(err, archive.ErrUnsupported):
		return archive.Listing{}, errArchiveUnsupported
	case errors.Is(err, archive.ErrTooLarge):
		return archive.Listing{}, errArchiveTooLarge
	case err != nil:
		return archive.Listing{}, fmt.Errorf("list archive %s: %w", n.ID, err)
	}
	if listing.Truncated {
		s.logger.InfoContext(ctx, "archive listing truncated", slog.String("node", n.ID),
			slog.Int("entries", len(listing.Entries)), slog.Duration("took", time.Since(start)))
	}
	return listing, nil
}
