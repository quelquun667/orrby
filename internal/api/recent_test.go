package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type recentBody struct {
	Items      []recentJSON `json:"items"`
	NextCursor *string      `json:"nextCursor"`
}

// GET /recent pages through what the home block shows, in its order, every
// file once, with the stars.
func TestRecentRoute(t *testing.T) {
	f := newFilesTest(t)
	f.newTeamSpace()
	// 13 files alex reaches over two spaces, three of them sharing a date
	// across a page boundary, and some he does not.
	f.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 8)
		INSERT INTO nodes (id, space_id, name, is_dir, updated_at) SELECT 'p' || i, ?, 'p' || i || '.txt', 0, 100 * i FROM n`, f.alexSpace)
	f.exec(`INSERT INTO nodes (id, space_id, name, is_dir, updated_at) VALUES
		('t1', 200, 't1.txt', 0, 450), ('t2', 200, 't2.txt', 0, 450), ('t3', 200, 't3.txt', 0, 450),
		('t4', 200, 't4.txt', 0, 50), ('t5', 200, 't5.txt', 0, 950)`)
	f.exec(`INSERT INTO nodes (id, space_id, name, is_dir, updated_at, hidden_without_access, inherit_acl) VALUES ('th', 200, 'hidden.txt', 0, 990, 1, 0)`)
	f.exec(`INSERT INTO nodes (id, space_id, name, is_dir, updated_at, deleted_at) VALUES ('tx', 200, 'trashed.txt', 0, 999, 1000)`)
	f.addFile("adm", f.adminSpace, "", "admin.txt", "x")
	f.exec(`UPDATE nodes SET updated_at = 2000 WHERE id = 'adm'`)
	f.star("t2")

	home := decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home?recent=50", nil, withCookie(f.alexC)))
	want := recentNames(home.Recent)
	if strings.Count(want, ",") != 12 {
		t.Fatalf("home recent = %s, want 13 files", want)
	}

	var got []recentJSON
	cursor, pages := "", 0
	for {
		target := "/api/v1/recent?limit=4"
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		rec := f.do(http.MethodGet, target, nil, withCookie(f.alexC))
		wantStatus(t, rec, http.StatusOK)
		page := decodeAs[recentBody](t, rec)
		got = append(got, page.Items...)
		if pages++; pages > 10 {
			t.Fatal("no end to the pages")
		}
		if page.NextCursor == nil {
			if len(page.Items) == 0 || len(page.Items) > 4 {
				t.Errorf("last page holds %d", len(page.Items))
			}
			break
		}
		if len(page.Items) != 4 {
			t.Errorf("page %d holds %d, want 4", pages, len(page.Items))
		}
		cursor = *page.NextCursor
	}
	if names := recentNames(got); names != want {
		t.Errorf("pages = %s\nhome  = %s", names, want)
	}
	if pages != 4 {
		t.Errorf("%d pages, want 4", pages)
	}
	for _, it := range got {
		if it.Favorite != (it.ID == "t2") {
			t.Errorf("%s favorite = %v", it.Name, it.Favorite)
		}
	}
	// The home block carries the star too.
	for _, it := range home.Recent {
		if it.Favorite != (it.ID == "t2") {
			t.Errorf("home %s favorite = %v", it.Name, it.Favorite)
		}
	}

	// The default page is 50: everything at once, no next page.
	all := decodeAs[recentBody](t, f.do(http.MethodGet, "/api/v1/recent", nil, withCookie(f.alexC)))
	if recentNames(all.Items) != want || all.NextCursor != nil {
		t.Errorf("default page = %s, next %v", recentNames(all.Items), all.NextCursor)
	}
	// Exactly as many as asked: no next page either.
	exact := decodeAs[recentBody](t, f.do(http.MethodGet, "/api/v1/recent?limit=13", nil, withCookie(f.alexC)))
	if len(exact.Items) != 13 || exact.NextCursor != nil {
		t.Errorf("limit=13: %d items, next %v", len(exact.Items), exact.NextCursor)
	}

	for _, bad := range []string{"limit=0", "limit=101", "limit=x", "cursor=%21%21", "cursor=" + recentCursor{At: 5}.String(),
		"cursor=" + url.QueryEscape("eA")} {
		wantError(t, f.do(http.MethodGet, "/api/v1/recent?"+bad, nil, withCookie(f.alexC)), http.StatusBadRequest, "bad_request")
	}
}

func TestRecentCursorRoundTrip(t *testing.T) {
	for _, c := range []recentCursor{{At: 0, ID: "a"}, {At: 1_700_000_000, ID: "0b2c.d-e"}, {At: -5, ID: "x"}} {
		got, err := parseRecentCursor(c.String())
		if err != nil || got != c {
			t.Errorf("%+v: got %+v, %v", c, got, err)
		}
	}
}
