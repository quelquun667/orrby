package notes

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/quelquun667/orrby/internal/addon"
)

// openFile returns a file database in WAL, opened as Orrby opens its own
// (internal/db), with the Notes migrations applied: the indexer's batches
// then meet other writers as in production.
func openFile(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "orrby.db")+
		"?_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	migrate(t, db)
	return db
}

// importDirect imports zipped into who's notes as the route does, without
// starting the indexer: the notes stay queued.
func (e *env) importDirect(who addon.UserID, replace bool, zipped []byte) (importResult, error) {
	e.t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(zipped), int64(len(zipped)))
	if err != nil {
		e.t.Fatal(err)
	}
	return runImport(e.t.Context(), e.h, who, zr, replace)
}

// indexState is the number of queued notes, of values kept for a 'delete',
// and of import marks (always 0 outside an import).
type indexState struct{ queued, gone, marks int }

func (e *env) indexState() indexState {
	e.t.Helper()
	return indexState{
		queued: e.countRows(`SELECT count(*) FROM a_notes_index_queue`),
		gone:   e.countRows(`SELECT count(*) FROM a_notes_index_gone`),
		marks:  e.countRows(`SELECT count(*) FROM a_notes_index_defer`),
	}
}

// checkIndex runs the integrity check of the index with rank 1: FTS5 then
// also compares the index with the notes table (without rank, it checks
// only the index against itself). It fails while a note is queued or
// values wait for their 'delete': the index then differs from the table.
func checkIndex(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `INSERT INTO a_notes_search (a_notes_search, rank) VALUES ('integrity-check', 1)`)
	return err
}

func (e *env) mustBeWhole() {
	e.t.Helper()
	if s := e.indexState(); s != (indexState{}) {
		e.t.Fatalf("index state = %+v, want all 0", s)
	}
	if err := checkIndex(e.t.Context(), e.db); err != nil {
		e.t.Fatalf("integrity-check: %v", err)
	}
}

// found returns the ids of who's notes the search finds for q, sorted.
func (e *env) found(who addon.UserID, q string) []int64 {
	e.t.Helper()
	hits, err := search(e.t.Context(), e.db, who, q, 1000)
	if err != nil {
		e.t.Fatal(err)
	}
	out := make([]int64, len(hits))
	for i, h := range hits {
		out[i] = h.id
	}
	slices.Sort(out)
	return out
}

// owned returns the ids of who's notes.
func (e *env) owned(who addon.UserID) map[int64]bool {
	e.t.Helper()
	rows, err := e.db.QueryContext(e.t.Context(), `SELECT id FROM a_notes_notes WHERE owner_id = ?`, int64(who))
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			e.t.Fatal(err)
		}
		out[id] = true
	}
	return out
}

// onlyOwn fails when a search of who for any of words finds a note that is
// not who's.
func (e *env) onlyOwn(step string, words ...string) {
	e.t.Helper()
	for _, who := range []addon.UserID{alex, camille} {
		mine := e.owned(who)
		for _, w := range words {
			for _, id := range e.found(who, w) {
				if !mine[id] {
					e.t.Fatalf("%s: the search of %d for %q finds note %d of another account", step, who, w, id)
				}
			}
		}
	}
}

// sameAsRebuild fails unless the search gives the same notes for words as
// once the index is made again from the notes.
func (e *env) sameAsRebuild(words ...string) {
	e.t.Helper()
	before := map[string][]int64{}
	for _, who := range []addon.UserID{alex, camille} {
		for _, w := range words {
			before[strconv.Itoa(int(who))+w] = e.found(who, w)
		}
	}
	if _, err := e.db.ExecContext(e.t.Context(), `INSERT INTO a_notes_search (a_notes_search) VALUES ('rebuild')`); err != nil {
		e.t.Fatal(err)
	}
	for _, who := range []addon.UserID{alex, camille} {
		for _, w := range words {
			if got := e.found(who, w); !slices.Equal(got, before[strconv.Itoa(int(who))+w]) {
				e.t.Errorf("search of %d for %q = %v, after a rebuild %v", who, w, before[strconv.Itoa(int(who))+w], got)
			}
		}
	}
}

