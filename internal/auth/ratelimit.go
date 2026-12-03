package auth

import (
	"math"
	"sync"
	"time"
)

// Limiter counts attempts per key in fixed windows: a key's window opens at
// its first attempt and lasts window; at most max attempts fit in it.
//
// It tracks at most maxKeys keys in a table, so it cannot grow without bound,
// and it never forgets a key whose window is still running: forgetting it
// would give that key a fresh window, so a client could reset its own count by
// sending attempts under many other keys. When the table is full, the expired
// windows make room; if none has expired, the new key is counted in a sketch
// instead (see sketch): an approximate counter per key, keyed by a secret
// hash, that may count a key too high but never too low. Each untracked key
// thus keeps a budget of its own, and blocking one key means filling its
// cells, which an attacker cannot aim at.
//
// A key that enters the table while the sketch holds attempts for it starts at
// the sketch's estimate, so moving from one to the other never gives attempts
// back.
//
// All windows have the same length and open at their first attempt, so the
// order in which they open is the order in which they end: the tracked keys
// are kept in a queue by window start, and the expired ones are dropped from
// its front, in amortized constant time under the lock.
type Limiter struct {
	max     int
	window  time.Duration
	maxKeys int
	now     func() time.Time

	mu         sync.Mutex
	keys       map[string]*bucket
	head, tail *bucket // queue of the tracked keys, oldest window first
	sketch     *sketch // counts the keys left out of a full table
	windows    uint64  // windows opened so far, to tell them apart
}

type bucket struct {
	key        string
	start      time.Time
	count      int
	window     uint64 // which window this is, see Attempt
	prev, next *bucket
}

// Attempt is one attempt counted by Limiter.Take. Undo gives it back to the
// window it was counted in, and to no later one, once: further calls do
// nothing. A nil *Attempt does nothing either.
type Attempt struct {
	l        *Limiter
	key      string
	sketched bool   // counted in the sketch, not in the table
	window   uint64 // the bucket's window, or the sketch's generation
	done     bool   // given back already; guarded by l.mu
}

// NewLimiter returns a limiter allowing max attempts per key per window,
// tracking at most maxKeys keys.
func NewLimiter(max int, window time.Duration, maxKeys int) *Limiter {
	return newLimiter(max, window, maxKeys, sketchCols)
}

// newLimiter takes the width of the sketch's rows (a power of two), so tests
// can fill a small sketch.
func newLimiter(max int, window time.Duration, maxKeys, cols int) *Limiter {
	return &Limiter{
		max: max, window: window, maxKeys: maxKeys, now: time.Now,
		keys:   map[string]*bucket{},
		sketch: newSketch(window, cols),
	}
}

// Hit is Take without the Attempt, for attempts that are never given back.
func (l *Limiter) Hit(key string) (ok bool, retryAfter time.Duration) {
	_, ok, retryAfter = l.Take(key)
	return ok, retryAfter
}

// Take counts one attempt for key. Once key holds max attempts (in its own
// window, or by the sketch's estimate, see Limiter), Take refuses without
// counting, returns a nil Attempt, and says how long until key's count can go
// down. Counting before the attempt runs keeps concurrent attempts from
// slipping past the limit.
func (l *Limiter) Take(key string) (a *Attempt, ok bool, retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	b := l.keys[key]
	switch {
	case b != nil && l.expired(b, now):
		// The key's window ended: a new one opens, at the back of the queue.
		l.unlink(b)
		l.open(b, now)
		l.pushBack(b)
	case b == nil:
		l.dropExpired(now)
		est, wait := l.sketch.estimate(key, now, l.max)
		if est >= l.max {
			return nil, false, wait
		}
		if len(l.keys) >= l.maxKeys {
			gen := l.sketch.add(key, now)
			return &Attempt{l: l, key: key, sketched: true, window: gen}, true, 0
		}
		b = &bucket{key: key}
		l.open(b, now)
		b.count = est // what the sketch counted is not given back
		l.keys[key] = b
		l.pushBack(b)
	}
	if b.count >= l.max {
		return nil, false, b.start.Add(l.window).Sub(now)
	}
	b.count++
	return &Attempt{l: l, key: key, window: b.window}, true, 0
}

// Undo gives the attempt back, if the window it was counted in is still
// running; an attempt from a window that has ended is not taken off the next
// one. A key whose count drops to 0 leaves the table.
func (a *Attempt) Undo() { a.undo(false) }

// UndoKeep is Undo, except that a key whose count drops to 0 stays in the
// table until its window ends. A client whose attempts all turn out fine thus
// keeps its place while others fill the table (the setup code: a flood of
// wrong codes must not push the installer out to the sketch).
func (a *Attempt) UndoKeep() { a.undo(true) }

func (a *Attempt) undo(keep bool) {
	if a == nil || a.l == nil {
		return
	}
	l := a.l
	l.mu.Lock()
	defer l.mu.Unlock()
	if a.done {
		return
	}
	a.done = true
	if a.sketched {
		l.sketch.remove(a.key, a.window)
		return
	}
	if b := l.keys[a.key]; b != nil && b.window == a.window {
		b.count--
		if b.count <= 0 && !keep {
			l.remove(b)
		}
	}
}

// Reset forgets key, after a successful login. A key counted in the sketch is
// not tracked, and Reset leaves the sketch alone.
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if b := l.keys[key]; b != nil {
		l.remove(b)
	}
}

// Len is the number of keys tracked in the table (the sketch holds none).
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.keys)
}

// The helpers below are called with l.mu held.

func (l *Limiter) expired(b *bucket, now time.Time) bool {
	return !now.Before(b.start.Add(l.window))
}

// open starts a new window in b.
func (l *Limiter) open(b *bucket, now time.Time) {
	l.windows++
	b.start, b.count, b.window = now, 0, l.windows
}

// dropExpired forgets the keys whose window has ended, from the front of the
// queue.
func (l *Limiter) dropExpired(now time.Time) {
	for l.head != nil && l.expired(l.head, now) {
		l.remove(l.head)
	}
}

func (l *Limiter) remove(b *bucket) {
	l.unlink(b)
	delete(l.keys, b.key)
}

func (l *Limiter) pushBack(b *bucket) {
	b.prev, b.next = l.tail, nil
	if l.tail != nil {
		l.tail.next = b
	} else {
		l.head = b
	}
	l.tail = b
}

func (l *Limiter) unlink(b *bucket) {
	if b.prev != nil {
		b.prev.next = b.next
	} else {
		l.head = b.next
	}
	if b.next != nil {
		b.next.prev = b.prev
	} else {
		l.tail = b.prev
	}
	b.prev, b.next = nil, nil
}

// RetryAfterSeconds rounds a wait up to whole seconds, at least 1, for the
// Retry-After header.
func RetryAfterSeconds(d time.Duration) int {
	return max(1, int(math.Ceil(d.Seconds())))
}
