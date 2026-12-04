package notes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// A note without an identity is matched in memory: importing many of them,
// all of the same length, into an account full of notes of that length
// costs a few queries, not one per note (each such query read the notes of
// the account one by one, under the write lock).
func TestImportMatchesNotesWithoutIdentityInMemory(t *testing.T) {
	e := newEnv(t)
	const n = 300
	files := map[string]string{}
	for i := range n {
		body := "texte " + strconv.Itoa(1000+i) // the same length for all
		if _, err := e.db.ExecContext(t.Context(), `INSERT INTO a_notes_notes
			(id, owner_id, title, title_key, body, body_bytes, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, 0, 0)`,
			5000+i, int64(alex), "Vieille "+strconv.Itoa(1000+i), "", body, len(body)); err != nil {
			t.Fatal(err)
		}
		files["Note "+strconv.Itoa(1000+i)+".md"] = "autre " + strconv.Itoa(1000+i)
	}
	// One of them is already there: the same title and text.
	files["Vieille 1000.md"] = "texte 1000"
	before := queryCount.Load()
	res := e.imported(alex, "merge", zipOf(t, files))
	queries := queryCount.Load() - before
	if res.Added != n || res.Unchanged != 1 {
		t.Errorf("import = %+v", res)
	}
	if queries > 20 {
		t.Errorf("%d queries for %d notes without an identity, want a few", queries, n+1)
	}
	// The notes this import adds count: the same note twice in the zip, in
	// two folders, is added once.
	res = e.imported(alex, "merge", zipOf(t, map[string]string{"A/Double.md": "deux fois", "B/Double.md": "deux fois"}))
	if res.Added != 1 || res.Unchanged != 1 {
		t.Errorf("twice in one zip = %+v", res)
	}
}

// The texts over the memory an import keeps are read again from the zip
// when they are written: the notes are the same.
func TestImportReadsTextsAgainOverItsMemory(t *testing.T) {
	e := newEnv(t)
	defer func(v int64) { maxHeldText = v }(maxHeldText)
	maxHeldText = 10
	files := map[string]string{
		"Carnet/a.md": "---\nid: \"x1\"\ntags: [t]\n---\npremier texte, plus long que dix octets",
		"b.md":        "second texte, lui aussi plus long",
		"c.md":        "court",
	}
	if res := e.imported(alex, "merge", zipOf(t, files)); res.Added != 3 {
		t.Fatalf("import = %+v", res)
	}
	got := map[string]string{}
	for _, n := range e.list(alex) {
		var full apiNote
		e.must(alex, http.MethodGet, "/notes/"+n.ID, "", http.StatusOK, &full)
		got[full.Title] = *full.Body
	}
	if got["a"] != "premier texte, plus long que dix octets" || got["b"] != "second texte, lui aussi plus long" || got["c"] != "court" {
		t.Errorf("notes = %q", got)
	}
	// Imported again: nothing changes.
	if res := e.imported(alex, "merge", zipOf(t, files)); res.Unchanged != 3 {
		t.Errorf("again = %+v", res)
	}
}

// failWrites makes every write of a note, notebook or tag fail: an import
// that answers anything but 500 under it wrote nothing before answering.
func (e *env) failWrites() {
	e.t.Helper()
	for _, table := range []string{"a_notes_notes", "a_notes_notebooks", "a_notes_tags"} {
		if _, err := e.db.ExecContext(e.t.Context(), `CREATE TRIGGER fail_`+table+` BEFORE INSERT ON `+table+
			` BEGIN SELECT RAISE(ABORT, 'written'); END`); err != nil {
			e.t.Fatal(err)
		}
	}
}

// overLimitOf decodes a 422.
func overLimitOf(t *testing.T, rec *httptest.ResponseRecorder) (code string, ol overLimit) {
	t.Helper()
	var out struct {
		Error struct {
			Code string `json:"code"`
			overLimit
		} `json:"error"`
	}
	if rec.Code != http.StatusUnprocessableEntity || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("answer = %d %s, want 422", rec.Code, rec.Body)
	}
	return out.Error.Code, out.Error.overLimit
}

// seedLabels gives owner n notebooks or tags.
func (e *env) seedLabels(owner addon.UserID, kind string, n int) {
	e.t.Helper()
	q := map[string]string{
		"notebooks": `WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM seq WHERE i < ?)
			INSERT INTO a_notes_notebooks (owner_id, name, name_key, created_at) SELECT ?, 'old ' || i, 'old ' || i, 0 FROM seq`,
		"tags": `WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM seq WHERE i < ?)
			INSERT INTO a_notes_tags (owner_id, name, name_key, created_at) SELECT ?, 'old ' || i, 'old ' || i, 0 FROM seq`,
	}[kind]
	if _, err := e.db.ExecContext(e.t.Context(), q, n, int64(owner)); err != nil {
		e.t.Fatal(err)
	}
}

