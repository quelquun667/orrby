package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/minio/minio-go/v7"
)

// A fence is a small object the storage move writes to the storage it
// leaves, at the switch (internal/storagemove). Its name is never a key: no
// List sees it, no sweep and no erase by key touches it. Before the old
// storage is erased, every object's ModTime is compared to the fence's, read
// on the same service: a later object means something else writes there.
// Used by the storage move only.

// fencePattern is the only form a fence name takes: it can never be a key
// nor escape the storage root.
var fencePattern = regexp.MustCompile(`^orrby-move-fence-[0-9]{1,19}$`)

// ErrInvalidFence is returned for a name that is not a fence's.
var ErrInvalidFence = errors.New("storage: invalid fence name")

// Fencer is a storage that takes a fence.
type Fencer interface {
	// PutFence writes body under name, replacing it.
	PutFence(ctx context.Context, name string, body []byte) error
	// StatFence describes the fence. ErrNotFound if there is none.
	StatFence(ctx context.Context, name string) (Info, error)
	// DeleteFence removes the fence. A missing one is not an error.
	DeleteFence(ctx context.Context, name string) error
}

// FenceReader is a storage whose fence can be read back: the storage move
// reads there the sweep token it wrote at the switch (internal/storagemove,
// the erase of the old storage).
type FenceReader interface {
	// ReadFence returns the fence's body, at most fenceReadMax bytes.
	// ErrNotFound if there is none.
	ReadFence(ctx context.Context, name string) ([]byte, error)
}

// fenceReadMax bounds what ReadFence reads: a fence holds a sweep token.
const fenceReadMax = 256

var (
	_ Fencer      = (*Local)(nil)
	_ Fencer      = (*S3)(nil)
	_ FenceReader = (*Local)(nil)
	_ FenceReader = (*S3)(nil)
)

func (l *Local) fencePath(name string) (string, error) {
	if !fencePattern.MatchString(name) {
		return "", ErrInvalidFence
	}
	return filepath.Join(l.root, name), nil
}

// PutFence writes the fence at the root, beside objects/ and thumbs/: a
// temporary file synced, then renamed.
func (l *Local) PutFence(_ context.Context, name string, body []byte) error {
	p, err := l.fencePath(name)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Join(l.root, "tmp"), "put-fence-")
	if err != nil {
		return fmt.Errorf("storage: fence: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("storage: fence: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("storage: fence: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("storage: fence: %w", err)
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return fmt.Errorf("storage: fence: %w", err)
	}
	return nil
}

// StatFence describes the fence.
func (l *Local) StatFence(_ context.Context, name string) (Info, error) {
	p, err := l.fencePath(name)
	if err != nil {
		return Info{}, err
	}
	fi, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return Info{}, ErrNotFound
	}
	if err != nil {
		return Info{}, fmt.Errorf("storage: fence: %w", err)
	}
	return Info{Size: fi.Size(), ModTime: fi.ModTime()}, nil
}

// DeleteFence removes the fence.
func (l *Local) DeleteFence(_ context.Context, name string) error {
	p, err := l.fencePath(name)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("storage: fence: %w", err)
	}
	return nil
}

// ReadFence reads the fence back.
func (l *Local) ReadFence(_ context.Context, name string) ([]byte, error) {
	p, err := l.fencePath(name)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p) //nolint:gosec // p is the root joined with a name fencePattern checked
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: fence: %w", err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, fenceReadMax))
	if err != nil {
		return nil, fmt.Errorf("storage: fence: %w", err)
	}
	return b, nil
}

func (s *S3) fenceName(name string) (string, error) {
	if !fencePattern.MatchString(name) {
		return "", ErrInvalidFence
	}
	return s.cfg.Prefix + name, nil
}

// PutFence writes the fence under the prefix.
func (s *S3) PutFence(ctx context.Context, name string, body []byte) error {
	n, err := s.fenceName(name)
	if err != nil {
		return err
	}
	if _, err := s.client.PutObject(ctx, s.cfg.Bucket, n, bytes.NewReader(body), int64(len(body)),
		minio.PutObjectOptions{ContentType: "application/octet-stream"}); err != nil {
		return s.wrap(ctx, "put fence", err)
	}
	return nil
}

// StatFence describes the fence, LastModified from the service's clock.
func (s *S3) StatFence(ctx context.Context, name string) (Info, error) {
	n, err := s.fenceName(name)
	if err != nil {
		return Info{}, err
	}
	oi, err := s.stat(ctx, n)
	if err != nil {
		return Info{}, err
	}
	return Info{Size: oi.Size, ModTime: oi.LastModified}, nil
}

// DeleteFence removes the fence.
func (s *S3) DeleteFence(ctx context.Context, name string) error {
	n, err := s.fenceName(name)
	if err != nil {
		return err
	}
	err = s.client.RemoveObject(ctx, s.cfg.Bucket, n, minio.RemoveObjectOptions{})
	if err == nil || isS3NotFound(err) && minio.ToErrorResponse(err).Code != "NoSuchBucket" {
		return nil
	}
	return s.wrap(ctx, "delete fence", err)
}

// ReadFence reads the fence back: ErrNotFound when the object is gone, as
// StatFence says it.
func (s *S3) ReadFence(ctx context.Context, name string) ([]byte, error) {
	n, err := s.fenceName(name)
	if err != nil {
		return nil, err
	}
	if _, err := s.stat(ctx, n); err != nil {
		return nil, err
	}
	obj, err := s.client.GetObject(ctx, s.cfg.Bucket, n, minio.GetObjectOptions{})
	if err != nil {
		return nil, s.wrap(ctx, "read fence", err)
	}
	defer func() { _ = obj.Close() }()
	b, err := io.ReadAll(io.LimitReader(obj, fenceReadMax))
	if err != nil {
		if isS3NotFound(err) {
			return nil, ErrNotFound
		}
		return nil, s.wrap(ctx, "read fence", err)
	}
	return b, nil
}

// HasPrefix tells whether the S3 keeps its objects under a prefix: one
// without lists nothing (List returns ErrNotListable).
func (s *S3) HasPrefix() bool { return s.cfg.Prefix != "" }

// ListAllNames calls fn for every object of the bucket, whatever its name,
// with the name in the bucket (prefix included). It reads and never
// changes: the storage move uses it only to refuse an erase when anything in
// a bucket without a prefix is newer than its fence. Any error means the
// listing is incomplete.
func (s *S3) ListAllNames(ctx context.Context, fn func(name string, info Info) error) error {
	lctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for obj := range s.client.ListObjects(lctx, s.cfg.Bucket, minio.ListObjectsOptions{Recursive: true}) {
		if obj.Err != nil {
			return s.wrap(ctx, "list", obj.Err)
		}
		if err := fn(obj.Key, Info{Size: obj.Size, ModTime: obj.LastModified}); err != nil {
			return err
		}
	}
	return ctx.Err()
}
