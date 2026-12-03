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
