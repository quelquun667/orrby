package api

// A move into a folder where its name is taken (#96). PATCH /nodes/{id}
// with a new parentId and no onConflict refuses as before (422 validation,
// name: taken); the refusal now also names the item already there
// (errorDetail.Conflict) when the folder's listing shows it, so that the
// web app can ask "Replace, Keep both or Skip" without a second read, which
// could see another folder than the refusal did. Asked again with
// onConflict:
//
//   - "replace" trashes the item already there, a folder with everything
//     under it, as one batch, then moves, in the move's transaction. It needs
//     the right to trash that item (canChangeNode, then liveSubtree), as
//     DELETE /nodes/{id} does. With replaceId, the id of the item the
//     question showed, a name now held by another item answers 409
//     conflict_changed with that item, and nothing moves;
//   - "keep_both" moves under the next free name ("name (2).ext",
//     files.UniqueName), read in the same transaction.
//
// In a mounted space the trash is a move on the disk too: everything that
// can refuse the move is checked before it (checkFileType,
// checkPlaceMounted), and when the move on the disk still fails, the
// replaced item goes back to its place (untrashMounted). When even that
// fails, it stays in the trash, on the disk and in the index: never lost.
//
// The history records the replaced item's "delete", as "Replace" at upload
// does (finishNode). WebDAV MOVE keeps its own Overwrite header.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/space"
)

// The values of updateNodeRequest.OnConflict besides "" and "error" (refuse).
const (
	moveReplace  = "replace"
	moveKeepBoth = "keep_both"
)

var (
	// errConflictNotMove: onConflict only means something for a move; a
	// request that keeps the node in its folder cannot replace anything,
	// the node itself included.
	errConflictNotMove = &apiError{status: http.StatusUnprocessableEntity, code: "validation",
		message: "Only a move into another folder can replace or keep both.",
		fields:  map[string]string{"onConflict": auth.FieldInvalid}}
	// errReplaceOwnFolder: the item there is a folder the moved node is in;
	// trashing it would trash the node too.
	errReplaceOwnFolder = &apiError{status: http.StatusUnprocessableEntity, code: "validation",
		message: "An item cannot replace a folder it is in.",
		fields:  map[string]string{"onConflict": auth.FieldInvalid}}
	// errReplaceIDAlone: replaceId names the item a "replace" may trash; it
	// means nothing without one.
	errReplaceIDAlone = &apiError{status: http.StatusUnprocessableEntity, code: "validation",
		message: "replaceId comes only with onConflict replace.",
		fields:  map[string]string{"replaceId": auth.FieldInvalid}}
	// errConflictChanged: the name a "replace" asked for is now held by
	// another item than replaceId; the body names it (nameTakenError).
	errConflictChanged = &apiError{status: http.StatusConflict, code: "conflict_changed",
		message: "Another item holds this name now."}
)

// conflictJSON is the item that holds a name already (MoveConflict in
// web/src/lib/api/types.ts). Size is 0 for a folder.
type conflictJSON struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	IsDir bool   `json:"isDir"`
	Size  int64  `json:"size"`
}

func conflictOf(n store.Node) conflictJSON {
	size := n.Size
	if n.IsDir {
		size = 0
	}
	return conflictJSON{ID: n.ID, Name: n.Name, IsDir: n.IsDir, Size: size}
}

// nameTakenError is errNameTaken with the item there: errors.Is(err,
// errNameTaken) still holds, and writeTxError adds the item to the body.
// With changed, it is errConflictChanged instead: replaceId named another
// item than the one there.
type nameTakenError struct {
	conflict conflictJSON
	changed  bool
}

func (e *nameTakenError) Error() string { return e.apiError().Error() }
func (e *nameTakenError) Unwrap() error { return e.apiError() }

func (e *nameTakenError) apiError() *apiError {
	if e.changed {
		return errConflictChanged
	}
	return errNameTaken
}

// takenBy reads the live node named name in the folder in, as the caller
// sees it there. ok is false when there is none, or when a listing of the
// folder does not show it (visibleChildren: a hidden item): its kind and
// size are not theirs to read. A node the listing shows without any right
// on it (its inheritance cut) is returned, with its Level: its name is in
// the listing already, and canChangeNode refuses to trash it.
func takenBy(ctx context.Context, q *store.Queries, in folderAccess, name string) (nodeAccess, bool, error) {
	parent := ""
	if in.Folder != nil {
		parent = in.Folder.ID
	}
	rows, err := q.ChildByName(ctx, store.ChildByNameParams{SpaceID: in.Space.ID, ParentID: nullID(parent), Name: name})
	if err != nil {
		return nodeAccess{}, false, fmt.Errorf("read %q in %q: %w", name, parent, err)
	}
	if len(rows) == 0 || !access.Allows(in.Level, access.List) {
		return nodeAccess{}, false, nil
	}
	n := rows[0]
	chain := childChain(n, in.ACL, in.Chain)
	if !access.CanSee(in.Person, spaceRules(in.Space), chain) {
		return nodeAccess{}, false, nil
	}
	return nodeAccess{Node: n, Parent: in, Level: levelIn(in.Person, in.Space, chain), Chain: chain}, true, nil
}

