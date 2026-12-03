package api

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// slowSender is a storage like S3 on a slow line: it reads the whole file
// at once (a part), then sends it for several idle periods, reporting the
// bytes as they go out when the reader asks for it (storage.SendReporter).
type slowSender struct {
	storage.Storage
	step  time.Duration
	steps int
}

func (s *slowSender) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	rep, _ := r.(storage.SendReporter)
	for range s.steps {
		select {
		case <-ctx.Done():
			return 0, context.Cause(ctx)
		case <-time.After(s.step):
		}
		if rep != nil {
			rep.Sent(1)
		}
	}
	return s.Storage.Put(ctx, key, bytes.NewReader(data))
}

// TestUploadFinishOnASlowStorageThatProgresses: a transfer to the storage
// that lasts several times the idle delay, but sends bytes all along, is not
// cancelled as stalled: every byte sent counts, not only each part read.
func TestUploadFinishOnASlowStorageThatProgresses(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	u.srv.uploads.finishIdle = 150 * time.Millisecond
	u.srv.storage = &slowSender{Storage: u.srv.storage, step: 50 * time.Millisecond, steps: 12}
	loc := u.mustCreate(u.alexC, 6, u.alexMeta("slow.txt"))
	wantStatus(t, u.patch(u.alexC, loc, 0, "abcdef"), http.StatusNoContent)
	if n := u.nodeCount(); n != 1 {
		t.Fatalf("%d file nodes, want 1", n)
	}
}

// TestUploadStorageDownSaysWhenToRetry: a PATCH answered 503
// storage_unavailable carries Retry-After, like the HEAD, so the client
// waits as told instead of giving up after its own few retries.
func TestUploadStorageDownSaysWhenToRetry(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	u.srv.storage = &downStorage{Storage: u.srv.storage}
	loc := u.mustCreate(u.alexC, 6, u.alexMeta("down.txt"))
	for _, rec := range []*httptest.ResponseRecorder{u.patch(u.alexC, loc, 0, "abcdef"), u.head(u.alexC, loc)} {
		wantError(t, rec, http.StatusServiceUnavailable, "storage_unavailable")
		if got := rec.Header().Get("Retry-After"); got != storageRetryAfter {
			t.Errorf("Retry-After %q, want %q", got, storageRetryAfter)
		}
	}
}
