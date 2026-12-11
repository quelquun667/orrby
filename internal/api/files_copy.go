package api

// POST /nodes/copy (#98): a real copy on the server of files and folders,
// with all they hold, into a folder. This file reads the request and makes
// the plan, every check of the route in its order (the first refusal wins,
// nothing is written before the last one); files_copy_run.go writes the
// copy and makes it visible, files_copy_task.go is the files.copy task.
//
// What is copied is what the zip of the same selection would hold (zipTree,
// zipNodeOK): a folder hidden from the caller, and what it holds, is never
// read, copied or counted. A small copy (copySync) is made in the request
// (201); a larger one is a files.copy task followed in the Activity panel
// (202).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
	"github.com/quelquun667/orrby/internal/tasks"
)

const (
	// maxCopyIDs is how many top-level items one request copies: their ids
	// and choices fit in a task's params (tasks.MaxParams).
	maxCopyIDs = 80
	// A copy of at most copySyncFiles files and copySyncBytes bytes is made
	// in the request (coordinator's decision, 2026-12-11).
	copySyncFiles = 100
	copySyncBytes = 128 << 20
	// copySyncTimeout bounds a copy made in the request (the server's
	// WriteTimeout is 60 s); past it, the copy is cleaned and queued.
	copySyncTimeout = 45 * time.Second
	// At most copySyncPerUser copies of one account, and copySyncAll of the
	// server, are made in requests at once; the others are queued.
	copySyncPerUser = 2
	copySyncAll     = 4
	// copyFileWeight is what a file counts at least in a copy's progress.
	copyFileWeight = 64 << 10
	// copyKindName is the kind of a copy's task.
	copyKindName = "files.copy"
)

// maxCopyNodes is how many nodes one request copies at most, the selected
// ones included (as WebDAV's maxOps); tests lower it.
var maxCopyNodes = 20000

var (
	errCopyIDs = &apiError{status: http.StatusBadRequest, code: "bad_request",
		message: "Send between 1 and 80 different ids."}
	errCopyChoice = &apiError{status: http.StatusUnprocessableEntity, code: "validation",
		message: "Each choice is replace or keep_both, for an id of the request.",
		fields:  map[string]string{"onConflict": auth.FieldInvalid}}
	// errInsideSource: the target is a copied folder or under one.
	errInsideSource = &apiError{status: http.StatusUnprocessableEntity, code: "validation",
		message: "A folder cannot be copied into itself.",
		fields:  map[string]string{"parentId": "inside_source"}}
	// errCopyTooLarge: more than maxCopyNodes nodes; writeCopyError adds
	// the limit to the body.
	errCopyTooLarge = &apiError{status: http.StatusUnprocessableEntity, code: "copy_too_large",
		message: "This selection is too large to copy at once: at most 20,000 items. Copy fewer items at once."}
	// errCopyGone: a folder of the copy being made was trashed or deleted
	// meanwhile; the copy stops and its Cleanup removes what it made.
	errCopyGone = &apiError{status: http.StatusConflict, code: "conflict",
		message: "The copy being made was removed."}
)

// copyRequest is the body of POST /nodes/copy (CopyRequest in
// web/src/lib/api/types.ts).
type copyRequest struct {
	IDs        []string          `json:"ids"`
	SpaceID    int64             `json:"spaceId"`
	ParentID   *string           `json:"parentId"`
	OnConflict map[string]string `json:"onConflict"`
}

// copyConflictJSON: a source whose name is taken in the target.
type copyConflictJSON struct {
	SourceID string       `json:"sourceId"`
	Conflict conflictJSON `json:"conflict"` // #96
}

// MarshalJSON names only the name when the item there is hidden from the
// caller (an empty ID): its kind and size are not theirs to read.
func (c copyConflictJSON) MarshalJSON() ([]byte, error) {
	if c.Conflict.ID == "" {
		return json.Marshal(struct {
			SourceID string `json:"sourceId"`
			Conflict struct {
				Name string `json:"name"`
			} `json:"conflict"`
		}{SourceID: c.SourceID, Conflict: struct {
			Name string `json:"name"`
		}{c.Conflict.Name}})
	}
	type plain copyConflictJSON
	return json.Marshal(plain(c))
}

// copyConflictsError is errNameTaken with every source whose name is taken
// and that the request gave no choice for.
type copyConflictsError struct{ conflicts []copyConflictJSON }

func (e *copyConflictsError) Error() string { return errNameTaken.Error() }
func (e *copyConflictsError) Unwrap() error { return errNameTaken }

