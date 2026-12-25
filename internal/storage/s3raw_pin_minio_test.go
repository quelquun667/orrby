package storage

import (
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
)

// copyHookRT runs before once, just before the first CopyObject request
// goes to the service: after PromoteTemp's HEAD of the temporary, before
// the copy.
type copyHookRT struct {
	rt     http.RoundTripper
	before func()
	done   atomic.Bool
}

func (c *copyHookRT) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPut && r.Header.Get("X-Amz-Copy-Source") != "" && c.done.CompareAndSwap(false, true) {
		c.before()
	}
	return c.rt.RoundTrip(r)
}

// TestS3RawPromotePinnedAtCopy (#142 point 4, MinIO): a temporary
// rewritten after PromoteTemp's HEAD, while its copy is on the way, is
// never promoted: the copy itself is pinned on the ETag the check read
// (412), not only the HEAD before it. The original stays.
func TestS3RawPromotePinnedAtCopy(t *testing.T) {
	cfg := moveBucketConfig(t)
	other, err := NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	key := uuid.NewString()
	hook := &copyHookRT{rt: s3Transport(false), before: func() {
		// Same size: only the ETag tells the two forms apart.
		if _, err := other.RawObjects().PutTemp(t.Context(), key, strings.NewReader("THE FORM CHANGED"), 16); err != nil {
			t.Error(err)
		}
	}}
	client, err := newS3Client(cfg, hook, 1)
	if err != nil {
		t.Fatal(err)
	}
	s := &S3{cfg: cfg, client: client, put: client.PutObject, sending: sendingFor(cfg)}
	if _, err := other.Put(t.Context(), key, strings.NewReader("the original")); err != nil {
		t.Fatal(err)
	}
	raw := s.RawObjects()
	if _, err := raw.PutTemp(t.Context(), key, strings.NewReader("the form checked"), 16); err != nil {
		t.Fatal(err)
	}
	body, _, tag, err := raw.OpenTemp(t.Context(), key)
	if err != nil || string(readClose(t, body)) != "the form checked" {
		t.Fatalf("OpenTemp: %v", err)
	}
	_, err = raw.PromoteTemp(t.Context(), key, tag)
	if !hook.done.Load() {
		t.Fatal("no CopyObject was sent: the window between the HEAD and the copy was not reached")
	}
	if !errors.Is(err, ErrObjectChanged) {
		t.Fatalf("PromoteTemp of a temporary rewritten before its copy = %v, want ErrObjectChanged", err)
	}
	o, err := raw.GetRaw(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(readClose(t, o.Body)); got != "the original" {
		t.Fatalf("the key holds %q after the refused promotion, want the original", got)
	}
}
