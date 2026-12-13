package storage

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"
)

// tagStore is a storage that only says who it is and what was called.
type tagStore struct {
	name  string
	mu    sync.Mutex
	calls []string
}

func (s *tagStore) call(m string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, m)
}

func (s *tagStore) Put(context.Context, string, io.Reader) (int64, error) {
	s.call("put")
	return 0, nil
}
func (s *tagStore) Open(context.Context, string) (Object, error) {
	s.call("open")
	return nil, ErrNotFound
}
func (s *tagStore) Stat(context.Context, string) (Info, error) { s.call("stat"); return Info{}, nil }
func (s *tagStore) Delete(context.Context, string) error       { s.call("delete"); return nil }
func (s *tagStore) Adopt(context.Context, string, string) (int64, error) {
	s.call("adopt")
	return 0, nil
}
func (s *tagStore) Copy(context.Context, string, string) (int64, error) {
	s.call("copy")
	return 0, nil
}

var (
	_ Adopter = (*tagStore)(nil)
	_ Copier  = (*tagStore)(nil)
)

// limit is how long a test waits for what must happen: generous, and more
// under the race detector, which slows every goroutine.
func limit() time.Duration {
	if raceEnabled {
		return 60 * time.Second
	}
	return 10 * time.Second
}

// within fails unless ch is closed or sends within limit.
func within[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(limit()):
		t.Fatalf("%s: still waiting after %s", what, limit())
	}
	var zero T
	return zero
}

// stillWaiting fails if ch is ready after a short while. A slow machine
// can only make it miss a fault, never report one that is not there.
func stillWaiting[T any](t *testing.T, ch <-chan T, what string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatalf("%s: did not wait", what)
	case <-time.After(50 * time.Millisecond):
	}
}

func newGateHolder() (*Holder, *tagStore) {
	a := &tagStore{name: "a"}
	return NewHolder(a, Status{Kind: KindLocal, State: StateReady}), a
}

type began struct {
	st      Storage
	release func()
	err     error
}

func beginAsync(ctx context.Context, h *Holder) <-chan began {
	ch := make(chan began, 1)
	go func() {
		st, release, err := h.BeginWrite(ctx)
		ch <- began{st, release, err}
	}()
	return ch
}

type frozenResult struct {
	thaw func()
	err  error
}

func freezeAsync(ctx context.Context, h *Holder, wait time.Duration) <-chan frozenResult {
	ch := make(chan frozenResult, 1)
	go func() {
		thaw, err := h.Freeze(ctx, wait)
		ch <- frozenResult{thaw, err}
	}()
	return ch
}

func TestGateOpen(t *testing.T) {
	h, a := newGateHolder()
	st, release, err := h.BeginWrite(t.Context())
	if err != nil || st != a {
		t.Fatalf("BeginWrite = %v, %v; want the current storage", st, err)
	}
	if n := h.Writing(); n != 1 {
		t.Errorf("Writing = %d, want 1", n)
	}
	release()
	release()
	if n := h.Writing(); n != 0 {
		t.Errorf("Writing after two releases = %d, want 0", n)
	}
	_, other, _ := h.BeginWrite(t.Context())
	other()
	if n := h.Writing(); n != 0 {
		t.Errorf("Writing = %d, want 0", n)
	}
}