// An import writes its notes without the index and queues them, in its
// transaction; the indexer then indexes them. Meanwhile a queued note is
// not found, not even by the words it had before the import, and the
// search of one account never meets the notes of the other.
func TestImportQueuesThenIndexerIndexes(t *testing.T) {
	e := newEnv(t)
	words := []string{"pomme", "poire", "cerise", "prune"}
	e.note(camille, `{"title":"Camille","body":"pomme poire cerise prune"}`)
	// Through the route: indexed once the import answers.
	e.imported(alex, "merge", zipOf(t, map[string]string{"a.md": "---\nid: \"x1\"\n---\npomme"}))
	e.mustBeWhole()
	a1 := e.found(alex, "pomme")
	if len(a1) != 1 {
		t.Fatalf("pomme = %v after the import, want Alex's note", a1)
	}
	e.onlyOwn("after the first import", words...)

	res, err := e.importDirect(alex, false, zipOf(t, map[string]string{
		"a.md": "---\nid: \"x1\"\n---\npoire",
		"b.md": "cerise",
	}))
	if err != nil || res.Added != 1 || res.Updated != 1 {
		t.Fatalf("import = %+v, %v", res, err)
	}
	if s := e.indexState(); s != (indexState{queued: 2, gone: 1}) {
		t.Fatalf("after the import, state = %+v, want 2 queued and the indexed values of x1 kept", s)
	}
	for _, w := range []string{"pomme", "poire", "cerise"} {
		if got := e.found(alex, w); len(got) != 0 {
			t.Errorf("before the indexer, Alex's search for %q = %v, want nothing", w, got)
		}
	}
	if got := e.found(camille, "pomme"); len(got) != 1 {
		t.Errorf("Camille's own note: %v", got)
	}
	e.onlyOwn("before the indexer", words...)

	if err := indexAll(t.Context(), e.db); err != nil {
		t.Fatal(err)
	}
	e.mustBeWhole()
	if got := e.found(alex, "pomme"); len(got) != 0 {
		t.Errorf("pomme = %v, the old text of x1", got)
	}
	if got := e.found(alex, "poire"); !slices.Equal(got, a1) {
		t.Errorf("poire = %v, want %v", got, a1)
	}
	if got := e.found(alex, "cerise"); len(got) != 1 {
		t.Errorf("cerise = %v", got)
	}
	e.onlyOwn("after the indexer", words...)
	e.sameAsRebuild(words...)
}

// A replace keeps the indexed values of the notes it deletes for the
// indexer instead of taking them out of the index one by one under its
// lock; the old notes are never found again.
func TestReplaceKeepsOldValuesForTheIndexer(t *testing.T) {
	e := newEnv(t)
	for i := range 5 {
		e.note(alex, `{"title":"vieux `+strconv.Itoa(i)+`","body":"ancien texte"}`)
	}
	e.note(camille, `{"title":"Camille","body":"ancien texte neuf"}`)
	res, err := e.importDirect(alex, true, zipOf(t, map[string]string{"n.md": "texte neuf"}))
	if err != nil || res.Added != 1 {
		t.Fatalf("replace = %+v, %v", res, err)
	}
	if s := e.indexState(); s != (indexState{queued: 1, gone: 5}) {
		t.Fatalf("after the replace, state = %+v", s)
	}
	if got := e.found(alex, "ancien"); len(got) != 0 {
		t.Errorf("a deleted note is found: %v", got)
	}
	e.onlyOwn("after the replace", "ancien", "texte", "neuf")
	if err := indexAll(t.Context(), e.db); err != nil {
		t.Fatal(err)
	}
	e.mustBeWhole()
	if got := e.found(alex, "neuf"); len(got) != 1 {
		t.Errorf("neuf = %v", got)
	}
	e.onlyOwn("after the indexer", "ancien", "texte", "neuf")
	e.sameAsRebuild("ancien", "texte", "neuf")
}

