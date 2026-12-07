package api

// Links between addon objects and files or folders (#123): the core side of
// the addons' Host.Links, GET /nodes/{id}/links and the linkedByMe badge of
// listed nodes. Who sees what is decided by the pure rules of
// internal/access/links.go; this file reads node_links, resolves access as
// the file routes do, and asks the addons about their own objects.

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

const (
	// linkAddonTimeout is the time each addon gets to say which linked
	// objects a person may see; slower, it is listed as unavailable.
	linkAddonTimeout = 500 * time.Millisecond
	// linksPerAddonMax bounds the objects of one addon asked about for one
	// node. The person's own links come first, so links made by others
	// never push theirs out.
	linksPerAddonMax = 1000
	// linksBatch is how many node ids one LinksMadeAmong query takes, well
	// under SQLite's limit of variables.
	linksBatch = 500
	// linkObjectIDMax bounds an object id, in bytes.
	linkObjectIDMax = 256
	// linksPerObjectMax bounds the links of one object to nodes that still
	// exist: ObjectLinks costs a few queries per such link. Witnesses of
	// deleted nodes cost none and are not counted.
	linksPerObjectMax = 1000
	// linkCallsMax bounds the LinkedObjects calls of one addon still
	// running, across requests. A call that outlives its 500 ms keeps its
	// goroutine until the addon returns; past this many, the addon is not
	// asked and is unavailable until some return.
	linkCallsMax = 32
)

// ErrLinkNotFound: the node does not exist or the person may not read it
// (the two are never told apart). The addon host answers addon.ErrNotFound.
var ErrLinkNotFound = errors.New("link: no such node")

// ErrTooManyLinks: the object already has linksPerObjectMax links to
// nodes that still exist. The addon host answers addon.ErrTooManyLinks.
var ErrTooManyLinks = errors.New("link: too many links for one object")

// LinkTarget is an added addon whose objects link to files and folders
// (addon.LinkTarget as the core sees it).
type LinkTarget interface {
	// LinkedObjects returns, among objectIDs, the objects viewer may see,
	// keyed by object id; the others are left out.
	LinkedObjects(ctx context.Context, viewer int64, objectIDs []string) (map[string]LinkedObject, error)
}

// LinkedObject is a linked object as its addon shows it.
type LinkedObject struct {
	Title string
	// Path is the web app route that opens it; empty, or not a clean path
	// under /a/<addon>/, it is /a/<addon>/<object id>.
	Path string
	// Mine: viewer owns the object.
	Mine bool
}

// LinkingAddon is an added addon that links; Target is nil while it is in
// error.
type LinkingAddon struct {
	ID     string
	Target LinkTarget
}

// AddonLinks is implemented by the addon registry next to AddonRoutes
// (*addonhost.Registry).
type AddonLinks interface {
	// Linking lists the added addons that link, in the order of the
	// registry (the order of GET /auth/me).
	Linking() []LinkingAddon
}

func (s *Server) linkingAddons() []LinkingAddon {
	if s.linking == nil {
		return nil
	}
	return s.linking()
}

// ---- GET /nodes/{id}/links ----

type linkedItemJSON struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Path  string `json:"path"`
}

type linkGroupJSON struct {
	Addon string           `json:"addon"`
	Items []linkedItemJSON `json:"items"`
}

// nodeLinksResponse is NodeLinksResponse of types.ts.
type nodeLinksResponse struct {
	Groups      []linkGroupJSON `json:"groups"`
	Unavailable []string        `json:"unavailable"`
}

// nodeLinks: GET /nodes/{id}/links (NodeLinksResponse): read on the live
// node, 404 otherwise.
func (s *Server) nodeLinks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentSession(r).user
	na, err := accessNode(ctx, s.q, u, chi.URLParam(r, "id"))
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	// accessNode already refuses a node below read (visibleNode): kept so
	// that linksOn never runs on a node the caller may not read.
	readable := access.Allows(na.Level, access.View)
	if !readable {
		s.writeTxError(w, r, errNodeNotFound)
		return
	}
	resp, err := s.linksOn(ctx, u.ID, na.Node.ID, readable)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// linksOn lists the objects linked to a node that viewer may see, one group
