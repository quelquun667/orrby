package api

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// Thumbnails made by an addon (a video poster): stored next to Orrby's own
// (managed storage, or the data folder for a mounted space), marked with the
// addon's id in thumbnails.made_by. The grid and the viewer serve them as
// any thumbnail (GET /nodes/{id}/thumbnail); a change of the file's content
// drops them (trigger thumbnails_addon_content), and erasing the addon
// removes them, and only them (internal/addonhost).

// ErrNoFile is returned by the background methods of the addons
// (ProbeMedia, MediaPoster, PutAddonThumbnails) for a node that is not a
// live file, or a file whose content changed while the work was done.
var ErrNoFile = errors.New("api: no such live file")

// ErrHasOwnThumbnails is returned by PutAddonThumbnails for a file Orrby
// made thumbnails of itself (an image): they are not replaced.
var ErrHasOwnThumbnails = errors.New("api: the file has thumbnails made by Orrby")

// maxAddonThumbBytes bounds one thumbnail an addon stores.
const maxAddonThumbBytes = 4 << 20

// AddonThumbnail is one thumbnail an addon stores (addon.Thumbnail).
type AddonThumbnail struct {
	// Size is 256 or 1024.
	Size int
	// ContentType is image/jpeg, image/png or image/webp.
	ContentType string
	Data        []byte
	// Version, when set, is the version of the content the thumbnail was
	// made of, as ProbeMedia and MediaPoster return it: a file whose
	// content is no longer that one is ErrNoFile, and nothing is kept.
	Version string
}

// checkAddonThumbs checks what an addon hands: one or two thumbnails, of
// the sizes and types the thumbnail route serves, each size once.
func checkAddonThumbs(thumbs []AddonThumbnail) error {
	if len(thumbs) == 0 || len(thumbs) > 2 {
		return fmt.Errorf("api: %d thumbnails, want 1 or 2", len(thumbs))
	}
	seen := map[int]bool{}
	for _, th := range thumbs {
		switch {
		case th.Size != 256 && th.Size != 1024:
			return fmt.Errorf("api: thumbnail size %d, want 256 or 1024", th.Size)
		case seen[th.Size]:
			return fmt.Errorf("api: thumbnail size %d given twice", th.Size)
		case th.ContentType != "image/jpeg" && th.ContentType != "image/png" && th.ContentType != "image/webp":
			return fmt.Errorf("api: thumbnail type %q", th.ContentType)
		case len(th.Data) == 0 || len(th.Data) > maxAddonThumbBytes:
			return fmt.Errorf("api: thumbnail of %d bytes", len(th.Data))
		}
		seen[th.Size] = true
	}
	return nil
}

// PutAddonThumbnails stores thumbs as the thumbnails addonID made of the
// live file nodeID, replacing the ones it made before, and marks the file's
// thumbnail ready. A file whose content is not the one a thumbnail says it
// was made of (Version), or changed since it was read here, or that was
// deleted meanwhile, is ErrNoFile and nothing is kept. The keys are
// queued as pending deletes before their objects are written, as in
// commitPreview: a crash in between leaves no object that nothing deletes.
func (s *Server) PutAddonThumbnails(ctx context.Context, addonID, nodeID string, thumbs []AddonThumbnail) error {
	if err := checkAddonThumbs(thumbs); err != nil {
		return err
	}
	n, err := s.q.GetNode(ctx, nodeID)
	if err != nil || !liveFile(n) {
		return ErrNoFile
	}
	version := toolVersion(n)
	// Made of another content than this one (changed, or moved in a
	// mounted space, after ffmpeg read it): refused before anything is
	// written. The transaction then checks that the content is still this
	// one, so the thumbnails are kept only for the content they show.
	for _, th := range thumbs {
		if th.Version != "" && th.Version != contentVersion(version) {
			return ErrNoFile
		}
	}
	keys := make([]string, len(thumbs))
	for i := range thumbs {
		prefix := storage.ThumbPrefix
		if n.RelPath.Valid && !n.ObjectKey.Valid {
			prefix = mountedThumbPrefix
		}
		keys[i] = prefix + uuid.NewString()
	}
	s.previews.setStoring(keys, true)
	abandon := func() {
		s.previews.setStoring(keys, false)
		s.deleteQueuedBlobs(ctx, keys)
	}
	if err := queueBlobDeletes(ctx, s.q, keys, s.now()); err != nil {
		s.previews.setStoring(keys, false)
		return err
	}
	for i, th := range thumbs {
		st, key, err := s.objectStore(keys[i])
		if err == nil {
			_, err = st.Put(ctx, key, bytes.NewReader(th.Data))
		}
		if err != nil {
			abandon()
			return err
		}
	}
	var old []string
	err = s.withTxRetry(ctx, func(q *store.Queries) error {
		cur, err := q.GetNode(ctx, nodeID)
		if err != nil || !liveFile(cur) || toolVersion(cur) != version {
			return ErrNoFile
		}
		if own, err := q.CountCoreThumbnails(ctx, nodeID); err != nil {
			return err
		} else if own > 0 {
			return ErrHasOwnThumbnails
		}
		madeBy := sql.NullString{String: addonID, Valid: true}
		if old, err = q.ListAddonThumbnailKeys(ctx, store.ListAddonThumbnailKeysParams{NodeID: nodeID, MadeBy: madeBy}); err != nil {
			return err
		}
		if err := q.DeleteAddonThumbnails(ctx, store.DeleteAddonThumbnailsParams{NodeID: nodeID, MadeBy: madeBy}); err != nil {
			return err
		}
		for i, th := range thumbs {
			if err := q.InsertAddonThumbnail(ctx, store.InsertAddonThumbnailParams{
				NodeID: nodeID, Size: int64(th.Size), ObjectKey: keys[i], ContentType: th.ContentType, MadeBy: madeBy,
			}); err != nil {
				return err
			}
			if err := q.DeletePendingBlobDelete(ctx, keys[i]); err != nil {
				return err
			}
		}
		return q.SetThumbReady(ctx, nodeID)
	})
	if err != nil {
		abandon()
		return err
	}
	s.previews.setStoring(keys, false)
	s.deleteQueuedBlobs(ctx, old)
	return nil
}
