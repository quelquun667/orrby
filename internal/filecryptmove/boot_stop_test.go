package filecryptmove

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
)

// lockedBuffer is a bytes.Buffer safe for the engine's goroutines.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestBootStoppedLogsNoError: Boot on a context that has ended (the server
// stopping while it opens) logs no error; a real failure still does.
func TestBootStoppedLogsNoError(t *testing.T) {
	v := newEnv(t)
	var stopped lockedBuffer
	v.h.logw = &stopped
	ctx, cancel := context.WithCancel(v.ctx)
	cancel()
	v.e.Boot(ctx)
	if logs := stopped.String(); strings.Contains(logs, "level=ERROR") || !strings.Contains(logs, "read the state at boot") {
		t.Fatalf("Boot on an ended context logged:\n%s", logs)
	}

	w := newEnv(t)
	var failed lockedBuffer
	w.h.logw = &failed
	if err := w.h.sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	w.e.Boot(w.ctx)
	if logs := failed.String(); !strings.Contains(logs, "level=ERROR") {
		t.Fatalf("Boot on a closed database logged no error:\n%s", logs)
	}
}
