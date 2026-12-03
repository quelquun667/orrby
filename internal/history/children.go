package history

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/preview"
)

// maxDepth bounds a walk up the tree of a date (a cycle shows nothing).
const maxDepth = 256

// timelines holds the lines of a few nodes (a folder and the folders above
// it at some dates), read once each.
type timelines struct {
	q     *store.Queries
	lines map[string][]store.HistoryNodeLinesRow
}

func newTimelines(q *store.Queries) *timelines {
	return &timelines{q: q, lines: map[string][]store.HistoryNodeLinesRow{}}
}

// at is the state of a node at t (its last line with at <= t, by id), and
// the date of its next line after t (math.MaxInt64 when none).
func (tl *timelines) at(ctx context.Context, id string, t int64) (line store.HistoryNodeLinesRow, ok bool, next int64, err error) {
	ls, seen := tl.lines[id]
	if !seen {
		if ls, err = tl.q.HistoryNodeLines(ctx, id); err != nil {
			return line, false, 0, fmt.Errorf("history: lines of %s: %w", id, err)
		}
		tl.lines[id] = ls
	}
	next = math.MaxInt64
	for _, l := range ls {
		if l.At <= t {
			line, ok = l, true
		} else {
			next = min(next, l.At)
		}
	}
	return line, ok, next, nil
}

// folderThen is a folder as it was at a date.
type folderThen struct {
	// there: the folder existed then, live, as a folder of this space.
	there bool
	// lines run from the folder up to the last folder below the root.
	lines []store.HistoryNodeLinesRow
	// chain is the folder's chain then, with today's entries.
	chain access.Chain
	// until is the first date after t at which the chain may change.
	until int64
}

// folderAt rebuilds the chain of folderID ("" the root) at t: its folders
// then, each judged with today's entries and flags (or, gone since, by its
// last line). td holds today's nodes, filled as needed.
func folderAt(ctx context.Context, q *store.Queries, tl *timelines, sc spaceCtx, folderID string, t int64, td *today) (folderThen, error) {
	ft := folderThen{until: math.MaxInt64}
	if folderID == "" {
		ft.there, ft.chain = true, Chain(nil, sc.acl.root)
		return ft, nil
	}
	seen := map[string]bool{}
	for id := folderID; id != ""; {
		if seen[id] || len(seen) > maxDepth {
			return folderThen{until: ft.until}, nil
		}
		seen[id] = true
		l, ok, next, err := tl.at(ctx, id, t)
		if err != nil {
			return folderThen{}, err
		}
		ft.until = min(ft.until, next)
		if !ok || l.Kind == "gone" || l.Trashed || !l.IsDir || l.SpaceID != sc.sp.ID {
			return folderThen{until: ft.until}, nil
		}
		ft.lines = append(ft.lines, l)
		id = l.ParentID.String
	}
	ids := make([]string, len(ft.lines))
	for i, l := range ft.lines {
		ids[i] = l.NodeID
	}
	if err := td.load(ctx, q, ids); err != nil {
		return folderThen{}, err
	}
	steps := make([]Step, len(ft.lines))
	for i, l := range ft.lines {
		steps[i] = td.step(sc, l.NodeID, l.Narrowed)
	}
	ft.there, ft.chain = true, Chain(steps, sc.acl.root)
	return ft, nil
}

// today holds today's nodes and, for those deleted for good, the narrowed
// flag of their last line: such a node is judged by its last line at every
// date (the study, section 6), as it would be judged today had it stayed.
type today struct {
	nodes        map[string]store.Node
	lastNarrowed map[string]bool
}

func newToday() *today {
	return &today{nodes: map[string]store.Node{}, lastNarrowed: map[string]bool{}}
}

