package api

import (
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
)

// A team space whose root is closed to alex, while folders below it are
// open to him (#321): the case of an import of Windows rights whose root
// rule gives another group read on "this folder only".

// outlineWorld is space 200, "Company", whose one root entry gives the
// admin read: nothing for alex. Below it:
//
//	Company/
//	  welcome.txt         a file at the root, granted to alex: never listed
//	  Accounting/         closed to alex (1,000,000 bytes inside)
//	  Inbox/              drop for alex
//	  Secret/             hidden, closed: never a passage
//	    Open below/       read for alex, unreachable
//	  Services/           closed: a passage
//	    HR/               read for alex (7 bytes inside)
//	    IT/               closed, leads nowhere
func outlineWorld(t *testing.T) *filesTest {
	t.Helper()
	f := usedWorld(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Company', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.admin.ID)
	f.addNode("o-welcome", 200, "", "welcome.txt", false)
	f.grant("o-welcome", "read")
	f.addNode("o-acc", 200, "", "Accounting", true)
	f.addNode("o-acc-f", 200, "o-acc", "ledger.ods", false)
	f.addNode("o-inbox", 200, "", "Inbox", true)
	f.grant("o-inbox", "drop")
	f.addNode("o-secret", 200, "", "Secret", true)
	f.addNode("o-secret-open", 200, "o-secret", "Open below", true)
	f.grant("o-secret-open", "read")
	f.exec(`UPDATE nodes SET inherit_acl = 0, hidden_without_access = 1 WHERE id = 'o-secret'`)
	f.addNode("o-svc", 200, "", "Services", true)
	f.addNode("o-hr", 200, "o-svc", "HR", true)
	f.grant("o-hr", "read")
	f.addNode("o-hr-f", 200, "o-hr", "staff.ods", false)
	f.addNode("o-it", 200, "o-svc", "IT", true)
	f.exec(`UPDATE nodes SET size = 1000000 WHERE id = 'o-acc-f'`)
	f.exec(`UPDATE nodes SET size = 7 WHERE id = 'o-hr-f'`)
	return f
}

type outlineListing struct {
	Space struct {
		ID             int64  `json:"id"`
		Access         string `json:"access"`
		UsedBytes      *int64 `json:"usedBytes"`
		QuotaUsedBytes *int64 `json:"quotaUsedBytes"`
	} `json:"space"`
	Access   string         `json:"access"`
	Path     []pathItemJSON `json:"path"`
	Children []struct {
		ID         string `json:"id"`
		IsDir      bool   `json:"isDir"`
		ChildCount *int64 `json:"childCount"`
		Passage    bool   `json:"passage"`
	} `json:"children"`
}

func (f *filesTest) outlineListing(path string) outlineListing {
	f.t.Helper()
	rec := f.do(http.MethodGet, path, nil, withCookie(f.alexC))
	wantStatus(f.t, rec, http.StatusOK)
	return decodeAs[outlineListing](f.t, rec)
}

func childIDs(l outlineListing) []string {
	ids := make([]string, len(l.Children))
	for i, c := range l.Children {
		ids[i] = c.ID
	}
	return ids
}

func TestSpaceListedForAFolderBelowAClosedRoot(t *testing.T) {
	t.Parallel()
	f := outlineWorld(t)
	rec := f.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	var found bool
	for _, sp := range decodeAs[struct {
		Spaces []struct {
			ID             int64  `json:"id"`
			Access         string `json:"access"`
			UsedBytes      *int64 `json:"usedBytes"`
			QuotaUsedBytes *int64 `json:"quotaUsedBytes"`
		} `json:"spaces"`
	}](t, rec).Spaces {
		if sp.ID != 200 {
			continue
		}
		found = true
		if sp.Access != "none" {
			t.Errorf("access = %q, want none", sp.Access)
		}
		if sp.UsedBytes != nil {
			t.Errorf("usedBytes = %d, want null: no figure about the whole space", *sp.UsedBytes)
		}
		if sp.QuotaUsedBytes != nil {
			t.Errorf("quotaUsedBytes = %d, want absent", *sp.QuotaUsedBytes)
		}
	}
	if !found {
		t.Fatal("GET /spaces does not list the space")
	}
	if got := homeUsed(t, f, 200); got != -2 {
		t.Errorf("GET /home: usedBytes = %d, want the space listed with null", got)
	}
}

func TestSpaceNotListedWithoutAFolderOpenBelow(t *testing.T) {
	t.Parallel()
	f := outlineWorld(t)
	// Only the file at the root and the folder under the hidden one are left.
	f.exec(`DELETE FROM acl_entries WHERE space_id = 200 AND node_id IN ('o-inbox', 'o-hr')`)
	if got := spacesUsed(t, f, f.alexC, 200); got != -1 {
		t.Errorf("GET /spaces lists the space (%d)", got)
	}
	if got := homeUsed(t, f, 200); got != -1 {
		t.Errorf("GET /home lists the space (%d)", got)
	}
	rec := f.do(http.MethodGet, "/api/v1/spaces/200/children", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusNotFound)
}

func TestSpaceListedForAFolderInTheTrashIsNot(t *testing.T) {
	t.Parallel()
	f := outlineWorld(t)
	f.exec(`DELETE FROM acl_entries WHERE space_id = 200 AND node_id = 'o-inbox'`)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id IN ('o-svc', 'o-hr', 'o-hr-f', 'o-it')`)
	if got := spacesUsed(t, f, f.alexC, 200); got != -1 {
		t.Errorf("GET /spaces lists the space for a folder in the trash (%d)", got)
	}
}

func TestClosedRootShowsTheWayOnly(t *testing.T) {
	t.Parallel()
	f := outlineWorld(t)
	root := f.outlineListing("/api/v1/spaces/200/children")
	if root.Access != "none" || root.Space.Access != "none" {
		t.Errorf("access = %q, space access = %q, want none", root.Access, root.Space.Access)
	}
	if got, want := childIDs(root), []string{"o-inbox", "o-svc"}; !slices.Equal(got, want) {
		t.Fatalf("root children = %v, want %v (no file, no closed or hidden folder)", got, want)
	}
	for _, c := range root.Children {
		// A passage tells no count of what is inside it (review of #336).
		if c.ID == "o-svc" && (c.ChildCount != nil || !c.Passage) {
			t.Errorf("Services: count %v, passage %v; want no count, a passage", c.ChildCount, c.Passage)
		}
		if c.ID == "o-inbox" && (c.ChildCount == nil || c.Passage) {
			t.Errorf("Inbox: count %v, passage %v; want a count, not a passage", c.ChildCount, c.Passage)
		}
	}
	if root.Space.UsedBytes != nil || root.Space.QuotaUsedBytes != nil {
		t.Errorf("the listing's space has figures: %v, %v", root.Space.UsedBytes, root.Space.QuotaUsedBytes)
	}

	svc := f.outlineListing("/api/v1/nodes/o-svc/children")
	if got, want := childIDs(svc), []string{"o-hr"}; !slices.Equal(got, want) {
		t.Errorf("Services children = %v, want %v", got, want)
	}
	if svc.Access != "none" || len(svc.Path) != 1 || svc.Path[0].ID != "o-svc" {
		t.Errorf("Services: access %q, path %v", svc.Access, svc.Path)
	}

	hr := f.outlineListing("/api/v1/nodes/o-hr/children")
	if got, want := childIDs(hr), []string{"o-hr-f"}; hr.Access != "read" || !slices.Equal(got, want) {
		t.Errorf("HR: access %q, children %v, want read and %v", hr.Access, got, want)
	}

	// A closed folder, a hidden one and what is under it stay unknown, as
	// do the file at the root and a folder that leads nowhere.
	for _, id := range []string{"o-acc", "o-secret", "o-secret-open", "o-it", "o-welcome", "o-inbox"} {
		rec := f.do(http.MethodGet, "/api/v1/nodes/"+id+"/children", nil, withCookie(f.alexC))
		wantStatus(t, rec, http.StatusNotFound)
	}
	for _, id := range []string{"o-welcome", "o-svc"} {
		rec := f.do(http.MethodGet, "/api/v1/nodes/"+id, nil, withCookie(f.alexC))
		wantStatus(t, rec, http.StatusNotFound)
	}
}

// Nothing can be changed at the root or in a passage: the server answers as
// it always has to a folder the person cannot open.
func TestClosedRootAndPassagesRefuseWrites(t *testing.T) {
	t.Parallel()
	f := outlineWorld(t)
	before := f.snapshot()
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": 200, "parentId": nil, "name": "New"}},
		{http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": 200, "parentId": "o-svc", "name": "New"}},
		{http.MethodPatch, "/api/v1/nodes/o-svc", map[string]any{"name": "Renamed"}},
		{http.MethodPatch, "/api/v1/nodes/o-hr", map[string]any{"name": "Renamed"}},
		{http.MethodPatch, "/api/v1/nodes/o-hr", map[string]any{"parentId": nil}},
		{http.MethodDelete, "/api/v1/nodes/o-svc", nil},
		{http.MethodDelete, "/api/v1/nodes/o-hr", nil},
		{http.MethodDelete, "/api/v1/nodes/o-inbox", nil},
	} {
		rec := f.do(c.method, c.path, c.body, withCookie(f.alexC))
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d, want a refusal", c.method, c.path, rec.Code)
		}
	}
	if after := f.snapshot(); after != before {
		t.Errorf("something changed:\nbefore %s\nafter  %s", before, after)
	}
}

func TestClosedRootRefusesUploads(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	u.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Company', 'managed')`)
	u.addNode("o-svc", 200, "", "Services", true)
	u.addNode("o-hr", 200, "o-svc", "HR", true)
	u.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'o-hr', 'user', ?, 'write')`, u.alex.ID)
	for _, parent := range []string{"", "o-svc"} {
		meta := []string{"spaceId", "200", "filename", "a.txt"}
		if parent != "" {
			meta = append(meta, "parentId", parent)
		}
		rec := u.create(u.alexC, 3, tusMeta(meta...))
		if rec.Code < 400 {
			t.Errorf("upload into %q: %d, want a refusal", parent, rec.Code)
		}
	}
	// In HR itself, the upload is taken.
	rec := u.create(u.alexC, 3, tusMeta("spaceId", "200", "filename", "a.txt", "parentId", "o-hr"))
	wantStatus(t, rec, http.StatusCreated)
}

// A mounted space that hides its dot names: a dot folder is never on the way.
func TestClosedRootOfAMountedSpaceHidingDotNames(t *testing.T) {
	t.Parallel()
	f := usedWorld(t)
	m := f.mountedSpace
	f.exec(`DELETE FROM acl_entries WHERE space_id = ? AND node_id IS NULL`, m)
	f.exec(`INSERT INTO nodes (id, space_id, name, is_dir, rel_path) VALUES ('m-pub', ?, 'Public', 1, 'Public')`, m)
	f.exec(`UPDATE nodes SET parent_id = 'm-dotdir' WHERE id = 'm-under-dot'`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, 'm-dotdir', 'user', ?, 'read'), (?, 'm-pub', 'user', ?, 'read')`,
		m, f.alex.ID, m, f.alex.ID)
	path := "/api/v1/spaces/" + strconv.FormatInt(m, 10) + "/children"
	if got, want := childIDs(f.outlineListing(path)), []string{"m-pub"}; !slices.Equal(got, want) {
		t.Errorf("root children = %v, want %v", got, want)
	}
	f.exec(`UPDATE mounts SET show_hidden = 1 WHERE space_id = ?`, m)
	if got, want := childIDs(f.outlineListing(path)), []string{"m-dotdir", "m-pub"}; !slices.Equal(got, want) {
		t.Errorf("root children once dot names are shown = %v, want %v", got, want)
	}
}

