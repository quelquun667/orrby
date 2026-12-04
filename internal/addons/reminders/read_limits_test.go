package reminders

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon/dataport"
	"github.com/quelquun667/orrby/internal/addon/ical"
)

func todos(lines ...string) string {
	return "BEGIN:VCALENDAR\r\n" + strings.Join(lines, "") + "END:VCALENDAR\r\n"
}

func vtodo(lines ...string) string {
	return "BEGIN:VTODO\r\n" + strings.Join(lines, "\r\n") + "\r\nEND:VTODO\r\n"
}

// TestReadTodoLimits: a to-do over the reader's limits is skipped
// too_large, a second one of an identifier duplicate (the first kept),
// and past dataport.MaxListed the skipped ones are only counted.
func TestReadTodoLimits(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	parts := []string{
		vtodo("UID:a", "SUMMARY:First"),
		vtodo("UID:a", "SUMMARY:Second"),
		vtodo("UID:b", "SUMMARY:Big", "X-A;P="+strings.Repeat("v,", ical.MaxParamValues)+"v:x"),
	}
	for i := range dataport.MaxListed {
		parts = append(parts, vtodo("UID:e"+strconv.Itoa(i), "SUMMARY:"))
	}
	f, err := readICS(strings.NewReader(todos(parts...)), 100, now, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.items) != 1 || f.items[0].title != "First" {
		t.Fatalf("items %d", len(f.items))
	}
	if len(f.skipped) != dataport.MaxListed || f.more != 2 ||
		f.skipped[0] != (dataport.Skipped{Name: "Second", Reason: dataport.Duplicate}) ||
		f.skipped[1] != (dataport.Skipped{Name: "Big", Reason: dataport.TooLarge}) {
		t.Errorf("skipped %d %v, more %d", len(f.skipped), f.skipped[:2], f.more)
	}
}

// TestReadTodoStopsWithContext: a client gone stops the reading.
func TestReadTodoStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := readICSIn(ctx, strings.NewReader(todos(vtodo("SUMMARY:x"))), 100, time.Now(), time.UTC)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}