// per added addon that links. Every running addon is asked, even about no
// object, so that a slow addon is unavailable whether or not someone linked
// something: the answer never depends on links viewer may not see.
func (s *Server) linksOn(ctx context.Context, viewer int64, nodeID string, readable bool) (nodeLinksResponse, error) {
	resp := nodeLinksResponse{Groups: []linkGroupJSON{}, Unavailable: []string{}}
	addons, err := s.openLinking(ctx, viewer, s.linkingAddons())
	if err != nil {
		return resp, err
	}
	if len(addons) == 0 {
		return resp, nil
	}
	rows, err := s.q.LinksOfNode(ctx, nullID(nodeID))
	if err != nil {
		return resp, fmt.Errorf("links of %s: %w", nodeID, err)
	}
	byAddon := map[string][]store.LinksOfNodeRow{}
	for _, row := range rows {
		byAddon[row.AddonID] = append(byAddon[row.AddonID], row)
	}
	ids := map[string][]string{}
	for id, list := range byAddon {
		mine := func(row store.LinksOfNodeRow) int {
			if row.CreatedBy.Valid && row.CreatedBy.Int64 == viewer {
				return 0
			}
			return 1
		}
		slices.SortStableFunc(list, func(a, b store.LinksOfNodeRow) int { return mine(a) - mine(b) })
		list = list[:min(len(list), linksPerAddonMax)]
		slices.SortFunc(list, func(a, b store.LinksOfNodeRow) int { return cmp.Compare(a.ID, b.ID) })
		byAddon[id] = list
		for _, row := range list {
			ids[id] = append(ids[id], row.ObjectID)
		}
	}
	answers := s.askLinked(ctx, viewer, addons, ids)
	for _, a := range addons {
		ans := answers[a.ID]
		if !ans.ok {
			resp.Unavailable = append(resp.Unavailable, a.ID)
			continue
		}
		items := []linkedItemJSON{}
		for _, row := range byAddon[a.ID] {
			obj, visible := ans.objects[row.ObjectID]
			if !access.ShowLinkedObject(readable, visible) {
				continue
			}
			items = append(items, linkedItemJSON{ID: row.ObjectID, Title: obj.Title, Path: linkPath(a.ID, row.ObjectID, obj.Path)})
		}
		resp.Groups = append(resp.Groups, linkGroupJSON{Addon: a.ID, Items: items})
	}
	return resp, nil
}

// linkPath is the route that opens a linked object: the addon's own when
// it is a clean path under /a/<addon>/, /a/<addon>/<object id> otherwise.
func linkPath(addonID, objectID, p string) string {
	prefix := "/a/" + addonID + "/"
	if len(p) > len(prefix) && strings.HasPrefix(p, prefix) && path.Clean(p) == p {
		return p
	}
	return prefix + url.PathEscape(objectID)
}

// linkAnswer is an addon's answer about its linked objects; ok is false when
// it is in error, failed, panicked or did not answer in time.
type linkAnswer struct {
	objects map[string]LinkedObject
	ok      bool
}

// openLinking keeps the addons of list the account may use (#78), in their
// order, on the rules read once: the links of an addon closed to viewer are
// neither shown nor asked about, and it is not listed as unavailable, even
// on a file someone else shares with them.
func (s *Server) openLinking(ctx context.Context, viewer int64, list []LinkingAddon) ([]LinkingAddon, error) {
	if len(list) == 0 {
		return list, nil
	}
	gate, err := s.addonGateFor(ctx, viewer)
	if err != nil {
		return nil, err
	}
	out := make([]LinkingAddon, 0, len(list))
	for _, a := range list {
		ok, err := gate.allowed(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, a)
		}
	}
	return out, nil
}

