package logthrottle

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer is a log the timers may write to while the test reads it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) lines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Split(strings.TrimSpace(s.b.String()), "\n")
}

func TestOneLinePerPeriodWithTheCount(t *testing.T) {
	var buf syncBuffer
	th := New(slog.New(slog.NewTextHandler(&buf, nil)), 100*time.Millisecond)
	for i := range 500 {
		th.Warn("refused", "request refused", "n", i)
	}
	th.Warn("other", "another reason")
	if got := buf.lines(); len(got) != 2 || !strings.Contains(got[0], "n=0") || strings.Contains(got[0], "repeated") {
		t.Fatalf("at once: %q, want the first line of each key only", got)
	}
	time.Sleep(160 * time.Millisecond)
	got := buf.lines()
	if len(got) != 3 || !strings.Contains(got[2], "repeated=499") || !strings.Contains(got[2], "n=499") {
		t.Fatalf("after the period: %q, want one line with the count", got)
	}
	// Quiet for a whole period: the key is forgotten, the next line is
	// written at once.
	time.Sleep(250 * time.Millisecond)
	th.mu.Lock()
	left := len(th.keys)
	th.mu.Unlock()
	if left != 0 {
		t.Errorf("%d keys kept after a quiet period", left)
	}
	th.Warn("refused", "request refused", "n", 1000)
	if got := buf.lines(); len(got) != 4 || !strings.Contains(got[3], "n=1000") || strings.Contains(got[3], "repeated") {
		t.Errorf("after a quiet period: %q", got)
	}
}
