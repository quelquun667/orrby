package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	tusd "github.com/tus/tusd/v2/pkg/handler"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// downStorage is a storage whose service is down: Put fails like S3 that
// does not answer, after reading part of the file.
type downStorage struct {
	storage.Storage
	puts int
}

func (d *downStorage) Put(_ context.Context, _ string, r io.Reader) (int64, error) {
	d.puts++
	_, _ = io.CopyN(io.Discard, r, 2)
	return 0, &storage.S3Error{Op: "put", Reason: storage.S3ReasonRefused, Detail: "connection refused"}
}

// restart replaces the server with a new one on the same database and
// upload folder, like Orrby started again: the in-memory upload index and
// locks are gone.
func (u *uploadEnv) restart(blobs storage.Storage) {
	u.t.Helper()
	srv, err := NewServer(Options{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), DB: u.db, MountsDir: u.mounts,
		PasswordParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, Storage: blobs, UploadDir: u.srv.uploadDir,
	})
	if err != nil {
		u.t.Fatal(err)
	}
	srv.now = u.srv.now
	u.srv, u.h = srv, srv.Handler(testFrontend)
}

// TestUploadStorageDownKeepsTheTransfer: S3 does not answer when the last
// byte arrives. The client gets 503 storage_unavailable, no node points to
// a missing object, the upload stays whole on disk; after a restart with S3
// back, the client's HEAD finishes it.
func TestUploadStorageDownKeepsTheTransfer(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	working := u.srv.storage
	down := &downStorage{Storage: working}
	u.srv.storage = down
	loc := u.mustCreate(u.alexC, 6, u.alexMeta("down.txt"))
	wantError(t, u.patch(u.alexC, loc, 0, "abcdef"), http.StatusServiceUnavailable, "storage_unavailable")
	wantError(t, u.head(u.alexC, loc), http.StatusServiceUnavailable, "storage_unavailable")
	if down.puts != 2 {
		t.Errorf("%d Puts, want 2 (the finish, then the HEAD)", down.puts)
	}
	if n := u.count(`SELECT count(*) FROM nodes WHERE NOT is_dir`); n != 0 {
		t.Fatalf("%d file nodes while S3 is down, want 0", n)
	}
	if left := filesIn(t, u.blobDir); len(left) != 0 {
		t.Fatalf("storage holds %v", left)
	}
	if len(filesIn(t, u.srv.uploadDir)) == 0 {
		t.Fatal("the upload was deleted while S3 was down")
	}

	u.restart(working)
	rec := u.head(u.alexC, loc)
	wantStatus(t, rec, http.StatusOK)
	u.wantNode(rec.Header().Get(headerNodeID), "down.txt", "abcdef", "text/plain")
}

// TestUploadRefusedWhileStorageUnavailable: with the S3 keys unreadable (the
// secrets store locked), a new upload is refused at once, before any byte
// lands on the disk.
func TestUploadRefusedWhileStorageUnavailable(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	st := storage.Status{Kind: storage.KindS3, State: storage.StateVaultLocked}
	u.srv.storage = storage.NewHolder(storage.Unavailable{State: st.State}, st)
	wantError(t, u.create(u.alexC, 5, u.alexMeta("locked.txt")), http.StatusServiceUnavailable, "storage_unavailable")
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Fatalf("upload folder holds %v", left)
	}
}

type fullDiskUpload struct{ tusd.Upload }

func (fullDiskUpload) WriteChunk(context.Context, int64, io.Reader) (int64, error) {
	return 3, &fs.PathError{Op: "write", Path: "/data/uploads/x", Err: syscall.ENOSPC}
}

// TestUploadDiskFull: the upload folder's disk fills up during a PATCH
// (S3 may have room: the upload is written locally first). The client is
// told the server has no room, not "internal error".
func TestUploadDiskFull(t *testing.T) {
	t.Parallel()
	n, err := diskFullUpload{fullDiskUpload{}}.WriteChunk(t.Context(), 0, strings.NewReader("abcdef"))
	var te tusd.Error
	if n != 3 || !errors.As(err, &te) || te.HTTPResponse.StatusCode != http.StatusRequestEntityTooLarge ||
		!strings.Contains(te.HTTPResponse.Body, `"quota_exceeded"`) || !strings.Contains(te.HTTPResponse.Body, "free space") {
		t.Fatalf("WriteChunk on a full disk = %d, %#v", n, err)
	}
	if err := diskFullError(errors.New("other")); err.Error() != "other" {
		t.Errorf("diskFullError(other) = %v, want it unchanged", err)
	}
}