// ---- Pure decisions ----

// copySync reports whether a copy of files files and bytes bytes is made in
// the request (true) or by a task.
func copySync(files int, bytes int64) bool {
	return files <= copySyncFiles && bytes <= copySyncBytes
}

// checkCopyTarget refuses a target that is one of the sources or under one
// of them: targetPath holds the folders from the space root down to the
// target included.
func checkCopyTarget(sources []store.Node, targetPath []store.Node) error {
	ids := make(map[string]bool, len(sources))
	for _, s := range sources {
		ids[s.ID] = true
	}
	for _, f := range targetPath {
		if ids[f.ID] {
			return errInsideSource
		}
	}
	return nil
}

// copyChoice decides what happens to source whose name is taken in the
// target by taken (nil: free): the source itself is copied beside itself
// ("name (2)") without a question; otherwise the choice asked for it, or
// ask when there is none.
func copyChoice(source store.Node, taken *conflictJSON, asked map[string]string) (choice string, ask bool) {
	switch {
	case taken == nil:
		return "", false
	case taken.ID == source.ID:
		return moveKeepBoth, false
	}
	if c, ok := asked[source.ID]; ok {
		return c, false
	}
	return "", true
}

// copyParams are a copy task's params: the request, choices by index.
type copyParams struct {
	IDs    []string `json:"ids"`
	Space  int64    `json:"space"`
	Parent string   `json:"parent,omitempty"`
	R      []int    `json:"r,omitempty"`
	K      []int    `json:"k,omitempty"`
}

func copyParamsOf(req copyRequest) copyParams {
	p := copyParams{IDs: req.IDs, Space: req.SpaceID}
	if req.ParentID != nil {
		p.Parent = *req.ParentID
	}
	for i, id := range req.IDs {
		switch req.OnConflict[id] {
		case moveReplace:
			p.R = append(p.R, i)
		case moveKeepBoth:
			p.K = append(p.K, i)
		}
	}
	return p
}

// request is the copy the params ask for.
func (p copyParams) request() copyRequest {
	req := copyRequest{IDs: p.IDs, SpaceID: p.Space, OnConflict: map[string]string{}}
	if p.Parent != "" {
		parent := p.Parent
		req.ParentID = &parent
	}
	for _, i := range p.R {
		req.OnConflict[p.IDs[i]] = moveReplace
	}
	for _, i := range p.K {
		req.OnConflict[p.IDs[i]] = moveKeepBoth
	}
	return req
}

// encodeCopyParams writes a task's params, refused over tasks.MaxParams.
func encodeCopyParams(p copyParams) ([]byte, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	if len(b) > tasks.MaxParams {
		return nil, fmt.Errorf("copy params: %d bytes, over %d", len(b), tasks.MaxParams)
	}
	return b, nil
}

// decodeCopyParams reads a task's params, refusing what a request could
// not have sent.
func decodeCopyParams(b []byte) (copyParams, error) {
	var p copyParams
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("copy params: %w", err)
	}
	if checkCopyIDs(p.IDs) != nil {
		return p, errors.New("copy params: ids")
	}
	for _, i := range slices.Concat(p.R, p.K) {
		if i < 0 || i >= len(p.IDs) {
			return p, errors.New("copy params: choice out of range")
		}
	}
	return p, nil
}

// copyProgress is a copy's progress: bytes done over bytes planned, each
// file counting copyFileWeight more (10,000 small files would otherwise
// stay at 0 %), within [0, 1].
func copyProgress(doneBytes, doneFiles, planBytes, planFiles int64) float64 {
	total := planBytes + planFiles*copyFileWeight
	if total <= 0 {
		return 0
	}
	p := float64(doneBytes+doneFiles*copyFileWeight) / float64(total)
	return min(max(p, 0), 1)
}

// checkCopyIDs: 1 to maxCopyIDs ids, none twice.
func checkCopyIDs(ids []string) error {
	if len(ids) == 0 || len(ids) > maxCopyIDs {
		return errCopyIDs
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			return errCopyIDs
		}
		seen[id] = true
	}
	return nil
}

// ---- The plan ----

// copyTop is one selected item and what of it is copied.
type copyTop struct {
	src nodeAccess
	// nodes holds the item first, then the nodes under it that are copied,
	// each after its folder.
	nodes []store.Node
	// mounted: the item is in a mounted space (read from its disk).
	mounted bool
	// choice is "", moveReplace or moveKeepBoth; there is the item a
	// replace puts in the trash.
	choice string
	there  nodeAccess
}

