// Package logthrottle groups a log line that a client can make repeat: a
// refusal written once per request would let anyone who can send requests
// fill the log. The first line of a key is written at once; the next ones
// within the period are counted, and when the period ends one line says how
// many there were ("repeated"), with the attributes of the last one. A key
// quiet for a whole period is forgotten.
//
// Keys must be a small fixed set (a reason, a route), never a value the
// client chooses: each live key holds a timer.
//
// It uses the standard library only (the Tools image builds with it).
package logthrottle

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Throttle writes to its logger at most one line per key and period, plus
// the count of the others.
type Throttle struct {
	logger *slog.Logger
	every  time.Duration

	mu   sync.Mutex
	keys map[string]*entry
}

type entry struct {
	timer *time.Timer
	count int
	level slog.Level
	msg   string
	args  []any
}

// New returns a Throttle that writes to logger at most once per key and
// every (a minute in Orrby and the Tools container).
func New(logger *slog.Logger, every time.Duration) *Throttle {
	return &Throttle{logger: logger, every: every, keys: map[string]*entry{}}
}

// Log writes msg with args at level, at once when key wrote nothing within
// the period; otherwise it is counted, and written with the count when the
// period ends.
func (t *Throttle) Log(level slog.Level, key, msg string, args ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.keys[key]
	if e == nil {
		t.logger.Log(context.Background(), level, msg, args...)
		e = &entry{}
		e.timer = time.AfterFunc(t.every, func() { t.flush(key, e) })
		t.keys[key] = e
		return
	}
	e.count++
	e.level, e.msg, e.args = level, msg, args
}

// Warn is Log at slog.LevelWarn.
func (t *Throttle) Warn(key, msg string, args ...any) { t.Log(slog.LevelWarn, key, msg, args...) }

// flush ends a period of key: the count of the lines it held back, then a
// new period, or the key is forgotten when there were none.
func (t *Throttle) flush(key string, e *entry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.keys[key] != e {
		return
	}
	if e.count == 0 {
		delete(t.keys, key)
		return
	}
	args := append(append([]any{}, e.args...), "repeated", e.count, "period", t.every.String())
	t.logger.Log(context.Background(), e.level, e.msg, args...)
	e.count, e.args = 0, nil
	e.timer = time.AfterFunc(t.every, func() { t.flush(key, e) })
}
