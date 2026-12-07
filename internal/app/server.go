package app

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// handlerTracker counts the handlers running, so the database closes only
// once they have all returned.
type handlerTracker struct {
	mu   sync.Mutex
	n    int
	idle chan struct{} // closed when n drops to 0, while someone waits
}

func (t *handlerTracker) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.mu.Lock()
		t.n++
		t.mu.Unlock()
		defer t.done()
		h.ServeHTTP(w, r)
	})
}

func (t *handlerTracker) done() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.n--
	if t.n == 0 && t.idle != nil {
		close(t.idle)
		t.idle = nil
	}
}

// wait reports whether every handler returned within timeout.
func (t *handlerTracker) wait(timeout time.Duration) bool {
	t.mu.Lock()
	if t.n == 0 {
		t.mu.Unlock()
		return true
	}
	if t.idle == nil {
		t.idle = make(chan struct{})
	}
	idle := t.idle
	t.mu.Unlock()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-idle:
		return true
	case <-timer.C:
		return false
	}
}

// stopServer stops srv: running requests get grace to finish; past it (a
// long upload still sending) their connections are closed, which is a
// normal stop (tus clients resume later). It then waits, at most wait, for
// the handlers still running, so the caller closes the database after them.
func stopServer(srv *http.Server, handlers *handlerTracker, logger *slog.Logger, grace, wait time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		logger.Warn("requests still running at shutdown: closing their connections", "error", err.Error())
		if err := srv.Close(); err != nil {
			logger.Warn("close connections", "error", err.Error())
		}
	}
	if !handlers.wait(wait) {
		logger.Error("handlers still running at shutdown: closing the database anyway")
	}
}

// logSetupCode prints a setup code: the one drawn at startup, and each one
// that replaces an expired code (api.Options.PrintSetupCode). The wizard
// tells people to find it with
// `docker logs orrby 2>&1 | grep setup_code | tail -n 1`, so the field name
// is part of the contract. With a base URL it adds a link that
// fills the code in; the code is in the fragment, so it never reaches a
// proxy's logs.
func logSetupCode(logger *slog.Logger, code, baseURL string) {
	if code == "" {
		return
	}
	attrs := []any{"setup_code", code}
	if baseURL != "" {
		attrs = append(attrs, "setup_url", baseURL+"/setup#code="+code)
	}
	logger.Warn("Orrby is not set up yet: open it in a browser and enter the setup code", attrs...)
}
