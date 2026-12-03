package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

// fakeTarget is a LinkTarget whose objects are private to their owner.
type fakeTarget struct {
	mu     sync.Mutex
	owners map[string]int64
	titles map[string]string
	paths  map[string]string
	delay  time.Duration
	fail   bool
	panics bool
	calls  int
}

func newFakeTarget() *fakeTarget {
	return &fakeTarget{owners: map[string]int64{}, titles: map[string]string{}, paths: map[string]string{}}
}

func (t *fakeTarget) own(id string, owner int64, title string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.owners[id], t.titles[id] = owner, title
}

func (t *fakeTarget) asked() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls
}

func (t *fakeTarget) LinkedObjects(ctx context.Context, viewer int64, ids []string) (map[string]LinkedObject, error) {
	t.mu.Lock()
	t.calls++
	delay, fail, panics := t.delay, t.fail, t.panics
	t.mu.Unlock()
	if panics {
		panic("links exploded")
	}
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if fail {
		return nil, errors.New("down")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]LinkedObject{}
	for _, id := range ids {
		if owner, ok := t.owners[id]; ok && owner == viewer {
			out[id] = LinkedObject{Title: t.titles[id], Path: t.paths[id], Mine: true}
		}
	}
	return out, nil
}

// linksTest is a filesTest with the team space 200 (alex may write in it)
// and a "notes" addon that links.
type linksTest struct {
	*filesTest
	notes  *fakeTarget
	mu     sync.Mutex
	addons []LinkingAddon
}

func newLinksTest(t *testing.T) *linksTest {
	t.Helper()
	f := &linksTest{filesTest: newFilesTest(t), notes: newFakeTarget()}
	f.newTeamSpace()
	f.exec(`INSERT INTO addons (id) VALUES ('notes'), ('cal')`)
	f.addons = []LinkingAddon{{ID: "notes", Target: f.notes}}
	f.srv.linking = func() []LinkingAddon {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.addons
	}
	return f
}

func (f *linksTest) setAddons(a ...LinkingAddon) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addons = a
}

func (f *linksTest) link(by int64, object, node string) {
	f.t.Helper()
	if err := f.srv.LinkNode(f.t.Context(), "notes", by, object, node); err != nil {
		f.t.Fatalf("LinkNode(%d, %s, %s) = %v", by, object, node, err)
	}
}

func (f *linksTest) refused(by int64, object, node string) {
	f.t.Helper()
	if err := f.srv.LinkNode(f.t.Context(), "notes", by, object, node); !errors.Is(err, ErrLinkNotFound) {
		f.t.Errorf("LinkNode(%d, %s, %s) = %v, want ErrLinkNotFound", by, object, node, err)
	}
	if _, err := f.srv.NodeObjects(f.t.Context(), "notes", by, node); !errors.Is(err, ErrLinkNotFound) {
		f.t.Errorf("NodeObjects(%d, %s) = %v, want ErrLinkNotFound", by, node, err)
	}
}

