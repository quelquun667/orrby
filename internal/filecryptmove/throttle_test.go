package filecryptmove

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"
)

// clock is a simulated clock: sleep moves it on.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Unix(1_800_000_000, 0)} }

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) sleep(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
	return ctx.Err()
}

// TestPassThrottle: at the default 50 MiB/s, 100 MiB take at least 1.9 s
// of the simulated clock (and not much more than 2 s).
func TestPassThrottle(t *testing.T) {
	c := newClock()
	b := newBucket(DefaultTuning().PassMaxBytesPerSecond, c.now, c.sleep)
	start := c.now()
	r := &limited{ctx: t.Context(), r: io.LimitReader(zeros{}, 100<<20), b: b}
	n, err := io.CopyBuffer(io.Discard, r, make([]byte, 64<<10))
	if err != nil || n != 100<<20 {
		t.Fatalf("read %d, %v", n, err)
	}
	took := c.now().Sub(start)
	if took < 1900*time.Millisecond || took > 2100*time.Millisecond {
		t.Fatalf("100 MiB took %v of the clock, want about 2s", took)
	}
	// Idle for a long time: at most one second of tokens is kept.
	c.mu.Lock()
	c.t = c.t.Add(time.Hour)
	c.mu.Unlock()
	start = c.now()
	r = &limited{ctx: t.Context(), r: io.LimitReader(zeros{}, 100<<20), b: b}
	if _, err := io.CopyBuffer(io.Discard, r, make([]byte, 64<<10)); err != nil {
		t.Fatal(err)
	}
	if took := c.now().Sub(start); took < 900*time.Millisecond {
		t.Fatalf("after an idle hour, 100 MiB took %v, want at least 0.9s", took)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