// An import that fails leaves no note, no queued note, no kept value and no
// mark: its transaction is rolled back with them.
func TestFailedImportLeavesNoMark(t *testing.T) {
	e := newEnv(t)
	e.note(alex, `{"title":"garde","body":"ancien texte"}`)
	// The second new note fails: the first was written and queued.
	if _, err := e.db.ExecContext(t.Context(), `CREATE TRIGGER fail_second BEFORE INSERT ON a_notes_notes
		WHEN (SELECT count(*) FROM a_notes_index_queue) >= 1 BEGIN SELECT RAISE(ABORT, 'written'); END`); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"a.md": "un", "b.md": "deux", "c.md": "trois"}
	for _, replace := range []bool{false, true} {
		if _, err := e.importDirect(alex, replace, zipOf(t, files)); err == nil {
			t.Fatalf("replace=%v: the import passed", replace)
		}
		if s := e.indexState(); s != (indexState{}) {
			t.Fatalf("replace=%v: state after a failed import = %+v", replace, s)
		}
		if n := e.countRows(`SELECT count(*) FROM a_notes_notes`); n != 1 {
			t.Fatalf("replace=%v: %d notes", replace, n)
		}
		if got := e.found(alex, "ancien"); len(got) != 1 {
			t.Fatalf("replace=%v: the old note is not found: %v", replace, got)
		}
		e.mustBeWhole()
	}
}

// A queued note changed, then deleted, before the indexer comes, and the
// same after: the index is never sent a 'delete' of values it did not
// index, and the integrity check passes once the indexer has run.
func TestQueuedNoteChangedThenDeleted(t *testing.T) {
	e := newEnv(t)
	// x1 is indexed, then imported again (its indexed values are kept),
	// x2 is new: both queued.
	e.imported(alex, "merge", zipOf(t, map[string]string{"a.md": "---\nid: \"x1\"\n---\nalpha"}))
	if _, err := e.importDirect(alex, false, zipOf(t, map[string]string{
		"a.md": "---\nid: \"x1\"\n---\nbeta",
		"b.md": "---\nid: \"x2\"\n---\ngamma",
	})); err != nil {
		t.Fatal(err)
	}
	notes := e.list(alex)
	if len(notes) != 2 {
		t.Fatalf("notes = %+v", notes)
	}
	for _, n := range notes {
		e.must(alex, http.MethodPatch, "/notes/"+n.ID, `{"body":"delta"}`, http.StatusOK, nil)
		if got := e.found(alex, "delta"); len(got) != 0 {
			t.Errorf("a queued note changed is found before the indexer: %v", got)
		}
	}
	e.onlyOwn("queued, changed", "alpha", "beta", "gamma", "delta")
	for _, n := range notes {
		e.must(alex, http.MethodDelete, "/notes/"+n.ID, "", http.StatusNoContent, nil)
	}
	// x2 was never indexed and left no trace; x1's first values wait for
	// their 'delete'.
	if s := e.indexState(); s != (indexState{gone: 1}) {
		t.Fatalf("after the deletes, state = %+v", s)
	}
	if err := indexAll(t.Context(), e.db); err != nil {
		t.Fatal(err)
	}
	e.mustBeWhole()

	// After the indexer: a note imported, indexed, changed, then deleted.
	e.imported(alex, "merge", zipOf(t, map[string]string{"c.md": "epsilon"}))
	e.mustBeWhole()
	n := e.list(alex)[0]
	e.must(alex, http.MethodPatch, "/notes/"+n.ID, `{"body":"zeta"}`, http.StatusOK, nil)
	e.mustBeWhole()
	if got := e.found(alex, "zeta"); len(got) != 1 {
		t.Errorf("zeta = %v", got)
	}
	e.must(alex, http.MethodDelete, "/notes/"+n.ID, "", http.StatusNoContent, nil)
	e.mustBeWhole()
	e.sameAsRebuild("alpha", "beta", "gamma", "delta", "epsilon", "zeta")
}

