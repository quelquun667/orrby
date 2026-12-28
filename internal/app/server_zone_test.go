package app

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/serverzone"
)

// zoneLog is a log the start's goroutines share.
type zoneLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *zoneLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, string(p))
	return len(p), nil
}

func (l *zoneLog) has(msg string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.lines {
		if strings.Contains(s, `"msg":"`+msg+`"`) {
			return true
		}
	}
	return false
}

// A start puts the server's time zone in effect (#168): it logs the zone and
// keeps the machine's zone of this start in the database.
func TestRunPutsTheServerZoneInEffect(t *testing.T) {
	t.Cleanup(func() { serverzone.Set(nil) })
	cfg := restartConfig(t)
	logs := &zoneLog{}
	err := serveOnce(t, Options{Config: cfg, Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test"})
	if err != nil {
		t.Fatalf("Run() = %v", err)
	}
	if !logs.has("server time zone") {
		t.Errorf("no \"server time zone\" line at start: %v", logs.lines)
	}
	conn, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	var v string
	if err := conn.QueryRowContext(context.Background(), `SELECT value FROM settings WHERE key = ?`, serverzone.MachineKey).Scan(&v); err != nil || v == "" {
		t.Errorf("machine zone key %q: %v", v, err)
	}
}
