package db

import (
	"path/filepath"
	"slices"
	"testing"
)

// Migrating to 39 queues the 3D files already there, by their name, and
// writes no row of nodes; afterwards the triggers queue the new 3D files
// of managed spaces and the 3D files whose content changes.
func TestPreviews3DMigration(t *testing.T) {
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
	if _, err := p.UpTo(ctx, 38); err != nil {
		t.Fatal(err)
	}
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO users (id, username, password_hash, is_admin) VALUES (7, 'alex', 'x', 0)`)
	exec(`INSERT INTO spaces (id, name, type, owner_id) VALUES (1, 'Alex', 'managed', 7)`)
	exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, object_key) VALUES
		('stl', 1, 'cube.STL', 0, 1, 'text/plain', 'k1'), ('glb', 1, 'cube.glb', 0, 1, 'application/octet-stream', 'k2'),
		('obj', 1, 'a.obj', 0, 1, 'text/plain', 'k3'), ('3mf', 1, 'a.3mf', 0, 1, 'application/zip', 'k4'),
		('gltf', 1, 'a.gltf', 0, 1, 'application/json', 'k5'),
		('txt', 1, 'notes.txt', 0, 1, 'text/plain', 'k6'), ('stltxt', 1, 'a.stl.txt', 0, 1, 'text/plain', 'k7'),
		('dir', 1, 'models.stl', 1, 0, '', NULL)`)
	exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, object_key, deleted_at) VALUES
		('gone', 1, 'old.stl', 0, 1, 'text/plain', 'k8', 5)`)
	// A 3D file already queued (a job of 00010) keeps its one job.
	exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, object_key) VALUES ('png', 1, 'x.glb', 0, 1, 'image/png', 'k9')`)
	before := queryStrings(t, db, `SELECT id || ' ' || mime || ' ' || thumb_state FROM nodes ORDER BY id`)
	beforeJobs := queryStrings(t, db, `SELECT node_id || ' ' || id FROM preview_jobs ORDER BY node_id`)
	if !slices.Equal(beforeJobs, []string{"png 1"}) {
		t.Fatalf("jobs before = %v", beforeJobs)
	}

	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if after := queryStrings(t, db, `SELECT id || ' ' || mime || ' ' || thumb_state FROM nodes ORDER BY id`); !slices.Equal(after, before) {
		t.Errorf("nodes changed:\n%v\n%v", before, after)
	}
	jobs := queryStrings(t, db, `SELECT node_id || ' ' || owner FROM preview_jobs ORDER BY node_id`)
	want := []string{"3mf u7", "glb u7", "gltf u7", "obj u7", "png u7", "stl u7"}
	if !slices.Equal(jobs, want) {
		t.Errorf("jobs = %v, want %v", jobs, want)
	}
	if got := queryStrings(t, db, `SELECT CAST(id AS TEXT) FROM preview_jobs WHERE node_id = 'png'`); !slices.Equal(got, []string{"1"}) {
		t.Errorf("the job already there was replaced: %v", got)
	}

	// The triggers: a new 3D file of a managed space, not of a mounted one
	// (00010's trigger queues those), not a folder, not another type.
	exec(`DELETE FROM preview_jobs`)
	exec(`INSERT INTO spaces (id, name, type, root_path) VALUES (2, 'Disk', 'mounted', '/srv/disk')`)
	exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, object_key, thumb_state) VALUES
		('n1', 1, 'n1.stl', 0, 1, 'model/stl', 'k10', 'none'), ('n2', 1, 'n2.glb', 0, 1, 'model/gltf-binary', 'k11', 'none'),
		('n3', 1, 'n3.pdf', 0, 1, 'application/pdf', 'k12', 'none'), ('n4', 1, 'n4', 1, 0, 'model/stl', NULL, 'none')`)
	exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, rel_path, thumb_state) VALUES
		('m1', 2, 'm1.obj', 0, 1, 'model/obj', 'm1.obj', 'none')`)
	got := queryStrings(t, db, `SELECT n.id || ' ' || n.thumb_state || ' ' || (SELECT count(*) FROM preview_jobs j WHERE j.node_id = n.id)
		FROM nodes n WHERE n.id IN ('n1', 'n2', 'n3', 'n4', 'm1') ORDER BY n.id`)
	want = []string{"m1 none 1", "n1 pending 1", "n2 pending 1", "n3 none 0", "n4 none 0"}
	if !slices.Equal(got, want) {
		t.Errorf("after inserts: %v, want %v", got, want)
	}

	// A changed 3D file is queued again, with a new job, and pending; a
	// change of its name alone is not a change of content.
	exec(`UPDATE nodes SET thumb_state = 'ready' WHERE id IN ('n1', 'n2')`)
	old := queryStrings(t, db, `SELECT CAST(id AS TEXT) FROM preview_jobs WHERE node_id = 'n1'`)
	exec(`UPDATE nodes SET object_key = 'k13', size = 2 WHERE id = 'n1'`)
	exec(`UPDATE nodes SET name = 'renamed.glb' WHERE id = 'n2'`)
	got = queryStrings(t, db, `SELECT n.id || ' ' || n.thumb_state FROM nodes n WHERE n.id IN ('n1', 'n2') ORDER BY n.id`)
	if !slices.Equal(got, []string{"n1 pending", "n2 ready"}) {
		t.Errorf("after updates: %v", got)
	}
	if now := queryStrings(t, db, `SELECT CAST(id AS TEXT) FROM preview_jobs WHERE node_id = 'n1'`); len(now) != 1 || slices.Equal(now, old) {
		t.Errorf("job of the changed file: %v, before %v", now, old)
	}
}