// load reads, of ids not known yet, today's nodes, then the last line of
// those deleted for good.
func (td *today) load(ctx context.Context, q *store.Queries, ids []string) error {
	var ask []string
	seen := map[string]bool{}
	for _, id := range ids {
		_, live := td.nodes[id]
		_, gone := td.lastNarrowed[id]
		if !live && !gone && !seen[id] {
			seen[id] = true
			ask = append(ask, id)
		}
	}
	if err := liveNodes(ctx, q, ask, td.nodes); err != nil {
		return err
	}
	var gone []string
	for _, id := range ask {
		if _, ok := td.nodes[id]; !ok {
			gone = append(gone, id)
		}
	}
	for i := 0; i < len(gone); i += chunk {
		rows, err := q.HistoryLastNarrowedIn(ctx, gone[i:min(i+chunk, len(gone))])
		if err != nil {
			return fmt.Errorf("history: last lines: %w", err)
		}
		for _, r := range rows {
			td.lastNarrowed[r.NodeID] = r.Narrowed
		}
	}
	return nil
}

// step is a node's step: today's entries and flags when it exists in this
// space; deleted for good, the narrowed flag of its last line; moved to
// another space, the flag of its line then.
func (td *today) step(sc spaceCtx, id string, narrowed bool) Step {
	if n, ok := td.nodes[id]; ok {
		if n.SpaceID == sc.sp.ID {
			return Step{Exists: true, Node: sc.acl.node(n)}
		}
		return Step{Narrowed: narrowed}
	}
	if last, ok := td.lastNarrowed[id]; ok {
		return Step{Narrowed: last}
	}
	return Step{Narrowed: narrowed}
}

// Children rebuilds a folder at a date (addon.History.Children).
func (r *Reader) Children(ctx context.Context, viewer addon.UserID, spaceID int64, folderID string, at time.Time) (addon.HistoryFolder, error) {
	switch {
	case at.IsZero(), folderID == "" && spaceID < 1, spaceID < 0, folderID != "" && !validNodeID(folderID):
		return addon.HistoryFolder{}, addon.ErrInvalidRequest
	}
	t := r.clampAt(at)
	var out addon.HistoryFolder
	err := r.readTx(ctx, func(q *store.Queries) error {
		p, err := person(ctx, q, viewer)
		if err != nil {
			return err
		}
		sc, pathNow, chainNow, err := folderNow(ctx, q, p, spaceID, folderID)
		if err != nil {
			return err
		}
		hs, err := historySpace(ctx, q, sc.sp)
		if err != nil {
			return err
		}
		if t < hs.FloorAt {
			return &addon.BeforeFloorError{Floor: unix(hs.FloorAt)}
		}
		out, err = r.children(ctx, q, sc, pathNow, chainNow, folderID, t)
		out.At, out.Floor = unix(t), unix(hs.FloorAt)
		return err
	})
	if err != nil {
		return addon.HistoryFolder{}, err
	}
	return out, nil
}

