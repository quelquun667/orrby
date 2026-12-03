package api

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/space"
)

type searchBody struct {
	Folders     []placedJSON           `json:"folders"`
	Files       []placedJSON           `json:"files"`
	Addons      []addonSearchGroupJSON `json:"addons"`
	Unavailable []string               `json:"unavailable"`
	NextCursor  *string                `json:"nextCursor"`
}

func (f *filesTest) search(cookie *http.Cookie, q string, extra ...string) searchBody {
	f.t.Helper()
	target := "/api/v1/search?q=" + url.QueryEscape(q)
	for _, e := range extra {
		target += "&" + e
	}
	rec := f.do(http.MethodGet, target, nil, withCookie(cookie))
	wantStatus(f.t, rec, http.StatusOK)
	return decodeAs[searchBody](f.t, rec)
}

func placedNames(items []placedJSON) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Name
	}
	return out
}

// searchWorld: alex's space, the admin's, a team space and a mounted one.
func searchWorld(t *testing.T) *filesTest {
	f := newFilesTest(t)
	a := f.alexSpace
	f.addNode("d-ecoles", a, "", "Écoles", true)
	f.addNode("f-in", a, "d-ecoles", "école.txt", false)
	f.addNode("f-exact", a, "", "ECOLE", false)
	f.addNode("f-nfd", a, "", "e\u0301colier.doc", false)
	f.addNode("f-nfd2", a, "", "E\u0301COLE-nfd", false)
	f.addNode("f-mid", a, "", "mon école.pdf", false)
	f.addNode("f-other", a, "", "notes.md", false)
	f.addNode("f-trash", a, "", "ecole-old", false)
	f.addNode("d-trash", a, "", "old", true)
	f.addNode("f-in-trash", a, "d-trash", "ecole-in-trash", false)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id IN ('f-trash', 'd-trash', 'f-in-trash')`)
	f.addNode("f-admin", f.adminSpace, "", "ecole admin.txt", false)

	// Team: alex reads it, but a hidden folder of it is closed to him.
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (700, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (700, NULL, 'user', ?, 'read')`, f.alex.ID)
	f.addNode("t-open", 700, "", "ecole team.odt", false)
	f.addNode("t-hidden", 700, "", "Secret", true)
	f.addNode("t-hidden-f", 700, "t-hidden", "ecole secret.odt", false)
	f.exec(`UPDATE nodes SET inherit_acl = 0, hidden_without_access = 1 WHERE id = 't-hidden'`)

	// Films (mounted, read-only): alex reads it; dot names are hidden.
	m := f.mountedSpace
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, NULL, 'user', ?, 'read')`, m, f.alex.ID)
	f.exec(`INSERT INTO mounts (space_id, state, show_hidden) VALUES (?, 'ready', 0)`, m)
	f.exec(`INSERT INTO nodes (id, space_id, name, is_dir, rel_path) VALUES ('m-file', ?, 'ecole.mkv', 0, 'ecole.mkv'),
		('m-dot', ?, '.ecole-cache', 0, '.ecole-cache'), ('m-dotdir', ?, '.cache', 1, '.cache'),
		('m-under-dot', ?, 'ecole-under.mkv', 0, '.cache/ecole-under.mkv')`, m, m, m, m)
	f.exec(`UPDATE nodes SET parent_id = 'm-dotdir' WHERE id = 'm-under-dot'`)
	f.srv.openMount = func(int64) (space.Space, error) { return nil, nil }
	return f
}

func TestSearchFindsReachableNamesInOrder(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	got := f.search(f.alexC, "ecole")
	// Exact first, then prefixes, then the rest; inside a tier, the order
	// of insertion into the index.
	if want := []string{"ECOLE", "école.txt", "E\u0301COLE-nfd", "ecole team.odt", "ecole.mkv", "mon école.pdf"}; !slices.Equal(placedNames(got.Files), want) {
		t.Errorf("files = %q, want %q", placedNames(got.Files), want)
	}
	if want := []string{"Écoles"}; !slices.Equal(placedNames(got.Folders), want) {
		t.Errorf("folders = %q, want %q", placedNames(got.Folders), want)
	}
	if got.NextCursor != nil {
		t.Errorf("nextCursor = %q, want null", *got.NextCursor)
	}
	in := got.Files[1]
	if in.SpaceName == "" || in.SpaceKind != "personal" || len(in.Path) != 1 || in.Path[0].Name != "Écoles" {
		t.Errorf("école.txt placed in %q (%s) %v", in.SpaceName, in.SpaceKind, in.Path)
	}
	if c := got.Folders[0].ChildCount; c == nil || *c != 1 {
		t.Errorf("childCount of Écoles = %v, want 1", c)
	}
	if got.Addons == nil || got.Unavailable == nil {
		t.Error("addons and unavailable must be lists")
	}

	// The admin finds nothing of alex's personal space, and alex nothing of
	// the admin's.
	admin := f.search(f.adminC, "ecole")
	for _, n := range append(admin.Files, admin.Folders...) {
		if n.SpaceID == f.alexSpace {
			t.Errorf("the admin finds %q of alex's space", n.Name)
		}
	}
	if !slices.Contains(placedNames(admin.Files), "ecole admin.txt") {
		t.Errorf("the admin does not find his own file: %q", placedNames(admin.Files))
	}
}

func TestSearchTwoCharacters(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	f.addNode("f-two", f.alexSpace, "", "Éc", false)
	got := f.search(f.alexC, "ec")
	want := []string{"Éc", "école.txt", "ECOLE", "e\u0301colier.doc", "E\u0301COLE-nfd", "ecole team.odt", "ecole.mkv", "mon école.pdf"}
	if !slices.Equal(placedNames(got.Files), want) {
		t.Errorf("files = %q, want %q", placedNames(got.Files), want)
	}
	// "ol" is in the middle of every name: tier 2 only, same set as "col".
	two, three := f.search(f.alexC, "ol"), f.search(f.alexC, "col")
	if !slices.Equal(placedNames(two.Files), placedNames(three.Files)) || !slices.Equal(placedNames(two.Folders), placedNames(three.Folders)) {
		t.Errorf(`"ol" finds %q %q, "col" finds %q %q`, placedNames(two.Files), placedNames(two.Folders), placedNames(three.Files), placedNames(three.Folders))
	}
}

func TestSearchMountedSpace(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	for _, q := range []string{"ec", "ecole", ".ec"} {
		for _, n := range f.search(f.alexC, q).Files {
			if strings.HasPrefix(n.Name, ".") || n.Name == "ecole-under.mkv" {
				t.Errorf("%q finds %q, hidden by the mount", q, n.Name)
			}
		}
	}
	f.exec(`UPDATE mounts SET show_hidden = 1`)
	if got := placedNames(f.search(f.alexC, "ecole").Files); !slices.Contains(got, ".ecole-cache") || !slices.Contains(got, "ecole-under.mkv") {
		t.Errorf("shown dot names not found: %q", got)
	}
	f.srv.openMount = func(int64) (space.Space, error) { return nil, errors.New("offline") }
	for _, n := range f.search(f.alexC, "ec").Files {
		if n.SpaceID == f.mountedSpace {
			t.Errorf("an offline mount gives %q", n.Name)
		}
	}
}

func TestSearchRefusals(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	for _, q := range []string{"", "e", "  é  ", "́́e"} {
		wantError(t, f.do(http.MethodGet, "/api/v1/search?q="+url.QueryEscape(q), nil, withCookie(f.alexC)),
			http.StatusBadRequest, "search_query_too_short")
	}
	for _, extra := range []string{"limit=0", "limit=51", "limit=x", "cursor=zz", "cursor=3.1", "cursor=1.-2"} {
		wantError(t, f.do(http.MethodGet, "/api/v1/search?q=ecole&"+extra, nil, withCookie(f.alexC)),
			http.StatusBadRequest, "bad_request")
	}
	wantError(t, f.do(http.MethodGet, "/api/v1/search?q=ecole", nil), http.StatusUnauthorized, "unauthenticated")
}

func TestSearchPages(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	for _, q := range []string{"ec", "ecole"} {
		all := f.search(f.alexC, q, "limit=50")
		want := append(placedNames(all.Folders), placedNames(all.Files)...)
		var got []string
		cursor := ""
		for range 20 {
			page := f.search(f.alexC, q, "limit=1", "cursor="+cursor)
			got = append(got, append(placedNames(page.Folders), placedNames(page.Files)...)...)
			if page.NextCursor == nil {
				break
			}
			cursor = *page.NextCursor
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%q page by page = %q, at once %q", q, got, want)
		}
	}
}

// More than searchCandidateMax names the caller cannot reach (here, those
// of a folder hidden from him in a space he reads) do not use up the bound
// (#151): the first page holds his one name and has no cursor. The names
// of other accounts do not either (TestSearchOthersDoNotUseUpTheBound).
func TestSearchCandidateBound(t *testing.T) {
	if testing.Short() {
		t.Skip("5,010 hidden rows searched page by page: the long-tests job runs it")
	}
	t.Parallel()
	f := searchWorld(t)
	tx, err := f.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range searchCandidateMax + 10 {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES (?, 700, 't-hidden', ?, 0)`,
			fmt.Sprintf("x%d", i), fmt.Sprintf("zzqq %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	f.addNode("f-last", f.alexSpace, "", "zzqq last", false)
	for _, q := range []string{"zz", "zzqq"} {
		// The hidden ones: many; alex's: one, after all of them.
		var found []string
		cursor, pages := "", 0
		for ; pages < 10; pages++ {
			page := f.search(f.alexC, q, "cursor="+cursor)
			found = append(found, placedNames(page.Files)...)
			if page.NextCursor == nil {
				break
			}
			cursor = *page.NextCursor
		}
		if !slices.Equal(found, []string{"zzqq last"}) {
			t.Errorf("%q: found %q", q, found)
		}
		if pages != 0 {
			t.Errorf("%q: %d pages before the last: the hidden names used up the bound", q, pages)
		}
	}
}

