package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/space"
)

// storageFixture is the space the Storage tests read.
//
// Alex's personal space: Photos (two copies of one photo, three years
// old), Docs, a text file at the root, two files of one size without a hash
// (as before 0.2), and a trashed archive.
//
// The team space 200: Alex and Sam may read its root. Public holds pub.pdf.
// Secret cuts inheritance, is hidden without access and gives Sam read
// only: it holds sec.pdf (a copy of pub.pdf), big.iso, and Open, which gives
// Alex read again below the dead end, with open.txt.
//
// The mounted space 100: Alex may read it; .cache (hidden, shown by no
// mount here) holds c.bin; v.mkv is at its root.
type storageFixture struct {
	*filesTest
	samID int64
	samC  *http.Cookie
	now   time.Time
}

func newStorageFixture(t *testing.T) *storageFixture {
	t.Helper()
	f := &storageFixture{filesTest: newFilesTest(t), now: time.Now()}
	f.samID = f.createUser(f.adminC, "sam", false)
	f.samC = sessionCookieOf(t, f.login("sam", userPassword, false))
	years := func(n int) int64 { return f.now.Add(-time.Duration(n) * 366 * 24 * time.Hour).Unix() }
	put := func(id string, sp int64, parent, name string, size int64, mime, sha string, updated int64) {
		var p, h any
		if parent != "" {
			p = parent
		}
		if sha != "" {
			h = sha
		}
		f.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, sha256, created_at, updated_at)
			VALUES (?, ?, ?, ?, 0, ?, ?, ?, ?, ?)`, id, sp, p, name, size, mime, h, updated, updated)
	}
	a := f.alexSpace
	f.addNode("photos", a, "", "Photos", true)
	f.addNode("docs", a, "", "Docs", true)
	put("p1", a, "photos", "beach.jpg", 3000, "image/jpeg", strings.Repeat("a", 64), years(4))
	put("p2", a, "photos", "beach (2).jpg", 3000, "image/jpeg", strings.Repeat("a", 64), years(3))
	put("d1", a, "docs", "invoice.PDF", 500, "application/pdf", strings.Repeat("b", 64), f.now.Unix())
	put("r1", a, "", "notes.txt", 100, "text/plain", "", f.now.Unix())
	put("q1", a, "docs", "old-1.bin", 42, "", "", years(1))
	put("q2", a, "docs", "old-2.bin", 42, "", "", years(1))
	put("e1", a, "", "empty-1", 0, "", strings.Repeat("e", 64), f.now.Unix())
	put("e2", a, "", "empty-2", 0, "", strings.Repeat("e", 64), f.now.Unix())
	put("t1", a, "", "old.zip", 700, "application/zip", "", f.now.Unix())
	f.exec(`UPDATE nodes SET deleted_at = ?, trash_batch = 'b1' WHERE id = 't1'`, f.now.Unix())
	f.exec(`DELETE FROM hash_jobs`) // as files of before 0.2: nothing queued yet

	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.grant("", "read")
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.samID)
	f.addNode("public", 200, "", "Public", true)
	f.addNode("secret", 200, "", "Secret", true)
	f.addNode("open", 200, "secret", "Open", true)
	f.exec(`UPDATE nodes SET inherit_acl = 0, hidden_without_access = 1 WHERE id = 'secret'`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'secret', 'user', ?, 'read')`, f.samID)
	f.grant("open", "read")
	put("pub", 200, "public", "pub.pdf", 2000, "application/pdf", strings.Repeat("c", 64), f.now.Unix())
	put("sec", 200, "secret", "sec.pdf", 2000, "application/pdf", strings.Repeat("c", 64), f.now.Unix())
	put("big", 200, "secret", "big.iso", 9000, "application/x-iso9660-image", "", years(6))
	put("otx", 200, "open", "open.txt", 50, "text/plain", "", f.now.Unix())
	// A copy of pub.pdf in Public that cuts inheritance: only the admin may
	// read it.
	put("lck", 200, "public", "locked.pdf", 2000, "application/pdf", strings.Repeat("c", 64), f.now.Unix())
	f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = 'lck'`)

	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (100, NULL, 'user', ?, 'read')`, f.alex.ID)
	f.exec(`INSERT INTO mounts (space_id, state, show_hidden) VALUES (100, 'ready', 0)`)
	f.srv.openMount = func(int64) (space.Space, error) { return nil, nil }
	f.addNode("cache", 100, "", ".cache", true)
	put("cbin", 100, "cache", "c.bin", 800, "", "", f.now.Unix())
	put("mkv", 100, "", "v.mkv", 600, "video/x-matroska", "", f.now.Unix())
	return f
}