// copyPlan is a copy checked for the caller.
type copyPlan struct {
	target folderAccess
	tops   []copyTop
	files  int
	nodes  int
	bytes  int64
}

// copySource resolves a selected item: 404 when it is not there for the
// caller (hidden, trashed, gone, a file below read), 403 when they see it
// without the right to read it: a folder they may only drop into, listed to
// them (accessFolder finds it) but not readable (accessNode hides every node
// below read). Any other error is returned as it is: a failed read never
// lets a copy through.
func copySource(ctx context.Context, q *store.Queries, user store.User, id string) (nodeAccess, error) {
	na, err := accessNode(ctx, q, user, id)
	if errors.Is(err, errNodeNotFound) {
		if n, gerr := q.GetNode(ctx, id); gerr == nil && n.IsDir && !n.DeletedAt.Valid {
			_, ferr := accessFolder(ctx, q, user, n.SpaceID, id)
			if ferr == nil {
				return na, errForbidden
			}
			if !errors.Is(ferr, errNodeNotFound) {
				return na, ferr
			}
		}
	}
	if err != nil {
		return na, err
	}
	// accessNode hides every node below read already (no test fails without
	// this check, REV98-A M1): it stays as the plain reading of "may copy".
	if !canReadNode(na) {
		return na, errForbidden
	}
	if !na.Node.IsDir && !isMounted(na.Parent.Space) && !na.Node.ObjectKey.Valid {
		return na, errNodeNotFound // an upload not finished: not a file yet
	}
	return na, nil
}

// planCopy runs every check of the route for user, in its order, and
// returns what to copy. atRun (the task) gives a name taken since the
// request the next free one rather than a question.
func (s *Server) planCopy(ctx context.Context, user store.User, req copyRequest, atRun bool) (copyPlan, error) {
	var plan copyPlan
	if err := checkCopyIDs(req.IDs); err != nil {
		return plan, err
	}
	for id, v := range req.OnConflict {
		if !slices.Contains(req.IDs, id) || (v != moveReplace && v != moveKeepBoth) {
			return plan, errCopyChoice
		}
	}
	parent := ""
	if req.ParentID != nil {
		if parent = *req.ParentID; parent == "" {
			return plan, errParentInvalid
		}
	}
	fa, err := accessFolder(ctx, s.q, user, req.SpaceID, parent)
	if errors.Is(err, errNodeNotFound) {
		return plan, errParentInvalid
	}
	if err != nil {
		return plan, err
	}
	plan.target = fa
	selected := make(map[string]bool, len(req.IDs))
	for _, id := range req.IDs {
		selected[id] = true
	}
	srcs := make([]store.Node, 0, len(req.IDs))
	// A source seen but not readable (403) waits for the others: one not
	// there at all (404) comes first in the order of the checks.
	unreadable := false
	for _, id := range req.IDs {
		na, err := copySource(ctx, s.q, user, id)
		if errors.Is(err, errForbidden) {
			unreadable = true
			continue
		}
		if err != nil {
			return plan, err
		}
		srcs = append(srcs, na.Node)
		// An item inside another selected folder is copied with it.
		if slices.ContainsFunc(na.Parent.Path, func(f store.Node) bool { return selected[f.ID] }) {
			continue
		}
		plan.tops = append(plan.tops, copyTop{src: na, mounted: isMounted(na.Parent.Space)})
	}
	if unreadable {
		return plan, errForbidden
	}
	if err := checkCopyTarget(srcs, fa.Path); err != nil {
		return plan, err
	}
	if ae := uploadAllowed(fa); ae != nil {
		return plan, ae
	}
	if isMounted(fa.Space) {
		if _, err := s.mountFor(fa.Space, fa.Level, access.Upload); err != nil {
			return plan, err
		}
	}
	for _, t := range plan.tops {
		if t.mounted {
			if _, err := s.openMount(t.src.Node.SpaceID); err != nil {
				return plan, errSpaceOffline
			}
		}
	}
	if err := s.walkCopy(ctx, &plan); err != nil {
		return plan, err
	}
	return plan, s.copyConflicts(ctx, &plan, req.OnConflict, atRun)
}

