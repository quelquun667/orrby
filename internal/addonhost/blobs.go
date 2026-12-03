package addonhost

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
)

// blobsCore is what Host.Blobs needs of the API server (*api.Server).
type blobsCore interface {
	AddonBlobRoom(ctx context.Context, ownerID int64) (int64, bool, error)
	AddonBlobPut(ctx context.Context, addonID, key string, ownerID int64, r io.Reader, size int64) error
	AddonBlobPutNode(ctx context.Context, addonID, key string, ownerID int64, nodeID string) error
	AddonBlobOpen(ctx context.Context, addonID, key string) (io.ReadSeekCloser, int64, error)
	AddonBlobDelete(ctx context.Context, addonID, key string) error
	AddonBlobKeys(ctx context.Context, addonID string) ([]string, error)
	AddonBlobSaveAs(ctx context.Context, addonID, key string, ownerID int64, folderID, name string) (store.Node, error)
}

// objectsCore deletes the objects the erase of an addon queued.
type objectsCore interface {
	DeleteQueuedObjects(ctx context.Context, keys []string)
}

func (h *host) Blobs() addon.Blobs { return hostBlobs{h} }

// hostBlobs keeps the objects of one addon through the API server.
type hostBlobs struct{ h *host }

func (b hostBlobs) core() (blobsCore, error) {
	if err := b.h.live(); err != nil {
		return nil, err
	}
	bc, ok := b.h.r.core.(blobsCore)
	if !ok {
		return nil, errNotYet
	}
	return bc, nil
}

func (b hostBlobs) Room(ctx context.Context, owner addon.UserID) (int64, bool, error) {
	bc, err := b.core()
	if err != nil {
		return 0, false, err
	}
	left, limited, err := bc.AddonBlobRoom(ctx, int64(owner))
	return left, limited, blobError(err)
}

func (b hostBlobs) Put(ctx context.Context, owner addon.UserID, key string, r io.Reader, size int64) error {
	bc, err := b.core()
	if err != nil {
		return err
	}
	return blobError(bc.AddonBlobPut(ctx, b.h.id, key, int64(owner), r, size))
}

func (b hostBlobs) PutNode(ctx context.Context, owner addon.UserID, key, nodeID string) error {
	bc, err := b.core()
	if err != nil {
		return err
	}
	return blobError(bc.AddonBlobPutNode(ctx, b.h.id, key, int64(owner), nodeID))
}

func (b hostBlobs) Open(ctx context.Context, key string) (io.ReadSeekCloser, int64, error) {
	bc, err := b.core()
	if err != nil {
		return nil, 0, err
	}
	rc, size, err := bc.AddonBlobOpen(ctx, b.h.id, key)
	return rc, size, blobError(err)
}

func (b hostBlobs) Delete(ctx context.Context, key string) error {
	bc, err := b.core()
	if err != nil {
		return err
	}
	return blobError(bc.AddonBlobDelete(ctx, b.h.id, key))
}

func (b hostBlobs) Keys(ctx context.Context) ([]string, error) {
	bc, err := b.core()
	if err != nil {
		return nil, err
	}
	keys, err := bc.AddonBlobKeys(ctx, b.h.id)
	return keys, blobError(err)
}

func (b hostBlobs) SaveAs(ctx context.Context, owner addon.UserID, key, folderID, name string) (addon.Node, error) {
	bc, err := b.core()
	if err != nil {
		return addon.Node{}, err
	}
	n, err := bc.AddonBlobSaveAs(ctx, b.h.id, key, int64(owner), folderID, name)
	if err != nil {
		return addon.Node{}, blobError(err)
	}
	return nodeOf(n), nil
}

// blobError sorts an error of the API server for the addon (the contract
// of addon.Blobs).
func blobError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, api.ErrNoFile):
		return fmt.Errorf("%w: %w", addon.ErrNotFound, err)
	case errors.Is(err, api.ErrDerivedForbidden):
		return fmt.Errorf("%w: %w", addon.ErrForbidden, err)
	case errors.Is(err, api.ErrDerivedQuota):
		return fmt.Errorf("%w: %w", addon.ErrQuotaExceeded, err)
	case errors.Is(err, api.ErrNoRoom):
		return fmt.Errorf("%w: %w", addon.ErrDiskFull, err)
	case errors.Is(err, api.ErrBlobExists):
		return fmt.Errorf("%w: %w", addon.ErrExists, err)
	case errors.Is(err, api.ErrBlobSize):
		return fmt.Errorf("%w: %w", addon.ErrSizeMismatch, err)
	case errors.Is(err, api.ErrBlobName):
		return fmt.Errorf("%w: %w", addon.ErrInvalidRequest, err)
	}
	return err
}