// askLinked asks each addon about its object ids (ids[addon id]), all at
// the same time, waiting linkAddonTimeout at most; an addon left out of
// ids is asked about no object.
func (s *Server) askLinked(ctx context.Context, viewer int64, addons []LinkingAddon, ids map[string][]string) map[string]linkAnswer {
	ctx, cancel := context.WithTimeout(ctx, linkAddonTimeout)
	defer cancel()
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		out = make(map[string]linkAnswer, len(addons))
	)
	for _, a := range addons {
		if a.Target == nil {
			continue // in error: not ok
		}
		calls := s.linkCallsOf(a.ID)
		if calls.Add(1) > linkCallsMax {
			calls.Add(-1)
			continue // too many calls still running: not ok
		}
		answer := make(chan linkAnswer, 1) // never blocks a late addon
		list := ids[a.ID]
		if list == nil {
			list = []string{}
		}
		go func() {
			defer calls.Add(-1)
			defer func() {
				if v := recover(); v != nil {
					s.logger.Error("addon links panicked", "addon", a.ID, "panic", v)
					answer <- linkAnswer{}
				}
			}()
			got, err := a.Target.LinkedObjects(ctx, viewer, list)
			if err != nil {
				s.logger.Warn("addon links failed", "addon", a.ID, "err", err)
			}
			answer <- linkAnswer{objects: got, ok: err == nil}
		}()
		wg.Go(func() {
			var got linkAnswer
			select {
			case got = <-answer:
			case <-ctx.Done():
			}
			mu.Lock()
			out[a.ID] = got
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}

// linkCallsOf is the count of the addon's LinkedObjects calls still
// running.
func (s *Server) linkCallsOf(addonID string) *atomic.Int32 {
	c, _ := s.linkCalls.LoadOrStore(addonID, new(atomic.Int32))
	return c.(*atomic.Int32)
}

// ---- linkedByMe on listed nodes ----

// markLinked sets LinkedByMe on the nodes of a listing where viewer linked
// an object they own and see (access.LinkedByMe). The nodes are ones viewer
// may read. It costs one query per linksBatch nodes, and a question to an
// addon only when viewer linked one of its objects to a listed node; an
// addon that does not answer in time leaves its badges off.
func (s *Server) markLinked(ctx context.Context, viewer int64, nodes []*nodeJSON) error {
	var running []LinkingAddon
	for _, a := range s.linkingAddons() {
		if a.Target != nil {
			running = append(running, a)
		}
	}
	if len(nodes) == 0 || len(running) == 0 {
		return nil
	}
	ids := make([]sql.NullString, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, nullID(n.ID))
	}
	var made []store.LinksMadeAmongRow
	for start := 0; start < len(ids); start += linksBatch {
		got, err := s.q.LinksMadeAmong(ctx, store.LinksMadeAmongParams{
			UserID: sql.NullInt64{Int64: viewer, Valid: true}, Ids: ids[start:min(start+linksBatch, len(ids))],
		})
		if err != nil {
			return fmt.Errorf("links made by %d: %w", viewer, err)
		}
		made = append(made, got...)
	}
	if len(made) == 0 {
		return nil
	}
	// Only now, when viewer linked something here: the rules cost a read
	// that most listings never need (#78).
	running, err := s.openLinking(ctx, viewer, running)
	if err != nil {
		return err
	}
	objects := map[string][]string{}
	for _, m := range made {
		if !slices.Contains(objects[m.AddonID], m.ObjectID) {
			objects[m.AddonID] = append(objects[m.AddonID], m.ObjectID)
		}
	}
	asked := slices.DeleteFunc(running, func(a LinkingAddon) bool { return objects[a.ID] == nil })
	answers := s.askLinked(ctx, viewer, asked, objects)
	marked := map[string]bool{}
	for _, m := range made {
		ans := answers[m.AddonID]
		obj, visible := ans.objects[m.ObjectID]
		if ans.ok && access.LinkedByMe(true, visible, obj.Mine, true) {
			marked[m.NodeID.String] = true
		}
	}
	for _, n := range nodes {
		n.LinkedByMe = marked[n.ID]
	}
	return nil
}

// markLinkedRecent is markLinked for recent files.
func (s *Server) markLinkedRecent(ctx context.Context, viewer int64, items []recentJSON) error {
	marks := make([]*nodeJSON, len(items))
	for i := range items {
		marks[i] = &items[i].nodeJSON
	}
	return s.markLinked(ctx, viewer, marks)
}

// ---- The addons' Host.Links ----

// LinkView is a link of an object as one person may see it
// (addon.LinkedNode): NodeID, Name, Path and IsDir only when Sight is live
// or trashed.
type LinkView struct {
	LinkID int64
	Sight  access.LinkSight
	NodeID string
	Name   string
	// Path is the node's path from its space root ("/Projects/a.txt").
	Path  string
	IsDir bool
}

// readableNode resolves a live node the user may read, with the rules of
// the file routes (NodeLevel); ok is false otherwise.
func (s *Server) readableNode(ctx context.Context, userID int64, nodeID string) (store.Node, bool, error) {
	n, level, ok, err := s.NodeLevel(ctx, userID, nodeID)
	if err != nil || !ok {
		return store.Node{}, false, err
	}
	return n, access.Allows(level, access.View), nil
}

// LinkNode links an addon's object to a node on behalf of by, who must be
// able to read the live node (ErrLinkNotFound otherwise). Linking twice is a
// no-op. The addon checked that by may see the object.
func (s *Server) LinkNode(ctx context.Context, addonID string, by int64, objectID, nodeID string) error {
	if objectID == "" || len(objectID) > linkObjectIDMax || !utf8.ValidString(objectID) {
		return fmt.Errorf("link: invalid object id %q", objectID)
	}
	n, ok, err := s.readableNode(ctx, by, nodeID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrLinkNotFound
	}
	// Checked after the read check, so that the answer never tells about a
	// node by refused. Two links made at the same time may both pass: the
	// bound is about the cost of ObjectLinks, not exact.
	count, err := s.q.LiveLinksOfObject(ctx, store.LiveLinksOfObjectParams{
		NodeID: nullID(n.ID), AddonID: addonID, ObjectID: objectID,
	})
	if err != nil {
		return fmt.Errorf("links of %s/%s: %w", addonID, objectID, err)
	}
	if count.ToNode > 0 {
		return nil // already linked
	}
	if count.Live >= linksPerObjectMax {
		return ErrTooManyLinks
	}
	err = s.q.InsertNodeLink(ctx, store.InsertNodeLinkParams{
		AddonID: addonID, ObjectID: objectID, NodeID: nullID(n.ID), SpaceID: n.SpaceID,
		CreatedBy: sql.NullInt64{Int64: by, Valid: true}, CreatedAt: s.now().Unix(),
	})
	if err != nil {
		return fmt.Errorf("link %s/%s to %s: %w", addonID, objectID, n.ID, err)
	}
	return nil
}

// UnlinkNode removes the link with that id only when it belongs to the addon
// and to that object: the id may come from a client, and the addon may not
// have checked it. Any other link, or none, is left alone without error.
func (s *Server) UnlinkNode(ctx context.Context, addonID, objectID string, linkID int64) error {
	if _, err := s.q.DeleteNodeLink(ctx, store.DeleteNodeLinkParams{ID: linkID, AddonID: addonID, ObjectID: objectID}); err != nil {
		return fmt.Errorf("unlink %d of %s/%s: %w", linkID, addonID, objectID, err)
	}
	return nil
}

// UnlinkObject removes every link of an addon's object, witnesses of
// deleted nodes included.
func (s *Server) UnlinkObject(ctx context.Context, addonID, objectID string) error {
	if _, err := s.q.DeleteObjectLinks(ctx, store.DeleteObjectLinksParams{AddonID: addonID, ObjectID: objectID}); err != nil {
		return fmt.Errorf("unlink %s/%s: %w", addonID, objectID, err)
	}
	return nil
}

// UnlinkObjectIn removes the links of an addon's object inside tx, a
// transaction the addon began on the database: they go with the object's
// own row or not at all.
func (s *Server) UnlinkObjectIn(ctx context.Context, tx *sql.Tx, addonID, objectID string) error {
	if _, err := s.q.WithTx(tx).DeleteObjectLinks(ctx, store.DeleteObjectLinksParams{AddonID: addonID, ObjectID: objectID}); err != nil {
		return fmt.Errorf("unlink %s/%s: %w", addonID, objectID, err)
	}
	return nil
}

// NodeObjects returns the ids of the addon's objects linked to a live node
// viewer may read (ErrLinkNotFound otherwise), oldest link first. The addon
// then keeps the objects viewer may see.
func (s *Server) NodeObjects(ctx context.Context, addonID string, viewer int64, nodeID string) ([]string, error) {
	n, ok, err := s.readableNode(ctx, viewer, nodeID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrLinkNotFound
	}
	ids, err := s.q.ObjectsOfNode(ctx, store.ObjectsOfNodeParams{AddonID: addonID, NodeID: nullID(n.ID)})
	if err != nil {
		return nil, fmt.Errorf("objects of %s linked to %s: %w", addonID, n.ID, err)
	}
	return ids, nil
}

// ObjectLinks returns the links of an addon's object as viewer may see them
// (access.SightOfLink), oldest first. A viewer who no longer exists or is
// disabled sees every link unavailable.
func (s *Server) ObjectLinks(ctx context.Context, addonID string, viewer int64, objectID string) ([]LinkView, error) {
	got, err := s.ObjectsLinks(ctx, addonID, viewer, []string{objectID})
	if err != nil {
		return nil, err
	}
	return got[objectID], nil
}

// ObjectsLinks is ObjectLinks for several objects at once (a page of a list):
// the viewer is read once, and an object with no link has an empty entry.
func (s *Server) ObjectsLinks(ctx context.Context, addonID string, viewer int64, objectIDs []string) (map[string][]LinkView, error) {
	out := make(map[string][]LinkView, len(objectIDs))
	var (
		u      store.User
		active bool
		loaded bool
	)
	for _, objectID := range objectIDs {
		rows, err := s.q.LinksOfObject(ctx, store.LinksOfObjectParams{AddonID: addonID, ObjectID: objectID})
		if err != nil {
			return nil, fmt.Errorf("links of %s/%s: %w", addonID, objectID, err)
		}
		out[objectID] = []LinkView{}
		if len(rows) == 0 {
			continue
		}
		if !loaded {
			var err error
			u, err = s.q.GetUserByID(ctx, viewer)
			u = RequestPerson(ctx, u)
			active = err == nil && !u.Disabled
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("get user %d: %w", viewer, err)
			}
			loaded = true
		}
		for _, row := range rows {
			v, err := s.linkView(ctx, u, active, row)
			if err != nil {
				return nil, err
			}
			out[objectID] = append(out[objectID], v)
		}
	}
	return out, nil
}