// TestUploadToMinio runs an upload into a real S3 service (see
// internal/storage/s3_minio_test.go for the variables): first unreachable
// (503, kept), then reachable: finished, stored under the prefix, read back
// by range, then deleted from S3 when the trash is emptied.
func TestUploadToMinio(t *testing.T) {
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := storage.S3Config{
		Endpoint: endpoint, Bucket: "orrby-api-" + fmt.Sprint(time.Now().UnixNano()), Prefix: "orrby/", PathStyle: true,
		AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")),
		SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY")),
	}
	s3, err := storage.NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := makeBucket(t, cfg); err != nil {
		t.Fatal(err)
	}

	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	downCfg := cfg
	downCfg.Endpoint = "http://" + ln.Addr().String()
	_ = ln.Close()
	unreachable, err := storage.NewS3(downCfg)
	if err != nil {
		t.Fatal(err)
	}

	u := newUploadEnv(t)
	holder := storage.NewHolder(unreachable, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	u.srv.storage = holder
	content := strings.Repeat("0123456789", 100_000)
	loc := u.mustCreate(u.alexC, len(content), u.alexMeta("video.mp4"))
	wantError(t, u.patch(u.alexC, loc, 0, content), http.StatusServiceUnavailable, "storage_unavailable")
	if n := u.count(`SELECT count(*) FROM nodes WHERE NOT is_dir`); n != 0 {
		t.Fatalf("%d file nodes while S3 is unreachable, want 0", n)
	}

	holder.Set(s3, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	rec := u.head(u.alexC, loc)
	wantStatus(t, rec, http.StatusOK)
	id := rec.Header().Get(headerNodeID)
	u.wantNode(id, "video.mp4", content, "text/plain") // digits: the content is text

	rec = u.do(http.MethodGet, "/api/v1/nodes/"+id+"/download", nil, withCookie(u.alexC), withHeader("Range", "bytes=999990-"))
	wantStatus(t, rec, http.StatusPartialContent)
	if got := rec.Body.String(); got != content[999990:] {
		t.Errorf("ranged download = %q, want %q", got, content[999990:])
	}

	n, err := u.srv.q.GetNode(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if err := u.srv.storage.Delete(t.Context(), n.ObjectKey.String); err != nil {
		t.Fatal(err)
	}
	if _, err := u.srv.storage.Stat(t.Context(), n.ObjectKey.String); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("Stat after Delete = %v, want ErrNotFound", err)
	}
}

// makeBucket creates cfg's bucket with the test keys and removes it, with
// what it holds, at the end of the test.
func makeBucket(t *testing.T, cfg storage.S3Config) error {
	t.Helper()
	c, err := minio.New(strings.TrimPrefix(cfg.Endpoint, "http://"), &minio.Options{
		Creds: credentials.NewStaticV4(cfg.AccessKey.Reveal(), cfg.SecretKey.Reveal(), ""), Region: "us-east-1",
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		return err
	}
	t.Cleanup(func() {
		ctx := context.Background()
		for obj := range c.ListObjects(ctx, cfg.Bucket, minio.ListObjectsOptions{Recursive: true}) {
			_ = c.RemoveObject(ctx, cfg.Bucket, obj.Key, minio.RemoveObjectOptions{})
		}
		_ = c.RemoveBucket(ctx, cfg.Bucket)
	})
	return c.MakeBucket(t.Context(), cfg.Bucket, minio.MakeBucketOptions{})
}

// TestCompleteUploadSurvivesALongStorageOutage: a complete upload whose
// finish is blocked by S3 down is not deleted by the daily cleanup after
// 24 hours: it is kept 7 days (168 h), then deleted.
func TestCompleteUploadSurvivesALongStorageOutage(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	working := u.srv.storage
	u.srv.storage = &downStorage{Storage: working}
	loc := u.mustCreate(u.alexC, 6, u.alexMeta("outage.txt"))
	wantError(t, u.patch(u.alexC, loc, 0, "abcdef"), http.StatusServiceUnavailable, "storage_unavailable")
	partial := u.mustCreate(u.alexC, 6, u.alexMeta("partial.txt"))
	wantStatus(t, u.patch(u.alexC, partial, 0, "abc"), http.StatusNoContent)

	// Three days without a write: the partial upload goes, the complete one stays.
	u.setUploadTimes(loc, u.clock.Add(-72*time.Hour), u.clock.Add(-72*time.Hour))
	u.setUploadTimes(partial, u.clock.Add(-72*time.Hour), u.clock.Add(-72*time.Hour))
	u.srv.cleanUploads(t.Context(), 24*time.Hour)
	wantError(t, u.head(u.alexC, loc), http.StatusServiceUnavailable, "storage_unavailable")
	wantStatus(t, u.head(u.alexC, partial), http.StatusNotFound)

	// S3 back: the finish succeeds with the bytes kept.
	u.restart(working)
	rec := u.head(u.alexC, loc)
	wantStatus(t, rec, http.StatusOK)
	u.wantNode(rec.Header().Get(headerNodeID), "outage.txt", "abcdef", "text/plain")
}

// TestCompleteUploadGoesAfterSevenDays: past 168 hours, a complete upload
// still not finished is deleted like any other.
func TestCompleteUploadGoesAfterSevenDays(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	u.srv.storage = &downStorage{Storage: u.srv.storage}
	loc := u.mustCreate(u.alexC, 6, u.alexMeta("old.txt"))
	wantError(t, u.patch(u.alexC, loc, 0, "abcdef"), http.StatusServiceUnavailable, "storage_unavailable")
	u.setUploadTimes(loc, u.clock.Add(-169*time.Hour), u.clock.Add(-169*time.Hour))
	u.srv.cleanUploads(t.Context(), 24*time.Hour)
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Fatalf("upload folder holds %v after 169 hours, want nothing", left)
	}
}