type fakeSearcher struct {
	id    string
	delay time.Duration
	err   error
}

func (s fakeSearcher) AddonID() string { return s.id }

func (s fakeSearcher) Search(_ context.Context, _ store.User, q string) ([]AddonSearchItem, error) {
	time.Sleep(s.delay) // ignores the context on purpose
	if s.err != nil {
		return nil, s.err
	}
	return []AddonSearchItem{{ID: "1", Title: "found " + q, Path: "/a/" + s.id + "/1"}}, nil
}

func TestSearchAddons(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	f.srv.searchers = func() []Searcher {
		return []Searcher{fakeSearcher{id: "notes"}, fakeSearcher{id: "slow", delay: 3 * time.Second},
			fakeSearcher{id: "broken", err: errors.New("boom")}}
	}
	start := time.Now()
	got := f.search(f.alexC, " ecole ")
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("answered in %v: the slow addon was waited for", d)
	}
	if len(got.Addons) != 1 || got.Addons[0].Addon != "notes" || len(got.Addons[0].Items) != 1 || got.Addons[0].Items[0].Title != "found ecole" {
		t.Errorf("addons = %+v", got.Addons)
	}
	if !slices.Equal(got.Unavailable, []string{"slow", "broken"}) {
		t.Errorf("unavailable = %q", got.Unavailable)
	}
	first := f.search(f.alexC, "ecole", "limit=1") // the cursor is sealed: a made-up one is refused
	if first.NextCursor == nil {
		t.Fatal("no next page to ask for")
	}
	next := f.search(f.alexC, "ecole", "limit=1", "cursor="+*first.NextCursor)
	if len(next.Addons) != 0 || len(next.Unavailable) != 0 {
		t.Errorf("a next page asks the addons again: %+v %q", next.Addons, next.Unavailable)
	}
}

