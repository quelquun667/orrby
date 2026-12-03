package api

// A team or mounted space whose root is closed to the caller, while a folder
// below it is open to them (#321): the space is listed, and its root and the
// closed folders on the way down (the passages) show only the folders that
// lead somewhere. The decision is access.OutlineOf; this file reads what it
// needs and plugs it in. Writing is refused at the root and in a passage as
// before: every change goes through accessFolder, which answers 404 to a
// level of none.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

// outlineBatch is how many node ids one OutlineNodes reads at most, well
// below SQLite's limit on the parameters of a statement.
const outlineBatch = 500

// spaceOutline is what p browses of sp, whose level at its root is level.
// Only when that level is none does it read anything: first the nodes whose
// own entries grant p something (access.Grants says why the other nodes do
// not matter), by p's own entries only; then the ways down to them, and the
// entries of the nodes on those ways and of the root. A person with no
// grant in the space pays the first, short read only, however many entries
// the space has; GET /spaces and GET /home pay it for every space whose
// root is closed to the caller (review of #336).
func (s *Server) spaceOutline(ctx context.Context, q *store.Queries, p access.Person, sp store.Space, level access.Level) (access.Outline, error) {
	as := spaceRules(sp)
	if level > access.None || as.Kind == access.Personal || p.IsAdmin {
		// Browsing starts at the root as it always has (or not at all).
		return access.Outline{Root: level}, nil
	}
	granted, err := q.ListPersonGrantNodes(ctx, store.ListPersonGrantNodesParams{UserID: p.UserID, GroupIds: p.GroupIDs, SpaceID: sp.ID})
	if err != nil {
		return access.Outline{}, fmt.Errorf("list the grants in space %d: %w", sp.ID, err)
	}
	ids := make([]string, 0, len(granted))
	for _, id := range granted {
		if id.Valid {
			ids = append(ids, id.String)
		}
	}
	if len(ids) == 0 {
		return access.Outline{Root: level}, nil
	}
	byID := map[string]store.Node{}
	for start := 0; start < len(ids); start += outlineBatch {
		rows, err := q.OutlineNodes(ctx, ids[start:min(start+outlineBatch, len(ids))])
		if err != nil {
			return access.Outline{}, fmt.Errorf("ways down space %d: %w", sp.ID, err)
		}
		for _, n := range rows {
			byID[n.ID] = n
		}
	}
	entries, err := q.ListSpaceRootACL(ctx, sp.ID)
	if err != nil {
		return access.Outline{}, fmt.Errorf("list the root entries of space %d: %w", sp.ID, err)
	}
	onWays := make([]sql.NullString, 0, len(byID))
	for id := range byID {
		onWays = append(onWays, sql.NullString{String: id, Valid: true})
	}
	for start := 0; start < len(onWays); start += outlineBatch {
		rows, err := q.ListNodesACL(ctx, store.ListNodesACLParams{SpaceID: sp.ID, Ids: onWays[start:min(start+outlineBatch, len(onWays))]})
		if err != nil {
			return access.Outline{}, fmt.Errorf("access entries on the ways down space %d: %w", sp.ID, err)
		}
		entries = append(entries, rows...)
	}
	ix := newACLIndex(entries)
	root := access.Node{Entries: ix.root, InheritACL: true}
	ways := make([]access.Way, 0, len(ids))
	for _, id := range ids {
		if way, ok := wayDown(byID, ix, sp.ID, id); ok {
			ways = append(ways, way)
		}
	}
	hideDots, err := s.hidesDots(ctx, q, sp)
	if err != nil {
		return access.Outline{}, err
	}
	return access.OutlineOf(p, as, hideDots, root, ways), nil
}

// wayDown is the way from the root of space down to the node id, from the
// nodes read by OutlineNodes; ok is false for a trashed node (its trashed
// ancestors come with it), a node of another space, or a way that is not
// whole.
func wayDown(byID map[string]store.Node, ix aclIndex, space int64, id string) (access.Way, bool) {
	var way access.Way
	for at := id; ; {
		n, found := byID[at]
		if !found || n.SpaceID != space || n.DeletedAt.Valid || len(way) > maxFolderDepth+1 {
			return nil, false
		}
		way = append(way, access.Step{ID: n.ID, Name: n.Name, Dir: n.IsDir, Node: ix.node(n)})
		if !n.ParentID.Valid {
			break
		}
		at = n.ParentID.String
	}
	for i, j := 0, len(way)-1; i < j; i, j = i+1, j-1 {
		way[i], way[j] = way[j], way[i]
	}
	return way, true
}