// The ceilings of an account are checked before anything is written: the
// notes, and the notebooks and tags an import makes, counted with those the
// account holds; in a replace, those of before no longer count.
func TestImportCeilingsBeforeAnyWrite(t *testing.T) {
	e := newEnv(t)
	e.seedLabels(alex, "notebooks", MaxNotebooksPerAccount-1)
	e.seedLabels(alex, "tags", MaxTagsPerAccount-1)
	e.seed(alex, MaxNotesPerAccount-1, 0)
	e.failWrites()
	for _, c := range []struct {
		files                   map[string]string
		unit                    string
		existing, adding, limit int64
	}{
		{map[string]string{"a.md": "a", "b.md": "b"}, "notes", MaxNotesPerAccount - 1, 2, MaxNotesPerAccount},
		{map[string]string{"Un/a.md": "a", "Deux/": ""}, "notebooks", MaxNotebooksPerAccount - 1, 2, MaxNotebooksPerAccount},
		{map[string]string{"a.md": "---\ntags: [neuve, autre, old 1]\n---\na"}, "tags", MaxTagsPerAccount - 1, 2, MaxTagsPerAccount},
	} {
		code, ol := overLimitOf(t, e.importZip(alex, "merge", zipOf(t, c.files)))
		if code != "import_over_limit" || ol != (overLimit{c.unit, c.existing, c.adding, c.limit}) {
			t.Errorf("%s: %s %+v", c.unit, code, ol)
		}
	}
	// Notebooks and tags the account holds are used, not made.
	if _, err := e.db.ExecContext(t.Context(), `DROP TRIGGER fail_a_notes_notes`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(t.Context(), `DELETE FROM a_notes_notes WHERE owner_id = ?`, int64(alex)); err != nil {
		t.Fatal(err)
	}
	if res := e.imported(alex, "merge", zipOf(t, map[string]string{"Old 5/a.md": "---\ntags: [OLD 7]\n---\na"})); res.Added != 1 {
		t.Errorf("into labels of the account = %+v", res)
	}
	// A replace starts from none: 1,000 notebooks fit, in place of 999.
	if _, err := e.db.ExecContext(t.Context(), `DROP TRIGGER fail_a_notes_notebooks`); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for i := range MaxNotebooksPerAccount {
		files["N"+strconv.Itoa(i)+"/n.md"] = "n" + strconv.Itoa(i)
	}
	if res := e.imported(alex, "replace", zipOf(t, files)); res.Added != MaxNotebooksPerAccount {
		t.Errorf("replace = %+v", res)
	}
	files["N1000/n.md"] = "one too many"
	code, ol := overLimitOf(t, e.importZip(alex, "replace", zipOf(t, files)))
	if code != "import_over_limit" || ol != (overLimit{"notebooks", 0, MaxNotebooksPerAccount + 1, MaxNotebooksPerAccount}) {
		t.Errorf("replace over: %s %+v", code, ol)
	}
}

// A notebook or tag made by hand meets the same ceilings.
func TestLabelCeilings(t *testing.T) {
	e := newEnv(t)
	for kind, limit := range labelLimits {
		e.seedLabels(alex, kind, int(limit))
		code, ol := overLimitOf(t, e.do(alex, http.MethodPost, "/"+kind, `{"name":"une de trop"}`))
		if code != "notes_over_limit" || ol != (overLimit{kind, limit, 1, limit}) {
			t.Errorf("%s: %s %+v", kind, code, ol)
		}
		// Another account is not touched.
		e.label(camille, kind, "la sienne")
	}
}

// A second entry with the identity of an earlier one is left out as a
// duplicate: the first is kept, in a merge as in a replace.
func TestImportDuplicateIdentity(t *testing.T) {
	for _, mode := range []string{"merge", "replace"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t)
			res := e.imported(alex, mode, zipOf(t, map[string]string{
				"a.md": "---\nid: \"same\"\ntitle: Premier\n---\nle premier",
				"b.md": "---\nid: \"same\"\ntitle: Second\n---\nle second",
			}))
			if res.Added != 1 || res.Updated != 0 || len(res.Skipped) != 1 ||
				res.Skipped[0] != (skippedJSON{Name: "Second", Reason: "duplicate"}) {
				t.Errorf("import = %+v", res)
			}
			notes := e.list(alex)
			if len(notes) != 1 || notes[0].Title != "Premier" {
				t.Errorf("notes = %+v", notes)
			}
		})
	}
	// Two identities of one note of the account: the second is a duplicate.
	e := newEnv(t)
	e.imported(alex, "merge", zipOf(t, map[string]string{"u.md": "---\nid: \"abc\"\ntitle: Une\n---\ntexte"}))
	n := e.list(alex)[0]
	res := e.imported(alex, "merge", zipOf(t, map[string]string{
		"a.md": "---\nid: \"abc\"\ntitle: Une\n---\nmodifié",
		"b.md": "---\nid: \"" + n.ID + "@orrby\"\ntitle: Autre\n---\nencore",
	}))
	if res.Updated != 1 || res.Added != 0 || len(res.Skipped) != 1 || res.Skipped[0] != (skippedJSON{Name: "Autre", Reason: "duplicate"}) {
		t.Errorf("two identities of one note = %+v", res)
	}
	var got apiNote
	e.must(alex, http.MethodGet, "/notes/"+n.ID, "", http.StatusOK, &got)
	if got.Title != "Une" || *got.Body != "modifié" {
		t.Errorf("note = %+v", got)
	}
}

