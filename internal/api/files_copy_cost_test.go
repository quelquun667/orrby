package api

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/db/store"
)

// costRow is one node of a measured copy: 1 folder then 19 files.
func costRows(n int, parent string) []store.Node {
	rows := make([]store.Node, 0, n)
	dir := ""
	for i := range n {
		id := uuid.NewString()
		if i%20 == 0 {
			rows = append(rows, store.Node{ID: id, ParentID: sql.NullString{String: parent, Valid: true},
				Name: fmt.Sprintf("folder %d", i), IsDir: true})
			dir = id
			continue
		}
		rows = append(rows, store.Node{ID: id, ParentID: sql.NullString{String: dir, Valid: true},
			Name: fmt.Sprintf("report %d.pdf", i), Size: 16 << 10, Mime: "application/pdf",
			ObjectKey: sql.NullString{String: uuid.NewString(), Valid: true},
			Sha256:    sql.NullString{String: strings.Repeat("e3", 32), Valid: true}})
	}
	return rows
}

// TestCopyCommitCostBreakdown splits the cost of one node of a copy's
// commit: the generated queries, prepared statements, and each trigger of
// an insert into nodes (dropped one after the other). A long test: it logs
// the times and bounds nothing.
func TestCopyCommitCostBreakdown(t *testing.T) {
	if testing.Short() {
		t.Skip("long: a measure")
	}
	f := newFilesEnv(t)
	ctx := t.Context()
	f.exec(`INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (?, 1, 0)`, f.alexSpace)
	const n = 4000
	run := func(label string, fn func(ctx context.Context, tx *sql.Tx, q *store.Queries, rows []store.Node) error) {
		parent := uuid.NewString()
		f.addNode(parent, f.alexSpace, "", parent, true)
		rows := costRows(n, parent)
		start := time.Now()
		if err := f.srv.withSQLTx(ctx, func(tx *sql.Tx, q *store.Queries) error { return fn(ctx, tx, q, rows) }); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		d := time.Since(start)
		t.Logf("%-40s %v per node (%v for %d)", label, d/n, d, n)
	}
	sqlc := func(events bool) func(context.Context, *sql.Tx, *store.Queries, []store.Node) error {
		return func(ctx context.Context, _ *sql.Tx, q *store.Queries, rows []store.Node) error {
			now := time.Now()
			for _, r := range rows {
				node, err := q.CreateNode(ctx, store.CreateNodeParams{ID: r.ID, SpaceID: f.alexSpace, ParentID: r.ParentID,
					Name: r.Name, IsDir: r.IsDir, Size: r.Size, Mime: r.Mime, ObjectKey: r.ObjectKey, Sha256: r.Sha256,
					CreatedAt: now.Unix(), UpdatedAt: now.Unix(), ThumbState: initialThumbState(r.IsDir, r.Mime)})
				if err != nil {
					return err
				}
				if events {
					if err := recordEvent(ctx, q, nodeEvent{Node: node, Type: "create", UserID: f.alex.ID, At: now}); err != nil {
						return err
					}
				}
			}
			return nil
		}
	}
	prepared := func(ctx context.Context, tx *sql.Tx, _ *store.Queries, rows []store.Node) error {
		ins, err := tx.PrepareContext(ctx, copyInsertNodeSQL)
		if err != nil {
			return err
		}
		ev, err := tx.PrepareContext(ctx, copyInsertEventSQL)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		for _, r := range rows {
			if _, err := ins.ExecContext(ctx, r.ID, f.alexSpace, r.ParentID, r.Name, r.IsDir, r.Size, r.Mime, r.ObjectKey, r.Sha256,
				now, now, initialThumbState(r.IsDir, r.Mime)); err != nil {
				return err
			}
			if _, err := ev.ExecContext(ctx, r.ID, f.alexSpace, r.ObjectKey, sql.NullInt64{Int64: r.Size, Valid: !r.IsDir}, now, f.alex.ID); err != nil {
				return err
			}
		}
		return nil
	}
	run("sqlc CreateNode + recordEvent", sqlc(true))
	run("sqlc CreateNode only", sqlc(false))
	run("prepared node + event", prepared)
	var triggers []string
	rows, err := f.db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'trigger' AND tbl_name = 'nodes' AND sql LIKE '%AFTER INSERT ON nodes%'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		triggers = append(triggers, name)
	}
	_ = rows.Close()
	for _, tr := range triggers {
		f.exec(`DROP TRIGGER ` + tr)
		run("prepared, without "+tr+" and those above", prepared)
	}
}
