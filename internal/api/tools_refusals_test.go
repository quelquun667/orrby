package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/tools"
)

// syncBuffer is a log destination that a test can read while a timer writes.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// The internal listener is reached by a container that may be compromised:
// its refusals fill the logs only by one line per window, the first refusal
// as it is, then the count of the others, with the reasons.
func TestToolsRefusalsAreLoggedOncePerWindow(t *testing.T) {
	te := newToolsEnv(t)
	var logs syncBuffer
	te.srv.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	te.srv.toolsRefusals.window = 150 * time.Millisecond

	forged := te.internal.URL + tools.BlobPath + strings.Repeat("A", 43)
	for range 40 {
		if code, _ := blobGet(t, http.MethodGet, forged); code != http.StatusNotFound {
			t.Fatalf("a forged token = %d, want 404", code)
		}
	}
	for range 10 {
		blobGet(t, http.MethodPost, forged)
	}
	if got := strings.Count(logs.String(), "tools: blob request refused"); got != 1 {
		t.Fatalf("%d lines for 50 refusals in one window, want 1:\n%s", got, logs.String())
	}
	if strings.Contains(logs.String(), "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA") {
		t.Errorf("a token is in the logs:\n%s", logs.String())
	}

	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(logs.String(), "more blob requests refused") {
		if time.Now().After(deadline) {
			t.Fatalf("no summary line at the end of the window:\n%s", logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	summary := logs.String()
	if !strings.Contains(summary, `"count":49`) || !strings.Contains(summary, "unknown, expired or revoked token") ||
		!strings.Contains(summary, "method not allowed") {
		t.Errorf("summary line:\n%s", summary)
	}

	// The window is over: the next refusal is logged as it is again.
	before := strings.Count(logs.String(), "tools: blob request refused")
	blobGet(t, http.MethodGet, forged)
	if got := strings.Count(logs.String(), "tools: blob request refused"); got != before+1 {
		t.Errorf("after the window: %d lines, want %d", got, before+1)
	}
}
