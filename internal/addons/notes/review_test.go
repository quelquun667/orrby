package notes

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// A title, a notebook or a tag with an invisible format character is
// refused, as a file name is: U+202E would make it read backwards and a
// zero-width space would make two names look the same. The joiners of
// emoji stay allowed, and the text of a note keeps any of them.
func TestTitlesAndNamesRefuseHiddenFormatCharacters(t *testing.T) {
	e := newEnv(t)
	for _, s := range []string{"facture\u202Etxt.exe", "a\u2066b\u2069", "Tra\u200Bvail", "\u200Fx", "a\u00ADb", "\uFEFFx"} {
		q := strconv.Quote(s)
		e.must(alex, http.MethodPost, "/notes", `{"title":`+q+`}`, http.StatusUnprocessableEntity, nil)
		e.must(alex, http.MethodPost, "/notebooks", `{"name":`+q+`}`, http.StatusUnprocessableEntity, nil)
		e.must(alex, http.MethodPost, "/tags", `{"name":`+q+`}`, http.StatusUnprocessableEntity, nil)
	}
	n := e.note(alex, `{"title":"Famille \u200D","body":"texte \u202E à l'envers"}`)
	e.must(alex, http.MethodPatch, "/notes/"+n.ID, `{"title":"x\u202Ey"}`, http.StatusUnprocessableEntity, nil)
	nb := e.label(alex, "notebooks", "Travail")
	e.must(alex, http.MethodPatch, "/notebooks/"+strconv.FormatInt(nb, 10), `{"name":"Tra\u200Bvail"}`, http.StatusUnprocessableEntity, nil)
	e.label(alex, "tags", "👨\u200D👩\u200D👧")
}

// A note of another account costs its 404 the one query a missing note
// costs, on every route that names a note: its text (up to 1 MiB) and its
// tags are not read first, so the time of the answer tells neither that it
// exists nor how long it is.
func TestAnotherAccountsNoteCostsWhatAMissingOneCosts(t *testing.T) {
	e := newEnv(t)
	tag := e.label(alex, "tags", "privé")
	big := e.note(alex, `{"title":"journal","body":"`+strings.Repeat("x", MaxBody)+`","tagIds":[`+strconv.FormatInt(tag, 10)+`]}`)
	routes := []struct{ method, path, body string }{
		{http.MethodGet, "/notes/%s", ""},
		{http.MethodPatch, "/notes/%s", `{"pinned":true}`},
		{http.MethodDelete, "/notes/%s", ""},
		{http.MethodGet, "/notes/%s/links", ""},
		{http.MethodPut, "/notes/%s/links/doc", ""},
		{http.MethodDelete, "/notes/%s/links/1", ""},
	}
	for _, r := range routes {
		var costs [2]int64
		var answers [2]string
		for i, id := range []string{big.ID, "4503599627370495"} {
			before := queryCount.Load()
			rec := e.do(camille, r.method, fmt.Sprintf(r.path, id), r.body)
			costs[i], answers[i] = queryCount.Load()-before, rec.Body.String()
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s %s = %d, want 404", r.method, fmt.Sprintf(r.path, id), rec.Code)
			}
		}
		if costs[0] != costs[1] || answers[0] != answers[1] {
			t.Errorf("%s %s: %d queries and %q for another's note, %d and %q for a missing one",
				r.method, r.path, costs[0], answers[0], costs[1], answers[1])
		}
	}
}
