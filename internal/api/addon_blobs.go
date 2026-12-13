package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/files"
	"github.com/quelquun667/orrby/internal/preview"
	"github.com/quelquun667/orrby/internal/quota"
	"github.com/quelquun667/orrby/internal/storage"
)

// The own objects of the addons (Host.Blobs, #247): a file sent from one
// device to another waits in the storage of Orrby, outside the person's
// files, under a key the addon chooses. Each object counts in its owner's
// quota (UsedBytes reads addon_blobs) until it is deleted or saved as a
// file. Deleting its row in any way queues the object for delete (trigger
// addon_blobs_delete_object): the addon's Delete, the erase of the addon,
// the deletion of the account.

// Errors of the addon objects, besides ErrNoFile, ErrNoRoom,
// ErrDerivedQuota and ErrDerivedForbidden.
var (
	// ErrBlobExists: the addon already keeps an object under this key.
	ErrBlobExists = errors.New("api: an addon object with this key exists")
	// ErrBlobSize: the content is not as long as announced.
	ErrBlobSize = errors.New("api: the content is not the announced size")
	// ErrBlobName: the key, or the name of the file to save, is not valid.
	ErrBlobName = errors.New("api: invalid key or name")
)

// addonBlobKey is what an addon may name an object.
var addonBlobKey = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)

// addonBlobUploadID names the object's upload intent while it is stored.
func addonBlobUploadID(addonID, key string) string { return "addon:" + addonID + ":" + key }

// AddonBlobRoom returns how many bytes ownerID may still add to their own
// quota: limited false without quota. ErrNoFile for an account that is
// gone, ErrDerivedForbidden for a disabled one.
func (s *Server) AddonBlobRoom(ctx context.Context, ownerID int64) (left int64, limited bool, err error) {
	return addonBlobRoom(ctx, s.q, ownerID)
}

func addonBlobRoom(ctx context.Context, q *store.Queries, ownerID int64) (int64, bool, error) {
	user, err := q.GetUserByID(ctx, ownerID)
	if err := uploaderStillAllowed(user, err); err != nil {
		return 0, false, derivedError(err)
	}
	st, err := quota.Load(ctx, q, quota.Subject{UserID: user.ID})
	if err != nil {
		return 0, false, err
	}
	left, limited := st.Room(st.Used)
	return left, limited, nil
}

// AddonBlobPut stores exactly size bytes of r under the addon's key, for
// ownerID, counted in their quota. Checked first, before a byte is read:
// the account, the quota (ErrDerivedQuota) and, on a local storage, the
// free disk (ErrNoRoom), both counting the uploads and the other Puts in
// progress, and the size is reserved until the Put ends; again, the account and the quota, in the transaction that records the
// object. ErrBlobSize when r ends early or goes on; nothing is kept then.
func (s *Server) AddonBlobPut(ctx context.Context, addonID, key string, ownerID int64, r io.Reader, size int64) error {
	if !addonBlobKey.MatchString(key) || size < 0 {
		return fmt.Errorf("%w: key %q", ErrBlobName, key)
	}
	ref := store.GetAddonBlobParams{AddonID: addonID, Key: key}
	if _, err := s.q.GetAddonBlob(ctx, ref); err == nil {
		return ErrBlobExists
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("addon object: read: %w", err)
	}
	// The write goes through the Holder's gate: during the freeze of a
	// storage move it waits here, then writes to (and measures the disk of)
	// the storage the switch set; the freeze waits for a Put already
	// running. The key is announced in upload_intents before the object
	// (beginStoring), so the move's last pass copies it before the commit
	// names it in addon_blobs.
	st, endWrite, err := s.beginWrite(ctx)
	if err != nil {
		return fmt.Errorf("addon object: %w", err)
	}
	defer endWrite() // idempotent: released after the Put, or on a refusal
	_, local := st.(storage.Adopter)
	objectKey := uuid.NewString()
	release, err := s.reserveAddonPut(ctx, objectKey, ownerID, size, local)
	if err != nil {
		return err
	}
	defer release()
	if err := s.beginStoring(ctx, objectKey, addonBlobUploadID(addonID, key)); err != nil {
		return fmt.Errorf("addon object: %w", err)
	}
	defer s.endStoring(objectKey)
	h := sha256.New()
	body := &exactReader{r: r, left: size}
	n, err := st.Put(ctx, objectKey, io.TeeReader(body, h))
	// The gate covers the call to the storage only, never the transaction
	// below (a freeze would wait for SQLite).
	endWrite()
	switch {
	case err != nil && errors.Is(err, ErrBlobSize):
	case err != nil:
		err = fmt.Errorf("addon object: store: %w", err)
	case n != size:
		err = ErrBlobSize
	}
	if err == nil {
		tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), uploadFinishTimeout)
		defer cancel()
		err = s.withTxRetry(tctx, func(q *store.Queries) error {
			left, limited, err := addonBlobRoom(tctx, q, ownerID)
			if err != nil {
				return err
			}
			if limited && size > left {
				return ErrDerivedQuota
			}
			// A new object under the key: the file a former one was
			// saved as is no longer its save.
			if err := q.DeleteAddonBlobSave(tctx, store.DeleteAddonBlobSaveParams{AddonID: addonID, Key: key}); err != nil {
				return err
			}
			if n, err := q.DeleteUploadIntent(tctx, objectKey); err != nil {
				return fmt.Errorf("delete the upload intent: %w", err)
			} else if n != 1 {
				return errIntentGone
			}
			err = q.InsertAddonBlob(tctx, store.InsertAddonBlobParams{
				AddonID: addonID, Key: key, OwnerID: ownerID, ObjectKey: objectKey, Size: size,
				Sha256: hex.EncodeToString(h.Sum(nil)), CreatedAt: s.now().Unix(),
			})
			if isConstraint(err) {
				return ErrBlobExists
			}
			return err
		})
	}
	if err != nil {
		s.abandonObject(context.WithoutCancel(ctx), objectKey)
		return err
	}
	return nil
}

