package api

import (
	"context"
	"path"
	"strings"
	"sync"
	"testing"
	"time"
)

// abandonCreation reads the upload again once it holds the upload's lock: a
// request that held it first may have completed the upload meanwhile, and a
// complete upload is a file the client sent whole, which the finish decides.
// The upload here is incomplete when abandonCreation first looks and complete
// when it gets the lock.
func TestAbandonCreationReadsTheUploadUnderItsLock(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	loc := u.mustCreate(u.alexC, 4, u.alexMeta("whole.txt"))
	id := path.Base(loc)
	gone, cancel := context.WithCancel(t.Context())
	cancel()

	var wg sync.WaitGroup
	if !u.srv.underUploadLock(t.Context(), id, func() {
		wg.Go(func() { u.srv.abandonCreation(gone, &createSlot{id: id}) })
		// Gives abandonCreation time to wait for the lock; a slower one
		// only makes this test weaker, never wrong.
		time.Sleep(200 * time.Millisecond)
		up, err := u.srv.uploadStore().GetUpload(t.Context(), id)
		if err != nil {
			t.Error(err)
			return
		}
		if _, err := up.WriteChunk(t.Context(), 0, strings.NewReader("abcd")); err != nil {
			t.Error(err)
		}
	}) {
		t.Fatal("did not get the upload's lock")
	}
	wg.Wait()
	info, err := u.srv.uploadInfo(t.Context(), id)
	if err != nil {
		t.Fatalf("the upload that became complete under the lock was deleted: %v", err)
	}
	if !uploadComplete(info) {
		t.Fatalf("setup: offset %d of %d, want a complete upload", info.Offset, info.Size)
	}
	if left := filesIn(t, u.srv.uploadDir); len(left) != 2 {
		t.Errorf("upload files = %v, want the data and the info of the complete upload", left)
	}
}
