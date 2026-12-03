package api

// Guards of #151 that the random trees cannot reach: the cost bound, the
// cache of the 2-character scans after a change of rights, and the
// "blocked" clause of the walk down.

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
)

// listSource gives fixed candidates in order, and counts what it handed out.
type listSource struct {
	cands  []searchCandidate
	handed int
}

func (s *listSource) next(_ context.Context, after searchPos, max int) ([]searchCandidate, bool, error) {
	i := 0
	for i < len(s.cands) && !after.before(s.cands[i].pos) {
		i++
	}
	end := min(i+max, len(s.cands))
	s.handed += end - i
	return s.cands[i:end], end == len(s.cands), nil
}

// More candidates than the bound, none reached, then a reachable name: the
// first page stops at the bound, short and with a cursor at the last
// candidate looked at, and the cursor finds the name.
func TestSearchBoundStopsAtTheMax(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	ctx := t.Context()
	p, err := personOf(ctx, f.srv.q, f.alex)
	if err != nil {
		t.Fatal(err)
	}
	all, err := f.srv.q.ListSpaces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	judges, spaces := map[int64]recentJudge{}, map[int64]store.Space{}
	for _, sp := range all {
		if j, ok, err := f.srv.reachJudge(ctx, p, sp); err != nil {
			t.Fatal(err)
		} else if ok {
			judges[sp.ID], spaces[sp.ID] = j, sp
		}
	}
	src := &listSource{}
	for i := range searchCandidateMax + 10 {
		// Names that pass the candidate queries but that browsing does not
		// reach (here: no such node).
		src.cands = append(src.cands, searchCandidate{pos: searchPos{tier: 2, rowid: int64(i + 1)}, nodeID: "gone"})
	}
	src.cands = append(src.cands, searchCandidate{pos: searchPos{tier: 2, rowid: searchCandidateMax + 11}, nodeID: "f-exact"})

	hits, next, err := f.srv.collectHits(ctx, src, searchPos{}, 20, judges, spaces, map[int64]*spaceReach{})
	if err != nil {
		t.Fatal(err)
	}
	want := searchPos{tier: 2, rowid: searchCandidateMax}
	if len(hits) != 0 || next == nil || *next != want || src.handed != searchCandidateMax {
		t.Fatalf("first page: %d hits, cursor %v, %d candidates looked at; want none, %v, %d",
			len(hits), next, src.handed, want, searchCandidateMax)
	}
	hits, next, err = f.srv.collectHits(ctx, src, *next, 20, judges, spaces, map[int64]*spaceReach{})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].node.ID != "f-exact" || next != nil {
		t.Errorf("after the cursor: %d hits, cursor %v; want f-exact and no cursor", len(hits), next)
	}
}

// A folder closed to alex that inherits again (no entries of its own) is
// found at once in 2 characters: neither the scope nor the change feed
// tells that change, so the change of rights empties the cache.
func TestSearchScanForgetsAfterARightsChange(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	if got := placedNames(f.search(f.alexC, "ec").Files); slices.Contains(got, "ecole secret.odt") {
		t.Fatalf("before: %q holds the closed name", got)
	}
	rec := f.do(http.MethodPut, "/api/v1/nodes/t-hidden/access", accessBody(true, false, ""), withCookie(f.adminC))
	wantStatus(t, rec, http.StatusOK)
	for _, q := range []string{"ec", "ecole"} {
		if got := placedNames(f.search(f.alexC, q).Files); !slices.Contains(got, "ecole secret.odt") {
			t.Errorf("%q after the change: %q, want the folder's name", q, got)
		}
	}
}

// A refused change of rights keeps the cache.
func TestSearchScanKeptAfterARefusedChange(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	f.search(f.alexC, "ec")
	rec := f.do(http.MethodPut, "/api/v1/nodes/t-hidden/access", accessBody(true, false, ""), withCookie(f.alexC))
	if rec.Code < 400 {
		t.Fatalf("alex changed the rights of a folder closed to him: %d", rec.Code)
	}
	if n := len(f.srv.searchScans.entries); n != 1 {
		t.Errorf("%d scans kept after a refused change, want 1", n)
	}
}

// The "blocked" clause alone, with a scope that has nothing else: the
// rules of today never need it (a blocked node is always under a cut one),
// but it must keep a node with entries that list nothing out of both
// sources if a level can one day go down.
func TestSearchBlockedClauseHoldsAlone(t *testing.T) {
	t.Parallel()
	f := newFilesTest(t)
	const sp = 30003
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (?, 'Blocked', 'managed')`, sp)
	f.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('blk', ?, NULL, 'b', 1)`, sp)
	f.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('blk-d', ?, 'blk', 'd', 1)`, sp)
	f.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('blk-f', ?, 'blk-d', 'zzb file', 0)`, sp)
	f.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('open-f', ?, NULL, 'zzb open', 0)`, sp)
	h := searchHidden{Blocked: []string{"blk"}, Granted: []string{}, Cut: []int64{}, Dots: []int64{}}
	fts, err := newFTSSource(f.db, "zzb", []int64{sp})
	if err != nil {
		t.Fatal(err)
	}
	scan, err := newScanSource(f.db, "zb", []int64{sp})
	if err != nil {
		t.Fatal(err)
	}
	if err := fts.hide(h); err != nil {
		t.Fatal(err)
	}
	if err := scan.hide(h); err != nil {
		t.Fatal(err)
	}
	for name, src := range map[string]searchSource{"fts": fts, "scan": scan} {
		if ids := candidateIDs(t, src); !slices.Equal(ids, []string{"open-f"}) {
			t.Errorf("%s: candidates %q, want only open-f", name, ids)
		}
	}
}