// reserveAddonPut checks, under the lock of the uploads, that size more
// bytes fit in ownerID's quota and, on a local storage (local), on the disk
// of the data, counting the unfinished uploads and the other addon objects
// being written, then reserves them under objectKey until release. Without
// it, Puts in parallel each saw the whole room and wrote it before the
// final check refused all but one (security review of #252, 2026-11-23).
// ErrDerivedQuota, ErrNoRoom, or the account's error.
func (s *Server) reserveAddonPut(ctx context.Context, objectKey string, ownerID, size int64, local bool) (release func(), err error) {
	user, err := s.q.GetUserByID(ctx, ownerID)
	if err := uploaderStillAllowed(user, err); err != nil {
		return nil, derivedError(err)
	}
	s.uploads.mu.Lock()
	defer s.uploads.mu.Unlock()
	pending, err := s.pendingLocked()
	if err != nil {
		return nil, err
	}
	st, err := quota.Load(ctx, s.q, quota.Subject{UserID: user.ID})
	if err != nil {
		return nil, err
	}
	charged := chargedBytes(pending, user.ID, s.now()) + s.uploads.addonChargedLocked(user.ID) + s.uploads.copyChargedLocked(user.ID)
	if !st.Allows(st.Used, charged, size) {
		return nil, ErrDerivedQuota
	}
	if local {
		freeSpace := s.uploads.freeSpace
		if freeSpace == nil {
			freeSpace = diskFree
		}
		free, err := freeSpace(s.uploadDir)
		if err != nil {
			return nil, err
		}
		owed := owedBytes(pending, s.now()) + s.uploads.derivedOwedLocked() + s.uploads.addonOwedLocked() + s.uploads.copyOwedLocked()
		if !diskAllows(lessOwed(free, owed), size) {
			return nil, ErrNoRoom
		}
	}
	if s.uploads.addonPuts == nil {
		s.uploads.addonPuts = map[string]addonPut{}
	}
	s.uploads.addonPuts[objectKey] = addonPut{owner: ownerID, size: size}
	return func() {
		s.uploads.mu.Lock()
		delete(s.uploads.addonPuts, objectKey)
		s.uploads.mu.Unlock()
	}, nil
}

// isConstraint reports whether err is SQLite's constraint violation.
func isConstraint(err error) bool {
	var se interface{ Code() int }
	return errors.As(err, &se) && se.Code()&0xff == 19 // SQLITE_CONSTRAINT
}

// exactReader yields exactly left bytes of r, and fails with ErrBlobSize
// when r ends before them or has more after them.
type exactReader struct {
	r    io.Reader
	left int64
}

