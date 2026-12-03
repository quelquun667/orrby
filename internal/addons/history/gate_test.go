package history

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

type callerKey struct{}

// gateHost names the caller the request's context carries.
type gateHost struct {
	addon.Host
	hist addon.History
}

func (h gateHost) ID() string             { return ID }
func (h gateHost) History() addon.History { return h.hist }
func (h gateHost) Caller(ctx context.Context) (addon.Account, bool) {
	id, ok := ctx.Value(callerKey{}).(addon.UserID)
	return addon.Account{ID: id}, ok
}

// heldHistory holds every restore and count until release is closed.
type heldHistory struct {
	addon.History
	in      chan struct{}
	release chan struct{}
}

func (h heldHistory) hold() { h.in <- struct{}{}; <-h.release }
func (h heldHistory) Restore(context.Context, addon.UserID, addon.RestoreRequest) (addon.RestoreResult, error) {
	h.hold()
	return addon.RestoreResult{Plan: addon.RestorePlan{Fingerprint: "fp"}}, nil
}
func (h heldHistory) Counts(context.Context, addon.UserID, []string) (addon.HistoryCounts, error) {
	h.hold()
	return addon.HistoryCounts{}, nil
}
func (h heldHistory) CountTrash(context.Context, addon.UserID) (addon.HistoryCounts, error) {
	h.hold()
	return addon.HistoryCounts{}, nil
}

const (
	gateDryRun  = `{"spaceId":3,"at":5,"dryRun":true}`
	gateRestore = `{"spaceId":3,"at":5,"dryRun":false,"expect":"fp"}`
	gateCount   = `{"trash":true}`
)

func gateCall(h http.Handler, user addon.UserID, path, body string) *httptest.ResponseRecorder {
	ctx := context.WithValue(context.Background(), callerKey{}, user)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body)))
	return rec
}

// Dry runs and counts: 2 at once per account; restores: 1 at once per
// account and 2 for the whole server. Past a bound: 429 rate_limited with
// Retry-After, at once (no queue).
func TestReviewDryRunsUnbounded(t *testing.T) {
	hist := heldHistory{in: make(chan struct{}, 16), release: make(chan struct{})}
	a := New()
	if err := a.Start(t.Context(), gateHost{hist: hist}); err != nil {
		t.Fatal(err)
	}
	h := a.Handler()
	var wg sync.WaitGroup
	held := func(user addon.UserID, path, body string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rec := gateCall(h, user, path, body); rec.Code != http.StatusOK {
				t.Errorf("held call of %d %s %s: %d %s", user, path, body, rec.Code, rec.Body)
			}
		}()
		<-hist.in
	}
	refused := func(user addon.UserID, path, body, why string) {
		t.Helper()
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- gateCall(h, user, path, body) }()
		var rec *httptest.ResponseRecorder
		select {
		case rec = <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("%s: no answer after 5 s, want 429 at once (it queued, or reached the core)", why)
			return
		}
		if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), `"rate_limited"`) ||
			rec.Header().Get("Retry-After") != "2" {
			t.Errorf("%s: %d %s (Retry-After %q), want 429 rate_limited with Retry-After 2", why, rec.Code, rec.Body, rec.Header().Get("Retry-After"))
		}
	}
	// Account 7: a dry run and a count fill its 2 places.
	held(7, "/restore", gateDryRun)
	held(7, "/count", gateCount)
	refused(7, "/restore", gateDryRun, "a third dry run of one account")
	refused(7, "/count", gateCount, "a third count of one account")
	// Its restore is another bound: it runs.
	held(7, "/restore", gateRestore)
	refused(7, "/restore", gateRestore, "a second restore of one account")
	// Account 8: its own dry runs, and the server's second restore.
	held(8, "/restore", gateDryRun)
	held(8, "/restore", gateRestore)
	refused(9, "/restore", gateRestore, "a third restore on the server")
	// Validation still comes first.
	if rec := gateCall(h, 7, "/restore", `{"spaceId":3,"at":0,"dryRun":true}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("a malformed dry run past the bound: %d, want 422", rec.Code)
	}
	close(hist.release)
	wg.Wait()
	// Every place is given back.
	for _, c := range []struct {
		user       addon.UserID
		path, body string
	}{{7, "/restore", gateDryRun}, {7, "/count", gateCount}, {7, "/restore", gateRestore}, {9, "/restore", gateRestore}} {
		if rec := gateCall(h, c.user, c.path, c.body); rec.Code != http.StatusOK {
			t.Errorf("after the release, %d %s %s: %d %s", c.user, c.path, c.body, rec.Code, rec.Body)
		}
	}
}
