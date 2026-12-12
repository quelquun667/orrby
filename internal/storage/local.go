package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Local stores objects in a folder: <root>/objects/<first 2 characters of
// the key>/<key>. Writes go to <root>/tmp first, then are renamed into place,
// so an object is never seen half written.
type Local struct {
	root string
}

var (
	_ Storage = (*Local)(nil)
	_ Adopter = (*Local)(nil)
)

// NewLocal returns the storage in root (absolute), creating its folders.
func NewLocal(root string) (*Local, error) {
	if !filepath.IsAbs(root) {
		return nil, fmt.Errorf("storage: root %q is not absolute", root)
	}
	for _, dir := range []string{"objects", "thumbs", "tmp"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o750); err != nil {
			return nil, fmt.Errorf("storage: create %s: %w", dir, err)
		}
	}
	sweepTemp(filepath.Join(root, "tmp"), time.Now().Add(-tempMaxAge))
	return &Local{root: root}, nil
}

// tempMaxAge is the age past which a put-* or copy-* file of <root>/tmp is
// one a stop of Orrby left in the middle of a Put or a Copy: a write in
// progress keeps its file's time fresh, and nothing else is written there
// (the unfinished uploads live in their own folder).
const tempMaxAge = 24 * time.Hour

// sweepTemp deletes the put-* and copy-* files of dir last written before
// before: they are never renamed into place, and they fill the disk outside
// any quota. A folder, a link or any other name is left as it is.
func sweepTemp(dir string, before time.Time) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(name, "put-") && !strings.HasPrefix(name, "copy-") {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(before) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func (l *Local) path(key string) (string, error) {
	if !ValidKey(key) {
		return "", ErrInvalidKey
	}
	if id, ok := strings.CutPrefix(key, ThumbPrefix); ok {
		return filepath.Join(l.root, "thumbs", id[:2], id), nil
	}
	return filepath.Join(l.root, "objects", key[:2], key), nil
}

// Put writes r to a temporary file, syncs it, then renames it into place.
func (l *Local) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	dst, err := l.path(key)
	if err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(filepath.Join(l.root, "tmp"), "put-*")
	if err != nil {
		return 0, fmt.Errorf("storage: create temporary file: %w", err)
	}
	done := false
	defer func() {
		if !done {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	n, err := io.Copy(tmp, ctxReader{ctx: ctx, r: r})
	if err != nil {
		return 0, fmt.Errorf("storage: write %s: %w", key, err)
	}
	if err := tmp.Sync(); err != nil {
		return 0, fmt.Errorf("storage: sync %s: %w", key, err)
	}
	if err := tmp.Close(); err != nil {
		return 0, fmt.Errorf("storage: close %s: %w", key, err)
	}
	if err := l.place(tmp.Name(), dst); err != nil {
		return 0, err
	}
	done = true
	return n, nil
}

// Adopt stores the finished file at path under key without copying it: it
// syncs the file, hard-links it into place and syncs the folders the link
// lives in, so the object survives a power cut once Adopt returns. The file
// at path stays; the caller removes it once the object is recorded. Where a
// link is impossible (another file system, no hard links), the file is
// copied with Put.
func (l *Local) Adopt(ctx context.Context, key, path string) (int64, error) {
	dst, err := l.path(key)
	if err != nil {
		return 0, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0, fmt.Errorf("storage: adopt %s: %w", key, err)
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("storage: adopt %s: %s is not a regular file", key, path)
	}
	// tusd's file store never syncs what it writes.
	if err := syncPath(path); err != nil {
		return 0, fmt.Errorf("storage: sync %s: %w", key, err)
	}
	created, err := l.mkdirFor(dst)
	if err != nil {
		return 0, err
	}
	if err := os.Link(path, dst); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return 0, fmt.Errorf("storage: adopt %s: %w", key, err)
		}
		f, err := os.Open(path) //nolint:gosec // G304: path is a finished upload in the server's own upload folder
		if err != nil {
			return 0, fmt.Errorf("storage: adopt %s: %w", key, err)
		}
		defer f.Close() //nolint:errcheck // read only
		return l.Put(ctx, key, f)
	}
	if err := syncDirs(dst, created); err != nil {
		_ = os.Remove(dst)
		return 0, err
	}
	return info.Size(), nil
}

// localCopyChunk is how many bytes Copy hands the kernel at a time: between
// two, it checks the context, so a cancelled copy stops within one chunk.
// A variable for the tests.
var localCopyChunk int64 = 32 << 20

