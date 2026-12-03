package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// A query longer than the longest name matches nothing: refused with its own
// code, before anything is read. 255 characters are still fine, bytes or not.
func TestSearchQueryLengthIsBounded(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	get := func(q string) (int, string) {
		rec := f.do(http.MethodGet, "/api/v1/search?q="+url.QueryEscape(q), nil, withCookie(f.alexC))
		return rec.Code, rec.Body.String()
	}
	if code, body := get(strings.Repeat("a", 255)); code != http.StatusOK {
		t.Errorf("255 characters: status %d, body %s", code, body)
	}
	if code, body := get(strings.Repeat("é", 255)); code != http.StatusOK {
		t.Errorf("255 two-byte characters: status %d, body %s", code, body)
	}
	for name, q := range map[string]string{
		"256 characters":      strings.Repeat("a", 256),
		"256 wide characters": strings.Repeat("é", 256),
		"100000 characters":   strings.Repeat("ab", 50_000),
	} {
		rec := f.do(http.MethodGet, "/api/v1/search?q="+url.QueryEscape(q), nil, withCookie(f.alexC))
		wantError(t, rec, http.StatusBadRequest, "search_query_too_long")
		_ = name
	}
}

// An account runs two searches at once; the third is 429 with Retry-After,
// and another account is not held back.
func TestSearchRunsTwoAtOncePerAccount(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	// Searches that end give their place back.
	for range 5 {
		f.search(f.alexC, "ecole")
	}
	leave1, ok1 := f.srv.searchGate.enter(f.alex.ID)
	leave2, ok2 := f.srv.searchGate.enter(f.alex.ID)
	if !ok1 || !ok2 {
		t.Fatal("the first two searches of an account must be admitted")
	}
	rec := f.do(http.MethodGet, "/api/v1/search?q=ecole", nil, withCookie(f.alexC))
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("a refused search must say when to come back (Retry-After)")
	}
	if got := f.search(f.adminC, "ecole"); len(got.Files) == 0 {
		t.Error("another account's search must not be held back")
	}
	leave1()
	if got := f.search(f.alexC, "ecole"); len(got.Files) == 0 {
		t.Error("a place freed must let the next search in")
	}
	leave2()
}

// The full reads of the index share a few places; when they are all taken, a
// 2-character query that is not kept is 429, while a query of 3 characters
// (the index answers it) and a scan already kept are not affected.
func TestSearchFullReadsShareFewPlaces(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	f.srv.searchGate.scans = make(chan struct{}, 1)
	if got := f.search(f.alexC, "ec"); len(got.Files)+len(got.Folders) == 0 {
		t.Fatal("a scan with a free place finds names")
	}
	release, ok := f.srv.searchGate.scan()
	if !ok {
		t.Fatal("the only place must be free after the scan")
	}
	// Kept scan: no new read, no place needed.
	if got := f.search(f.alexC, "ec"); len(got.Files)+len(got.Folders) == 0 {
		t.Error("a scan kept must still answer when the places are taken")
	}
	// Another query of 2 characters needs a read.
	rec := f.do(http.MethodGet, "/api/v1/search?q=no", nil, withCookie(f.alexC))
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("a refused search must say when to come back (Retry-After)")
	}
	// The index answers 3 characters without a full read.
	if got := f.search(f.alexC, "ecol"); len(got.Files)+len(got.Folders) == 0 {
		t.Error("a search of 3 characters or more does not use a place")
	}
	release()
	rec = f.do(http.MethodGet, "/api/v1/search?q=no", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	// A place is given back even when the read fails: the next one gets in.
	if _, ok := f.srv.searchGate.scan(); !ok {
		t.Error("the place of a finished read must be free")
	}
}

// The child count of the folders found (one query for the page) is what a
// listing of the parent folder shows the same caller: trashed children out,
// hidden ones in only when the caller has some access to them.
func TestSearchChildCountMatchesTheListing(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	f.addNode("tf", 700, "", "ecole folder", true)
	f.addNode("tf-a", 700, "tf", "plain", false)
	f.addNode("tf-b", 700, "tf", "trashed", false)
	f.addNode("tf-c", 700, "tf", "hidden-closed", true)
	f.addNode("tf-d", 700, "tf", "hidden-granted", true)
	f.addNode("tf-e", 700, "tf", "hidden-inherits", true)
	f.addNode("tf-f", 700, "tf", "closed-not-hidden", true)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'tf-b'`)
	f.exec(`UPDATE nodes SET inherit_acl = 0, hidden_without_access = 1 WHERE id IN ('tf-c', 'tf-d')`)
	f.exec(`UPDATE nodes SET hidden_without_access = 1 WHERE id = 'tf-e'`)
	f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = 'tf-f'`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (700, 'tf-d', 'user', ?, 'read')`, f.alex.ID)
	// A second folder with children in the trash only, and an empty one.
	f.addNode("tg", 700, "", "ecole trashed inside", true)
	f.addNode("tg-a", 700, "tg", "gone", false)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'tg-a'`)
	f.addNode("th", 700, "", "ecole empty", true)

	listed := map[string]int64{}
	rec := f.do(http.MethodGet, "/api/v1/spaces/700/children", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	for _, n := range decodeAs[childrenResponse](t, rec).Children {
		if n.ChildCount != nil {
			listed[n.Name] = *n.ChildCount
		}
	}
	got := f.search(f.alexC, "ecole")
	seen := 0
	for _, d := range got.Folders {
		if d.SpaceID != 700 || d.Name == "Secret" {
			continue
		}
		want, ok := listed[d.Name]
		if !ok || d.ChildCount == nil || *d.ChildCount != want {
			t.Errorf("%s: search counts %v, the listing %d", d.Name, d.ChildCount, want)
		}
		seen++
	}
	if seen != 3 {
		t.Fatalf("expected the three folders of Team, saw %d: %v", seen, placedNames(got.Folders))
	}
	// plain, hidden-granted, hidden-inherits, closed-not-hidden: 4.
	if c := listed["ecole folder"]; c != 4 {
		t.Errorf("the listing counts %d children of 'ecole folder', want 4", c)
	}
	if c := listed["ecole trashed inside"]; c != 0 {
		t.Errorf("the listing counts %d children of a folder with only trashed ones, want 0", c)
	}
}