func (e *exactReader) Read(p []byte) (int, error) {
	if e.left == 0 {
		var one [1]byte
		n, err := io.ReadFull(e.r, one[:])
		if n > 0 {
			return 0, ErrBlobSize
		}
		if err == io.EOF || errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, io.EOF
		}
		return 0, err
	}
	if int64(len(p)) > e.left {
		p = p[:e.left]
	}
	n, err := e.r.Read(p)
	e.left -= int64(n)
	if errors.Is(err, io.EOF) && e.left > 0 {
		return n, ErrBlobSize
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return n, err
}

// AddonBlobPutNode copies the live file nodeID, which ownerID may open,
// into the addon's key, as AddonBlobPut does. ErrNoFile when the file is
// gone or ownerID may not open it.
func (s *Server) AddonBlobPutNode(ctx context.Context, addonID, key string, ownerID int64, nodeID string) error {
	user, err := s.q.GetUserByID(ctx, ownerID)
	if err := uploaderStillAllowed(user, err); err != nil {
		return derivedError(err)
	}
	user = RequestPerson(ctx, user)
	na, err := accessNode(ctx, s.q, user, nodeID)
	if err != nil {
		return derivedError(err)
	}
	if !liveFile(na.Node) || !access.Allows(na.Level, access.View) {
		return ErrNoFile
	}
	var rc io.ReadSeekCloser
	if isMounted(na.Parent.Space) {
		rc, err = s.openMounted(ctx, na)
	} else {
		rc, err = s.openBlob(ctx, na.Node)
	}
	if err != nil {
		return derivedError(err)
	}
	defer func() { _ = rc.Close() }()
	return s.AddonBlobPut(ctx, addonID, key, ownerID, rc, na.Node.Size)
}

// AddonBlobOpen opens the addon's object. ErrNoFile when there is none.
func (s *Server) AddonBlobOpen(ctx context.Context, addonID, key string) (io.ReadSeekCloser, int64, error) {
	b, err := s.q.GetAddonBlob(ctx, store.GetAddonBlobParams{AddonID: addonID, Key: key})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, ErrNoFile
	}
	if err != nil {
		return nil, 0, fmt.Errorf("addon object: read: %w", err)
	}
	obj, err := s.currentStorage().Open(ctx, b.ObjectKey)
	if errors.Is(err, storage.ErrNotFound) {
		s.logger.ErrorContext(ctx, "addon object missing", "addon", addonID, "key", key, "object", b.ObjectKey)
		return nil, 0, ErrNoFile
	}
	if err != nil {
		return nil, 0, fmt.Errorf("addon object: open: %w", err)
	}
	return obj, b.Size, nil
}

// AddonBlobDelete deletes the addon's object: its row at once (it leaves
// the quota), then the object; it also forgets the file the key was saved
// as. A missing key is not an error.
func (s *Server) AddonBlobDelete(ctx context.Context, addonID, key string) error {
	if err := s.q.DeleteAddonBlobSave(ctx, store.DeleteAddonBlobSaveParams{AddonID: addonID, Key: key}); err != nil {
		return fmt.Errorf("addon object: forget its save: %w", err)
	}
	b, err := s.q.GetAddonBlob(ctx, store.GetAddonBlobParams{AddonID: addonID, Key: key})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("addon object: read: %w", err)
	}
	if _, err := s.q.DeleteAddonBlob(ctx, store.DeleteAddonBlobParams{AddonID: addonID, Key: key}); err != nil {
		return fmt.Errorf("addon object: delete: %w", err)
	}
	s.deleteQueuedBlobs(ctx, []string{b.ObjectKey})
	return nil
}

// AddonBlobKeys lists the keys of the addon's objects, in order. A Put
// records its object only once it is whole, in the transaction that counts
// it: an object being written is never listed, so an addon that deletes
// the keys it no longer knows never deletes it.
func (s *Server) AddonBlobKeys(ctx context.Context, addonID string) ([]string, error) {
	keys, err := s.q.ListAddonBlobKeys(ctx, addonID)
	if err != nil {
		return nil, fmt.Errorf("addon objects: list: %w", err)
	}
	return keys, nil
}

