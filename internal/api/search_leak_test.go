package api

// Tests of what the search must not give away (#121): the cursor, the cost
// bound, the query characters and the child counts.

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"
)

// A full page has a cursor and a short one has none, whatever hidden names,
// trashed names or names of other accounts follow: the cursor must not tell
// them apart from a world without them. Each hidden case goes with a
// witness, a query of the same shape with nothing after it.
func TestSearchCursorShowsNothingHidden(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	a := f.alexSpace
	f.addNode("c-hid", a, "", "ecolehid", false)
	f.addNode("c-hid-x", 700, "t-hidden", "ecolehid secret", false) // a hidden folder of Team
	f.addNode("c-wit", a, "", "ecolewit", false)
	f.addNode("c-tr", a, "", "ecoletr", false)
	f.addNode("c-tr-x", a, "", "ecoletr-old", false)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'c-tr-x'`)
	f.addNode("c-zq", a, "", "zq", false)
	f.addNode("c-zq-x", f.adminSpace, "", "zq paie bob", false) // another account's space, 2 characters
	f.addNode("c-xq", a, "", "xq", false)
	for _, c := range [][2]string{{"ecolehid", "ecolewit"}, {"ecoletr", "ecolewit"}, {"zq", "xq"}} {
		q, witness := c[0], c[1]
		got, wit := f.search(f.alexC, q, "limit=1"), f.search(f.alexC, witness, "limit=1")
		if len(got.Files) != 1 || len(wit.Files) != 1 {
			t.Fatalf("%q: %d files, witness %q: %d", q, len(got.Files), witness, len(wit.Files))
		}
		if (got.NextCursor == nil) != (wit.NextCursor == nil) {
			t.Errorf("%q: nextCursor set = %v, witness %q: %v", q, got.NextCursor != nil, witness, wit.NextCursor != nil)
		}
		if got.NextCursor != nil {
			if next := f.search(f.alexC, q, "limit=1", "cursor="+*got.NextCursor); len(next.Files) != 0 || next.NextCursor != nil {
				t.Errorf("%q: page 2 = %q, cursor %v; want an empty last page", q, placedNames(next.Files), next.NextCursor)
			}
		}
		if page := f.search(f.alexC, q); page.NextCursor != nil || len(page.Files) != 1 {
			t.Errorf("%q: a short page has a cursor (%v) or %d files", q, page.NextCursor != nil, len(page.Files))
		}
	}
}

// The candidates of a source are those of the spaces the caller reaches and
// not in the trash, in 2 characters as in 3 or more: the cost bound must
// count only them.
func TestSearchSourcesReadOnlyTheCallersCandidates(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	spaces := []int64{f.alexSpace, 700, f.mountedSpace}
	fts, err := newFTSSource(f.db, "ecole", spaces)
	if err != nil {
		t.Fatal(err)
	}
	scan, err := newScanSource(f.db, "ec", spaces)
	if err != nil {
		t.Fatal(err)
	}
	for name, src := range map[string]searchSource{"fts": fts, "scan": scan} {
		cands, done, err := src.next(t.Context(), searchPos{}, 100)
		if err != nil || !done {
			t.Fatalf("%s: done %v, err %v", name, done, err)
		}
		var ids []string
		for _, c := range cands {
			ids = append(ids, c.nodeID)
		}
		for _, bad := range []string{"f-trash", "d-trash", "f-in-trash", "f-admin"} {
			if slices.Contains(ids, bad) {
				t.Errorf("%s: %s is a candidate", name, bad)
			}
		}
		if !slices.Contains(ids, "f-exact") || !slices.Contains(ids, "t-hidden-f") {
			t.Errorf("%s: candidates %q miss a name of the caller's spaces", name, ids)
		}
	}
}

// The names of another account, however many, do not use up the bound: a
// page that is not full is not cut short for them, in 2 characters or more.
func TestSearchOthersDoNotUseUpTheBound(t *testing.T) {
	if testing.Short() {
		t.Skip("5,010 rows of another space: the long-tests job runs it")
	}
	t.Parallel()
	f := searchWorld(t)
	tx, err := f.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range searchCandidateMax + 10 {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO nodes (id, space_id, name, is_dir) VALUES (?, ?, ?, 0)`,
			fmt.Sprintf("o%d", i), f.adminSpace, fmt.Sprintf("zzqq %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	f.addNode("f-last", f.alexSpace, "", "zzqq last", false)
	for _, q := range []string{"zz", "zzqq"} {
		page := f.search(f.alexC, q)
		if !slices.Equal(placedNames(page.Files), []string{"zzqq last"}) || page.NextCursor != nil {
			t.Errorf("%q: files %q, cursor %v; want one file and no cursor", q, placedNames(page.Files), page.NextCursor)
		}
	}
}

// A cursor is sealed: it shows no position, and works only for the account
// and the query it was given for.
func TestSearchCursorIsSealed(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	page := f.search(f.alexC, "ecole", "limit=1")
	if page.NextCursor == nil {
		t.Fatal("no cursor")
	}
	c := *page.NextCursor
	if searchCursorRE.MatchString(c) {
		t.Errorf("cursor %q shows a position", c)
	}
	if next := f.search(f.alexC, "ecole", "limit=1", "cursor="+c); len(next.Files)+len(next.Folders) != 1 {
		t.Errorf("the sealed cursor does not lead to the next page: %+v", next)
	}
	type try struct {
		q      string
		cookie *http.Cookie
		cursor string
	}
	for name, tr := range map[string]try{
		"another query":   {"ecoles", f.alexC, c},
		"another account": {"ecole", f.adminC, c},
		"tampered":        {"ecole", f.alexC, c[:len(c)-2] + "AA"},
		"truncated":       {"ecole", f.alexC, c[:8]},
		"a plain one":     {"ecole", f.alexC, "0.19"},
	} {
		rec := f.do(http.MethodGet, "/api/v1/search?q="+tr.q+"&cursor="+tr.cursor, nil, withCookie(tr.cookie))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, rec.Code)
		}
	}
}

