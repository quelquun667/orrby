package update

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

// stuckSettings refuses every write of the state (a full disk, a busy
// database); its switch is on.
type stuckSettings struct{ *fakeSettings }

func (s stuckSettings) SetSetting(ctx context.Context, arg store.SetSettingParams) error {
	if arg.Key == SettingState {
		return errors.New("database is locked")
	}
	return s.fakeSettings.SetSetting(ctx, arg)
}

// A state that cannot be written never makes the loop ask again at once: on
// 48 simulated hours of failures, at most one request every RetryDelay.
func TestRunWithAStateThatCannotBeWritten(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	base := newSettings()
	c, clock := testChecker(t, stuckSettings{base}, srv.URL)
	// A kept failure two days old: its calendar is long past.
	base.set(SettingState, `{"attemptAt":"`+clock.Now().Add(-48*time.Hour).Format(time.RFC3339)+`","error":"network"}`)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	const span = 48 * time.Hour
	const most = int32(span/RetryDelay) + 1
	start := clock.Now()
	for clock.Now().Sub(start) < span {
		select {
		case w := <-clock.waits:
			if w.d <= 0 {
				t.Fatalf("a wait of %v", w.d)
			}
			clock.advance(w.d)
			w.fire <- clock.Now()
		case <-time.After(2 * time.Second):
			t.Fatalf("no wait planned after %v simulated, %d requests: the loop asks again without a pause", clock.Now().Sub(start), requests.Load())
		}
		if n := requests.Load(); n > most {
			t.Fatalf("%d requests in %v simulated; want at most %d", n, clock.Now().Sub(start), most)
		}
	}
	// The last request is done once the next wait is planned.
	if w := clock.nextWait(t); w.d != RetryDelay {
		t.Fatalf("wait after a failure %v, want %v", w.d, RetryDelay)
	}
	if n := requests.Load(); n > most || n < most-1 {
		t.Fatalf("%d requests in %v; want %d or %d", n, span, most-1, most)
	}
}

// cancelSettings records a write made on a cancelled context; such a write
// fails on a real database.
type cancelSettings struct {
	*fakeSettings
	cancelled atomic.Int32
}

func (s *cancelSettings) SetSetting(ctx context.Context, arg store.SetSettingParams) error {
	if ctx.Err() != nil {
		s.cancelled.Add(1)
		return ctx.Err()
	}
	return s.fakeSettings.SetSetting(ctx, arg)
}

// hookHandler runs onInfo at the "update check" log line, between the answer
// and the write, and counts the errors logged.
type hookHandler struct {
	slog.Handler
	onInfo func()
	errors atomic.Int32
}

func (h *hookHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *hookHandler) Handle(_ context.Context, r slog.Record) error {
	if r.Level == slog.LevelInfo && r.Message == "update check" && h.onInfo != nil {
		h.onInfo()
	}
	if r.Level == slog.LevelError {
		h.errors.Add(1)
	}
	return nil
}

// The switch changes after the answer and before the write: the cut request
// writes nothing and logs no error.
func TestSwitchChangedJustBeforeTheWrite(t *testing.T) {
	rel := &release{tag: "v1.2.0"}
	srv := httptest.NewServer(http.HandlerFunc(rel.handler))
	t.Cleanup(srv.Close)
	settings := &cancelSettings{fakeSettings: newSettings()}
	c, _ := testChecker(t, settings, srv.URL)
	h := &hookHandler{Handler: slog.DiscardHandler}
	c.logger = slog.New(h)
	h.onInfo = c.Wake

	got, made := c.tryOnce(context.Background())
	if n := settings.cancelled.Load(); n != 0 {
		t.Fatalf("%d writes on a cancelled context", n)
	}
	if _, err := settings.GetSetting(context.Background(), SettingState); err == nil {
		t.Fatalf("state kept after the switch changed: %+v", settings.state(t))
	}
	if n := h.errors.Load(); n != 0 {
		t.Fatalf("%d errors logged for a cut request", n)
	}
	// The loop still counts it as a request made, cut: the next one waits.
	if !made || got.Error != errCanceled {
		t.Fatalf("tryOnce = %+v, %v; want a request made and cut", got, made)
	}
}

func TestPlanState(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	kept := State{Latest: "1.2.0", AttemptAt: t0, CheckedAt: t0}
	last := State{AttemptAt: t0.Add(time.Hour), Error: ErrStatus, Status: 503}
	got := PlanState(kept, last)
	if !got.AttemptAt.Equal(last.AttemptAt) || got.Error != ErrStatus || got.Status != 503 || got.Latest != "1.2.0" {
		t.Fatalf("PlanState with a newer request = %+v", got)
	}
	if got := PlanState(kept, State{}); got != kept {
		t.Fatalf("PlanState without a request = %+v, want %+v", got, kept)
	}
	if got := PlanState(last, kept); got != last {
		t.Fatalf("PlanState with an older request = %+v, want %+v", got, last)
	}
}
