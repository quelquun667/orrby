package notes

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

// searchWords is the vocabulary of the generated notes: many words begin
// with the same letters, as in a real corpus.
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

// seedSearch adds accounts 4 to accounts+3 and n notes spread over all the
// accounts, with generated titles and bodies. It returns the account ids.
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
	rng := rand.New(rand.NewPCG(11, 1)) //nolint:gosec // G404: a fixed seed, for the same notes each run
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		var b strings.Builder
		for range 5 + rng.IntN(40) {
			b.WriteString(searchWords[rng.IntN(len(searchWords))] + " ")
		}
		title := searchWords[rng.IntN(len(searchWords))] + " " + searchWords[rng.IntN(len(searchWords))]
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO a_notes_notes (id, owner_id, title, title_key, body, body_bytes, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 0, 0)`, 5000+i, int64(ids[i%len(ids)]), title, strings.ToLower(title), b.String(), b.Len()); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return ids
}

// oldRanking is what the index before this change answered for who: the
// ids in its order, and the score of each. refTable is an index defined as
// a_notes_fts is.
func oldRanking(t *testing.T, db *sql.DB, refTable string, who addon.UserID, q string) ([]int64, map[int64]float64) {
	t.Helper()
	query := strings.ReplaceAll(`SELECT n.id, bm25(REF, 10.0, 1.0) FROM REF JOIN a_notes_notes n ON n.id = REF.rowid
		WHERE REF MATCH ? AND n.owner_id = ? ORDER BY bm25(REF, 10.0, 1.0), n.id`, "REF", refTable)
	rows, err := db.QueryContext(t.Context(), query, matchQuery(q), int64(who))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	score := map[int64]float64{}
	for rows.Next() {
		var id int64
		var sc float64
		if err := rows.Scan(&id, &sc); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		score[id] = sc
	}
	return ids, score
}

// tieTolerance is how far apart, relatively, two old scores may be for the
// new index to order them the other way round: the owner is one more word
// in each note, which moves the length of every note by one in the
// normalization of bm25 (a ratio of about 1 in 100 for a note of a hundred
// words), so notes that were nearly tied may swap. Nothing else moves.
const tieTolerance = 0.03

// sameRanking checks that have is the ranking of the old index for the
// same account: the same notes, and an order that the old scores agree
// with, up to near ties.
func sameRanking(t *testing.T, label string, have, old []int64, score map[int64]float64) {
	t.Helper()
	if len(have) != len(old) || !slices.Equal(sortedCopy(have), sortedCopy(old)) {
		t.Errorf("%s: found %d notes, the old index %d (or other ones)", label, len(have), len(old))
		return
	}
	for i := 1; i < len(have); i++ {
		prev, cur := score[have[i-1]], score[have[i]]
		// Scores are negative, the lowest first: cur may not be lower than
		// prev by more than the tolerance.
		if cur < prev-tieTolerance*(-prev) {
			t.Errorf("%s: note %d (old score %.3e) comes after %d (%.3e), more than a near tie", label, have[i], cur, have[i-1], prev)
			return
		}
	}
}

func sortedCopy(a []int64) []int64 {
	b := slices.Clone(a)
	slices.Sort(b)
	return b
}

// The search of an account returns the same notes in the same order as the
// ranking over every account followed by the filter on the owner, which is
// what it replaces.
func TestSearchSameAsRankingEveryAccount(t *testing.T) {
	e := newEnv(t)
	ids := seedSearch(t, e.db, 6, 900)
	// The previous index, rebuilt on the side as it was defined.
	for _, q := range []string{
		`CREATE VIRTUAL TABLE ref_fts USING fts5(title, body, content = 'a_notes_notes', content_rowid = 'id', tokenize = 'unicode61 remove_diacritics 2')`,
		`INSERT INTO ref_fts (rowid, title, body) SELECT id, title, body FROM a_notes_notes`,
	} {
		if _, err := e.db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	queries := []string{"a", "ab", "al", "ar an", "banea", "a b", "go", "deca", "mu ne a", "zz"}
	checked := 0
	for _, who := range ids {
		for _, q := range queries {
			old, score := oldRanking(t, e.db, "ref_fts", who, q)
			all, err := search(t.Context(), e.db, who, q, 100000)
			if err != nil {
				t.Fatal(err)
			}
			var have []int64
			for _, h := range all {
				have = append(have, h.id)
			}
			sameRanking(t, fmt.Sprintf("account %d, %q", who, q), have, old, score)
			// A limit takes the head of the same ranking.
			top, err := search(t.Context(), e.db, who, q, 25)
			if err != nil {
				t.Fatal(err)
			}
			for i, h := range top {
				if h.id != have[i] {
					t.Errorf("account %d, %q: the limit changes the order at %d", who, q, i)
					break
				}
			}
			checked += len(old)
		}
	}
	if checked < 500 {
		t.Fatalf("only %d results compared: the data does not exercise the search", checked)
	}
}

// The restriction to the account is in the MATCH, before the ranking: the
// index alone, asked with it, holds nothing of the other accounts. Taking
// it out (ownerMatch returning the query as it is) leaves the other
// accounts' notes in the ranking, and this test fails.
func TestOwnerMatchLeavesOtherAccountsOutOfTheRanking(t *testing.T) {
	e := newEnv(t)
	ids := seedSearch(t, e.db, 6, 900)
	for _, who := range ids {
		for _, q := range []string{"a", "al", "ar an"} {
			var n, own int
			if err := e.db.QueryRowContext(t.Context(), `SELECT count(*) FROM a_notes_search WHERE a_notes_search MATCH ?`,
				ownerMatch(who, matchQuery(q))).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if err := e.db.QueryRowContext(t.Context(), `SELECT count(*) FROM a_notes_search s JOIN a_notes_notes n ON n.id = s.rowid
				WHERE s.a_notes_search MATCH ? AND n.owner_id <> ?`, ownerMatch(who, matchQuery(q)), int64(who)).Scan(&own); err != nil {
				t.Fatal(err)
			}
			if own != 0 {
				t.Errorf("account %d, %q: the index ranks %d notes of other accounts", who, q, own)
			}
			if n == 0 {
				t.Errorf("account %d, %q: nothing found, the test sees nothing", who, q)
			}
		}
	}
}

// What a person types is looked for in the title and the body only, never
// in the owner column: "1" does not find the notes of account 1.
func TestSearchNeverMatchesTheOwnerColumn(t *testing.T) {
	e := newEnv(t)
	e.must(alex, "POST", "/notes", `{"title":"Plan","body":"voyage"}`, 201, nil)
	for _, q := range []string{strconv.Itoa(int(alex)), "owner_id", "owner_id:1"} {
		got, err := search(t.Context(), e.db, alex, q, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Errorf("%q finds %d notes through the owner column", q, len(got))
		}
	}
}

// A database of release 0.2.0 (the Notes migrations up to the second) with
// notes in it comes up to the newest without losing one, and the new index
// keeps up with the writes afterwards. Down brings the old index back.
func TestSearchByOwnerMigration(t *testing.T) {
	db := open(t)
	// open ran every migration; go back to the second for the old state.
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	ids := seedSearch(t, db, 3, 120)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO a_notes_notes (id, owner_id, title, title_key, body, created_at, updated_at)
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
	total := count(`SELECT count(*) FROM a_notes_notes`)
	if count(`SELECT count(*) FROM a_notes_fts WHERE a_notes_fts MATCH 'biarritz'`) != 1 {
		t.Fatal("the old index does not hold the note before the migration")
	}

	// What the old index answers, to compare after.
	type answer struct {
		ids   []int64
		score map[int64]float64
	}
	before := map[addon.UserID]map[string]answer{}
	for _, who := range ids {
		before[who] = map[string]answer{}
		for _, q := range []string{"a", "ar", "ba al"} {
			old, score := oldRanking(t, db, "a_notes_fts", who, q)
			before[who][q] = answer{old, score}
		}
	}

	if _, err := p.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := count(`SELECT count(*) FROM a_notes_notes`); got != total {
		t.Fatalf("%d notes after the migration, %d before", got, total)
	}
	for _, who := range ids {
		for _, q := range []string{"a", "ar", "ba al"} {
			got, err := search(t.Context(), db, who, q, 100000)
			if err != nil {
				t.Fatal(err)
			}
			var have []int64
			for _, h := range got {
				have = append(have, h.id)
			}
			if len(have) == 0 {
				t.Errorf("account %d, %q: nothing found after the migration", who, q)
			}
			sameRanking(t, fmt.Sprintf("account %d, %q after the migration", who, q), have, before[who][q].ids, before[who][q].score)
		}
	}
	got, err := search(t.Context(), db, alex, "biarritz", 10)
	if err != nil || len(got) != 1 || got[0].id != 9001 {
		t.Fatalf("the note of the old index is not found after the migration: %v %v", got, err)
	}
	if got, _ := search(t.Context(), db, camille, "biarritz", 10); len(got) != 0 {
		t.Errorf("another account finds the note: %v", got)
	}
	// The old index was emptied; the new one is whole and goes on with the
	// writes.
	if n := count(`SELECT count(*) FROM a_notes_fts WHERE a_notes_fts MATCH 'biarritz'`); n != 0 {
		t.Errorf("%d rows left in the old index", n)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE a_notes_notes SET body = 'surf et pelote' WHERE id = 9001`); err != nil {
		t.Fatal(err)
	}
	if got, _ := search(t.Context(), db, alex, "pelote", 10); len(got) != 1 {
		t.Errorf("an edit is not indexed: %v", got)
	}
	if _, err := db.ExecContext(t.Context(), `DELETE FROM a_notes_notes WHERE id = 9001`); err != nil {
		t.Fatal(err)
	}
	if got, _ := search(t.Context(), db, alex, "pelote", 10); len(got) != 0 {
		t.Errorf("a deleted note is found: %v", got)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO a_notes_search (a_notes_search, rank) VALUES ('integrity-check', 1)`); err != nil {
		t.Errorf("integrity-check: %v", err)
	}

	// And back: the old index is whole again.
	if _, err := p.DownTo(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT count(*) FROM a_notes_fts WHERE a_notes_fts MATCH 'ar*'`); n == 0 {
		t.Error("the old index is empty after Down")
	}
}
