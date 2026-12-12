package space

import (
	"context"
	"errors"
	"io"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/storage"
)

// ManagedSpace is a space whose files are blobs in a storage (local or S3),
// named by keys; the database holds names and the tree. Only the bytes go
// through here: renaming, moving, folders and the trash are database changes
// the routes make, so those methods have nothing to do.
type ManagedSpace struct {
	Storage storage.Storage
}

var _ Space = ManagedSpace{}

// Kind is KindManaged.
func (ManagedSpace) Kind() Kind { return KindManaged }

// ReadOnly is false: a managed space cannot be read-only (spaces CHECK).
func (ManagedSpace) ReadOnly() bool { return false }

// Supports: versions, the time machine and S3; not the read-only option.
func (ManagedSpace) Supports(f Feature) bool { return f != ReadOnlyOption }

func mapStorageErr(err error) error {
	if errors.Is(err, storage.ErrNotFound) {
		return errors.Join(ErrNotFound, err)
	}
	return err
}

// Stat describes a file's blob; a folder has none (ErrUnsupported).
func (m ManagedSpace) Stat(ctx context.Context, ref Ref) (Entry, error) {
	if ref.Dir || ref.Key == "" {
		return Entry{}, ErrUnsupported
	}
	info, err := m.Storage.Stat(ctx, ref.Key)
	if err != nil {
		return Entry{}, mapStorageErr(err)
	}
	return Entry{Size: info.Size, ModTime: info.ModTime}, nil
}

// List is ErrUnsupported: a managed space is listed from the database.
func (ManagedSpace) List(context.Context, Ref) ([]Entry, error) { return nil, ErrUnsupported }

// Open opens a file's blob.
func (m ManagedSpace) Open(ctx context.Context, ref Ref) (storage.Object, error) {
	if ref.Dir || ref.Key == "" {
		return nil, ErrUnsupported
	}
	obj, err := m.Storage.Open(ctx, ref.Key)
	return obj, mapStorageErr(err)
}

// Write stores r under a new key; dir, name and opts are the database's
// business (a replaced file keeps its blob for the trash).
func (m ManagedSpace) Write(ctx context.Context, _ Ref, _ string, r io.Reader, _ WriteOptions) (Ref, Entry, error) {
	key := uuid.NewString()
	n, err := m.Storage.Put(ctx, key, r)
	if err != nil {
		return Ref{}, Entry{}, err
	}
	return Ref{Key: key}, Entry{Size: n}, nil
}

// Mkdir has nothing to do: folders only exist in the database.
func (ManagedSpace) Mkdir(context.Context, Ref, string) (Ref, error) { return Ref{Dir: true}, nil }

// Rename has nothing to do.
func (ManagedSpace) Rename(_ context.Context, ref Ref, _ string) (Ref, error) { return ref, nil }

// Move has nothing to do.
func (ManagedSpace) Move(_ context.Context, ref Ref, _ Ref, _ string) (Ref, error) { return ref, nil }

// Trash has nothing to do: the blob stays until the node is deleted for good.
func (ManagedSpace) Trash(_ context.Context, ref Ref, _ string) (Ref, error) { return ref, nil }

// Restore has nothing to do.
func (ManagedSpace) Restore(_ context.Context, trashed Ref, _ Ref, _ string) (Ref, error) {
	return trashed, nil
}

// Retrash has nothing to do.
func (ManagedSpace) Retrash(context.Context, Ref, Ref) error { return nil }

// Delete deletes a file's blob. The routes go through pending_blob_deletes
// (files.go) so that a crash or a storage that is down leaves nothing behind.
func (m ManagedSpace) Delete(ctx context.Context, ref Ref) error {
	if ref.Dir || ref.Key == "" {
		return nil
	}
	return m.Storage.Delete(ctx, ref.Key)
}

// PurgeLater does nothing in a managed space (Purger): blobs are deleted
// after the commit through pending_blob_deletes.
func (ManagedSpace) PurgeLater(context.Context, string) (string, error) { return "", nil }

// FinishPurge does nothing in a managed space (Purger).
func (ManagedSpace) FinishPurge(context.Context, string) error { return nil }
