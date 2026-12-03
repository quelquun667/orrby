package history

import (
	"context"
	"fmt"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
)

// MaxActivityLimit is the most points one Activity call returns.
const MaxActivityLimit = 10000

// activityChunk is how many lines Activity reads at once.
const activityChunk = 4000

// changeLine is a line of HistoryFolderChanges or HistoryRootChanges.
type changeLine struct {
	NodeID   string
	At       int64
	Narrowed bool
}

// Activity lists the instants a folder's listing changed for the viewer
// (addon.History.Activity).
func (r *Reader) Activity(ctx context.Context, viewer addon.UserID, spaceID int64, folderID string, from, to time.Time, limit int) (addon.HistoryActivity, error) {
	switch {
	case limit < 1, limit > MaxActivityLimit, folderID == "" && spaceID < 1, spaceID < 0,
		folderID != "" && !validNodeID(folderID), !from.IsZero() && !to.IsZero() && to.Before(from):
		return addon.HistoryActivity{}, addon.ErrInvalidRequest
	}
	var out addon.HistoryActivity
	err := r.readTx(ctx, func(q *store.Queries) error {
		p, err := person(ctx, q, viewer)
		if err != nil {
			return err
		}
		sc, _, _, err := folderNow(ctx, q, p, spaceID, folderID)
		if err != nil {
			return err
		}
		hs, err := historySpace(ctx, q, sc.sp)
		if err != nil {
			return err
		}
		// The listing at the floor is where the timeline starts: no change
		// at the floor (the lines a restart writes are dated there), so
		// every point can be rebuilt one second before it.
		lo, hi := hs.FloorAt+1, r.now().Unix()
		if !from.IsZero() {
			lo = max(lo, from.Unix())
		}
		if !to.IsZero() {
			hi = min(hi, to.Unix())
		}
		out = addon.HistoryActivity{Floor: unix(hs.FloorAt), Changes: []addon.ActivityPoint{}}
		if hi < lo {
			return nil
		}
		return r.activity(ctx, q, sc, folderID, lo, hi, limit, &out)
	})
	if err != nil {
		return addon.HistoryActivity{}, err
	}
	return out, nil
}

func (r *Reader) activity(ctx context.Context, q *store.Queries, sc spaceCtx, folderID string, lo, hi int64, limit int, out *addon.HistoryActivity) error {
	tl := newTimelines(q)
	td := newToday()
	var ft folderThen
	ftFrom := int64(-1) // ft holds for [ftFrom, ft.until)
	size := activityChunk
	for cursor := lo; ; {
		lines, err := changeLines(ctx, q, sc.sp.ID, folderID, cursor, hi, size)
		if err != nil {
			return err
		}
		full := len(lines) == size
		if full && lines[0].At == lines[len(lines)-1].At {
			size *= 2 // one instant holds more than a chunk: read more at once
			continue
		}
		last := int64(-1)
		if full {
			last = lines[len(lines)-1].At // may be cut: read again from it
		}
		ids := make([]string, len(lines))
		for i, l := range lines {
			ids[i] = l.NodeID
		}
		if err := td.load(ctx, q, ids); err != nil {
			return err
		}
		for i := 0; i < len(lines); {
			at := lines[i].At
			if at == last {
				break
			}
			if ftFrom < 0 || at < ftFrom || at >= ft.until {
				if ft, err = folderAt(ctx, q, tl, sc, folderID, at, td); err != nil {
					return err
				}
				ftFrom = at
			}
			judged := ft
			if !judged.there {
				// The folder itself went to the trash (with what it held) at
				// that instant: its content is judged as it was just before.
				if judged, err = folderAt(ctx, q, tl, sc, folderID, at-1, td); err != nil {
					return err
				}
			}
			seen := map[string]bool{}
			for ; i < len(lines) && lines[i].At == at; i++ {
				l := lines[i]
				if !seen[l.NodeID] && judged.there && SeesAt(sc.judge, judged.chain, td.step(sc, l.NodeID, l.Narrowed)) {
					seen[l.NodeID] = true
				}
			}
			if len(seen) == 0 {
				continue
			}
			if len(out.Changes) == limit {
				out.More = true
				return nil
			}
			out.Changes = append(out.Changes, addon.ActivityPoint{At: unix(at), N: len(seen)})
		}
		if !full {
			return nil
		}
		cursor = last
	}
}

// changeLines reads the lines that change the listing of a folder between
// from and to, at most n.
func changeLines(ctx context.Context, q *store.Queries, spaceID int64, folderID string, from, to int64, n int) ([]changeLine, error) {
	var out []changeLine
	if folderID == "" {
		rows, err := q.HistoryRootChanges(ctx, store.HistoryRootChangesParams{SpaceID: spaceID, FromAt: from, ToAt: to, MaxLines: int64(n)})
		if err != nil {
			return nil, fmt.Errorf("history: changes at the root of %d: %w", spaceID, err)
		}
		for _, l := range rows {
			out = append(out, changeLine{NodeID: l.NodeID, At: l.At, Narrowed: l.Narrowed})
		}
		return out, nil
	}
	rows, err := q.HistoryFolderChanges(ctx, store.HistoryFolderChangesParams{SpaceID: spaceID, FromAt: from, ToAt: to,
		FolderID: nullID(folderID), MaxLines: int64(n)})
	if err != nil {
		return nil, fmt.Errorf("history: changes of %s: %w", folderID, err)
	}
	for _, l := range rows {
		out = append(out, changeLine{NodeID: l.NodeID, At: l.At, Narrowed: l.Narrowed})
	}
	return out, nil
}