// walkCopy fills each top's nodes as zipTree reads them, within one budget
// of maxCopyNodes nodes for the whole request.
func (s *Server) walkCopy(ctx context.Context, plan *copyPlan) error {
	budget := maxCopyNodes + 1 - len(plan.tops)
	if budget <= 0 {
		return errCopyTooLarge
	}
	judges := map[int64]recentJudge{}
	for i := range plan.tops {
		t := &plan.tops[i]
		sp := t.src.Parent.Space
		j, ok := judges[sp.ID]
		if !ok {
			var err error
			if j, err = s.zipJudge(ctx, t.src.Parent.Person, sp); err != nil {
				return err
			}
			judges[sp.ID] = j
		}
		root := zipRoot{Judge: j, Node: t.src.Node, Chain: t.src.Chain, ACL: t.src.Parent.ACL}
		if t.src.Node.IsDir {
			if err := s.zipTree(ctx, sp, &root, &budget); errors.Is(err, errZipTooLarge) {
				return errCopyTooLarge
			} else if err != nil {
				return err
			}
		}
		t.nodes = copyWalk(root)
		for _, n := range t.nodes {
			plan.nodes++
			if !n.IsDir {
				plan.files++
				plan.bytes += max(n.Size, 0)
			}
		}
	}
	return nil
}

// copyWalk orders what zipTree read under r: r.Node first, then each node
// the caller may read (zipNodeOK) after its folder, by name. A folder hidden
// from them is left out with all it holds.
func copyWalk(r zipRoot) []store.Node {
	byParent := map[string][]store.Node{}
	for _, n := range r.Below {
		byParent[n.ParentID.String] = append(byParent[n.ParentID.String], n)
	}
	out := []store.Node{r.Node}
	var walk func(id string, chain access.Chain)
	walk = func(id string, chain access.Chain) {
		kids := byParent[id]
		slices.SortFunc(kids, func(a, b store.Node) int { return strings.Compare(a.Name, b.Name) })
		for _, c := range kids {
			own := append(access.Chain{r.ACL.node(c)}, chain...)
			if !zipNodeOK(r.Judge, c, own) {
				continue
			}
			out = append(out, c)
			if c.IsDir {
				walk(c.ID, own)
			}
		}
	}
	walk(r.Node.ID, r.Chain)
	return out
}

// copyConflicts reads, for each top, the item that holds its name in the
// target, decides its choice (copyChoice), refuses with every source left
// without one (422 name: taken), then checks each "replace".
func (s *Server) copyConflicts(ctx context.Context, plan *copyPlan, asked map[string]string, atRun bool) error {
	if plan.blind() {
		// The caller may not list the target (a drop folder): no name in it
		// is read for them, as an upload with Rename: a name taken gives the
		// next free one at the commit without a word, and "replace" is
		// refused before any name is read (REV98-A, 1 of PR #109).
		for i := range plan.tops {
			t := &plan.tops[i]
			if asked[t.src.Node.ID] == moveReplace {
				return errForbidden
			}
			t.choice = asked[t.src.Node.ID]
		}
		return nil
	}
	var conflicts []copyConflictJSON
	for i := range plan.tops {
		t := &plan.tops[i]
		there, taken, err := s.copyTaken(ctx, plan.target, t.src.Node.Name)
		if err != nil {
			return err
		}
		choice, ask := copyChoice(t.src.Node, taken, asked)
		if ask && atRun {
			choice, ask = moveKeepBoth, false
		}
		if ask {
			conflicts = append(conflicts, copyConflictJSON{SourceID: t.src.Node.ID, Conflict: *taken})
			continue
		}
		t.choice, t.there = choice, there
	}
	if len(conflicts) > 0 {
		return &copyConflictsError{conflicts: conflicts}
	}
	for _, t := range plan.tops {
		if t.choice != moveReplace {
			continue
		}
		if t.there.Node.ID == "" {
			return errForbidden // hidden from the caller: not theirs to trash
		}
		inIt := func(f store.Node) bool { return f.ID == t.there.Node.ID }
		if slices.ContainsFunc(t.src.Parent.Path, inIt) {
			return errReplaceOwnFolder
		}
		if err := canChangeNode(t.there); err != nil {
			return err
		}
	}
	return nil
}

// blind reports whether the caller may not list the target (a drop
// folder): the copy then names nothing it made there, in its answer or in
// its task's result.
func (p copyPlan) blind() bool { return !access.Allows(p.target.Level, access.List) }

// copyTaken reads the item named name in the folder in: nil when the name
// is free; the item when the caller sees it; only its name when hidden.
func (s *Server) copyTaken(ctx context.Context, in folderAccess, name string) (nodeAccess, *conflictJSON, error) {
	there, ok, err := takenBy(ctx, s.q, in, name)
	if err != nil {
		return nodeAccess{}, nil, err
	}
	if ok {
		c := conflictOf(there.Node)
		return there, &c, nil
	}
	parent := ""
	if in.Folder != nil {
		parent = in.Folder.ID
	}
	rows, err := s.q.ChildByName(ctx, store.ChildByNameParams{SpaceID: in.Space.ID, ParentID: nullID(parent), Name: name})
	if err != nil {
		return nodeAccess{}, nil, fmt.Errorf("read %q in %q: %w", name, parent, err)
	}
	if len(rows) == 0 {
		return nodeAccess{}, nil, nil
	}
	return nodeAccess{}, &conflictJSON{Name: name}, nil
}