// DeleteQueuedObjects deletes objects already queued in
// pending_blob_deletes (the erase of an addon), waiting at most a few
// seconds; the cleanup takes the rest.
func (s *Server) DeleteQueuedObjects(ctx context.Context, keys []string) {
	s.deleteQueuedBlobs(ctx, keys)
}

// AddonBlobSaveAs adds the addon's object as a file named name to the
// folder folderID ("" for the root of ownerID's own space), as ownerID,
// with the rules of an upload: the right to add a file there, a taken name
// becomes "name (2).ext", and the quota of the space, which the object
// leaves as the file enters it (counted once). The object is gone after
// it. Called again by ownerID once the object is a file, it returns that
// file while it is live: a save interrupted before the addon wrote it down
// resumes (data review of #252, 2026-11-23). ErrNoFile for an object or a
// folder that is not there (or not seen), ErrDerivedForbidden,
// ErrDerivedQuota, ErrBlobName.
func (s *Server) AddonBlobSaveAs(ctx context.Context, addonID, key string, ownerID int64, folderID, name string) (store.Node, error) {
	if files.ValidateName(name) != "" {
		return store.Node{}, fmt.Errorf("%w: name %q", ErrBlobName, name)
	}
	ref := store.GetAddonBlobParams{AddonID: addonID, Key: key}
	b, err := s.q.GetAddonBlob(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return s.addonBlobSaved(ctx, addonID, key, ownerID)
	}
	if err != nil {
		return store.Node{}, fmt.Errorf("addon object: read: %w", err)
	}
	user, err := s.q.GetUserByID(ctx, ownerID)
	if err := uploaderStillAllowed(user, err); err != nil {
		return store.Node{}, derivedError(err)
	}
	target := uploadTarget{ParentID: folderID, Name: name, Mime: s.addonBlobMime(ctx, b.ObjectKey, name)}
	if folderID == "" {
		sp, err := s.q.GetPersonalSpace(ctx, sql.NullInt64{Int64: ownerID, Valid: true})
		if errors.Is(err, sql.ErrNoRows) {
			return store.Node{}, ErrNoFile
		}
		if err != nil {
			return store.Node{}, fmt.Errorf("addon object: personal space: %w", err)
		}
		target.SpaceID = sp.ID
	} else {
		folder, err := s.q.GetNode(ctx, folderID)
		if errors.Is(err, sql.ErrNoRows) {
			return store.Node{}, ErrNoFile
		}
		if err != nil {
			return store.Node{}, fmt.Errorf("addon object: folder: %w", err)
		}
		target.SpaceID = folder.SpaceID
	}
	if _, err := finishAllowed(ctx, s.q, ownerID, target); err != nil {
		return store.Node{}, derivedError(err)
	}
	if err := s.checkFileTypeIn(ctx, s.q, target.SpaceID, target.Name); err != nil {
		return store.Node{}, derivedError(err)
	}
	if sp, err := s.q.GetSpace(ctx, target.SpaceID); err == nil && isMounted(sp) {
		return s.saveAddonBlobMounted(ctx, addonID, key, user, b, target)
	}
	tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), uploadFinishTimeout)
	defer cancel()
	var node store.Node
	err = s.withTxRetry(tctx, func(q *store.Queries) error {
		u, err := finishAllowed(tctx, q, ownerID, target)
		if err != nil {
			return err
		}
		// The object leaves the addon's count before the quota is checked
		// with the file: it is counted once.
		moved, err := q.MarkAddonBlobMoved(tctx, store.MarkAddonBlobMovedParams{AddonID: addonID, Key: key, ObjectKey: b.ObjectKey})
		if err != nil {
			return err
		}
		if moved != 1 {
			return ErrNoFile
		}
		if _, err := q.DeleteAddonBlob(tctx, store.DeleteAddonBlobParams{AddonID: addonID, Key: key}); err != nil {
			return err
		}
		if err := s.checkQuotaAtFinish(tctx, q, u, target, b.Size, replaceNothing, 0); err != nil {
			return err
		}
		node, err = createNode(tctx, q, newNode{
			SpaceID: target.SpaceID, ParentID: target.ParentID, Name: target.Name,
			Rename: true, Size: b.Size, Mime: target.Mime, ObjectKey: b.ObjectKey, SHA256: b.Sha256,
			UserID: u.ID, Now: s.now(),
		})
		if err != nil {
			return err
		}
		return q.InsertAddonBlobSave(tctx, store.InsertAddonBlobSaveParams{AddonID: addonID, Key: key, OwnerID: ownerID, NodeID: node.ID})
	})
	if err != nil {
		return store.Node{}, derivedError(err)
	}
	s.wakePreviews()
	s.wakeHashes()
	return node, nil
}