// sights is how viewer sees the links of object: "state[:name:path]", joined
// by commas.
func (f *linksTest) sights(viewer int64, object string) string {
	f.t.Helper()
	views, err := f.srv.ObjectLinks(f.t.Context(), "notes", viewer, object)
	if err != nil {
		f.t.Fatalf("ObjectLinks(%d, %s) = %v", viewer, object, err)
	}
	parts := []string{}
	for _, v := range views {
		s := v.Sight.String()
		if v.NodeID != "" || v.Name != "" || v.Path != "" {
			s += ":" + v.Name + ":" + v.Path
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ",")
}

func (f *linksTest) wantSights(viewer int64, object, want string) {
	f.t.Helper()
	if got := f.sights(viewer, object); got != want {
		f.t.Errorf("links of %s seen by %d = %q, want %q", object, viewer, got, want)
	}
}

func (f *linksTest) linksBody(c *http.Cookie, node string) string {
	f.t.Helper()
	rec := f.do(http.MethodGet, "/api/v1/nodes/"+node+"/links", nil, withCookie(c))
	wantStatus(f.t, rec, http.StatusOK)
	return rec.Body.String()
}

func (f *linksTest) body(c *http.Cookie, target string) string {
	f.t.Helper()
	rec := f.do(http.MethodGet, target, nil, withCookie(c))
	wantStatus(f.t, rec, http.StatusOK)
	return rec.Body.String()
}

func (f *linksTest) entry(space int64, node any, user int64, level string) {
	f.t.Helper()
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, ?, 'user', ?, ?)`,
		space, node, user, level)
}

// Each case of the visibility rule, through the Host's side of the core:
// owner, share, lost access, hidden folder, mounted space, another account,
// a disabled account.
func TestLinkVisibility(t *testing.T) {
	f := newLinksTest(t)
	ctx := t.Context()
	alex, sam := f.alex.ID, f.admin.ID

	// The owner of the file.
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	f.addFile("cv", f.alexSpace, "docs", "cv.pdf", "cv")
	f.link(alex, "a1", "cv")
	f.link(alex, "a1", "cv") // twice: one link
	if n := f.count(`SELECT count(*) FROM node_links WHERE object_id = 'a1'`); n != 1 {
		t.Fatalf("%d links after linking twice", n)
	}
	f.wantSights(alex, "a1", "live:cv.pdf:/Docs/cv.pdf")
	if ids, err := f.srv.NodeObjects(ctx, "notes", alex, "cv"); err != nil || strings.Join(ids, ",") != "a1" {
		t.Errorf("NodeObjects(alex, cv) = %v, %v", ids, err)
	}

	// Another account: refused like a node that does not exist, and the
	// link tells nothing about the node.
	f.refused(sam, "s1", "cv")
	f.refused(alex, "a1", "no-such-node")
	f.wantSights(sam, "a1", "unavailable")

	// A share: alex may write at the root of the team space.
	f.addFile("plan", 200, "", "plan.txt", "p")
	f.link(alex, "a2", "plan")
	f.wantSights(alex, "a2", "live:plan.txt:/plan.txt")
	// Access lost, then given back (read is enough).
	f.exec(`DELETE FROM acl_entries WHERE space_id = 200`)
	f.wantSights(alex, "a2", "unavailable")
	f.refused(alex, "a2", "plan")
	f.grant("", "read")
	f.wantSights(alex, "a2", "live:plan.txt:/plan.txt")
	// Drop (upload only) is not reading.
	f.exec(`DELETE FROM acl_entries WHERE space_id = 200`)
	f.grant("", "drop")
	f.wantSights(alex, "a2", "unavailable")
	f.refused(alex, "a3", "plan")
	f.exec(`DELETE FROM acl_entries WHERE space_id = 200`)
	f.grant("", "write")

	// A hidden folder alex has no entry on.
	f.entry(200, nil, sam, "full")
	f.addNode("hr", 200, "", "HR", true)
	f.addFile("pay", 200, "hr", "pay.xlsx", "x")
	f.exec(`UPDATE nodes SET hidden_without_access = 1, inherit_acl = 0 WHERE id = 'hr'`)
	f.entry(200, "hr", sam, "full")
	f.link(sam, "s2", "pay")
	f.refused(alex, "a3", "pay")
	f.refused(alex, "a3", "hr")
	f.wantSights(sam, "s2", "live:pay.xlsx:/HR/pay.xlsx")
	f.wantSights(alex, "s2", "unavailable")

	// A mounted space: closed to alex until an entry opens it.
	f.addNode("film", f.mountedSpace, "", "film.mkv", false)
	f.link(sam, "s3", "film")
	f.refused(alex, "a4", "film")
	f.wantSights(alex, "s3", "unavailable")
	f.entry(f.mountedSpace, nil, alex, "read")
	f.link(alex, "a4", "film")
	f.wantSights(alex, "s3", "live:film.mkv:/film.mkv")

	// A disabled account sees nothing and links nothing.
	f.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, alex)
	f.wantSights(alex, "a1", "unavailable")
	f.refused(alex, "a5", "cv")
	f.exec(`UPDATE users SET disabled = 0 WHERE id = ?`, alex)
	f.wantSights(9999, "a1", "unavailable") // no such account

	// Unlink takes only the addon's own link; UnlinkObject every link of
	// the object.
	var linkID int64
	if err := f.db.QueryRowContext(ctx, `SELECT id FROM node_links WHERE object_id = 'a1'`).Scan(&linkID); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.UnlinkNode(ctx, "cal", "a1", linkID); err != nil || f.count(`SELECT count(*) FROM node_links WHERE id = ?`, linkID) != 1 {
		t.Errorf("another addon's Unlink took the link (%v)", err)
	}
	if err := f.srv.UnlinkNode(ctx, "notes", "a1", linkID); err != nil || f.count(`SELECT count(*) FROM node_links WHERE id = ?`, linkID) != 0 {
		t.Errorf("Unlink left the link (%v)", err)
	}
	// The id alone does not name the link: another object of the same
	// addon takes nothing with it.
	f.link(alex, "a2", "film")
	var a2Link int64
	if err := f.db.QueryRowContext(ctx, `SELECT id FROM node_links WHERE object_id = 'a2'`).Scan(&a2Link); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.UnlinkNode(ctx, "notes", "a3", a2Link); err != nil || f.count(`SELECT count(*) FROM node_links WHERE id = ?`, a2Link) != 1 {
		t.Errorf("Unlink through another object took the link (%v)", err)
	}
	f.link(alex, "a2", "film")
	if err := f.srv.UnlinkObject(ctx, "notes", "a2"); err != nil || f.count(`SELECT count(*) FROM node_links WHERE object_id = 'a2'`) != 0 {
		t.Errorf("UnlinkObject left links (%v)", err)
	}
	if err := f.srv.LinkNode(ctx, "notes", alex, "", "film"); err == nil {
		t.Error("an empty object id was linked")
	}
}

// A link follows its node: rename, move, trash with its folder, restore,
// delete for good (a witness, "gone" to its author only). In a shared
// space, a person who may only read does not see the node in the trash.
func TestLinksFollowTheNode(t *testing.T) {
	f := newLinksTest(t)
	alex, sam := f.alex.ID, f.admin.ID
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	f.addNode("arch", f.alexSpace, "", "Archive", true)
	f.addFile("cv", f.alexSpace, "docs", "cv.pdf", "cv")
	f.link(alex, "a1", "cv")

	patch := func(body string) {
		t.Helper()
		rec := f.do(http.MethodPatch, "/api/v1/nodes/cv", body, withCookie(f.alexC))
		wantStatus(t, rec, http.StatusOK)
	}
	patch(`{"name":"resume.pdf"}`)
	f.wantSights(alex, "a1", "live:resume.pdf:/Docs/resume.pdf")
	patch(`{"parentId":"arch"}`)
	f.wantSights(alex, "a1", "live:resume.pdf:/Archive/resume.pdf")

	wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/arch", nil, withCookie(f.alexC)), http.StatusNoContent)
	f.wantSights(alex, "a1", "trashed:resume.pdf:/Archive/resume.pdf")
	f.wantSights(sam, "a1", "unavailable")
	f.refused(alex, "a2", "cv") // a trashed node takes no new link
	wantStatus(t, f.do(http.MethodPost, "/api/v1/nodes/arch/restore", nil, withCookie(f.alexC)), http.StatusOK)
	f.wantSights(alex, "a1", "live:resume.pdf:/Archive/resume.pdf")

	wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/cv", nil, withCookie(f.alexC)), http.StatusNoContent)
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/trash/cv", nil, withCookie(f.alexC)), http.StatusNoContent)
	f.wantSights(alex, "a1", "gone")
	f.wantSights(sam, "a1", "unavailable")
	if n := f.count(`SELECT count(*) FROM node_links WHERE object_id = 'a1' AND node_id IS NULL AND node_gone_at IS NOT NULL`); n != 1 {
		t.Errorf("%d witnesses, want 1", n)
	}

	// Shared space: sam (not an admin here) may only read, alex may write.
	sam = f.createUser(f.adminC, "sam", false)
	f.entry(200, nil, sam, "read")
	f.addFile("memo", 200, "", "memo.txt", "m")
	f.link(sam, "s1", "memo")
	f.link(alex, "a3", "memo")
	f.wantSights(sam, "s1", "live:memo.txt:/memo.txt")
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/memo", nil, withCookie(f.alexC)), http.StatusNoContent)
	f.wantSights(alex, "a3", "trashed:memo.txt:/memo.txt")
	f.wantSights(sam, "s1", "unavailable") // not in sam's trash: trashed or deleted, not told
	f.wantSights(sam, "a3", "unavailable")
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/trash/memo", nil, withCookie(f.alexC)), http.StatusNoContent)
	f.wantSights(sam, "s1", "gone") // the author of the link
	f.wantSights(sam, "a3", "unavailable")
}

// The trash emptied after 30 days leaves the witness.
func TestLinksAfterTheTrashPurge(t *testing.T) {
	f := newLinksTest(t)
	f.addFile("cv", f.alexSpace, "", "cv.pdf", "cv")
	f.link(f.alex.ID, "a1", "cv")
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/cv", nil, withCookie(f.alexC)), http.StatusNoContent)
	f.clock = f.clock.Add(29 * 24 * time.Hour)
	f.srv.PurgeTrash(t.Context(), 30*24*time.Hour)
	f.wantSights(f.alex.ID, "a1", "trashed:cv.pdf:/cv.pdf")
	f.clock = f.clock.Add(2 * 24 * time.Hour)
	f.srv.PurgeTrash(t.Context(), 30*24*time.Hour)
	f.wantSights(f.alex.ID, "a1", "gone")
}

// GET /nodes/{id}/links and the listing are the same, byte for byte, whether
// another account linked 0 or 5 private objects to the node.
func TestNodeLinksLeakNothing(t *testing.T) {
	f := newLinksTest(t)
	alex, sam := f.alex.ID, f.admin.ID
	f.entry(200, nil, sam, "read")
	f.addNode("proj", 200, "", "Projects", true)
	f.addFile("plan", 200, "proj", "plan.txt", "p")
	f.notes.own("a1", alex, "Kickoff notes")
	f.link(alex, "a1", "plan")

	links0 := f.linksBody(f.alexC, "plan")
	list0 := f.body(f.alexC, "/api/v1/nodes/proj/children")
	root0 := f.body(f.alexC, spacePath(200))
	node0 := f.body(f.alexC, "/api/v1/nodes/plan")
	want := `{"groups":[{"addon":"notes","items":[{"id":"a1","title":"Kickoff notes","path":"/a/notes/a1"}]}],"unavailable":[]}` + "\n"
	if links0 != want {
		t.Fatalf("links = %s, want %s", links0, want)
	}
	if !strings.Contains(list0, `"linkedByMe":true`) || !strings.Contains(node0, `"linkedByMe":true`) {
		t.Fatalf("alex's own link is not marked: %s / %s", list0, node0)
	}
	for i := range 5 {
		id := fmt.Sprint("s", i)
		f.notes.own(id, sam, "Private "+id)
		f.link(sam, id, "plan")
		f.link(sam, id, "proj")
	}
	for name, got := range map[string][2]string{
		"links": {links0, f.linksBody(f.alexC, "plan")},
		"list":  {list0, f.body(f.alexC, "/api/v1/nodes/proj/children")},
		"root":  {root0, f.body(f.alexC, spacePath(200))},
		"node":  {node0, f.body(f.alexC, "/api/v1/nodes/plan")},
	} {
		if got[0] != got[1] {
			t.Errorf("%s changed with sam's private links:\n%s\n%s", name, got[0], got[1])
		}
	}
	samC := sessionCookieOf(t, f.login("admin", adminPassword, false))
	samLinks := f.linksBody(samC, "plan")
	if strings.Contains(samLinks, "a1") || strings.Count(samLinks, `"id":"s`) != 5 {
		t.Errorf("sam's links = %s", samLinks)
	}
	if body := f.linksBody(samC, "proj"); strings.Contains(body, "a1") || strings.Count(body, `"id":"s`) != 5 {
		t.Errorf("sam's links on the folder = %s", body)
	}

	// A node alex cannot read, or in the trash: 404 as for any node.
	f.addFile("cv", f.adminSpace, "", "cv.pdf", "c")
	wantError(t, f.do(http.MethodGet, "/api/v1/nodes/cv/links", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	wantError(t, f.do(http.MethodGet, "/api/v1/nodes/nope/links", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	f.exec(`DELETE FROM acl_entries WHERE space_id = 200 AND principal_id = ?`, alex)
	f.grant("", "drop")
	wantError(t, f.do(http.MethodGet, "/api/v1/nodes/plan/links", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	f.exec(`DELETE FROM acl_entries WHERE space_id = 200 AND principal_id = ?`, alex)
	f.grant("", "write")
	// A drop box alex sees in a folder he reads, but may not read: 404.
	f.addNode("box", 200, "", "Inbox", true)
	f.cutInheritance("box")
	f.grant("box", "drop")
	f.link(sam, "s0", "box")
	if !strings.Contains(f.body(f.alexC, spacePath(200)), `"name":"Inbox"`) {
		t.Fatal("the drop box is not listed")
	}
	wantError(t, f.do(http.MethodGet, "/api/v1/nodes/box/links", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/proj", nil, withCookie(f.alexC)), http.StatusNoContent)
	wantError(t, f.do(http.MethodGet, "/api/v1/nodes/plan/links", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
}

// An addon in error, slow, failing or panicking is listed as unavailable,
// in the order of the addons, and does not hide the others; the paths the
// addon gives are kept only under its own /a/<id>/.
func TestNodeLinksAddons(t *testing.T) {
	f := newLinksTest(t)
	f.addFile("cv", f.alexSpace, "", "cv.pdf", "cv")
	f.notes.own("a1", f.alex.ID, "One")
	f.link(f.alex.ID, "a1", "cv")
	slow := newFakeTarget()
	slow.delay = 3 * time.Second
	bad, boom := newFakeTarget(), newFakeTarget()
	bad.fail, boom.panics = true, true
	f.setAddons(LinkingAddon{ID: "cal"}, LinkingAddon{ID: "notes", Target: f.notes},
		LinkingAddon{ID: "slow", Target: slow}, LinkingAddon{ID: "bad", Target: bad}, LinkingAddon{ID: "boom", Target: boom})
	start := time.Now()
	got := f.linksBody(f.alexC, "cv")
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the links took %v with a slow addon", took)
	}
	want := `{"groups":[{"addon":"notes","items":[{"id":"a1","title":"One","path":"/a/notes/a1"}]}],"unavailable":["cal","slow","bad","boom"]}` + "\n"
	if got != want {
		t.Errorf("links = %s, want %s", got, want)
	}
	if n := slow.asked(); n != 1 {
		t.Errorf("a slow addon asked %d times, want 1 (asked even without links)", n)
	}

	f.setAddons(LinkingAddon{ID: "notes", Target: f.notes})
	for path, want := range map[string]string{
		"/a/notes/view/a1": "/a/notes/view/a1",
		"/a/other/a1":      "/a/notes/a1",
		"/a/notes/../x":    "/a/notes/a1",
		"/a/notes/":        "/a/notes/a1",
		"https://x.test/":  "/a/notes/a1",
	} {
		f.notes.mu.Lock()
		f.notes.paths["a1"] = path
		f.notes.mu.Unlock()
		if body := f.linksBody(f.alexC, "cv"); !strings.Contains(body, `"path":"`+want+`"`) {
			t.Errorf("path %q: %s, want %s", path, body, want)
		}
	}
	f.setAddons()
	if body := f.linksBody(f.alexC, "cv"); body != `{"groups":[],"unavailable":[]}`+"\n" {
		t.Errorf("without addons = %s", body)
	}
}

// linkedByMe on a folder of 1000 files: one LinksMadeAmong query per 500
// nodes (the 1000 files and the folder: 3) and one question to the addon,
// whatever the number of links; only the caller's own visible links count.
func TestLinkedByMe(t *testing.T) {
	f := newLinksTest(t)
	alex, sam := f.alex.ID, f.admin.ID
	f.entry(200, nil, sam, "read")
	f.addNode("big", 200, "", "Big", true)
	f.exec(`WITH RECURSIVE k(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM k WHERE i < 999)
		INSERT INTO nodes (id, space_id, parent_id, name, is_dir) SELECT printf('f%04d', i), 200, 'big', printf('f%04d.txt', i), 0 FROM k`)
	f.exec(`INSERT INTO node_links (addon_id, object_id, node_id, space_id, created_by)
		SELECT 'notes', 'a1', id, 200, ? FROM nodes WHERE parent_id = 'big' AND id <> 'f0000'`, alex)
	f.exec(`INSERT INTO node_links (addon_id, object_id, node_id, space_id, created_by)
		SELECT 'notes', 's1', id, 200, ? FROM nodes WHERE parent_id = 'big'`, sam)
	f.notes.own("a1", alex, "Mine")
	f.notes.own("s1", sam, "Sam's")

	spy := &spyDB{DBTX: f.db}
	f.srv.q = store.New(spy)
	marked := func(c *http.Cookie) (int, bool) {
		t.Helper()
		rec := f.do(http.MethodGet, "/api/v1/nodes/big/children", nil, withCookie(c))
		wantStatus(t, rec, http.StatusOK)
		body := decodeAs[struct{ Children []nodeJSON }](t, rec)
		n, first := 0, false
		for _, c := range body.Children {
			if c.LinkedByMe {
				n++
				first = first || c.ID == "f0000"
			}
		}
		return n, first
	}
	if n, first := marked(f.alexC); n != 999 || first {
		t.Errorf("alex: %d marked (f0000 %v), want 999 without f0000", n, first)
	}
	if n := spy.count("LinksMadeAmong", sql.NullInt64{Int64: alex, Valid: true}); n != 3 {
		t.Errorf("%d LinksMadeAmong queries for 1000 files and their folder, want 3", n)
	}
	spy.mu.Lock()
	for _, c := range spy.calls {
		if c.Name == "LinksOfNode" || c.Name == "LinksOfObject" || c.Name == "ObjectsOfNode" {
			t.Errorf("%s query in a listing", c.Name)
		}
	}
	spy.mu.Unlock()
	if n := f.notes.asked(); n != 1 {
		t.Errorf("the addon was asked %d times, want 1", n)
	}
	samC := sessionCookieOf(t, f.login("admin", adminPassword, false))
	if n, first := marked(samC); n != 1000 || !first {
		t.Errorf("sam: %d marked (f0000 %v), want 1000", n, first)
	}

	// The object no longer visible to alex (or not his): no badge.
	f.notes.own("a1", sam, "Moved")
	if n, _ := marked(f.alexC); n != 0 {
		t.Errorf("%d marked once the object is not alex's", n)
	}
	f.notes.own("a1", alex, "Mine")
	// The addon in error, or too slow: no badge, the listing answers.
	f.setAddons(LinkingAddon{ID: "notes"})
	if n, _ := marked(f.alexC); n != 0 {
		t.Errorf("%d marked with the addon in error", n)
	}
	f.notes.mu.Lock()
	f.notes.delay = 3 * time.Second
	f.notes.mu.Unlock()
	f.setAddons(LinkingAddon{ID: "notes", Target: f.notes})
	if n, _ := marked(f.alexC); n != 0 {
		t.Errorf("%d marked with a slow addon", n)
	}
}

// Deleting an account deletes the links it made, in the same transaction
// (the objects they name go with it), and keeps the links others made; its
// personal files leave witnesses nobody sees as gone.
func TestLinksOfADeletedAccount(t *testing.T) {
	f := newLinksTest(t)
	alex := f.alex.ID
	samID := f.createUser(f.adminC, "sam", false)
	sp, err := f.srv.q.GetPersonalSpace(t.Context(), sql.NullInt64{Int64: samID, Valid: true})
	if err != nil {
		t.Fatal(err)
	}
	f.entry(200, nil, samID, "read")
	f.addFile("plan", 200, "", "plan.txt", "p")
	f.addFile("own", sp.ID, "", "own.txt", "o")
	f.notes.own("a1", alex, "Alex's")
	f.link(samID, "s1", "plan")
	f.link(samID, "s2", "own")
	f.link(alex, "a1", "plan")
	before := f.linksBody(f.alexC, "plan")

	wantStatus(t, f.do(http.MethodDelete, userPath(samID), nil, withCookie(f.adminC)), http.StatusNoContent)
	if n := f.count(`SELECT count(*) FROM node_links`); n != 1 {
		t.Errorf("%d links after the deletion, want 1 (alex's)", n)
	}
	if n := f.count(`SELECT count(*) FROM node_links WHERE created_by IS NULL`); n != 0 {
		t.Errorf("%d links without author, want 0", n)
	}
	f.wantSights(alex, "a1", "live:plan.txt:/plan.txt")
	f.wantSights(alex, "s2", "")
	f.wantSights(samID, "s1", "")
	if after := f.linksBody(f.alexC, "plan"); after != before {
		t.Errorf("alex's links changed: %s, then %s", before, after)
	}
}

// A mounted space that does not show hidden names hides them from the links
// too, as browsing and Recents do: a dot folder, and what is below it.
func TestLinksHideDotNamesOfAMount(t *testing.T) {
	f := newLinksTest(t)
	alex, sam := f.alex.ID, f.admin.ID
	f.exec(`INSERT INTO mounts (space_id, state, show_hidden) VALUES (?, 'ready', 0)`, f.mountedSpace)
	f.entry(f.mountedSpace, nil, alex, "read")
	f.addNode("cache", f.mountedSpace, "", ".cache", true)
	f.addNode("shown", f.mountedSpace, "", "Shown", true)
	f.addFile("deep", f.mountedSpace, "cache", "deep.bin", "d")
	f.addFile("dotfile", f.mountedSpace, "shown", ".env", "e")
	f.addFile("plain", f.mountedSpace, "shown", "a.txt", "a")
	for _, id := range []string{"cache", "deep", "dotfile", "plain"} {
		f.exec(`INSERT INTO node_links (addon_id, object_id, node_id, space_id, created_by, created_at)
			VALUES ('notes', ?, ?, ?, ?, 1)`, "o-"+id, id, f.mountedSpace, sam)
	}
	for _, id := range []string{"cache", "deep", "dotfile"} {
		f.wantSights(alex, "o-"+id, "unavailable")
	}
	f.wantSights(alex, "o-plain", "live:a.txt:/Shown/a.txt")

	// The mount shows hidden names: all of them are back.
	f.exec(`UPDATE mounts SET show_hidden = 1 WHERE space_id = ?`, f.mountedSpace)
	f.wantSights(alex, "o-cache", "live:.cache:/.cache")
	f.wantSights(alex, "o-deep", "live:deep.bin:/.cache/deep.bin")
	f.wantSights(alex, "o-dotfile", "live:.env:/Shown/.env")
}