func TestGateFreezeWaitsForWriters(t *testing.T) {
	h, _ := newGateHolder()
	_, release, err := h.BeginWrite(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	done := freezeAsync(t.Context(), h, time.Hour)
	stillWaiting(t, done, "Freeze with a write running")
	release()
	r := within(t, done, "Freeze after the release")
	if r.err != nil {
		t.Fatal(r.err)
	}
	if n := h.Writing(); n != 0 {
		t.Errorf("Writing under the freeze = %d", n)
	}
	r.thaw()
}

func TestGateBlocksNewWriters(t *testing.T) {
	h, a := newGateHolder()
	thaw, err := h.Freeze(t.Context(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	got := beginAsync(t.Context(), h)
	stillWaiting(t, got, "BeginWrite during a freeze")
	thaw()
	b := within(t, got, "BeginWrite after thaw")
	if b.err != nil || b.st != a {
		t.Fatalf("BeginWrite after thaw = %v, %v", b.st, b.err)
	}
	b.release()
	thaw() // idempotent
	if _, release, err := h.BeginWrite(t.Context()); err != nil {
		t.Fatal(err)
	} else {
		release()
	}
}

func TestGateSetDuringFreeze(t *testing.T) {
	h, a := newGateHolder()
	thaw, err := h.Freeze(t.Context(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	got := beginAsync(t.Context(), h)
	stillWaiting(t, got, "BeginWrite during a freeze")
	b := &tagStore{name: "b"}
	h.Set(b, Status{Kind: KindS3, State: StateReady})
	thaw()
	r := within(t, got, "BeginWrite after the switch")
	if r.err != nil || r.st != b {
		t.Fatalf("the write held by the freeze got %v (a is %p), want the storage Set during it", r.st, a)
	}
	r.release()
}

func TestGateFreezeTimeout(t *testing.T) {
	h, _ := newGateHolder()
	_, stuck, err := h.BeginWrite(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Freeze(t.Context(), 20*time.Millisecond); !errors.Is(err, ErrFreezeTimeout) {
		t.Fatalf("Freeze with a write that never ends = %v, want ErrFreezeTimeout", err)
	}
	b := within(t, beginAsync(t.Context(), h), "BeginWrite after a freeze gave up")
	if b.err != nil {
		t.Fatal(b.err)
	}
	if n := h.Writing(); n != 2 {
		t.Errorf("Writing = %d, want 2", n)
	}
	b.release()
	stuck()
	r := within(t, freezeAsync(t.Context(), h, time.Hour), "a freeze once the writes are over")
	if r.err != nil {
		t.Fatal(r.err)
	}
	r.thaw()
}

func TestGateCtx(t *testing.T) {
	h, _ := newGateHolder()
	thaw, err := h.Freeze(t.Context(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	got := beginAsync(ctx, h)
	stillWaiting(t, got, "BeginWrite during a freeze")
	cancel()
	b := within(t, got, "BeginWrite once its context ended")
	if !errors.Is(b.err, context.Canceled) || b.st != nil {
		t.Fatalf("BeginWrite with its context ended = %v, %v", b.st, b.err)
	}
	b.release() // harmless
	if n := h.Writing(); n != 0 {
		t.Errorf("a write given up is counted: %d", n)
	}
	thaw()

	// Freeze with its context ended before, then during the wait: the gate
	// stays open, or opens again.
	ended, end := context.WithCancel(t.Context())
	end()
	if _, err := h.Freeze(ended, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("Freeze with an ended context = %v", err)
	}
	_, release, err := h.BeginWrite(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	fctx, fcancel := context.WithCancel(t.Context())
	done := freezeAsync(fctx, h, time.Hour)
	stillWaiting(t, done, "Freeze with a write running")
	fcancel()
	if r := within(t, done, "Freeze once its context ended"); !errors.Is(r.err, context.Canceled) {
		t.Errorf("Freeze = %v, want context.Canceled", r.err)
	}
	b = within(t, beginAsync(t.Context(), h), "BeginWrite after a freeze was cancelled")
	b.release()
	release()
}

func TestGateDoubleFreeze(t *testing.T) {
	h, _ := newGateHolder()
	thaw, err := h.Freeze(t.Context(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Freeze(t.Context(), time.Hour); !errors.Is(err, ErrFrozen) {
		t.Errorf("second Freeze = %v, want ErrFrozen", err)
	}
	thaw()
	again, err := h.Freeze(t.Context(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// The first freeze's thaw never opens the second.
	thaw()
	got := beginAsync(t.Context(), h)
	stillWaiting(t, got, "BeginWrite under the second freeze")
	again()
	within(t, got, "BeginWrite after the second thaw").release()
}

func TestGateHolderMethods(t *testing.T) {
	h, a := newGateHolder()
	thaw, err := h.Freeze(t.Context(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	writes := map[string]func() error{
		"put":    func() error { _, err := h.Put(ctx, "k", nil); return err },
		"adopt":  func() error { _, err := h.Adopt(ctx, "k", "/nowhere"); return err },
		"delete": func() error { return h.Delete(ctx, "k") },
		"copy":   func() error { _, err := h.Copy(ctx, "k", "l"); return err },
	}
	done := map[string]chan error{}
	for name, w := range writes {
		ch := make(chan error, 1)
		done[name] = ch
		go func() { ch <- w() }()
	}
	for name, ch := range done {
		stillWaiting(t, ch, "Holder."+name+" during a freeze")
	}
	// The reads never wait.
	reads := make(chan error, 2)
	go func() { _, err := h.Open(ctx, "k"); reads <- err }()
	go func() { _, err := h.Stat(ctx, "k"); reads <- err }()
	// Open answers ErrNotFound from tagStore, Stat nil: only the wait counts.
	_ = within(t, reads, "Holder.Open during a freeze")
	_ = within(t, reads, "Holder.Stat during a freeze")
	if _, st := h.Current(); st.State != StateReady {
		t.Errorf("Current = %v", st)
	}
	thaw()
	for name, ch := range done {
		if err := within(t, ch, "Holder."+name+" after thaw"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.calls) != 6 {
		t.Errorf("calls = %v, want the four writes and the two reads", a.calls)
	}
}

// waitFrozen returns once a freeze holds h's gate.
func waitFrozen(t *testing.T, h *Holder) {
	t.Helper()
	deadline := time.Now().Add(limit())
	for time.Now().Before(deadline) {
		h.gate.mu.Lock()
		frozen := h.gate.frozen
		h.gate.mu.Unlock()
		if frozen {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the gate never froze")
}

func TestGateNestedTimesOut(t *testing.T) {
	h, _ := newGateHolder()
	st, release, err := h.BeginWrite(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_ = st
	done := freezeAsync(t.Context(), h, 50*time.Millisecond)
	waitFrozen(t, h)
	// Inside the section, a call to the Holder waits for the freeze, which
	// waits for the section: the freeze gives up, nothing stays blocked.
	nested := make(chan error, 1)
	go func() { _, err := h.Put(t.Context(), "k", nil); nested <- err }()
	if r := within(t, done, "the freeze"); !errors.Is(r.err, ErrFreezeTimeout) {
		t.Errorf("Freeze = %v, want ErrFreezeTimeout", r.err)
	}
	if err := within(t, nested, "the nested Put"); err != nil {
		t.Errorf("nested Put = %v", err)
	}
	release()
	if n := h.Writing(); n != 0 {
		t.Errorf("Writing = %d", n)
	}
}

func TestGateRace(t *testing.T) {
	h, _ := newGateHolder()
	ctx := t.Context()
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			for range 20 {
				st, release, err := h.BeginWrite(ctx)
				if err != nil || st == nil {
					t.Errorf("BeginWrite = %v, %v", st, err)
					return
				}
				if _, err := st.Put(ctx, "k", nil); err != nil {
					t.Error(err)
				}
				release()
			}
		})
	}
	var froze sync.WaitGroup
	frozen := make(chan int, 20)
	for range 20 {
		froze.Go(func() {
			thaw, err := h.Freeze(ctx, limit())
			switch {
			case err == nil:
				if n := h.Writing(); n != 0 {
					t.Errorf("a freeze holds the gate with %d writes running", n)
				}
				frozen <- 1
				thaw()
			case errors.Is(err, ErrFrozen), errors.Is(err, ErrFreezeTimeout):
			default:
				t.Errorf("Freeze = %v", err)
			}
		})
	}
	wg.Wait()
	froze.Wait()
	close(frozen)
	n := 0
	for range frozen {
		n++
	}
	if n == 0 {
		t.Error("no freeze held the gate")
	}
	if w := h.Writing(); w != 0 {
		t.Errorf("Writing at the end = %d", w)
	}
}