// ---- Property: the search finds exactly what browsing reaches ----

var searchAlphabet = []string{"a", "b", "e", "é", "É", "A", "B"}

func searchWord(r *rand.Rand, n int) string {
	var b strings.Builder
	for range n {
		b.WriteString(searchAlphabet[r.IntN(len(searchAlphabet))])
	}
	return b.String()
}

// renameForSearch gives the drawn nodes names of a small alphabet, so that
// queries find many of them: a quarter of them only the word (exact
// names), the others the word and their id ("~" and the id never match).
func (t propTree) renameForSearch(r *rand.Rand) {
	taken := map[string]bool{}
	for _, n := range t.Nodes {
		dot := strings.HasPrefix(n.Name, ".")
		name := searchWord(r, 1+r.IntN(4))
		key := fmt.Sprint(n.Space, "/", n.Parent, "/", name)
		if r.IntN(4) > 0 || taken[key] {
			name += "~" + n.ID
		}
		taken[fmt.Sprint(n.Space, "/", n.Parent, "/", name)] = true
		if dot {
			name = "." + name
		}
		n.Name = name
	}
}

// reachable is every node browsing reaches and may open: shown in a listing
// of a folder it could list, and read on itself (list a folder, view a
// file); browse's walk, folders included.
func (t propTree) reachable(p access.Person, alexSpace, adminSpace, alexID, adminID int64) []*propNode {
	children := map[string][]*propNode{}
	for _, n := range t.Nodes {
		if !n.Trashed {
			key := fmt.Sprint(n.Space, "/", n.Parent)
			children[key] = append(children[key], n)
		}
	}
	var out []*propNode
	var walk func(sp int64, rules access.Space, mounted bool, folder string, chain access.Chain)
	walk = func(sp int64, rules access.Space, mounted bool, folder string, chain access.Chain) {
		if !access.Allows(access.Effective(p, rules, chain), access.List) {
			return
		}
		for _, c := range children[fmt.Sprint(sp, "/", folder)] {
			cc := append(access.Chain{{Entries: c.Entries, InheritACL: c.InheritACL, HiddenWithoutAccess: c.Hidden}}, chain...)
			if !access.CanSee(p, rules, cc) || mounted && !t.ShowHidden && strings.HasPrefix(c.Name, ".") {
				continue
			}
			if access.Allows(access.Effective(p, rules, cc), access.View) {
				out = append(out, c)
			}
			if c.IsDir {
				walk(sp, rules, mounted, c.ID, cc)
			}
		}
	}
	walk(propSharedID, access.Space{Kind: access.Shared}, false, "", access.Chain{{Entries: t.RootACL[propSharedID], InheritACL: true}})
	if t.Online {
		walk(propMountedID, access.Space{Kind: access.Mounted}, true, "", access.Chain{{Entries: t.RootACL[propMountedID], InheritACL: true}})
	}
	walk(alexSpace, access.Space{Kind: access.Personal, OwnerID: alexID}, false, "", access.Chain{{InheritACL: true}})
	walk(adminSpace, access.Space{Kind: access.Personal, OwnerID: adminID}, false, "", access.Chain{{InheritACL: true}})
	return out
}

