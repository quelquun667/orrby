package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/quota"
)

// "Replace" at upload (the conflict dialog of the web app). The client
// names the file it replaces in the upload's metadata (metaReplace), and the
// finish decides what replacing means:
//
//   - the space's history records (owner's decision, 2026-11-19): the new
//     content goes into the same node, which keeps its id, favorites, links,
//     access entries and place; the triggers of 00027 keep the old content
//     as an old version (history_blobs, a "content" line);
//   - it does not (no history addon, or a mounted space never recording):
//     the old file goes to the trash, then the new one is created, as the
//     web app did before the history (owner's decision, 2026-11-15). The
//     web app trashes it itself before sending in that case; the finish
//     does it only when the recording stopped while the bytes were on
//     their way, or in a mounted space, which never records: there the
//     finish writes the new file whole under a free name, trashes the old
//     one, then gives the new one its name (replaceMounted, #292).
//
// When the named file is no longer the one of that name in that folder
// (gone, trashed, renamed, moved, a folder now), nothing is replaced: the
// new file is created as usual, numbered if the name is taken.

// metaReplace is the client metadata key naming the file to replace.
const metaReplace = "replaceId"

type replaceMode int

const (
	replaceNothing replaceMode = iota
	replaceInPlace
	replaceToTrash
)

// replaceFor reads, in q, what replacing target.ReplaceID means for user,
// and the node it replaces. A node the user may not change is 403, as the
// trash of it would be.
func replaceFor(ctx context.Context, q *store.Queries, user store.User, target uploadTarget) (nodeAccess, replaceMode, error) {
	if target.ReplaceID == "" {
		return nodeAccess{}, replaceNothing, nil
	}
	na, err := accessNode(ctx, q, user, target.ReplaceID)
	if errors.Is(err, errNodeNotFound) {
		return nodeAccess{}, replaceNothing, nil
	}
	if err != nil {
		return nodeAccess{}, replaceNothing, err
	}
	n := na.Node
	if n.IsDir || n.SpaceID != target.SpaceID || n.ParentID.String != target.ParentID || n.Name != target.Name {
		return nodeAccess{}, replaceNothing, nil
	}
	if err := canChangeNode(na); err != nil {
		return nodeAccess{}, replaceNothing, err
	}
	recording, err := q.SpaceRecordsHistory(ctx, n.SpaceID)
	if err != nil {
		return nodeAccess{}, replaceNothing, fmt.Errorf("read the history of space %d: %w", n.SpaceID, err)
	}
	if recording != 0 {
		return na, replaceInPlace, nil
	}
	return na, replaceToTrash, nil
}

// replaceCredit is what an upload's creation leaves out of the quota: the
// size of the file it will replace in place, whose old content counts in no
// quota once it is an old version. It is also the creation's one refusal of
// a replace: a file the uploader may not change is 403 now, not after every
// byte has arrived. Read outside a transaction, as the rest of the
// creation's quota check. Two uploads replacing the same file each get the
// credit, which is safe: a replace leaves one content and every check counts
// the earlier uploads in full (TestReplaceQuotaTwoCreditsAreSafe).
//
// The credit is a promise that the finish replaces the file in place. The
// finish may not (the file was renamed, moved or trashed meanwhile, or the
// recording stopped): then it checks the quota again, without the credit
// (checkQuotaAtFinish).
//
// The replaced file leaves the quota the upload counts in (its space's:
// the owner's, or a team space's own), so its size is a credit there.
func (s *Server) replaceCredit(ctx context.Context, user store.User, sp store.Space, target uploadTarget) (int64, error) {
	na, mode, err := replaceFor(ctx, s.q, user, target)
	if err != nil {
		return 0, err
	}
	return creditOf(sp, user.ID, mode, na.Node.Size), nil
}

// creditOf is what a file of oldSize replaced by uploaderID in sp in mode
// gives back to the quota the upload counts in: its size when replaced in
// place in a space whose owner pays the quota (replaceCredit), else 0.
func creditOf(sp store.Space, uploaderID int64, mode replaceMode, oldSize int64) int64 {
	if mode != replaceInPlace || quotaUserFor(sp, uploaderID) == 0 {
		return 0
	}
	return oldSize
}

