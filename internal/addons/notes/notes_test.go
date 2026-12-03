package notes

import (
	"bytes"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

func TestManifestAndMigrations(t *testing.T) {
	a := New()
	m := a.Manifest()
	if err := addon.Validate(m, a.Migrations()); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if m.Idle.Tasks != 0 || m.Idle.MemoryBytes != 0 {
		t.Errorf("Notes only answers requests: idle cost %+v", m.Idle)
	}
	db := open(t)
	rows, err := db.QueryContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE 'a\_notes\_%' ESCAPE '\'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	got := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got[name] = true
		if !m.Owns(name) {
			t.Errorf("table %q is not owned by the manifest", name)
		}
	}
	for _, tb := range m.Tables {
		if !got[tb.Name] {
			t.Errorf("manifest table %q is not created", tb.Name)
		}
	}
	if !got["a_notes_search_data"] {
		t.Error("the FTS5 shadow tables are missing")
	}
}

// May is the whole rule: the author, and only the author, for every
// action; an administrator gets nothing more; an unknown action nothing.
func TestMay(t *testing.T) {
	alexAcc := addon.Account{ID: alex}
	admin := addon.Account{ID: leo, IsAdmin: true}
	for _, act := range []Action{View, Edit, Delete, Link} {
		if !May(alexAcc, alex, act) {
			t.Errorf("the author may not %d", act)
		}
		if May(addon.Account{ID: camille}, alex, act) {
			t.Errorf("another account may %d", act)
		}
		if May(admin, alex, act) {
			t.Errorf("an administrator may %d on a note of another", act)
		}
		if May(addon.Account{}, 0, act) {
			t.Errorf("no account may %d on a note without owner", act)
		}
	}
	if May(alexAcc, alex, Action(0)) || May(alexAcc, alex, Link+1) {
		t.Error("an unknown action is allowed")
	}
}

