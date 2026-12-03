package api

import (
	"database/sql"
	"errors"
	"math"
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/space"
)

func TestCategoryOf(t *testing.T) {
	for mime, want := range map[string]fileCategory{
		"image/jpeg": catImage, "image/svg+xml": catImage, "IMAGE/PNG": catImage,
		"video/mp4": catVideo, "video/quicktime": catVideo,
		"audio/mpeg": catAudio, "audio/flac": catAudio,
		"application/pdf": catDocument, "text/plain; charset=utf-8": catDocument, "text/x-go": catDocument,
		"application/json": catDocument, "application/vnd.oasis.opendocument.text": catDocument,
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet": catDocument,
		"application/zip": catArchive, "application/x-7z-compressed": catArchive, "application/gzip": catArchive,
		"": catOther, "application/octet-stream": catOther, "font/woff2": catOther, " ": catOther,
	} {
		if got := categoryOf(mime); got != want {
			t.Errorf("categoryOf(%q) = %s, want %s", mime, got, want)
		}
	}
}

func TestUsageByCategory(t *testing.T) {
	got := usageByCategory(nil)
	if len(got) != len(categoryOrder) {
		t.Fatalf("empty usage = %+v, want every category", got)
	}
	for i, c := range got {
		if c.Category != categoryOrder[i] || c.Bytes != 0 || c.Files != 0 {
			t.Fatalf("empty usage = %+v", got)
		}
	}

	got = usageByCategory([]usageRow{
		{Mime: "image/png", Bytes: 10, Files: 2},
		{Mime: "image/jpeg", Bytes: 5, Files: 1},
		{Mime: "image/jpeg", Trashed: true, Bytes: 7, Files: 1},
		{Mime: "video/mp4", Bytes: 100, Files: 1},
		{Mime: "audio/ogg", Bytes: 3, Files: 1},
		{Mime: "application/pdf", Bytes: 4, Files: 1},
		{Mime: "application/zip", Bytes: 6, Files: 1},
		{Mime: "", Bytes: 1, Files: 1},
		{Mime: "", Trashed: true, Bytes: 2, Files: 1},
	})
	want := map[fileCategory][2]int64{
		catImage: {15, 3}, catVideo: {100, 1}, catAudio: {3, 1}, catDocument: {4, 1},
		catArchive: {6, 1}, catOther: {1, 1}, catTrash: {9, 2},
	}
	for i, c := range got {
		if c.Category != categoryOrder[i] || [2]int64{c.Bytes, c.Files} != want[c.Category] {
			t.Errorf("%s = %d bytes, %d files; want %v", c.Category, c.Bytes, c.Files, want[c.Category])
		}
	}
}

