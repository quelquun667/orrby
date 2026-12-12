package api

// The files routes of web/src/lib/api/types.ts ("Files"): spaces, folder
// listings, new folders, rename and move, the trash and downloads. Who may do
// what is decided by the small pure functions at the end of this file; the
// handlers only call them.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/files"
	"github.com/quelquun667/orrby/internal/quota"
	"github.com/quelquun667/orrby/internal/storage"
)

// filesRoutes registers the files routes of web/src/lib/api/types.ts
// (spaces, nodes, trash, download), behind requireUser.
func (s *Server) filesRoutes(r chi.Router) {
	r.Get("/spaces", s.listSpaces)
	r.Get("/spaces/{id}/children", s.listRoot)
	r.Post("/nodes", s.createFolder)
	r.Get("/nodes/{id}", s.getNode)
	r.Get("/nodes/{id}/children", s.listFolder)
	r.Get("/spaces/{id}/entries", s.listRootEntries)
	r.Get("/nodes/{id}/entries", s.listFolderEntries)
	r.Patch("/nodes/{id}", s.updateNode)
	r.Delete("/nodes/{id}", s.trashNode)
	r.Post("/nodes/{id}/restore", s.restoreNode)
	r.Get("/nodes/{id}/download", s.downloadNode)
	r.Get("/nodes/{id}/content", s.nodeContent)
	r.Get("/nodes/{id}/thumbnail", s.nodeThumbnail)
	r.Get("/trash", s.listTrash)
	r.Delete("/trash", s.emptyTrash)
	r.Delete("/trash/{id}", s.deleteForever)
}

var (
	errForbidden = &apiError{status: http.StatusForbidden, code: "forbidden",
		message: "You are not allowed to do this here."}
	errNotImplemented = &apiError{status: http.StatusNotImplemented, code: "not_implemented",
		message: "Mounted folders cannot be changed or downloaded yet."}
	errParentInvalid = &apiError{status: http.StatusUnprocessableEntity, code: "validation",
		message: "The destination is not a folder this item can go to.",
		fields:  map[string]string{"parentId": auth.FieldInvalid}}
	errTooDeep = &apiError{status: http.StatusUnprocessableEntity, code: "validation",
		message: "Folders cannot go more than 64 levels deep.",
		fields:  map[string]string{"parentId": auth.FieldInvalid}}
	errNameTaken = &apiError{status: http.StatusUnprocessableEntity, code: "validation",
		message: "A file or folder with this name already exists here.",
		fields:  map[string]string{"name": auth.FieldTaken}}
)

// idBatch is how many node ids one UPDATE carries, well under SQLite's limit
// on bound parameters.
const idBatch = 500

// maxFolderDepth is how many folders deep a folder may be (files.MaxFolderDepth).
const maxFolderDepth = files.MaxFolderDepth

// minDownloadRate is the slowest download rate the write deadline of a
// download allows, in bytes per second.
const minDownloadRate = 64 << 10

// ---- JSON forms (web/src/lib/api/types.ts) ----

