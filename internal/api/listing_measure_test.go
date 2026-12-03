package api

import (
	"fmt"
	"net/http"
	"os"
	"sort"
	"testing"
	"time"
)

// TestMeasureListingOnABigSpace times the case of #339: listing a folder of
// 1,000 subfolders (49 files in each) in a space of ~21,000 access entries,
// 60 folders deep, for a person with no grant there, for alex who has 1,000
// grants at the bottom, and for the admin; then moving, trashing and
// restoring a folder of 1,000 nodes in that space (canChangeSubtree). Run it
// by hand:
//
//	ORRBY_MEASURE=1 go test ./internal/api/ -run TestMeasureListingOnABigSpace -v -count=1
func TestMeasureListingOnABigSpace(t *testing.T) {
	if os.Getenv("ORRBY_MEASURE") == "" {
		t.Skip("a measure: set ORRBY_MEASURE=1")
	}
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Company', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.admin.ID)
	parent := ""
	for i := range 60 {
		id := fmt.Sprintf("p%d", i)
		f.addNode(id, 200, parent, id, true)
		parent = id
	}
	f.exec(`WITH RECURSIVE k(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM k WHERE i < 1000)
		INSERT INTO nodes (id, space_id, parent_id, name, is_dir) SELECT 'd' || i, 200, ?, 'Folder ' || i, 1 FROM k`, parent)
	f.exec(`WITH RECURSIVE k(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM k WHERE i < 48900)
		INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size)
		SELECT 'f' || i, 200, 'd' || (1 + i % 1000), 'file ' || i, 0, 1 FROM k`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
		SELECT 200, id, 'user', ?, 'read' FROM nodes WHERE id LIKE 'd%'`, f.alex.ID)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
		SELECT 200, id, 'user', ?, 'read' FROM nodes WHERE id LIKE 'f%' AND CAST(substr(id, 2) AS INTEGER) < 20000`, f.admin.ID)
	// A folder of 1,000 nodes (10 folders of 99 files) to move between two
	// folders the admin may change.
	for _, id := range []string{"mvA", "mvB"} {
		f.addNode(id, 200, "", id, true)
		f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, ?, 'user', ?, 'full')`, id, f.admin.ID)
	}
	f.addNode("big", 200, "mvA", "Big", true)
	f.exec(`WITH RECURSIVE k(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM k WHERE i < 10)
		INSERT INTO nodes (id, space_id, parent_id, name, is_dir) SELECT 'b' || i, 200, 'big', 'Part ' || i, 1 FROM k`)
	f.exec(`WITH RECURSIVE k(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM k WHERE i < 989)
		INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size)
		SELECT 'bf' || i, 200, 'b' || (1 + i % 10), 'file ' || i, 0, 1 FROM k`)
	nobodyID := f.createUser(f.adminC, "sam", false)
	nobody := sessionCookieOf(t, f.login("sam", userPassword, false))
	t.Logf("%d access entries, %d nodes in the space, %d in Big with itself; sam is user %d",
		f.count(`SELECT count(*) FROM acl_entries WHERE space_id = 200`),
		f.count(`SELECT count(*) FROM nodes WHERE space_id = 200`),
		f.count(`SELECT count(*) FROM nodes WHERE id LIKE 'b%'`), nobodyID)

	// timed runs fn 5 times, or as many times as fit in 20 s (once at
	// least: a listing took minutes before #339), and returns the median.
	timed := func(fn func()) string {
		d := make([]time.Duration, 0, 5)
		begin := time.Now()
		for len(d) < 5 && (len(d) == 0 || time.Since(begin) < 20*time.Second) {
			start := time.Now()
			fn()
			d = append(d, time.Since(start))
		}
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		return fmt.Sprintf("median %v of %d runs", d[len(d)/2], len(d))
	}
	list := func(c *http.Cookie, status, children int) func() {
		return func() {
			rec := f.do(http.MethodGet, "/api/v1/nodes/"+parent+"/children", nil, withCookie(c))
			wantStatus(t, rec, status)
			if status == http.StatusOK {
				if got := len(decodeAs[childrenResponse](t, rec).Children); got != children {
					t.Fatalf("%d children listed, want %d", got, children)
				}
			}
		}
	}
	t.Logf("list the folder of 1,000 subfolders, sam (no grant, 404): %s", timed(list(nobody, http.StatusNotFound, 0)))
	t.Logf("list the folder of 1,000 subfolders, alex (1,000 grants, 61 deep): %s", timed(list(f.alexC, http.StatusOK, 1000)))
	t.Logf("list the folder of 1,000 subfolders, admin: %s", timed(list(f.adminC, http.StatusOK, 1000)))

	to := "mvB"
	t.Logf("move a folder of 1,000 nodes, admin: %s", timed(func() {
		wantStatus(t, f.do(http.MethodPatch, "/api/v1/nodes/big", map[string]any{"parentId": to}, withCookie(f.adminC)), http.StatusOK)
		to = map[string]string{"mvA": "mvB", "mvB": "mvA"}[to]
	}))
	var trash, restore []time.Duration
	for range 5 {
		start := time.Now()
		wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/big", nil, withCookie(f.adminC)), http.StatusNoContent)
		trash = append(trash, time.Since(start))
		start = time.Now()
		wantStatus(t, f.do(http.MethodPost, "/api/v1/nodes/big/restore", nil, withCookie(f.adminC)), http.StatusOK)
		restore = append(restore, time.Since(start))
		if time.Duration(len(trash))*(trash[0]+restore[0]) > 20*time.Second {
			break
		}
	}
	sort.Slice(trash, func(i, j int) bool { return trash[i] < trash[j] })
	sort.Slice(restore, func(i, j int) bool { return restore[i] < restore[j] })
	t.Logf("trash a folder of 1,000 nodes, admin: median %v of %d runs", trash[len(trash)/2], len(trash))
	t.Logf("restore it, admin: median %v of %d runs", restore[len(restore)/2], len(restore))
}
