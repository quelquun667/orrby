package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/serverzone"
)

// TestLogTimeFollowsServerZone: a line written after serverzone.Set has
// the new zone's offset, without a new logger; a "time" inside a group
// keeps its own.
func TestLogTimeFollowsServerZone(t *testing.T) {
	t.Cleanup(func() { serverzone.Set(nil) })
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	h := newLogger(&b).Handler()
	at := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	write := func(h slog.Handler, msg string, attrs ...slog.Attr) {
		r := slog.NewRecord(at, slog.LevelInfo, msg, 0)
		r.AddAttrs(attrs...)
		if err := h.Handle(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	serverzone.Set(paris)
	write(h, "first")
	serverzone.Set(newYork)
	write(h, "second")
	write(h.WithGroup("job"), "third", slog.Time("time", at))

	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("%d lines: %q", len(lines), b.String())
	}
	var first, second struct{ Time string }
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatal(err)
	}
	if first.Time != "2026-01-15T13:00:00+01:00" {
		t.Errorf("first line's time = %q, want Paris's +01:00", first.Time)
	}
	if second.Time != "2026-01-15T07:00:00-05:00" {
		t.Errorf("second line's time = %q, want New York's -05:00", second.Time)
	}
	var third struct {
		Time string
		Job  struct{ Time string }
	}
	if err := json.Unmarshal([]byte(lines[2]), &third); err != nil {
		t.Fatal(err)
	}
	if third.Time != "2026-01-15T07:00:00-05:00" || third.Job.Time != "2026-01-15T12:00:00Z" {
		t.Errorf("third line: time %q, job.time %q; want -05:00 and the group's own Z", third.Time, third.Job.Time)
	}
}

// TestDefaultLoggerFollowsServerZone: the lines of slog.Warn and of the log
// package, which internal/storage and net/http write, are JSON in the
// server's zone, not text in the machine's.
func TestDefaultLoggerFollowsServerZone(t *testing.T) {
	kiritimati, err := time.LoadLocation("Pacific/Kiritimati") // UTC+14 all year
	if err != nil {
		t.Fatal(err)
	}
	serverzone.Set(kiritimati)
	oldLogger, oldWriter, oldFlags := slog.Default(), log.Writer(), log.Flags()
	t.Cleanup(func() {
		serverzone.Set(nil)
		slog.SetDefault(oldLogger)
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
	})
	var b bytes.Buffer
	newDefaultLogger(&b)
	slog.Warn("from slog")
	log.Print("from log")
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines: %q", len(lines), b.String())
	}
	for _, line := range lines {
		var l struct{ Time string }
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatalf("not a JSON line: %q", line)
		}
		if !strings.HasSuffix(l.Time, "+14:00") {
			t.Errorf("time %q in %q, want the server's +14:00", l.Time, line)
		}
	}
}
