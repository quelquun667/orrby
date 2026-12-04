package notes

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// export downloads who's export and returns its files: name → content.
func (e *env) export(who addon.UserID) ([]byte, map[string]string) {
	e.t.Helper()
	rec := e.do(who, http.MethodGet, "/export", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/zip" {
		e.t.Fatalf("export = %d %q %s", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
	if got, want := rec.Header().Get("Content-Disposition"), `attachment; filename="orrby-notes-2026-11-17.zip"`; got != want {
		e.t.Errorf("Content-Disposition = %q, want %q", got, want)
	}
	return rec.Body.Bytes(), unzip(e.t, rec.Body.Bytes())
}

func unzip(t *testing.T, b []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(rc)
		_ = rc.Close()
		out[f.Name] = string(data)
	}
	return out
}

// importZip sends a zip to an import ("merge" or "replace").
func (e *env) importZip(who addon.UserID, mode string, body []byte) *httptest.ResponseRecorder {
	e.t.Helper()
	e.h.CallerID = who
	req := httptest.NewRequestWithContext(e.t.Context(), http.MethodPost, "/import/"+mode, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/zip")
	rec := httptest.NewRecorder()
	e.api.ServeHTTP(rec, req)
	return rec
}

// imported sends a zip and wants 200; it returns the result.
func (e *env) imported(who addon.UserID, mode string, body []byte) importResult {
	e.t.Helper()
	rec := e.importZip(who, mode, body)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("import %s = %d %s", mode, rec.Code, rec.Body)
	}
	var res importResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		e.t.Fatal(err)
	}
	return res
}

func (e *env) list(who addon.UserID) []apiNote {
	e.t.Helper()
	var l apiList
	e.must(who, http.MethodGet, "/notes?limit=100&sort=title", "", http.StatusOK, &l)
	return l.Notes
}

// fill gives Alex three notes in two notebooks (one named with characters
// a file name cannot hold), tags, a pin, two equal titles, and a link.
func (e *env) fill() (travail int64, linked apiNote) {
	work := e.label(alex, "notebooks", "Travail")
	odd := e.label(alex, "notebooks", "Projets: 2026/27")
	urgent := e.label(alex, "tags", "Urgent")
	home := e.label(alex, "tags", "maison")
	linked = e.note(alex, `{"title":"Réunion","body":"# Ordre du jour\n\nBudget.\n","notebookId":`+itoa64(work)+`,"tagIds":[`+itoa64(urgent)+`,`+itoa64(home)+`],"pinned":true}`)
	e.tick()
	e.note(alex, `{"title":"Réunion","body":"Une autre réunion.","notebookId":`+itoa64(work)+`}`)
	e.tick()
	e.note(alex, `{"title":"Plan","body":"étapes","notebookId":`+itoa64(odd)+`}`)
	e.note(alex, `{"title":"","body":"Sans titre : première ligne\nsuite"}`)
	e.must(alex, http.MethodPut, "/notes/"+linked.ID+"/links/doc", "", http.StatusNoContent, nil)
	e.note(camille, `{"title":"Secret de Camille","body":"rien pour Alex"}`)
	return work, linked
}

// An export is a zip of Markdown files, a folder per notebook, the notes
// without one at the root; an empty account exports an empty zip.
func TestExport(t *testing.T) {
	e := newEnv(t)
	if _, files := e.export(alex); len(files) != 0 {
		t.Errorf("an empty export holds %v", files)
	}
	_, linked := e.fill()
	_, files := e.export(alex)
	names := slices.Sorted(mapKeys(files))
	want := []string{"Projets_ 2026_27/", "Projets_ 2026_27/Plan.md", "Sans titre _ première ligne.md",
		"Travail/", "Travail/Réunion (2).md", "Travail/Réunion.md"}
	if !slices.Equal(names, want) {
		t.Fatalf("files = %q, want %q", names, want)
	}
	var pinned string
	for _, n := range []string{"Travail/Réunion.md", "Travail/Réunion (2).md"} {
		if strings.Contains(files[n], "pinned: true") {
			pinned = files[n]
		}
	}
	wantHead := "---\nid: \"" + linked.ID + "@orrby\"\ntitle: \"Réunion\"\ntags: [\"maison\", \"Urgent\"]\npinned: true\n" +
		"created: 2026-11-17T09:00:00.000Z\nupdated: 2026-11-17T09:00:00.000Z\n---\n# Ordre du jour\n\nBudget.\n"
	if pinned != wantHead {
		t.Errorf("the pinned note =\n%s\nwant\n%s", pinned, wantHead)
	}
	for name, body := range files {
		if strings.Contains(body, "Camille") {
			t.Errorf("%s holds a note of Camille", name)
		}
	}
	// Camille's export holds her note only.
	if _, files := e.export(camille); len(files) != 1 || !strings.Contains(files["Secret de Camille.md"], "rien pour Alex") {
		t.Errorf("Camille's export = %v", files)
	}
}