// Every route that names an object of Alex answers Camille (and Léo, an
// administrator) with the 404 of an object that does not exist, byte for
// byte, and changes nothing.
func TestAnotherAccountNeverReachesANote(t *testing.T) {
	e := newEnv(t)
	nb := e.label(alex, "notebooks", "Travail")
	tag := e.label(alex, "tags", "urgent")
	n := e.note(alex, fmt.Sprintf(`{"title":"Réunion budget","body":"Ordre du jour : licornes","notebookId":%d,"tagIds":[%d]}`, nb, tag))
	e.must(alex, http.MethodPut, "/notes/"+n.ID+"/links/doc", "", http.StatusNoContent, nil)
	var links struct {
		Links []struct {
			LinkID int64 `json:"linkId"`
		} `json:"links"`
	}
	e.must(alex, http.MethodGet, "/notes/"+n.ID+"/links", "", http.StatusOK, &links)
	if len(links.Links) != 1 {
		t.Fatalf("Alex's links: %+v", links)
	}
	link := strconv.FormatInt(links.Links[0].LinkID, 10)
	own := e.note(camille, `{"title":"Courses"}`)
	const missingNote, missingLabel = "4242", "4242"

	type route struct{ method, path, body string }
	routes := func(note, nbID, tagID string) []route {
		return []route{
			{http.MethodGet, "/notes/" + note, ""},
			{http.MethodPatch, "/notes/" + note, `{"title":"pris"}`},
			{http.MethodDelete, "/notes/" + note, ""},
			{http.MethodGet, "/notes/" + note + "/links", ""},
			{http.MethodPut, "/notes/" + note + "/links/doc", ""},
			{http.MethodDelete, "/notes/" + note + "/links/" + link, ""},
			{http.MethodPatch, "/notebooks/" + nbID, `{"name":"pris"}`},
			{http.MethodDelete, "/notebooks/" + nbID, ""},
			{http.MethodPatch, "/tags/" + tagID, `{"name":"pris"}`},
			{http.MethodDelete, "/tags/" + tagID, ""},
			{http.MethodPost, "/notes", `{"notebookId":` + nbID + `}`},
			{http.MethodPost, "/notes", `{"tagIds":[` + tagID + `]}`},
			{http.MethodPatch, "/notes/" + own.ID, `{"notebookId":` + nbID + `}`},
			{http.MethodPatch, "/notes/" + own.ID, `{"tagIds":[` + tagID + `]}`},
		}
	}
	theirs := routes(n.ID, strconv.FormatInt(nb, 10), strconv.FormatInt(tag, 10))
	missing := routes(missingNote, missingLabel, missingLabel)
	for _, who := range []addon.UserID{camille, leo} {
		for i, r := range theirs {
			got := e.do(who, r.method, r.path, r.body)
			want := e.do(who, missing[i].method, missing[i].path, missing[i].body)
			if got.Code != http.StatusNotFound || want.Code != http.StatusNotFound ||
				!bytes.Equal(got.Body.Bytes(), want.Body.Bytes()) ||
				got.Header().Get("Content-Type") != want.Header().Get("Content-Type") {
				t.Errorf("%d: %s %s = %d %q, a missing object = %d %q", who, r.method, r.path,
					got.Code, got.Body, want.Code, want.Body)
			}
		}
	}

	// Nothing of Alex in Camille's lists, search, palette or links.
	var list apiList
	e.must(camille, http.MethodGet, "/notes", "", http.StatusOK, &list)
	if !slices.Equal(ids(list.Notes), []string{own.ID}) {
		t.Errorf("Camille's notes: %v", ids(list.Notes))
	}
	e.must(camille, http.MethodGet, "/notes?node=doc", "", http.StatusOK, &list)
	if len(list.Notes) != 0 {
		t.Errorf("Camille's notes linked to doc: %v", ids(list.Notes))
	}
	e.must(camille, http.MethodGet, "/notes?notebook="+strconv.FormatInt(nb, 10), "", http.StatusOK, &list)
	if len(list.Notes) != 0 {
		t.Errorf("Camille's notes in Alex's notebook: %v", ids(list.Notes))
	}
	e.must(camille, http.MethodGet, "/notes?tag="+strconv.FormatInt(tag, 10), "", http.StatusOK, &list)
	if len(list.Notes) != 0 {
		t.Errorf("Camille's notes with Alex's tag: %v", ids(list.Notes))
	}
	for _, kind := range []string{"notebooks", "tags"} {
		var labels map[string][]apiLabel
		e.must(camille, http.MethodGet, "/"+kind, "", http.StatusOK, &labels)
		if len(labels[kind]) != 0 {
			t.Errorf("Camille's %s: %+v", kind, labels)
		}
	}
	var found struct {
		Notes []apiNote `json:"notes"`
	}
	e.must(camille, http.MethodGet, "/search?q=licornes", "", http.StatusOK, &found)
	if len(found.Notes) != 0 {
		t.Errorf("Camille finds %v", ids(found.Notes))
	}
	if hits, err := e.a.Search(t.Context(), camille, "licornes", 10); err != nil || len(hits) != 0 {
		t.Errorf("palette search as Camille = %+v, %v", hits, err)
	}
	if objs, err := e.a.LinkedObjects(t.Context(), camille, []string{n.ID, own.ID}); err != nil || len(objs) != 1 ||
		objs[own.ID].Title != "Courses" {
		t.Errorf("LinkedObjects(Camille) = %+v, %v", objs, err)
	}

	// Alex's note is as it was, and Alex finds it.
	var after apiNote
	e.must(alex, http.MethodGet, "/notes/"+n.ID, "", http.StatusOK, &after)
	if after.Title != "Réunion budget" || after.NotebookID == nil || *after.NotebookID != nb ||
		!slices.Equal(after.TagIDs, []int64{tag}) {
		t.Errorf("Alex's note after Camille's tries: %+v", after)
	}
	e.must(alex, http.MethodGet, "/notes/"+n.ID+"/links", "", http.StatusOK, &links)
	if len(links.Links) != 1 {
		t.Errorf("Alex's links after Camille's tries: %+v", links)
	}
	if hits, err := e.a.Search(t.Context(), alex, "licorne", 10); err != nil || len(hits) != 1 ||
		hits[0].Path != "/a/notes/"+n.ID || hits[0].Title != "Réunion budget" {
		t.Errorf("palette search as Alex = %+v, %v", hits, err)
	}
	if objs, err := e.a.LinkedObjects(t.Context(), alex, []string{n.ID, own.ID, "x"}); err != nil || len(objs) != 1 ||
		objs[n.ID].Title != "Réunion budget" || objs[n.ID].Detail != "Travail" || !objs[n.ID].Mine {
		t.Errorf("LinkedObjects(Alex) = %+v, %v", objs, err)
	}
	// A node Alex cannot read cannot be linked, nor listed by.
	e.must(camille, http.MethodPut, "/notes/"+own.ID+"/links/secret", "", http.StatusNotFound, nil)
	e.must(camille, http.MethodGet, "/notes?node=secret", "", http.StatusNotFound, nil)
}