func TestRecentVisible(t *testing.T) {
	const me, other = 7, 8
	person := access.Person{UserID: me}
	read := []access.Entry{{Type: access.User, ID: me, Level: access.Read}}
	drop := []access.Entry{{Type: access.User, ID: me, Level: access.Drop}}
	root := func(e []access.Entry) access.Chain { return access.Chain{{Entries: e, InheritACL: true}} }
	file := func(parent access.Chain, own access.Node) access.Chain {
		return append(access.Chain{own}, parent...)
	}
	inherit := access.Node{InheritACL: true}
	shared := recentJudge{Person: person, Space: access.Space{Kind: access.Shared}}
	groupMember := recentJudge{Person: access.Person{UserID: me, GroupIDs: []int64{3}}, Space: access.Space{Kind: access.Shared}}
	groupRead := []access.Entry{{Type: access.Group, ID: 3, Level: access.Read}}
	mounted := recentJudge{Person: person, Space: access.Space{Kind: access.Mounted}, Mounted: true, Available: true}
	cand := func(name string, parent access.Chain, own access.Node, folders ...string) recentCandidate {
		return recentCandidate{Name: name, Folders: folders, ParentChain: parent, FileChain: file(parent, own)}
	}
	// A folder that hides itself from whoever has no access to it, and
	// does not inherit the root's read.
	hiddenFolder := append(access.Chain{{HiddenWithoutAccess: true}}, root(read)...)

	for _, c := range []struct {
		name string
		j    recentJudge
		c    recentCandidate
		want bool
	}{
		{"own personal space", recentJudge{Person: person, Space: access.Space{Kind: access.Personal, OwnerID: me}},
			cand("a.txt", root(nil), inherit), true},
		{"someone else's personal space", recentJudge{Person: person, Space: access.Space{Kind: access.Personal, OwnerID: other}},
			cand("a.txt", root(nil), inherit), false},
		{"read", shared, cand("a.txt", root(read), inherit), true},
		{"drop only", shared, cand("a.txt", root(drop), inherit), false},
		{"no entry", shared, cand("a.txt", root(nil), inherit), false},
		{"in the trash", shared, func() recentCandidate { c := cand("a.txt", root(read), inherit); c.Trashed = true; return c }(), false},
		{"a folder", shared, func() recentCandidate { c := cand("A", root(read), inherit); c.IsDir = true; return c }(), false},
		{"hidden file without access", shared,
			cand("pay.csv", root(read), access.Node{HiddenWithoutAccess: true}), false},
		{"hidden file with its own read", shared,
			cand("pay.csv", root(nil), access.Node{HiddenWithoutAccess: true, Entries: read}), false},
		{"folder hidden by the rights, file readable", shared,
			cand("pay.csv", hiddenFolder, access.Node{Entries: read}, "HR"), false},
		// Recents show only what browsing reaches (a product decision of
		// 16/11/2026): a drop box lists nothing, so a file readable inside
		// it is out of reach.
		{"folder below read, file readable", shared,
			cand("pay.csv", append(access.Chain{{Entries: drop}}, root(nil)...), access.Node{Entries: read}, "Box"), false},
		{"drop box in a readable root, file readable by a group", groupMember,
			cand("pay.csv", append(access.Chain{{Entries: drop}}, root(read)...), access.Node{Entries: groupRead}, "Box"), false},
		{"folder without access, subfolder readable by a group", groupMember,
			cand("memo.pdf", append(access.Chain{{Entries: groupRead}, {}}, root(read)...), inherit, "Direction", "Annonces"), false},
		{"hidden folder above a parent with its own entry", shared,
			cand("pay.csv", append(access.Chain{{Entries: read}, {HiddenWithoutAccess: true}}, root(nil)...), inherit, "HR", "Pay"), false},
		{"every folder listable", groupMember,
			cand("memo.pdf", append(access.Chain{{Entries: groupRead}, {Entries: read}}, root(read)...), inherit, "Direction", "Annonces"), true},
		{"root a drop box", shared, cand("a.txt", root(drop), access.Node{Entries: read}), false},
		{"mounted, online", mounted, cand("a.mkv", root(read), inherit, "Films"), true},
		{"mounted, offline", func() recentJudge { j := mounted; j.Available = false; return j }(),
			cand("a.mkv", root(read), inherit), false},
		{"mounted, hidden name", mounted, cand(".a.mkv", root(read), inherit), false},
		{"mounted, in a hidden folder", mounted, cand("a.mkv", root(read), inherit, "Films", ".cache"), false},
		{"mounted, hidden shown", func() recentJudge { j := mounted; j.ShowHidden = true; return j }(),
			cand(".a.mkv", root(read), inherit, ".cache"), true},
		{"managed space keeps dot names", shared, cand(".env", root(read), inherit), true},
		{"broken chain", shared, recentCandidate{Name: "a", ParentChain: root(read), FileChain: root(read)}, false},
	} {
		if got := recentVisible(c.j, c.c); got != c.want {
			t.Errorf("%s: recentVisible = %v, want %v", c.name, got, c.want)
		}
	}
}

type homeBody struct {
	Audience string `json:"audience"`
	Usage    struct {
		Categories []categoryUsageJSON `json:"categories"`
		UsedBytes  int64               `json:"usedBytes"`
		QuotaBytes *int64              `json:"quotaBytes"`
	} `json:"usage"`
	Disk   *diskJSON       `json:"disk"`
	Spaces []homeSpaceJSON `json:"spaces"`
	Recent []recentJSON    `json:"recent"`
}

func recentNames(r []recentJSON) string {
	out := make([]string, len(r))
	for i, n := range r {
		out[i] = n.Name
	}
	return strings.Join(out, ",")
}