type storageReportBody struct {
	Space        storageSpaceJSON    `json:"space"`
	Categories   []categoryUsageJSON `json:"categories"`
	TotalBytes   int64               `json:"totalBytes"`
	TotalFiles   int64               `json:"totalFiles"`
	Extensions   []storageExtension  `json:"extensions"`
	BiggestFiles []placedJSON        `json:"biggestFiles"`
	Folders      []storageItemJSON   `json:"folders"`
	RootFiles    rootFilesJSON       `json:"rootFiles"`
	Old          oldFilesJSON        `json:"old"`
	Partial      bool                `json:"partial"`
	ComputedAt   string              `json:"computedAt"`
}

func (f *storageFixture) report(c *http.Cookie, query string) storageReportBody {
	f.t.Helper()
	rec := f.do(http.MethodGet, "/api/v1/storage/report"+query, nil, withCookie(c))
	wantStatus(f.t, rec, http.StatusOK)
	return decodeAs[storageReportBody](f.t, rec)
}

func (f *storageFixture) folder(c *http.Cookie, id string) storageFolderJSON {
	f.t.Helper()
	rec := f.do(http.MethodGet, "/api/v1/storage/folders/"+id, nil, withCookie(c))
	wantStatus(f.t, rec, http.StatusOK)
	return decodeAs[storageFolderJSON](f.t, rec)
}

func (f *storageFixture) duplicates(c *http.Cookie, query string) duplicatesJSON {
	f.t.Helper()
	rec := f.do(http.MethodGet, "/api/v1/storage/duplicates"+query, nil, withCookie(c))
	wantStatus(f.t, rec, http.StatusOK)
	return decodeAs[duplicatesJSON](f.t, rec)
}

func storagePlaced(nodes []placedJSON) string {
	out := make([]string, len(nodes))
	for i, n := range nodes {
		out[i] = n.Name
		if len(n.Path) > 0 {
			out[i] = n.Path[len(n.Path)-1].Name + "/" + n.Name
		}
	}
	return strings.Join(out, ",")
}

func itemNames(items []storageItemJSON) string {
	out := make([]string, len(items))
	for i, n := range items {
		out[i] = fmt.Sprintf("%s=%d/%d", n.Name, n.TotalBytes, n.TotalFiles)
	}
	return strings.Join(out, ",")
}

func categoryLine(cats []categoryUsageJSON) string {
	var out []string
	for _, c := range cats {
		out = append(out, fmt.Sprintf("%s=%d/%d", c.Category, c.Bytes, c.Files))
	}
	return strings.Join(out, ",")
}