// The search index follows every creation, change and deletion.
func TestSearchIndexFollowsChanges(t *testing.T) {
	e := newEnv(t)
	find := func(q string) []string {
		t.Helper()
		var out struct {
			Notes []apiNote `json:"notes"`
		}
		e.must(alex, http.MethodGet, "/search?q="+q, "", http.StatusOK, &out)
		return ids(out.Notes)
	}
	n := e.note(alex, `{"title":"Vacances","body":"Réserver le gîte à Étretat"}`)
	if got := find("etretat"); !slices.Equal(got, []string{n.ID}) {
		t.Errorf("after create, etretat finds %v", got)
	}
	if got := find("vacan"); !slices.Equal(got, []string{n.ID}) {
		t.Errorf("a prefix of the title finds %v", got)
	}
	e.must(alex, http.MethodPatch, "/notes/"+n.ID, `{"title":"Congés","body":"Train pour Biarritz"}`, http.StatusOK, nil)
	for _, gone := range []string{"etretat", "vacances"} {
		if got := find(gone); len(got) != 0 {
			t.Errorf("after update, %s still finds %v", gone, got)
		}
	}
	for _, now := range []string{"biarritz", "conges"} {
		if got := find(now); !slices.Equal(got, []string{n.ID}) {
			t.Errorf("after update, %s finds %v", now, got)
		}
	}
	// Pinning is not an edit of the text: the index stays right.
	e.must(alex, http.MethodPatch, "/notes/"+n.ID, `{"pinned":true}`, http.StatusOK, nil)
	if got := find("biarritz"); !slices.Equal(got, []string{n.ID}) {
		t.Errorf("after pinning, biarritz finds %v", got)
	}
	e.must(alex, http.MethodDelete, "/notes/"+n.ID, "", http.StatusNoContent, nil)
	if got := find("biarritz"); len(got) != 0 {
		t.Errorf("after delete, biarritz finds %v", got)
	}
	if _, err := e.db.ExecContext(t.Context(), `INSERT INTO a_notes_search (a_notes_search, rank) VALUES ('integrity-check', 1)`); err != nil {
		t.Errorf("FTS integrity-check against the notes: %v", err)
	}
	if n := e.countRows(`SELECT count(*) FROM a_notes_search WHERE a_notes_search MATCH 'biarritz OR conges'`); n != 0 {
		t.Errorf("%d index rows left for a deleted note", n)
	}
}

