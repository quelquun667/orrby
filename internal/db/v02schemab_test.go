package db

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The second v0.2 schema wave (issue #132): hash jobs, user preferences,
// the size index and the owner of a thumbnail.

// v02bObjects are the schema objects migrations 20 to 23 add, by type.
var v02bObjects = map[string][]string{
	"table":   {"hash_jobs", "user_prefs"},
	"index":   {"hash_jobs_due", "nodes_space_size", "thumbnails_made_by"},
	"trigger": {"nodes_sha256_change"},
}

// v02bBaseVersion is the schema of the first v0.2 wave (issue #112).
const v02bBaseVersion = 19

func TestV02bSchemaObjects(t *testing.T) {
	got := schemaObjects(t, openTest(t))
	for typ, names := range v02bObjects {
		for _, name := range names {
			if _, ok := got[typ+" "+name]; !ok {
				t.Errorf("missing %s %s", typ, name)
			}
		}
	}
	// The size index holds only live files: partial, with both clauses.
	var partial int
	var idxSQL string
	if err := openTest(t).QueryRowContext(t.Context(), `SELECT l.partial, m.sql FROM pragma_index_list('nodes') l JOIN sqlite_master m ON m.name = l.name WHERE l.name = 'nodes_space_size'`).Scan(&partial, &idxSQL); err != nil {
		t.Fatal(err)
	}
	if partial != 1 || !strings.Contains(idxSQL, "is_dir = 0") || !strings.Contains(idxSQL, "deleted_at IS NULL") {
		t.Errorf("nodes_space_size: partial = %d, sql = %q; want a partial index on live files", partial, idxSQL)
	}
	var cols []string
	rows, err := openTest(t).QueryContext(t.Context(), `SELECT name FROM pragma_table_info('thumbnails') ORDER BY cid`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, c)
	}
	if got := strings.Join(cols, ","); got != "node_id,size,object_key,content_type,made_by" {
		t.Errorf("thumbnails columns = %s", got)
	}
}

