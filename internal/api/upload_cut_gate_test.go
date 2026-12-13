package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// cutPatch sends a whole-upload PATCH of length bytes whose client is
// killed: cut runs once the server is reading the body, then the request's
// context ends and the body stops short, as a connection that drops.
func (u *uploadEnv) cutPatch(loc string, length int, first string, cut func(), rest string) {
	u.t.Helper()
	ctx, cancel := context.WithCancel(u.t.Context())
	defer cancel()
	pr, pw := io.Pipe()
	r := httptest.NewRequestWithContext(ctx, http.MethodPatch, loc, pr)
	r.ContentLength = int64(length)
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("Tus-Resumable", "1.0.0")
	r.Header.Set("Content-Type", "application/offset+octet-stream")
	r.Header.Set("Upload-Offset", "0")
	r.AddCookie(u.alexC)
	done := make(chan struct{})
	go func() {
		defer close(done)
		u.h.ServeHTTP(httptest.NewRecorder(), r)
	}()
	_, _ = pw.Write([]byte(first)) // returns once the server has read it
	if rest != "" {
		go func() { _, _ = io.Copy(pw, strings.NewReader(rest)); _ = pw.Close() }()
	}
	cut()
	cancel()
	_ = pw.CloseWithError(io.ErrUnexpectedEOF)
	<-done
}

// TestUploadCutGivesTheGateBack: a client killed in the middle of an
// upload, while the body is read or while the finish writes to the
// storage, leaves no write counted in the gate: a freeze just after passes
// at once (the 1.10.0 trial killed its clients during uploads, C2b).
func TestUploadCutGivesTheGateBack(t *testing.T) {
	u := newUploadEnv(t)
	h, _, _ := holderOn(t)
	_, b, _ := holderOn(t)
	u.srv.storage = h
	freezeNow := func(when string) {
		t.Helper()
		if n := h.Writing(); n != 0 {
			t.Fatalf("%s: Writing() = %d, want 0", when, n)
		}
		thaw, err := h.Freeze(t.Context(), 100*time.Millisecond)
		if err != nil {
			t.Fatalf("%s: the freeze right after: %v", when, err)
		}
		thaw()
	}

	// Cut while the body is read: the storage is not written yet.
	loc := u.mustCreate(u.alexC, 8, u.alexMeta("cut-body.txt"))
	u.cutPatch(loc, 8, "abcd", func() {}, "")
	freezeNow("cut in the body")
	if rec := u.head(u.alexC, loc); rec.Code == http.StatusOK && rec.Header().Get("Upload-Offset") == strconv.Itoa(8) {
		t.Fatal("the cut upload is whole")
	}

	// Cut while the finish writes to the storage: the client goes while
	// the Put runs; the Put ends, and the gate is given back.
	g := &gatedPut{Storage: b, entered: make(chan struct{}), proceed: make(chan struct{})}
	h.Set(g, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	loc = u.mustCreate(u.alexC, 8, u.alexMeta("cut-finish.txt"))
	u.cutPatch(loc, 8, "abcd", func() {
		<-g.entered
		if n := h.Writing(); n != 1 {
			t.Errorf("Writing() = %d during the finish's Put, want 1", n)
		}
		go func() { time.Sleep(20 * time.Millisecond); close(g.proceed) }()
	}, "efgh")
	freezeNow("cut during the finish's write")
}
