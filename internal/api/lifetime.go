package api

import (
	"context"
	"errors"
	"sync"
)

// errServerClosed is the error of a kept computation that could not start
// because the server was closed.
var errServerClosed = errors.New("api: the server is closed")

// lifetime bounds the computations the server keeps running after the
// request that started them (the answers of GET /home and of the Storage
// page, shared by the callers that wait for them): their context ends with
// the server, and Close waits for them, so none of them reads the database
// or a mounted space once the caller closes them. A nil *lifetime is a
// lifetime that never ends (the memos' own tests).
type lifetime struct {
	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

func newLifetime() *lifetime {
	ctx, cancel := context.WithCancel(context.Background())
	return &lifetime{ctx: ctx, cancel: cancel}
}

// enter counts one more computation under way and returns its context and
// the function that ends it; ok is false once the server is closed (nothing
// is counted then).
func (l *lifetime) enter() (ctx context.Context, leave func(), ok bool) {
	if l == nil {
		return context.Background(), func() {}, true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, nil, false
	}
	l.wg.Add(1)
	return l.ctx, l.wg.Done, true
}

// close ends the context of the computations under way, refuses new ones,
// and waits for those under way to return. It may be called more than once.
func (l *lifetime) close() {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	l.cancel()
	l.wg.Wait()
}

// Close stops the computations the server runs in the background for its
// requests and waits for them: the caller closes the database and the
// mounted spaces after it. Requests must have returned first (the HTTP
// server's Shutdown); a request that asks for a computation afterwards gets
// an error.
func (s *Server) Close() {
	s.life.close()
}