// linkView decides one link of ObjectLinks.
func (s *Server) linkView(ctx context.Context, u store.User, active bool, row store.LinksOfObjectRow) (LinkView, error) {
	v := LinkView{LinkID: row.ID}
	madeIt := active && row.CreatedBy.Valid && row.CreatedBy.Int64 == u.ID
	state := access.LinkNodeGone
	var n store.Node
	if row.NodeID.Valid {
		got, err := s.q.GetNode(ctx, row.NodeID.String)
		switch {
		case err == nil:
			n, state = got, access.LinkNodeLive
			if n.DeletedAt.Valid {
				state = access.LinkNodeTrashed
			}
		case !errors.Is(err, sql.ErrNoRows): // deleted meanwhile: gone
			return v, fmt.Errorf("get node %s: %w", row.NodeID.String, err)
		}
	}
	readable := false
	if active && state != access.LinkNodeGone {
		var err error
		if readable, err = s.readableFor(ctx, u, n); err != nil {
			return v, err
		}
	}
	v.Sight = access.SightOfLink(state, readable, madeIt)
	if v.Sight != access.SightLive && v.Sight != access.SightTrashed {
		return v, nil
	}
	ancestors, err := s.q.NodeAncestors(ctx, n.ID)
	if err != nil {
		return v, fmt.Errorf("ancestors of %s: %w", n.ID, err)
	}
	names := make([]string, len(ancestors))
	for i, a := range ancestors {
		names[i] = a.Name
	}
	v.NodeID, v.Name, v.IsDir, v.Path = n.ID, n.Name, n.IsDir, "/"+strings.Join(names, "/")
	return v, nil
}

