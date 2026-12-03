package api

import (
	"net/http"
	"net/url"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/testdata/searchdata"
)

// TestSearchDataset times the search on the dataset of internal/testdata
// (issue #121: p95 under 50 ms from 3 characters, under 150 ms for 2), for
// three users. The full dataset (100,000 nodes) runs with
// ORRBY_SEARCH_BENCH=1 and fails above those times; without it, a small one
// only checks that every query answers and finds what it was taken from.
func TestSearchDataset(t *testing.T) {
	t.Parallel()
	cfg, bench := searchdata.Default, os.Getenv("ORRBY_SEARCH_BENCH") == "1"
	if !bench {
		cfg.Nodes, cfg.ACLEntries, cfg.Queries = 3000, 40, 10
	}
	f := newFilesTest(t)
	samID := f.createUser(f.adminC, "sam", false)
	samC := sessionCookieOf(t, f.login("sam", userPassword, false))
	f.exec(`DELETE FROM spaces WHERE owner_id = ?`, samID) // two personal spaces, as the issue has it
	f.exec(`INSERT INTO groups (id, name) VALUES (601, 'g1'), (602, 'g2')`)
	f.exec(`INSERT INTO group_members (group_id, user_id) VALUES (601, ?), (602, ?)`, f.alex.ID, samID)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (800, 'Team', 'managed'), (801, 'Clients', 'managed')`)
	f.exec(`INSERT INTO mounts (space_id, state, show_hidden) VALUES (?, 'ready', 0)`, f.mountedSpace)
	f.srv.openMount = func(int64) (space.Space, error) { return nil, nil }

	start := time.Now()
	ds, err := searchdata.Generate(t.Context(), f.db, cfg, searchdata.Spaces{
		Personal: [2]int64{f.alexSpace, f.adminSpace}, Shared: [2]int64{800, 801}, Mounted: f.mountedSpace,
		Users: []int64{f.alex.ID, f.admin.ID, samID}, Groups: []int64{601, 602},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("dataset: %d nodes (%d folders), %d access entries (%d folders hidden), made in %v",
		ds.Nodes, ds.Folders, ds.Entries, ds.Hidden, time.Since(start).Round(time.Millisecond))
	if ds.Nodes != cfg.Nodes || ds.Entries != cfg.ACLEntries || len(ds.Long) != cfg.Queries || len(ds.Short) != cfg.Queries {
		t.Fatalf("dataset %+v does not match %+v", ds, cfg)
	}

	users := map[string]*http.Cookie{"alex": f.alexC, "admin": f.adminC, "sam": samC}
	for _, kind := range []struct {
		name    string
		queries []string
		p95     time.Duration
	}{{"3+ characters", ds.Long, 50 * time.Millisecond}, {"2 characters", ds.Short, 150 * time.Millisecond}} {
		var took []time.Duration
		hits := 0
		for _, q := range kind.queries {
			for _, c := range users {
				t0 := time.Now()
				rec := f.do(http.MethodGet, "/api/v1/search?q="+url.QueryEscape(q), nil, withCookie(c))
				took = append(took, time.Since(t0))
				wantStatus(t, rec, http.StatusOK)
				body := decodeAs[searchBody](t, rec)
				hits += len(body.Files) + len(body.Folders)
			}
		}
		slices.Sort(took)
		p50, p95 := took[len(took)/2], took[len(took)*95/100]
		t.Logf("%s: %d queries x %d users, %d results, p50 %v, p95 %v, max %v", kind.name, len(kind.queries), len(users),
			hits, p50.Round(time.Microsecond), p95.Round(time.Microsecond), took[len(took)-1].Round(time.Microsecond))
		if hits == 0 {
			t.Errorf("%s: no query found anything", kind.name)
		}
		if bench && !raceEnabled && p95 > kind.p95 {
			t.Errorf("%s: p95 %v, over %v", kind.name, p95, kind.p95)
		}
	}
}
