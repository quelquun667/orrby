package db

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

// The third v0.2 schema wave (issue #134): the triggers that queue the
// files worth hashing.

// v02cObjects are the schema objects migration 24 adds, by type.
var v02cObjects = map[string][]string{
	"trigger": {"nodes_hash_insert", "nodes_hash_change"},
}

const (
	hashA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hashB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// v02cProblems runs every write path that must (or must not) queue a file
// for its hash, as the code writes them, and returns what went wrong. The
// mutation test runs it with each trigger dropped in turn.
func v02cProblems(t *testing.T, db *sql.DB) []string {
	t.Helper()
	ctx := t.Context()
	var problems []string
	exec := func(q string, args ...any) {
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			problems = append(problems, fmt.Sprintf("%.80s: %v", q, err))
		}
	}
	jobs := func() string {
		var s sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT group_concat(node_id, ',') FROM (SELECT node_id FROM hash_jobs ORDER BY node_id)`).Scan(&s); err != nil {
			problems = append(problems, err.Error())
		}
		return s.String
	}
	expect := func(what, want string) {
		if got := jobs(); got != want {
			problems = append(problems, fmt.Sprintf("%s: jobs %q, want %q", what, got, want))
		}
	}
	reset := func() { exec(`DELETE FROM hash_jobs`) }
	// The managed insert (createNode, internal/db/queries/nodes.sql).
	file := func(id string, spaceID, size int64, sha string) {
		exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key, sha256, created_at, updated_at)
			VALUES (?, ?, NULL, ?, 0, ?, 'text/plain', ?, nullif(?, ''), 1, 1)`, id, spaceID, id, size, "blob/"+id, sha)
	}
	// The scanner's insert or update (MountIndexPut, internal/db/queries/mounts.sql).
	mountPut := func(id, rel string, size, mtime int64) {
		exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, rel_path, mtime,
				fs_dev, fs_ino, fs_mtime_ns, fs_ctime_ns, fs_btime_ns, created_at, updated_at)
			VALUES (?, 3, NULL, ?, 0, ?, 'text/plain', ?, 1, 1, ?, ?, ?, NULL, 1, 1)
			ON CONFLICT (space_id, rel_path) WHERE rel_path IS NOT NULL AND deleted_at IS NULL
			DO UPDATE SET is_dir = excluded.is_dir, size = excluded.size, mtime = excluded.mtime,
				fs_dev = excluded.fs_dev, fs_ino = excluded.fs_ino, fs_mtime_ns = excluded.fs_mtime_ns,
				fs_ctime_ns = excluded.fs_ctime_ns, updated_at = excluded.updated_at`,
			id, rel, size, rel, mtime, mtime, mtime)
	}

	// Alone, a file is not queued; the second of its size queues both, an
	// upload (with its hash) only the other one.
	file("a", 1, 10, "")
	expect("a file alone", "")
	file("b", 1, 10, hashA)
	expect("an upload next to a file of its size", "a")
	file("c", 1, 10, "")
	expect("a third file of that size", "a,c")
	reset()
	// Another space, a folder, empty files: nothing.
	file("x", 2, 10, "")
	exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, created_at, updated_at) VALUES ('dir', 1, 'dir', 1, 0, 1, 1)`)
	file("z1", 1, 0, "")
	file("z2", 1, 0, "")
	expect("another space, a folder, empty files", "")
	// The first two of a size queue each other, the next ones only
	// themselves: the others were queued already (bounded work).
	file("w1", 1, 80, "")
	file("w2", 1, 80, "")
	expect("two files of a size", "w1,w2")
	reset()
	file("w3", 1, 80, "")
	expect("the third file of a size", "w3")
	reset()

	// A hashed file whose content changes (an upload replaced in place, a
	// new object) loses its hash and is queued, as it shares its size.
	file("p", 1, 20, hashA)
	file("q", 1, 20, hashB)
	expect("two uploads", "")
	exec(`UPDATE nodes SET object_key = 'blob/p2' WHERE id = 'p'`)
	expect("a new object", "p")
	reset()
	// A statement that writes the new hash with the new content is not a
	// change to hash again.
	exec(`UPDATE nodes SET object_key = 'blob/q2', sha256 = ? WHERE id = 'q'`, hashA)
	expect("new content with its hash", "")

	// A file whose size changes to a shared one queues both.
	file("s", 1, 50, "")
	file("t", 1, 60, "")
	exec(`UPDATE nodes SET size = 50 WHERE id = 't'`)
	expect("a size that becomes shared", "s,t")
	reset()

	// Restored from the trash next to a file of its size.
	file("v", 1, 70, "")
	exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key, created_at, updated_at, deleted_at)
		VALUES ('u', 1, 'u', 0, 70, 'blob/u', 1, 1, 5)`)
	expect("a trashed file", "")
	exec(`UPDATE nodes SET deleted_at = NULL, trash_batch = NULL, name = 'u' WHERE id = 'u'`)
	expect("a restore", "u,v")
	reset()
	// Trashing queues nothing.
	exec(`UPDATE nodes SET deleted_at = 9 WHERE id = 'u'`)
	expect("a trash", "")

	// Mounted space: the scanner finds two files of a size, then one of
	// them is changed outside Orrby after it was hashed.
	mountPut("m1", "m1.txt", 30, 100)
	mountPut("m2", "m2.txt", 30, 100)
	expect("a scan", "m1,m2")
	reset()
	exec(`UPDATE nodes SET sha256 = ? WHERE id IN ('m1', 'm2')`, hashA)
	mountPut("m1", "m1.txt", 30, 200)
	expect("a file changed on the disk", "m1")
	var sha sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT sha256 FROM nodes WHERE id = 'm1'`).Scan(&sha); err != nil || sha.Valid {
		problems = append(problems, fmt.Sprintf("hash of the changed file: %v, %v; want none", sha, err))
	}
	reset()
	// The scanner's update of a file whose times did not change: nothing.
	mountPut("m2", "m2.txt", 30, 100)
	expect("a rescan without change", "")
	// MountIndexUpdate, to a size another file has.
	mountPut("m3", "m3.txt", 31, 100)
	exec(`UPDATE nodes SET size = 30, mtime = 2, fs_mtime_ns = 300, fs_ctime_ns = 300, updated_at = 2 WHERE id = 'm3' AND deleted_at IS NULL`)
	expect("a file that grew to a shared size", "m3")
	return problems
}