// Importing one's own export changes nothing; a note changed in the zip is
// updated, and the text search finds its new words.
func TestImportMergeOwnExport(t *testing.T) {
	e := newEnv(t)
	e.fill()
	before := e.list(alex)
	b, files := e.export(alex)
	e.tick()
	res := e.imported(alex, "merge", b)
	if res.Added != 0 || res.Updated != 0 || res.Unchanged != 4 || len(res.Skipped) != 0 || len(res.Simplified) != 0 {
		t.Errorf("merge of the own export = %+v", res)
	}
	if after := e.list(alex); !equalNotes(before, after) {
		t.Errorf("notes changed:\n%+v\n%+v", before, after)
	}

	files["Projets_ 2026_27/Plan.md"] = strings.Replace(files["Projets_ 2026_27/Plan.md"], "étapes", "étapes zéphyr", 1)
	res = e.imported(alex, "merge", zipOf(t, files))
	if res.Added != 0 || res.Updated != 1 || res.Unchanged != 3 {
		t.Errorf("merge with one change = %+v", res)
	}
	var hits struct{ Notes []hitJSON }
	e.must(alex, http.MethodGet, "/search?q=zephyr", "", http.StatusOK, &hits)
	if len(hits.Notes) != 1 || hits.Notes[0].Title != "Plan" {
		t.Errorf("search after the import = %+v", hits)
	}
	// The note stayed in its notebook, whose name no file can hold.
	var nb struct{ Notebooks []apiLabel }
	e.must(alex, http.MethodGet, "/notebooks", "", http.StatusOK, &nb)
	if len(nb.Notebooks) != 2 || nb.Notebooks[0].Name != "Projets: 2026/27" || nb.Notebooks[0].Notes != 1 {
		t.Errorf("notebooks = %+v", nb.Notebooks)
	}
}

func equalNotes(a, b []apiNote) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.ID != y.ID || x.Title != y.Title || *x.Excerpt != *y.Excerpt || x.Pinned != y.Pinned || x.Updated != y.Updated ||
			!slices.Equal(x.TagIDs, y.TagIDs) || (x.NotebookID == nil) != (y.NotebookID == nil) ||
			(x.NotebookID != nil && *x.NotebookID != *y.NotebookID) {
			return false
		}
	}
	return true
}

func mapKeys(m map[string]string) func(func(string) bool) { return mapsKeys(m) }

// Files of another application: a note without a header already there is
// unchanged, a new one added; a deeper folder is brought to its first
// level and listed; a picture and an empty file are listed and left out;
// tags and notebooks are made once, case aside.
func TestImportOtherApp(t *testing.T) {
	e := newEnv(t)
	work := e.label(alex, "notebooks", "travail")
	e.note(alex, `{"title":"Courses","body":"pain\n"}`)
	res := e.imported(alex, "merge", zipOf(t, map[string]string{
		"Courses.md":               "pain\n",
		"Travail/Nouvelle.md":      "---\ntags: [Maison, maison, \"#Été\"]\n---\ntexte",
		"Travail/Sous/Profonde.md": "profond",
		"Travail/photo.png":        "\x89PNG",
		"Vide.md":                  "  \n",
		".obsidian/workspace.json": "{}",
		"__MACOSX/Travail/._a.md":  "x",
		"Journal/":                 "",
		"Joplin.md":                readFixture(t, "joplin.md"),
	}))
	if res.Added != 3 || res.Updated != 0 || res.Unchanged != 1 {
		t.Errorf("counts = %+v", res)
	}
	if !slices.Equal(res.Skipped, []skippedJSON{{Name: "photo.png", Reason: "not_markdown"}, {Name: "Vide", Reason: "empty"}}) {
		t.Errorf("skipped = %+v", res.Skipped)
	}
	if len(res.Simplified) != 1 || res.Simplified[0].Name != "Profonde" || !slices.Equal(res.Simplified[0].Lost, []string{"nested_folder"}) {
		t.Errorf("simplified = %+v", res.Simplified)
	}
	var nb struct{ Notebooks []apiLabel }
	e.must(alex, http.MethodGet, "/notebooks", "", http.StatusOK, &nb)
	if len(nb.Notebooks) != 2 || nb.Notebooks[0].Name != "Journal" || nb.Notebooks[1].ID != work || nb.Notebooks[1].Notes != 2 {
		t.Errorf("notebooks = %+v", nb.Notebooks)
	}
	var tags struct{ Tags []apiLabel }
	e.must(alex, http.MethodGet, "/tags", "", http.StatusOK, &tags)
	if names := labelNames(tags.Tags); !slices.Equal(names, []string{"Maison", "réunions", "travail", "Été"}) {
		t.Errorf("tags = %q", names)
	}
	// Joplin's title and dates are kept.
	for _, n := range e.list(alex) {
		if n.Title == "Réunion du lundi" && (n.Created != "2026-11-30T08:30:00.000Z" || n.Updated != "2026-12-01T10:00:00.000Z") {
			t.Errorf("Joplin's dates: %+v", n)
		}
	}
	// Again: everything is there (the notes with a uid by it, the others by
	// their title and text).
	res = e.imported(alex, "merge", zipOf(t, map[string]string{"Courses.md": "pain\n", "Travail/Sous/Profonde.md": "profond"}))
	if res.Added != 0 || res.Unchanged != 2 {
		t.Errorf("again = %+v", res)
	}
}

