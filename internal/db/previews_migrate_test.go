package db

import (
	"path/filepath"
	"sort"
	"testing"
)

// Migrating to the previews queues only the files whose content may say
// more than their type (images, unknown types), not every PDF and text
// file; each job knows its owner, for the turns of the worker.
func TestPreviewMigrationsQueue(t *testing.T) {
	ctx := t.Context()
	db, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	p, err := newProvider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 9); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, username, password_hash, is_admin) VALUES (7, 'alex', 'x', 0)`,
		`INSERT INTO spaces (id, name, type, owner_id) VALUES (1, 'Alex', 'managed', 7)`,
		`INSERT INTO spaces (id, name, type) VALUES (2, 'Team', 'managed')`,
		`INSERT INTO nodes (id, space_id, name, is_dir, size, mime) VALUES
			('png', 1, 'a.png', 0, 1, 'image/png'), ('heic', 2, 'b.heic', 0, 1, 'image/heic'),
			('bin', 2, 'c', 0, 1, 'application/octet-stream'), ('none', 2, 'd', 0, 1, ''),
			('pdf', 1, 'e.pdf', 0, 1, 'application/pdf'), ('txt', 2, 'f.txt', 0, 1, 'text/plain'),
			('dir', 1, 'g', 1, 0, '')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, `SELECT node_id, owner FROM preview_jobs`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var id, owner string
		if err := rows.Scan(&id, &owner); err != nil {
			t.Fatal(err)
		}
		got = append(got, id+":"+owner)
	}
	sort.Strings(got)
	want := []string{"bin:s2", "heic:s2", "none:s2", "png:u7"}
	if len(got) != len(want) {
		t.Fatalf("queued %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("queued %v, want %v", got, want)
			break
		}
	}
	// A job queued later gets its owner from the trigger.
	if _, err := db.ExecContext(ctx, `INSERT INTO nodes (id, space_id, name, is_dir, size, mime) VALUES ('new', 1, 'n.jpg', 0, 1, 'image/jpeg')`); err != nil {
		t.Fatal(err)
	}
	var owner string
	if err := db.QueryRowContext(ctx, `SELECT owner FROM preview_jobs WHERE node_id = 'new'`).Scan(&owner); err != nil || owner != "u7" {
		t.Errorf("owner of a new job = %q, %v", owner, err)
	}
}