// nameTaken is the refusal of a taken name in the folder in, with the item
// there when the caller sees it.
func nameTaken(ctx context.Context, q *store.Queries, in folderAccess, name string) error {
	there, ok, err := takenBy(ctx, q, in, name)
	if err != nil {
		return err
	}
	if !ok {
		return errNameTaken
	}
	return &nameTakenError{conflict: conflictOf(there.Node)}
}

// replaceTarget checks, for "replace", the item named name in the folder in
// that the node of moving is about to take the place of, and returns it.
// Nothing changes yet: the caller trashes it (trashLive) once everything
// else that could refuse the move is checked. replaceID, when set, is the
// item the caller agreed to replace.
func replaceTarget(ctx context.Context, q *store.Queries, moving nodeAccess, in folderAccess,
	name, replaceID string,
) (nodeAccess, error) {
	there, ok, err := takenBy(ctx, q, in, name)
	if err != nil {
		return nodeAccess{}, err
	}
	if !ok {
		// A hidden item: the caller may not trash what they do not see.
		return nodeAccess{}, errForbidden
	}
	if replaceID != "" && replaceID != there.Node.ID {
		return nodeAccess{}, &nameTakenError{conflict: conflictOf(there.Node), changed: true}
	}
	inIt := func(f store.Node) bool { return f.ID == there.Node.ID }
	if there.Node.ID == moving.Node.ID || slices.ContainsFunc(moving.Parent.Path, inIt) {
		return nodeAccess{}, errReplaceOwnFolder
	}
	// canChangeNode(there) asks for the right on the folder (the caller's move
	// into it needs it already) and on the item itself, which trashLive checks
	// again as the top of canChangeSubtree: no case is refused by this call
	// alone (the mutation that removes it survives), it is kept as the plain
	// reading of "may trash this item", before trashLive reads the subtree.
	if err := canChangeNode(there); err != nil {
		return nodeAccess{}, err
	}
	return there, nil
}

// untrashMounted puts back in its place on the disk an item of a mounted
// space that a "replace" put in the space's .trash in this transaction,
// once the move after it failed on the disk: the transaction then rolls
// back, and the index and the disk agree again. It reports whether the item
// is back; when it is not, the caller keeps it in the trash.
func (s *Server) untrashMounted(ctx context.Context, q *store.Queries, there nodeAccess) bool {
	n, err := q.GetNode(ctx, there.Node.ID)
	if err == nil && !n.TrashRelPath.Valid {
		err = errors.New("no place in the trash recorded")
	}
	var ms space.Space
	if err == nil {
		ms, err = s.mountFor(there.Parent.Space, there.Level, access.Modify)
	}
	if err == nil {
		trashed := space.Ref{Path: n.TrashRelPath.String, Dir: n.IsDir}
		_, err = ms.Restore(ctx, trashed, dirRef(there.Parent.Folder), there.Node.Name)
	}
	if err != nil {
		s.logger.WarnContext(ctx, "mounted space: the item a move replaced stays in the trash",
			slog.String("node", there.Node.ID), slog.String("error", err.Error()))
		return false
	}
	return true
}

// untrashLaterMounted returns what puts back in its place on the disk an
// item of a mounted space that a "replace" just put in the space's .trash,
// in case the move does not commit after the move on the disk succeeded
// (#105): the index then rolls back to the item in its place, and the disk
// must follow. Read in the transaction, right after the trash, while the
// index still says where the item sits in .trash. When it fails, the log
// says so; the item stays in .trash on the disk, where a scan does not look.
func (s *Server) untrashLaterMounted(ctx context.Context, q *store.Queries, there nodeAccess) (func(context.Context), error) {
	n, err := q.GetNode(ctx, there.Node.ID)
	if err != nil {
		return nil, fmt.Errorf("get node %s: %w", there.Node.ID, err)
	}
	if !n.TrashRelPath.Valid {
		return nil, fmt.Errorf("node %s: no place in the trash recorded", there.Node.ID)
	}
	ms, err := s.mountFor(there.Parent.Space, there.Level, access.Modify)
	if err != nil {
		return nil, err
	}
	trashed := space.Ref{Path: n.TrashRelPath.String, Dir: n.IsDir}
	return func(ctx context.Context) {
		if _, err := ms.Restore(ctx, trashed, dirRef(there.Parent.Folder), there.Node.Name); err != nil {
			s.logger.ErrorContext(ctx, "mounted space: the item a move replaced stays in the trash on the disk",
				slog.String("node", there.Node.ID), slog.String("on_disk", trashed.Path),
				slog.String("in_index", there.Node.RelPath.String), slog.String("error", err.Error()))
		}
	}, nil
}
