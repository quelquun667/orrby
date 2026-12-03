package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

// TestHistoryMeasure measures what the triggers of 00027 cost: a first scan
// (N nodes inserted in one transaction) and the deletion for good of a
// folder of N items, at schema 25 (before), at 27 with the history not
// followed (an installation without the addon, or a mounted space), and at
// 27 recording; then the room one line takes. Long: it runs only with
// ORRBY_HISTORY_MEASURE=1, and logs the figures (go test -v).
func TestHistoryMeasure(t *testing.T) {
	if os.Getenv("ORRBY_HISTORY_MEASURE") == "" {
		t.Skip("set ORRBY_HISTORY_MEASURE=1 to measure")
	}
	for _, n := range []int{10000, 100000} {
		for _, mode := range []string{"schema 25", "27 not followed", "27 recording"} {
			measureHistory(t, n, mode)
		}
	}
}

func measureHistory(t *testing.T, n int, mode string) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if mode == "schema 25" {
		p, err := newProvider(db)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.UpTo(ctx, 25); err != nil {
			t.Fatal(err)
		}
	} else if _, err := Migrate(ctx, db, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO spaces (id, name, type) VALUES (1, 'Shared', 'managed')`)
	if mode == "27 recording" {
		mustExec(t, db, `INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (1, 1, 0)`)
	}

	start := time.Now()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('top', 1, 'Top', 1)`); err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key)
		VALUES (?, 1, 'top', ?, 0, 1000, 'text/plain', ?)`)
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		id := fmt.Sprintf("%08d-0000-4000-8000-%012d", i, i)
		if _, err := stmt.ExecContext(ctx, id, fmt.Sprintf("file %06d.txt", i), "files/objects/00/"+id); err != nil {
			t.Fatal(err)
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	insert := time.Since(start)

	var lineBytes string
	if mode == "27 recording" {
		lineBytes = historyRoom(t, db)
	}
	if mode == "27 not followed" {
		// Enable: the baseline of the space, in one statement.
		start = time.Now()
		if _, err := store.New(db).HistoryBaseline(ctx, store.HistoryBaselineParams{SpaceID: 1, At: 1}); err != nil {
			t.Fatal(err)
		}
		lineBytes = fmt.Sprintf("(baseline of %d nodes: %v)", n+1, time.Since(start).Round(time.Millisecond))
	}

	start = time.Now()
	mustExec(t, db, `DELETE FROM nodes WHERE id = 'top'`)
	del := time.Since(start)
	lines := 0
	if mode != "schema 25" {
		lines = count(t, db, `SELECT count(*) FROM node_history`)
	}
	t.Logf("%7d items, %-16s first scan %8v, deletion for good %8v, %d history lines %s",
		n, mode, insert.Round(time.Millisecond), del.Round(time.Millisecond), lines, lineBytes)
}

// historyRoom returns the room the lines of node_history take with their
// indexes, per line (dbstat).
func historyRoom(t *testing.T, db *sql.DB) string {
	var bytes, lines int64
	err := db.QueryRowContext(context.Background(), `SELECT sum(pgsize) FROM dbstat
		WHERE name = 'node_history' OR name LIKE 'node_history_%'`).Scan(&bytes)
	if err != nil {
		return "(dbstat: " + err.Error() + ")"
	}
	lines = int64(count(t, db, `SELECT count(*) FROM node_history`))
	return fmt.Sprintf("(after the scan: %d lines, %d bytes with the indexes, %d per line)", lines, bytes, bytes/lines)
}