// A new note that takes the id of a deleted note whose values still wait
// for their 'delete' sends that 'delete' first: the index never mixes the
// two notes.
func TestNewNoteOnAGoneID(t *testing.T) {
	e := newEnv(t)
	old := e.note(alex, `{"title":"vieux","body":"ancien"}`)
	if _, err := e.importDirect(alex, true, zipOf(t, map[string]string{"n.md": "neuf"})); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(t.Context(), `INSERT INTO a_notes_notes
		(id, owner_id, title, title_key, body, body_bytes, created_at, updated_at) VALUES (?, ?, 'autre', 'autre', 'nouveau', 7, 0, 0)`,
		old.ID, int64(camille)); err != nil {
		t.Fatal(err)
	}
	if s := e.indexState(); s.gone != 0 {
		t.Fatalf("state = %+v, the kept values of the id were not sent", s)
	}
	if got := e.found(camille, "ancien"); len(got) != 0 {
		t.Errorf("Camille finds Alex's former note by its id: %v", got)
	}
	if err := indexAll(t.Context(), e.db); err != nil {
		t.Fatal(err)
	}
	e.mustBeWhole()
	e.onlyOwn("after the indexer", "ancien", "nouveau", "neuf")
}

// many returns a zip of n notes with an identity each, the word w<i> in
// note i.
func many(t *testing.T, n int, prefix string) []byte {
	t.Helper()
	files := make(map[string]string, n)
	for i := range n {
		files[fmt.Sprintf("n%05d.md", i)] = fmt.Sprintf("---\nid: \"%s%d\"\n---\n%s%d commun", prefix, i, prefix, i)
	}
	return zipOf(t, files)
}

// A note changed twice in the transaction of an import: the update
// trigger keeps its indexed values once, at the first change, never the
// values of the first change, which were never indexed (a 'delete' of
// them would corrupt the index). The importer writes a note once (a second
// file of the same id is skipped as a duplicate): the transaction below
// runs the triggers as an import that wrote a note twice would.
func TestNoteChangedTwiceInAnImport(t *testing.T) {
	e := newEnv(t)
	e.imported(alex, "merge", zipOf(t, map[string]string{"a.md": "---\nid: \"t1\"\n---\nalpha"}))
	e.mustBeWhole()
	err := inTx(t.Context(), e.db, func(tx *sql.Tx) error {
		if err := deferIndex(t.Context(), tx); err != nil {
			return err
		}
		for _, body := range []string{"beta", "gamma"} {
			if _, err := tx.ExecContext(t.Context(), `UPDATE a_notes_notes SET body = ? WHERE owner_id = ?`, body, int64(alex)); err != nil {
				return err
			}
		}
		return indexNow(t.Context(), tx)
	})
	if err != nil {
		t.Fatal(err)
	}
	if s := e.indexState(); s != (indexState{queued: 1, gone: 1}) {
		t.Fatalf("after two changes in an import, state = %+v, want 1 queued and the first values kept once", s)
	}
	if err := indexAll(t.Context(), e.db); err != nil {
		t.Fatal(err)
	}
	e.mustBeWhole()
	for word, want := range map[string]int{"alpha": 0, "beta": 0, "gamma": 1} {
		if got := e.found(alex, word); len(got) != want {
			t.Errorf("%s = %v, want %d notes", word, got, want)
		}
	}
	e.sameAsRebuild("alpha", "beta", "gamma")
}

// Orrby stopped between two batches: at the next start, the addon indexes
// what is left, nothing lost, nothing twice.
func TestIndexerResumesAtStart(t *testing.T) {
	e := newEnv(t)
	defer func(v int) { indexBatchNotes = v }(indexBatchNotes)
	indexBatchNotes = 100
	if _, err := e.importDirect(alex, false, many(t, 450, "w")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if n, err := indexBatch(t.Context(), e.db); err != nil || n != 100 {
			t.Fatalf("batch = %d, %v", n, err)
		}
	}
	if s := e.indexState(); s.queued != 250 {
		t.Fatalf("state = %+v", s)
	}
	// Stopped: a cancelled indexer writes nothing more.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := indexAll(ctx, e.db); err == nil {
		t.Fatal("a cancelled indexer passed")
	}
	if s := e.indexState(); s.queued != 250 {
		t.Fatalf("state after the stop = %+v", s)
	}
	_ = e.a.Stop(t.Context())
	a := New()
	if err := a.Start(t.Context(), e.h); err != nil {
		t.Fatal(err)
	}
	e.mustBeWhole()
	for _, i := range []int{0, 199, 200, 449} {
		if got := e.found(alex, "w"+strconv.Itoa(i)); len(got) != 1 {
			t.Errorf("w%d = %v", i, got)
		}
	}
	if got := e.found(alex, "commun"); len(got) != 450 {
		t.Errorf("commun = %d notes, want 450", len(got))
	}
}