// What an FTS5 query would take for syntax is only text: a quote, an
// operator, a column filter or a wildcard find the name that holds them and
// never fail.
func TestSearchQueryCharactersAreLiteral(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	names := map[string]string{`a"b`: `a"b c`, "col:val": "col:val.txt", "near(": "near(1 2).txt", "^top": "^top", "a*b": "a*b", `x" or "y`: `x" or "y`, "ecole or secret": "ecole or secret"}
	for q, n := range names {
		f.addNode("q-"+q, f.alexSpace, "", n, false)
	}
	for q, want := range names {
		got := placedNames(f.search(f.alexC, q).Files)
		if q == "ecole or secret" {
			if !slices.Equal(got, []string{want}) {
				t.Errorf("%q finds %q, want only %q (no OR)", q, got, want)
			}
			continue
		}
		if !slices.Contains(got, want) {
			t.Errorf("%q does not find %q: %q", q, want, got)
		}
	}
	for _, q := range []string{`"`, `""`, "**", "::", "^^", "nodes_name_fts:ecole", "{name}:ecole", "-ecole", "ecole\" OR \"secret", "%%", "__"} {
		if rec := f.do(http.MethodGet, "/api/v1/search?q="+url.QueryEscape(q), nil, withCookie(f.alexC)); rec.Code != http.StatusOK && rec.Code != http.StatusBadRequest {
			t.Errorf("%q: status %d", q, rec.Code)
		}
	}
}

// A control character is refused (an FTS5 phrase is cut at a NUL).
func TestSearchRefusesControlCharacters(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	for _, q := range []string{"\x00ecole", "eco\x00le", "ecole\x00", "eco\tle", "eco\nle", "ec\x7f"} {
		wantError(t, f.do(http.MethodGet, "/api/v1/search?q="+url.QueryEscape(q), nil, withCookie(f.alexC)),
			http.StatusBadRequest, "bad_request")
	}
}

// The child count of a folder found is what a listing would show the
// caller: a hidden sub-folder is not counted.
func TestSearchChildCountHidesHiddenFolders(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	f.addNode("t-proj", 700, "", "Projets zz", true)
	f.addNode("t-proj-a", 700, "t-proj", "visible", true)
	f.addNode("t-proj-h", 700, "t-proj", "cache", true)
	f.exec(`UPDATE nodes SET inherit_acl = 0, hidden_without_access = 1 WHERE id = 't-proj-h'`)
	got := f.search(f.alexC, "projets zz")
	if len(got.Folders) != 1 || got.Folders[0].ChildCount == nil || *got.Folders[0].ChildCount != 1 {
		t.Errorf("folders = %+v, want one with childCount 1", got.Folders)
	}
}