func labelNames(ls []apiLabel) []string {
	out := []string{}
	for _, l := range ls {
		out = append(out, l.Name)
	}
	return out
}

// A replace deletes the person's notes, notebooks, tags and the links of
// the notes, then imports, in one transaction; others' notes stay.
func TestImportReplace(t *testing.T) {
	e := newEnv(t)
	_, linked := e.fill()
	cam := e.note(camille, `{"title":"lien de Camille"}`)
	e.must(camille, http.MethodPut, "/notes/"+cam.ID+"/links/doc", "", http.StatusNoContent, nil)
	res := e.imported(alex, "replace", zipOf(t, map[string]string{"Seule.md": "la seule note"}))
	if res.Added != 1 || res.Unchanged != 0 {
		t.Errorf("replace = %+v", res)
	}
	if got := e.list(alex); len(got) != 1 || got[0].Title != "Seule" {
		t.Errorf("notes after the replace = %+v", got)
	}
	if n := e.countRows(`SELECT count(*) FROM a_notes_notebooks WHERE owner_id = ?`, alex) +
		e.countRows(`SELECT count(*) FROM a_notes_tags WHERE owner_id = ?`, alex); n != 0 {
		t.Errorf("%d notebooks and tags left", n)
	}
	if got, err := e.h.Links().OfObject(t.Context(), alex, linked.ID); err != nil || len(got) != 0 {
		t.Errorf("links of a replaced note = %v, %v", got, err)
	}
	if got, err := e.h.Links().OfObject(t.Context(), camille, cam.ID); err != nil || len(got) != 1 {
		t.Errorf("Camille's link = %v, %v", got, err)
	}
	if got := e.list(camille); len(got) != 2 {
		t.Errorf("Camille's notes = %d", len(got))
	}
	// A file that is not a zip: 400, and nothing is replaced.
	rec := e.importZip(alex, "replace", []byte("PK\x03\x04 not really a zip, but long enough to look at"))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "import_invalid") {
		t.Errorf("not a zip = %d %s", rec.Code, rec.Body)
	}
	if got := e.list(alex); len(got) != 1 {
		t.Errorf("after a bad replace: %d notes", len(got))
	}
}