type spaceJSON struct {
	ID       int64  `json:"id"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	ReadOnly bool   `json:"readOnly"`
	Access   string `json:"access"`
	// UsedBytes is null when the caller reaches only part of the space and
	// the total of what they reach is not known (spaceused.go).
	UsedBytes  *int64 `json:"usedBytes"`
	QuotaBytes *int64 `json:"quotaBytes"`
	// QuotaState is where a personal or a team space stands (#274).
	QuotaState string `json:"quotaState,omitempty"`
	// QuotaUsedBytes is what the quota counts now, the whole space or the
	// whole owner (trash included): the figure the state is read from
	// (#298). Only a caller who reaches the whole space gets it; for anyone
	// else it would tell the size of what they do not see, and when it
	// changes (the state alone gives no more than a range).
	QuotaUsedBytes *int64 `json:"quotaUsedBytes,omitempty"`
	// History is true when the version history records the space (the
	// history addon is on and the space is managed): "Replace" at upload
	// then keeps the file and makes a new version.
	History bool `json:"history"`
	// Scan is set for a mounted space only (phase 3bis, builder B).
	Scan *spaceScanJSON `json:"scan,omitempty"`
}

type pathItemJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Passage: a closed folder on the way down from a closed root (#321).
	// Nothing goes into it: the web offers it as no target of a move.
	Passage bool `json:"passage,omitempty"`
}

type childrenResponse struct {
	Space    spaceJSON      `json:"space"`
	Folder   *nodeJSON      `json:"folder"`
	Path     []pathItemJSON `json:"path"`
	Access   string         `json:"access"`
	Children []nodeJSON     `json:"children"`
}

type nodeResponse struct {
	Node nodeJSON       `json:"node"`
	Path []pathItemJSON `json:"path"`
}

type nodeBody struct {
	Node nodeJSON `json:"node"`
}

type trashItemJSON struct {
	nodeJSON
	DeletedAt string         `json:"deletedAt"`
	SpaceName string         `json:"spaceName"`
	SpaceKind string         `json:"spaceKind"`
	Path      []pathItemJSON `json:"path"`
}

func pathJSON(path []store.Node) []pathItemJSON {
	out := make([]pathItemJSON, len(path))
	for i, n := range path {
		out[i] = pathItemJSON{ID: n.ID, Name: n.Name}
	}
	return out
}

// kindName is a space's kind as the API names it.
func kindName(sp store.Space) string {
	switch spaceKind(sp) {
	case access.Personal:
		return "personal"
	case access.Mounted:
		return "mounted"
	default:
		return "shared"
	}
}

// spaceView describes a space for a caller whose level at its root is level.
// until is how long to wait for a figure that needs a pass over the space
// (spaceUsed); the zero time uses only what is kept.
func (s *Server) spaceView(ctx context.Context, p access.Person, sp store.Space, level access.Level, until time.Time) (spaceJSON, error) {
	q := s.q
	used, err := s.spaceUsed(ctx, p, sp, level, until)
	if err != nil {
		return spaceJSON{}, err
	}
	j := spaceJSON{ID: sp.ID, Kind: kindName(sp), Name: sp.Name, ReadOnly: sp.ReadOnly,
		Access: level.String(), UsedBytes: used}
	recording, err := q.SpaceRecordsHistory(ctx, sp.ID)
	if err != nil {
		return spaceJSON{}, fmt.Errorf("history of space %d: %w", sp.ID, err)
	}
	j.History = recording != 0
	// The effective quota of the space (#274): its owner's, or a team
	// space's own; none for a mounted space.
	if subject := quota.SubjectFor(sp); !subject.None() {
		st, err := quota.Load(ctx, q, subject)
		if err != nil {
			return spaceJSON{}, err
		}
		j.QuotaBytes = st.Limit
		j.QuotaState = string(st.State(st.Used))
		reach, err := s.spaceReach(ctx, p, sp, level)
		if err != nil {
			return spaceJSON{}, err
		}
		if reach == access.ReachAll {
			quotaUsed := st.Used
			j.QuotaUsedBytes = &quotaUsed
		}
	}
	return j, nil
}

// rootLevel is the person's level at the root of a space.
func rootLevel(ctx context.Context, q *store.Queries, p access.Person, sp store.Space) (access.Level, error) {
	entries, err := q.ListSpaceRootACL(ctx, sp.ID)
	if err != nil {
		return access.None, fmt.Errorf("root access of space %d: %w", sp.ID, err)
	}
	return levelIn(p, sp, buildChain(nil, entries)), nil
}

// ---- Resolving nodes ----

// nodeAccess is what a caller may do with one live node.
type nodeAccess struct {
	Node store.Node
	// Parent is the caller's access to the folder the node is in.
	Parent folderAccess
	// Level is the caller's level on the node itself.
	Level access.Level
	// Chain is the node's access chain; Parent.ACL indexes every access
	// entry of its space, for the nodes under it.
	Chain access.Chain
}

// accessNode resolves a live node for the user. It returns errNodeNotFound
// when the node does not exist, is trashed, or is not the user's to see
// (visibleNode).
func accessNode(ctx context.Context, q *store.Queries, u store.User, id string) (nodeAccess, error) {
	n, err := q.GetNode(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nodeAccess{}, errNodeNotFound
	}
	if err != nil {
		return nodeAccess{}, fmt.Errorf("get node %s: %w", id, err)
	}
	if n.DeletedAt.Valid {
		return nodeAccess{}, errNodeNotFound
	}
	fa, err := accessFolder(ctx, q, u, n.SpaceID, n.ParentID.String)
	if err != nil {
		return nodeAccess{}, err
	}
	chain := childChain(n, fa.ACL, fa.Chain)
	level := levelIn(fa.Person, fa.Space, chain)
	if !visibleNode(fa.Person, fa.Space, chain, level) {
		return nodeAccess{}, errNodeNotFound
	}
	return nodeAccess{Node: n, Parent: fa, Level: level, Chain: chain}, nil
}

// trashItem is a top-level item of the caller's trash.
type trashItem struct {
	Node  store.Node
	Space store.Space
	// Parent is the folder it was in; nil at the space root. A top-level
	// item's parent is live.
	Parent *store.Node
	// Path holds the folders it was in, from the space root down.
	Path []store.Node
	// Height is how many folders deep its subtree goes (see folderHeight).
	Height int
}

// accessTrashItem resolves a top-level trash item the user may act on (see
// trashItemAllowed). Anything else, a live node or one inside a trashed
// folder included, is errNodeNotFound.
func accessTrashItem(ctx context.Context, q *store.Queries, u store.User, id string) (trashItem, error) {
	n, err := q.GetNode(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return trashItem{}, errNodeNotFound
	}
	if err != nil {
		return trashItem{}, fmt.Errorf("get node %s: %w", id, err)
	}
	if !n.DeletedAt.Valid {
		return trashItem{}, errNodeNotFound
	}
	sp, err := q.GetSpace(ctx, n.SpaceID)
	if err != nil {
		return trashItem{}, fmt.Errorf("get space %d: %w", n.SpaceID, err)
	}
	p, err := personOf(ctx, q, u)
	if err != nil {
		return trashItem{}, err
	}
	entries, err := q.ListSpaceACL(ctx, sp.ID)
	if err != nil {
		return trashItem{}, fmt.Errorf("list access entries of space %d: %w", sp.ID, err)
	}
	item, ok, err := judgeTrashItem(ctx, q, p, sp, newACLIndex(entries), n)
	if err != nil {
		return trashItem{}, err
	}
	if !ok {
		return trashItem{}, errNodeNotFound
	}
	return item, nil
}

// judgeTrashItem loads what decides whether a trashed node is a top-level
// item of the person's trash: its parent, the folders above it (they are
// live) and what is under it. acl indexes the access entries of sp.
func judgeTrashItem(ctx context.Context, q *store.Queries, p access.Person, sp store.Space, acl aclIndex, n store.Node) (trashItem, bool, error) {
	item := trashItem{Node: n, Space: sp}
	if n.ParentID.Valid {
		path, err := q.NodeAncestors(ctx, n.ParentID.String)
		if err != nil {
			return trashItem{}, false, fmt.Errorf("ancestors of %s: %w", n.ParentID.String, err)
		}
		if len(path) == 0 {
			return trashItem{}, false, fmt.Errorf("parent of %s is missing", n.ID)
		}
		item.Path, item.Parent = path, &path[len(path)-1]
	}
	if !isTopLevelTrash(n, item.Parent) {
		return item, false, nil
	}
	rows, err := q.SubtreeNodes(ctx, n.ID)
	if err != nil {
		return trashItem{}, false, fmt.Errorf("list the subtree of %s: %w", n.ID, err)
	}
	subtree := make([]store.Node, len(rows))
	for i, row := range rows {
		subtree[i] = row.Node
	}
	item.Height = folderHeight(rows)
	chain := childChain(n, acl, acl.chain(item.Path))
	return item, trashItemAllowed(p, sp, chain, subtree, acl), nil
}

// listTrashItems returns the top-level items of the user's trash, in every
// space, newest first within a space.
func listTrashItems(ctx context.Context, q *store.Queries, u store.User) ([]trashItem, []int64, error) {
	spaces, err := q.ListSpaces(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list spaces: %w", err)
	}
	p, err := personOf(ctx, q, u)
	if err != nil {
		return nil, nil, err
	}
	var items []trashItem
	var counts []int64
	for _, sp := range spaces {
		rows, err := q.ListTopTrash(ctx, sp.ID)
		if err != nil {
			return nil, nil, fmt.Errorf("list the trash of space %d: %w", sp.ID, err)
		}
		if len(rows) == 0 {
			continue
		}
		entries, err := q.ListSpaceACL(ctx, sp.ID)
		if err != nil {
			return nil, nil, fmt.Errorf("list access entries of space %d: %w", sp.ID, err)
		}
		acl := newACLIndex(entries)
		for _, row := range rows {
			item, ok, err := judgeTrashItem(ctx, q, p, sp, acl, row.Node)
			if err != nil {
				return nil, nil, err
			}
			if ok {
				items = append(items, item)
				counts = append(counts, row.ChildCount)
			}
		}
	}
	return items, counts, nil
}

// ---- Handlers ----

func (s *Server) listSpaces(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentSession(r).user
	all, err := s.q.ListSpaces(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	p, err := personOf(ctx, s.q, u)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := []spaceJSON{}
	until := s.usedBytesUntil()
	for _, sp := range orderSpaces(all, u.ID) {
		level, err := rootLevel(ctx, s.q, p, sp)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		// Listed when the root or a folder below it is open to them (#321).
		listed, err := s.spaceListed(ctx, p, sp, level)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if !listed {
			continue
		}
		j, err := s.spaceView(ctx, p, sp, level, until)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		j.Scan = s.scanOf(sp)
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, map[string][]spaceJSON{"spaces": out})
}

func (s *Server) listRoot(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		s.writeTxError(w, r, errNodeNotFound)
		return
	}
	s.listChildren(w, r, id, "")
}

func (s *Server) listFolder(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	n, err := s.q.GetNode(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		s.writeTxError(w, r, errNodeNotFound)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.listChildren(w, r, n.SpaceID, id)
}

// listChildren answers a ChildrenResponse for a folder ("" for the root).
func (s *Server) listChildren(w http.ResponseWriter, r *http.Request, spaceID int64, folderID string) {
	ctx := r.Context()
	resp, err := func() (childrenResponse, error) {
		u := currentSession(r).user
		fa, err := accessFolder(ctx, s.q, u, spaceID, folderID)
		// The root or a passage of a space whose root is closed to them
		// shows the way to their folders only (#321).
		var outline *access.Outline
		if errors.Is(err, errNodeNotFound) {
			var o access.Outline
			if fa, o, err = s.accessPassage(ctx, u, spaceID, folderID); err == nil {
				outline = &o
			}
		}
		if err != nil {
			return childrenResponse{}, err
		}
		if outline == nil && !access.Allows(fa.Level, access.List) {
			// A folder addressed by id is unknown below read; a space the
			// caller sees stays visible.
			if folderID != "" {
				return childrenResponse{}, errNodeNotFound
			}
			return childrenResponse{}, errForbidden
		}
		if isMounted(fa.Space) && outline == nil {
			// A folder changed on the disk is scanned before it is listed
			// (decision 3); the listing then comes from the index.
			s.refreshListing(ctx, fa)
		}
		rows, err := s.q.ListChildren(ctx, store.ListChildrenParams{SpaceID: spaceID, ParentID: nullID(folderID)})
		if err != nil {
			return childrenResponse{}, fmt.Errorf("list children of %q: %w", folderID, err)
		}
		inside, err := s.q.ListGrandchildren(ctx, store.ListGrandchildrenParams{SpaceID: spaceID, ParentID: nullID(folderID)})
		if err != nil {
			return childrenResponse{}, fmt.Errorf("list grandchildren of %q: %w", folderID, err)
		}
		byParent := map[string][]store.Node{}
		for _, row := range inside {
			byParent[row.Node.ParentID.String] = append(byParent[row.Node.ParentID.String], row.Node)
		}
		var shown []store.Node
		if outline != nil {
			shown = passageChildren(*outline, rows)
		} else {
			shown = visibleChildren(fa.Person, fa.Space, fa.Chain, rows, fa.ACL)
		}
		children := make([]nodeJSON, len(shown))
		// What the caller marked (a star, a link of theirs) is shown on what
		// they open, never on a passage.
		marks := make([]*nodeJSON, 0, len(children)+1)
		for i, n := range shown {
			if outline != nil && outline.Passage(n.ID) {
				children[i] = passageJSON(n)
				continue
			}
			chain := childChain(n, fa.ACL, fa.Chain)
			count := len(visibleChildren(fa.Person, fa.Space, chain, byParent[n.ID], fa.ACL))
			children[i] = toNodeJSON(n, int64(count))
			marks = append(marks, &children[i])
		}
		level, err := rootLevel(ctx, s.q, fa.Person, fa.Space)
		if err != nil {
			return childrenResponse{}, err
		}
		sp, err := s.spaceView(ctx, fa.Person, fa.Space, level, time.Time{})
		if err != nil {
			return childrenResponse{}, err
		}
		sp.Scan = s.scanOf(fa.Space)
		path := pathJSON(fa.Path)
		// outline stays the one of the listed folder (the root or a
		// passage): a folder open to them is never shown as a passage. The
		// path needs one of its own for a folder below a closed root.
		pathOutline := outline
		if pathOutline == nil && level == access.None && len(path) > 0 {
			// A folder open to them below a closed root: the folders above
			// it are passages.
			o, err := s.spaceOutline(ctx, s.q, fa.Person, fa.Space, level)
			if err != nil {
				return childrenResponse{}, err
			}
			pathOutline = &o
		}
		if pathOutline != nil {
			for i := range path {
				path[i].Passage = pathOutline.Passages[path[i].ID]
			}
		}
		resp := childrenResponse{Space: sp, Path: path, Access: fa.Level.String(), Children: children}
		switch {
		case fa.Folder != nil && outline != nil:
			folder := passageJSON(*fa.Folder)
			resp.Folder = &folder
		case fa.Folder != nil:
			folder := toNodeJSON(*fa.Folder, int64(len(shown)))
			resp.Folder = &folder
			marks = append(marks, resp.Folder)
		}
		if err := markNodes(ctx, s.q, fa.Person.UserID, marks); err != nil {
			return childrenResponse{}, err
		}
		if err := s.markLinked(ctx, fa.Person.UserID, marks); err != nil {
			return childrenResponse{}, err
		}
		return resp, nil
	}()
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) getNode(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	na, err := accessNode(ctx, s.q, currentSession(r).user, chi.URLParam(r, "id"))
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	j, err := nodeWithCount(ctx, s.q, na.Parent, na.Node)
	if err == nil {
		err = s.markLinked(ctx, na.Parent.Person.UserID, []*nodeJSON{&j})
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, nodeResponse{Node: j, Path: pathJSON(na.Parent.Path)})
}

// nodeWithCount converts a live node of the folder parent, counting the
// children of a folder that the caller would see in its listing.
func nodeWithCount(ctx context.Context, q *store.Queries, parent folderAccess, n store.Node) (nodeJSON, error) {
	j, err := nodeCounted(ctx, q, parent, n)
	if err != nil {
		return nodeJSON{}, err
	}
	err = markNodes(ctx, q, parent.Person.UserID, []*nodeJSON{&j})
	return j, err
}

// nodeCounted is nodeWithCount without the star.
func nodeCounted(ctx context.Context, q *store.Queries, parent folderAccess, n store.Node) (nodeJSON, error) {
	if !n.IsDir {
		return toNodeJSON(n, 0), nil
	}
	children, err := q.ListChildren(ctx, store.ListChildrenParams{SpaceID: n.SpaceID, ParentID: nullID(n.ID)})
	if err != nil {
		return nodeJSON{}, fmt.Errorf("list children of %s: %w", n.ID, err)
	}
	entries, err := q.ListSpaceACL(ctx, n.SpaceID)
	if err != nil {
		return nodeJSON{}, fmt.Errorf("list access entries of space %d: %w", n.SpaceID, err)
	}
	acl := newACLIndex(entries)
	count := len(visibleChildren(parent.Person, parent.Space, childChain(n, acl, parent.Chain), children, acl))
	return toNodeJSON(n, int64(count)), nil
}

type createFolderRequest struct {
	SpaceID    int64   `json:"spaceId"`
	ParentID   *string `json:"parentId"`
	Name       string  `json:"name"`
	OnConflict string  `json:"onConflict"`
}

func (s *Server) createFolder(w http.ResponseWriter, r *http.Request) {
	var req createFolderRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	fields := map[string]string{}
	if code := files.ValidateName(req.Name); code != "" {
		fields["name"] = code
	}
	if req.OnConflict != "" && req.OnConflict != "error" && req.OnConflict != "rename" {
		fields["onConflict"] = auth.FieldInvalid
	}
	if len(fields) > 0 {
		writeValidation(w, "Some fields are invalid.", fields)
		return
	}
	u := currentSession(r).user
	var node store.Node
	// Not cancelled with the request: in a mounted space the disk may have
	// changed already, and the index must follow it (context.WithoutCancel).
	err := s.withTx(context.WithoutCancel(r.Context()), func(q *store.Queries) error {
		ctx := context.WithoutCancel(r.Context())
		fa, err := accessFolder(ctx, q, u, req.SpaceID, derefID(req.ParentID))
		if err != nil {
			return err
		}
		if err := canChange(fa.Space, fa.Level); err != nil {
			return err
		}
		if err := checkDepth(len(fa.Path), 1); err != nil {
			return err
		}
		nn := newNode{
			SpaceID: req.SpaceID, ParentID: derefID(req.ParentID), Name: req.Name, IsDir: true,
			Rename: req.OnConflict == "rename", UserID: u.ID, Now: s.now(),
		}
		if isMounted(fa.Space) {
			node, err = s.mkdirMounted(ctx, q, fa, nn)
			return err
		}
		node, err = createNode(ctx, q, nn)
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, nodeBody{Node: toNodeJSON(node, 0)})
}

// optionalID is a JSON field that may be absent, null or a string.
type optionalID struct {
	Set bool
	ID  string // "" for null
}

func (o *optionalID) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.ID = ""
		return nil
	}
	return json.Unmarshal(b, &o.ID)
}

type updateNodeRequest struct {
	Name     *string    `json:"name"`
	ParentID optionalID `json:"parentId"`
	// OnConflict is what a move does when its name is taken in the target
	// folder: "" or "error" refuses, "replace" or "keep_both"
	// (files_move_conflict.go, #96).
	OnConflict string `json:"onConflict"`
	// ReplaceID, with "replace" only, is the id of the item the refusal
	// named (errorDetail.Conflict): another item there now answers 409
	// conflict_changed. Without it, "replace" trashes whatever holds the
	// name.
	ReplaceID string `json:"replaceId"`
}

func (s *Server) updateNode(w http.ResponseWriter, r *http.Request) {
	var req updateNodeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Name != nil {
		if code := files.ValidateName(*req.Name); code != "" {
			writeValidation(w, "Some fields are invalid.", map[string]string{"name": code})
			return
		}
	}
	switch req.OnConflict {
	case "", "error", moveReplace, moveKeepBoth:
	default:
		writeValidation(w, "Some fields are invalid.", map[string]string{"onConflict": auth.FieldInvalid})
		return
	}
	if req.ReplaceID != "" && req.OnConflict != moveReplace {
		s.writeTxError(w, r, errReplaceIDAlone)
		return
	}
	u := currentSession(r).user
	var out nodeJSON
	// replaced: an item went to the trash for "replace", in a transaction
	// that committed; failed: the move itself did not happen then (a mounted
	// space whose disk refused it and kept the replaced item in its trash).
	replaced := false
	var failed error
	// In a mounted space the disk does not roll back with the transaction
	// (#105): back moves the item back, untrash brings back the item a
	// "replace" sent to .trash, in that order, when it does not commit.
	var back, untrash func(context.Context)
	// Not cancelled with the request: in a mounted space the disk may have
	// changed already, and the index must follow it (context.WithoutCancel).
	err := s.withTx(context.WithoutCancel(r.Context()), func(q *store.Queries) error {
		ctx := context.WithoutCancel(r.Context())
		replaced, failed, back, untrash = false, nil, nil, nil
		na, err := accessNode(ctx, q, u, chi.URLParam(r, "id"))
		if err != nil {
			return err
		}
		if err := canChangeNode(na); err != nil {
			return err
		}
		n := na.Node
		name, parent := n.Name, n.ParentID.String
		if req.Name != nil {
			name = *req.Name
		}
		if req.ParentID.Set {
			parent = req.ParentID.ID
		}
		renamed, moved := name != n.Name, parent != n.ParentID.String
		choose := req.OnConflict == moveReplace || req.OnConflict == moveKeepBoth
		if choose && !moved {
			return errConflictNotMove
		}
		now := s.now()
		in := na.Parent
		if moved {
			target, err := checkTarget(ctx, q, u, n, parent)
			if err != nil {
				return err
			}
			in = target
			_, height, err := liveSubtree(ctx, q, na)
			if err != nil {
				return err
			}
			if err := checkDepth(len(target.Path), height); err != nil {
				return err
			}
		}
		if renamed || moved {
			names, err := q.ListChildNames(ctx, store.ListChildNamesParams{SpaceID: n.SpaceID, ParentID: nullID(parent)})
			if err != nil {
				return fmt.Errorf("list names in %q: %w", parent, err)
			}
			var there *nodeAccess // the item "replace" trashes
			if slices.Contains(names, name) {
				switch {
				case moved && req.OnConflict == moveKeepBoth:
					name = files.UniqueName(name, n.IsDir, func(s string) bool { return slices.Contains(names, s) })
					renamed = name != n.Name
				case moved && req.OnConflict == moveReplace:
					t, err := replaceTarget(ctx, q, na, in, name, req.ReplaceID)
					if err != nil {
						return err
					}
					there = &t
				default:
					return nameTaken(ctx, q, in, name)
				}
			}
			// Everything that can refuse comes before the trash of "replace",
			// which a mounted space does on the disk at once (#96).
			// A rename may not give a file a type its place refuses
			// (a.txt to a.exe, #274).
			if renamed && !n.IsDir {
				if err := s.checkFileType(ctx, q, na.Parent.Space, name); err != nil {
					return err
				}
			}
			mounted := isMounted(na.Parent.Space)
			if mounted {
				if _, err := s.checkPlaceMounted(ctx, q, na, in, name); err != nil {
					return err
				}
			}
			if there != nil {
				if untrash, err = s.trashLive(ctx, q, *there, u.ID, now); err != nil {
					return err
				}
				replaced = true
			}
			if mounted {
				if back, err = s.placeMounted(ctx, q, na, in, name, moved); err != nil {
					// Nothing moved on the disk (placeMounted moved it back);
					// untrashMounted brings the replaced item back now.
					if there != nil && !s.untrashMounted(ctx, q, *there) {
						// The replaced item stays in the trash, on the disk
						// as in the index; the move does not happen. untrash
						// stays: it tries again if this does not commit.
						failed = err
						return nil
					}
					untrash = nil
					return err
				}
			}
			updated, err := q.UpdateNodePlace(ctx, store.UpdateNodePlaceParams{Name: name, ParentID: nullID(parent), ID: n.ID})
			if err != nil {
				return fmt.Errorf("update node %s: %w", n.ID, err)
			}
			if renamed {
				err := recordEvent(ctx, q, nodeEvent{Node: updated, Type: "rename",
					OldName: sql.NullString{String: n.Name, Valid: true}, UserID: u.ID, At: now})
				if err != nil {
					return err
				}
			}
			if moved {
				err := recordEvent(ctx, q, nodeEvent{Node: updated, Type: "move",
					OldParentID: n.ParentID, UserID: u.ID, At: now})
				if err != nil {
					return err
				}
			}
			n = updated
		}
		out, err = nodeWithCount(ctx, q, in, n)
		return err
	})
	if err != nil {
		ctx := context.WithoutCancel(r.Context())
		if back != nil {
			back(ctx)
		}
		if untrash != nil {
			untrash(ctx)
		}
	}
	if err == nil && replaced {
		s.storageMemo.forget(u.ID) // after the commit, as trashNode does
	}
	if err == nil {
		err = failed
	}
	if err == nil {
		err = s.markLinked(r.Context(), u.ID, []*nodeJSON{&out})
	}
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, nodeBody{Node: out})
}

// checkTarget checks the folder a node moves to ("" for the space root): a
// live folder of the same space the user sees, outside the node, where they
// may change things. It returns the caller's access to it.
func checkTarget(ctx context.Context, q *store.Queries, u store.User, n store.Node, parent string) (folderAccess, error) {
	if parent != "" {
		target, err := q.GetNode(ctx, parent)
		if errors.Is(err, sql.ErrNoRows) {
			return folderAccess{}, errParentInvalid
		}
		if err != nil {
			return folderAccess{}, fmt.Errorf("get node %s: %w", parent, err)
		}
		if target.SpaceID != n.SpaceID {
			return folderAccess{}, errParentInvalid
		}
	}
	fa, err := accessFolder(ctx, q, u, n.SpaceID, parent)
	if errors.Is(err, errNodeNotFound) {
		return folderAccess{}, errParentInvalid
	}
	if err != nil {
		return folderAccess{}, err
	}
	if err := checkMoveTarget(n, fa.Path); err != nil {
		return folderAccess{}, err
	}
	return fa, canChange(fa.Space, fa.Level)
}

func (s *Server) trashNode(w http.ResponseWriter, r *http.Request) {
	u := currentSession(r).user
	// In a mounted space the disk does not roll back with the transaction
	// (#111): back brings the item back from .trash when it does not commit.
	var back func(context.Context)
	// Not cancelled with the request: in a mounted space the disk may have
	// changed already, and the index must follow it (context.WithoutCancel).
	err := s.withTx(context.WithoutCancel(r.Context()), func(q *store.Queries) error {
		ctx := context.WithoutCancel(r.Context())
		back = nil
		na, err := accessNode(ctx, q, u, chi.URLParam(r, "id"))
		if err != nil {
			return err
		}
		if err := canChangeNode(na); err != nil {
			return err
		}
		back, err = s.trashLive(ctx, q, na, u.ID, s.now())
		return err
	})
	if err != nil {
		if back != nil {
			back(context.WithoutCancel(r.Context()))
		}
		s.writeTxError(w, r, err)
		return
	}
	s.storageMemo.forget(u.ID) // the Storage page trashes, then reads its numbers again
	w.WriteHeader(http.StatusNoContent)
}

// trashLive puts a live node and every live node under it in the trash as
// one batch, in the caller's transaction, once liveSubtree has checked that
// the caller may change each of them: DELETE /nodes/{id}, and "replace" in a
// move (replaceTarget) or a copy. The caller checked canChangeNode.
//
// In a mounted space it returns what brings the item back from .trash on
// the disk, for the caller to run when its transaction does not commit
// (#111); when a step of its own fails after the disk, it runs it itself.
func (s *Server) trashLive(ctx context.Context, q *store.Queries, na nodeAccess, userID int64, now time.Time) (func(context.Context), error) {
	sub, _, err := liveSubtree(ctx, q, na)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(sub))
	for i, n := range sub {
		ids[i] = n.ID
	}
	batch := uuid.NewString()
	err = setDeletedAt(ctx, q, ids, sql.NullInt64{Int64: now.Unix(), Valid: true},
		sql.NullString{String: batch, Valid: true})
	if err != nil {
		return nil, err
	}
	var back func(context.Context)
	if isMounted(na.Parent.Space) {
		if back, err = s.trashMounted(ctx, q, na, batch); err != nil {
			return nil, err
		}
	}
	if err := recordEvent(ctx, q, nodeEvent{Node: na.Node, Type: "delete", UserID: userID, At: now}); err != nil {
		if back != nil {
			back(ctx)
		}
		return nil, err
	}
	return back, nil
}

// liveSubtree returns a live node and the live nodes under it, parents
// first, once it has checked that the caller may change every one of them:
// a node below can cut inheritance and give them less (403). It also returns
// the height of the whole subtree, trashed nodes included (folderHeight).
func liveSubtree(ctx context.Context, q *store.Queries, na nodeAccess) ([]store.Node, int, error) {
	rows, err := q.SubtreeNodes(ctx, na.Node.ID)
	if err != nil {
		return nil, 0, fmt.Errorf("list the subtree of %s: %w", na.Node.ID, err)
	}
	nodes := make([]store.Node, 0, len(rows))
	for _, row := range rows {
		// What was trashed under a live folder stays out: it is trashed with
		// everything under it.
		if !row.Node.DeletedAt.Valid {
			nodes = append(nodes, row.Node)
		}
	}
	if err := canChangeSubtree(na.Parent.Person, na.Parent.Space, nodes, na.Chain, na.Parent.ACL); err != nil {
		return nil, 0, err
	}
	return nodes, folderHeight(rows), nil
}

// setDeletedAt stamps the nodes with a time and a trash batch, or clears
// both with NULLs, in batches of ids.
func setDeletedAt(ctx context.Context, q *store.Queries, ids []string, at sql.NullInt64, trashBatch sql.NullString) error {
	for batch := range slices.Chunk(ids, idBatch) {
		params := store.SetDeletedAtParams{DeletedAt: at, TrashBatch: trashBatch, Ids: batch}
		if _, err := q.SetDeletedAt(ctx, params); err != nil {
			return fmt.Errorf("set deleted_at of %d nodes: %w", len(batch), err)
		}
	}
	return nil
}

// restoreBody is RestoreNodeResponse: the restored node, and how many files
// of a folder stayed in the trash, their type refused in the space now.
type restoreBody struct {
	Node        nodeJSON `json:"node"`
	KeptInTrash int      `json:"keptInTrash,omitempty"`
}

// typeRefused returns, among the trashed nodes ids, the files whose type a
// rule of sp refuses now (quota.FileTypeAllowed), read once for them all.
func typeRefused(ctx context.Context, q *store.Queries, sp store.Space, ids []string) (map[string]struct{}, error) {
	rules, err := quota.LoadRules(ctx, q)
	if err != nil || len(rules) == 0 || len(ids) == 0 {
		return nil, err
	}
	place, err := quota.PlaceOf(ctx, q, sp)
	if err != nil {
		return nil, err
	}
	refused := map[string]struct{}{}
	for batch := range slices.Chunk(ids, idBatch) {
		nodes, err := q.ListNodesByID(ctx, batch)
		if err != nil {
			return nil, fmt.Errorf("read %d trashed nodes: %w", len(batch), err)
		}
		for _, n := range nodes {
			if ok, _ := quota.FileTypeAllowed(rules, n.Name, quota.MimeFromName(n.Name), place); !n.IsDir && !ok {
				refused[n.ID] = struct{}{}
			}
		}
	}
	return refused, nil
}

func (s *Server) restoreNode(w http.ResponseWriter, r *http.Request) {
	u := currentSession(r).user
	var out nodeJSON
	var kept int
	var undo *restoreUndo
	// Not cancelled with the request: in a mounted space the disk may have
	// changed already, and the index must follow it (context.WithoutCancel).
	err := s.withTx(context.WithoutCancel(r.Context()), func(q *store.Queries) error {
		ctx := context.WithoutCancel(r.Context())
		item, err := accessTrashItem(ctx, q, u, chi.URLParam(r, "id"))
		if err != nil {
			return err
		}
		n := item.Node
		target := restoreTarget(item.Parent)
		fa, err := accessFolder(ctx, q, u, n.SpaceID, target)
		if err != nil {
			return err
		}
		if err := canChange(fa.Space, fa.Level); err != nil {
			return err
		}
		if err := checkDepth(len(fa.Path), item.Height); err != nil {
			return err
		}
		names, err := q.ListChildNames(ctx, store.ListChildNamesParams{SpaceID: n.SpaceID, ParentID: nullID(target)})
		if err != nil {
			return fmt.Errorf("list names in %q: %w", target, err)
		}
		name := files.UniqueName(n.Name, n.IsDir, func(s string) bool { return slices.Contains(names, s) })
		// A file whose type a rule of the space refuses now stays in the
		// trash, as the restore from the history leaves it there (#359).
		if !n.IsDir {
			if err := s.checkFileType(ctx, q, fa.Space, name); err != nil {
				return err
			}
		}
		below, err := q.TrashedWithIDs(ctx, store.TrashedWithIDsParams{ID: nullID(n.ID), TrashBatch: n.TrashBatch})
		if err != nil {
			return fmt.Errorf("list what was trashed with %s: %w", n.ID, err)
		}
		// In a folder, those files stay in the trash and the rest comes
		// out; a mounted space's folder comes back on the disk as one, so
		// it stays in the trash whole.
		refused, err := typeRefused(ctx, q, fa.Space, below)
		if err != nil {
			return err
		}
		if len(refused) > 0 && isMounted(fa.Space) {
			return errFileTypeBlocked
		}
		below = slices.DeleteFunc(below, func(id string) bool { _, ok := refused[id]; return ok })
		kept = len(refused)
		if isMounted(fa.Space) {
			// undo puts the item back in its .trash when the transaction
			// below does not commit: the disk moved first (#112).
			if name, undo, err = s.restoreMounted(ctx, q, fa, n, target); err != nil {
				return err
			}
		}
		if err := setDeletedAt(ctx, q, below, sql.NullInt64{}, sql.NullString{}); err != nil {
			return err
		}
		restored, err := q.RestoreNode(ctx, store.RestoreNodeParams{ParentID: nullID(target), Name: name, ID: n.ID})
		if err != nil {
			return fmt.Errorf("restore node %s: %w", n.ID, err)
		}
		e := nodeEvent{Node: restored, Type: "restore", UserID: u.ID, At: s.now()}
		if restored.ParentID != n.ParentID {
			e.OldParentID = n.ParentID
		}
		if name != n.Name {
			e.OldName = sql.NullString{String: n.Name, Valid: true}
		}
		if err := recordEvent(ctx, q, e); err != nil {
			return err
		}
		out, err = nodeWithCount(ctx, q, fa, restored)
		return err
	})
	if err != nil {
		// The transaction did not commit: the item goes back to the .trash
		// it came from, so the index and the disk still agree (#112).
		s.undoRestore(r.Context(), undo)
	}
	if err == nil {
		err = s.markLinked(r.Context(), u.ID, []*nodeJSON{&out})
	}
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	s.storageMemo.forget(u.ID) // an undone trash from the Storage page
	writeJSON(w, http.StatusOK, restoreBody{Node: out, KeptInTrash: kept})
}

func (s *Server) listTrash(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	items, err := func() ([]trashItemJSON, error) {
		trash, counts, err := listTrashItems(ctx, s.q, currentSession(r).user)
		if err != nil {
			return nil, err
		}
		items := make([]trashItemJSON, len(trash))
		marks := make([]*nodeJSON, len(trash))
		for i, it := range trash {
			items[i] = trashItemJSON{
				nodeJSON:  toNodeJSON(it.Node, counts[i]),
				DeletedAt: isoTime(it.Node.DeletedAt.Int64),
				SpaceName: it.Space.Name,
				SpaceKind: kindName(it.Space),
				Path:      pathJSON(it.Path),
			}
			marks[i] = &items[i].nodeJSON
		}
		if err := markNodes(ctx, s.q, currentSession(r).user.ID, marks); err != nil {
			return nil, err
		}
		if err := s.markLinked(ctx, currentSession(r).user.ID, marks); err != nil {
			return nil, err
		}
		// Each space's items are newest first; merge them. ISO times in UTC
		// sort as strings.
		slices.SortStableFunc(items, func(a, b trashItemJSON) int { return strings.Compare(b.DeletedAt, a.DeletedAt) })
		return items, nil
	}()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]trashItemJSON{"items": items})
}

func (s *Server) deleteForever(w http.ResponseWriter, r *http.Request) {
	u := currentSession(r).user
	ctx := context.WithoutCancel(r.Context())
	id := chi.URLParam(r, "id")
	// A big folder first goes in short transactions of its own (shrinkTree),
	// once the caller is known to be allowed; the transaction below deletes
	// what is left.
	keys, err := s.shrinkTrashItem(ctx, u, id, func(n store.Node) bool { return n.DeletedAt.Valid })
	if err != nil {
		// What the chunks deleted is gone for good, its blobs with it.
		s.deleteQueuedBlobs(ctx, keys)
		s.writeTxError(w, r, err)
		return
	}
	var rest []string
	err = s.purgeTx(ctx, func(q *store.Queries) (*purge, error) {
		item, err := accessTrashItem(ctx, q, u, id)
		if err != nil {
			return nil, err
		}
		ms, err := s.purgeTarget(item.Space, item.Node)
		if err != nil {
			return nil, err
		}
		if rest, err = deleteTree(ctx, q, item.Node.ID, s.now()); err != nil {
			return nil, err
		}
		return setAside(ctx, ms, item.Node)
	})
	if err != nil {
		s.deleteQueuedBlobs(ctx, keys) // not rest: its transaction was rolled back
		s.writeTxError(w, r, err)
		return
	}
	s.deleteQueuedBlobs(r.Context(), append(keys, rest...))
	w.WriteHeader(http.StatusNoContent)
}

// emptyTrash deletes the caller's trash items one short transaction each, so
// a large trash does not hold the database for long. It does not wait for a
// storage that does not answer: the objects are queued with their nodes.
func (s *Server) emptyTrash(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentSession(r).user
	items, _, err := listTrashItems(ctx, s.q, u)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var keys []string
	defer func() { s.deleteQueuedBlobs(ctx, keys) }()
	defer s.storageMemo.forget(u.ID) // the trash line of the Storage page
	// Each item's transaction is not cancelled with the request (the disk
	// may have changed already); the loop stops between items.
	dctx := context.WithoutCancel(ctx)
	for _, it := range items {
		if ctx.Err() != nil {
			return
		}
		k, err := s.shrinkTrashItem(dctx, u, it.Node.ID, func(n store.Node) bool { return n.DeletedAt.Valid })
		if err != nil && !errors.Is(err, errNodeNotFound) {
			keys = append(keys, k...)
			s.writeTxError(w, r, err)
			return
		}
		var rest []string
		err = s.purgeTx(dctx, func(q *store.Queries) (*purge, error) {
			// Judged again: it may have been restored or deleted meanwhile.
			item, err := accessTrashItem(dctx, q, u, it.Node.ID)
			if errors.Is(err, errNodeNotFound) {
				return nil, nil //nolint:nilnil // nothing left to delete
			}
			if err != nil {
				return nil, err
			}
			ms, err := s.purgeTarget(item.Space, item.Node)
			if err != nil {
				// An offline or read-only mounted space keeps its trash
				// until it can be written again.
				return nil, skipUnwritable(err)
			}
			if rest, err = deleteTree(dctx, q, item.Node.ID, s.now()); err != nil {
				return nil, err
			}
			return setAside(dctx, ms, item.Node)
		})
		keys = append(keys, k...) // what the chunks deleted is gone for good
		if err != nil {
			s.writeTxError(w, r, err)
			return
		}
		keys = append(keys, rest...)
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteTree deletes a node and everything under it, queues the delete of
// their blobs (pending_blob_deletes) and returns their keys, to delete once
// the transaction is committed. It deletes from the deepest nodes up, in
// batches, so that the cascade of each delete stays shallow even in a tree
// deeper than SQLite's limit on nested cascades.
func deleteTree(ctx context.Context, q *store.Queries, id string, now time.Time) ([]string, error) {
	keys, err := q.SubtreeBlobKeys(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("list the blobs under %s: %w", id, err)
	}
	if err := queueBlobDeletes(ctx, q, keys, now); err != nil {
		return nil, fmt.Errorf("queue the blobs under %s: %w", id, err)
	}
	rows, err := q.SubtreeNodes(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("list the subtree of %s: %w", id, err)
	}
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[len(rows)-1-i] = row.Node.ID
	}
	for batch := range slices.Chunk(ids, idBatch) {
		if _, err := q.DeleteNodes(ctx, batch); err != nil {
			return nil, fmt.Errorf("delete %d nodes under %s: %w", len(batch), id, err)
		}
	}
	return keys, nil
}

// PurgeTrash deletes, in every space, what was trashed more than olderThan
// ago, with its blobs.
func (s *Server) PurgeTrash(ctx context.Context, olderThan time.Duration) {
	// The team spaces deleted 30 days ago go too (#272).
	s.purgeDeletedTeamSpaces(ctx)
	before := sql.NullInt64{Int64: s.now().Add(-olderThan).Unix(), Valid: true}
	ids, err := s.q.ListPurgeableTrash(ctx, before)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.Error("purge the trash: list old trash", "error", err.Error())
		}
		return
	}
	// One short transaction per item: an item that fails does not keep the
	// others, and uploads do not wait on the whole purge.
	var keys []string
	var items int
	for _, id := range ids {
		k := s.shrinkPurgeable(ctx, id, before.Int64)
		keys = append(keys, k...) // what the chunks deleted is gone for good
		var rest []string
		deleted := false
		err := s.purgeTx(ctx, func(q *store.Queries) (*purge, error) {
			n, err := q.GetNode(ctx, id)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, nil //nolint:nilnil // deleted meanwhile
			}
			if err != nil {
				return nil, fmt.Errorf("get node %s: %w", id, err)
			}
			if !purgeable(n, before.Int64) {
				return nil, nil //nolint:nilnil // restored meanwhile
			}
			// A deleted team space's trash waits (ListPurgeableTrash, #272).
			sp, err := q.GetSpace(ctx, n.SpaceID)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, nil //nolint:nilnil // its team space was deleted meanwhile
			}
			if err != nil {
				return nil, fmt.Errorf("get space %d: %w", n.SpaceID, err)
			}
			ms, err := s.purgeTarget(sp, n)
			if err != nil {
				return nil, skipUnwritable(err)
			}
			if rest, err = deleteTree(ctx, q, id, s.now()); err != nil {
				return nil, err
			}
			p, err := setAside(ctx, ms, n)
			deleted = err == nil
			return p, err
		})
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			s.logger.Error("purge the trash", "node", id, "error", err.Error())
			continue
		}
		if deleted {
			items++
		}
		keys = append(keys, rest...)
		if ctx.Err() != nil {
			break
		}
	}
	s.deleteQueuedBlobs(ctx, keys)
	if items > 0 {
		s.logger.Info("purged the trash", "items", items, "blobs", len(keys))
	}
}

// PurgeTrashEvery runs PurgeTrash now and then every interval, until ctx is
// done.
func (s *Server) PurgeTrashEvery(ctx context.Context, every, olderThan time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		s.PurgeTrash(ctx, olderThan)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) downloadNode(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	na, err := accessNode(ctx, s.q, currentSession(r).user, chi.URLParam(r, "id"))
	if err == nil {
		err = checkDownload(na)
	}
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	n := na.Node
	if isMounted(na.Parent.Space) {
		s.serveFile(w, r, n, func() (io.ReadSeekCloser, error) { return s.openMounted(ctx, na) })
		return
	}
	s.serveFile(w, r, n, func() (io.ReadSeekCloser, error) { return s.openBlob(ctx, n) })
}

// openBlob opens the blob of a file of a managed space.
func (s *Server) openBlob(ctx context.Context, n store.Node) (io.ReadSeekCloser, error) {
	obj, err := s.storage.Open(ctx, n.ObjectKey.String)
	if errors.Is(err, storage.ErrNotFound) {
		s.logger.ErrorContext(ctx, "blob missing", slog.String("node", n.ID), slog.String("key", n.ObjectKey.String))
		return nil, errNodeNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("open blob of %s: %w", n.ID, err)
	}
	return obj, nil
}

// serveFile answers a download of the file n, opened by open.
func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, n store.Node, open func() (io.ReadSeekCloser, error)) {
	s.serveFileAs(w, r, n, open, fileHeaders{
		ContentType: "application/octet-stream", Disposition: contentDisposition(n.Name), CSP: "sandbox",
	})
}

// fileHeaders are the headers that say how a browser takes a file.
type fileHeaders struct {
	ContentType, Disposition, CSP string
	// CacheControl replaces "private, no-cache" when set (a share link's
	// answers are no-store).
	CacheControl string
	// BeforeSend, when set, runs once the file is open and before anything
	// is sent; its error is the answer (a share link counts a download
	// there: sharelinks_public.go).
	BeforeSend func() error
}

// serveFileAs answers the file n, opened by open, with Range, as fh says;
// always with nosniff.
func (s *Server) serveFileAs(w http.ResponseWriter, r *http.Request, n store.Node, open func() (io.ReadSeekCloser, error), fh fileHeaders) {
	ctx := r.Context()
	obj, err := open()
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	defer func() { _ = obj.Close() }()
	if fh.BeforeSend != nil {
		if err := fh.BeforeSend(); err != nil {
			s.writeTxError(w, r, err)
			return
		}
	}

	h := w.Header()
	h.Set("Content-Type", fh.ContentType)
	h.Set("Content-Disposition", fh.Disposition)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", fh.CSP)
	// A file's URL stays the same when it changes: never kept by a shared
	// cache, and checked again (Last-Modified) before each reuse.
	h.Set("Cache-Control", cmp.Or(fh.CacheControl, "private, no-cache"))
	// The server's WriteTimeout would cut a large download short.
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(downloadDeadline(time.Now(), n.Size)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		s.logger.WarnContext(ctx, "extend the download deadline", slog.String("error", err.Error()))
	}
	// Several ranges would be answered as multipart/byteranges, not as the
	// type set above: serve the whole file instead.
	if strings.Contains(r.Header.Get("Range"), ",") {
		r.Header.Del("Range")
	}
	if fh.CacheControl != "" {
		w = keepCacheControl(w, fh.CacheControl)
	}
	http.ServeContent(w, r, "", time.Unix(n.UpdatedAt, 0), obj)
}

// keepCacheControl wraps w so that an error answer of http.ServeContent (a
// 416, a 412) keeps the Cache-Control it was given: the standard library
// drops that header from its error answers, and a share link's answers are
// never kept (no-store).
func keepCacheControl(w http.ResponseWriter, value string) http.ResponseWriter {
	return &cacheControlKeeper{ResponseWriter: w, value: value}
}

type cacheControlKeeper struct {
	http.ResponseWriter
	value string
}

func (k *cacheControlKeeper) WriteHeader(code int) {
	if code >= http.StatusBadRequest {
		k.Header().Set("Cache-Control", k.value)
	}
	k.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the real writer.
func (k *cacheControlKeeper) Unwrap() http.ResponseWriter { return k.ResponseWriter }

// ---- Decisions (pure, tested on their own) ----

// spaceRules is a space as the access rules see it.
func spaceRules(sp store.Space) access.Space {
	return access.Space{Kind: spaceKind(sp), OwnerID: sp.OwnerID.Int64}
}

// levelIn is the person's level on the first node of chain, Read at most in
// a read-only space.
func levelIn(p access.Person, sp store.Space, chain access.Chain) access.Level {
	level := access.Effective(p, spaceRules(sp), chain)
	if sp.ReadOnly && level > access.Read {
		level = access.Read
	}
	return level
}

// visibleNode reports whether a node the person reached through a visible
// folder is theirs to address by id: not hidden from them, and read on it.
// Below read (a drop box), a node is as unknown as one that does not exist.
func visibleNode(p access.Person, sp store.Space, chain access.Chain, level access.Level) bool {
	return access.Allows(level, access.View) && access.CanSee(p, spaceRules(sp), chain)
}

// childChain is a node's access chain: its own entries and flags, then the
// chain of the folder it is in. acl indexes the entries of the node's space;
// callers build it once, out of their loops over nodes (#339).
func childChain(n store.Node, acl aclIndex, parent access.Chain) access.Chain {
	return append(access.Chain{acl.node(n)}, parent...)
}

// visibleChildren returns the children of a folder that a listing of it
// shows the person: none below read on the folder, and not those hidden from
// them. folderChain is the folder's chain; acl indexes the entries of its
// space.
func visibleChildren(p access.Person, sp store.Space, folderChain access.Chain, children []store.Node, acl aclIndex) []store.Node {
	if !access.Allows(levelIn(p, sp, folderChain), access.List) {
		return nil
	}
	out := make([]store.Node, 0, len(children))
	for _, c := range children {
		if access.CanSee(p, spaceRules(sp), childChain(c, acl, folderChain)) {
			out = append(out, c)
		}
	}
	return out
}

// canChange decides whether a caller with level in a folder of sp may
// change things there (create, rename, move, trash, restore): 403 below
// write (a read-only space caps everyone at read).
func canChange(sp store.Space, level access.Level) error {
	if sp.ReadOnly || !access.Allows(level, access.Modify) {
		return errForbidden
	}
	return nil
}

// canChangeNode decides whether the caller may rename, move or trash a node:
// they may change things in its folder and on the node itself, which can cut
// inheritance and give them less.
func canChangeNode(na nodeAccess) error {
	if err := canChange(na.Parent.Space, na.Parent.Level); err != nil {
		return err
	}
	return canChange(na.Parent.Space, na.Level)
}

// canChangeSubtree decides whether the person may change every node of a
// subtree of sp: nodes holds the top node first and every other one after its
// parent; topChain is the top node's chain; acl indexes the entries of sp. A
// node whose parent is not in nodes is skipped.
func canChangeSubtree(p access.Person, sp store.Space, nodes []store.Node, topChain access.Chain, acl aclIndex) error {
	chains := make(map[string]access.Chain, len(nodes))
	for i, n := range nodes {
		chain := topChain
		if i > 0 {
			parent, ok := chains[n.ParentID.String]
			if !ok {
				continue
			}
			chain = childChain(n, acl, parent)
		}
		chains[n.ID] = chain
		if err := canChange(sp, levelIn(p, sp, chain)); err != nil {
			return err
		}
	}
	return nil
}

// checkMoveTarget refuses to move a node into itself or one of its
// subfolders. targetPath holds the target's folders from the space root
// down, the target included.
func checkMoveTarget(n store.Node, targetPath []store.Node) error {
	for _, f := range targetPath {
		if f.ID == n.ID {
			return errParentInvalid
		}
	}
	return nil
}

// trashItemAllowed decides whether a top-level trashed node is in the
// person's trash, which lets them restore it and delete it for good: they
// would see it where it was, and may change it and everything under it.
// chain is the node's chain through the folders it was in; subtree holds the
// node first and every node under it after its parent; acl indexes the
// entries of sp.
func trashItemAllowed(p access.Person, sp store.Space, chain access.Chain, subtree []store.Node, acl aclIndex) bool {
	return visibleAlong(p, spaceRules(sp), chain) && canChangeSubtree(p, sp, subtree, chain, acl) == nil
}

// purgeable reports whether a node listed by ListPurgeableTrash is still to
// purge: trashed before the time (it may have been restored since).
func purgeable(n store.Node, before int64) bool {
	return n.DeletedAt.Valid && n.DeletedAt.Int64 < before
}

// folderHeight is how many folders deep a subtree goes: 0 for a file, 1 for a
// folder holding no folder. rows are SubtreeNodes rows.
func folderHeight(rows []store.SubtreeNodesRow) int {
	height := 0
	for _, row := range rows {
		if row.Node.IsDir {
			height = max(height, int(row.Depth)+1)
		}
	}
	return height
}

// checkDepth refuses to put a subtree height folders deep (folderHeight)
// into a folder parentDepth deep (0 for the space root) when its folders
// would go deeper than maxFolderDepth.
func checkDepth(parentDepth, height int) error {
	if parentDepth+height > maxFolderDepth {
		return errTooDeep
	}
	return nil
}

// isTopLevelTrash reports whether a node is an item of the trash on its own:
// trashed, at the space root or in a live folder. parent is nil at the root.
func isTopLevelTrash(n store.Node, parent *store.Node) bool {
	return n.DeletedAt.Valid && (parent == nil || !parent.DeletedAt.Valid)
}

// restoreTarget is the folder a top-level trash item goes back to: the one
// it was in if it is still live, otherwise the space root ("").
func restoreTarget(parent *store.Node) string {
	if parent == nil || parent.DeletedAt.Valid {
		return ""
	}
	return parent.ID
}

// checkDownload decides whether a resolved node can be downloaded: a file
// (404 for a folder), with view rights (403), stored as a blob or in a
// mounted space (501 for a managed file without a blob).
func checkDownload(na nodeAccess) error {
	switch {
	case na.Node.IsDir:
		return errNodeNotFound
	case !access.Allows(na.Level, access.View):
		return errForbidden
	case !na.Node.ObjectKey.Valid && !isMounted(na.Parent.Space):
		return errNotImplemented
	}
	return nil
}

// orderSpaces puts the user's personal space first and keeps the order of
// the others.
func orderSpaces(spaces []store.Space, userID int64) []store.Space {
	out := slices.Clone(spaces)
	slices.SortStableFunc(out, func(a, b store.Space) int {
		aMine := spaceKind(a) == access.Personal && a.OwnerID.Int64 == userID
		bMine := spaceKind(b) == access.Personal && b.OwnerID.Int64 == userID
		switch {
		case aMine && !bMine:
			return -1
		case bMine && !aMine:
			return 1
		}
		return 0
	})
	return out
}

// contentDisposition is the Content-Disposition of a download: attachment,
// with the name in RFC 5987 form and an ASCII fallback for old clients.
func contentDisposition(name string) string {
	return disposition("attachment", name)
}

// disposition is a Content-Disposition of kind (attachment or inline) for
// the file name.
func disposition(kind, name string) string {
	var fallback, encoded strings.Builder
	for _, r := range name {
		if r >= 0x20 && r < 0x7f && r != '"' && r != '\\' && r != '%' {
			fallback.WriteRune(r)
		} else {
			fallback.WriteByte('_')
		}
	}
	for i := range len(name) {
		c := name[i]
		if isAttrChar(c) {
			encoded.WriteByte(c)
		} else {
			fmt.Fprintf(&encoded, "%%%02X", c)
		}
	}
	return kind + `; filename="` + fallback.String() + `"; filename*=UTF-8''` + encoded.String()
}

// isAttrChar reports whether c may appear unescaped in an RFC 5987 value.
func isAttrChar(c byte) bool {
	switch {
	case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		return true
	}
	return strings.IndexByte("!#$&+-.^_`|~", c) >= 0
}

// downloadDeadline is when the download of size bytes started at now must
// be written by: a minute, plus the time to send it at minDownloadRate,
// within a week.
func downloadDeadline(now time.Time, size int64) time.Time {
	const most = 7 * 24 * time.Hour
	secs := size / minDownloadRate
	if secs > int64(most/time.Second) {
		return now.Add(time.Minute + most)
	}
	return now.Add(time.Minute + time.Duration(secs)*time.Second)
}

// nullID is a node id for a nullable column, "" being NULL (the space root).
func nullID(id string) sql.NullString {
	return sql.NullString{String: id, Valid: id != ""}
}

func derefID(id *string) string {
	if id == nil {
		return ""
	}
	return *id
}
