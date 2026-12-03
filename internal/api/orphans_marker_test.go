package api

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// docMarkerKey is the marker's key as docs/upgrade.md names it: an
// administrator removes it by hand, so it must not change.
const docMarkerKey = "00000000-0000-0000-0000-000000000000"

// settingsRows returns the settings table, as a copy of the database holds it.
func (e *sweepEnv) settingsRows() map[string]string {
	e.t.Helper()
	rows, err := e.srv.db.QueryContext(e.t.Context(), `SELECT key, value FROM settings`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			e.t.Fatal(err)
		}
		out[k] = v
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// putBackSettings puts the settings table back as it was in a copy.
func (e *sweepEnv) putBackSettings(rows map[string]string) {
	e.t.Helper()
	e.exec(`DELETE FROM settings`)
	for k, v := range rows {
		e.exec(`INSERT INTO settings (key, value) VALUES (?, ?)`, k, v)
	}
}

// TestSweepOlderDatabasePutBack: a copy of the database is put back while
// the storage holds the objects of the files added since (a roll back, a
// restore of the database alone). Those objects are named by no row of the
// copy, but they are the files of the newer database: no tour deletes them
// until an administrator removes the marker.
func TestSweepOlderDatabasePutBack(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	for i := 1; i <= 2; i++ {
		e.put(orphanKey(i), 48*time.Hour)
		e.node(fmt.Sprintf("n%d", i), orphanKey(i), false)
	}
	if st := e.srv.sweepOrphans(t.Context()); st.Held != "" || st.Deleted != 0 {
		t.Fatalf("first tour = %+v", st)
	}
	copyOfSettings := e.settingsRows()

	var newer []string
	for i := 3; i <= 10; i++ {
		e.put(orphanKey(i), 48*time.Hour)
		e.node(fmt.Sprintf("n%d", i), orphanKey(i), false)
		newer = append(newer, orphanKey(i))
	}
	if st := e.srv.sweepOrphans(t.Context()); st.Held != "" || st.Deleted != 0 {
		t.Fatalf("tour of the newer database = %+v", st)
	}

	// The copy is put back: no row for the newer files, its own settings.
	e.exec(`DELETE FROM nodes WHERE id NOT IN ('n1', 'n2') AND object_key IS NOT NULL`)
	e.putBackSettings(copyOfSettings)
	for range 2 {
		st := e.srv.sweepOrphans(t.Context())
		if st.Deleted != 0 || !strings.Contains(st.Held, docMarkerKey) {
			t.Fatalf("tour after the copy was put back = %+v, want held, naming the marker", st)
		}
	}
	e.wantKept(newer...)
	e.wantKept(orphanKey(1), orphanKey(2))

	// The administrator checked: the marker removed, the next tour runs.
	if err := e.st.Delete(t.Context(), docMarkerKey); err != nil {
		t.Fatal(err)
	}
	if st := e.srv.sweepOrphans(t.Context()); st.Held != "" || st.Deleted != len(newer) {
		t.Fatalf("tour after the marker was removed = %+v, want %d deleted", st, len(newer))
	}
	e.wantKept(orphanKey(1), orphanKey(2), docMarkerKey)
}

// TestSweepMarkerAtStart: the copy taken before a migration is taken before
// the server starts; the start gives the storage a new token, so the copy
// put back later no longer matches it, even before any tour of the newer
// database.
func TestSweepMarkerAtStart(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	if st := e.srv.sweepOrphans(t.Context()); st.Held != "" {
		t.Fatalf("first tour = %+v", st)
	}
	copyOfSettings := e.settingsRows()
	e.srv.markStorageAtStart(t.Context())

	var newer []string
	for i := 1; i <= 3; i++ {
		e.put(orphanKey(i), 48*time.Hour)
		newer = append(newer, orphanKey(i))
	}
	e.putBackSettings(copyOfSettings)
	if st := e.srv.sweepOrphans(t.Context()); st.Deleted != 0 || !strings.Contains(st.Held, docMarkerKey) {
		t.Fatalf("tour after the copy was put back = %+v, want held", st)
	}
	e.wantKept(newer...)
}

// TestSweepMarkerCrashBetweenWrites: a crash between two writes of a new
// token leaves the marker on the database's token or on the next one; the
// sweep goes on in both cases.
func TestSweepMarkerCrashBetweenWrites(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	if st := e.srv.sweepOrphans(t.Context()); st.Held != "" {
		t.Fatalf("first tour = %+v", st)
	}
	// Crash after the next token was saved, before the marker was written.
	e.exec(`INSERT INTO settings (key, value) VALUES ('orphan_sweep_token_next', 'never-written')
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`)
	if st := e.srv.sweepOrphans(t.Context()); st.Held != "" {
		t.Fatalf("tour after a crash before the marker write = %+v", st)
	}
	// Crash after the marker was written, before the database's token.
	e.exec(`INSERT INTO settings (key, value) VALUES ('orphan_sweep_token_next', 'written')
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`)
	if _, err := e.st.Put(t.Context(), docMarkerKey, strings.NewReader("written")); err != nil {
		t.Fatal(err)
	}
	// An old marker (or a clock ahead) is still never taken for an orphan.
	if at := e.clock.Add(-48 * time.Hour); os.Chtimes(e.path(docMarkerKey), at, at) != nil {
		t.Fatal("date the marker")
	}
	e.put(orphanKey(1), 48*time.Hour)
	if st := e.srv.sweepOrphans(t.Context()); st.Held != "" || st.Deleted != 1 || st.Seen != 1 {
		t.Fatalf("tour after a crash before the database write = %+v, want 1 seen and deleted", st)
	}
	e.wantKept(docMarkerKey)
}