// A merge updates a note whose notebook or pin changed in the zip.
func TestImportMergeNotebookAndPin(t *testing.T) {
	e := newEnv(t)
	work := e.label(alex, "notebooks", "Travail")
	n := e.note(alex, `{"title":"Réunion","body":"Budget.","notebookId":`+itoa64(work)+`,"pinned":true}`)
	_, files := e.export(alex)
	file := files["Travail/Réunion.md"]
	if file == "" {
		t.Fatalf("export = %q", files)
	}
	// Another notebook.
	res := e.imported(alex, "merge", zipOf(t, map[string]string{"Maison/Réunion.md": file}))
	if res.Updated != 1 || res.Unchanged != 0 {
		t.Errorf("notebook changed = %+v", res)
	}
	var got apiNote
	e.must(alex, http.MethodGet, "/notes/"+n.ID, "", http.StatusOK, &got)
	if got.NotebookID == nil || *got.NotebookID == work {
		t.Errorf("notebook = %v, want Maison", got.NotebookID)
	}
	// Unpinned, in its notebook again.
	unpinned := strings.Replace(file, "pinned: true", "pinned: false", 1)
	if unpinned == file {
		t.Fatalf("no pin in %q", file)
	}
	e.imported(alex, "merge", zipOf(t, map[string]string{"Travail/Réunion.md": file}))
	res = e.imported(alex, "merge", zipOf(t, map[string]string{"Travail/Réunion.md": unpinned}))
	if res.Updated != 1 || res.Unchanged != 0 {
		t.Errorf("pin changed = %+v", res)
	}
	e.must(alex, http.MethodGet, "/notes/"+n.ID, "", http.StatusOK, &got)
	if got.Pinned || got.NotebookID == nil || *got.NotebookID != work {
		t.Errorf("note = %+v", got)
	}
}

// cancelAt is a body that cancels the request when it is read to its end
// (the client is gone once it has sent everything), or fails at cut bytes.
type cancelAt struct {
	r      io.Reader
	cancel context.CancelFunc
	cut    int
	read   int
}

func (c *cancelAt) Read(p []byte) (int, error) {
	if c.cut > 0 && c.read+len(p) > c.cut {
		c.cancel()
		return 0, errors.New("connection reset by peer")
	}
	n, err := c.r.Read(p)
	c.read += n
	if errors.Is(err, io.EOF) {
		c.cancel()
	}
	return n, err
}

// A client that goes away during an import gets no answer, as when the core
// stops a zip whose connection is gone: no 500 logged as a failure, and
// nothing written.
func TestImportClientGone(t *testing.T) {
	e := newEnv(t)
	var log bytes.Buffer
	e.h.Log = &log
	body := zipOf(t, map[string]string{"a.md": "a", "Carnet/b.md": "b"})
	for _, cut := range []int{0, len(body) / 2} {
		ctx, cancel := context.WithCancel(t.Context())
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/import/merge",
			&cancelAt{r: bytes.NewReader(body), cancel: cancel, cut: cut})
		e.h.CallerID = alex
		rec := httptest.NewRecorder()
		got := func() (v any) {
			defer func() { v = recover() }()
			e.api.ServeHTTP(rec, req)
			return nil
		}()
		cancel()
		if got != http.ErrAbortHandler { //nolint:errorlint // the sentinel net/http compares
			t.Errorf("cut at %d: panic = %v, answer %d %s", cut, got, rec.Code, rec.Body)
		}
		if e.a.importRunning(alex) {
			t.Errorf("cut at %d: the import is still marked running", cut)
		}
	}
	if n := e.countRows(`SELECT count(*) FROM a_notes_notes`) + e.countRows(`SELECT count(*) FROM a_notes_notebooks`); n != 0 {
		t.Errorf("%d rows written", n)
	}
	if s := log.String(); strings.Contains(s, "ERROR") || !strings.Contains(s, "the connection is gone") {
		t.Errorf("log = %s", s)
	}
}
