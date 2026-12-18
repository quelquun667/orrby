package storage

import (
	"context"
	"io"
)

// CheckedPutter is a storage that can check what it receives as it goes.
type CheckedPutter interface {
	// PutChecked stores exactly size bytes of r under key, with the
	// integrity checks of the service (S3: Content-MD5 of each part).
	PutChecked(ctx context.Context, key string, r io.Reader, size int64) (int64, error)
}

var _ CheckedPutter = (*S3)(nil)

// PutChecked is Put with the size given and the Content-MD5 of each part
// sent: the service refuses a part damaged on the way. Only the move of the
// storage uses it (its reader is not an io.ReaderAt: minio-go sends in
// order, one part of 16 MiB in memory at a time, and an object of 16 MiB
// at most is read whole before it is sent). A reader that yields fewer than
// size bytes fails, and nothing stays.
func (s *S3) PutChecked(ctx context.Context, key string, r io.Reader, size int64) (int64, error) {
	if s.sealing() && cryptKey(key) {
		return s.putCheckedSealed(ctx, key, r, size)
	}
	return s.putObject(ctx, key, r, size, true, nil)
}
