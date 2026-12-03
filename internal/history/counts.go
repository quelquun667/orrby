package history

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
)

// countChunk is how many node ids one HistoryCountNodes call takes.
const countChunk = 2000

// Counts returns the old versions that deleting nodeIDs for good would
// erase, among what the viewer may see and change (addon.History.Counts):
// "Delete forever" is theirs only there, so the count is partial when some
// of it is not theirs to change.
func (r *Reader) Counts(ctx context.Context, viewer addon.UserID, nodeIDs []string) (addon.HistoryCounts, error) {
	if len(nodeIDs) == 0 || len(nodeIDs) > addon.MaxCountIDs {
		return addon.HistoryCounts{}, addon.ErrInvalidRequest
	}
	for _, id := range nodeIDs {
		if !validNodeID(id) {
			return addon.HistoryCounts{}, addon.ErrInvalidRequest
		}
	}
	var out addon.HistoryCounts
	err := r.readTx(ctx, func(q *store.Queries) error {
		p, err := person(ctx, q, viewer)
		if err != nil {
			return err
		}
		ids := map[string]bool{}
		for _, id := range nodeIDs {
			if ids[id] {
				continue
			}
			nn, err := resolveNode(ctx, q, p, id)
			if errors.Is(err, addon.ErrNotFound) || (err == nil && nn.sc.sp.Type == "mounted") {
				continue // unknown, unreachable or mounted: counts nothing
			}
			if err != nil {
				return err
			}
			if _, err := visibleSubtree(ctx, q, nn.sc, nn.node, nn.chain, false, ids); err != nil {
				return err
			}
		}
		out, err = countNodes(ctx, q, ids)
		return err
	})
	if err != nil {
		return addon.HistoryCounts{}, err
	}
	return out, nil
}

// visibleSubtree adds to ids top and the nodes under it that the viewer may
// see and change: a node is seen when its folder may be listed and it is
// not hidden from the viewer (judged with chains through the subtree). With
// needChange, every node seen must be the viewer's to change, and every
// node seen, or nothing is added and ok is false (the trash's rule);
// without it, the others are left out.
func visibleSubtree(ctx context.Context, q *store.Queries, sc spaceCtx, top store.Node, topChain access.Chain, needChange bool, ids map[string]bool) (ok bool, err error) {
	canChange := func(chain access.Chain) bool {
		return !sc.sp.ReadOnly && access.Allows(sc.judge.Level(chain), access.Modify)
	}
	rows, err := q.SubtreeNodes(ctx, top.ID)
	if err != nil {
		return false, fmt.Errorf("history: subtree of %s: %w", top.ID, err)
	}
	chains := map[string]access.Chain{top.ID: topChain}
	var add []string
	switch {
	case canChange(topChain):
		add = append(add, top.ID)
	case needChange:
		return false, nil
	}
	for _, row := range rows {
		n := row.Node
		if n.ID == top.ID {
			continue
		}
		parent, ok := chains[n.ParentID.String]
		if !ok {
			if needChange {
				return false, nil
			}
			continue
		}
		own := sc.acl.node(n)
		if !ReachableNow(sc.judge, parent, own) {
			if needChange {
				return false, nil
			}
			continue
		}
		chain := append(access.Chain{own}, parent...)
		chains[n.ID] = chain
		switch {
		case canChange(chain):
			add = append(add, n.ID)
		case needChange:
			return false, nil
		}
	}
	for _, id := range add {
		ids[id] = true
	}
	return true, nil
}