// readableFor reports whether u may read the node where it is: a live node
// as the file routes decide (Read or more); a trashed node when it is in
// u's trash, or under a folder that is (the top-level item decides, as for
// a restore).
func (s *Server) readableFor(ctx context.Context, u store.User, n store.Node) (bool, error) {
	if !n.DeletedAt.Valid {
		na, err := accessNode(ctx, s.q, u, n.ID)
		if errors.Is(err, errNodeNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !access.Allows(na.Level, access.View) {
			return false, nil
		}
		return s.nameShownAlong(ctx, na)
	}
	ancestors, err := s.q.NodeAncestors(ctx, n.ID)
	if err != nil {
		return false, fmt.Errorf("ancestors of %s: %w", n.ID, err)
	}
	for _, a := range ancestors { // from the space root down: the first trashed one is the item
		if !a.DeletedAt.Valid {
			continue
		}
		_, err := accessTrashItem(ctx, s.q, u, a.ID)
		if errors.Is(err, errNodeNotFound) {
			return false, nil
		}
		return err == nil, err
	}
	return false, nil
}

// nameJudge is the judge of names (nameShown) of the space sp: only a
// mounted space that does not show hidden names hides any.
func (s *Server) nameJudge(ctx context.Context, sp store.Space) (recentJudge, error) {
	if spaceKind(sp) != access.Mounted {
		return recentJudge{}, nil
	}
	j := recentJudge{Mounted: true}
	m, err := s.q.GetMount(ctx, sp.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return recentJudge{}, fmt.Errorf("get the mounts row of %d: %w", sp.ID, err)
	}
	j.ShowHidden = err == nil && m.ShowHidden
	return j, nil
}

// nameShownAlong applies to a link the rule that browsing and Recents apply
// to a path (nameShown): in a mounted space that does not show hidden names,
// a node whose own name or whose folders' names start with a dot is not
// there for the viewer, however the access entries read.
func (s *Server) nameShownAlong(ctx context.Context, na nodeAccess) (bool, error) {
	j, err := s.nameJudge(ctx, na.Parent.Space)
	if err != nil || !j.Mounted {
		return true, err
	}
	if !nameShown(j, na.Node.Name) {
		return false, nil
	}
	for _, f := range na.Parent.Path {
		if !nameShown(j, f.Name) {
			return false, nil
		}
	}
	return true, nil
}