// The batches give way to the other writes of the server, and these meet
// queued notes: a file database in WAL, an import, then the indexer while
// both accounts write notes; the index ends whole and as a rebuild.
func TestIndexerBesideOtherWriters(t *testing.T) {
	e := envOn(t, openFile(t))
	defer func(v int, p time.Duration) { indexBatchNotes, indexPause = v, p }(indexBatchNotes, indexPause)
	indexBatchNotes, indexPause = 50, 5*time.Millisecond
	if _, err := e.importDirect(alex, false, many(t, 600, "w")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.importDirect(alex, false, many(t, 300, "w")); err != nil { // the first 300 again: unchanged
		t.Fatal(err)
	}
	queued := e.list(alex)
	done := make(chan error, 1)
	go func() { done <- indexAll(context.WithoutCancel(t.Context()), e.db) }()
	var wg sync.WaitGroup
	for _, who := range []addon.UserID{alex, camille} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 40 {
				if _, err := e.db.ExecContext(context.Background(), `INSERT INTO a_notes_notes
					(owner_id, title, title_key, body, body_bytes, created_at, updated_at) VALUES (?, 'x', 'x', ?, 10, 0, 0)`,
					int64(who), "ecrit"+strconv.Itoa(i)); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	// Alex changes and deletes some of the imported notes meanwhile.
	for i, n := range queued[:20] {
		if i%2 == 0 {
			_, err := e.db.ExecContext(context.Background(), `UPDATE a_notes_notes SET body = 'change' WHERE id = ?`, n.ID)
			if err != nil {
				t.Fatal(err)
			}
		} else if _, err := e.db.ExecContext(context.Background(), `DELETE FROM a_notes_notes WHERE id = ?`, n.ID); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := indexAll(t.Context(), e.db); err != nil { // what was queued after the last batch
		t.Fatal(err)
	}
	e.mustBeWhole()
	e.onlyOwn("after the indexer", "commun", "change", "ecrit0", "ecrit39", "w1")
	e.sameAsRebuild("commun", "change", "ecrit0", "ecrit39", "w1", "w599")
}

// A database of 1.2.0 (Notes at version 3, every note indexed by the
// triggers of 00003) goes up without losing a note from the search and
// without indexing any again; Down gives the triggers of 00003 back over a
// whole index.
func TestMigrationFromVersion3KeepsTheIndex(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "old.db")+"?_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	migrate(t, db, 3)
	for i, who := range []addon.UserID{alex, camille, alex} {
		if _, err := db.ExecContext(t.Context(), `INSERT INTO a_notes_notes
			(owner_id, title, title_key, body, created_at, updated_at) VALUES (?, ?, '', ?, 0, 0)`,
			int64(who), "note "+strconv.Itoa(i), "ancien texte "+strconv.Itoa(int(who))); err != nil {
			t.Fatal(err)
		}
	}
	data := func() string {
		var s string
		if err := db.QueryRowContext(t.Context(), `SELECT group_concat(id || ':' || hex(block), ',') FROM (SELECT * FROM a_notes_search_data ORDER BY id)`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := data()
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	if after := data(); after != before {
		t.Error("the migration wrote the index")
	}
	e := envOn(t, db)
	e.mustBeWhole()
	if got := e.found(alex, "ancien"); len(got) != 2 {
		t.Errorf("Alex finds %v, want his 2 notes", got)
	}
	e.onlyOwn("after the migration", "ancien", "texte", "1", "2")
	// Notes queued by an import, then Down: the index is made again from
	// the notes, and the old triggers keep it.
	if _, err := e.importDirect(alex, false, zipOf(t, map[string]string{"n.md": "neuf"})); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(t.Context(), 4); err != nil {
		t.Fatal(err)
	}
	if err := checkIndex(t.Context(), db); err != nil {
		t.Fatalf("after Down: %v", err)
	}
	if n := e.countRows(`SELECT count(*) FROM a_notes_search WHERE a_notes_search MATCH 'neuf'`); n != 1 {
		t.Errorf("after Down, neuf is in the index %d times", n)
	}
	if _, err := p.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.mustBeWhole()
}
