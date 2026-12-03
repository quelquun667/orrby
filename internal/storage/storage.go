// Package storage keeps the blobs of managed spaces: one object per file
// version, named by a key the files service makes (a UUID). The database says
// which node points to which key; the storage only knows keys and bytes.
//
// Two implementations: Local (a folder on the server, here) and S3 (phase 3).
package storage

import (
	"context"
	"errors"
	"io"
	"regexp"
	"time"
)

// ErrNotFound is returned for a key that has no object.
var ErrNotFound = errors.New("storage: object not found")

// ErrInvalidKey is returned for a key that is not a lowercase UUID. Keys never
// come from users, so this is a bug, not a bad request.
var ErrInvalidKey = errors.New("storage: invalid key")

// keyPattern is a lowercase UUID, for a file, or "thumbs/" and a lowercase
// UUID, for a thumbnail (internal/api/previews.go): it can never escape the
// storage root.
var keyPattern = regexp.MustCompile(`^(?:thumbs/)?[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidKey reports whether key is a key the storage accepts.
func ValidKey(key string) bool { return keyPattern.MatchString(key) }

// ThumbPrefix starts the key of a thumbnail. Local keeps thumbnails in
// <root>/thumbs/<first 2 characters of the UUID>/<UUID>; S3 under
// <prefix>thumbs/<UUID>.
const ThumbPrefix = "thumbs/"

// Info describes a stored object.
type Info struct {
	Size    int64
	ModTime time.Time
}

// Object is an open object. It seeks, so http.ServeContent answers Range
// requests from it.
type Object interface {
	io.ReadSeekCloser
	Info() Info
}

// Storage stores and serves blobs. Every method is safe for concurrent use.
type Storage interface {
	// Put stores everything r yields under key and returns the size. The
	// object appears whole or not at all: a failed or cancelled Put leaves
	// nothing behind. Putting an existing key replaces it.
	Put(ctx context.Context, key string, r io.Reader) (int64, error)
	// Open opens the object for reading. ErrNotFound if there is none.
	Open(ctx context.Context, key string) (Object, error)
	// Stat describes the object. ErrNotFound if there is none.
	Stat(ctx context.Context, key string) (Info, error)
	// Delete removes the object. Deleting a missing key is not an error.
	Delete(ctx context.Context, key string) error
}

// Adopter is implemented by a storage that can take over a finished file on
// the same disk without copying it (a finished upload). The file at path is
// left in place, so a caller that fails to record the object still has it;
// the caller removes it once the object is recorded.
type Adopter interface {
	Adopt(ctx context.Context, key, path string) (int64, error)
}