func TestHomeRoute(t *testing.T) {
	f := newFilesTest(t)
	f.srv.diskStats = func(string) (uint64, uint64, error) { return 1000*gib + 1000, 400*gib + 400, nil }
	if f.srv.dataDir == "" {
		f.srv.dataDir = t.TempDir()
	}
	wantError(t, f.do(http.MethodGet, "/api/v1/home", nil), http.StatusUnauthorized, "unauthenticated")

	// Alex's own files, oldest to newest: b, c (trashed), d, e in a folder.
	f.addFile("b", f.alexSpace, "", "b.jpg", "12345")
	f.addFile("c", f.alexSpace, "", "c.mp4", "1234567")
	f.addNode("dir", f.alexSpace, "", "Docs", true)
	f.addFile("d", f.alexSpace, "", "d.bin", "1")
	f.addFile("e", f.alexSpace, "dir", "e.pdf", "123")
	f.exec(`UPDATE nodes SET mime = 'image/jpeg', updated_at = 100 WHERE id = 'b'`)
	f.exec(`UPDATE nodes SET mime = 'video/mp4', updated_at = 500, deleted_at = 600 WHERE id = 'c'`)
	f.exec(`UPDATE nodes SET updated_at = 300 WHERE id = 'd'`)
	f.exec(`UPDATE nodes SET mime = 'application/pdf', updated_at = 400 WHERE id = 'e'`)
	f.exec(`UPDATE nodes SET updated_at = 900 WHERE id = 'dir'`)
	// The admin's personal files never show to alex.
	f.addFile("adm", f.adminSpace, "", "admin.txt", "x")
	f.exec(`UPDATE nodes SET updated_at = 999 WHERE id = 'adm'`)
	// A team space alex reads, with a file hidden from him and one he may
	// only drop into.
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.alex.ID)
	f.addFile("t1", 200, "", "team.txt", "tt")
	f.addFile("hid", 200, "", "pay.csv", "p")
	f.addNode("box", 200, "", "Box", true)
	f.addFile("drp", 200, "box", "drop.txt", "d")
	f.exec(`UPDATE nodes SET hidden_without_access = 1, inherit_acl = 0, updated_at = 990 WHERE id = 'hid'`)
	f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = 'box'`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'box', 'user', ?, 'drop')`, f.alex.ID)
	f.exec(`UPDATE nodes SET updated_at = 980 WHERE id = 'drp'`)
	f.exec(`UPDATE nodes SET updated_at = 350 WHERE id = 't1'`)
	// A space alex has no access to at all.
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (201, 'Board', 'managed')`)
	f.addFile("brd", 201, "", "board.txt", "b")
	f.exec(`UPDATE nodes SET updated_at = 995 WHERE id = 'brd'`)
	// A mounted folder alex reads: its date is the disk's (mtime), not the scan's.
	f.exec(`INSERT INTO spaces (id, name, type, root_path) VALUES (300, 'Films', 'mounted', '/mnt/films')`)
	f.exec(`INSERT OR IGNORE INTO mounts (space_id, state) VALUES (300, 'ready')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (300, NULL, 'user', ?, 'read')`, f.alex.ID)
	f.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, rel_path, mtime, updated_at) VALUES
		('m1', 300, 'film.mkv', 0, 50, 'video/x-matroska', 'film.mkv', 200, 2000),
		('m2', 300, '.hidden.mkv', 0, 5, 'video/x-matroska', '.hidden.mkv', 450, 2000)`)

	rec := f.do(http.MethodGet, "/api/v1/home", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	got := decodeAs[homeBody](t, rec)
	// The mounted space is offline (no mounts manager): none of its files.
	if names := recentNames(got.Recent); names != "e.pdf,team.txt,d.bin,b.jpg" {
		t.Fatalf("recent = %s", names)
	}
	if e := got.Recent[0]; e.SpaceKind != "personal" || len(e.Path) != 1 || e.Path[0].Name != "Docs" || e.ModifiedAt != isoTime(400) {
		t.Errorf("e.pdf = %+v", e)
	}
	if got.Audience != "personal" || got.Usage.UsedBytes != 16 || got.Usage.QuotaBytes != nil ||
		got.Disk == nil || got.Disk.TotalBytes != 1000*gib || got.Disk.FreeBytes != 400*gib {
		t.Errorf("home = %+v", got)
	}
	byCat := map[fileCategory]int64{}
	for _, c := range got.Usage.Categories {
		byCat[c.Category] = c.Bytes
	}
	if byCat[catImage] != 5 || byCat[catTrash] != 7 || byCat[catDocument] != 3 || byCat[catOther] != 1 || byCat[catVideo] != 0 {
		t.Errorf("categories = %+v", got.Usage.Categories)
	}
	if len(got.Spaces) != 2 || got.Spaces[0].Name != "Films" && got.Spaces[1].Name != "Films" {
		t.Errorf("spaces = %+v; want Team and Films, not Board", got.Spaces)
	}

	// Online now: the mounted file comes by its disk date, the hidden name never.
	settle(f.srv) // the pass GET /home started for usedBytes reads openMount
	f.srv.openMount = func(int64) (space.Space, error) { return nil, nil }
	f.exec(`UPDATE users SET quota_bytes = 100 WHERE id = ?`, f.alex.ID)
	f.exec(`UPDATE settings SET value = 'team' WHERE key = 'audience'`)
	rec = f.do(http.MethodGet, "/api/v1/home?recent=3", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	got = decodeAs[homeBody](t, rec)
	if names := recentNames(got.Recent); names != "e.pdf,team.txt,d.bin" {
		t.Errorf("recent=3 = %s", names)
	}
	got = decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home?recent=50", nil, withCookie(f.alexC)))
	if names := recentNames(got.Recent); names != "e.pdf,team.txt,d.bin,film.mkv,b.jpg" {
		t.Errorf("recent online = %s", names)
	}
	if got.Audience != "team" || got.Usage.QuotaBytes == nil || *got.Usage.QuotaBytes != 100 {
		t.Errorf("team home = %+v", got)
	}

	// The admin sees the team spaces (admins manage them) but not alex's files.
	got = decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home", nil, withCookie(f.adminC)))
	for _, r := range got.Recent {
		if r.SpaceID == f.alexSpace {
			t.Errorf("the admin sees alex's %s", r.Name)
		}
	}

	f.srv.diskStats = func(string) (uint64, uint64, error) { return 0, 0, errors.New("no disk") }
	got = decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home?recent=0", nil, withCookie(f.alexC)))
	if got.Disk != nil || len(got.Recent) != 0 {
		t.Errorf("no disk, no recent = %+v", got)
	}
	for _, bad := range []string{"-1", "51", "x"} {
		wantError(t, f.do(http.MethodGet, "/api/v1/home?recent="+bad, nil, withCookie(f.alexC)), http.StatusBadRequest, "bad_request")
	}
}

// Past recentPage candidates, the next page follows the cursor, files with
// the same date included.
func TestHomeRecentPaging(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.alex.ID)
	// 250 files hidden from alex, all newer than the two he may see, which
	// share one date.
	f.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 250)
		INSERT INTO nodes (id, space_id, name, is_dir, updated_at, hidden_without_access, inherit_acl)
		SELECT 'h' || i, 200, 'h' || i || '.txt', 0, 1000 + i, 1, 0 FROM n`)
	f.exec(`INSERT INTO nodes (id, space_id, name, is_dir, updated_at) VALUES ('va', 200, 'a.txt', 0, 50), ('vb', 200, 'b.txt', 0, 50)`)
	got := decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home", nil, withCookie(f.alexC)))
	if names := recentNames(got.Recent); names != "b.txt,a.txt" {
		t.Errorf("recent = %s, want b.txt,a.txt", names)
	}
}

// The recent files of a space come from the nodes_recent index, already in
// order: no scan of the space, no temporary sort. The plan is the one of the
// query the store sends (sqlc's constant), caught on its way.
func TestHomeRecentQueryPlan(t *testing.T) {
	f := newFilesTest(t)
	var plan []string
	spy := &spyDB{DBTX: f.db, onQuery: func(query string, args []any) {
		if queryName(query) != "ListRecentFiles" {
			return
		}
		rows, err := f.db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}}
	_, err := store.New(spy).ListRecentFiles(t.Context(), store.ListRecentFilesParams{
		SpaceID: 1, BeforeAt: sql.NullInt64{Int64: math.MaxInt64, Valid: true}, BeforeID: "", PageSize: recentPage,
	})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(plan, "; ")
	t.Log(all)
	if !strings.Contains(all, "nodes_recent") || strings.Contains(all, "TEMP B-TREE") {
		t.Errorf("plan = %s; want the nodes_recent index and no sort", all)
	}
}
