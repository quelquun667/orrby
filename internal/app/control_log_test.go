package app

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/control"
)

// The control socket's start failures: a data folder too long for a Unix
// socket gets a line with the length, the limit and what to do; any other
// failure keeps its own line (owner's decision, 2026-12-03).
func TestLogControlFailure(t *testing.T) {
	line := func(dataDir string, err error) string {
		var buf bytes.Buffer
		logControlFailure(slog.New(slog.NewTextHandler(&buf, nil)), dataDir, err)
		return buf.String()
	}

	long := "/" + strings.Repeat("d", 120)
	path := control.SocketPath(long)
	got := line(long, fmt.Errorf("%w: %s", control.ErrPathTooLong, path))
	for _, want := range []string{
		"level=ERROR",
		"too long for a Unix socket",
		"ORRBY_DATA_DIR",
		"symbolic link",
		fmt.Sprintf("bytes=%d", len(path)),
		"limit=107",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("long path: %q lacks %q", got, want)
		}
	}

	other := line("/data", errors.New("bind: address already in use"))
	if strings.Contains(other, "too long") || !strings.Contains(other, "address already in use") {
		t.Errorf("another failure: %q", other)
	}
}