// A database of the first v0.2 wave, with its nodes, hashes and
// thumbnails, migrates up, keeps every row, and Down brings back exactly
// that schema and those rows; Up again works.
func TestV02bMigrationFrom019(t *testing.T) {
	ctx := t.Context()
	n := v02Nodes(t)
	e := newV02Env(t)
	p, err := newProvider(e.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, v02bBaseVersion); err != nil {
		t.Fatal(err)
	}
	e.fill(t, n)
	mustExec(t, e.db,
		`UPDATE nodes SET sha256 = printf('%064x', size) WHERE is_dir = 0 AND CAST(substr(id, 2) AS INTEGER) % 2 = 0`,
		`INSERT INTO thumbnails (node_id, size, object_key) SELECT id, 256, 't/' || id FROM nodes WHERE is_dir = 0 AND CAST(substr(id, 2) AS INTEGER) % 5 = 0`)
	before := schemaObjects(t, e.db)
	// data counts the rows the migrations must keep; extra is added to the
	// rows of the change feed.
	data := func(extra int) string {
		return fmt.Sprint(
			count(t, e.db, `SELECT count(*) FROM nodes`),
			count(t, e.db, `SELECT count(*) FROM nodes WHERE sha256 IS NOT NULL`),
			count(t, e.db, `SELECT count(*) FROM thumbnails`),
			count(t, e.db, `SELECT count(*) FROM node_changes`)+extra,
			count(t, e.db, `SELECT count(*) FROM nodes_name_fts`))
	}
	wantData := data(0)

	start := time.Now()
	v, err := Migrate(ctx, e.db, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("migration of %d nodes from %d to %d: %v (copy before migrating included)", n, v02bBaseVersion, v, time.Since(start))
	if v != 40 {
		t.Errorf("schema version = %d, want 40", v)
	}
	if got := data(0); got != wantData {
		t.Errorf("rows after Up = %s, want %s", got, wantData)
	}
	for q, want := range map[string]int{
		`SELECT count(*) FROM thumbnails WHERE made_by IS NULL`: count(t, e.db, `SELECT count(*) FROM thumbnails`),
		`SELECT count(*) FROM hash_jobs`:                        0,
		`SELECT count(*) FROM user_prefs`:                       0,
	} {
		if got := count(t, e.db, q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
	// A content change clears the hash of a migrated file.
	mustExec(t, e.db, `UPDATE nodes SET size = size + 1 WHERE id = 'n000010'`)
	if got := count(t, e.db, `SELECT count(*) FROM nodes WHERE id = 'n000010' AND sha256 IS NULL`); got != 1 {
		t.Error("the size change of n000010 kept its hash")
	}
	mustExec(t, e.db, `UPDATE nodes SET size = size - 1, sha256 = printf('%064x', size - 1) WHERE id = 'n000010'`)

	if _, err := p.DownTo(ctx, v02bBaseVersion); err != nil {
		t.Fatal(err)
	}
	diffMaps(t, "schema after Down", before, schemaObjects(t, e.db))
	// The test's own change and its undoing wrote two rows of the feed.
	if got := data(-2); got != wantData {
		t.Errorf("rows after Down = %s, want %s", got, wantData)
	}
	if v, err := Migrate(ctx, e.db, t.TempDir(), nil); err != nil || v != 40 {
		t.Fatalf("Migrate() again = %d, %v; want 40, nil", v, err)
	}
}

// v02bProblems runs every behaviour the second wave owns on a fresh v02Base
// and returns what went wrong. The mutation test runs it with each trigger
// and each index dropped in turn.
func v02bProblems(t *testing.T, db *sql.DB) []string {
	t.Helper()
	ctx := t.Context()
	var bad []string
	expect := func(what string, got, want any) {
		if g, w := fmt.Sprint(got), fmt.Sprint(want); g != w {
			bad = append(bad, fmt.Sprintf("%s: got %s, want %s", what, g, w))
		}
	}
	exec := func(q string) {
		if _, err := db.ExecContext(ctx, q); err != nil {
			bad = append(bad, fmt.Sprintf("%s: %v", q, err))
		}
	}
	hash := strings.Repeat("a", 64)
	hashOf := func(id string) string {
		var s sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT sha256 FROM nodes WHERE id = ?`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		if !s.Valid {
			return "NULL"
		}
		return s.String
	}
	str := func(q string) string {
		var s sql.NullString
		if err := db.QueryRowContext(ctx, q).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s.String
	}
	stamp := func(id string) { exec(`UPDATE nodes SET sha256 = '` + hash + `' WHERE id = '` + id + `'`) }
	contentRows := func() int {
		return count(t, db, `SELECT count(*) FROM node_changes WHERE node_id = 'f' AND kind = 'content'`)
	}

	// A node without a hash costs no write: the trigger adds one UPDATE to
	// the change of a hashed node and none to the change of a node without.
	// total_changes() counts the rows every trigger touches, so the same
	// change on both must differ by exactly that one.
	changes := func(id string, hashed bool) int {
		c, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		total := func() int {
			var n int
			if err := c.QueryRowContext(ctx, `SELECT total_changes()`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		var stored any
		if hashed {
			stored = hash
		}
		if _, err := c.ExecContext(ctx, `UPDATE nodes SET sha256 = ? WHERE id = ?`, stored, id); err != nil {
			t.Fatal(err)
		}
		start := total()
		if _, err := c.ExecContext(ctx, `UPDATE nodes SET size = size + 1 WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
		return total() - start
	}
	without, with := changes("f", false), changes("f", true)
	expect("extra writes of the hash trigger, hashed against not", with-without, 1)

	// Each column of the content clears the hash.
	for _, set := range []string{
		`size = size + 1`,
		`object_key = 'blob/f2'`,
		`fs_mtime_ns = 1700000000000000000`,
		`fs_ctime_ns = 1700000000000000001`,
		`object_key = NULL`,
	} {
		stamp("f")
		exec(`UPDATE nodes SET ` + set + ` WHERE id = 'f'`)
		expect("hash after SET "+set, hashOf("f"), "NULL")
	}
	// The same in a mounted space, through the scanner's columns.
	stamp("mf")
	exec(`UPDATE nodes SET fs_mtime_ns = 5, fs_ctime_ns = 6, size = 9 WHERE id = 'mf'`)
	expect("hash of a rescanned file", hashOf("mf"), "NULL")

	// A new hash written with the new content stays.
	stamp("f")
	newHash := strings.Repeat("b", 64)
	exec(`UPDATE nodes SET size = 42, object_key = 'blob/f3', sha256 = '` + newHash + `' WHERE id = 'f'`)
	expect("hash written with the content", hashOf("f"), newHash)
	// What is not the content keeps the hash: the same values written
	// again, the name, the place, the trash, the modification time the
	// client gives, the type.
	before := contentRows()
	for _, set := range []string{
		`size = 42, object_key = 'blob/f3'`,
		`name = 'plan v2.pdf'`,
		`parent_id = 'd'`,
		`deleted_at = unixepoch()`,
		`deleted_at = NULL`,
		`mtime = 1700000000`,
		`mime = 'application/pdf'`,
	} {
		exec(`UPDATE nodes SET ` + set + ` WHERE id = 'f'`)
		expect("hash after SET "+set, hashOf("f"), newHash)
	}
	// Clearing the hash is not a change of its own in the feed: one
	// content row per content change.
	exec(`UPDATE nodes SET size = 43 WHERE id = 'f'`)
	// mtime above, the type read from the content (node_changes_type,
	// schema 25: an addon that follows videos learns of it), then the size.
	expect("content rows of one change", contentRows()-before, 3)
	expect("hash after the last change", hashOf("f"), "NULL")
	// Another file is not touched.
	stamp("g")
	exec(`UPDATE nodes SET size = 7 WHERE id = 'f'`)
	expect("hash of another file", hashOf("g"), hash)

	// hash_jobs: one row per node, gone with the node. The triggers of
	// 00024 queued some of these files as their sizes changed above
	// (v02schemac_test.go checks them): the rows here are this part's own.
	exec(`DELETE FROM hash_jobs`)
	exec(`INSERT INTO hash_jobs (node_id) VALUES ('f'), ('g'), ('mf')`)
	expect("jobs", count(t, db, `SELECT count(*) FROM hash_jobs WHERE attempts = 0 AND not_before = 0 AND running = 0`), 3)
	exec(`DELETE FROM nodes WHERE id = 'g'`)
	expect("jobs after a delete", count(t, db, `SELECT count(*) FROM hash_jobs`), 2)
	exec(`DELETE FROM spaces WHERE id = 3`)
	expect("jobs after the mounted space", str(`SELECT group_concat(node_id) FROM hash_jobs`), "f")

	// user_prefs: per account, gone with it.
	exec(`INSERT INTO user_prefs (user_id, key, value) VALUES (1, 'home.layout', '{"template":"personal","blocks":[]}'), (2, 'home.layout', '{"template":"team","blocks":[]}')`)
	exec(`INSERT INTO user_prefs (user_id, key, value) VALUES (1, 'home.layout', '{}') ON CONFLICT (user_id, key) DO UPDATE SET value = excluded.value, updated_at = unixepoch()`)
	expect("prefs", count(t, db, `SELECT count(*) FROM user_prefs`), 2)
	exec(`DELETE FROM spaces WHERE owner_id = 1`) // as the account delete does, first
	exec(`DELETE FROM users WHERE id = 1`)
	expect("prefs after the account", count(t, db, `SELECT count(*) FROM user_prefs WHERE user_id = 2`), 1)
	expect("prefs of the deleted account", count(t, db, `SELECT count(*) FROM user_prefs WHERE user_id = 1`), 0)

	// thumbnails: an addon's rows found by their owner, the core's left.
	exec(`INSERT INTO thumbnails (node_id, size, object_key) VALUES ('f', 256, 't/f/256')`)
	exec(`INSERT INTO thumbnails (node_id, size, object_key, made_by) VALUES ('f', 512, 't/f/512', 'video'), ('e', 512, 't/e/512', 'video')`)
	exec(`DELETE FROM thumbnails WHERE made_by = 'video'`)
	expect("thumbnails left after the addon's", str(`SELECT group_concat(object_key) FROM thumbnails`), "t/f/256")

	// The indexes the pages and the erase read.
	expect("plan of the largest files", plan(t, db, `SELECT id FROM nodes WHERE space_id = 2 AND is_dir = 0 AND deleted_at IS NULL ORDER BY size DESC LIMIT 20`), true)
	expect("plan of an addon's thumbnails", plan(t, db, `SELECT object_key FROM thumbnails WHERE made_by = 'video'`), true)
	expect("plan of the due hash jobs", plan(t, db, `SELECT node_id FROM hash_jobs WHERE running = 0 AND not_before <= 5 LIMIT 1`), true)
	return bad
}

// plan reports whether the query plan of q uses one of the indexes of the
// second wave, and never sorts in a temporary b-tree.
func plan(t *testing.T, db *sql.DB, q string) bool {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `EXPLAIN QUERY PLAN `+q)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var steps []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		steps = append(steps, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	s := strings.Join(steps, "; ")
	uses := false
	for _, name := range v02bObjects["index"] {
		uses = uses || strings.Contains(s, "INDEX "+name)
	}
	if !uses || strings.Contains(s, "TEMP B-TREE") {
		t.Logf("plan of %s: %s", q, s)
		return false
	}
	return true
}

func TestV02bTriggersAndIndexes(t *testing.T) {
	for _, p := range v02bProblems(t, v02Base(t)) {
		t.Error(p)
	}
}

// Mutation: with the trigger or any one of the indexes dropped,
// v02bProblems finds something wrong.
func TestV02bEachObjectIsNeeded(t *testing.T) {
	for _, typ := range []string{"trigger", "index"} {
		for _, name := range v02bObjects[typ] {
			t.Run(name, func(t *testing.T) {
				db := v02Base(t)
				mustExec(t, db, `DROP `+strings.ToUpper(typ)+` `+name)
				if len(v02bProblems(t, db)) == 0 {
					t.Errorf("without %s %s, no test fails", typ, name)
				}
			})
		}
	}
}

func TestV02bConstraints(t *testing.T) {
	db := v02Base(t)
	// The rows the triggers of 00024 queued for the base's files of shared
	// sizes: the inserts below are this test's own.
	mustExec(t, db, `DELETE FROM hash_jobs`)
	for _, q := range []string{
		`INSERT INTO user_prefs (user_id, key, value) VALUES (1, 'home.layout', '{"blocks":[{"id":"space","hidden":false}]}')`,
		`INSERT INTO user_prefs (user_id, key, value) VALUES (1, 'a', 'null')`,
		`INSERT INTO user_prefs (user_id, key, value) VALUES (1, 'x2.y3', '[1, 2]')`,
		`INSERT INTO user_prefs (user_id, key, value) VALUES (1, '` + strings.Repeat("k", 64) + `', '"s"')`,
		`INSERT INTO user_prefs (user_id, key, value) VALUES (2, 'big', '"` + strings.Repeat("v", 65534) + `"')`,
		// 64 KiB is counted in bytes: 65,536 bytes of two-byte letters.
		`INSERT INTO user_prefs (user_id, key, value) VALUES (2, 'wide', '"` + strings.Repeat("é", 32767) + `"')`,
		`INSERT INTO thumbnails (node_id, size, object_key, made_by) VALUES ('f', 64, 'k1', 'ab'), ('f', 65, 'k2', 'video2'), ('f', 66, 'k3', 'a` + strings.Repeat("b", 23) + `')`,
		`INSERT INTO hash_jobs (node_id, attempts, not_before, running) VALUES ('f', 3, 99, 1)`,
	} {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Errorf("refused: %.120s: %v", q, err)
		}
	}
	for _, q := range []string{
		`INSERT INTO user_prefs (user_id, key, value) VALUES (1, 'home.layout', '{}')`, // twice
		`INSERT INTO user_prefs (user_id, key, value) VALUES (3, 'home.layout', '{}')`, // no such account
		`INSERT INTO user_prefs (user_id, key, value) VALUES (1, '', '{}')`,
		`INSERT INTO user_prefs (user_id, key, value) VALUES (1, 'Home', '{}')`,
		`INSERT INTO user_prefs (user_id, key, value) VALUES (1, '2fa', '{}')`,
		`INSERT INTO user_prefs (user_id, key, value) VALUES (1, 'home_layout', '{}')`,
		`INSERT INTO user_prefs (user_id, key, value) VALUES (1, 'home layout', '{}')`,
		`INSERT INTO user_prefs (user_id, key, value) VALUES (1, '` + strings.Repeat("k", 65) + `', '{}')`,
		`INSERT INTO user_prefs (user_id, key, value) VALUES (1, 'x', 'not json')`,
		`INSERT INTO user_prefs (user_id, key, value) VALUES (1, 'y', '')`,
		`INSERT INTO user_prefs (user_id, key, value) VALUES (1, 'z', NULL)`,
		`INSERT INTO user_prefs (user_id, key, value) VALUES (2, 'big2', '"` + strings.Repeat("v", 65535) + `"')`,
		// Just over 64 KiB in bytes, far under it in characters.
		`INSERT INTO user_prefs (user_id, key, value) VALUES (2, 'wide2', '"` + strings.Repeat("é", 32768) + `"')`,
		`INSERT INTO user_prefs (user_id, key, value) VALUES (2, 'wide4', '"` + strings.Repeat("\U0001F600", 16384) + `"')`,
		`INSERT INTO thumbnails (node_id, size, object_key, made_by) VALUES ('f', 70, 'k', '')`,
		`INSERT INTO thumbnails (node_id, size, object_key, made_by) VALUES ('f', 71, 'k', 'a')`,
		`INSERT INTO thumbnails (node_id, size, object_key, made_by) VALUES ('f', 72, 'k', 'Video')`,
		`INSERT INTO thumbnails (node_id, size, object_key, made_by) VALUES ('f', 73, 'k', 'vi-deo')`,
		`INSERT INTO thumbnails (node_id, size, object_key, made_by) VALUES ('f', 74, 'k', '2video')`,
		`INSERT INTO thumbnails (node_id, size, object_key, made_by) VALUES ('f', 75, 'k', 'a` + strings.Repeat("b", 24) + `')`,
		`INSERT INTO hash_jobs (node_id) VALUES ('f')`, // twice
		`INSERT INTO hash_jobs (node_id) VALUES ('no-such-node')`,
		`INSERT INTO hash_jobs (node_id, running) VALUES ('g', 2)`,
	} {
		if _, err := db.ExecContext(t.Context(), q); err == nil {
			t.Errorf("accepted: %.120s", q)
		}
	}
	if got := count(t, db, `SELECT count(*) FROM user_prefs WHERE updated_at BETWEEN unixepoch() - 60 AND unixepoch()`); got != 6 {
		t.Errorf("user_prefs.updated_at default: %d rows of now, want 6", got)
	}
}

// A value is JSON text: the same bytes stored as a BLOB are refused, and a
// long value is measured in bytes, not characters.
func TestV02bPrefValueIsText(t *testing.T) {
	db := v02Base(t)
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `INSERT INTO user_prefs (user_id, key, value) VALUES (1, 'blob', ?)`, []byte("{}")); err == nil {
		t.Error("a BLOB value was accepted")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO user_prefs (user_id, key, value) VALUES (1, 'blob', X'7b7d')`); err == nil {
		t.Error("a BLOB literal was accepted")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO user_prefs (user_id, key, value) VALUES (1, 'text', ?)`, "{}"); err != nil {
		t.Errorf("a text value was refused: %v", err)
	}
	var typ string
	if err := db.QueryRowContext(ctx, `SELECT typeof(value) FROM user_prefs WHERE key = 'text'`).Scan(&typ); err != nil || typ != "text" {
		t.Errorf("typeof(value) = %q, %v; want text", typ, err)
	}
}

// Down erases the thumbnails an addon made, queues their files, and keeps
// Orrby's own; Up again leaves none that passes for another's.
func TestV02bDownErasesAddonThumbnails(t *testing.T) {
	ctx := t.Context()
	e := newV02Env(t)
	p, err := newProvider(e.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 23); err != nil {
		t.Fatal(err)
	}
	v02Fill(t, e.db)
	mustExec(t, e.db,
		`INSERT INTO thumbnails (node_id, size, object_key) VALUES ('f', 256, 't/f/256')`,
		`INSERT INTO thumbnails (node_id, size, object_key, made_by) VALUES ('f', 512, 't/f/512', 'video'), ('e', 512, 't/e/512', 'video')`)
	if _, err := p.DownTo(ctx, 22); err != nil {
		t.Fatal(err)
	}
	if got := count(t, e.db, `SELECT count(*) FROM thumbnails`); got != 1 {
		t.Errorf("thumbnails after Down = %d, want 1 (Orrby's own)", got)
	}
	if got := count(t, e.db, `SELECT count(*) FROM pending_blob_deletes WHERE object_key IN ('t/f/512', 't/e/512')`); got != 2 {
		t.Errorf("files queued for erasure = %d, want 2", got)
	}
	if got := count(t, e.db, `SELECT count(*) FROM pending_blob_deletes WHERE object_key = 't/f/256'`); got != 0 {
		t.Error("Down queued the file of an Orrby thumbnail")
	}
	if _, err := p.UpTo(ctx, 23); err != nil {
		t.Fatal(err)
	}
	if got := count(t, e.db, `SELECT count(*) FROM thumbnails WHERE made_by IS NOT NULL`); got != 0 {
		t.Errorf("thumbnails owned after Down then Up = %d, want 0", got)
	}
}