// Copy copies the object srcKey to dstKey, a key that must not exist. The
// bytes go from file to file in the kernel (io.Copy between two *os.File
// uses copy_file_range, which a file system such as Btrfs or XFS answers by
// sharing the blocks), into a temporary file that is synced, then linked
// into place: a link never replaces, so a dstKey that appeared meanwhile is
// refused too (fs.ErrExist). A failed or cancelled copy leaves nothing.
func (l *Local) Copy(ctx context.Context, srcKey, dstKey string) (int64, error) {
	src, err := l.path(srcKey)
	if err != nil {
		return 0, err
	}
	dst, err := l.path(dstKey)
	if err != nil {
		return 0, err
	}
	if _, err := os.Lstat(dst); err == nil {
		return 0, fmt.Errorf("storage: copy %s: %w", dstKey, fs.ErrExist)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return 0, fmt.Errorf("storage: copy %s: %w", dstKey, err)
	}
	in, err := os.Open(src) //nolint:gosec // G304: src is built from a key checked against keyPattern
	if errors.Is(err, fs.ErrNotExist) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("storage: copy %s: %w", srcKey, err)
	}
	defer in.Close() //nolint:errcheck // read only
	tmp, err := os.CreateTemp(filepath.Join(l.root, "tmp"), "copy-*")
	if err != nil {
		return 0, fmt.Errorf("storage: create temporary file: %w", err)
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	n, err := copyFileChunks(ctx, tmp, in)
	if err != nil {
		return 0, fmt.Errorf("storage: copy %s: %w", dstKey, err)
	}
	if err := tmp.Close(); err != nil {
		return 0, fmt.Errorf("storage: close %s: %w", dstKey, err)
	}
	if err := syncPath(tmp.Name()); err != nil {
		return 0, fmt.Errorf("storage: sync %s: %w", dstKey, err)
	}
	if err := l.placeNew(tmp.Name(), dst); err != nil {
		return 0, fmt.Errorf("storage: copy %s: %w", dstKey, err)
	}
	return n, nil
}

// copyFileChunks copies in to out, localCopyChunk bytes at a time, checking
// ctx before each. An *io.LimitedReader of an *os.File still takes the
// kernel's path (os.File.ReadFrom unwraps it).
func copyFileChunks(ctx context.Context, out, in *os.File) (int64, error) {
	var n int64
	for {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		m, err := io.Copy(out, io.LimitReader(in, localCopyChunk))
		n += m
		if err != nil || m < localCopyChunk {
			return n, err
		}
	}
}

// placeNew puts the synced file tmp at dst, never replacing a file there:
// a hard link fails on an existing dst (fs.ErrExist), then tmp is removed
// by the caller. Where the disk has no hard links, a rename after a check,
// with a short race left (keys are new UUIDs: nothing else writes them).
func (l *Local) placeNew(tmp, dst string) error {
	created, err := l.mkdirFor(dst)
	if err != nil {
		return err
	}
	if err := os.Link(tmp, dst); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return err
		}
		if _, serr := os.Lstat(dst); serr == nil {
			return fs.ErrExist
		}
		if err := os.Rename(tmp, dst); err != nil {
			return err
		}
	}
	return syncDirs(dst, created)
}

// mkdirFor creates the folder of dst if needed and reports whether it did.
func (l *Local) mkdirFor(dst string) (bool, error) {
	dir := filepath.Dir(dst)
	if _, err := os.Stat(dir); err == nil {
		return false, nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return false, fmt.Errorf("storage: create folder for %s: %w", filepath.Base(dst), err)
	}
	return true, nil
}

// syncDirs syncs the folder holding dst and, if that folder was just
// created, the folder holding it, so a new entry survives a power cut.
func syncDirs(dst string, created bool) error {
	dirs := []string{filepath.Dir(dst)}
	if created {
		dirs = append(dirs, filepath.Dir(dirs[0]))
	}
	for _, d := range dirs {
		if err := syncPath(d); err != nil {
			return fmt.Errorf("storage: sync folder %s: %w", d, err)
		}
	}
	return nil
}

// syncPath flushes a file or folder to the disk. A variable so tests can
// see what is synced.
var syncPath = func(p string) error {
	f, err := os.Open(p) //nolint:gosec // G304: p is a path the storage built
	if err != nil {
		return err
	}
	err = f.Sync()
	return errors.Join(err, f.Close())
}

func (l *Local) place(tmp, dst string) error {
	created, err := l.mkdirFor(dst)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return fmt.Errorf("storage: place %s: %w", filepath.Base(dst), err)
	}
	// The rename also drops tmp's entry from <root>/tmp; losing that in a
	// power cut only leaves a stray temporary file.
	return syncDirs(dst, created)
}

// Open opens the object's file.
func (l *Local) Open(_ context.Context, key string) (Object, error) {
	p, err := l.path(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p) //nolint:gosec // G304: p is built from a key checked against keyPattern
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: open %s: %w", key, err)
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("storage: stat %s: %w", key, err)
	}
	return &localObject{File: f, info: Info{Size: st.Size(), ModTime: st.ModTime()}}, nil
}

// Stat describes the object's file.
func (l *Local) Stat(_ context.Context, key string) (Info, error) {
	p, err := l.path(key)
	if err != nil {
		return Info{}, err
	}
	st, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return Info{}, ErrNotFound
	}
	if err != nil {
		return Info{}, fmt.Errorf("storage: stat %s: %w", key, err)
	}
	return Info{Size: st.Size(), ModTime: st.ModTime()}, nil
}

// Delete removes the object's file.
func (l *Local) Delete(_ context.Context, key string) error {
	p, err := l.path(key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("storage: delete %s: %w", key, err)
	}
	return nil
}

type localObject struct {
	*os.File
	info Info
}

func (o *localObject) Info() Info { return o.info }

// ctxReader stops a copy when ctx is done (a client that went away).
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
