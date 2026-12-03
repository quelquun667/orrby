package api

// Tests of #151: names in a sub-tree the caller cannot list (a hidden
// folder, a folder that breaks inheritance, an entry that gives none) are
// left out by the candidate queries, so they never use up the cost bound.

import (
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
)

// addHiddenNames adds n files named "<prefix> <i>" to the folder parent of
// space, in one transaction.
func (f *filesTest) addHiddenNames(space int64, parent, prefix string, n int) {
	f.t.Helper()
	tx, err := f.db.BeginTx(f.t.Context(), nil)
	if err != nil {
		f.t.Fatal(err)
	}
	for i := range n {
		if _, err := tx.ExecContext(f.t.Context(), `INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES (?, ?, ?, ?, 0)`,
			fmt.Sprintf("%s-%s-%d", parent, prefix, i), space, parent, fmt.Sprintf("%s %d", prefix, i)); err != nil {
			f.t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		f.t.Fatal(err)
	}
}

// More matching names than the bound, in a hidden folder of a space the
// caller reads, do not cut a page short: the page holds what the caller
// reaches and has no cursor, in 2 characters as in 3 or more.
func TestSearchHiddenSubtreesDoNotUseUpTheBound(t *testing.T) {
	if testing.Short() {
		t.Skip("5,010 rows in a hidden folder: the long-tests job runs it")
	}
	t.Parallel()
	f := searchWorld(t)
	f.addHiddenNames(700, "t-hidden", "zzqq", searchCandidateMax+10)
	f.addNode("f-last", f.alexSpace, "", "zzqq last", false)
	for _, q := range []string{"zz", "zzqq"} {
		page := f.search(f.alexC, q)
		if !slices.Equal(placedNames(page.Files), []string{"zzqq last"}) || page.NextCursor != nil {
			t.Errorf("%q: files %q, cursor %v; want one file and no cursor", q, placedNames(page.Files), page.NextCursor != nil)
		}
	}
}

// The pages a caller gets do not depend on how many hidden names match: the
// same search with 3 and with 5,100 hidden names (more than the bound)
// gives the same pages.
func TestSearchPagesDoNotDependOnHiddenNames(t *testing.T) {
	if testing.Short() {
		t.Skip("5,100 rows in closed folders: the long-tests job runs it")
	}
	t.Parallel()
	pages := func(hidden int) [][]string {
		f := searchWorld(t)
		// Sub-trees closed to alex in three ways: a hidden folder that
		// breaks inheritance, a folder whose entry gives him none, and a
		// folder that gives his group drop only.
		f.addNode("t-none", 700, "", "Paie", true)
		f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (700, 't-none', 'user', ?, 'none')`, f.alex.ID)
		f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = 't-none'`)
		f.exec(`INSERT INTO groups (id, name) VALUES (90, 'Compta')`)
		f.exec(`INSERT INTO group_members (group_id, user_id) VALUES (90, ?)`, f.alex.ID)
		f.addNode("t-drop", 700, "", "Depot", true)
		f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = 't-drop'`)
		f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (700, 't-drop', 'group', 90, 'drop')`)
		for _, folder := range []string{"t-hidden", "t-none", "t-drop"} {
			f.addHiddenNames(700, folder, "zzqq", hidden)
		}
		for i := range 5 {
			f.addNode(fmt.Sprintf("v%d", i), f.alexSpace, "", fmt.Sprintf("zzqq seen %d", i), false)
		}
		var out [][]string
		cursor := ""
		for range 10 {
			extra := []string{"limit=2"}
			if cursor != "" {
				extra = append(extra, "cursor="+cursor)
			}
			page := f.search(f.alexC, "zzqq", extra...)
			out = append(out, placedNames(page.Files))
			if page.NextCursor == nil {
				return out
			}
			cursor = *page.NextCursor
		}
		t.Fatal("more than 10 pages")
		return nil
	}
	few, many := pages(1), pages(1700)
	if !slices.EqualFunc(few, many, slices.Equal) {
		t.Errorf("pages with 3 hidden names: %q; with 5,100: %q", few, many)
	}
}

// TestSearchHiddenMeasure measures a search by a caller who cannot see a
// folder holding 10,000 matching names (ORRBY_MEASURE=1 to run it).
func TestSearchHiddenMeasure(t *testing.T) {
	if os.Getenv("ORRBY_MEASURE") == "" {
		t.Skip("a measure: ORRBY_MEASURE=1 runs it")
	}
	// The witness: the same names in another account's space, which the
	// queries left out before #151 already.
	// Deep trees: the cost must not follow the depth of the names (#295).
	chain := func(f *filesTest, parent string, depth int) string {
		for d := range depth {
			id := fmt.Sprintf("%s-deep-%d", parent, d)
			f.addNode(id, 700, parent, fmt.Sprintf("level %d", d), true)
			parent = id
		}
		return parent
	}
	for _, where := range []string{"hidden folder", "hidden folder, 64 deep", "visible, 8 deep", "other account"} {
		f := searchWorld(t)
		switch where {
		case "hidden folder":
			f.addHiddenNames(700, "t-hidden", "zzqq", 10000)
		case "hidden folder, 64 deep":
			f.addHiddenNames(700, chain(f, "t-hidden", 63), "zzqq", 10000)
		case "visible, 8 deep":
			f.addNode("t-top", 700, "", "Top", true)
			f.addHiddenNames(700, chain(f, "t-top", 7), "zzqq", 10000)
		default:
			f.addNode("a-dir", f.adminSpace, "", "Admin", true)
			f.addHiddenNames(f.adminSpace, "a-dir", "zzqq", 10000)
		}
		for i := range 3 {
			f.addNode(fmt.Sprintf("v%d", i), f.alexSpace, "", fmt.Sprintf("zzqq seen %d", i), false)
		}
		for _, q := range []string{"zzqq", "zz"} {
			var times []time.Duration
			var page searchBody
			for range 9 {
				start := time.Now()
				page = f.search(f.alexC, q)
				times = append(times, time.Since(start))
			}
			slices.Sort(times)
			t.Logf("%s, %q: median %v (min %v, max %v); first page %q, cursor %v", where,
				q, times[len(times)/2], times[0], times[len(times)-1], placedNames(page.Files), page.NextCursor != nil)
		}
	}
}
