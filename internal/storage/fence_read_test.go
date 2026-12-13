package storage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minio/minio-go/v7"
)

// ReadFence on the local disk: absent is ErrNotFound, an empty fence reads
// empty, a long one is cut at fenceReadMax, a directory is a plain error.
func TestReadFenceLocal(t *testing.T) {
	root := t.TempDir()
	l, err := NewLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := l.ReadFence(ctx, "orrby-move-fence-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("absent: %v", err)
	}
	if err := l.PutFence(ctx, "orrby-move-fence-1", nil); err != nil {
		t.Fatal(err)
	}
	if b, err := l.ReadFence(ctx, "orrby-move-fence-1"); err != nil || len(b) != 0 {
		t.Fatalf("empty: %q %v", b, err)
	}
	if err := l.PutFence(ctx, "orrby-move-fence-2", bytes.Repeat([]byte("a"), 1000)); err != nil {
		t.Fatal(err)
	}
	if b, err := l.ReadFence(ctx, "orrby-move-fence-2"); err != nil || len(b) != fenceReadMax {
		t.Fatalf("long: %d %v", len(b), err)
	}
	if err := os.Mkdir(filepath.Join(root, "orrby-move-fence-3"), 0o700); err != nil {
		t.Fatal(err)
	}
	if b, err := l.ReadFence(ctx, "orrby-move-fence-3"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("directory: %q %v (want a plain error)", b, err)
	}
	if _, err := l.ReadFence(ctx, "../x"); !errors.Is(err, ErrInvalidFence) {
		t.Fatalf("name: %v", err)
	}
}

// ReadFence on S3, with and without a prefix: the same answers as on the
// local disk, and a bucket gone is an error, never an empty fence.
func TestReadFenceS3(t *testing.T) {
	for _, prefix := range []string{"", "files/"} {
		cfg := minioConfig(t)
		cfg.Prefix = prefix
		s, err := NewS3(cfg)
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		if _, err := s.ReadFence(ctx, "orrby-move-fence-1"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("[%q] absent: %v", prefix, err)
		}
		if err := s.PutFence(ctx, "orrby-move-fence-1", []byte("tok-1")); err != nil {
			t.Fatal(err)
		}
		if b, err := s.ReadFence(ctx, "orrby-move-fence-1"); err != nil || string(b) != "tok-1" {
			t.Fatalf("[%q] read: %q %v", prefix, b, err)
		}
		if err := s.PutFence(ctx, "orrby-move-fence-2", nil); err != nil {
			t.Fatal(err)
		}
		if b, err := s.ReadFence(ctx, "orrby-move-fence-2"); err != nil || len(b) != 0 {
			t.Fatalf("[%q] empty: %q %v", prefix, b, err)
		}
		if err := s.PutFence(ctx, "orrby-move-fence-3", []byte(strings.Repeat("b", 1000))); err != nil {
			t.Fatal(err)
		}
		if b, err := s.ReadFence(ctx, "orrby-move-fence-3"); err != nil || len(b) != fenceReadMax {
			t.Fatalf("[%q] long: %d %v", prefix, len(b), err)
		}
		// Bucket gone: an error that is not ErrNotFound (never "the fence is gone").
		admin := adminClient(t, cfg)
		removeBucket(admin, cfg.Bucket)
		_, err = s.ReadFence(ctx, "orrby-move-fence-1")
		if err == nil || errors.Is(err, ErrNotFound) {
			t.Fatalf("[%q] bucket gone: %v", prefix, err)
		}
		_ = minio.MakeBucketOptions{}
	}
}
