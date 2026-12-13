package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
)

// Copier copies an object within the same storage, without the bytes
// going through Orrby when the storage can (S3 CopyObject / ComposeObject,
// Linux copy_file_range). dst must not exist.
//
// Like Put, a copy appears whole or not at all: a failed or cancelled Copy
// leaves nothing under dst. It returns the size of the copy. A missing
// source is ErrNotFound; a dst that exists is an error wrapping fs.ErrExist
// (nothing is replaced).
type Copier interface {
	Copy(ctx context.Context, srcKey, dstKey string) (int64, error)
}

var (
	_ Copier = (*Local)(nil)
	_ Copier = (*S3)(nil)
	_ Copier = (*Holder)(nil)
)

// CopyMethod is how an object is copied.
type CopyMethod int

const (
	// CopyServer: one request, the service copies the object itself
	// (S3 CopyObject).
	CopyServer CopyMethod = iota
	// CopyCompose: the service copies the object in parts (S3 multipart
	// upload with UploadPartCopy, minio-go's ComposeObject): CopyObject
	// refuses a source bigger than 5 GiB.
	CopyCompose
	// CopyStream: the bytes are read, then written (Open, then Put): the
	// service cannot copy by itself.
	CopyStream
)

func (m CopyMethod) String() string {
	switch m {
	case CopyServer:
		return "server"
	case CopyCompose:
		return "compose"
	case CopyStream:
		return "stream"
	}
	return fmt.Sprintf("CopyMethod(%d)", int(m))
}

// s3MaxCopyObject is the biggest source S3's CopyObject takes, 5 GiB; a
// bigger one is copied in parts.
const s3MaxCopyObject = 5 << 30

// CopyPlan picks how to copy an object of size bytes: serverCopy says the
// service copies objects itself (false once it answered NotImplemented).
func CopyPlan(size int64, serverCopy bool) CopyMethod {
	switch {
	case !serverCopy:
		return CopyStream
	case size <= s3MaxCopyObject:
		return CopyServer
	}
	return CopyCompose
}

// Copy lets the current storage copy the object itself when it can (local,
// S3), and otherwise reads it and puts it back (streamCopy). A storage that
// is not configured answers ErrUnavailable. Through the gate.
func (h *Holder) Copy(ctx context.Context, srcKey, dstKey string) (int64, error) {
	s, release, err := h.BeginWrite(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	if c, ok := s.(Copier); ok {
		return c.Copy(ctx, srcKey, dstKey)
	}
	return streamCopy(ctx, s, srcKey, dstKey)
}

// streamCopy copies by reading the object and putting it under dstKey: for
// a storage that cannot copy by itself. It refuses a dstKey that exists.
func streamCopy(ctx context.Context, s Storage, srcKey, dstKey string) (int64, error) {
	if !ValidKey(srcKey) || !ValidKey(dstKey) {
		return 0, ErrInvalidKey
	}
	if srcKey == dstKey {
		return 0, fmt.Errorf("storage: copy %s: %w", dstKey, fs.ErrExist)
	}
	if _, err := s.Stat(ctx, dstKey); err == nil {
		return 0, fmt.Errorf("storage: copy %s: %w", dstKey, fs.ErrExist)
	} else if !errors.Is(err, ErrNotFound) {
		return 0, err
	}
	obj, err := s.Open(ctx, srcKey)
	if err != nil {
		return 0, err
	}
	defer obj.Close() //nolint:errcheck // read only
	size := obj.Info().Size
	n, err := s.Put(ctx, dstKey, SizedReader(obj, size))
	if err != nil {
		return 0, err
	}
	if n != size {
		// The source changed under the read: never keep a short copy.
		_ = s.Delete(context.WithoutCancel(ctx), dstKey)
		return 0, fmt.Errorf("storage: copy %s: wrote %d bytes of %d", dstKey, n, size)
	}
	return n, nil
}

// SizedReader returns r, which holds size bytes, with how many bytes are
// left (Len), so S3's Put knows the size and picks its part size
// (readerSize) instead of stopping at 156.25 GiB. The move of the storage
// reads its objects through it (163 MB of peak memory without the size, 46
// with it: measured by the study of 1.10.0).
func SizedReader(r io.Reader, size int64) io.Reader { return &sizedReader{r: r, left: size} }

// sizedReader is an object being read, with how many bytes are left (Len).
type sizedReader struct {
	r    io.Reader
	left int64
}

func (s *sizedReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	s.left -= int64(n)
	return n, err
}

func (s *sizedReader) Len() int { return int(max(s.left, 0)) }