// checkQuotaAtFinish checks, in the finish's transaction before the node
// is made, that the upload's size bytes fit in the quota they count in,
// less the credit of a file replaced in place (creditOf). The creation
// checked it with the uploads in progress, but an upload stops holding its
// room when it idles (reserve.Holds), so the room it had may be gone; and a
// replace the creation counted with a credit may not happen in place (the
// file was renamed, moved or trashed meanwhile). The used bytes are the
// ones the creation counted, and the upload's own size is the one to fit.
// 413 quota_exceeded when it does not: the refusal is final (#260).
func (s *Server) checkQuotaAtFinish(ctx context.Context, q *store.Queries, user store.User, target uploadTarget, size int64,
	mode replaceMode, oldSize int64,
) error {
	sp, err := q.GetSpace(ctx, target.SpaceID)
	if err != nil {
		return fmt.Errorf("read space %d: %w", target.SpaceID, err)
	}
	quotaUserID := quotaUserFor(sp, user.ID)
	if quotaUserID == 0 {
		return nil
	}
	st, err := quota.Load(ctx, q, quota.SubjectOfKey(quotaUserID))
	if err != nil {
		return err
	}
	used := max(st.Used-creditOf(sp, user.ID, mode, oldSize), 0)
	if !st.Allows(used, 0, size) {
		return errQuotaExceeded
	}
	return nil
}

// finishNode turns a stored object into the upload's file, in the finish's
// transaction: a new node, or the replaced one with its new content. It
// returns the object keys of the thumbnails it dropped (queued for delete),
// to delete after the commit.
func (s *Server) finishNode(ctx context.Context, q *store.Queries, user store.User, target uploadTarget,
	size int64, key, sum string,
) (store.Node, []string, error) {
	na, mode, err := replaceFor(ctx, q, user, target)
	if err != nil {
		return store.Node{}, nil, err
	}
	if err := s.checkQuotaAtFinish(ctx, q, user, target, size, mode, na.Node.Size); err != nil {
		return store.Node{}, nil, err
	}
	now := s.now()
	switch mode {
	case replaceInPlace:
		return replaceContent(ctx, q, na.Node, user.ID, target.Mime, size, key, sum, now)
	case replaceToTrash:
		err := setDeletedAt(ctx, q, []string{na.Node.ID}, sql.NullInt64{Int64: now.Unix(), Valid: true},
			sql.NullString{String: uuid.NewString(), Valid: true})
		if err == nil {
			err = recordEvent(ctx, q, nodeEvent{Node: na.Node, Type: "delete", UserID: user.ID, At: now})
		}
		if err != nil {
			return store.Node{}, nil, err
		}
	}
	node, err := createNode(ctx, q, newNode{
		SpaceID: target.SpaceID, ParentID: target.ParentID, Name: target.Name,
		Rename: true, Size: size, Mime: target.Mime, ObjectKey: key, SHA256: sum,
		UserID: user.ID, Now: now,
	})
	return node, nil, err
}

// replaceContent gives the live file old a new content (key, size, type,
// digest, date), in the caller's transaction. Its thumbnails go (their
// objects are queued; the keys are returned), its preview is queued again
// when the new content needs one, and the event names the new key: the
// orphan sweep keeps an object that an event names.
func replaceContent(ctx context.Context, q *store.Queries, old store.Node, userID int64,
	mimeType string, size int64, key, sum string, now time.Time,
) (store.Node, []string, error) {
	thumbs, err := q.ListThumbnails(ctx, old.ID)
	if err != nil {
		return store.Node{}, nil, fmt.Errorf("list the thumbnails of %s: %w", old.ID, err)
	}
	dropped := make([]string, 0, len(thumbs))
	for _, t := range thumbs {
		dropped = append(dropped, t.ObjectKey)
	}
	if err := q.DeleteThumbnails(ctx, old.ID); err != nil {
		return store.Node{}, nil, fmt.Errorf("drop the thumbnails of %s: %w", old.ID, err)
	}
	if err := q.DropPreviewJob(ctx, old.ID); err != nil {
		return store.Node{}, nil, fmt.Errorf("drop the preview job of %s: %w", old.ID, err)
	}
	_, err = q.ReplaceNodeContent(ctx, store.ReplaceNodeContentParams{
		ObjectKey:  sql.NullString{String: key, Valid: true},
		Size:       size,
		Mime:       mimeType,
		Sha256:     sql.NullString{String: sum, Valid: sum != ""},
		UpdatedAt:  max(now.Unix(), old.UpdatedAt),
		ThumbState: initialThumbState(false, mimeType),
		ID:         old.ID,
	})
	if err != nil {
		return store.Node{}, nil, fmt.Errorf("replace the content of %s: %w", old.ID, err)
	}
	if sum != "" {
		err = q.SetReplacedSHA256(ctx, store.SetReplacedSHA256Params{Sha256: sql.NullString{String: sum, Valid: true}, ID: old.ID})
		if err != nil {
			return store.Node{}, nil, fmt.Errorf("write the digest of %s: %w", old.ID, err)
		}
	}
	// What the triggers left (digest, thumbnail state).
	node, err := q.GetNode(ctx, old.ID)
	if err != nil {
		return store.Node{}, nil, fmt.Errorf("read %s again: %w", old.ID, err)
	}
	err = recordEvent(ctx, q, nodeEvent{Node: node, Type: "update", UserID: userID, At: now})
	return node, dropped, err
}
