package reminders

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon/calobj"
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
// too_large; of two to-dos of one identifier the first is kept and the
// second skipped duplicate, as in 1.5.0; a to-do without a title is now
// kept, "Untitled"; past dataport.MaxListed the skipped ones are only
// counted.
func TestReadTodoLimits(t *testing.T) {
	parts := []string{
		vtodo("UID:a", "SUMMARY:First"),
		vtodo("UID:a", "SUMMARY:Second"),
		vtodo("UID:b", "SUMMARY:Big", "X-A;P="+strings.Repeat("v,", ical.MaxParamValues)+"v:x"),
		vtodo("UID:c", "SUMMARY:"),
	}
	for i := range dataport.MaxListed {
		// Occurrences without their to-do: a PUT refuses them. (A to-do
		// without a UID is imported again, as in 1.5.0: TestImportWithoutUID.)
		parts = append(parts, vtodo("UID:orphan-"+strconv.Itoa(i), "RECURRENCE-ID:20261210T090000Z",
			"SUMMARY:orphan "+strconv.Itoa(i)))
	}
	e := newImportEnv(t)
	res := e.importICS(alex, "merge", todos(parts...))
	if res.Added != 2 || len(res.Skipped) != dataport.MaxListed || res.More != 2 ||
		res.Skipped[0] != (dataport.Skipped{Name: "Second", Reason: dataport.Duplicate}) ||
		res.Skipped[1] != (dataport.Skipped{Name: "Big", Reason: dataport.TooLarge}) {
		t.Errorf("result %+v", res)
	}
	if n := e.countRows(`SELECT count(*) FROM a_reminders_reminders WHERE uid = 'a' AND title = 'First'`); n != 1 {
		t.Errorf("the first to-do of the UID: %d rows", n)
	}
	assertConsistent(t, e.db, alex)
}

// TestReadTodoStopsWithContext: a client gone stops the reading.
func TestReadTodoStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := calobj.Split(ctx, strings.NewReader(todos(vtodo("UID:x", "SUMMARY:x"))), kind, func(*calobj.Resource) error { return nil })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}
