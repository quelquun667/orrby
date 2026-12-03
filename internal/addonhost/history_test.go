package addonhost

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// TestPendingHistoryAnswersNotImplemented pins the stand-in of the version
// history: every method answers ErrHistoryNotImplemented, never a zero
// answer that an addon could take for an empty history.
func TestPendingHistoryAnswersNotImplemented(t *testing.T) {
	h := (&host{}).History()
	ctx := context.Background()
	at := time.Unix(1763500000, 0)
	errs := map[string]error{}
	errs["Enable"] = h.Enable(ctx, addon.HistorySettings{Retention: 30 * 24 * time.Hour})
	errs["Disable"] = h.Disable(ctx)
	_, errs["Children"] = h.Children(ctx, 1, 1, "", at)
	_, errs["Versions"] = h.Versions(ctx, 1, "n1")
	errs["ServeVersion"] = h.ServeVersion(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil), 1, "n1", "v1", false)
	_, errs["Activity"] = h.Activity(ctx, 1, 1, "", time.Time{}, time.Time{}, 100)
	_, errs["Restore"] = h.Restore(ctx, 1, addon.RestoreRequest{SpaceID: 1, At: at, DryRun: true})
	_, errs["RestoreVersion"] = h.RestoreVersion(ctx, 1, "n1", "v1")
	_, errs["Usage"] = h.Usage(ctx, 1)
	_, errs["Counts"] = h.Counts(ctx, 1, []string{"n1"})
	_, errs["CountTrash"] = h.CountTrash(ctx, 1)
	_, errs["CountAll"] = h.CountAll(ctx)
	errs["Erase"] = h.Erase(ctx)
	if len(errs) != 13 {
		t.Fatalf("checked %d methods, want the 13 of addon.History", len(errs))
	}
	for name, err := range errs {
		if !errors.Is(err, ErrHistoryNotImplemented) {
			t.Errorf("%s: got %v, want ErrHistoryNotImplemented", name, err)
		}
	}
}

// TestBeforeFloorErrorIsErrBeforeFloor checks the error a route turns into
// 422 before_floor: errors.Is finds it through a wrap, and errors.As gives
// the floor back.
func TestBeforeFloorErrorIsErrBeforeFloor(t *testing.T) {
	floor := time.Unix(1763000000, 0)
	err := errors.Join(errors.New("rebuild"), &addon.BeforeFloorError{Floor: floor})
	if !errors.Is(err, addon.ErrBeforeFloor) {
		t.Fatalf("errors.Is(%v, ErrBeforeFloor) = false", err)
	}
	var bf *addon.BeforeFloorError
	if !errors.As(err, &bf) || !bf.Floor.Equal(floor) {
		t.Fatalf("errors.As gave %v, want the floor %v", bf, floor)
	}
}