// An import that would go over the ceilings of the account is refused
// whole (422, with the figures), and writes nothing: not even a notebook.
func TestImportOverLimit(t *testing.T) {
	e := newEnv(t)
	e.seed(alex, MaxNotesPerAccount-1, 0)
	rec := e.importZip(alex, "merge", zipOf(t, map[string]string{"Carnet/a.md": "a", "Carnet/b.md": "b"}))
	var out struct {
		Error struct {
			Code                    string
			Unit                    string
			Existing, Adding, Limit int64
		}
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusUnprocessableEntity || out.Error.Code != "import_over_limit" || out.Error.Unit != "notes" ||
		out.Error.Existing != MaxNotesPerAccount-1 || out.Error.Adding != 2 || out.Error.Limit != MaxNotesPerAccount {
		t.Errorf("over the ceiling = %d %s", rec.Code, rec.Body)
	}
	if n := e.countRows(`SELECT count(*) FROM a_notes_notes WHERE owner_id = ?`, alex); n != MaxNotesPerAccount-1 {
		t.Errorf("%d notes", n)
	}
	if n := e.countRows(`SELECT count(*) FROM a_notes_notebooks`); n != 0 {
		t.Errorf("%d notebooks made", n)
	}
	// One note fits.
	if res := e.imported(alex, "merge", zipOf(t, map[string]string{"a.md": "a"})); res.Added != 1 {
		t.Errorf("one note = %+v", res)
	}
}

// Zip bombs are refused before their entries are read; a body over the
// ceiling is refused by its length.
func TestImportRefusesBombs(t *testing.T) {
	e := newEnv(t)
	code := func(rec *httptest.ResponseRecorder) string {
		var out struct{ Error struct{ Code string } }
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.Error.Code
	}
	many := map[string]string{}
	for i := range maxZipEntries + 1 {
		many["n"+itoa64(int64(i))+".md"] = "x"
	}
	if rec := e.importZip(alex, "merge", zipOf(t, many)); rec.Code != http.StatusRequestEntityTooLarge || code(rec) != "import_too_large" {
		t.Errorf("many entries = %d %s", rec.Code, rec.Body)
	}
	var bomb bytes.Buffer
	zw := zip.NewWriter(&bomb)
	w, _ := zw.Create("bombe.md")
	_, _ = w.Write(make([]byte, 4<<20))
	_ = zw.Close()
	if rec := e.importZip(alex, "merge", bomb.Bytes()); rec.Code != http.StatusBadRequest || code(rec) != "import_invalid" {
		t.Errorf("extreme ratio = %d %s", rec.Code, rec.Body)
	}
	e.h.CallerID = alex
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/import/merge", strings.NewReader("x"))
	req.ContentLength = maxImportBody + 1
	rec := httptest.NewRecorder()
	e.api.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || code(rec) != "import_too_large" {
		t.Errorf("too long = %d %s", rec.Code, rec.Body)
	}
	// A note over 1 MiB is left out; the others come in.
	// Letters drawn by a fixed xorshift, so that the text does not pack
	// like a bomb.
	const alphabet = "abcdefghijklmnopqrstuvwxyz"
	large := make([]byte, MaxBody+1)
	x := uint32(2463534242)
	for i := range large {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		large[i] = alphabet[x%uint32(len(alphabet))]
	}
	res := e.imported(alex, "merge", zipOf(t, map[string]string{"Grande.md": string(large), "petite.md": "p"}))
	if res.Added != 1 || !slices.Equal(res.Skipped, []skippedJSON{{Name: "Grande", Reason: "too_large"}}) {
		t.Errorf("a large note = %+v", res)
	}
	if n := e.countRows(`SELECT count(*) FROM a_notes_notes`); n != 1 {
		t.Errorf("%d notes", n)
	}
}

// Two imports of one person at once: the second is refused (409); another
// person's import runs.
func TestImportOneAtATime(t *testing.T) {
	e := newEnv(t)
	pr, pw := io.Pipe()
	done := make(chan *httptest.ResponseRecorder)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/import/merge", pr)
	e.h.CallerID = alex // read by the handler before the body
	go func() {
		rec := httptest.NewRecorder()
		e.api.ServeHTTP(rec, req)
		done <- rec
	}()
	// The handler reads the body once the import is marked running: this
	// write returns then.
	if _, err := pw.Write([]byte("PK")); err != nil {
		t.Fatal(err)
	}
	if !e.a.importRunning(alex) {
		t.Fatal("the first import is not marked running")
	}
	rec := e.importZip(alex, "merge", zipOf(t, nil))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "import_running") {
		t.Errorf("a second import = %d %s", rec.Code, rec.Body)
	}
	if res := e.imported(camille, "merge", zipOf(t, map[string]string{"c.md": "c"})); res.Added != 1 {
		t.Errorf("Camille's import = %+v", res)
	}
	_ = pw.Close()
	if first := <-done; first.Code != http.StatusBadRequest {
		t.Errorf("the first import = %d %s", first.Code, first.Body)
	}
	if e.a.importRunning(alex) {
		t.Error("the import is still marked running")
	}
	e.imported(alex, "merge", zipOf(t, nil))
}

// Another person's export identities name nothing of Alex's: importing
// Camille's notes into Alex's adds them, and leaves Camille's alone.
func TestImportOthersIdentities(t *testing.T) {
	e := newEnv(t)
	cam := e.note(camille, `{"title":"De Camille","body":"texte"}`)
	b, _ := e.export(camille)
	if res := e.imported(alex, "merge", b); res.Added != 1 {
		t.Errorf("into Alex's = %+v", res)
	}
	mine := e.list(alex)
	if len(mine) != 1 || mine[0].ID == cam.ID {
		t.Fatalf("Alex's notes = %+v", mine)
	}
	// Alex's copy keeps Camille's identity: Alex's export names it so, and
	// Camille importing it finds her own note.
	_, files := e.export(alex)
	if !strings.Contains(files["De Camille.md"], `id: "`+cam.ID+`@orrby"`) {
		t.Errorf("Alex's export = %q", files)
	}
	b, _ = e.export(alex)
	if res := e.imported(camille, "merge", b); res.Unchanged != 1 || res.Added != 0 {
		t.Errorf("back into Camille's = %+v", res)
	}
}

func itoa64(i int64) string { return strconv.FormatInt(i, 10) }

// importRunning reports whether owner's import is marked running.
func (a *Addon) importRunning(owner addon.UserID) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.imports[owner]
}