// deepWorld is space 200, closed to alex, with Services/Sub/HR and read on HR
// only: Services and Sub are passages. Sub carries recognisable dates.
func deepWorld(t *testing.T) *filesTest {
	t.Helper()
	f := usedWorld(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Company', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.admin.ID)
	f.addNode("r-svc", 200, "", "Services", true)
	f.addNode("r-sub", 200, "r-svc", "Sub", true)
	f.addNode("r-other", 200, "r-sub", "Other closed", true)
	f.addNode("r-file", 200, "r-sub", "pay.ods", false)
	f.addNode("r-hr", 200, "r-sub", "HR", true)
	f.grant("r-hr", "read")
	f.exec(`UPDATE nodes SET created_at = 1000000000, updated_at = 1234567890 WHERE id IN ('r-svc', 'r-sub')`)
	return f
}

// passageNodes decodes the children and the folder of a listing as raw
// fields, keyed by id.
func passageNodes(t *testing.T, f *filesTest, path string) map[string]map[string]any {
	t.Helper()
	rec := f.do(http.MethodGet, path, nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	var l struct {
		Folder   map[string]any   `json:"folder"`
		Children []map[string]any `json:"children"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, c := range l.Children {
		out[c["id"].(string)] = c
	}
	if l.Folder != nil {
		out["folder"] = l.Folder
	}
	return out
}

// wantPassage fails unless n is a passage that shows its id, its name, that
// it is a folder and a passage, and nothing that tells more.
func wantPassage(t *testing.T, where string, n map[string]any) {
	t.Helper()
	if n == nil {
		t.Errorf("%s: missing", where)
		return
	}
	if n["passage"] != true || n["isDir"] != true {
		t.Errorf("%s: passage %v, isDir %v", where, n["passage"], n["isDir"])
	}
	for _, k := range []string{"createdAt", "modifiedAt", "childCount"} {
		if _, ok := n[k]; ok {
			t.Errorf("%s shows its %s: %v", where, k, n)
		}
	}
	for _, k := range []string{"favorite", "linkedByMe", "shared"} {
		if n[k] != false {
			t.Errorf("%s: %s = %v", where, k, n[k])
		}
	}
	if n["size"] != float64(0) || n["mime"] != "" || n["thumbnail"] != "none" {
		t.Errorf("%s: size %v, mime %v, thumbnail %v", where, n["size"], n["mime"], n["thumbnail"])
	}
}

// A passage shows no more than its name in the path of a folder below it
// already told, at every level: no dates, no count (review of #336). A
// folder open to the person keeps them.
func TestPassageShowsNoDates(t *testing.T) {
	t.Parallel()
	f := deepWorld(t)
	f.exec(`INSERT INTO favorites (user_id, node_id) VALUES (?, 'r-sub')`, f.alex.ID)
	root := passageNodes(t, f, "/api/v1/spaces/200/children")
	wantPassage(t, "Services at the root", root["r-svc"])
	svc := passageNodes(t, f, "/api/v1/nodes/r-svc/children")
	wantPassage(t, "Services as the folder of its listing", svc["folder"])
	wantPassage(t, "Sub in Services", svc["r-sub"])
	sub := passageNodes(t, f, "/api/v1/nodes/r-sub/children")
	wantPassage(t, "Sub as the folder of its listing", sub["folder"])
	if hr := sub["r-hr"]; hr == nil || hr["passage"] != nil || hr["modifiedAt"] == nil || hr["childCount"] == nil {
		t.Errorf("HR, open to alex, should keep its dates and count: %v", hr)
	}
	for _, p := range []string{"/api/v1/spaces/200/children", "/api/v1/nodes/r-svc/children", "/api/v1/nodes/r-sub/children"} {
		rec := f.do(http.MethodGet, p, nil, withCookie(f.alexC))
		if body := rec.Body.String(); strings.Contains(body, "2009-02-13") || strings.Contains(body, "2001-09-09") {
			t.Errorf("%s shows a passage's date: %s", p, body)
		}
	}
}

// In a mounted space, a passage's modifiedAt would follow the disk, and say
// when something was added to or taken from a closed folder: it is not sent.
func TestPassageOfAMountedSpaceShowsNoDiskDate(t *testing.T) {
	t.Parallel()
	f := usedWorld(t)
	m := f.mountedSpace
	f.exec(`DELETE FROM acl_entries WHERE space_id = ? AND node_id IS NULL`, m)
	f.exec(`INSERT INTO nodes (id, space_id, name, is_dir, rel_path, created_at, updated_at) VALUES ('m-way', ?, 'Way', 1, 'Way', 1000000000, 1234567890)`, m)
	f.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, rel_path) VALUES ('m-way-open', ?, 'm-way', 'Open', 1, 'Way/Open')`, m)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, 'm-way-open', 'user', ?, 'read')`, m, f.alex.ID)
	root := passageNodes(t, f, "/api/v1/spaces/"+strconv.FormatInt(m, 10)+"/children")
	wantPassage(t, "Way at the mounted root", root["m-way"])
	way := passageNodes(t, f, "/api/v1/nodes/m-way/children")
	wantPassage(t, "Way as the folder of its listing", way["folder"])
	if way["m-way-open"] == nil {
		t.Errorf("Open is not listed in Way: %v", way)
	}
}

// Nothing is remembered: losing the grant closes the passages and unlists
// the space on the next request.
func TestLosingTheGrantClosesThePassagesAtOnce(t *testing.T) {
	t.Parallel()
	f := deepWorld(t)
	wantStatus(t, f.do(http.MethodGet, "/api/v1/nodes/r-sub/children", nil, withCookie(f.alexC)), http.StatusOK)
	f.exec(`DELETE FROM acl_entries WHERE node_id = 'r-hr'`)
	wantStatus(t, f.do(http.MethodGet, "/api/v1/nodes/r-sub/children", nil, withCookie(f.alexC)), http.StatusNotFound)
	wantStatus(t, f.do(http.MethodGet, "/api/v1/spaces/200/children", nil, withCookie(f.alexC)), http.StatusNotFound)
	if got := spacesUsed(t, f, f.alexC, 200); got != -1 {
		t.Errorf("space still listed (%d)", got)
	}
}

// The space object GET /spaces gives for a closed root is the one a listing
// of the open folder gives: nothing more about the space.
func TestClosedRootSpaceObjectSameAsInTheOpenFolder(t *testing.T) {
	t.Parallel()
	f := deepWorld(t)
	rec := f.do(http.MethodGet, "/api/v1/nodes/r-hr/children", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	var listing struct {
		Space map[string]any `json:"space"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listing); err != nil {
		t.Fatal(err)
	}
	rec = f.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	var all struct {
		Spaces []map[string]any `json:"spaces"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &all); err != nil {
		t.Fatal(err)
	}
	delete(listing.Space, "scan")
	for _, sp := range all.Spaces {
		if sp["id"] == float64(200) {
			delete(sp, "scan")
			a, _ := json.Marshal(sp)
			b, _ := json.Marshal(listing.Space)
			if string(a) != string(b) {
				t.Errorf("GET /spaces: %s\nlisting of HR: %s", a, b)
			}
			return
		}
	}
	t.Fatal("space 200 not listed")
}

// The outline reads the person's own entries first (review of #336): a
// grant through a group opens the way as one of their own, an entry of
// level none or of someone else opens nothing, and a person of no group in
// a space without grants for them is not listed.
func TestOutlineReadsTheGrantsOfThePersonAndTheirGroups(t *testing.T) {
	t.Parallel()
	f := deepWorld(t)
	f.exec(`DELETE FROM acl_entries WHERE node_id = 'r-hr'`)
	f.exec(`INSERT INTO groups (id, name) VALUES (1, 'Staff'), (2, 'Others')`)
	f.exec(`INSERT INTO group_members (group_id, user_id) VALUES (1, ?)`, f.alex.ID)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES
		(200, 'r-other', 'user', ?, 'none'), (200, 'r-other', 'group', 2, 'read'), (200, 'r-other', 'user', ?, 'full')`, f.alex.ID, f.admin.ID)
	if got := spacesUsed(t, f, f.alexC, 200); got != -1 {
		t.Fatalf("space listed without a grant of alex or his groups (%d)", got)
	}
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'r-hr', 'group', 1, 'read')`)
	if got, want := childIDs(f.outlineListing("/api/v1/nodes/r-sub/children")), []string{"r-hr"}; !slices.Equal(got, want) {
		t.Errorf("Sub children = %v, want %v", got, want)
	}
	if got := spacesUsed(t, f, f.alexC, 200); got == -1 {
		t.Error("space not listed for a grant of a group of alex")
	}
}

// A way down only runs through nodes of its own space (review of #336).
// The foreign keys keep an access entry and a node's parent in the node's
// space, so the database cannot hold the case: wayDown is fed it directly,
// as OutlineNodes would return it if they did not (it follows parent_id
// whatever the space).
func TestWayDownStaysInItsSpace(t *testing.T) {
	t.Parallel()
	node := func(id string, space int64, parent string) store.Node {
		return store.Node{ID: id, SpaceID: space, Name: id, IsDir: true, ParentID: sql.NullString{String: parent, Valid: parent != ""}}
	}
	ix := newACLIndex(nil)
	byID := map[string]store.Node{
		"top":   node("top", 200, ""),
		"in":    node("in", 200, "top"),
		"other": node("other", 201, ""),
		"below": node("below", 200, "other"),
		"stray": node("stray", 201, "top"),
	}
	if way, ok := wayDown(byID, ix, 200, "in"); !ok || len(way) != 2 || way[0].ID != "top" || way[1].ID != "in" {
		t.Errorf("way to in = %v, %v; want top, in", way, ok)
	}
	for _, id := range []string{"below", "stray", "other"} {
		if way, ok := wayDown(byID, ix, 200, id); ok {
			t.Errorf("way to %s crosses space 201: %v", id, way)
		}
	}
}

// The path of a listing says which of its folders are passages, so that the
// web offers none of them as a target of a move or a drop (review of #336).
func TestPathSaysWhichFoldersArePassages(t *testing.T) {
	t.Parallel()
	f := deepWorld(t)
	flags := func(c *http.Cookie, path string) map[string]bool {
		t.Helper()
		rec := f.do(http.MethodGet, path, nil, withCookie(c))
		wantStatus(t, rec, http.StatusOK)
		out := map[string]bool{}
		for _, p := range decodeAs[outlineListing](t, rec).Path {
			out[p.ID] = p.Passage
		}
		return out
	}
	want := map[string]bool{"r-svc": true, "r-sub": true, "r-hr": false}
	if got := flags(f.alexC, "/api/v1/nodes/r-hr/children"); !maps.Equal(got, want) {
		t.Errorf("path of HR for alex = %v, want %v", got, want)
	}
	if got, want := flags(f.alexC, "/api/v1/nodes/r-sub/children"), map[string]bool{"r-svc": true, "r-sub": true}; !maps.Equal(got, want) {
		t.Errorf("path of Sub for alex = %v, want %v", got, want)
	}
	if got, want := flags(f.adminC, "/api/v1/nodes/r-hr/children"), map[string]bool{"r-svc": false, "r-sub": false, "r-hr": false}; !maps.Equal(got, want) {
		t.Errorf("path of HR for the admin = %v, want %v", got, want)
	}
}
