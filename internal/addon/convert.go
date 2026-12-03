package addon

import (
	"context"
	"errors"
)

// Errors of a conversion (Converter), besides ErrNotFound (the file is
// gone, or changed while it was read), ErrForbidden (the owner may no
// longer read it or add a file to its folder), ErrQuotaExceeded,
// ErrDiskFull, ErrUnreadable (ffmpeg could not read it) and
// ErrToolsUnavailable (try again later).
var (
	// ErrTooLarge: the file or its result is larger than the limits (bytes
	// or pixels).
	ErrTooLarge = errors.New("addon: larger than the limit")
	// ErrTooLong: the media lasts longer than the limit of the conversion.
	ErrTooLong = errors.New("addon: longer than the limit")
	// ErrUnsupported: the file has no stream the conversion reads (a
	// sound asked to become a picture, a type announced wrongly).
	ErrUnsupported = errors.New("addon: not a file this conversion reads")
	// ErrTimedOut: the conversion took longer than its deadline.
	ErrTimedOut = errors.New("addon: the job took longer than its limit")
)

// Converter runs conversions through the Tools service (or the local
// ffmpeg) for an addon whose Manifest says NeedsTools: ffmpeg reads the
// file through a job token and writes the result to a pipe only, and the
// core stores it as a new file next to the original, as the owner, with the
// rights and the quota of an upload. The original is never changed.
type Converter interface {
	// Available reports whether conversions can run now (Tools.Available).
	Available(ctx context.Context) bool
	// Room returns how many bytes owner may still add next to the file
	// nodeID: limited is false when no quota applies. ErrNotFound when the
	// owner may not see the file.
	Room(ctx context.Context, owner UserID, nodeID string) (left int64, limited bool, err error)
	// Convert runs c and returns the file it made. The rights are checked
	// again before ffmpeg starts and in the transaction that creates the
	// file. A second call with the same Key returns the file the first one
	// made (a run after a stop that came after the commit).
	Convert(ctx context.Context, c Conversion) (Node, error)
	// Discard removes the partial output an interrupted Convert with key
	// left. Safe to call when there is none.
	Discard(ctx context.Context, key string) error
}

// Conversion is one conversion of a file.
type Conversion struct {
	// Owner is the account that asked: the file is added as them.
	Owner UserID
	// NodeID is the file to convert.
	NodeID string
	// Action is the id of an action of internal/addons/convert/actions,
	// and MaxSide its size option (0: none).
	Action  string
	MaxSide int
	// Name is the new file's name; a taken name becomes "name (2).ext".
	Name string
	// Key names the conversion once and for all (a task's id).
	Key string
	// MaxSize caps the result in bytes (0: the service's limit); the
	// owner's quota caps it too.
	MaxSize int64
	// Estimate is the expected size, checked against the quota and the
	// free disk before anything runs.
	Estimate int64
	// Progress, when set, receives the fraction done, from 0 to 1.
	Progress func(float64)
}
