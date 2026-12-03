package addon

import (
	"context"
	"errors"
	"io"
)

// Errors of Blobs, besides ErrNotFound, ErrForbidden, ErrQuotaExceeded,
// ErrDiskFull and ErrInvalidRequest (a key or a name that is not valid).
var (
	// ErrExists: the addon already keeps an object under this key.
	ErrExists = errors.New("addon: an object with this key exists")
	// ErrSizeMismatch: the content is shorter or longer than announced;
	// nothing is kept.
	ErrSizeMismatch = errors.New("addon: the content is not the announced size")
)

// Blobs is an addon's own store of objects (#247): files that wait outside
// the person's files, in the storage of Orrby (local or S3), each counted
// in its owner's quota until it is deleted or saved as a file. A key is
// 1 to 128 characters of a-z, 0-9, ".", "_" and "-", starting with a
// letter or a digit; the keys of two addons never meet. Deleting the
// owner's account, or erasing the addon, deletes its objects.
type Blobs interface {
	// Room returns how many bytes owner may still add to their quota;
	// limited is false when no quota applies. ErrNotFound for an account
	// that is gone, ErrForbidden for a disabled one.
	Room(ctx context.Context, owner UserID) (left int64, limited bool, err error)
	// Put stores exactly size bytes of r under key for owner, counted in
	// owner's quota until Delete: ErrQuotaExceeded, ErrDiskFull (a local
	// storage), ErrExists, ErrSizeMismatch. A failed Put keeps nothing.
	Put(ctx context.Context, owner UserID, key string, r io.Reader, size int64) error
	// PutNode copies the live file nodeID, which owner may open, the same
	// way: ErrNotFound when the file is gone or owner may not open it.
	PutNode(ctx context.Context, owner UserID, key, nodeID string) error
	// Open opens the object, with its size; ErrNotFound when there is
	// none. It seeks, so http.ServeContent answers Range requests.
	Open(ctx context.Context, key string) (io.ReadSeekCloser, int64, error)
	// Delete deletes the object; a missing key is not an error.
	Delete(ctx context.Context, key string) error
	// Keys lists the keys of the addon's objects, in order, so that it can
	// delete the ones it no longer knows. An object is listed only once
	// its Put has ended: one being written never is.
	Keys(ctx context.Context) ([]string, error)
	// SaveAs adds the object to the folder folderID ("" for the root of
	// owner's own space) as a file named name, as owner, with the rules of
	// an upload: the right to add a file there (ErrForbidden, or
	// ErrNotFound for a folder owner does not see), a taken name becomes
	// "name (2).ext", and the quota of that space, counted once (the
	// object leaves owner's count as the file enters the space's:
	// ErrQuotaExceeded). The object is gone after it. Called again by owner
	// once the object is a file, it returns that file while it is live: a
	// save interrupted before the addon wrote it down resumes. Delete, or a
	// new Put under the key, forgets it.
	SaveAs(ctx context.Context, owner UserID, key, folderID, name string) (Node, error)
}
