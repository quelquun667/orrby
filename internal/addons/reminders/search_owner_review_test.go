package reminders

import (
	"database/sql"
	"slices"
	"strconv"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/quelquun667/orrby/internal/addon"
)

func rvProvider(t *testing.T, db *sql.DB) *goose.Provider {
	t.Helper()
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func rvCount(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func rvIntegrity(t *testing.T, db *sql.DB, table, label string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO `+table+` (`+table+`, rank) VALUES ('integrity-check', 1)`); err != nil { //nolint:gosec // table names are constants of this test
		t.Errorf("%s: integrity-check %s: %v", label, table, err)
	}
}

// Every reminder is found by its owner after Up, Down, Up again, and the
// index stays exact (integrity-check against the content table).
func TestSearchIndexExactAfterDownAndUpAgain(t *testing.T) {
	db := open(t)
	p := rvProvider(t, db)
	if _, err := p.DownTo(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	ids := seedSearch(t, db, 3, 200)
	for _, step := range []string{"up", "down", "up"} {
		var err error
		if step == "up" {
			_, err = p.Up(t.Context())
		} else {
			_, err = p.DownTo(t.Context(), 1)
		}
		if err != nil {
			t.Fatal(step, err)
		}
	}
	rvIntegrity(t, db, "a_reminders_search", "after up/down/up")
	// Every reminder found by its owner with a word of its title.
	rows, err := db.QueryContext(t.Context(), `SELECT id, owner_id, title FROM a_reminders_reminders`)
	if err != nil {
		t.Fatal(err)
	}
	type rr struct {
		id, owner int64
		title     string
	}
	var all []rr
	for rows.Next() {
		var r rr
		if err := rows.Scan(&r.id, &r.owner, &r.title); err != nil {
			t.Fatal(err)
		}
		all = append(all, r)
	}
	_ = rows.Close()
	for _, r := range all {
		got, err := search(t.Context(), db, addon.UserID(r.owner), r.title, 100000)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(idsOf(got), r.id) {
			t.Errorf("reminder %d (%q) not found by its owner after up/down/up", r.id, r.title)
		}
	}
	// Writes after the second Up are indexed.
	if _, err := db.ExecContext(t.Context(), `INSERT INTO a_reminders_reminders (id, owner_id, title, title_key, note, created_at, updated_at, list_id)
		VALUES (9100, ?, 'Zanzibar', 'zanzibar', '', 0, 0, ?)`, int64(alex), legacyID(t, db, alex)); err != nil {
		t.Fatal(err)
	}
	if got, _ := search(t.Context(), db, alex, "zanz", 10); len(got) != 1 {
		t.Errorf("insert after up/down/up not indexed: %v", got)
	}
	// Deleting an account removes its index rows (cascade fires the trigger).
	if _, err := db.ExecContext(t.Context(), `DELETE FROM users WHERE id = ?`, int64(ids[3])); err != nil {
		t.Fatal(err)
	}
	if n := rvCount(t, db, `SELECT count(*) FROM a_reminders_search WHERE a_reminders_search MATCH ?`,
		`{owner_id} : "`+strconv.FormatInt(int64(ids[3]), 10)+`"`); n != 0 {
		t.Errorf("%d index rows of a deleted account left", n)
	}
	rvIntegrity(t, db, "a_reminders_search", "after an account delete")
	// PRAGMA integrity_check sees the old, emptied index.
	var res string
	if err := db.QueryRowContext(t.Context(), `PRAGMA integrity_check`).Scan(&res); err != nil || res != "ok" {
		t.Errorf("PRAGMA integrity_check = %q, %v", res, err)
	}
	// The old index (a_reminders_fts) is out of service: emptied, no trigger,
	// kept only because migrations just add. Its content table no longer matches
	// it, so the full integrity-check fails by construction; it is not run on it.
}

// Hostile queries never return another account's reminder nor an error,
// done ones come last, and two calls give the same order.
func TestSearchHostileQueriesStayWithinTheOwner(t *testing.T) {
	e := newEnv(t)
	ids := seedSearch(t, e.db, 3, 600)
	own := map[int64]int64{}
	rows, err := e.db.QueryContext(t.Context(), `SELECT id, owner_id FROM a_reminders_reminders`)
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
		`) OR {owner_id} : "1" OR (`, `^a`, `-a`, `+a`, "́", "á", `a AND NOT b`, `"a" "b"`, `{title note owner_id}:a`,
		strconv.Itoa(int(ids[1])), `1 2 3 4 5 6`}
	for _, who := range ids {
		for _, q := range qs {
			first, err := search(t.Context(), e.db, who, q, 50)
			if err != nil {
				t.Errorf("account %d, %q: %v", who, q, err)
				continue
			}
			seenDone := false
			for _, h := range first {
				if own[h.r.id] != int64(who) {
					t.Errorf("account %d, %q: reminder %d of account %d", who, q, h.r.id, own[h.r.id])
				}
				if h.r.doneAt.Valid {
					seenDone = true
				} else if seenDone {
					t.Errorf("account %d, %q: an open reminder after a done one", who, q)
				}
			}
			again, _ := search(t.Context(), e.db, who, q, 50)
			if !slices.Equal(idsOf(first), idsOf(again)) {
				t.Errorf("account %d, %q: order differs between two calls", who, q)
			}
		}
	}
}

// Same as in Notes: the owner_id check after the match keeps a stale index
// row out.
func TestSearchDropsAStaleRowOfAnotherOwner(t *testing.T) {
	db := open(t)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO a_reminders_reminders (id, owner_id, title, title_key, note, created_at, updated_at, list_id)
		VALUES (7001, ?, 'Secret', 'secret', 'licorne', 0, 0, ?)`, int64(camille), legacyID(t, db, camille)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO a_reminders_search (rowid, title, note, owner_id) VALUES (7001, 'Secret', 'licorne', ?)`, int64(alex)); err != nil {
		t.Fatal(err)
	}
	got, err := search(t.Context(), db, alex, "licorne", 10)
	if err != nil || len(got) != 0 {
		t.Errorf("Alex finds Camille's reminder through a stale index row: %v %v", got, err)
	}
}
