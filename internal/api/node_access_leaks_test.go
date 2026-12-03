package api

// Folder permissions below the root of a shared space: no route may get
// around them, and no route may give away a hidden folder (its name, its
// size, its child count or its content). Rights are set in the database
// directly. Each check goes with a witness: the same request by someone who
// has the access shows the item, so that a test cannot pass on an empty
// answer.

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/history"
)

// leakWorld is a shared space 200, "Team", with history recording:
//
//	Projets/                     staff (alex, bob): write at the root
//	  plan-public.txt
//	  Secret/                    cut, hidden; bob (user entry): full
//	    zorglub-paie.xlsx
//	    zorglub-archives/
//	      zorglub-old.txt
//	  Coffre/                    cut, hidden; board (group: bob): full
//	    zorglub-coffre.txt
//	  Ferme/                     cut, not hidden; bob: read
//	    zorglub-ferme.txt
//	  Depot/                     cut, not hidden; alex: drop, bob: write
//	    zorglub-depot.txt
//
// Alex reaches only Projets, plan-public.txt and the names Ferme and Depot.
type leakWorld struct {
	*filesTest
	bob  int64
	bobC *http.Cookie

	projets, plan, secret, sfile, ssub, ssubfile, vault, vfile, closed, cfile, drop, dfile string
}

const leakSpace = 200

func newLeakWorld(t *testing.T) *leakWorld {
	t.Helper()
	f := newFilesTest(t, withVault(t))
	w := &leakWorld{filesTest: f}
	w.bob = f.createUser(f.adminC, "bob", false)
	w.bobC = sessionCookieOf(t, f.login("bob", userPassword, false))
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (200, 1, 0)`)
	f.exec(`INSERT INTO groups (id, name) VALUES (900, 'staff'), (901, 'board')`)
	f.exec(`INSERT INTO group_members (group_id, user_id) VALUES (900, ?), (900, ?), (901, ?)`, f.alex.ID, w.bob, w.bob)
	w.entry("", "group", 900, "write")

	for _, p := range []*string{&w.projets, &w.plan, &w.secret, &w.sfile, &w.ssub, &w.ssubfile,
		&w.vault, &w.vfile, &w.closed, &w.cfile, &w.drop, &w.dfile} {
		*p = uuid.NewString()
	}
	f.addNode(w.projets, leakSpace, "", "Projets", true)
	f.addFile(w.plan, leakSpace, w.projets, "plan-public.txt", "public plan")
	f.addNode(w.secret, leakSpace, w.projets, "Secret", true)
	f.addFile(w.sfile, leakSpace, w.secret, "zorglub-paie.xlsx", "confidential salaries")
	f.addNode(w.ssub, leakSpace, w.secret, "zorglub-archives", true)
	f.addFile(w.ssubfile, leakSpace, w.ssub, "zorglub-old.txt", "old")
	f.addNode(w.vault, leakSpace, w.projets, "Coffre", true)
	f.addFile(w.vfile, leakSpace, w.vault, "zorglub-coffre.txt", "coffre")
	f.addNode(w.closed, leakSpace, w.projets, "Ferme", true)
	f.addFile(w.cfile, leakSpace, w.closed, "zorglub-ferme.txt", "ferme")
	f.addNode(w.drop, leakSpace, w.projets, "Depot", true)
	f.addFile(w.dfile, leakSpace, w.drop, "zorglub-depot.txt", "depot")
	f.exec(`UPDATE nodes SET inherit_acl = 0, hidden_without_access = 1 WHERE id IN (?, ?)`, w.secret, w.vault)
	f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id IN (?, ?)`, w.closed, w.drop)
	w.entry(w.secret, "user", w.bob, "full")
	w.entry(w.vault, "group", 901, "full")
	w.entry(w.closed, "user", w.bob, "read")
	w.entry(w.drop, "user", f.alex.ID, "drop")
	w.entry(w.drop, "user", w.bob, "write")
	// The secret file is the most recent file of the space.
	f.exec(`UPDATE nodes SET updated_at = unixepoch() + 60 WHERE id = ?`, w.sfile)
	return w
}