// tierOf is the brute-force tier of a name for a folded query; -1: no match.
func tierOf(name, fq string) int {
	folded := foldName(name)
	switch {
	case folded == fq:
		return 0
	case strings.HasPrefix(folded, fq):
		return 1
	case strings.Contains(folded, fq):
		return 2
	}
	return -1
}

// The search, page after page, gives each reachable node whose name
// matches once and nothing else, tiers in order, for 2- and 3-character
// queries alike, on random trees, for alex and for the admin.
func TestSearchProperty(t *testing.T) {
	t.Parallel()
	f := newFilesTest(t)
	f.exec(`INSERT INTO groups (id, name) VALUES (?, 'in'), (?, 'out')`, propGroupIn, propGroupOut)
	f.exec(`INSERT INTO group_members (group_id, user_id) VALUES (?, ?)`, propGroupIn, f.alex.ID)
	r := rand.New(rand.NewPCG(121, 7)) //nolint:gosec // G404: a fixed seed, for trees drawn the same each run
	people := map[string]access.Person{}
	for name, u := range map[string]int64{"alex": f.alex.ID, "admin": f.admin.ID} {
		user, err := f.srv.q.GetUserByID(t.Context(), u)
		if err != nil {
			t.Fatal(err)
		}
		if people[name], err = personOf(t.Context(), f.srv.q, user); err != nil {
			t.Fatal(err)
		}
	}
	trees := propTrees / 2
	if raceEnabled {
		trees = propTrees / 20
	}
	found := 0
	for i := range trees {
		tree := drawTree(r, f.alexSpace, f.adminSpace, f.alex.ID, f.admin.ID)
		tree.renameForSearch(r)
		tree.insert(f, f.alexSpace, f.adminSpace)
		f.srv.openMount = func(id int64) (space.Space, error) {
			if id == propMountedID && tree.Online {
				return nil, nil
			}
			return nil, errors.New("offline")
		}
		for _, who := range []string{"alex", "admin"} {
			p := people[who]
			reach := tree.reachable(p, f.alexSpace, f.adminSpace, f.alex.ID, f.admin.ID)
			for range 3 {
				fq := foldName(searchWord(r, 2+r.IntN(2)))
				want := map[string]int{}
				for _, n := range reach {
					if tier := tierOf(n.Name, fq); tier >= 0 {
						want[n.ID] = tier
					}
				}
				limit := 1 + r.IntN(6)
				got := map[string]int{}
				last, pos := 0, searchPos{}
				for pages := 0; ; pages++ {
					if pages > 200 {
						t.Fatalf("tree %d, %s, %q: no end to the pages", i, who, fq)
					}
					hits, next, err := f.srv.searchNodes(t.Context(), p, fq, pos, limit)
					if err != nil {
						t.Fatal(err)
					}
					for _, h := range hits {
						tier := tierOf(h.node.Name, fq)
						if _, dup := got[h.node.ID]; dup {
							t.Fatalf("tree %d, %s, %q: %s found twice", i, who, fq, h.node.ID)
						}
						if tier < last {
							t.Fatalf("tree %d, %s, %q: %q (tier %d) after tier %d", i, who, fq, h.node.Name, tier, last)
						}
						got[h.node.ID], last = tier, tier
					}
					if next == nil {
						break
					}
					pos = *next
				}
				for id := range got {
					if _, ok := want[id]; !ok {
						t.Fatalf("tree %d, %s, %q: %s found, not reachable or not matching", i, who, fq, id)
					}
				}
				for id := range want {
					if _, ok := got[id]; !ok {
						t.Fatalf("tree %d, %s, %q: %s reachable and matching, not found", i, who, fq, id)
					}
				}
				found += len(got)
			}
		}
	}
	t.Logf("%d trees, %d nodes found", trees, found)
}
