package filecryptmove

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
)

// syncBuffer is a log destination the engine's goroutines share.
type syncBuffer struct {
	mu sync.Mutex
	sb strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sb.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sb.String()
}

// TestPassJournalLines (F3): a whole pass, from its start to its end, with a
// pause, a resume and a restart in the middle, writes one Info line per
// event, with numbers only: no line per object, and never the name of a
// file or the key of an object.
func TestPassJournalLines(t *testing.T) {
	v := newEnv(t)
	var logs syncBuffer
	v.h.logw = &logs
	for i := range 30 {
		v.file(fmt.Sprintf("object-key-%02d", i), 100+i)
	}
	v.exec(`UPDATE nodes SET name = 'confidential-report-' || id || '.pdf'`)
	v.start(filecrypt.StateEncrypting)
	v.e.Boot(v.ctx) // the server restarts with the pass open
	if err := v.e.Pause(v.ctx); err != nil {
		t.Fatal(err)
	}
	resumed := false
	v.run(func(r store.FilesCrypt) bool {
		if !resumed {
			resumed = true
			if err := v.e.Resume(v.ctx); err != nil {
				t.Fatal(err)
			}
			return false
		}
		return r.State == string(filecrypt.StateOn)
	})
	got := logs.String()
	for _, want := range []string{
		"the pass started", "a pass is open at the start", "the pass paused",
		"the pass resumed", "the temporaries of the pass were removed", "the pass ended",
	} {
		if strings.Count(got, want) < 1 {
			t.Errorf("no line %q in the journal:\n%s", want, got)
		}
	}
	if end := lineWith(got, "the pass ended"); !strings.Contains(end, "objects=30") ||
		!strings.Contains(end, "problems=0") || !strings.Contains(end, "seconds=") || !strings.Contains(end, "bytes=") ||
		!strings.Contains(end, "level=INFO") {
		t.Errorf("the end line: %s", end)
	}
	for _, bad := range []string{"confidential", "object-key", "key=", ".pdf", "name-"} {
		if strings.Contains(got, bad) {
			t.Errorf("the journal holds %q:\n%s", bad, got)
		}
	}
	if n := strings.Count(got, "files encryption:"); n > 12 {
		t.Errorf("%d lines for 30 objects: one per event, not per object:\n%s", n, got)
	}
}

func lineWith(s, sub string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, sub) {
			return l
		}
	}
	return ""
}
