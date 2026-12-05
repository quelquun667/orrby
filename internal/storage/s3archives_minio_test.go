package storage

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
)

// S3Archives against a real S3 service (see minioConfig: skipped without
// one).

func minioArchives(t *testing.T) (*S3Archives, S3Config) {
	t.Helper()
	cfg := minioConfig(t)
	cfg.Prefix = "orrby-backups/"
	a, err := NewS3Archives(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return a, cfg
}

// heapPeak samples the heap in use until stop is called, and returns how
// far it rose above where it was at the start.
func heapPeak() (stop func() uint64) {
	var ms runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&ms)
	base, peak := ms.HeapInuse, ms.HeapInuse
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(2 * time.Millisecond)
		defer tick.Stop()
		for {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			peak = max(peak, m.HeapInuse)
			select {
			case <-done:
				return
			case <-tick.C:
			}
		}
	})
	return func() uint64 {
		close(done)
		wg.Wait()
		return peak - base
	}
}

// TestS3ArchivesMinioPutOpenRemove: a 40 MiB file goes in parts read in
// place (the heap stays under one part), the bytes sent are reported, no
// multipart upload is left; it reads back from an offset with the same
// SHA-256; Remove removes it, and again succeeds.
func TestS3ArchivesMinioPutOpenRemove(t *testing.T) {
	a, cfg := minioArchives(t)
	path, data := randomFile(t, 40<<20)
	f, err := os.Open(path) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var sent atomic.Int64
	stop := heapPeak()
	err = a.Put(t.Context(), archiveA, f, int64(len(data)), func(n int64) { sent.Add(n) })
	rise := stop()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Put of %d MiB: heap rose by %.1f MiB at most", len(data)>>20, float64(rise)/(1<<20))
	if rise >= s3PartSize {
		t.Errorf("the heap rose by %d bytes, a part or more (%d): the file is not read in place", rise, s3PartSize)
	}
	if sent.Load() != int64(len(data)) {
		t.Errorf("sent reported %d bytes, want %d", sent.Load(), len(data))
	}
	objects, uploads := leftovers(t, adminClient(t, cfg), cfg.Bucket)
	if !slices.Equal(objects, []string{cfg.Prefix + archiveA}) || len(uploads) != 0 {
		t.Errorf("bucket holds %v, uploads %v", objects, uploads)
	}
	st, err := a.Stat(t.Context(), archiveA)
	if err != nil || st.Size != int64(len(data)) || st.ETag == "" {
		t.Fatalf("Stat = %+v, %v", st, err)
	}
	const offset = 25<<20 + 12345
	body, err := a.OpenAt(t.Context(), archiveA, offset, st.ETag)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	_, err = io.Copy(h, body)
	_ = body.Close()
	if want := sha256.Sum256(data[offset:]); err != nil || !bytes.Equal(h.Sum(nil), want[:]) {
		t.Errorf("the end read from %d differs (%v)", offset, err)
	}
	if err := a.Remove(t.Context(), archiveA); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Stat(t.Context(), archiveA); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stat after Remove = %v, want ErrNotFound", err)
	}
	if err := a.Remove(t.Context(), archiveA); err != nil {
		t.Errorf("Remove of a missing archive = %v", err)
	}
}

// TestS3ArchivesMinioList: one level under the prefix, archive names only:
// not a key of the storage, not a deeper name, not outside the prefix.
func TestS3ArchivesMinioList(t *testing.T) {
	a, cfg := minioArchives(t)
	admin := adminClient(t, cfg)
	for _, name := range []string{
		cfg.Prefix + archiveA, cfg.Prefix + "manual.orrby", cfg.Prefix + "0b5c2a6e-1f0b-4b8e-9d55-0e7c1c1f2a3b",
		cfg.Prefix + "sub/deep.orrby", cfg.Prefix + "notes.txt", "elsewhere.orrby", "orrby-backups-other/x.orrby",
	} {
		if _, err := admin.PutObject(t.Context(), cfg.Bucket, name, bytes.NewReader([]byte("x")), 1, minio.PutObjectOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	objs, truncated, err := a.List(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, o := range objs {
		names = append(names, o.Name)
	}
	if want := []string{"manual.orrby", archiveA}; !slices.Equal(names, want) || truncated {
		t.Errorf("List = %v, %v; want %v", names, truncated, want)
	}
	if objs, truncated, err = a.List(t.Context(), 1); err != nil || len(objs) != 1 || !truncated {
		t.Errorf("List(1) = %v, %v, %v", objs, truncated, err)
	}
}

// TestS3ArchivesMinioETagChanged: an archive replaced after its Stat is
// ErrArchiveChanged, from 0 or from an offset.
func TestS3ArchivesMinioETagChanged(t *testing.T) {
	a, cfg := minioArchives(t)
	admin := adminClient(t, cfg)
	put := func(s string) {
		if _, err := admin.PutObject(t.Context(), cfg.Bucket, cfg.Prefix+archiveA, bytes.NewReader([]byte(s)), int64(len(s)), minio.PutObjectOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	put("first version")
	st, err := a.Stat(t.Context(), archiveA)
	if err != nil {
		t.Fatal(err)
	}
	put("other version")
	for _, off := range []int64{0, 6} {
		if body, err := a.OpenAt(t.Context(), archiveA, off, st.ETag); !errors.Is(err, ErrArchiveChanged) {
			if err == nil {
				_ = body.Close()
			}
			t.Errorf("offset %d: err = %v, want ErrArchiveChanged", off, err)
		}
	}
}

// TestS3ArchivesMinioAbortUploads: the multipart uploads left for a name
// are aborted, those of another name are not.
func TestS3ArchivesMinioAbortUploads(t *testing.T) {
	a, cfg := minioArchives(t)
	core := minio.Core{Client: adminClient(t, cfg)}
	other := "orrby-backup-20261130T030000Z.orrby"
	for _, name := range []string{archiveA, archiveA, other} {
		if _, err := core.NewMultipartUpload(t.Context(), cfg.Bucket, cfg.Prefix+name, minio.PutObjectOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.AbortUploads(t.Context(), archiveA); err != nil {
		t.Fatal(err)
	}
	_, uploads := leftovers(t, core.Client, cfg.Bucket)
	if !slices.Equal(uploads, []string{cfg.Prefix + other}) {
		t.Errorf("uploads left %v, want only %s", uploads, other)
	}
	if err := a.AbortUploads(t.Context(), archiveA); err != nil {
		t.Errorf("AbortUploads with nothing left = %v", err)
	}
}