// The report of the caller's own space: every number, the trash line, the
// old files of each age, and the duplicates with the files of before 0.2
// queued and counted.
func TestStorageReportOwnSpace(t *testing.T) {
	f := newStorageFixture(t)
	rep := f.report(f.alexC, "")
	if rep.Space.ID != f.alexSpace || rep.Space.Kind != "personal" || rep.Partial {
		t.Fatalf("space %+v, partial %v", rep.Space, rep.Partial)
	}
	if got, want := categoryLine(rep.Categories), "image=6000/2,video=0/0,audio=0/0,document=600/2,archive=0/0,other=84/4,trash=700/1"; got != want {
		t.Errorf("categories %s, want %s", got, want)
	}
	if rep.TotalBytes != 7384 || rep.TotalFiles != 9 {
		t.Errorf("total %d B / %d files, want 7384 / 9", rep.TotalBytes, rep.TotalFiles)
	}
	if got := fmt.Sprint(rep.Extensions); got != "[{jpg 2 6000} {pdf 1 500} {txt 1 100} {bin 2 84} { 2 0}]" {
		t.Errorf("extensions %s", got)
	}
	if got := storagePlaced(rep.BiggestFiles); got != "Photos/beach (2).jpg,Photos/beach.jpg,Docs/invoice.PDF,notes.txt,Docs/old-1.bin,Docs/old-2.bin,empty-1,empty-2" {
		t.Errorf("biggest %s", got)
	}
	if got := itemNames(rep.Folders); got != "Photos=6000/2,Docs=584/3" {
		t.Errorf("folders %s", got)
	}
	if rep.Folders[0].ChildCount == nil || *rep.Folders[0].ChildCount != 2 || rep.Folders[0].SpaceID != f.alexSpace {
		t.Errorf("Photos %+v", rep.Folders[0].nodeJSON)
	}
	if rep.RootFiles != (rootFilesJSON{Files: 3, Bytes: 100}) {
		t.Errorf("root files %+v", rep.RootFiles)
	}
	if rep.Old.OlderThan != "1y" || rep.Old.Files != 4 || rep.Old.Bytes != 6084 {
		t.Errorf("old %+v", rep.Old)
	}
	for q, want := range map[string]string{"?olderThan=2y": "2y 2 6000 Photos/beach (2).jpg,Photos/beach.jpg",
		"?olderThan=5y": "5y 0 0 ", "?olderThan=1y&space=" + fmt.Sprint(f.alexSpace): "1y 4 6084 Photos/beach (2).jpg,Photos/beach.jpg,Docs/old-1.bin,Docs/old-2.bin"} {
		o := f.report(f.alexC, q).Old
		if got := fmt.Sprintf("%s %d %d %s", o.OlderThan, o.Files, o.Bytes, storagePlaced(o.Biggest)); got != want {
			t.Errorf("%s: old %s, want %s", q, got, want)
		}
	}
	if got := rep.BiggestFiles[0]; got.SpaceName == "" || got.SpaceKind != "personal" || got.Path[0].ID != "photos" {
		t.Errorf("placed %+v", got)
	}

	dup := f.duplicates(f.alexC, "")
	if len(dup.Groups) != 1 || dup.WastedBytes != 3000 || dup.NextCursor != nil {
		t.Fatalf("duplicates %+v", dup)
	}
	g := dup.Groups[0]
	if g.SHA256 != strings.Repeat("a", 64) || g.Size != 3000 || g.WastedBytes != 3000 || storagePlaced(g.Copies) != "Photos/beach.jpg,Photos/beach (2).jpg" {
		t.Errorf("group %+v", g)
	}
	// The two files of one size without a hash were queued by the report,
	// and wait: the empty files are never grouped (types.ts).
	if dup.Hashing != 2 || f.count(`SELECT count(*) FROM hash_jobs`) != 2 {
		t.Errorf("hashing %d, %d jobs; want 2", dup.Hashing, f.count(`SELECT count(*) FROM hash_jobs`))
	}

	fold := f.folder(f.alexC, "docs")
	if fold.Folder.Name != "Docs" || fold.Folder.TotalBytes != 584 || len(fold.Path) != 0 || fold.Partial {
		t.Errorf("folder %+v", fold)
	}
	if got := itemNames(fold.Children); got != "invoice.PDF=500/1,old-1.bin=42/1,old-2.bin=42/1" {
		t.Errorf("children %s", got)
	}
}

