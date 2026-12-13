package reminders

import (
	"database/sql"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/quelquun667/orrby/internal/addon"
)

var searchWords = func() []string {
	syl := []string{"a", "ba", "ca", "de", "fi", "go", "al", "an", "ar", "as", "mu", "ne"}
	rng := rand.New(rand.NewPCG(7, 1)) //nolint:gosec // G404: a fixed seed, for the same vocabulary each run
	out := make([]string, 300)
	for i := range out {
		var b strings.Builder
		for range 1 + rng.IntN(3) {
			b.WriteString(syl[rng.IntN(len(syl))])
		}
		out[i] = b.String()
	}
	return out
}()

// seedSearch adds accounts and n reminders spread over all the accounts
// (a fifth of them done), with generated titles and notes. It returns the
// account ids.
func seedSearch(t *testing.T, db *sql.DB, accounts, n int) []addon.UserID {
	t.Helper()
	ids := []addon.UserID{alex, camille, leo}
	for i := range accounts {
		res, err := db.ExecContext(t.Context(), `INSERT INTO users (username) VALUES (?)`, "u"+strconv.Itoa(i))
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		ids = append(ids, addon.UserID(id))
	}
	// From 1.9.0 a reminder belongs to a list: the legacy one of its owner,
	// when the base is past the migration 00005.
	lists := map[addon.UserID][]any{}
	insert := `INSERT INTO a_reminders_reminders (id, owner_id, title, title_key, note, done_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 0, 0)`
	var withLists bool
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) > 0 FROM sqlite_master WHERE name = 'a_reminders_lists'`).Scan(&withLists); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if withLists {
			lists[id] = []any{legacyID(t, db, id)}
			insert = `INSERT INTO a_reminders_reminders (id, owner_id, title, title_key, note, done_at, created_at, updated_at,
				list_id) VALUES (?, ?, ?, ?, ?, ?, 0, 0, ?)`
		}
	}
	rng := rand.New(rand.NewPCG(11, 1)) //nolint:gosec // G404: a fixed seed, for the same notes each run
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		var b strings.Builder
		for range 3 + rng.IntN(30) {
			b.WriteString(searchWords[rng.IntN(len(searchWords))] + " ")
		}
		title := searchWords[rng.IntN(len(searchWords))] + " " + searchWords[rng.IntN(len(searchWords))]
		var done any
		if i%5 == 0 {
			done = int64(1)
		}
		if _, err := tx.ExecContext(t.Context(), insert, append([]any{5000 + i, int64(ids[i%len(ids)]), title,
			strings.ToLower(title), b.String(), done}, lists[ids[i%len(ids)]]...)...); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return ids
}

type oldAnswer struct {
	ids   []int64
	score map[int64]float64
	done  map[int64]bool
}

// oldRanking is what the index before this change answered for who, in its
// order. refTable is an index defined as a_reminders_fts is.
func oldRanking(t *testing.T, db *sql.DB, refTable string, who addon.UserID, q string) oldAnswer {
	t.Helper()
	query := strings.ReplaceAll(`SELECT r.id, bm25(REF, 10.0, 1.0), r.done_at IS NOT NULL FROM REF
		JOIN a_reminders_reminders r ON r.id = REF.rowid WHERE REF MATCH ? AND r.owner_id = ?
		ORDER BY r.done_at IS NOT NULL, bm25(REF, 10.0, 1.0), r.id`, "REF", refTable)
	rows, err := db.QueryContext(t.Context(), query, matchQuery(q), int64(who))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	a := oldAnswer{score: map[int64]float64{}, done: map[int64]bool{}}
	for rows.Next() {
		var id int64
		var sc float64
		var done bool
		if err := rows.Scan(&id, &sc, &done); err != nil {
			t.Fatal(err)
		}
		a.ids = append(a.ids, id)
		a.score[id], a.done[id] = sc, done
	}
	return a
}

// tieTolerance is how far apart, relatively, two old scores may be for the
// new index to order them the other way round: the owner is one more word
// in each reminder, which moves the length of every reminder by one in the
// normalization of bm25, so reminders that were nearly tied may swap.
// Nothing else moves: the done ones still come last.
const tieTolerance = 0.03

func sameRanking(t *testing.T, label string, have []int64, old oldAnswer) {
	t.Helper()
	sorted := func(a []int64) []int64 { b := slices.Clone(a); slices.Sort(b); return b }
	if !slices.Equal(sorted(have), sorted(old.ids)) {
		t.Errorf("%s: found %d reminders, the old index %d (or other ones)", label, len(have), len(old.ids))
		return
	}
	for i := 1; i < len(have); i++ {
		p, c := have[i-1], have[i]
		if old.done[p] && !old.done[c] {
			t.Errorf("%s: a done reminder comes before a reminder to do", label)
			return
		}
		if old.done[p] == old.done[c] && old.score[c] < old.score[p]-tieTolerance*(-old.score[p]) {
			t.Errorf("%s: reminder %d (old score %.3e) comes after %d (%.3e), more than a near tie", label, c, old.score[c], p, old.score[p])
			return
		}
	}
}

func idsOf(hits []hit) []int64 {
	var out []int64
	for _, h := range hits {
		out = append(out, h.r.id)
	}
	return out
}

// The search of an account returns the same reminders in the same order as
// the ranking over every account followed by the filter on the owner,
// which is what it replaces.
func TestSearchSameAsRankingEveryAccount(t *testing.T) {
	e := newEnv(t)
	ids := seedSearch(t, e.db, 6, 900)
	for _, q := range []string{
		`CREATE VIRTUAL TABLE ref_fts USING fts5(title, note, content = 'a_reminders_reminders', content_rowid = 'id', tokenize = 'unicode61 remove_diacritics 2')`,
		`INSERT INTO ref_fts (rowid, title, note) SELECT id, title, note FROM a_reminders_reminders`,
	} {
		if _, err := e.db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	checked := 0
	for _, who := range ids {
		for _, q := range []string{"a", "ab", "al", "ar an", "banea", "a b", "go", "deca", "mu ne a", "zz"} {
			old := oldRanking(t, e.db, "ref_fts", who, q)
			all, err := search(t.Context(), e.db, who, q, 100000)
			if err != nil {
				t.Fatal(err)
			}
			have := idsOf(all)
			sameRanking(t, fmt.Sprintf("account %d, %q", who, q), have, old)
			top, err := search(t.Context(), e.db, who, q, 25)
			if err != nil {
				t.Fatal(err)
			}
			if got := idsOf(top); !slices.Equal(got, have[:len(got)]) {
				t.Errorf("account %d, %q: the limit changes the order", who, q)
			}
			checked += len(old.ids)
		}
	}
	if checked < 500 {
		t.Fatalf("only %d results compared: the data does not exercise the search", checked)
	}
}

// The restriction to the account is in the MATCH, before the ranking: the
// index alone, asked with it, holds nothing of the other accounts. Taking
// it out (ownerMatch returning the query as it is) leaves the other
// accounts' reminders in the ranking, and this test fails.
func TestOwnerMatchLeavesOtherAccountsOutOfTheRanking(t *testing.T) {
	e := newEnv(t)
	ids := seedSearch(t, e.db, 6, 900)
	for _, who := range ids {
		for _, q := range []string{"a", "al", "ar an"} {
			var n, other int
			m := ownerMatch(who, matchQuery(q))
			if err := e.db.QueryRowContext(t.Context(), `SELECT count(*) FROM a_reminders_search WHERE a_reminders_search MATCH ?`, m).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if err := e.db.QueryRowContext(t.Context(), `SELECT count(*) FROM a_reminders_search s JOIN a_reminders_reminders r ON r.id = s.rowid
				WHERE s.a_reminders_search MATCH ? AND r.owner_id <> ?`, m, int64(who)).Scan(&other); err != nil {
				t.Fatal(err)
			}
			if other != 0 {
				t.Errorf("account %d, %q: the index ranks %d reminders of other accounts", who, q, other)
			}
			if n == 0 {
				t.Errorf("account %d, %q: nothing found, the test sees nothing", who, q)
			}
		}
	}
}

// What a person types is looked for in the title and the note only, never
// in the owner column.
func TestSearchNeverMatchesTheOwnerColumn(t *testing.T) {
	e := newEnv(t)
	e.create(alex, `{"title":"Dentiste"}`)
	for _, q := range []string{strconv.Itoa(int(alex)), "owner_id", "owner_id:1"} {
		got, err := search(t.Context(), e.db, alex, q, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Errorf("%q finds %d reminders through the owner column", q, len(got))
		}
	}
}

// A database of release 0.2.0 (the first Reminders migration) with
// reminders in it comes up to the newest without losing one, and the new
// index keeps up with the writes afterwards. Down brings the old index back.
func TestSearchByOwnerMigration(t *testing.T) {
	db := open(t)
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	ids := seedSearch(t, db, 3, 120)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO a_reminders_reminders (id, owner_id, title, title_key, note, created_at, updated_at)
		VALUES (9001, ?, 'Biarritz', 'biarritz', 'surf et crêpes', 0, 0)`, int64(alex)); err != nil {
		t.Fatal(err)
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(t.Context(), q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	total := count(`SELECT count(*) FROM a_reminders_reminders`)
	if count(`SELECT count(*) FROM a_reminders_fts WHERE a_reminders_fts MATCH 'biarritz'`) != 1 {
		t.Fatal("the old index does not hold the reminder before the migration")
	}
	queries := []string{"a", "ar", "ba al"}
	before := map[addon.UserID]map[string]oldAnswer{}
	for _, who := range ids {
		before[who] = map[string]oldAnswer{}
		for _, q := range queries {
			before[who][q] = oldRanking(t, db, "a_reminders_fts", who, q)
		}
	}

	if _, err := p.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := count(`SELECT count(*) FROM a_reminders_reminders`); got != total {
		t.Fatalf("%d reminders after the migration, %d before", got, total)
	}
	for _, who := range ids {
		for _, q := range queries {
			got, err := search(t.Context(), db, who, q, 100000)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) == 0 {
				t.Errorf("account %d, %q: nothing found after the migration", who, q)
			}
			sameRanking(t, fmt.Sprintf("account %d, %q after the migration", who, q), idsOf(got), before[who][q])
		}
	}
	got, err := search(t.Context(), db, alex, "biarritz", 10)
	if err != nil || len(got) != 1 || got[0].r.id != 9001 {
		t.Fatalf("the reminder of the old index is not found after the migration: %v %v", got, err)
	}
	if got, _ := search(t.Context(), db, camille, "biarritz", 10); len(got) != 0 {
		t.Errorf("another account finds the reminder: %v", got)
	}
	if n := count(`SELECT count(*) FROM a_reminders_fts WHERE a_reminders_fts MATCH 'biarritz'`); n != 0 {
		t.Errorf("%d rows left in the old index", n)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE a_reminders_reminders SET note = 'surf et pelote' WHERE id = 9001`); err != nil {
		t.Fatal(err)
	}
	if got, _ := search(t.Context(), db, alex, "pelote", 10); len(got) != 1 {
		t.Errorf("an edit is not indexed: %v", got)
	}
	if _, err := db.ExecContext(t.Context(), `DELETE FROM a_reminders_reminders WHERE id = 9001`); err != nil {
		t.Fatal(err)
	}
	if got, _ := search(t.Context(), db, alex, "pelote", 10); len(got) != 0 {
		t.Errorf("a deleted reminder is found: %v", got)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO a_reminders_search (a_reminders_search, rank) VALUES ('integrity-check', 1)`); err != nil {
		t.Errorf("integrity-check: %v", err)
	}

	if _, err := p.DownTo(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT count(*) FROM a_reminders_fts WHERE a_reminders_fts MATCH 'ar*'`); n == 0 {
		t.Error("the old index is empty after Down")
	}
}