// countNodes sums HistoryCountNodes over ids, by chunk.
func countNodes(ctx context.Context, q *store.Queries, ids map[string]bool) (addon.HistoryCounts, error) {
	var out addon.HistoryCounts
	list := make([]string, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	for i := 0; i < len(list); i += countChunk {
		c, err := q.HistoryCountNodes(ctx, list[i:min(i+countChunk, len(list))])
		if err != nil {
			return addon.HistoryCounts{}, fmt.Errorf("history: count: %w", err)
		}
		out.Versions += c.Versions
		out.Bytes += c.Bytes
		out.Lines += c.Lines
	}
	return out, nil
}

// CountTrash is Counts for everything in the viewer's trash
// (addon.History.CountTrash): the top-level items GET /trash lists (the
// viewer sees them where they were and may change all of each), with
// everything under them.
func (r *Reader) CountTrash(ctx context.Context, viewer addon.UserID) (addon.HistoryCounts, error) {
	var out addon.HistoryCounts
	err := r.readTx(ctx, func(q *store.Queries) error {
		p, err := person(ctx, q, viewer)
		if err != nil {
			return err
		}
		spaces, err := q.ListSpaces(ctx)
		if err != nil {
			return fmt.Errorf("history: list spaces: %w", err)
		}
		ids := map[string]bool{}
		for _, sp := range spaces {
			if sp.Type == "mounted" {
				continue
			}
			top, err := q.ListTopTrash(ctx, sp.ID)
			if err != nil {
				return fmt.Errorf("history: trash of space %d: %w", sp.ID, err)
			}
			if len(top) == 0 {
				continue
			}
			sc, err := spaceFor(ctx, q, p, sp.ID)
			if err != nil {
				return err
			}
			for _, row := range top {
				path, err := q.NodeAncestors(ctx, row.Node.ID)
				if err != nil {
					return fmt.Errorf("history: ancestors of %s: %w", row.Node.ID, err)
				}
				if len(path) == 0 {
					continue
				}
				if _, err := trashItemOK(ctx, q, sc, row.Node, sc.acl.chain(path), ids); err != nil {
					return err
				}
			}
		}
		out, err = countNodes(ctx, q, ids)
		return err
	})
	if err != nil {
		return addon.HistoryCounts{}, err
	}
	return out, nil
}

// The trash's rule lives twice: trashItemAllowed in internal/api (the
// explorer's trash, GET /trash) and trashItemOK here (CountTrash, and
// resolveNode through inTrashOf). A change to one is a change to both.

// trashItemOK applies the trash's rule to a top-level trashed node (its
// parent is live, or it was at the root) whose chain through the folders it
// was in is chain: the viewer would see it where it was, and may change it
// and everything under it. When it holds, the node and its subtree are
// added to ids.
func trashItemOK(ctx context.Context, q *store.Queries, sc spaceCtx, top store.Node, chain access.Chain, ids map[string]bool) (bool, error) {
	if !trashItemSeen(sc.judge, chain) || sc.sp.ReadOnly || !access.Allows(sc.judge.Level(chain), access.Modify) {
		return false, nil
	}
	return visibleSubtree(ctx, q, sc, top, chain, true, ids)
}

// trashItemSeen is the first half of the trash's rule: every node of the
// chain is visible to the viewer.
func trashItemSeen(j Judge, chain access.Chain) bool {
	for i := range chain {
		if !access.CanSee(j.Person, j.Space, chain[i:]) {
			return false
		}
	}
	return true
}

// inTrashOf reports whether the trashed node at the end of path (its
// folders from the root down, then the node) is in the viewer's trash: the
// top-level item it went with, the first trashed node of path, passes the
// trash's rule, which covers the node (everything under the item must be
// the viewer's to change).
func inTrashOf(ctx context.Context, q *store.Queries, sc spaceCtx, path []store.Node) (bool, error) {
	for i, n := range path {
		if n.DeletedAt.Valid {
			return trashItemOK(ctx, q, sc, n, sc.acl.chain(path[:i+1]), map[string]bool{})
		}
	}
	return false, nil
}

// CountAll counts everything Erase would delete (addon.History.CountAll).
func (r *Reader) CountAll(ctx context.Context) (addon.HistoryCounts, error) {
	c, err := r.q.HistoryCountAll(ctx)
	if err != nil {
		return addon.HistoryCounts{}, fmt.Errorf("history: count all: %w", err)
	}
	return addon.HistoryCounts{Versions: c.Versions, Bytes: c.Bytes, Lines: c.Lines}, nil
}

// Usage returns the room the old contents take, as the viewer may see it
// (addon.History.Usage).
func (r *Reader) Usage(ctx context.Context, viewer addon.UserID) (addon.HistoryUsage, error) {
	var out addon.HistoryUsage
	err := r.readTx(ctx, func(q *store.Queries) error {
		p, err := person(ctx, q, viewer)
		if err != nil {
			return err
		}
		rows, err := q.HistoryUsage(ctx)
		if err != nil {
			return fmt.Errorf("history: usage: %w", err)
		}
		if rows, err = effectiveQuotas(ctx, q, rows); err != nil {
			return err
		}
		out.Spaces = []addon.SpaceHistoryUsage{}
		var unquoted int64
		for _, row := range rows {
			if !row.QuotaBytes.Valid {
				unquoted += row.Bytes
			}
			u, ok, err := spaceUsage(ctx, q, p, row)
			if err != nil {
				return err
			}
			if ok {
				out.Spaces = append(out.Spaces, u)
			}
		}
		if !p.IsAdmin {
			return nil
		}
		capBytes, err := r.unquotedCapOf(ctx, q)
		if err != nil {
			return err
		}
		out.UnquotedBytes, out.UnquotedMaxBytes = &unquoted, &capBytes
		return nil
	})
	if err != nil {
		return addon.HistoryUsage{}, err
	}
	return out, nil
}

// spaceUsage is one space's usage as the viewer may see it (UsageView).
func spaceUsage(ctx context.Context, q *store.Queries, p access.Person, row store.HistoryUsageRow) (addon.SpaceHistoryUsage, bool, error) {
	sp, err := q.GetSpace(ctx, row.SpaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return addon.SpaceHistoryUsage{}, false, nil
	}
	if err != nil {
		return addon.SpaceHistoryUsage{}, false, fmt.Errorf("history: get space %d: %w", row.SpaceID, err)
	}
	s := access.Space{Kind: SpaceKind(sp), OwnerID: sp.OwnerID.Int64}
	level, narrowed := access.None, false
	if s.Kind == access.Shared && !p.IsAdmin {
		entries, err := q.ListSpaceRootACL(ctx, sp.ID)
		if err != nil {
			return addon.SpaceHistoryUsage{}, false, fmt.Errorf("history: root access of %d: %w", sp.ID, err)
		}
		level = Judge{Person: p, Space: s}.Level(Chain(nil, newACLIndex(entries).root))
		n, err := q.SpaceNarrowed(ctx, store.SpaceNarrowedParams{SpaceID: sp.ID, DotNames: 0})
		if err != nil {
			return addon.SpaceHistoryUsage{}, false, fmt.Errorf("history: narrowed %d: %w", sp.ID, err)
		}
		narrowed = n
	}
	shown, full := UsageView(p, s, level, narrowed)
	if !shown {
		return addon.SpaceHistoryUsage{}, false, nil
	}
	u := addon.SpaceHistoryUsage{SpaceID: sp.ID, Bytes: row.Bytes}
	if row.QuotaBytes.Valid {
		u.CapBytes = quotaCap(row.QuotaBytes.Int64) // the purge's cap (Keeper.Room)
	}
	if full {
		versions, floor := row.Versions, unix(row.FloorAt)
		u.Versions, u.Floor = &versions, &floor
	}
	return u, true, nil
}

// unquotedCapOf is the cap in force of the spaces without a quota.
func (r *Reader) unquotedCapOf(ctx context.Context, q *store.Queries) (int64, error) {
	if r.unquotedCap != nil {
		return r.unquotedCap(ctx)
	}
	s, err := q.HistorySettings(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("history: settings: %w", err)
	}
	return s.UnquotedMaxBytes, nil
}