func (r *Reader) children(ctx context.Context, q *store.Queries, sc spaceCtx, pathNow []store.Node, chainNow access.Chain, folderID string, t int64) (addon.HistoryFolder, error) {
	td := newToday()
	for _, n := range pathNow {
		td.nodes[n.ID] = n
	}
	tl := newTimelines(q)
	ft, err := folderAt(ctx, q, tl, sc, folderID, t, td)
	if err != nil {
		return addon.HistoryFolder{}, err
	}
	nowKids, err := q.ListChildren(ctx, store.ListChildrenParams{SpaceID: sc.sp.ID, ParentID: nullID(folderID)})
	if err != nil {
		return addon.HistoryFolder{}, fmt.Errorf("history: children of %q: %w", folderID, err)
	}
	visibleNow := make([]store.Node, 0, len(nowKids))
	for _, n := range nowKids {
		if ReachableNow(sc.judge, chainNow, sc.acl.node(n)) {
			visibleNow = append(visibleNow, n)
		}
	}

	if !ft.there || !sc.judge.FolderListable(ft.chain) {
		// Not there then, in the trash, or out of the viewer's sight then:
		// the folder as it is now, nothing in it, everything added since.
		out := addon.HistoryFolder{Items: []addon.HistoryItem{}, AddedSince: make([]string, 0, len(visibleNow))}
		for _, n := range visibleNow {
			out.AddedSince = append(out.AddedSince, n.ID)
		}
		if folderID != "" {
			f := pathNow[len(pathNow)-1]
			v := addon.NodeView{Node: nodeOf(f), Created: unix(f.CreatedAt), ChildCount: int64(len(visibleNow)),
				Thumbnail: preview.StateNone}
			out.Folder = &v
			out.Path = pathItemsNow(sc, pathNow[:len(pathNow)-1])
		} else {
			out.Path = []addon.PathItem{}
		}
		return out, nil
	}

	var lines []store.NodeHistory
	if folderID == "" {
		lines, err = q.HistoryRootAt(ctx, store.HistoryRootAtParams{At: t, SpaceID: sc.sp.ID})
	} else {
		lines, err = q.HistoryChildrenAt(ctx, store.HistoryChildrenAtParams{At: t, ParentID: nullID(folderID), SpaceID: sc.sp.ID})
	}
	if err != nil {
		return addon.HistoryFolder{}, fmt.Errorf("history: folder %q at %d: %w", folderID, t, err)
	}
	ids := make([]string, len(lines))
	for i, l := range lines {
		ids[i] = l.NodeID
	}
	if err := td.load(ctx, q, ids); err != nil {
		return addon.HistoryFolder{}, err
	}
	shown := make([]store.NodeHistory, 0, len(lines))
	for _, l := range lines {
		if SeesAt(sc.judge, ft.chain, td.step(sc, l.NodeID, l.Narrowed)) {
			shown = append(shown, l)
		}
	}
	items, err := r.items(ctx, q, sc, folderID, chainNow, shown, td.nodes)
	if err != nil {
		return addon.HistoryFolder{}, err
	}

	out := addon.HistoryFolder{Items: items, AddedSince: []string{}}
	inThen := make(map[string]bool, len(shown))
	for _, l := range shown {
		inThen[l.NodeID] = true
	}
	for _, n := range visibleNow {
		if !inThen[n.ID] {
			out.AddedSince = append(out.AddedSince, n.ID)
		}
	}
	out.Path = []addon.PathItem{}
	if folderID != "" {
		f := ft.lines[0]
		v := addon.NodeView{
			Node: addon.Node{ID: f.NodeID, SpaceID: f.SpaceID, ParentID: f.ParentID.String, Name: f.Name, IsDir: true,
				Modified: unix(f.ModifiedAt)},
			Created: unix(f.CreatedAt), ChildCount: int64(len(items)), Thumbnail: preview.StateNone,
		}
		out.Folder = &v
		// The folders above it then, from the root down, without those the
		// viewer may not list (judged by their own chain then).
		for i := len(ft.lines) - 1; i >= 1; i-- {
			if sc.judge.FolderListable(ft.chain[i:]) {
				out.Path = append(out.Path, addon.PathItem{ID: ft.lines[i].NodeID, Name: ft.lines[i].Name})
			}
		}
	}
	return out, nil
}

