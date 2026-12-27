package calendar

import (
	"strings"
	"testing"
)

// TestUTCSeriesRereadRowError (#135): an error of one row of its own (a
// trigger refuses its UPDATE) leaves that row as it was, with a Warn that
// names it; the rows before and after it in the same batch are read again,
// and the row done is written. An error of the database itself (an
// SQLite error that is not a constraint) fails Start, undoes the batch and
// writes no row done. The Warn says the row is left as stored and will not
// be read again, and the line of the count counts it as left.
func TestUTCSeriesRereadRowError(t *testing.T) {
	for _, c := range []struct {
		name, trigger string
		fails         bool
	}{
		{"a row refused is left", `CREATE TRIGGER reread_refused BEFORE UPDATE ON a_calendar_events WHEN OLD.id = 5000000000000001 BEGIN SELECT RAISE(ABORT, 'refused'); END`, false},
		{"an error of the base fails Start", `CREATE TRIGGER reread_refused BEFORE UPDATE ON a_calendar_events WHEN OLD.id = 5000000000000001 BEGIN INSERT INTO a_calendar_missing (x) VALUES (1); END`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newImportEnv(t)
			seed1131(t, e)
			if _, err := e.db.ExecContext(t.Context(), c.trigger); err != nil {
				t.Fatal(err)
			}
			_, log, err := e.restart(t.Context())
			done := e.countRows(`SELECT count(*) FROM a_calendar_utc_reread_done`)
			if c.fails {
				if err == nil || done != 0 {
					t.Errorf("Start: %v, %d rows done; want an error and none", err, done)
				}
				wantColumns(t, e.columns("arrosage.ics", "tz", "revision"), map[string]string{"tz": "Europe/Paris", "revision": "7"})
				return
			}
			if err != nil || done != 1 {
				t.Fatalf("Start: %v, %d rows done", err, done)
			}
			wantColumns(t, e.columns("arrosage.ics", "tz", "revision"), map[string]string{"tz": "UTC", "revision": "8"})
			wantColumns(t, e.columns("plain.ics", "tz", "start_local"), map[string]string{"tz": "Europe/Paris",
				"start_local": "2027-01-05T00:30"})
			if !strings.Contains(log, `level=WARN msg="calendar: a UTC series could not be written again, left as stored; it will not be read again"`) ||
				!strings.Contains(log, "event=5000000000000001") ||
				!strings.Contains(log, `msg="calendar: UTC series read again" addon=calendar events=1 moved=2 left=1`) {
				t.Errorf("journal:\n%s", log)
			}
		})
	}
}