// saveAddonBlobMounted is AddonBlobSaveAs into a mounted space: the object
// is copied to a part file on the disk of the uploads, written by the space
// as an upload is, then deleted. Mounted spaces count in no quota.
func (s *Server) saveAddonBlobMounted(ctx context.Context, addonID, key string, user store.User, b store.AddonBlob, target uploadTarget) (store.Node, error) {
	if err := s.DiskRoom(b.Size); err != nil {
		return store.Node{}, err
	}
	obj, err := s.currentStorage().Open(ctx, b.ObjectKey)
	if err != nil {
		return store.Node{}, fmt.Errorf("addon object: open: %w", err)
	}
	defer func() { _ = obj.Close() }()
	path := s.derivedPartPath(addonBlobUploadID(addonID, key))
	defer func() { _ = os.Remove(path) }()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) //nolint:gosec // a name of ours, in the upload folder
	if err != nil {
		return store.Node{}, fmt.Errorf("addon object: create the part: %w", err)
	}
	n, err := io.Copy(f, obj)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n != b.Size {
		err = ErrBlobSize
	}
	if err != nil {
		return store.Node{}, fmt.Errorf("addon object: copy: %w", err)
	}
	target.Mime = detectFileMime(path, target.Name)
	node, err := s.storeMountedUpload(ctx, user, addonBlobUploadID(addonID, key), path, n, target, nil)
	if err != nil {
		return store.Node{}, derivedError(err)
	}
	// The save is written down and the object's row goes in one
	// transaction (the trigger queues the object, copied by now): a retry
	// finds either the object or its save, never both. A stop before it
	// leaves the object, and a retry copies it again ("name (2).ext").
	tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), uploadFinishTimeout)
	defer cancel()
	err = s.withTxRetry(tctx, func(q *store.Queries) error {
		if err := q.InsertAddonBlobSave(tctx, store.InsertAddonBlobSaveParams{AddonID: addonID, Key: key, OwnerID: user.ID, NodeID: node.ID}); err != nil {
			return err
		}
		_, err := q.DeleteAddonBlob(tctx, store.DeleteAddonBlobParams{AddonID: addonID, Key: key})
		return err
	})
	if err != nil {
		s.logger.ErrorContext(ctx, "addon object: delete after save", "addon", addonID, "key", key, "error", err.Error())
		return node, nil
	}
	s.deleteQueuedBlobs(ctx, []string{b.ObjectKey})
	return node, nil
}

// addonBlobSaved returns the live file that the addon's key was saved as by
// ownerID, ErrNoFile when there is none.
func (s *Server) addonBlobSaved(ctx context.Context, addonID, key string, ownerID int64) (store.Node, error) {
	sv, err := s.q.GetAddonBlobSave(ctx, store.GetAddonBlobSaveParams{AddonID: addonID, Key: key})
	if errors.Is(err, sql.ErrNoRows) {
		return store.Node{}, ErrNoFile
	}
	if err != nil {
		return store.Node{}, fmt.Errorf("addon object: read its save: %w", err)
	}
	if sv.OwnerID != ownerID {
		return store.Node{}, ErrNoFile
	}
	n, err := s.q.GetNode(ctx, sv.NodeID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !liveFile(n) {
		return store.Node{}, ErrNoFile
	}
	if err != nil {
		return store.Node{}, fmt.Errorf("addon object: its file: %w", err)
	}
	return n, nil
}

// addonBlobMime detects the type of an object from its first bytes, as a
// finished upload's, or from its name alone when it cannot be read.
func (s *Server) addonBlobMime(ctx context.Context, objectKey, name string) string {
	obj, err := s.currentStorage().Open(ctx, objectKey)
	if err != nil {
		return preview.Detect(name, nil)
	}
	defer func() { _ = obj.Close() }()
	head, err := preview.ReadHead(obj)
	if err != nil {
		return preview.Detect(name, nil)
	}
	return preview.Detect(name, head)
}