// What people type is never FTS5 syntax: quotes, *, NEAR, -, operators,
// parentheses and columns answer 200, never 500.
func TestSearchWithFTSSyntax(t *testing.T) {
	e := newEnv(t)
	n := e.note(alex, `{"title":"near \"quotes\" -dash","body":"a *star* (paren) NEAR AND OR NOT title:x ^caret"}`)
	for _, q := range []string{
		`"`, `""`, `"quotes`, `*`, `**`, `-`, `-dash`, `a -b`, `NEAR`, `NEAR(a b)`, `NEAR/2`, `AND`, `OR NOT`,
		`(`, `)`, `^caret`, `title:x`, `body:`, `{title}`, `'`, `\`, `%`, `_`, `a"b`, `star*`, `+`, `é`, `😀`,
		"\x00", strings.Repeat("a ", 100), `col:"x" OR "y"`,
	} {
		rec := e.do(alex, http.MethodGet, "/search?q="+urlQuery(q), "")
		if rec.Code != http.StatusOK {
			t.Errorf("search %q = %d %s", q, rec.Code, rec.Body)
		}
		if _, err := e.a.Search(t.Context(), alex, q, 5); err != nil {
			t.Errorf("palette search %q: %v", q, err)
		}
	}
	for _, q := range []string{`"quotes"`, `NEAR`, `-dash`, `star*`, `(paren)`, `title:x`, `^caret`} {
		var out struct {
			Notes []apiNote `json:"notes"`
		}
		e.must(alex, http.MethodGet, "/search?q="+urlQuery(q), "", http.StatusOK, &out)
		if !slices.Equal(ids(out.Notes), []string{n.ID}) {
			t.Errorf("search %q finds %v, want the note", q, ids(out.Notes))
		}
	}
	if q := matchQuery(`a"b NEAR(c) -d*`); q != `"a"* AND "b"* AND "NEAR"* AND "c"* AND "d"*` {
		t.Errorf("matchQuery = %s", q)
	}
	e.must(alex, http.MethodGet, "/search?q="+strings.Repeat("a", maxQuery+1), "", http.StatusBadRequest, nil)
}

