package db

import (
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// historyTriggers are the triggers of migration 00027 on nodes.
var historyTriggers = []string{
	"node_history_create", "node_history_content", "node_history_move", "node_history_narrowed",
	"node_history_trash", "node_history_gone", "history_blobs_node_gone", "node_history_meta",
}

const (
	shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shaB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// historyBase is a database with the history recording two managed spaces:
// 1 (Alex's, with a quota) and 2 (shared). Space 3 is mounted and has a
// recording row anyway (the triggers must still ignore it); space 4 is
// managed and not followed.
func historyBase(t *testing.T) *sql.DB {
	t.Helper()
	db := openTest(t)
	mustExec(t, db,
		`INSERT INTO users (id, username, password_hash, quota_bytes) VALUES (1, 'alex', 'h', 1000000)`,
		`INSERT INTO spaces (id, name, type, owner_id) VALUES (1, 'Alex', 'managed', 1)`,
		`INSERT INTO spaces (id, name, type) VALUES (2, 'Shared', 'managed')`,
		`INSERT INTO spaces (id, name, type, root_path) VALUES (3, 'Disk', 'mounted', '/mnt/disk')`,
		`INSERT INTO mounts (space_id) VALUES (3)`,
		`INSERT INTO spaces (id, name, type) VALUES (4, 'Other', 'managed')`,
		`INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (1, 1, 0), (2, 1, 0), (3, 1, 0)`,
	)
	return db
}

// historyLines returns the lines written since id after, as
// "node|kind|parent|prev|name|key|size|trashed|narrowed", in order.
func historyLines(t *testing.T, db *sql.DB, after int64) []string {
	t.Helper()
	return queryStrings(t, db, `SELECT node_id || '|' || kind || '|' || coalesce(parent_id, '-') || '|' ||
		coalesce(prev_parent_id, '-') || '|' || name || '|' || coalesce(object_key, '-') || '|' || size || '|' ||
		trashed || '|' || narrowed FROM node_history WHERE id > ? ORDER BY id`, after)
}

func lastLineID(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	return int64(count(t, db, `SELECT coalesce(max(id), 0) FROM node_history`))
}

func wantLines(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s: lines\n%s\nwant\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Every line is dated by the database clock, and copies the dates and
// type of the node.
func TestHistoryCreateWritesTheNewNode(t *testing.T) {
	db := historyBase(t)
	before := count(t, db, `SELECT unixepoch()`)
	mustExec(t, db,
		`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('d', 1, 'Docs', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key, sha256, created_at, updated_at)
		 VALUES ('f', 1, 'd', 'a.txt', 0, 10, 'text/plain', 'k1', '`+shaA+`', 100, 200)`,
	)
	after := count(t, db, `SELECT unixepoch()`)
	wantLines(t, "create", historyLines(t, db, 0),
		"d|create|-|-|Docs|-|0|0|0",
		"f|create|d|-|a.txt|k1|10|0|0")
	var space, created, modified, at int
	var mime, sha string
	if err := db.QueryRowContext(t.Context(), `SELECT space_id, created_at, modified_at, at, mime, sha256
		FROM node_history WHERE node_id = 'f'`).Scan(&space, &created, &modified, &at, &mime, &sha); err != nil {
		t.Fatal(err)
	}
	if space != 1 || created != 100 || modified != 200 || mime != "text/plain" || sha != shaA {
		t.Errorf("line of f: space %d, created %d, modified %d, mime %q, sha %q", space, created, modified, mime, sha)
	}
	if at < before || at > after {
		t.Errorf("at = %d, want between %d and %d", at, before, after)
	}
}

// A new content writes a "content" line; the old object becomes an old
// version kept in history_blobs, and a version made current again leaves
// it. A digest left as it was is stale: the line has none until the hasher
// sets it, and then only the lines of that object get it.
func TestHistoryContentKeepsTheOldObject(t *testing.T) {
	db := historyBase(t)
	mustExec(t, db,
		`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, object_key, sha256) VALUES ('f', 1, 'a.txt', 0, 10, 'text/plain', 'k1', '`+shaA+`')`)
	start := lastLineID(t, db)
	mustExec(t, db, `UPDATE nodes SET object_key = 'k2', size = 20, updated_at = 300 WHERE id = 'f'`)
	wantLines(t, "content", historyLines(t, db, start), "f|content|-|-|a.txt|k2|20|0|0")
	if got := queryStrings(t, db, `SELECT coalesce(sha256, '-') || '|' || modified_at FROM node_history WHERE id > ?`, start); strings.Join(got, ",") != "-|300" {
		t.Errorf("content line sha|modified = %v, want -|300", got)
	}
	if got := queryStrings(t, db, `SELECT object_key || '|' || node_id || '|' || space_id || '|' || size || '|' || (released_at >= unixepoch() - 5) FROM history_blobs`); strings.Join(got, ",") != "k1|f|1|10|1" {
		t.Errorf("history_blobs = %v, want k1|f|1|10|1", got)
	}

	// The hasher, then the type read from the content.
	mustExec(t, db, `UPDATE nodes SET sha256 = '`+shaB+`' WHERE id = 'f'`,
		`UPDATE nodes SET mime = 'text/markdown' WHERE id = 'f'`)
	if got := queryStrings(t, db, `SELECT object_key || '|' || sha256 || '|' || mime FROM node_history ORDER BY id`); strings.Join(got, ",") !=
		"k1|"+shaA+"|text/plain,k2|"+shaB+"|text/markdown" {
		t.Errorf("lines after the hasher = %v", got)
	}

	// An unchanged object, set again, is no change.
	start = lastLineID(t, db)
	mustExec(t, db, `UPDATE nodes SET object_key = 'k2', size = 20 WHERE id = 'f'`)
	wantLines(t, "same content", historyLines(t, db, start))

	// The old version made current again (RestoreVersion).
	mustExec(t, db, `UPDATE nodes SET object_key = 'k1', size = 10, sha256 = '`+shaA+`', mime = 'text/plain' WHERE id = 'f'`)
	wantLines(t, "version restored", historyLines(t, db, start), "f|content|-|-|a.txt|k1|10|0|0")
	if got := queryStrings(t, db, `SELECT object_key FROM history_blobs`); strings.Join(got, ",") != "k2" {
		t.Errorf("history_blobs after restoring k1 = %v, want k2", got)
	}
}

func TestHistoryRenameAndMove(t *testing.T) {
	db := historyBase(t)
	mustExec(t, db,
		`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('d', 1, 'D', 1), ('e', 1, 'E', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key) VALUES ('f', 1, 'd', 'a.txt', 0, 3, 'k1')`)
	start := lastLineID(t, db)
	mustExec(t, db,
		`UPDATE nodes SET name = 'b.txt' WHERE id = 'f'`,
		`UPDATE nodes SET name = 'b.txt', parent_id = 'd' WHERE id = 'f'`, // nothing changes
		`UPDATE nodes SET parent_id = 'e' WHERE id = 'f'`,
		`UPDATE nodes SET parent_id = NULL WHERE id = 'f'`,
		`UPDATE nodes SET parent_id = 'd', name = 'c.txt', object_key = 'k2', size = 4 WHERE id = 'f'`,
	)
	got := historyLines(t, db, start)
	// One statement, two changes: one line of each kind, the same state,
	// in the triggers' order.
	if len(got) == 5 {
		slices.Sort(got[3:])
	}
	wantLines(t, "moves", got,
		"f|move|d|d|b.txt|k1|3|0|0",
		"f|move|e|d|b.txt|k1|3|0|0",
		"f|move|-|e|b.txt|k1|3|0|0",
		"f|content|d|-|c.txt|k2|4|0|0",
		"f|move|d|-|c.txt|k2|4|0|0")
}

// Only a change of `narrowed` writes a line, a "move" in the same place.
func TestHistoryNarrowed(t *testing.T) {
	db := historyBase(t)
	mustExec(t, db, `INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('d', 1, 'D', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('s', 1, 'd', 'S', 1)`)
	start := lastLineID(t, db)
	mustExec(t, db,
		`UPDATE nodes SET inherit_acl = 0 WHERE id = 's'`,
		`UPDATE nodes SET hidden_without_access = 1 WHERE id = 's'`, // still narrowed
		`UPDATE nodes SET inherit_acl = 1, hidden_without_access = 0 WHERE id = 's'`,
		`UPDATE nodes SET hidden_without_access = 1 WHERE id = 'd'`,
	)
	wantLines(t, "narrowed", historyLines(t, db, start),
		"s|move|d|d|S|-|0|0|1",
		"s|move|d|d|S|-|0|0|0",
		"d|move|-|-|D|-|0|0|1")
}

// Every node of a trash batch gets its line, not only the top one; a
// restore that moves back to the root writes both kinds.
func TestHistoryTrashAndRestoreEveryNodeOfTheBatch(t *testing.T) {
	db := historyBase(t)
	mustExec(t, db,
		`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('d', 1, 'D', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('s', 1, 'd', 'S', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key) VALUES
		    ('f', 1, 'd', 'f.txt', 0, 1, 'k1'), ('g', 1, 's', 'g.txt', 0, 2, 'k2')`)
	start := lastLineID(t, db)
	mustExec(t, db, `UPDATE nodes SET deleted_at = 50, trash_batch = 'b1' WHERE id IN ('d', 's', 'f', 'g')`)
	got := historyLines(t, db, start)
	wantLines(t, "trash", got,
		"d|trash|-|-|D|-|0|1|0",
		"s|trash|d|-|S|-|0|1|0",
		"f|trash|d|-|f.txt|k1|1|1|0",
		"g|trash|s|-|g.txt|k2|2|1|0")

	start = lastLineID(t, db)
	mustExec(t, db, `UPDATE nodes SET deleted_at = 60 WHERE id = 'f'`) // still in the trash
	wantLines(t, "trash date changed", historyLines(t, db, start))
	mustExec(t, db, `UPDATE nodes SET deleted_at = NULL, trash_batch = NULL WHERE id IN ('d', 's', 'g')`,
		`UPDATE nodes SET deleted_at = NULL, trash_batch = NULL, parent_id = NULL WHERE id = 'f'`)
	got = historyLines(t, db, start)
	if len(got) != 5 {
		t.Fatalf("restore: %d lines, want 5:\n%s", len(got), strings.Join(got, "\n"))
	}
	wantLines(t, "restore", got[:3],
		"d|restore|-|-|D|-|0|0|0",
		"s|restore|d|-|S|-|0|0|0",
		"g|restore|s|-|g.txt|k2|2|0|0")
	// The order of the two lines of one statement is the triggers' order.
	pair := []string{got[3], got[4]}
	slices.Sort(pair)
	if pair[0] != "f|move|-|d|f.txt|k1|1|0|0" || pair[1] != "f|restore|-|-|f.txt|k1|1|0|0" {
		t.Errorf("restore to the root: %v, want a restore and a move line", pair)
	}
}

// A deletion for good writes a "gone" line with the state before, for
// every node a cascade takes, and takes the node's old versions with it.
func TestHistoryGoneForEveryNodeOfACascade(t *testing.T) {
	db := historyBase(t)
	mustExec(t, db,
		`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('d', 1, 'D', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('s', 1, 'd', 'S', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key, sha256, deleted_at) VALUES
		    ('f', 1, 'd', 'f.txt', 0, 1, 'k1', '`+shaA+`', NULL), ('g', 1, 's', 'g.txt', 0, 2, 'k2', NULL, 70)`,
		`UPDATE nodes SET object_key = 'k1b', size = 5 WHERE id = 'f'`, // k1 becomes an old version
		`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key) VALUES ('x', 1, 'x.txt', 0, 1, 'kx')`,
		`UPDATE nodes SET object_key = 'kx2' WHERE id = 'x'`, // an old version of another node
	)
	start := lastLineID(t, db)
	mustExec(t, db, `DELETE FROM nodes WHERE id = 'd'`)
	got := historyLines(t, db, start)
	if len(got) != 4 {
		t.Fatalf("gone: %d lines, want 4:\n%s", len(got), strings.Join(got, "\n"))
	}
	for _, want := range []string{"d|gone|-|-|D|-|0|0|0", "s|gone|d|-|S|-|0|0|0", "f|gone|d|-|f.txt|-|5|0|0", "g|gone|s|-|g.txt|-|2|1|0"} {
		if !strings.Contains(strings.Join(got, "\n"), want) {
			t.Errorf("gone lines %v miss %q", got, want)
		}
	}
	if n := count(t, db, `SELECT count(*) FROM node_history WHERE id > `+itoa(start)+` AND sha256 IS NOT NULL`); n != 0 {
		t.Errorf("%d gone lines name a digest, want 0", n)
	}
	if got := queryStrings(t, db, `SELECT object_key FROM pending_blob_deletes ORDER BY object_key`); strings.Join(got, ",") != "k1" {
		t.Errorf("queued = %v, want k1 (the old version of f)", got)
	}
	if got := queryStrings(t, db, `SELECT object_key FROM history_blobs`); strings.Join(got, ",") != "kx" {
		t.Errorf("history_blobs = %v, want kx (x is still there)", got)
	}
}

// The space of a deleted account goes with its nodes: a gone line each,
// and their old versions queued, recording or not.
func TestHistoryAccountDeletionTakesTheOldVersions(t *testing.T) {
	db := historyBase(t)
	mustExec(t, db,
		`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('d', 1, 'D', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key) VALUES ('f', 1, 'd', 'f.txt', 0, 1, 'k1')`,
		`UPDATE nodes SET object_key = 'k2' WHERE id = 'f'`,
		`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key) VALUES ('h', 2, 'h.txt', 0, 1, 'kh')`,
		`UPDATE nodes SET object_key = 'kh2' WHERE id = 'h'`,
	)
	start := lastLineID(t, db)
	mustExec(t, db, `DELETE FROM spaces WHERE id = 1`)
	if n := count(t, db, `SELECT count(*) FROM node_history WHERE kind = 'gone' AND id > `+itoa(start)); n != 2 {
		t.Errorf("%d gone lines, want 2", n)
	}
	// Not recording: no line, the old versions still go.
	mustExec(t, db, `UPDATE history_spaces SET recording = 0`)
	start = lastLineID(t, db)
	mustExec(t, db, `DELETE FROM spaces WHERE id = 2`)
	wantLines(t, "not recording", historyLines(t, db, start))
	if got := queryStrings(t, db, `SELECT object_key FROM pending_blob_deletes ORDER BY object_key`); strings.Join(got, ",") != "k1,kh" {
		t.Errorf("queued = %v, want k1,kh", got)
	}
	if n := count(t, db, `SELECT count(*) FROM history_blobs`); n != 0 {
		t.Errorf("%d history_blobs left, want 0", n)
	}
}

// Nothing is written for a space not recording (the history disabled, or
// erased by chunks after Disable), a space never followed, or a mounted
// space even with a recording row.
func TestHistoryWritesNothingWhenNotRecording(t *testing.T) {
	db := historyBase(t)
	mustExec(t, db,
		`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('d1', 1, 'D', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key) VALUES ('f1', 1, 'd1', 'f', 0, 1, 'k1')`,
		`UPDATE history_spaces SET recording = 0 WHERE space_id = 1`)
	start := lastLineID(t, db)
	gestures := func(space, sfx string) {
		mustExec(t, db,
			`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('n`+sfx+`', `+space+`, 'N`+sfx+`', 1)`,
			`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key) VALUES ('g`+sfx+`', `+space+`, 'n`+sfx+`', 'g', 0, 1, 'kg`+sfx+`')`,
			`UPDATE nodes SET object_key = 'kg`+sfx+`b', size = 2 WHERE id = 'g`+sfx+`'`,
			`UPDATE nodes SET name = 'h' WHERE id = 'g`+sfx+`'`,
			`UPDATE nodes SET inherit_acl = 0 WHERE id = 'g`+sfx+`'`,
			`UPDATE nodes SET deleted_at = 5 WHERE id = 'g`+sfx+`'`,
			`UPDATE nodes SET deleted_at = NULL WHERE id = 'g`+sfx+`'`,
			`DELETE FROM nodes WHERE id = 'n`+sfx+`'`,
		)
	}
	gestures("1", "1")
	mustExec(t, db, `UPDATE nodes SET object_key = 'k1b' WHERE id = 'f1'`, `DELETE FROM nodes WHERE id = 'd1'`)
	gestures("3", "3")
	gestures("4", "4")
	wantLines(t, "not recording", historyLines(t, db, start))
	if n := count(t, db, `SELECT count(*) FROM history_blobs`); n != 0 {
		t.Errorf("%d history_blobs written, want 0", n)
	}
	// The same gestures in a recording space write.
	gestures("2", "2")
	if n := count(t, db, `SELECT count(*) FROM node_history WHERE id > `+itoa(start)); n != 9 {
		t.Errorf("recording space: %d lines, want 9", n)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