// hidesDots reports whether sp is a mounted space that does not show the
// names starting with a dot (no mounts row yet: they are not shown, the
// default).
func (s *Server) hidesDots(ctx context.Context, q *store.Queries, sp store.Space) (bool, error) {
	if spaceKind(sp) != access.Mounted {
		return false, nil
	}
	m, err := q.GetMount(ctx, sp.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("get the mounts row of %d: %w", sp.ID, err)
	}
	return err != nil || !m.ShowHidden, nil
}

// spaceListed reports whether sp is listed for p, whose level at its root
// is level (GET /spaces, the spaces of GET /home).
func (s *Server) spaceListed(ctx context.Context, p access.Person, sp store.Space, level access.Level) (bool, error) {
	o, err := s.spaceOutline(ctx, s.q, p, sp, level)
	return o.Listed(), err
}

// accessPassage resolves the root (folderID "") or a passage of a space
// whose root is closed to the user, for a listing of it: the access of
// accessFolder with a level of none, and the outline that picks what the
// listing shows. Anything else is errNodeNotFound, as accessFolder answers.
func (s *Server) accessPassage(ctx context.Context, u store.User, spaceID int64, folderID string) (folderAccess, access.Outline, error) {
	q := s.q
	sp, err := q.GetSpace(ctx, spaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return folderAccess{}, access.Outline{}, errNodeNotFound
	}
	if err != nil {
		return folderAccess{}, access.Outline{}, fmt.Errorf("get space %d: %w", spaceID, err)
	}
	fa := folderAccess{Space: sp}
	if fa.Person, err = personOf(ctx, q, u); err != nil {
		return folderAccess{}, access.Outline{}, err
	}
	level, err := rootLevel(ctx, q, fa.Person, sp)
	if err != nil {
		return folderAccess{}, access.Outline{}, err
	}
	o, err := s.spaceOutline(ctx, q, fa.Person, sp, level)
	if err != nil {
		return folderAccess{}, access.Outline{}, err
	}
	if !o.Passage(folderID) {
		return folderAccess{}, access.Outline{}, errNodeNotFound
	}
	if folderID != "" {
		path, err := q.NodeAncestors(ctx, folderID)
		if err != nil {
			return folderAccess{}, access.Outline{}, fmt.Errorf("ancestors of %s: %w", folderID, err)
		}
		if len(path) == 0 {
			return folderAccess{}, access.Outline{}, errNodeNotFound
		}
		fa.Folder, fa.Path = &path[len(path)-1], path
	}
	entries, err := q.ListSpaceACL(ctx, spaceID)
	if err != nil {
		return folderAccess{}, access.Outline{}, fmt.Errorf("list access entries of space %d: %w", spaceID, err)
	}
	fa.ACL = newACLIndex(entries)
	fa.Chain = fa.ACL.chain(fa.Path)
	fa.Level = access.None
	return fa, o, nil
}

// passageChildren is what a listing of the root or of a passage shows of
// its children: the folders that lead somewhere, never a file.
func passageChildren(o access.Outline, children []store.Node) []store.Node {
	out := make([]store.Node, 0, len(children))
	for _, c := range children {
		if o.Shows(c.ID) {
			out = append(out, c)
		}
	}
	return out
}

// passageJSON is what a passage shows of itself, wherever it is listed (a
// child of the root or of another passage, or the folder of its own
// listing): its id, its name, that it is a folder, and that it is a
// passage. Nothing more than its name in the path of a folder below it
// already told: no dates (in a mounted space they follow the disk, and would
// tell when something changed in a closed folder), no count of what is
// inside, no marks. A folder's size, media type and thumbnail are the same
// for every folder (0, "" and none), so they are sent as they always are.
func passageJSON(n store.Node) nodeJSON {
	j := nodeJSON{ID: n.ID, SpaceID: n.SpaceID, Name: n.Name, IsDir: true, Thumbnail: nodeThumbState(n), Passage: true}
	if n.ParentID.Valid {
		parent := n.ParentID.String
		j.ParentID = &parent
	}
	return j
}
