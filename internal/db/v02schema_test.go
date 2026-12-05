package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The first v0.2 schema wave (issue #112): addons, node_links, favorites,
// the name index and the change feed.

// v02Objects are the schema objects migrations 15 to 19 add, by type.
var v02Objects = map[string][]string{
	"table": {
		"addons", "favorites", "node_changes", "node_links",
		"nodes_name_fts", "nodes_name_fts_rows",
		// The shadow tables of the FTS5 table (no _docsize: columnsize = 0).
		"nodes_name_fts_config", "nodes_name_fts_content", "nodes_name_fts_data",
		"nodes_name_fts_idx",
	},
	"index": {"favorites_node", "node_changes_at", "node_links_node", "node_links_object"},
	"trigger": {
		"node_changes_content", "node_changes_create", "node_changes_delete",
		"node_changes_move", "node_changes_restore", "node_changes_trash",
		"node_links_tombstone",
		"nodes_name_fts_delete", "nodes_name_fts_insert", "nodes_name_fts_rename",
	},
}

// v02BaseVersion is the schema of Orrby 0.1.0.
const v02BaseVersion = 14

// schemaObjects returns the named objects of sqlite_master (automatic
// indexes left out) as "type name" -> sql.
func schemaObjects(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(),
		`SELECT type, name, coalesce(sql, '') FROM sqlite_master WHERE name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	got := map[string]string{}
	for rows.Next() {
		var typ, name, src string
		if err := rows.Scan(&typ, &name, &src); err != nil {
			t.Fatal(err)
		}
		got[typ+" "+name] = src
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestV02SchemaObjects(t *testing.T) {
	db := openTest(t)
	got := schemaObjects(t, db)
	for typ, names := range v02Objects {
		for _, name := range names {
			if _, ok := got[typ+" "+name]; !ok {
				t.Errorf("missing %s %s", typ, name)
			}
		}
	}
	// Every trigger on nodes is either from v0.1 or listed above: a trigger
	// added later must be added to the list (and to the mutation test).
	known := map[string]bool{"nodes_preview_insert": true, "nodes_preview_change": true}
	for _, name := range v02Objects["trigger"] {
		known[name] = true
	}
	// The second wave (issue #132, v02schemab_test.go).
	for _, name := range v02bObjects["trigger"] {
		known[name] = true
	}
	// The third wave (issue #134, v02schemac_test.go).
	for _, name := range v02cObjects["trigger"] {
		known[name] = true
	}
	// Video previews (issue #141, migration 00025): the posters of addons go
	// with a change of content. Its test, with the trigger missing or not:
	// TestAContentChangeDropsAddonPosters in internal/addonhost.
	known["thumbnails_addon_content"] = true
	// The type read from the content writes a change to the feed: its test
	// is TestTypeReadFromContentIsAChange.
	known["node_changes_type"] = true
	// Version history (issue #201, migration 00027): their tests are in
	// history_triggers_test.go and history_queries_test.go.
	for _, name := range historyTriggers {
		known[name] = true
	}
	// 3D previews (migration 00039): their test is TestPreviews3DMigration.
	known["nodes_preview_insert_3d"] = true
	known["nodes_preview_change_3d"] = true
	rows, err := db.QueryContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = 'trigger' AND tbl_name = 'nodes'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		if !known[name] {
			t.Errorf("trigger %s on nodes is not listed in v02Objects", name)
		}
	}
}

// The modernc build of SQLite must know the trigram tokenizer with
// remove_diacritics (SQLite 3.45 or later), or migration 18 fails.
func TestTrigramRemoveDiacriticsAccepted(t *testing.T) {
	db := openTest(t)
	var version string
	if err := db.QueryRowContext(t.Context(), `SELECT sqlite_version()`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	t.Logf("SQLite %s", version)
	mustExec(t, db,
		`CREATE VIRTUAL TABLE temp.tri USING fts5 (name, tokenize = 'trigram remove_diacritics 1')`,
		`INSERT INTO temp.tri (name) VALUES ('École primaire.pdf'), ('Noël à Zürich.jpg')`)
	for q, want := range map[string]int{`"ecole"`: 1, `"ÉCOLE"`: 1, `"noel a zur"`: 1, `"zurich.jpg"`: 1, `"ecoles"`: 0} {
		if n := count(t, db, `SELECT count(*) FROM temp.tri WHERE tri MATCH '`+q+`'`); n != want {
			t.Errorf("MATCH %s: %d rows, want %d", q, n, want)
		}
	}
}

// v02Env is a database at the schema of 0.1.0, migrated on demand.
type v02Env struct {
	db   *sql.DB
	path string
}

func newV02Env(t *testing.T) *v02Env {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrby.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	p, err := newProvider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(t.Context(), v02BaseVersion); err != nil {
		t.Fatal(err)
	}
	return &v02Env{db: db, path: path}
}

// v02Name is the name of the i-th generated node: accents, spaces and a
// number that makes it unique.
func v02Name(i int) string {
	return fmt.Sprintf("Été %06d rapport-é.txt", i)
}

// fill adds n files in a folder tree of space 2 (100 files per folder),
// in transactions of 10,000 rows.
func (e *v02Env) fill(t *testing.T, n int) {
	t.Helper()
	ctx := t.Context()
	mustExec(t, e.db,
		`INSERT INTO users (id, username, password_hash) VALUES (1, 'alex', 'h')`,
		`INSERT INTO spaces (id, name, type, owner_id) VALUES (1, 'Alex', 'managed', 1)`,
		`INSERT INTO spaces (id, name, type, root_path) VALUES (2, 'Disk', 'mounted', '/mnt/disk')`)
	for start := 0; start < n; start += 10000 {
		tx, err := e.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		dir, err := tx.PrepareContext(ctx, `INSERT INTO nodes (id, space_id, name, is_dir) VALUES (?, 2, ?, 1)`)
		if err != nil {
			t.Fatal(err)
		}
		file, err := tx.PrepareContext(ctx, `INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size) VALUES (?, 2, ?, ?, 0, ?)`)
		if err != nil {
			t.Fatal(err)
		}
		for i := start; i < min(start+10000, n); i++ {
			parent := fmt.Sprintf("dir%04d", i/100)
			if i%100 == 0 {
				if _, err := dir.ExecContext(ctx, parent, "Dossier "+strconv.Itoa(i/100)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := file.ExecContext(ctx, fmt.Sprintf("n%06d", i), parent, v02Name(i), i); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
}

// v02Search returns the ids of the nodes whose name holds q (folded), as
// the name index finds them.
func v02Search(t *testing.T, db *sql.DB, q string) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(),
		`SELECT node_id FROM nodes_name_fts WHERE nodes_name_fts MATCH ? ORDER BY node_id`,
		`"`+strings.ReplaceAll(q, `"`, `""`)+`"`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

// checkNameIndex checks that the name index holds exactly the nodes, each
// under its name, that FTS5 finds its own index sound, and that searching
// the folded name of every step-th file finds that file and only it.
func checkNameIndex(t *testing.T, db *sql.DB, n, step int) {
	t.Helper()
	for q, want := range map[string]int{
		`SELECT count(*) FROM nodes`:               count(t, db, `SELECT count(*) FROM nodes_name_fts`),
		`SELECT count(*) FROM nodes_name_fts_rows`: count(t, db, `SELECT count(*) FROM nodes`),
		// Each node has one index row, reached through nodes_name_fts_rows,
		// with its name and its id.
		`SELECT count(*) FROM nodes n JOIN nodes_name_fts_rows r ON r.node_id = n.id
		 JOIN nodes_name_fts f ON f.rowid = r.fts_rowid WHERE f.name = n.name AND f.node_id = n.id`: count(t, db, `SELECT count(*) FROM nodes`),
	} {
		if got := count(t, db, q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO nodes_name_fts (nodes_name_fts) VALUES ('integrity-check')`); err != nil {
		t.Errorf("FTS5 integrity-check: %v", err)
	}
	for i := 0; i < n; i += step {
		// Folded and in lower case: "ete 000042 rapport-e".
		q := fmt.Sprintf("ete %06d rapport-e", i)
		if got := v02Search(t, db, q); len(got) != 1 || got[0] != fmt.Sprintf("n%06d", i) {
			t.Fatalf("search %q = %v, want [n%06d]", q, got, i)
		}
	}
}

// v02Nodes is how many nodes the migration tests use: ORRBY_V02_NODES
// (100000 for the measures of the issue), 600 by default: each search
// reads the lists of the trigrams every name shares ("ete", "rap"), so
// searching every name costs n², and much more under -race.
func v02Nodes(t *testing.T) int {
	t.Helper()
	if s := os.Getenv("ORRBY_V02_NODES"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 100 {
			t.Fatalf("ORRBY_V02_NODES=%q: want a number of at least 100", s)
		}
		return n
	}
	return 600
}

// A 0.1.0 database with its nodes migrates up, the name index finds each
// name, and Down brings back exactly the 0.1.0 schema.
func TestV02MigrationFrom010(t *testing.T) {
	ctx := t.Context()
	n := v02Nodes(t)
	e := newV02Env(t)
	e.fill(t, n)
	before := schemaObjects(t, e.db)

	start := time.Now()
	v, err := Migrate(ctx, e.db, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("migration of %d nodes from %d to %d: %v (copy before migrating included)", n, v02BaseVersion, v, time.Since(start))
	step := 1
	if n > 10000 {
		step = 97
	}
	checkNameIndex(t, e.db, n, step)

	p, err := newProvider(e.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, v02BaseVersion); err != nil {
		t.Fatal(err)
	}
	after := schemaObjects(t, e.db)
	diffMaps(t, "schema after Down", before, after)
	if got := count(t, e.db, `SELECT count(*) FROM nodes`); got != n+(n+99)/100 {
		t.Errorf("nodes after Down: %d, want %d", got, n+(n+99)/100)
	}
}

// The name index survives VACUUM INTO and a restore from that copy, even
// when the hidden rowids of nodes change: it never relies on them.
func TestV02NameIndexSurvivesVacuumInto(t *testing.T) {
	ctx := t.Context()
	e := newV02Env(t)
	e.fill(t, 600)
	if _, err := Migrate(ctx, e.db, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	// Holes in the hidden rowids of nodes, which a VACUUM may close.
	mustExec(t, e.db, `DELETE FROM nodes WHERE id IN (SELECT id FROM nodes WHERE is_dir = 0 AND CAST(substr(id, 2) AS INTEGER) % 3 = 0)`)

	copyPath := filepath.Join(t.TempDir(), "copy.db")
	if _, err := e.db.ExecContext(ctx, `VACUUM INTO ?`, copyPath); err != nil {
		t.Fatal(err)
	}
	// Restore: the copy takes the place of the database.
	if err := e.db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{e.path, e.path + "-wal", e.path + "-shm"} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if err := os.Rename(copyPath, e.path); err != nil {
		t.Fatal(err)
	}
	db, err := Open(e.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	// SQLite 3.54 keeps the hidden rowids in VACUUM INTO, but promises
	// nothing: renumber them all (reversed order), as a VACUUM may.
	mustExec(t, db, `UPDATE nodes SET rowid = 1000000 - rowid`)
	if got := count(t, db, `SELECT count(*) FROM nodes n JOIN nodes_name_fts f ON f.rowid = n.rowid AND f.node_id = n.id`); got > 1 {
		t.Fatalf("%d index rows still share the hidden rowid of their node: the renumbering proves nothing", got)
	}

	live := 0
	for i := range 600 {
		got := v02Search(t, db, fmt.Sprintf("ete %06d rapport-e", i))
		want := []string{fmt.Sprintf("n%06d", i)}
		if i%3 == 0 {
			want = nil
		} else {
			live++
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("search for file %d in the restored copy = %v, want %v", i, got, want)
		}
	}
	checkNameIndex(t, db, 0, 1)
	// The triggers still reach the right index rows.
	mustExec(t, db, `UPDATE nodes SET name = 'Renommé après copie.txt' WHERE id = 'n000001'`)
	if got := v02Search(t, db, "renomme apres"); strings.Join(got, ",") != "n000001" {
		t.Errorf("search after a rename in the restored copy = %v", got)
	}
	if got := v02Search(t, db, "ete 000001 rapport"); len(got) != 0 {
		t.Errorf("the old name is still found: %v", got)
	}
	if live == 0 {
		t.Fatal("no live file left")
	}
}

// v02Base is a migrated database with the rows of v02Fill.
func v02Base(t *testing.T) *sql.DB {
	t.Helper()
	db := openTest(t)
	v02Fill(t, db)
	return db
}

// linkState returns, for each link, "object:node_id|gone" (gone when
// node_gone_at is set), sorted.
func linkState(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT object_id, coalesce(node_id, '-'), node_gone_at IS NOT NULL FROM node_links ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var obj, node string
		var gone bool
		if err := rows.Scan(&obj, &node, &gone); err != nil {
			t.Fatal(err)
		}
		s := obj + ":" + node
		if gone {
			s += "|gone"
		}
		got = append(got, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

// v02Problems runs every behaviour the v0.2 triggers own on a fresh base
// and returns what went wrong. The mutation test runs it with each trigger
// dropped in turn.
func v02Problems(t *testing.T, db *sql.DB) []string {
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
	changes := func() []string {
		got := []string{}
		rows, err := db.QueryContext(ctx, `SELECT node_id || ':' || kind FROM node_changes ORDER BY seq`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			got = append(got, s)
		}
		mustExec(t, db, `DELETE FROM node_changes`)
		// The order of the triggers of one statement, and of a cascade, is
		// SQLite's: only the set counts.
		sort.Strings(got)
		return got
	}

	// Creating the base wrote one 'create' per node, then forget them.
	expect("changes of the base", len(changes()), 9)

	// Name index: insert, rename, trash (kept), delete.
	expect("search plan", v02Search(t, db, "plan.pdf"), []string{"f"})
	exec(`UPDATE nodes SET name = 'Planning été.pdf' WHERE id = 'f'`)
	expect("search after rename", v02Search(t, db, "planning ete"), []string{"f"})
	expect("old name after rename", v02Search(t, db, "plan.pdf"), []string(nil))
	expect("changes of a rename", changes(), []string{"f:move"})
	exec(`UPDATE nodes SET parent_id = 'd' WHERE id = 'f'`)
	expect("changes of a move", changes(), []string{"f:move"})

	// Content changes, and updates that are not one.
	exec(`UPDATE nodes SET size = 2 WHERE id = 'g'`)
	exec(`UPDATE nodes SET object_key = 'objects/g2' WHERE id = 'g'`)
	exec(`UPDATE nodes SET mtime = 5, fs_mtime_ns = 5000000000 WHERE id = 'mf'`)
	exec(`UPDATE nodes SET fs_mtime_ns = 5000000001 WHERE id = 'mf'`)
	expect("changes of content", changes(), []string{"g:content", "g:content", "mf:content", "mf:content"})
	exec(`UPDATE nodes SET mtime = 9, fs_mtime_ns = 9, fs_ctime_ns = 9 WHERE id = 'm'`) // a folder's own dates
	exec(`UPDATE nodes SET sha256 = '` + strings.Repeat("a", 64) + `', fs_ctime_ns = 7, thumb_state = 'ready' WHERE id = 'g'`)
	exec(`UPDATE nodes SET name = name, parent_id = parent_id, size = size, deleted_at = deleted_at`)
	expect("changes of updates that change nothing watched", changes(), []string{})
	// An update that writes the same name costs no write to the name index:
	// total_changes() counts the rows its triggers write too (one row, the
	// node's own, when the WHEN of nodes_name_fts_rename holds back).
	if conn, err := db.Conn(ctx); err != nil {
		t.Fatal(err)
	} else {
		total := func() int {
			var n int
			if err := conn.QueryRowContext(ctx, `SELECT total_changes()`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		before := total()
		if _, err := conn.ExecContext(ctx, `UPDATE nodes SET name = name WHERE id = 'pf'`); err != nil {
			t.Fatal(err)
		}
		expect("rows written by an update that keeps the name", total()-before, 1)
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}

	// Trash and restore: links, favorites and the index stay as they were.
	exec(`INSERT INTO favorites (user_id, node_id) VALUES (1, 'pf'), (2, 'f'), (2, 'g')`)
	linksBefore := linkState(t, db)
	exec(`UPDATE nodes SET deleted_at = 100, trash_batch = 'b' WHERE id IN ('d', 'e', 'f')`)
	expect("changes of a trashing", changes(), []string{"d:trash", "e:trash", "f:trash"})
	expect("links after trashing", linkState(t, db), linksBefore)
	expect("search a trashed file", v02Search(t, db, "planning ete"), []string{"f"})
	// Marked again while already in the trash (a later date): no new 'trash'.
	exec(`UPDATE nodes SET deleted_at = 105, trash_batch = 'b2' WHERE id IN ('d', 'e', 'f')`)
	expect("changes of a node trashed again", changes(), []string{})
	exec(`UPDATE nodes SET deleted_at = NULL, trash_batch = NULL WHERE id IN ('d', 'e', 'f')`)
	expect("changes of a restore", changes(), []string{"d:restore", "e:restore", "f:restore"})
	exec(`UPDATE nodes SET deleted_at = 101 WHERE id = 'g'`)
	exec(`UPDATE nodes SET deleted_at = NULL, name = 'seul (2).txt' WHERE id = 'g'`)
	expect("changes of a restore under a new name", changes(), []string{"g:move", "g:restore", "g:trash"})
	expect("links after restoring", linkState(t, db), linksBefore)
	expect("favorites after trash and restore", count(t, db, `SELECT count(*) FROM favorites`), 3)

	// Deleted for good: a lone file, then a folder with its tree.
	exec(`DELETE FROM nodes WHERE id = 'g'`)
	expect("changes of a delete", changes(), []string{"g:delete"})
	exec(`DELETE FROM nodes WHERE id = 'd'`)
	expect("changes of a folder delete", len(changes()), 3)
	expect("links after deletes", linkState(t, db), []string{
		"n1:pf", "n1:p1", "n2:-|gone", "n2:-|gone", "n3:-|gone", "n4:mf",
	})
	expect("favorites after deletes", count(t, db, `SELECT count(*) FROM favorites`), 1)
	expect("search a deleted file", v02Search(t, db, "planning"), []string(nil))

	// A mounted space removed, then an account deleted (its personal space
	// first: the owner of a space cannot be deleted before it).
	exec(`DELETE FROM spaces WHERE id = 3`)
	expect("changes of a space removed", changes(), []string{"m:delete", "mf:delete"})
	// A favorite of the account on a node of a space that stays: the account
	// cannot be deleted without ON DELETE CASCADE on favorites.user_id (the
	// personal space went first, with its own favorites).
	exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('h', 2, NULL, 'reste.txt', 0)`)
	exec(`INSERT INTO favorites (user_id, node_id) VALUES (1, 'h'), (2, 'h')`)
	changes()
	exec(`DELETE FROM spaces WHERE owner_id = 1`)
	expect("favorites on a shared node before the account goes", count(t, db, `SELECT count(*) FROM favorites WHERE node_id = 'h'`), 2)
	exec(`DELETE FROM users WHERE id = 1`)
	expect("favorites on a shared node after the account", count(t, db, `SELECT count(*) FROM favorites WHERE node_id = 'h' AND user_id = 1`), 0)
	expect("favorites of the others stay", count(t, db, `SELECT count(*) FROM favorites WHERE node_id = 'h' AND user_id = 2`), 1)
	expect("links after the account", linkState(t, db), []string{
		"n1:-|gone", "n1:-|gone", "n2:-|gone", "n2:-|gone", "n3:-|gone", "n4:-|gone",
	})
	expect("links whose author is gone", count(t, db, `SELECT count(*) FROM node_links WHERE created_by IS NULL`), 4)
	expect("favorites after the account (the other user's stays)", count(t, db, `SELECT count(*) FROM favorites`), 1)
	expect("changes of the account", len(changes()), 3)
	exec(`DELETE FROM nodes WHERE id = 'h'`)
	expect("favorites once the shared node is gone", count(t, db, `SELECT count(*) FROM favorites`), 0)
	expect("name index rows left", count(t, db, `SELECT count(*) FROM nodes_name_fts`), 0)
	expect("name index map rows left", count(t, db, `SELECT count(*) FROM nodes_name_fts_rows`), 0)
	expect("gone dates", count(t, db, `SELECT count(*) FROM node_links WHERE node_gone_at BETWEEN unixepoch() - 60 AND unixepoch()`), 6)
	return bad
}

// A rowid of the name index freed by a delete and given again keeps each
// node on its own index row, through inserts, renames and deletes, also
// of several nodes in one statement.
func TestV02NameIndexReusedRowids(t *testing.T) {
	db := v02Base(t)
	mustExec(t, db,
		`DELETE FROM nodes WHERE id = 'mf'`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('h1', 3, 'm', 'hiver.jpg', 0), ('h2', 3, 'm', 'hivernal.png', 0)`,
		`UPDATE nodes SET name = 'printemps ' || id WHERE id IN ('h1', 'g')`,
		`DELETE FROM nodes WHERE id = 'h2'`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('h3', 3, 'm', 'automne.jpg', 0)`)
	checkNameIndex(t, db, 0, 1)
	for q, want := range map[string]string{"hiver": "", "printemps": "g,h1", "automne": "h3", "plan.pdf": "f"} {
		if got := strings.Join(v02Search(t, db, q), ","); got != want {
			t.Errorf("search %q = %q, want %q", q, got, want)
		}
	}
}

func TestV02Triggers(t *testing.T) {
	for _, p := range v02Problems(t, v02Base(t)) {
		t.Error(p)
	}
}

// Mutation: with any one of the v0.2 triggers dropped, v02Problems finds
// something wrong.
func TestV02EachTriggerIsNeeded(t *testing.T) {
	for _, name := range v02Objects["trigger"] {
		t.Run(name, func(t *testing.T) {
			db := v02Base(t)
			// The base is already written: the creates count must still hold,
			// so the insert triggers are dropped before the base when they
			// are the mutant (the base is then made again).
			if strings.HasSuffix(name, "_insert") || strings.HasSuffix(name, "_create") {
				db = openTest(t)
				mustExec(t, db, `DROP TRIGGER `+name)
				v02Fill(t, db)
			} else {
				mustExec(t, db, `DROP TRIGGER `+name)
			}
			problems := v02Problems(t, db)
			if len(problems) == 0 {
				t.Errorf("without trigger %s, no test fails", name)
			}
		})
	}
}

// v02Fill writes the rows of v02Base on a migrated database: users 1 and
// 2 (1 owns the personal space 1), a shared space 2 with a tree, a mounted
// space 3, and the addon "notes" with links to nodes of each space.
func v02Fill(t *testing.T, db *sql.DB) {
	t.Helper()
	mustExec(t, db,
		`INSERT INTO users (id, username, password_hash) VALUES (1, 'alex', 'h'), (2, 'sam', 'h')`,
		`INSERT INTO spaces (id, name, type, owner_id) VALUES (1, 'Alex', 'managed', 1)`,
		`INSERT INTO spaces (id, name, type) VALUES (2, 'Shared', 'managed')`,
		`INSERT INTO spaces (id, name, type, root_path) VALUES (3, 'Disk', 'mounted', '/mnt/disk')`,
		`INSERT INTO mounts (space_id) VALUES (3)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES
			('p1', 1, NULL, 'Perso', 1), ('p2', 1, 'p1', 'Sous', 1), ('d', 2, NULL, 'Docs', 1),
			('e', 2, 'd', 'Projets', 1), ('m', 3, NULL, 'Photos', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size) VALUES
			('pf', 1, 'p2', 'bilan.ods', 0, 1), ('f', 2, 'e', 'plan.pdf', 0, 1),
			('g', 2, NULL, 'seul.txt', 0, 1), ('mf', 3, 'm', 'plage.jpg', 0, 1)`,
		`INSERT INTO addons (id) VALUES ('notes')`,
		`INSERT INTO node_links (addon_id, object_id, node_id, space_id, created_by) VALUES
			('notes', 'n1', 'pf', 1, 1), ('notes', 'n1', 'p1', 1, 1), ('notes', 'n2', 'f', 2, 2),
			('notes', 'n2', 'd', 2, 2), ('notes', 'n3', 'g', 2, NULL), ('notes', 'n4', 'mf', 3, 1)`,
	)
}

func TestAddonsConstraints(t *testing.T) {
	db := openTest(t)
	for _, id := range []string{"ab", "notes", "calendar2", "a" + strings.Repeat("b", 23)} {
		if _, err := db.ExecContext(t.Context(), `INSERT INTO addons (id) VALUES (?)`, id); err != nil {
			t.Errorf("addon id %q refused: %v", id, err)
		}
	}
	for _, id := range []string{"", "a", "2fa", "Notes", "no-tes", "no_tes", "notés", "a" + strings.Repeat("b", 24), " notes", "notes\n"} {
		if _, err := db.ExecContext(t.Context(), `INSERT INTO addons (id) VALUES (?)`, id); err == nil {
			t.Errorf("addon id %q accepted", id)
		}
	}
	for _, s := range []string{"[]", "1", "not json", `"x"`} {
		if _, err := db.ExecContext(t.Context(), `INSERT INTO addons (id, settings) VALUES ('sx', ?)`, s); err == nil {
			t.Errorf("settings %q accepted", s)
		}
	}
	for _, q := range []string{
		`INSERT INTO addons (id, state) VALUES ('st', 'installed')`,
		`INSERT INTO node_links (addon_id, object_id, node_id, space_id) VALUES ('ghost', 'o', NULL, 1)`,
		`INSERT INTO node_links (addon_id, object_id, node_id, space_id) VALUES ('notes', 'o', 'no-such-node', 1)`,
		`INSERT INTO node_links (addon_id, object_id, node_id, space_id) VALUES ('notes', 'o', NULL, 1)`,
		`INSERT INTO node_changes (node_id, space_id, kind) VALUES ('x', 1, 'rename')`,
	} {
		if _, err := db.ExecContext(t.Context(), q); err == nil {
			t.Errorf("accepted: %s", q)
		}
	}
	var settings, state string
	if err := db.QueryRowContext(t.Context(), `SELECT settings, state FROM addons WHERE id = 'notes'`).Scan(&settings, &state); err != nil || settings != "{}" || state != "added" {
		t.Errorf("defaults = %q, %q, %v", settings, state, err)
	}
}

// Deleting a space of many nodes with the triggers: the time is printed
// (ORRBY_V02_NODES=100000 for the measure of the issue).
func TestV02DeleteLargeSpace(t *testing.T) {
	n := v02Nodes(t)
	e := newV02Env(t)
	e.fill(t, n)
	if _, err := Migrate(t.Context(), e.db, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	mustExec(t, e.db, `INSERT INTO addons (id) VALUES ('notes')`,
		`INSERT INTO node_links (addon_id, object_id, node_id, space_id) SELECT 'notes', 'o' || id, id, 2 FROM nodes WHERE CAST(substr(id, 2) AS INTEGER) % 10 = 0 AND is_dir = 0`)
	links := count(t, e.db, `SELECT count(*) FROM node_links`)
	start := time.Now()
	mustExec(t, e.db, `DELETE FROM spaces WHERE id = 2`)
	t.Logf("deleting a space of %d nodes with %d links: %v", n+(n+99)/100, links, time.Since(start))
	for q, want := range map[string]int{
		`SELECT count(*) FROM node_links WHERE node_id IS NULL AND node_gone_at IS NOT NULL`: links,
		`SELECT count(*) FROM node_changes WHERE kind = 'delete'`:                            n + (n+99)/100,
		`SELECT count(*) FROM nodes_name_fts`:                                                0,
	} {
		if got := count(t, e.db, q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
}
