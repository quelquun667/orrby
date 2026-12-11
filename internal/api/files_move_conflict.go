package api

// A move into a folder where its name is taken (#96). PATCH /nodes/{id}
// with a new parentId and no onConflict refuses as before (422 validation,
// name: taken); the refusal now also names the item already there
// (errorDetail.Conflict), so that the web app can ask "Replace, Keep both or
// Skip" without a second read, which could see another folder than the
// refusal did. Asked again with onConflict:
//
//   - "replace" trashes the item already there, a folder with everything
//     under it, as one batch, then moves, in the move's transaction. It needs
//     the right to trash that item (canChangeNode, then liveSubtree), as
//     DELETE /nodes/{id} does;
//   - "keep_both" moves under the next free name ("name (2).ext",
//     files.UniqueName), read in the same transaction.
//
// The history records the replaced item's "delete", as "Replace" at upload
// does (finishNode). WebDAV MOVE keeps its own Overwrite header.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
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
)

// conflictJSON is the item that holds a name already (MoveConflict in
// web/src/lib/api/types.ts). Size is 0 for a folder.
type conflictJSON struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	IsDir bool   `json:"isDir"`
	Size  int64  `json:"size"`
}

// nameTakenError is errNameTaken with the item there: errors.Is(err,
// errNameTaken) still holds, and writeTxError adds the item to the body.
type nameTakenError struct{ conflict conflictJSON }

func (e *nameTakenError) Error() string { return errNameTaken.Error() }
func (e *nameTakenError) Unwrap() error { return errNameTaken }

// takenBy reads the live node named name in the folder parent ("" for the
// root) of a space, as the caller sees it. ok is false when there is none,
// or when the caller does not see it (a hidden folder): its kind and size
// are not theirs to read.
func takenBy(ctx context.Context, q *store.Queries, u store.User, spaceID int64, parent, name string) (nodeAccess, bool, error) {
	rows, err := q.ChildByName(ctx, store.ChildByNameParams{SpaceID: spaceID, ParentID: nullID(parent), Name: name})
	if err != nil {
		return nodeAccess{}, false, fmt.Errorf("read %q in %q: %w", name, parent, err)
	}
	if len(rows) == 0 {
		return nodeAccess{}, false, nil
	}
	na, err := accessNode(ctx, q, u, rows[0].ID)
	if errors.Is(err, errNodeNotFound) {
		return nodeAccess{}, false, nil
	}
	if err != nil {
		return nodeAccess{}, false, err
	}
	return na, true, nil
}

// nameTaken is the refusal of a taken name, with the item there when the
// caller sees it.
func nameTaken(ctx context.Context, q *store.Queries, u store.User, spaceID int64, parent, name string) error {
	there, ok, err := takenBy(ctx, q, u, spaceID, parent, name)
	if err != nil {
		return err
	}
	if !ok {
		return errNameTaken
	}
	n := there.Node
	size := n.Size
	if n.IsDir {
		size = 0
	}
	return &nameTakenError{conflict: conflictJSON{ID: n.ID, Name: n.Name, IsDir: n.IsDir, Size: size}}
}

// trashForMove trashes, for "replace", the item named name in the folder
// parent that the node of moving is about to take the place of, in the
// move's transaction.
func (s *Server) trashForMove(ctx context.Context, q *store.Queries, u store.User, moving nodeAccess,
	parent, name string, now time.Time,
) error {
	there, ok, err := takenBy(ctx, q, u, moving.Node.SpaceID, parent, name)
	if err != nil {
		return err
	}
	if !ok {
		// A hidden item: the caller may not trash what they do not see.
		return errForbidden
	}
	inIt := func(f store.Node) bool { return f.ID == there.Node.ID }
	if there.Node.ID == moving.Node.ID || slices.ContainsFunc(moving.Parent.Path, inIt) {
		return errReplaceOwnFolder
	}
	if err := canChangeNode(there); err != nil {
		return err
	}
	if err := s.trashLive(ctx, q, there, u.ID, now); err != nil {
		return err
	}
	s.storageMemo.forget(u.ID)
	return nil
}
