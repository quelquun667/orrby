package reminders

import (
	"bytes"
	"strings"
	"testing"
)

// TestUTCSeriesRereadRowError (#135): an error of one row of its own (a
// trigger refuses its UPDATE) leaves that row as it was, with a Warn that
// names it; the rows before and after it are read again, and the row done
// is written. An error of the database itself (an SQLite error that is not
// a constraint) fails Start, undoes the batch and writes no row done.
func TestUTCSeriesRereadRowError(t *testing.T) {
	for _, c := range []struct {
		name, trigger string
		fails         bool
	}{
		{"a row refused is left", `CREATE TRIGGER reread_refused BEFORE UPDATE ON a_reminders_reminders WHEN OLD.id = 11 BEGIN SELECT RAISE(ABORT, 'refused'); END`, false},
		{"an error of the base fails Start", `CREATE TRIGGER reread_refused BEFORE UPDATE ON a_reminders_reminders WHEN OLD.id = 11 BEGIN INSERT INTO a_reminders_missing (x) VALUES (1); END`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var log bytes.Buffer
			db, h := seededAt5(t, &log)
			if _, err := db.ExecContext(t.Context(), c.trigger); err != nil {
				t.Fatal(err)
			}
			err := New().Start(t.Context(), h)
			tz := func(id int) string {
				var s string
				if err := db.QueryRowContext(t.Context(), `SELECT tz FROM a_reminders_reminders WHERE id = ?`, id).Scan(&s); err != nil {
					t.Fatal(err)
				}
				return s
			}
			if c.fails {
				if err == nil || doneRows(t, db) != 0 || tz(10) != "Europe/Paris" {
					t.Errorf("Start: %v, %d rows done, plantes.ics in %s; want an error, none, Europe/Paris", err, doneRows(t, db), tz(10))
				}
				return
			}
			if err != nil || doneRows(t, db) != 1 {
				t.Fatalf("Start: %v, %d rows done", err, doneRows(t, db))
			}
			if tz(10) != "UTC" || tz(11) != "Europe/Paris" || tz(15) != "UTC" {
				t.Errorf("zones %s %s %s, want UTC, Europe/Paris (left), UTC", tz(10), tz(11), tz(15))
			}
			if !strings.Contains(log.String(), `level=WARN msg="reminders: a UTC series could not be written again, left as stored; it will not be read again"`) ||
				!strings.Contains(log.String(), "reminder=11") || !strings.Contains(log.String(), "reminders=2 left=1") {
				t.Errorf("journal:\n%s", log.String())
			}
		})
	}
}