// items turns the lines shown into history items: what each became, as the
// viewer would find it now, and whether its content is still kept.
func (r *Reader) items(ctx context.Context, q *store.Queries, sc spaceCtx, folderID string, chainNow access.Chain, shown []store.NodeHistory, live map[string]store.Node) ([]addon.HistoryItem, error) {
	lf := newLiveFolders(sc)
	var parents, keys []string
	for _, l := range shown {
		if n, ok := live[l.NodeID]; ok && n.ParentID.String != folderID {
			parents = append(parents, n.ParentID.String)
		}
		if !l.IsDir && l.ObjectKey.Valid {
			keys = append(keys, l.ObjectKey.String)
		}
	}
	if err := lf.load(ctx, q, parents); err != nil {
		return nil, err
	}
	kept, err := keptKeys(ctx, q, keys)
	if err != nil {
		return nil, err
	}
	items := make([]addon.HistoryItem, 0, len(shown))
	for _, l := range shown {
		it := addon.HistoryItem{
			Node: addon.Node{ID: l.NodeID, SpaceID: l.SpaceID, ParentID: l.ParentID.String, Name: l.Name, IsDir: l.IsDir,
				Size: l.Size, MIME: l.Mime, Modified: unix(l.ModifiedAt)},
			Created:    unix(l.CreatedAt),
			Restorable: l.IsDir || (l.ObjectKey.Valid && kept[l.ObjectKey.String]),
		}
		f := NowFacts{}
		thumb := ""
		if n, ok := live[l.NodeID]; ok && n.SpaceID == sc.sp.ID {
			thumb = n.ThumbState
			f.Exists, f.Trashed, f.Name = true, n.DeletedAt.Valid, n.Name
			parent, ok := chainNow, true
			if n.ParentID.String != folderID {
				parent, ok = lf.chain(n.ParentID.String)
			}
			f.Reachable = ok && ReachableNow(sc.judge, parent, sc.acl.node(n))
			f.SameParent = n.ParentID.String == folderID
			f.SameName = n.Name == l.Name
			f.SameContent = n.IsDir == l.IsDir && n.ObjectKey == l.ObjectKey
		} else if ok {
			f.Exists = true // moved to another space: not reachable from here
		}
		it.Now, it.NowName = NowOf(f)
		it.SameContent = !l.IsDir && l.ObjectKey.Valid && f.SameContent && f.Reachable && !f.Trashed
		it.Thumbnail = "none"
		if it.SameContent && thumb != "" {
			it.Thumbnail = thumb
		}
		items = append(items, it)
	}
	return items, nil
}

// keptKeys returns which of keys are still stored: an old content kept by
// history_blobs, or a content a node names.
func keptKeys(ctx context.Context, q *store.Queries, keys []string) (map[string]bool, error) {
	kept := make(map[string]bool, len(keys))
	for i := 0; i < len(keys); i += chunk {
		part := keys[i:min(i+chunk, len(keys))]
		blobs, err := q.HistoryBlobKeysIn(ctx, part)
		if err != nil {
			return nil, fmt.Errorf("history: kept contents: %w", err)
		}
		for _, k := range blobs {
			kept[k] = true
		}
		asNull := make([]sql.NullString, len(part))
		for j, k := range part {
			asNull[j] = sql.NullString{String: k, Valid: true}
		}
		named, err := q.NodeKeysIn(ctx, asNull)
		if err != nil {
			return nil, fmt.Errorf("history: current contents: %w", err)
		}
		for _, k := range named {
			kept[k.String] = true
		}
	}
	return kept, nil
}

// pathItemsNow is today's path of a folder (from the root down, without
// it), without the folders the viewer may not list.
func pathItemsNow(sc spaceCtx, path []store.Node) []addon.PathItem {
	out := []addon.PathItem{}
	for i := range path {
		if sc.judge.FolderListable(sc.acl.chain(path[:i+1])) {
			out = append(out, addon.PathItem{ID: path[i].ID, Name: path[i].Name})
		}
	}
	return out
}

// nodeOf is a live node as the contract's Node.
func nodeOf(n store.Node) addon.Node {
	return addon.Node{ID: n.ID, SpaceID: n.SpaceID, ParentID: n.ParentID.String, Name: n.Name, IsDir: n.IsDir,
		Size: n.Size, MIME: n.Mime, Modified: unix(n.UpdatedAt), Trashed: n.DeletedAt.Valid}
}

// nullID is a node id for a nullable column, "" being the space root.
func nullID(id string) sql.NullString {
	return sql.NullString{String: id, Valid: id != ""}
}
