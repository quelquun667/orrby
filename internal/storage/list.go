package storage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/minio/minio-go/v7"
)

// Listed is an object a List found: its key and what the storage says of it.
// ModTime is the storage's date for the object: the file's modification
// time (for an adopted upload, its last write, which may be days old), or
// S3's LastModified, from the service's clock.
type Listed struct {
	Key  string
	Info Info
}

// ErrNotListable is returned by a storage that cannot list its objects, or
// will not because its objects cannot be told from another application's
// (an S3 bucket without a prefix).
var ErrNotListable = errors.New("storage: cannot list objects")

// Lister is implemented by a storage that can list its objects, for the
// sweep of the objects no row points to (internal/api/orphans.go).
type Lister interface {
	// List calls fn for every object whose name is a key Orrby makes
	// (ValidKey), in no set order, and skips everything else. It stops at
	// fn's first error and returns it. Any error means the listing is
	// incomplete; nil means every object was seen.
	List(ctx context.Context, fn func(Listed) error) error
}

var (
	_ Lister = (*Local)(nil)
	_ Lister = (*S3)(nil)
)

// List walks <root>/objects and <root>/thumbs. Only regular files at
// <dir>/<first 2 characters of the key>/<key> count: a file named
// otherwise, a link, a file in the wrong folder or anything in tmp is not an
// object and is never listed. A file deleted during the walk is skipped.
// Each folder is read whole, one at a time: a few hundred entries for a
// store of 100 000 objects, so the memory stays small.
func (l *Local) List(ctx context.Context, fn func(Listed) error) error {
	for _, top := range []struct{ dir, prefix string }{{"objects", ""}, {"thumbs", ThumbPrefix}} {
		subs, err := os.ReadDir(filepath.Join(l.root, top.dir))
		if err != nil {
			return fmt.Errorf("storage: list %s: %w", top.dir, err)
		}
		for _, sub := range subs {
			if !sub.IsDir() || len(sub.Name()) != 2 {
				continue
			}
			if err := l.listDir(ctx, top.dir, top.prefix, sub.Name(), fn); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *Local) listDir(ctx context.Context, dir, prefix, sub string, fn func(Listed) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := os.ReadDir(filepath.Join(l.root, dir, sub))
	if err != nil {
		return fmt.Errorf("storage: list %s/%s: %w", dir, sub, err)
	}
	for _, e := range entries {
		name := e.Name()
		key := prefix + name
		if !e.Type().IsRegular() || !ValidKey(key) || name[:2] != sub {
			continue
		}
		info, err := e.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("storage: list %s: %w", key, err)
		}
		if err := fn(Listed{Key: key, Info: Info{Size: info.Size(), ModTime: info.ModTime()}}); err != nil {
			return err
		}
	}
	return nil
}

// List lists the objects under the prefix, a page of 1000 at a time
// (minio-go follows the continuation tokens). A name under the prefix that
// is not <prefix><key> is skipped. With no prefix it returns ErrNotListable:
// the bucket may hold another application's objects named like keys. An
// error of the service, a page that says more follows without saying where,
// or a cancelled ctx ends the listing with an error.
func (s *S3) List(ctx context.Context, fn func(Listed) error) error {
	if s.cfg.Prefix == "" {
		return fmt.Errorf("%w: an S3 bucket without a prefix may hold another application's objects", ErrNotListable)
	}
	lctx, cancel := context.WithCancel(ctx)
	defer cancel() // stops minio-go's listing goroutine on an early return
	for obj := range s.client.ListObjects(lctx, s.cfg.Bucket, minio.ListObjectsOptions{Prefix: s.cfg.Prefix, Recursive: true}) {
		if obj.Err != nil {
			return s.wrap(ctx, "list", obj.Err)
		}
		key, ok := strings.CutPrefix(obj.Key, s.cfg.Prefix)
		if !ok || !ValidKey(key) {
			continue
		}
		size := obj.Size
		if cryptKey(key) {
			size = s.listedSize(size)
		}
		if err := fn(Listed{Key: key, Info: Info{Size: size, ModTime: obj.LastModified}}); err != nil {
			return err
		}
	}
	// The channel also closes, without an error item, when ctx ends.
	return ctx.Err()
}
