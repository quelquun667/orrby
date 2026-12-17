package filecryptmove

import (
	"context"
	"io"
	"sync"
	"time"
)

// bucket is a token bucket over the bytes the pass reads: rate bytes per
// second, shared by the workers. It starts empty and keeps at most one
// second of tokens; a read that takes more than there are waits for them.
// now and sleep come from the engine (Host.Now; a simulated clock in the
// tests).
type bucket struct {
	mu     sync.Mutex
	rate   int64
	tokens float64
	last   time.Time
	now    func() time.Time
	sleep  func(ctx context.Context, d time.Duration) error
}

func newBucket(rate int64, now func() time.Time, sleep func(context.Context, time.Duration) error) *bucket {
	return &bucket{rate: rate, now: now, sleep: sleep}
}

// take spends n bytes, waiting when the bucket is in debt.
func (b *bucket) take(ctx context.Context, n int) error {
	if b == nil || b.rate <= 0 || n <= 0 {
		return nil
	}
	b.mu.Lock()
	t := b.now()
	if !b.last.IsZero() {
		b.tokens += t.Sub(b.last).Seconds() * float64(b.rate)
	}
	b.last = t
	if b.tokens > float64(b.rate) {
		b.tokens = float64(b.rate)
	}
	b.tokens -= float64(n)
	var wait time.Duration
	if b.tokens < 0 {
		wait = time.Duration(-b.tokens / float64(b.rate) * float64(time.Second))
	}
	b.mu.Unlock()
	if wait > 0 {
		return b.sleep(ctx, wait)
	}
	return nil
}

// limited reads r through the bucket.
type limited struct {
	ctx context.Context
	r   io.Reader
	b   *bucket
}

func (l *limited) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	if n > 0 {
		if werr := l.b.take(l.ctx, n); werr != nil && err == nil {
			err = werr
		}
	}
	return n, err
}

// sleepCtx waits d, or until ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
