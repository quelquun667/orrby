package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// staleRecorder is a storage that keeps abandoned multipart uploads: it
// records the age the cleanup passes to AbortStale.
type staleRecorder struct {
	storage.Storage
	mu   sync.Mutex
	ages []time.Duration
}

func (s *staleRecorder) AbortStale(_ context.Context, olderThan time.Duration) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ages = append(s.ages, olderThan)
	return 0, nil
}

// TestCleanupAbortsOnlyPartsOlderThanAFinish: the hourly cleanup aborts the
// S3 multipart uploads older than StaleUploadAge of the finish's cap (7
// days), not older than its own maxAge (24 hours): a finish may still be
// sending them.
func TestCleanupAbortsOnlyPartsOlderThanAFinish(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	rec := &staleRecorder{Storage: u.srv.storage}
	u.srv.storage = rec
	u.cleanOnce()
	want := storage.StaleUploadAge(uploadFinishCap)
	if len(rec.ages) != 1 || rec.ages[0] != want {
		t.Fatalf("AbortStale got %v, want once with %v", rec.ages, want)
	}
	if want < uploadFinishCap {
		t.Fatalf("StaleUploadAge %v is shorter than a finish (%v)", want, uploadFinishCap)
	}
}

// smallStorage is a storage whose largest object is max bytes, like S3's
// 5 TiB.
type smallStorage struct {
	storage.Storage
	max int64
}

func (s *smallStorage) MaxObjectSize() int64 { return s.max }

// tooLargePut is a storage that refuses every Put as too large.
type tooLargePut struct {
	storage.Storage
}

func (tooLargePut) Put(_ context.Context, key string, r io.Reader) (int64, error) {
	_, _ = io.Copy(io.Discard, r)
	return 0, fmt.Errorf("storage: s3 put %s: %w", key, storage.ErrTooLarge)
}

// TestUploadOverTheStorageMaxIsRefusedAtCreation: a file larger than the
// largest object of S3 is refused when its upload is created (413
// too_large), before any byte is sent.
func TestUploadOverTheStorageMaxIsRefusedAtCreation(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	u.srv.storage = &smallStorage{Storage: u.srv.storage, max: 4}
	wantError(t, u.create(u.alexC, 6, u.alexMeta("big.bin")), http.StatusRequestEntityTooLarge, "too_large")
	wantStatus(t, u.create(u.alexC, 4, u.alexMeta("fits.bin")), http.StatusCreated)
}

// TestUploadTooLargeForTheStorageIsFinal: when the storage refuses the
// finished file as too large, the last PATCH gets 413 too_large and the
// upload is deleted (sending it again changes nothing), with no node.
func TestUploadTooLargeForTheStorageIsFinal(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	u.srv.storage = tooLargePut{Storage: u.srv.storage}
	loc := u.mustCreate(u.alexC, 6, u.alexMeta("big.bin"))
	wantError(t, u.patch(u.alexC, loc, 0, "abcdef"), http.StatusRequestEntityTooLarge, "too_large")
	if n := u.nodeCount(); n != 0 {
		t.Fatalf("%d file nodes, want 0", n)
	}
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Fatalf("the refused upload is kept: %v", left)
	}
}
