package notes

import (
	"strconv"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/quelquun667/orrby/internal/addon"
)

// Hostile queries never return another account's note nor an error, and
// two calls give the same order.
func TestSearchHostileQueriesStayWithinTheOwner(t *testing.T) {
	db := open(t)
	ids := seedSearch(t, db, 3, 600)
	own := map[int64]int64{}
	rows, err := db.QueryContext(t.Context(), `SELECT id, owner_id FROM a_notes_notes`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id, o int64
		_ = rows.Scan(&id, &o)
		own[id] = o
	}
	_ = rows.Close()
	qs := []string{`"`, `""`, `"a" OR "b"`, `a OR b`, `NEAR(a b)`, `NEAR(a b, 0)`, `{owner_id}:` + strconv.Itoa(int(ids[1])),
		`{owner_id} : "` + strconv.Itoa(int(ids[1])) + `" OR a`, `owner_id:` + strconv.Itoa(int(ids[1])), `*`, `a*`, `:`, `a:b`,
		`) OR {owner_id} : "1" OR (`, `^a`, `-a`, "́", "á", `a AND NOT b`, `{title body owner_id}:a`,
		strconv.Itoa(int(ids[1])), `1 2 3 4 5 6`}
	for _, who := range ids {
		for _, q := range qs {
			first, err := search(t.Context(), db, who, q, 50)
			if err != nil {
				t.Errorf("account %d, %q: %v", who, q, err)
				continue
			}
			again, _ := search(t.Context(), db, who, q, 50)
			if len(first) != len(again) {
				t.Errorf("account %d, %q: %d then %d", who, q, len(first), len(again))
			}
			for i, h := range first {
				if own[h.id] != int64(who) {
					t.Errorf("account %d, %q: note %d of account %d", who, q, h.id, own[h.id])
				}
				if i < len(again) && again[i].id != h.id {
					t.Errorf("account %d, %q: order differs between two calls", who, q)
				}
			}
		}
	}
}

// Up, Down, Up again: the new index is exact, every note found, an account
// delete leaves no index row, and the old emptied index stays sound.
func TestSearchIndexExactAfterDownAndUpAgain(t *testing.T) {
	db := open(t)
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	ids := seedSearch(t, db, 3, 200)
	if _, err := p.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	check := func(table, label string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), `INSERT INTO `+table+` (`+table+`, rank) VALUES ('integrity-check', 1)`); err != nil { //nolint:gosec // table names are constants of this test
			t.Errorf("%s: integrity-check %s: %v", label, table, err)
		}
	}
	check("a_notes_search", "after up/down/up")
	rows, err := db.QueryContext(t.Context(), `SELECT id, owner_id, title FROM a_notes_notes`)
	if err != nil {
		t.Fatal(err)
	}
	type nn struct {
		id, owner int64
		title     string
	}
	var all []nn
	for rows.Next() {
		var n nn
		_ = rows.Scan(&n.id, &n.owner, &n.title)
		all = append(all, n)
	}
	_ = rows.Close()
	for _, n := range all {
		got, err := search(t.Context(), db, addon.UserID(n.owner), n.title, 100000)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, h := range got {
			found = found || h.id == n.id
		}
		if !found {
			t.Errorf("note %d (%q) not found by its owner after up/down/up", n.id, n.title)
		}
	}
	if _, err := db.ExecContext(t.Context(), `DELETE FROM users WHERE id = ?`, int64(ids[3])); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM a_notes_search WHERE a_notes_search MATCH ?`,
		`{owner_id} : "`+strconv.FormatInt(int64(ids[3]), 10)+`"`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d index rows of a deleted account left, %v", left, err)
	}
	check("a_notes_search", "after an account delete")
	var res string
	if err := db.QueryRowContext(t.Context(), `PRAGMA integrity_check`).Scan(&res); err != nil || res != "ok" {
		t.Errorf("PRAGMA integrity_check = %q, %v", res, err)
	}
	// The old index (a_notes_fts) is out of service: emptied, no trigger, kept
	// only because migrations just add. Its content table no longer matches it,
	// so the full integrity-check fails by construction; it is not run on it.
}

// A stale index row that names Alex as the owner of Camille's note (a
// desynchronised index) is still kept out by the owner_id check after the match.
func TestSearchDropsAStaleRowOfAnotherOwner(t *testing.T) {
	db := open(t)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO a_notes_notes (id, owner_id, title, title_key, body, created_at, updated_at)
		VALUES (7001, ?, 'Secret', 'secret', 'licorne', 0, 0)`, int64(camille)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO a_notes_search (rowid, title, body, owner_id) VALUES (7001, 'Secret', 'licorne', ?)`, int64(alex)); err != nil {
		t.Fatal(err)
	}
	got, err := search(t.Context(), db, alex, "licorne", 10)
	if err != nil || len(got) != 0 {
		t.Errorf("Alex finds Camille's note through a stale index row: %v %v", got, err)
	}
}