// entry adds an access entry on a node of space 200 ("" for its root).
func (w *leakWorld) entry(node, ptype string, pid int64, level string) {
	w.t.Helper()
	var n any
	if node != "" {
		n = node
	}
	w.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, ?, ?, ?, ?)`,
		n, ptype, pid, level)
}

// secrets are what alex must never read: the hidden names, the names inside
// the folders he cannot open, and their ids.
func (w *leakWorld) secrets() []string {
	return []string{"Secret", "Coffre", "zorglub", w.secret, w.sfile, w.ssub, w.ssubfile, w.vault, w.vfile, w.cfile, w.dfile}
}

// noLeak fails when body holds anything alex must not read.
func (w *leakWorld) noLeak(where, body string) {
	w.t.Helper()
	for _, s := range w.secrets() {
		if strings.Contains(body, s) {
			w.t.Errorf("%s gives away %q: %s", where, s, body)
		}
	}
}

func (w *leakWorld) get(c *http.Cookie, target string) string {
	w.t.Helper()
	rec := w.do(http.MethodGet, target, nil, withCookie(c))
	wantStatus(w.t, rec, http.StatusOK)
	return rec.Body.String()
}

func TestFolderPermsLeakSearch(t *testing.T) {
	t.Parallel()
	w := newLeakWorld(t)
	for _, q := range []string{"zorglub", "Secret", "Coffre", "paie", "archives"} {
		got := w.search(w.alexC, q)
		if len(got.Files)+len(got.Folders) != 0 {
			t.Errorf("alex searching %q finds %q %q", q, placedNames(got.Folders), placedNames(got.Files))
		}
		w.noLeak("search "+q, w.get(w.alexC, "/api/v1/search?q="+q))
	}
	// Witness: bob finds everything he may open.
	bob := w.search(w.bobC, "zorglub")
	for _, n := range []string{"zorglub-paie.xlsx", "zorglub-old.txt", "zorglub-coffre.txt", "zorglub-ferme.txt", "zorglub-depot.txt"} {
		if !slices.Contains(placedNames(bob.Files), n) {
			t.Errorf("bob does not find %q: %q", n, placedNames(bob.Files))
		}
	}
	if !slices.Contains(placedNames(bob.Folders), "zorglub-archives") {
		t.Errorf("bob does not find zorglub-archives: %q", placedNames(bob.Folders))
	}
	if b := w.search(w.bobC, "Secret"); !slices.Contains(placedNames(b.Folders), "Secret") {
		t.Errorf("bob does not find Secret: %q", placedNames(b.Folders))
	}
	// The child count of Projets leaves out what alex may not see.
	for _, c := range []struct {
		cookie *http.Cookie
		who    string
		want   int64
	}{{w.alexC, "alex", 3}, {w.bobC, "bob", 5}} {
		got := w.search(c.cookie, "Projets")
		if len(got.Folders) != 1 || got.Folders[0].ChildCount == nil || *got.Folders[0].ChildCount != c.want {
			t.Errorf("%s: Projets found as %+v, want a child count of %d", c.who, got.Folders, c.want)
		}
	}
}

func TestFolderPermsLeakRecent(t *testing.T) {
	t.Parallel()
	w := newLeakWorld(t)
	for _, target := range []string{"/api/v1/recent?limit=50", "/api/v1/home?recent=50"} {
		alex := w.get(w.alexC, target)
		w.noLeak(target, alex)
		if !strings.Contains(alex, "plan-public.txt") {
			t.Errorf("%s: alex does not see plan-public.txt: %s", target, alex)
		}
		if bob := w.get(w.bobC, target); !strings.Contains(bob, "zorglub-paie.xlsx") {
			t.Errorf("%s: bob does not see zorglub-paie.xlsx: %s", target, bob)
		}
	}
}

func TestFolderPermsLeakFavorites(t *testing.T) {
	t.Parallel()
	w := newLeakWorld(t)
	// Alex stars Secret and a file in it while he has the access.
	w.entry(w.secret, "user", w.alex.ID, "full")
	w.star(w.secret)
	w.star(w.sfile)
	if got := favoriteNames(w.favorites()); got != "zorglub-paie.xlsx,Secret" && got != "Secret,zorglub-paie.xlsx" {
		t.Fatalf("witness: alex's favorites = %q", got)
	}
	// His access is removed: the favorites no longer show their name or size.
	w.exec(`DELETE FROM acl_entries WHERE node_id = ? AND principal_type = 'user' AND principal_id = ?`, w.secret, w.alex.ID)
	if got := w.favorites(); len(got) != 0 {
		t.Errorf("alex's favorites after losing the access = %q", favoriteNames(got))
	}
	w.noLeak("favorites", w.get(w.alexC, "/api/v1/favorites"))
	w.noLeak("home", w.get(w.alexC, "/api/v1/home"))
	if strings.Contains(w.get(w.alexC, "/api/v1/favorites"), `"size":22`) {
		t.Error("the favorites give the size of the secret file")
	}
	for _, id := range []string{w.secret, w.sfile, w.vault} {
		wantStatus(t, w.do(http.MethodPut, "/api/v1/favorites/"+id, nil, withCookie(w.alexC)), http.StatusNotFound)
	}
	// Witness: bob stars them and sees them.
	for _, id := range []string{w.secret, w.vfile} {
		wantStatus(t, w.do(http.MethodPut, "/api/v1/favorites/"+id, nil, withCookie(w.bobC)), http.StatusNoContent)
	}
	if bob := w.get(w.bobC, "/api/v1/favorites"); !strings.Contains(bob, `"Secret"`) || !strings.Contains(bob, "zorglub-coffre.txt") {
		t.Errorf("bob's favorites: %s", bob)
	}
}

func TestFolderPermsLeakLinkCreation(t *testing.T) {
	t.Parallel()
	w := newLeakWorld(t)
	for _, id := range []string{w.secret, w.sfile, w.ssub, w.vault, w.vfile, w.cfile, w.dfile} {
		for _, kind := range []string{"share", "drop"} {
			rec := w.do(http.MethodPost, "/api/v1/links", map[string]any{"kind": kind, "nodeId": id}, withCookie(w.alexC))
			if id == w.cfile || id == w.dfile {
				// Under a folder alex sees but may not open: unknown too.
				if rec.Code != http.StatusNotFound && rec.Code != http.StatusUnprocessableEntity {
					t.Errorf("%s link on %s: status %d", kind, id, rec.Code)
				}
				continue
			}
			if kind == "share" {
				wantError(t, rec, http.StatusNotFound, "not_found")
			} else if rec.Code != http.StatusNotFound && rec.Code != http.StatusUnprocessableEntity {
				t.Errorf("drop link on %s: status %d", id, rec.Code)
			}
		}
	}
	if n := w.count(`SELECT count(*) FROM share_links`); n != 0 {
		t.Errorf("refused creations left %d links", n)
	}
	// Witness: bob makes a link on Secret and on its file.
	w.newLink(w.bobC, map[string]any{"kind": "share", "nodeId": w.secret})
	w.newLink(w.bobC, map[string]any{"kind": "share", "nodeId": w.sfile})
}

func TestFolderPermsLeakLinkVisitor(t *testing.T) {
	t.Parallel()
	w := newLeakWorld(t)
	l := w.newLink(w.alexC, map[string]any{"kind": "share", "nodeId": w.projets})
	rec := w.pub(http.MethodGet, l.token, "", nil)
	wantStatus(t, rec, http.StatusOK)
	w.noLeak("public link", rec.Body.String())
	rec = w.pub(http.MethodGet, l.token, "/children", nil)
	wantStatus(t, rec, http.StatusOK)
	w.noLeak("public children", rec.Body.String())
	if !strings.Contains(rec.Body.String(), "plan-public.txt") {
		t.Errorf("witness: the public listing misses plan-public.txt: %s", rec.Body.String())
	}
	for _, rest := range []string{
		"/children?folder=" + w.secret, "/children?folder=" + w.ssub, "/children?folder=" + w.vault,
		"/children?folder=" + w.closed, "/children?folder=" + w.drop,
		"/download?node=" + w.sfile, "/download?node=" + w.ssubfile, "/download?node=" + w.vfile,
		"/download?node=" + w.cfile, "/download?node=" + w.dfile,
		"/content?node=" + w.sfile, "/thumbnail?node=" + w.sfile,
		"/zip?folder=" + w.secret, "/zip?folder=" + w.vault, "/zip?folder=" + w.closed, "/zip?folder=" + w.drop,
	} {
		rec := w.pub(http.MethodGet, l.token, rest, nil)
		wantError(t, rec, http.StatusNotFound, "link_unavailable")
		w.noLeak("public "+rest, rec.Body.String())
	}
	if rec := w.pub(http.MethodGet, l.token, "/download?node="+w.plan, nil); rec.Code != http.StatusOK || rec.Body.String() != "public plan" {
		t.Errorf("witness: download of plan-public.txt: %d %q", rec.Code, rec.Body.String())
	}
	names := zipNames(readZip(t, w.pub(http.MethodGet, l.token, "/zip", nil)))
	w.noLeak("public zip", names)
	if !strings.Contains(names, "Projets/plan-public.txt") {
		t.Errorf("witness: the public zip misses plan-public.txt: %s", names)
	}

	// Witness: bob's link on the same folder shows the content of the cut
	// folders he may open. A hidden folder stays out of a link made on a
	// folder above it, whoever made the link (as in TestShareLinkFolder).
	b := w.newLink(w.bobC, map[string]any{"kind": "share", "nodeId": w.projets})
	if rec := w.pub(http.MethodGet, b.token, "/download?node="+w.cfile, nil); rec.Code != http.StatusOK || rec.Body.String() != "ferme" {
		t.Errorf("bob's link: download of zorglub-ferme.txt: %d %q", rec.Code, rec.Body.String())
	}
	if names := zipNames(readZip(t, w.pub(http.MethodGet, b.token, "/zip", nil))); !strings.Contains(names, "Projets/Ferme/zorglub-ferme.txt") ||
		!strings.Contains(names, "Projets/Depot/zorglub-depot.txt") {
		t.Errorf("bob's public zip misses the files of Ferme and Depot: %s", names)
	}
	// Bob's link on Secret itself shows its content to the visitor.
	s := w.newLink(w.bobC, map[string]any{"kind": "share", "nodeId": w.secret})
	if body := w.pub(http.MethodGet, s.token, "/children", nil).Body.String(); !strings.Contains(body, "zorglub-paie.xlsx") {
		t.Errorf("bob's link on Secret: %s", body)
	}
	if rec := w.pub(http.MethodGet, s.token, "/download?node="+w.sfile, nil); rec.Code != http.StatusOK || rec.Body.String() != "confidential salaries" {
		t.Errorf("bob's link on Secret: download: %d %q", rec.Code, rec.Body.String())
	}
}

func TestFolderPermsLeakZip(t *testing.T) {
	t.Parallel()
	w := newLeakWorld(t)
	names := zipNames(readZip(t, w.zipFetch(w.alexC, w.projets)))
	w.noLeak("zip of Projets", names)
	if !strings.Contains(names, "Projets/plan-public.txt") {
		t.Errorf("witness: alex's zip misses plan-public.txt: %s", names)
	}
	c := zipCheckOf(t, w.zipAsk(w.alexC, w.projets))
	if c.Files != 1 {
		t.Errorf("alex's zip plan counts %d files, want 1: %+v", c.Files, c)
	}
	for _, id := range []string{w.secret, w.sfile, w.ssub, w.vault, w.cfile, w.dfile} {
		rec := w.zipAsk(w.alexC, id)
		wantStatus(t, rec, http.StatusNotFound)
		w.noLeak("zip of "+id, rec.Body.String())
	}
	// A selection mixing a reachable file and a hidden one answers like a
	// selection with an id that never existed: the hidden one is not told.
	mixed := zipCheckOf(t, w.zipAsk(w.alexC, w.plan, w.sfile))
	unknown := zipCheckOf(t, w.zipAsk(w.alexC, w.plan, uuid.NewString()))
	if mixed != unknown || mixed.Files != 1 || mixed.Bytes != int64(len("public plan")) {
		t.Errorf("zip of plan and the secret file = %+v, of plan and an unknown id = %+v", mixed, unknown)
	}
	// Witness: bob's zip of Projets holds the secret file and the group's.
	bob := zipNames(readZip(t, w.zipFetch(w.bobC, w.projets)))
	for _, n := range []string{"Projets/Secret/zorglub-paie.xlsx", "Projets/Secret/zorglub-archives/zorglub-old.txt", "Projets/Coffre/zorglub-coffre.txt"} {
		if !strings.Contains(bob, n) {
			t.Errorf("bob's zip misses %s: %s", n, bob)
		}
	}
}

func TestFolderPermsLeakHistory(t *testing.T) {
	t.Parallel()
	w := newLeakWorld(t)
	// A later change inside Secret and Coffre.
	w.exec(`UPDATE nodes SET size = 23, object_key = ? WHERE id = ?`, uuid.NewString(), w.sfile)
	w.exec(`UPDATE nodes SET name = 'zorglub-coffre-2.txt' WHERE id = ?`, w.vfile)
	rd, err := history.NewReader(history.Config{DB: w.db, Storage: w.srv.storage, VersionKey: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	// The triggers date each history line with the clock: a setup that
	// straddles a second would count a node at two instants, and the
	// activity sums below would vary from run to run. One instant for all.
	w.exec(`UPDATE node_history SET at = (SELECT max(at) FROM node_history WHERE space_id = ?) WHERE space_id = ?`, leakSpace, leakSpace)
	alex, bob := addon.UserID(w.alex.ID), addon.UserID(w.bob)
	now := time.Now()
	names := func(who addon.UserID, folder string) []string {
		t.Helper()
		h, err := rd.Children(ctx, who, leakSpace, folder, now)
		if err != nil {
			t.Fatalf("children of %q as %d: %v", folder, who, err)
		}
		var out []string
		for _, it := range h.Items {
			out = append(out, it.Name)
		}
		if h.Folder != nil {
			out = append(out, "count="+strconv.FormatInt(h.Folder.ChildCount, 10))
		}
		return out
	}
	a := names(alex, w.projets)
	w.noLeak("history children", strings.Join(a, ","))
	if !slices.Contains(a, "plan-public.txt") {
		t.Errorf("witness: alex's history of Projets misses plan-public.txt: %q", a)
	}
	if b := names(bob, w.projets); !slices.Contains(b, "Secret") || !slices.Contains(b, "Coffre") {
		t.Errorf("bob's history of Projets misses Secret or Coffre: %q", b)
	}
	if b := names(bob, w.secret); !slices.Contains(b, "zorglub-paie.xlsx") {
		t.Errorf("bob's history of Secret: %q", b)
	}
	for _, id := range []string{w.secret, w.ssub, w.vault, w.closed, w.drop} {
		if _, err := rd.Children(ctx, alex, leakSpace, id, now); !errors.Is(err, addon.ErrNotFound) {
			t.Errorf("alex: history of folder %s: %v, want not found", id, err)
		}
		if _, err := rd.Activity(ctx, alex, leakSpace, id, time.Unix(0, 0), now.Add(time.Minute), 100); !errors.Is(err, addon.ErrNotFound) {
			t.Errorf("alex: activity of folder %s: %v, want not found", id, err)
		}
	}
	for _, id := range []string{w.sfile, w.vfile, w.cfile, w.dfile} {
		if _, err := rd.Versions(ctx, alex, id); !errors.Is(err, addon.ErrNotFound) {
			t.Errorf("alex: versions of %s: %v, want not found", id, err)
		}
	}
	if v, err := rd.Versions(ctx, bob, w.sfile); err != nil || len(v.Versions) == 0 {
		t.Errorf("witness: bob's versions of the secret file: %+v, %v", v, err)
	}
	// The activity of Projets and of the space counts only what alex sees.
	sum := func(who addon.UserID, folder string) int {
		t.Helper()
		act, err := rd.Activity(ctx, who, leakSpace, folder, time.Unix(0, 0), now.Add(time.Minute), 100)
		if err != nil {
			t.Fatalf("activity of %q as %d: %v", folder, who, err)
		}
		n := 0
		for _, p := range act.Changes {
			n += p.N
		}
		return n
	}
	if a, b := sum(alex, w.projets), sum(bob, w.projets); a != 3 || b != 5 {
		t.Errorf("activity of Projets: alex %d changes, bob %d; want 3 and 5", a, b)
	}
	if a, b := sum(alex, ""), sum(bob, ""); a != b || a == 0 {
		t.Errorf("activity of the space root: alex %d, bob %d", a, b)
	}
}

func TestFolderPermsLeakListingAndGet(t *testing.T) {
	t.Parallel()
	w := newLeakWorld(t)
	type listing struct {
		Children []nodeJSON `json:"children"`
	}
	childNames := func(c *http.Cookie, target string) ([]string, map[string]int64) {
		t.Helper()
		rec := w.do(http.MethodGet, target, nil, withCookie(c))
		wantStatus(t, rec, http.StatusOK)
		var out []string
		counts := map[string]int64{}
		for _, n := range decodeAs[listing](t, rec).Children {
			out = append(out, n.Name)
			if n.ChildCount != nil {
				counts[n.Name] = *n.ChildCount
			}
		}
		slices.Sort(out)
		return out, counts
	}
	alex, _ := childNames(w.alexC, "/api/v1/nodes/"+w.projets+"/children")
	if !slices.Equal(alex, []string{"Depot", "Ferme", "plan-public.txt"}) {
		t.Errorf("alex lists Projets as %q", alex)
	}
	bob, _ := childNames(w.bobC, "/api/v1/nodes/"+w.projets+"/children")
	if !slices.Equal(bob, []string{"Coffre", "Depot", "Ferme", "Secret", "plan-public.txt"}) {
		t.Errorf("bob lists Projets as %q", bob)
	}
	root := "/api/v1/spaces/200/children"
	if _, c := childNames(w.alexC, root); c["Projets"] != 3 {
		t.Errorf("alex: child count of Projets = %d, want 3", c["Projets"])
	}
	if _, c := childNames(w.bobC, root); c["Projets"] != 5 {
		t.Errorf("bob: child count of Projets = %d, want 5", c["Projets"])
	}
	for _, id := range []string{w.secret, w.sfile, w.ssub, w.ssubfile, w.vault, w.vfile, w.cfile, w.dfile} {
		for _, rest := range []string{"", "/children", "/download", "/content", "/thumbnail", "/links"} {
			rec := w.do(http.MethodGet, "/api/v1/nodes/"+id+rest, nil, withCookie(w.alexC))
			if rec.Code != http.StatusNotFound {
				t.Errorf("alex: GET %s%s: status %d, want 404", id, rest, rec.Code)
			}
			w.noLeak("GET "+id+rest, rec.Body.String())
		}
		// Alex may not change them either, and a refusal reads like 404.
		rec := w.do(http.MethodPatch, "/api/v1/nodes/"+id, map[string]any{"name": "pwned"}, withCookie(w.alexC))
		wantStatus(t, rec, http.StatusNotFound)
		wantStatus(t, w.do(http.MethodDelete, "/api/v1/nodes/"+id, nil, withCookie(w.alexC)), http.StatusNotFound)
	}
	// A cut folder that is not hidden keeps its name, but does not open.
	for _, id := range []string{w.closed, w.drop} {
		wantStatus(t, w.do(http.MethodGet, "/api/v1/nodes/"+id+"/children", nil, withCookie(w.alexC)), http.StatusNotFound)
	}
	// Witness: bob opens all of them.
	for _, id := range []string{w.secret, w.ssub, w.vault, w.closed, w.drop} {
		wantStatus(t, w.do(http.MethodGet, "/api/v1/nodes/"+id+"/children", nil, withCookie(w.bobC)), http.StatusOK)
	}
	wantStatus(t, w.do(http.MethodGet, "/api/v1/nodes/"+w.sfile, nil, withCookie(w.bobC)), http.StatusOK)
}

// Drop below the root: alex, read at the root by his group and drop on a
// folder whose inheritance is cut, may send a file into it but not list it,
// nor send into a hidden folder.
func TestFolderPermsLeakDropBelowRoot(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	u.exec(`INSERT INTO spaces (id, name, type, read_only) VALUES (200, 'Team', 'managed', 0)`)
	u.exec(`INSERT INTO groups (id, name) VALUES (900, 'staff')`)
	u.exec(`INSERT INTO group_members (group_id, user_id) VALUES (900, ?)`, u.alex.ID)
	u.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'group', 900, 'read')`)
	drop, hidden := uuid.NewString(), uuid.NewString()
	u.addNode(drop, 200, "", "Depot", true)
	u.addFile(uuid.NewString(), 200, drop, "zorglub-before.txt", "before")
	u.addNode(hidden, 200, "", "Secret", true)
	u.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = ?`, drop)
	u.exec(`UPDATE nodes SET inherit_acl = 0, hidden_without_access = 1 WHERE id = ?`, hidden)
	u.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, ?, 'user', ?, 'drop')`, drop, u.alex.ID)

	loc := u.mustCreate(u.alexC, 4, tusMeta("spaceId", "200", "parentId", drop, "filename", "sent.txt"))
	wantStatus(t, u.patch(u.alexC, loc, 0, "data"), http.StatusNoContent)
	if n := u.count(`SELECT count(*) FROM nodes WHERE parent_id = ? AND name = 'sent.txt' AND deleted_at IS NULL`, drop); n != 1 {
		t.Errorf("the file sent into the drop folder: %d nodes", n)
	}
	rec := u.do(http.MethodGet, "/api/v1/nodes/"+drop+"/children", nil, withCookie(u.alexC))
	wantStatus(t, rec, http.StatusNotFound)
	if strings.Contains(rec.Body.String(), "zorglub") || strings.Contains(rec.Body.String(), "sent.txt") {
		t.Errorf("the refused listing gives names away: %s", rec.Body.String())
	}
	rec = u.do(http.MethodGet, "/api/v1/search?q=zorglub", nil, withCookie(u.alexC))
	wantStatus(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), "zorglub") {
		t.Errorf("search finds a file of the drop folder: %s", rec.Body.String())
	}
	if rec := u.create(u.alexC, 4, tusMeta("spaceId", "200", "parentId", hidden, "filename", "x.txt")); rec.Code == http.StatusCreated {
		t.Error("alex may send into a hidden folder he has no access to")
	} else if strings.Contains(rec.Body.String(), "Secret") {
		t.Errorf("the refusal names the hidden folder: %s", rec.Body.String())
	}
	// The root listing shows Depot (a name he may see) but not Secret.
	rec = u.do(http.MethodGet, "/api/v1/spaces/200/children", nil, withCookie(u.alexC))
	wantStatus(t, rec, http.StatusOK)
	if body := rec.Body.String(); !strings.Contains(body, `"Depot"`) || strings.Contains(body, "Secret") {
		t.Errorf("root listing: %s", body)
	}
	// Witness: with read on the folder, the same listing opens.
	u.exec(`UPDATE acl_entries SET level = 'read' WHERE node_id = ?`, drop)
	rec = u.do(http.MethodGet, "/api/v1/nodes/"+drop+"/children", nil, withCookie(u.alexC))
	wantStatus(t, rec, http.StatusOK)
	if body := rec.Body.String(); !strings.Contains(body, "zorglub-before.txt") || !strings.Contains(body, "sent.txt") {
		t.Errorf("witness: listing with read: %s", body)
	}
}