// ---- The route ----

// copyNodes is POST /nodes/copy.
func (s *Server) copyNodes(w http.ResponseWriter, r *http.Request) {
	var req copyRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := checkCopyIDs(req.IDs); err != nil {
		s.writeCopyError(w, r, err)
		return
	}
	ctx := r.Context()
	sess := currentSession(r)
	user := sess.user
	plan, err := s.planCopy(ctx, user, req, false)
	if err != nil {
		s.writeCopyError(w, r, err)
		return
	}
	if copySync(plan.files, plan.bytes) && plan.nodes <= copyChunk {
		if release, ok := s.takeCopySlot(user.ID); ok {
			nodes, err := s.copyInRequest(ctx, user, plan)
			release()
			switch {
			case err == nil:
				writeJSON(w, http.StatusCreated, map[string]any{"nodes": nodes})
				return
			case !errors.Is(err, context.DeadlineExceeded):
				s.writeCopyError(w, r, err)
				return
			}
			// Too slow for a request: cleaned already, now queued.
		}
	}
	// A task: the room now (its Run reserves it again), then the queue.
	if release, err := s.reserveCopy(ctx, "check:"+uuid.NewString(), user, plan); err != nil {
		s.writeCopyError(w, r, err)
		return
	} else {
		release()
	}
	params, err := encodeCopyParams(copyParamsOf(req))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	t, err := s.tasks.Enqueue(ctx, tasks.Request{Owner: user.ID, Kind: copyKindName, InputNodeID: req.IDs[0],
		Params: params, ByToken: sess.apiToken})
	if err != nil {
		s.writeTaskError(w, r, err)
		return
	}
	// Activity names the copy from now on: what goes where.
	if head := copyHeadOf(plan); s.setCopyHead(ctx, t.ID, head, true) {
		body, _ := json.Marshal(head) //nolint:errchkjson // plain struct
		t.Result = sql.NullString{String: string(body), Valid: true}
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task": s.taskView(ctx, user, t)})
}

// copyInRequest makes a small copy in the request, past the request's end
// (a copy half made is cleaned, never left), within copySyncTimeout.
func (s *Server) copyInRequest(ctx context.Context, user store.User, plan copyPlan) ([]nodeJSON, error) {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), copySyncTimeout)
	defer cancel()
	run := s.newCopyRun(user, plan, uuid.NewString(), 0, nil)
	if err := run.do(cctx); err != nil {
		return nil, err
	}
	return run.topsJSON(), nil
}

// takeCopySlot takes a place for a copy in a request: copySyncPerUser per
// account, copySyncAll for the server, without waiting.
func (s *Server) takeCopySlot(userID int64) (release func(), ok bool) {
	u := &s.uploads
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.copySlotsAll >= copySyncAll || u.copySlots[userID] >= copySyncPerUser {
		return nil, false
	}
	if u.copySlots == nil {
		u.copySlots = map[int64]int{}
	}
	u.copySlots[userID]++
	u.copySlotsAll++
	return func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.copySlotsAll--
		if u.copySlots[userID]--; u.copySlots[userID] <= 0 {
			delete(u.copySlots, userID)
		}
	}, true
}

// writeCopyError answers a refused copy: the conflicts and the limit in
// the body, the storage's state, else as writeTxError.
func (s *Server) writeCopyError(w http.ResponseWriter, r *http.Request, err error) {
	var ce *copyConflictsError
	switch {
	case errors.As(err, &ce):
		writeErrorBody(w, errNameTaken.status, errorDetail{Code: errNameTaken.code, Message: errNameTaken.message,
			Fields: errNameTaken.fields, Conflicts: ce.conflicts})
	case errors.Is(err, errCopyTooLarge):
		writeErrorBody(w, errCopyTooLarge.status, errorDetail{Code: errCopyTooLarge.code,
			Message: errCopyTooLarge.message, Limit: maxCopyNodes})
	case errors.Is(err, storage.ErrUnavailable):
		s.writeTxError(w, r, errStorageUnavailable)
	default:
		s.writeTxError(w, r, err)
	}
}