func urlQuery(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

// A body of 1 MiB is taken, one byte more is refused (413), on creation and
// on change.
func TestBodyLimit(t *testing.T) {
	e := newEnv(t)
	full := strings.Repeat("é", MaxBody/2) // 2 bytes each: exactly 1 MiB
	n := e.note(alex, `{"body":"`+full+`"}`)
	if n.Body == nil || len(*n.Body) != MaxBody {
		t.Fatalf("1 MiB body: got %d bytes", len(*n.Body))
	}
	if rec := e.do(alex, http.MethodPost, "/notes", `{"body":"`+full+`x"}`); rec.Code != http.StatusRequestEntityTooLarge ||
		!strings.Contains(rec.Body.String(), "notes_body_too_large") {
		t.Errorf("1 MiB + 1 byte on create = %d %s", rec.Code, rec.Body)
	}
	small := e.note(alex, `{"body":"court"}`)
	if rec := e.do(alex, http.MethodPatch, "/notes/"+small.ID, `{"body":"`+full+`x"}`); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("1 MiB + 1 byte on update = %d %s", rec.Code, rec.Body)
	}
	e.must(alex, http.MethodPatch, "/notes/"+small.ID, `{"body":"`+full+`"}`, http.StatusOK, nil)
	// Escaped in JSON, 1 MiB of control characters still fits the request.
	e.must(alex, http.MethodPost, "/notes", `{"body":"`+strings.Repeat(`\u0001`, MaxBody)+`"}`, http.StatusCreated, nil)
	if rec := e.do(alex, http.MethodPost, "/notes", `{"body":"`+strings.Repeat(`\u0001`, MaxBody+1)+`"}`); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("1 MiB + 1 escaped = %d", rec.Code)
	}
	// The database refuses it too, whatever the route does.
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_notes_notes SET body = ? WHERE id = ?`, full+"x", n.ID); err == nil {
		t.Error("the database took a body over 1 MiB")
	}
}

// LinkedObjects asks the database once, whatever the number of ids (the
// ids of every account's links to a file).
func TestLinkedObjectsIsOneQuery(t *testing.T) {
	e := newEnv(t)
	var mine []string
	for i := range 3 {
		mine = append(mine, e.note(alex, fmt.Sprintf(`{"title":"n%d"}`, i)).ID)
	}
	other := e.note(camille, `{"title":"autre"}`).ID
	for _, size := range []int{1, 4, 999, 5000} {
		objects := append([]string{other, "pas-un-id", "-3"}, mine...)
		for i := len(objects); i < size; i++ {
			objects = append(objects, strconv.Itoa(1_000_000+i))
		}
		before := queryCount.Load()
		got, err := e.a.LinkedObjects(t.Context(), alex, objects)
		if n := queryCount.Load() - before; n != 1 {
			t.Errorf("%d ids: %d queries, want 1", len(objects), n)
		}
		if err != nil || len(got) != 3 {
			t.Errorf("%d ids: %d objects, %v", len(objects), len(got), err)
		}
	}
}

// Sorts, pins first, filters and a cursor that walks every note once.
func TestListSortFiltersAndCursor(t *testing.T) {
	e := newEnv(t)
	nb := e.label(alex, "notebooks", "Maison")
	tag := e.label(alex, "tags", "à faire")
	titles := []string{"banane", "Abricot", "cerise", "Datte", "élan"}
	made := map[string]string{}
	for i, title := range titles {
		e.tick()
		body := fmt.Sprintf(`{"title":%q`, title)
		if i%2 == 0 {
			body += fmt.Sprintf(`,"notebookId":%d,"tagIds":[%d]`, nb, tag)
		}
		made[title] = e.note(alex, body+"}").ID
	}
	e.tick()
	e.must(alex, http.MethodPatch, "/notes/"+made["cerise"], `{"pinned":true}`, http.StatusOK, nil)
	e.must(alex, http.MethodPut, "/notes/"+made["Datte"]+"/links/dir", "", http.StatusNoContent, nil)

	walk := func(query string) []string {
		t.Helper()
		var out []string
		cur := ""
		for range 10 {
			var page apiList
			e.must(alex, http.MethodGet, "/notes?limit=2"+query+cur, "", http.StatusOK, &page)
			for _, n := range page.Notes {
				out = append(out, n.Title)
			}
			if page.NextCursor == nil {
				return out
			}
			cur = "&cursor=" + *page.NextCursor
		}
		t.Fatal("the cursor does not end")
		return nil
	}
	for _, c := range []struct {
		query string
		want  []string
	}{
		{"", []string{"cerise", "élan", "Datte", "Abricot", "banane"}},
		{"&sort=created&order=asc", []string{"cerise", "banane", "Abricot", "Datte", "élan"}},
		{"&sort=title", []string{"cerise", "Abricot", "banane", "Datte", "élan"}},
		{"&sort=title&order=desc", []string{"cerise", "élan", "Datte", "banane", "Abricot"}},
		{"&notebook=" + strconv.FormatInt(nb, 10), []string{"cerise", "élan", "banane"}},
		{"&notebook=none&sort=title", []string{"Abricot", "Datte"}},
		{"&tag=" + strconv.FormatInt(tag, 10) + "&sort=title", []string{"cerise", "banane", "élan"}},
		{"&node=dir", []string{"Datte"}},
	} {
		if got := walk(c.query); !slices.Equal(got, c.want) {
			t.Errorf("GET /notes?%s = %v, want %v", c.query, got, c.want)
		}
	}
	for _, bad := range []string{"sort=size", "order=up", "limit=0", "limit=101", "notebook=x", "tag=-1", "cursor=zz"} {
		e.must(alex, http.MethodGet, "/notes?"+bad, "", http.StatusBadRequest, nil)
	}
	// A cursor of another sort is refused.
	var page apiList
	e.must(alex, http.MethodGet, "/notes?limit=1", "", http.StatusOK, &page)
	e.must(alex, http.MethodGet, "/notes?sort=title&cursor="+*page.NextCursor, "", http.StatusBadRequest, nil)
	e.must(alex, http.MethodGet, "/notes?node=nope", "", http.StatusNotFound, nil)
}

// Notebooks and tags: names unique per account (case ignored), a deleted
// notebook keeps its notes, a deleted tag leaves its notes; null clears.
func TestNotebooksAndTags(t *testing.T) {
	e := newEnv(t)
	nb := e.label(alex, "notebooks", "Travail")
	e.must(alex, http.MethodPost, "/notebooks", `{"name":"travail"}`, http.StatusConflict, nil)
	e.label(camille, "notebooks", "Travail") // another account's names do not count
	other := e.label(alex, "notebooks", "Perso")
	e.must(alex, http.MethodPatch, "/notebooks/"+strconv.FormatInt(other, 10), `{"name":"TRAVAIL"}`, http.StatusConflict, nil)
	e.must(alex, http.MethodPatch, "/notebooks/"+strconv.FormatInt(nb, 10), `{"name":"Travail 2026"}`, http.StatusOK, nil)
	for _, body := range []string{`{"name":""}`, `{"name":"   "}`, `{"name":"a\u0007b"}`, `{"name":"` + strings.Repeat("x", 101) + `"}`} {
		e.must(alex, http.MethodPost, "/notebooks", body, http.StatusUnprocessableEntity, nil)
	}
	e.must(alex, http.MethodPost, "/tags", `{"name":"`+strings.Repeat("x", 51)+`"}`, http.StatusUnprocessableEntity, nil)
	e.must(alex, http.MethodPost, "/notebooks", `{"name":"x","extra":1}`, http.StatusBadRequest, nil)

	tag := e.label(alex, "tags", "idée")
	n := e.note(alex, fmt.Sprintf(`{"title":"t","notebookId":%d,"tagIds":[%d,%d]}`, nb, tag, tag))
	if !slices.Equal(n.TagIDs, []int64{tag}) {
		t.Errorf("tags of a new note: %v", n.TagIDs)
	}
	var labels map[string][]apiLabel
	e.must(alex, http.MethodGet, "/notebooks", "", http.StatusOK, &labels)
	if len(labels["notebooks"]) != 2 || labels["notebooks"][1].Name != "Travail 2026" || labels["notebooks"][1].Notes != 1 {
		t.Errorf("notebooks: %+v", labels)
	}
	var got apiNote
	e.must(alex, http.MethodPatch, "/notes/"+n.ID, `{"notebookId":null}`, http.StatusOK, &got)
	if got.NotebookID != nil || !slices.Equal(got.TagIDs, []int64{tag}) || got.Title != "t" {
		t.Errorf("after notebookId null: %+v", got)
	}
	e.must(alex, http.MethodPatch, "/notes/"+n.ID, fmt.Sprintf(`{"notebookId":%d}`, nb), http.StatusOK, nil)
	e.must(alex, http.MethodDelete, "/notebooks/"+strconv.FormatInt(nb, 10), "", http.StatusNoContent, nil)
	e.must(alex, http.MethodDelete, "/tags/"+strconv.FormatInt(tag, 10), "", http.StatusNoContent, nil)
	e.must(alex, http.MethodGet, "/notes/"+n.ID, "", http.StatusOK, &got)
	if got.NotebookID != nil || len(got.TagIDs) != 0 {
		t.Errorf("a note after its notebook and tag were deleted: %+v", got)
	}
	e.must(alex, http.MethodPatch, "/notes/"+n.ID, `{"title":"`+strings.Repeat("x", maxTitle+1)+`"}`, http.StatusUnprocessableEntity, nil)
	e.must(alex, http.MethodPatch, "/notes/"+n.ID, `{"tagIds":[0]}`, http.StatusUnprocessableEntity, nil)
	e.must(alex, http.MethodGet, "/nope", "", http.StatusNotFound, nil)
}

// Deleting an account deletes its notes, notebooks, tags and their index
// rows (ON DELETE CASCADE), and nothing of the others.
func TestDeletedAccountTakesItsNotes(t *testing.T) {
	e := newEnv(t)
	nb := e.label(alex, "notebooks", "Travail")
	tag := e.label(alex, "tags", "urgent")
	e.note(alex, fmt.Sprintf(`{"title":"Alex","body":"girafe","notebookId":%d,"tagIds":[%d]}`, nb, tag))
	keep := e.note(camille, `{"title":"Camille","body":"girafe"}`)
	if _, err := e.db.ExecContext(t.Context(), `DELETE FROM users WHERE id = ?`, int64(alex)); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"a_notes_notes", "a_notes_notebooks", "a_notes_tags"} {
		if n := e.countRows(`SELECT count(*) FROM `+table+` WHERE owner_id = ?`, int64(alex)); n != 0 {
			t.Errorf("%d rows of the deleted account left in %s", n, table)
		}
	}
	if n := e.countRows(`SELECT count(*) FROM a_notes_note_tags`); n != 0 {
		t.Errorf("%d note tags left", n)
	}
	if n := e.countRows(`SELECT count(*) FROM a_notes_search WHERE a_notes_search MATCH 'girafe'`); n != 1 {
		t.Errorf("%d index rows for girafe, want Camille's only", n)
	}
	if _, err := e.db.ExecContext(t.Context(), `INSERT INTO a_notes_search (a_notes_search, rank) VALUES ('integrity-check', 1)`); err != nil {
		t.Errorf("FTS integrity-check after the account was deleted: %v", err)
	}
	if hits, err := e.a.Search(t.Context(), camille, "girafe", 5); err != nil || len(hits) != 1 || hits[0].ObjectID != keep.ID {
		t.Errorf("Camille's search after: %+v, %v", hits, err)
	}
	counts, err := impact(t.Context(), e.db)
	if err != nil || len(counts) != 3 || counts[0].N != 1 || counts[1].N != 0 || counts[2].N != 0 {
		t.Errorf("impact = %+v, %v", counts, err)
	}
}

// A deleted note takes its links; a link id of another note is left alone.
func TestDeleteNoteAndUnlink(t *testing.T) {
	e := newEnv(t)
	a := e.note(alex, `{"title":"a"}`)
	b := e.note(alex, `{"title":"b"}`)
	e.must(alex, http.MethodPut, "/notes/"+a.ID+"/links/doc", "", http.StatusNoContent, nil)
	e.must(alex, http.MethodPut, "/notes/"+a.ID+"/links/doc", "", http.StatusNoContent, nil) // twice: no-op
	e.must(alex, http.MethodPut, "/notes/"+b.ID+"/links/dir", "", http.StatusNoContent, nil)
	linksOf := func(id string) []int64 {
		var out struct {
			Links []struct {
				LinkID int64   `json:"linkId"`
				State  string  `json:"state"`
				Path   *string `json:"path"`
			} `json:"links"`
		}
		e.must(alex, http.MethodGet, "/notes/"+id+"/links", "", http.StatusOK, &out)
		var got []int64
		for _, l := range out.Links {
			got = append(got, l.LinkID)
			if l.State != "live" || l.Path == nil {
				t.Errorf("link %+v", l)
			}
		}
		return got
	}
	la, lb := linksOf(a.ID), linksOf(b.ID)
	if len(la) != 1 || len(lb) != 1 {
		t.Fatalf("links: %v %v", la, lb)
	}
	// b's link id through a: nothing happens.
	e.must(alex, http.MethodDelete, fmt.Sprintf("/notes/%s/links/%d", a.ID, lb[0]), "", http.StatusNoContent, nil)
	if len(linksOf(b.ID)) != 1 {
		t.Error("a link of another note was removed")
	}
	e.must(alex, http.MethodDelete, "/notes/"+a.ID+"/links/x", "", http.StatusNotFound, nil)
	e.must(alex, http.MethodDelete, "/notes/"+b.ID, "", http.StatusNoContent, nil)
	if ids, err := e.h.Links().OfNode(t.Context(), alex, "dir"); err != nil || len(ids) != 0 {
		t.Errorf("links of a deleted note: %v, %v", ids, err)
	}
	if ids, err := e.h.Links().OfNode(t.Context(), alex, "doc"); err != nil || !slices.Equal(ids, []string{a.ID}) {
		t.Errorf("links of the other note: %v, %v", ids, err)
	}
}

// The list carries each note's linked folders, so the screen groups by folder
// without a request per note: folders only (not files), a trashed one marked,
// and an empty list (not a missing field) for a note linked to none.
func TestListCarriesTheLinkedFolders(t *testing.T) {
	e := newEnv(t)
	e.tick()
	plain := e.note(alex, `{"title":"plain"}`).ID
	e.tick()
	linked := e.note(alex, `{"title":"linked"}`).ID
	e.must(alex, http.MethodPut, "/notes/"+linked+"/links/dir", "", http.StatusNoContent, nil)
	e.must(alex, http.MethodPut, "/notes/"+linked+"/links/doc", "", http.StatusNoContent, nil)

	folders := func(as addon.UserID, id string) string {
		t.Helper()
		var list apiList
		e.must(as, http.MethodGet, "/notes", "", http.StatusOK, &list)
		for _, n := range list.Notes {
			if n.ID != id {
				continue
			}
			if n.LinkedFolders == nil {
				t.Fatalf("note %s has no linkedFolders field", id)
			}
			var out []string
			for _, f := range *n.LinkedFolders {
				out = append(out, fmt.Sprintf("%s:%s:%v", f.NodeID, f.Name, f.Trashed))
			}
			return strings.Join(out, ",")
		}
		t.Fatalf("note %s not in the list", id)
		return ""
	}
	if got := folders(alex, plain); got != "" {
		t.Errorf("a note linked to nothing: %q", got)
	}
	if got := folders(alex, linked); got != "dir:Projets:false" {
		t.Errorf("the file is not a folder, got %q", got)
	}
	dir := e.h.Files["dir"]
	dir.Trashed = true
	e.h.Files["dir"] = dir
	if got := folders(alex, linked); got != "dir:Projets:true" {
		t.Errorf("a folder in the trash is marked, got %q", got)
	}
	// The single note stays without the field.
	var one apiNote
	e.must(alex, http.MethodGet, "/notes/"+linked, "", http.StatusOK, &one)
	if one.LinkedFolders != nil {
		t.Errorf("GET /notes/{id} carries linkedFolders: %+v", one.LinkedFolders)
	}
}

// A link whose folder is gone or that the caller may not see never shows a
// name or a path in the list, whatever the host put in the node.
func TestLinkedFoldersLeaveOutWhatIsNotThere(t *testing.T) {
	got := linkedFolders([]addon.LinkedNode{
		{LinkID: 1, State: addon.LinkLive, NodeID: "a", Name: "A", IsDir: true},
		{LinkID: 2, State: addon.LinkUnavailable, NodeID: "b", Name: "secret", IsDir: true},
		{LinkID: 3, State: addon.LinkGone, NodeID: "c", Name: "gone", IsDir: true},
		{LinkID: 4, State: addon.LinkTrashed, NodeID: "d", Name: "D", IsDir: true},
		{LinkID: 5, State: addon.LinkLive, NodeID: "e", Name: "file", IsDir: false},
	})
	if len(got) != 2 || got[0].NodeID != "a" || got[1].NodeID != "d" || !got[1].Trashed {
		t.Errorf("linkedFolders = %+v, want the live folder a and the trashed folder d", got)
	}
}
