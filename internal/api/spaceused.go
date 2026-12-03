package api

// The usedBytes of a space (GET /spaces, GET /home, the space of a listing).
//
// The raw size of a space counts every file in it, the trash and what the
// caller cannot browse included. It is the answer only for someone who
// reaches the whole space (access.SpaceReach): the owner of a personal space,
// an admin, or a person for whom nothing below the root narrows access. For
// anyone else it would leak the size of a folder they do not see, and its
// changes would tell them when something happens there. They get what they
// reach, with the machinery of the Storage page (the same pass, kept the same
// 60 seconds per caller and space), or no figure at all (null) when the pass
// is not ready in time or was cut short by its reading budget: a partial sum
// is never shown as a total.
//
// What a caller reaches counts live files only: the trash of the space is not
// in it.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

// usedBytesPatience is how long a request that lists spaces waits, in all,
// for the passes of the spaces whose total is not raw. What is not ready then
// is null, and the pass goes on for the next request.
const usedBytesPatience = time.Second

// usedBytesUntil is when a request that lists spaces stops waiting for their
// passes. It is a deadline on the wall clock, never on s.now (the memos'
// clock, which tests hold still): a held clock would make it already past.
func (s *Server) usedBytesUntil() time.Time {
	return time.Now().Add(cmp.Or(s.usedBytesWait, usedBytesPatience))
}

// spaceUsed is the usedBytes of sp for p, whose level at the space root is
// level: nil when there is no figure to show. until is how long to wait for a
// pass over the space; the zero time means do not wait and use only an answer
// already kept.
func (s *Server) spaceUsed(ctx context.Context, p access.Person, sp store.Space, level access.Level, until time.Time) (*int64, error) {
	reach, err := s.spaceReach(ctx, p, sp, level)
	if err != nil {
		return nil, err
	}
	switch reach {
	case access.ReachAll:
		used, err := s.q.SpaceUsedBytes(ctx, sp.ID)
		if err != nil {
			return nil, fmt.Errorf("used bytes of space %d: %w", sp.ID, err)
		}
		return &used, nil
	case access.ReachSome:
		return s.reachedBytes(ctx, p, sp, until)
	}
	return nil, nil
}

// spaceReach is how much of sp p reaches, whose level at its root is level:
// ReachAll only when nothing below the root narrows it for them.
func (s *Server) spaceReach(ctx context.Context, p access.Person, sp store.Space, level access.Level) (access.Reach, error) {
	as := access.Space{Kind: spaceKind(sp), OwnerID: sp.OwnerID.Int64}
	reach := access.SpaceReach(p, as, level, false)
	if reach == access.ReachAll && as.Kind != access.Personal && !p.IsAdmin {
		// Only the others need to know what lies below the root.
		narrowed, err := s.spaceNarrowed(ctx, sp)
		if err != nil {
			return reach, err
		}
		reach = access.SpaceReach(p, as, level, narrowed)
	}
	return reach, nil
}

// spaceNarrowed asks whether something below the root of sp may be out of
// reach of a person who lists it (SpaceNarrowed). A mounted space that hides
// its dot names is narrowed by the first of them.
func (s *Server) spaceNarrowed(ctx context.Context, sp store.Space) (bool, error) {
	var dots int64
	hide, err := s.hidesDots(ctx, s.q, sp)
	if err != nil {
		return false, err
	}
	if hide {
		dots = 1
	}
	narrowed, err := s.q.SpaceNarrowed(ctx, store.SpaceNarrowedParams{SpaceID: sp.ID, DotNames: dots})
	if err != nil {
		return false, fmt.Errorf("narrowing of space %d: %w", sp.ID, err)
	}
	return narrowed, nil
}

// reachedBytes is the bytes of the files p reaches in sp, from the Storage
// page's pass (kept, under way or new), or nil when it is not ready by until,
// is partial, or failed.
func (s *Server) reachedBytes(ctx context.Context, p access.Person, sp store.Space, until time.Time) (*int64, error) {
	key := storageKey{user: p.UserID, space: sp.ID}
	var got any
	if until.IsZero() {
		var ok bool
		if got, ok = s.storageMemo.cached(s.now(), key); !ok {
			return nil, nil
		}
	} else {
		wctx, cancel := context.WithDeadline(ctx, until)
		defer cancel()
		var err error
		got, err = s.storageMemo.wait(wctx, s.now(), key,
			func(ctx context.Context) (any, error) { return s.computeStorageSpace(ctx, p, sp) })
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				s.logger.WarnContext(ctx, "used bytes of a space: the pass failed", "space", sp.ID, "error", err.Error())
			}
			return nil, nil
		}
	}
	ans, ok := got.(*storageSpaceAnswer)
	if !ok || ans == nil || ans.report.Partial {
		return nil, nil
	}
	total := ans.report.TotalBytes
	return &total, nil
}