func TestV02cHashQueueTriggers(t *testing.T) {
	db := openTest(t)
	mustExec(t, db, v02cFill...)
	for _, p := range v02cProblems(t, db) {
		t.Error(p)
	}
}

// Mutation: with either trigger dropped, v02cProblems finds something wrong.
func TestV02cEachTriggerIsNeeded(t *testing.T) {
	for _, name := range v02cObjects["trigger"] {
		t.Run(name, func(t *testing.T) {
			db := openTest(t)
			mustExec(t, db, v02cFill...)
			mustExec(t, db, `DROP TRIGGER `+name)
			if len(v02cProblems(t, db)) == 0 {
				t.Errorf("without trigger %s, no test fails", name)
			}
		})
	}
}

// The candidate rule of the background worker (QueueHashCandidates in
// internal/db/queries/hashes.sql, copied here): on 50,000 unhashed files of
// which 200 share their size with another, only those 200 are queued.
func TestV02cCandidatesAmongManyFiles(t *testing.T) {
	db := openTest(t)
	mustExec(t, db, v02cFill...)
	ctx := t.Context()
	// Files from before 0.2: no trigger yet, as at the upgrade. 100 pairs
	// of sizes, then unique sizes.
	mustExec(t, db, `DROP TRIGGER nodes_hash_insert`)
	mustExec(t, db, `WITH RECURSIVE i(n) AS (SELECT 0 UNION ALL SELECT n + 1 FROM i WHERE n < 49999)
		INSERT INTO nodes (id, space_id, name, is_dir, size, object_key, created_at, updated_at)
		SELECT printf('n%05d', n), 1, printf('n%05d', n), 0,
			CASE WHEN n < 200 THEN 1 + n / 2 ELSE 1000 + n END, printf('blob/n%05d', n), 1, 1 FROM i`)
	res, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO hash_jobs (node_id)
		SELECT n.id FROM nodes n
		WHERE n.space_id = 1 AND n.is_dir = 0 AND n.deleted_at IS NULL AND n.size > 0 AND n.sha256 IS NULL
			AND EXISTS (SELECT 1 FROM nodes o WHERE o.space_id = n.space_id AND o.size = n.size AND o.is_dir = 0
				AND o.deleted_at IS NULL AND o.id <> n.id)`)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := res.RowsAffected(); n != 200 {
		t.Errorf("queued %d files, want the 200 of shared sizes", n)
	}
	if got := count(t, db, `SELECT count(*) FROM hash_jobs WHERE CAST(substr(node_id, 2) AS INTEGER) >= 200`); got != 0 {
		t.Errorf("%d files of unique sizes queued", got)
	}
}

// v02cFill is the base of the trigger tests: an account, two managed
// spaces and a mounted one.
var v02cFill = []string{
	`INSERT INTO users (id, username, password_hash) VALUES (1, 'alex', 'h')`,
	`INSERT INTO spaces (id, name, type, owner_id) VALUES (1, 'Alex', 'managed', 1)`,
	`INSERT INTO spaces (id, name, type) VALUES (2, 'Shared', 'managed')`,
	`INSERT INTO spaces (id, name, type, root_path) VALUES (3, 'Disk', 'mounted', '/mnt/disk')`,
	`INSERT INTO mounts (space_id) VALUES (3)`,
}

// The plan of the triggers' lookups uses the size index (bounded work at
// each insert, whatever the number of files of one size).
func TestV02cTriggerLookupUsesTheSizeIndex(t *testing.T) {
	db := openTest(t)
	q := `SELECT 1 FROM nodes WHERE space_id = 1 AND size = 10 AND is_dir = 0 AND deleted_at IS NULL AND id <> 'x' LIMIT 2`
	if !plan(t, db, q) {
		t.Errorf("the lookup of the triggers does not use nodes_space_size")
	}
	if !strings.Contains(strings.Join(v02bObjects["index"], " "), "nodes_space_size") {
		t.Fatal("nodes_space_size is not a v0.2 index any more")
	}
}
