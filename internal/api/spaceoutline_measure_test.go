package api

import (
	"fmt"
	"net/http"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/access"
)

// TestMeasureSpacesOnABigSpace times GET /spaces on a team space of 50,000
// nodes (#321), for a person whose root is closed and who has read on 100
// folders below it, among 500 entries of the space. Run it by hand:
//
//	ORRBY_MEASURE=1 go test ./internal/api/ -run TestMeasureSpacesOnABigSpace -v -count=1
func TestMeasureSpacesOnABigSpace(t *testing.T) {
	if os.Getenv("ORRBY_MEASURE") == "" {
		t.Skip("a measure: set ORRBY_MEASURE=1")
	}
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Company', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.admin.ID)
	f.addNode("svc", 200, "", "Services", true)
	// 499 folders of 99 files each under Services: 50,000 nodes in all.
	f.exec(`WITH RECURSIVE k(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM k WHERE i < 499)
		INSERT INTO nodes (id, space_id, parent_id, name, is_dir, inherit_acl)
		SELECT 'd' || i, 200, 'svc', 'Folder ' || i, 1, 0 FROM k`)
	f.exec(`WITH RECURSIVE k(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM k WHERE i < 49400)
		INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size)
		SELECT 'f' || i, 200, 'd' || (1 + i % 499), 'file ' || i || '.txt', 0, 100 FROM k`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
		SELECT 200, id, 'user', ?, 'read' FROM nodes WHERE space_id = 200 AND is_dir = 1 AND id LIKE 'd%' AND CAST(substr(id, 2) AS INTEGER) <= 100`, f.alex.ID)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
		SELECT 200, id, 'user', ?, 'read' FROM nodes WHERE space_id = 200 AND is_dir = 1 AND id LIKE 'd%' AND CAST(substr(id, 2) AS INTEGER) > 99`, f.admin.ID)
	var n int
	if err := f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM nodes WHERE space_id = 200`).Scan(&n); err != nil {
		t.Fatal(err)
	}

	times := make([]time.Duration, 0, 21)
	listed := false
	for range 21 {
		start := time.Now()
		rec := f.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(f.alexC))
		times = append(times, time.Since(start))
		wantStatus(t, rec, http.StatusOK)
		listed = spacesUsed(t, f, f.alexC, 200) != -1
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	t.Logf("%d nodes; space listed: %v; GET /spaces median %v, min %v, max %v", n, listed, times[10], times[0], times[20])

	// What the outline alone costs, and GET /spaces for the admin, who
	// reads the root (the space's figures: its size, its quota).
	sp, err := f.srv.q.GetSpace(t.Context(), 200)
	if err != nil {
		t.Fatal(err)
	}
	p, err := personOf(t.Context(), f.srv.q, f.alex)
	if err != nil {
		t.Fatal(err)
	}
	outline, admin := make([]time.Duration, 0, 21), make([]time.Duration, 0, 21)
	for range 21 {
		start := time.Now()
		if _, err := f.srv.spaceOutline(t.Context(), f.srv.q, p, sp, 0); err != nil {
			t.Fatal(err)
		}
		outline = append(outline, time.Since(start))
		start = time.Now()
		wantStatus(t, f.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(f.adminC)), http.StatusOK)
		admin = append(admin, time.Since(start))
	}
	sort.Slice(outline, func(i, j int) bool { return outline[i] < outline[j] })
	sort.Slice(admin, func(i, j int) bool { return admin[i] < admin[j] })
	t.Logf("the outline alone: median %v; GET /spaces for the admin: median %v", outline[10], admin[10])
}

// TestMeasureOutlineOnADeepSpace times the outline and GET /spaces on the
// case of the review of #336: ~50,000 nodes, 20,000 access entries of
// someone else, a way 60 folders deep, 1,000 folders granted to alex at its
// bottom; then a person with no grant in the space, and the admin. Run it by
// hand:
//
//	ORRBY_MEASURE=1 go test ./internal/api/ -run TestMeasureOutlineOnADeepSpace -v -count=1
func TestMeasureOutlineOnADeepSpace(t *testing.T) {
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
	sp, err := f.srv.q.GetSpace(t.Context(), 200)
	if err != nil {
		t.Fatal(err)
	}
	alex, err := personOf(t.Context(), f.srv.q, f.alex)
	if err != nil {
		t.Fatal(err)
	}
	median := func(fn func()) time.Duration {
		d := make([]time.Duration, 0, 11)
		for range 11 {
			start := time.Now()
			fn()
			d = append(d, time.Since(start))
		}
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		return d[5]
	}
	outline := func(p access.Person) func() {
		return func() {
			if _, err := f.srv.spaceOutline(t.Context(), f.srv.q, p, sp, access.None); err != nil {
				t.Fatal(err)
			}
		}
	}
	spaces := func(c *http.Cookie) func() {
		return func() { wantStatus(t, f.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(c)), http.StatusOK) }
	}
	o, err := f.srv.spaceOutline(t.Context(), f.srv.q, alex, sp, access.None)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("alex: open %d, passages %d", len(o.Open), len(o.Passages))
	t.Logf("outline, alex (1,000 grants, 61 deep): median %v", median(outline(alex)))
	t.Logf("outline, a person with no grant: median %v", median(outline(access.Person{UserID: 987654})))
	t.Logf("GET /spaces, alex: median %v", median(spaces(f.alexC)))
	t.Logf("GET /spaces, admin: median %v", median(spaces(f.adminC)))
}