// The leak test of #135: two accounts and a hidden subfolder. Nothing of
// what Alex cannot reach shows in a number, a list, a folder size or a
// duplicate group; Sam, who may read Secret, sees it all.
func TestStorageReportHidesWhatTheCallerCannotReach(t *testing.T) {
	f := newStorageFixture(t)
	team := "?space=200"
	rep := f.report(f.alexC, team)
	if rep.TotalBytes != 2000 || rep.TotalFiles != 1 || itemNames(rep.Folders) != "Public=2000/1" ||
		storagePlaced(rep.BiggestFiles) != "Public/pub.pdf" || fmt.Sprint(rep.Extensions) != "[{pdf 1 2000}]" ||
		rep.Old.Files != 0 || rep.RootFiles.Files != 0 || rep.Categories[len(rep.Categories)-1].Bytes != 0 {
		t.Errorf("Alex's report of the team space betrays Secret: %+v", rep)
	}
	if d := f.duplicates(f.alexC, team); len(d.Groups) != 0 || d.WastedBytes != 0 || d.Hashing != 0 {
		t.Errorf("Alex's duplicates pair pub.pdf with a copy he cannot reach: %+v", d)
	}
	for _, id := range []string{"secret", "open", "sec", "nope", "pub"} {
		wantError(t, f.do(http.MethodGet, "/api/v1/storage/folders/"+id, nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	}
	if got := itemNames(f.folder(f.alexC, "public").Children); got != "pub.pdf=2000/1" {
		t.Errorf("Public lists %s", got)
	}

	rep = f.report(f.samC, team)
	if rep.TotalBytes != 13050 || itemNames(rep.Folders) != "Secret=11050/3,Public=2000/1" || rep.Old.Files != 1 {
		t.Errorf("Sam's report: %+v", rep)
	}
	if d := f.duplicates(f.samC, team); len(d.Groups) != 1 || storagePlaced(d.Groups[0].Copies) != "Public/pub.pdf,Secret/sec.pdf" {
		t.Errorf("Sam's duplicates: %+v", d)
	}
	fold := f.folder(f.samC, "open")
	if fold.Folder.TotalBytes != 50 || len(fold.Path) != 1 || fold.Path[0].ID != "secret" || itemNames(fold.Children) != "open.txt=50/1" {
		t.Errorf("Sam's Open: %+v", fold)
	}

	// The mounted space: a dot folder hides its subtree.
	rep = f.report(f.alexC, "?space=100")
	if rep.TotalBytes != 600 || len(rep.Folders) != 0 || rep.RootFiles.Files != 1 {
		t.Errorf("mounted report shows .cache: %+v", rep)
	}
	wantError(t, f.do(http.MethodGet, "/api/v1/storage/folders/cache", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")

	// The admin sees no content of another account's personal space.
	for _, path := range []string{"/api/v1/storage/report?space=" + fmt.Sprint(f.alexSpace),
		"/api/v1/storage/duplicates?space=" + fmt.Sprint(f.alexSpace), "/api/v1/storage/folders/photos"} {
		wantError(t, f.do(http.MethodGet, path, nil, withCookie(f.adminC)), http.StatusNotFound, "not_found")
	}
	if rep := f.report(f.adminC, team); rep.TotalBytes != 15050 || itemNames(rep.Folders) != "Secret=11050/3,Public=4000/2" {
		t.Errorf("the admin's team report: %d B", rep.TotalBytes)
	}
}

// Bad parameters, unknown spaces and an offline mount.
func TestStorageReportErrors(t *testing.T) {
	f := newStorageFixture(t)
	for _, path := range []string{"/api/v1/storage/report?olderThan=3y", "/api/v1/storage/report?olderThan=",
		"/api/v1/storage/duplicates?cursor=x", "/api/v1/storage/duplicates?cursor=o:-1", "/api/v1/storage/duplicates?cursor="} {
		wantError(t, f.do(http.MethodGet, path, nil, withCookie(f.alexC)), http.StatusBadRequest, "bad_request")
	}
	for _, path := range []string{"/api/v1/storage/report?space=999", "/api/v1/storage/report?space=x",
		"/api/v1/storage/duplicates?space=" + fmt.Sprint(f.adminSpace), "/api/v1/storage/folders/p1", "/api/v1/storage/folders/t1"} {
		wantError(t, f.do(http.MethodGet, path, nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	}
	f.srv.openMount = func(int64) (space.Space, error) { return nil, errors.New("offline") }
	wantError(t, f.do(http.MethodGet, "/api/v1/storage/report?space=100", nil, withCookie(f.alexC)), http.StatusServiceUnavailable, "space_offline")
	wantError(t, f.do(http.MethodGet, "/api/v1/storage/folders/cache", nil, withCookie(f.alexC)), http.StatusServiceUnavailable, "space_offline")
	if d := f.duplicates(f.alexC, "?cursor=o:50"); len(d.Groups) != 0 || d.NextCursor != nil || d.WastedBytes != 3000 {
		t.Errorf("a page past the end: %+v", d)
	}
}

// An answer is kept a minute per caller and space; the caller's trash, its
// undo and an emptied trash drop it. Past the budget the answer is partial
// and counts only what was read.
func TestStorageReportMemoAndBudget(t *testing.T) {
	f := newStorageFixture(t)
	before := f.report(f.alexC, "")
	put := `INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size) VALUES ('late', ?, NULL, 'late.bin', 0, 5)`
	f.exec(put, f.alexSpace)
	if got := f.report(f.alexC, ""); got.TotalBytes != before.TotalBytes || got.ComputedAt != before.ComputedAt {
		t.Errorf("not kept: %d B, want %d", got.TotalBytes, before.TotalBytes)
	}
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/late", nil, withCookie(f.alexC)), http.StatusNoContent)
	if got := f.report(f.alexC, ""); got.Categories[6].Bytes != 705 || got.TotalBytes != before.TotalBytes+5 {
		t.Errorf("after the trash: trash %d B, total %d", got.Categories[6].Bytes, got.TotalBytes)
	}
	wantStatus(t, f.do(http.MethodPost, "/api/v1/nodes/late/restore", nil, withCookie(f.alexC)), http.StatusOK)
	if got := f.report(f.alexC, ""); got.Categories[5].Bytes != 89 {
		t.Errorf("after the restore: other %d B", got.Categories[5].Bytes)
	}
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/trash", nil, withCookie(f.alexC)), http.StatusNoContent)
	if got := f.report(f.alexC, ""); got.Categories[6].Files != 0 {
		t.Errorf("after the emptied trash: trash %+v", got.Categories[6])
	}

	// The stars are the caller's, read at each answer: not kept with it,
	// and not shared with another caller of the same space.
	f.exec(`INSERT INTO favorites (user_id, node_id) VALUES (?, 'pub'), (?, 'public')`, f.samID, f.samID)
	if r := f.report(f.samC, "?space=200"); !r.BiggestFiles[1].Favorite || !r.Folders[1].Favorite || r.BiggestFiles[0].Favorite {
		t.Errorf("Sam's stars: %+v / %+v", r.BiggestFiles, r.Folders)
	}
	if r := f.report(f.alexC, "?space=200"); r.BiggestFiles[0].Favorite || r.Folders[0].Favorite {
		t.Errorf("Alex sees Sam's stars: %+v", r.BiggestFiles[0])
	}
	f.exec(`INSERT INTO favorites (user_id, node_id) VALUES (?, 'p1'), (?, 'photos')`, f.alex.ID, f.alex.ID)
	if d := f.duplicates(f.alexC, ""); !d.Groups[0].Copies[0].Favorite || d.Groups[0].Copies[1].Favorite {
		t.Errorf("stars in the duplicates: %+v", d.Groups[0].Copies)
	}
	if fold := f.folder(f.samC, "public"); !fold.Folder.Favorite || !fold.Children[0].Favorite {
		t.Errorf("stars in a folder: %+v", fold)
	}

	f.srv.storageBudget = time.Nanosecond
	f.srv.storageMemo.forget(f.samID)
	rep := f.report(f.samC, "?space=200")
	if !rep.Partial || rep.TotalBytes != 0 || len(rep.Folders) != 0 {
		t.Errorf("past the budget: %+v", rep)
	}
}

// ---- The web mock against the real answers ----

// storageWebFixture is the file the web test confronts the mock with
// (web/src/lib/api/storage-server.test.ts): real answers of the three
// routes. ORRBY_UPDATE_FIXTURES=1 writes it again.
const storageWebFixture = "../../web/src/lib/api/testdata/storage-server.json"

// TestStorageAnswersMatchTheWebFixture checks that the committed answers the
// web test reads are the shape the routes answer now, field by field: a
// change to the answers fails here until the file is written again, and
// the web test then holds the mock to it.
func TestStorageAnswersMatchTheWebFixture(t *testing.T) {
	f := newStorageFixture(t)
	answers := map[string]any{}
	for name, path := range map[string]string{"report": "/api/v1/storage/report?olderThan=2y",
		"folder": "/api/v1/storage/folders/open", "duplicates": "/api/v1/storage/duplicates"} {
		who := f.alexC
		if name == "folder" {
			who = f.samC // a folder below another one, so that its path is not empty
		}
		rec := f.do(http.MethodGet, path, nil, withCookie(who))
		wantStatus(t, rec, http.StatusOK)
		var v any
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		answers[name] = v
	}
	if os.Getenv("ORRBY_UPDATE_FIXTURES") == "1" {
		out, err := json.MarshalIndent(answers, "", "\t")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(storageWebFixture), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(storageWebFixture, append(out, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(storageWebFixture)
	if err != nil {
		t.Fatalf("read the web fixture (ORRBY_UPDATE_FIXTURES=1 writes it): %v", err)
	}
	var committed any
	if err := json.Unmarshal(raw, &committed); err != nil {
		t.Fatal(err)
	}
	if got, want := jsonShape(answers), jsonShape(committed); got != want {
		t.Errorf("the routes answer\n%s\nthe web fixture has\n%s\n(ORRBY_UPDATE_FIXTURES=1 writes it again)", got, want)
	}
}

// jsonShape describes a JSON value field by field: each key with the kind
// of its value, arrays by the union of their elements.
func jsonShape(v any) string {
	var b strings.Builder
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch v := v.(type) {
		case map[string]any:
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				walk(prefix+"."+k, v[k])
			}
		case []any:
			seen := map[string]bool{}
			for _, e := range v {
				for line := range strings.Lines(jsonShape(e)) {
					seen[prefix+"[]"+line] = true
				}
			}
			lines := slices.Sorted(maps.Keys(seen))
			b.WriteString(strings.Join(lines, ""))
			if len(v) == 0 {
				fmt.Fprintf(&b, "%s []\n", prefix)
			}
		default:
			kind := "null"
			switch v.(type) {
			case string:
				kind = "string"
			case float64:
				kind = "number"
			case bool:
				kind = "boolean"
			}
			fmt.Fprintf(&b, "%s %s\n", prefix, kind)
		}
	}
	walk("", v)
	return b.String()
}
