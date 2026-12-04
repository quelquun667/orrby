package notes

import (
	"errors"
	"net/http"
	"testing"
)

// Deleting a note and its links is one transaction: when the core cannot
// remove the links, the note stays (500, nothing lost) and can be deleted
// again; no link is left under the id of a note that is gone.
func TestDeleteNoteIsOneTransactionWithItsLinks(t *testing.T) {
	e := newEnv(t)
	n := e.note(alex, `{"title":"avec un lien"}`)
	e.must(alex, http.MethodPut, "/notes/"+n.ID+"/links/doc", "", http.StatusNoContent, nil)
	links := func() int {
		got, err := e.h.Links().OfObject(t.Context(), alex, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	if links() != 1 {
		t.Fatalf("links before = %d, want 1", links())
	}

	e.h.UnlinkErr = errors.New("core unavailable")
	e.must(alex, http.MethodDelete, "/notes/"+n.ID, "", http.StatusInternalServerError, nil)
	e.must(alex, http.MethodGet, "/notes/"+n.ID, "", http.StatusOK, nil)
	if links() != 1 {
		t.Errorf("links after the failed delete = %d, want 1", links())
	}

	e.h.UnlinkErr = nil
	e.must(alex, http.MethodDelete, "/notes/"+n.ID, "", http.StatusNoContent, nil)
	e.must(alex, http.MethodGet, "/notes/"+n.ID, "", http.StatusNotFound, nil)
	if links() != 0 {
		t.Errorf("links after the delete = %d, want 0", links())
	}
}

// A replace that fails after the old notes were removed rolls everything
// back, their links too: the note keeps its link, and a replace that then
// succeeds removes it with the note.
func TestFailedReplaceKeepsTheLinks(t *testing.T) {
	e := newEnv(t)
	n := e.note(alex, `{"title":"avec un lien"}`)
	e.must(alex, http.MethodPut, "/notes/"+n.ID+"/links/doc", "", http.StatusNoContent, nil)
	links := func() int {
		got, err := e.h.Links().OfObject(t.Context(), alex, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	// The new note is written after the old ones and their links are gone.
	if _, err := e.db.ExecContext(t.Context(), `CREATE TRIGGER fail_replace BEFORE INSERT ON a_notes_notes
		BEGIN SELECT RAISE(ABORT, 'written'); END`); err != nil {
		t.Fatal(err)
	}
	body := zipOf(t, map[string]string{"Nouvelle.md": "nouveau texte"})
	if rec := e.importZip(alex, "replace", body); rec.Code != http.StatusInternalServerError {
		t.Fatalf("failed replace = %d %s, want 500", rec.Code, rec.Body)
	}
	e.must(alex, http.MethodGet, "/notes/"+n.ID, "", http.StatusOK, nil)
	if got := links(); got != 1 {
		t.Errorf("links after the failed replace = %d, want 1", got)
	}

	if _, err := e.db.ExecContext(t.Context(), `DROP TRIGGER fail_replace`); err != nil {
		t.Fatal(err)
	}
	if res := e.imported(alex, "replace", body); res.Added != 1 {
		t.Fatalf("replace = %+v", res)
	}
	if got := links(); got != 0 {
		t.Errorf("links after the replace = %d, want 0", got)
	}
}
