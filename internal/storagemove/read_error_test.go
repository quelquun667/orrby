package storagemove

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/storage"
)

// logHost is the fake host with a logger that keeps its lines.
type logHost struct {
	*fakeHost
	log *slog.Logger
}

func (h *logHost) Logger() *slog.Logger { return h.log }

func newLoggedEngine(t *testing.T) (*Engine, *env, *bytes.Buffer) {
	t.Helper()
	v := newEnv(t, nil, storage.Status{})
	var buf bytes.Buffer
	e := New(&logHost{fakeHost: v.h, log: slog.New(slog.NewTextHandler(&buf, nil))})
	e.t = v.e.t
	return e, v, &buf
}

// A normal stop is not a fault: the loop that starts after Orrby was told to
// stop, and the reads of the open move that the stop cancels, write nothing at
// the error level, and the loop does not even look at the database.
func TestStopWritesNoErrorForTheOpenMove(t *testing.T) {
	e, _, buf := newLoggedEngine(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	e.restart(ctx)
	e.step(ctx)
	e.Run(ctx)
	if got := buf.String(); strings.Contains(got, "level=ERROR") {
		t.Fatalf("a stop wrote an error: %s", got)
	}
}

// A real failure of the database is still an error, once for each read, and
// a context that is still open does not hide it.
func TestRealReadFailureOfTheOpenMoveStaysAnError(t *testing.T) {
	e, v, buf := newLoggedEngine(t)
	if err := v.h.db.Close(); err != nil {
		t.Fatal(err)
	}
	e.restart(t.Context())
	e.step(t.Context())
	if got := strings.Count(buf.String(), "level=ERROR msg=\"storage move: read the open move\""); got != 2 {
		t.Fatalf("want 2 error lines (restart and step), got %d: %s", got, buf.String())
	}
	// The same failure, once the context has ended for another reason than
	// the error, is still written: only the stop itself is silent.
	buf.Reset()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	e.logReadError(ctx, errors.New("database is locked"))
	if !strings.Contains(buf.String(), "level=ERROR") {
		t.Fatalf("a database error was hidden by a stop: %s", buf.String())
	}
}
