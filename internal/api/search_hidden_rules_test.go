package api

// The candidate queries leave out what the caller cannot reach (#151):
// they must agree with reachAll, which applies internal/access, on any
// tree.

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

// hiddenFor builds the candidate scope of user u over the spaces ids, the
// way searchNodes does.
func (f *filesTest) hiddenFor(u store.User, ids []int64) searchHidden {
	f.t.Helper()
	ctx := f.t.Context()
	p, err := personOf(ctx, f.srv.q, u)
	if err != nil {
		f.t.Fatal(err)
	}
	spaces, judges := map[int64]store.Space{}, map[int64]recentJudge{}
	var reached []int64
	for _, id := range ids {
		sp, err := f.srv.q.GetSpace(ctx, id)
		if err != nil {
			f.t.Fatal(err)
		}
		j, ok, err := f.srv.reachJudge(ctx, p, sp)
		if err != nil {
			f.t.Fatal(err)
		}
		if ok {
			spaces[id], judges[id] = sp, j
			reached = append(reached, id)
		}
	}
	h, err := f.srv.searchHiddenOf(ctx, reached, spaces, judges, map[int64]*spaceReach{})
	if err != nil {
		f.t.Fatal(err)
	}
	return h
}

// candidateIDs reads every candidate of the source.
func candidateIDs(t *testing.T, src searchSource) []string {
	t.Helper()
	cands, done, err := src.next(t.Context(), searchPos{}, 100000)
	if err != nil || !done {
		t.Fatalf("done %v, err %v", done, err)
	}
	ids := make([]string, len(cands))
	for i, c := range cands {
		ids[i] = c.nodeID
	}
	slices.Sort(ids)
	return ids
}

// The sources leave out a hidden folder's content and the dot names a mount
// hides, for the caller who cannot see them, and keep them for the admin.
func TestSearchSourcesLeaveOutHiddenSubtrees(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	spaces := []int64{f.alexSpace, 700, f.mountedSpace}
	for _, c := range []struct {
		who        string
		u          store.User
		out, kept  []string
		spacesUsed []int64
	}{
		{"alex", f.alex, []string{"t-hidden-f", "m-dot", "m-under-dot"}, []string{"f-exact", "t-open", "m-file"}, spaces},
		{"admin", f.admin, []string{"m-dot", "m-under-dot"}, []string{"t-hidden-f", "t-open", "m-file"}, []int64{700, f.mountedSpace}},
	} {
		h := f.hiddenFor(c.u, c.spacesUsed)
		fts, err := newFTSSource(f.db, "ecole", c.spacesUsed)
		if err != nil {
			t.Fatal(err)
		}
		scan, err := newScanSource(f.db, "ec", c.spacesUsed)
		if err != nil {
			t.Fatal(err)
		}
		for name, src := range map[string]interface {
			searchSource
			hide(searchHidden) error
		}{"fts": fts, "scan": scan} {
			if err := src.hide(h); err != nil {
				t.Fatal(err)
			}
			ids := candidateIDs(t, src)
			for _, id := range c.out {
				if slices.Contains(ids, id) {
					t.Errorf("%s, %s: %s is a candidate", c.who, name, id)
				}
			}
			for _, id := range c.kept {
				if !slices.Contains(ids, id) && (c.who == "alex" || id != "f-exact") {
					t.Errorf("%s, %s: %s is not a candidate (%q)", c.who, name, id, ids)
				}
			}
		}
	}
}

// randomTree is one space of TestSearchHiddenMatchesTheAccessRules.
type randomTree struct {
	space int64
	word  string
	judge recentJudge
}

// insertRandomTree adds to the database a space of random nodes, entries,
// inheritance breaks, hidden flags, trashed nodes and dot names, all named
// with word, and returns it with a random caller.
func insertRandomTree(ctx context.Context, t *testing.T, tx *sql.Tx, r *rand.Rand, space int64, word string) randomTree {
	t.Helper()
	exec := func(q string, args ...any) {
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	const me, other = 501, 502
	groups := []int64{71, 72, 73}
	p := access.Person{UserID: me, IsAdmin: r.IntN(10) == 0}
	for _, g := range groups {
		if r.IntN(2) == 0 {
			p.GroupIDs = append(p.GroupIDs, g)
		}
	}
	j := recentJudge{Person: p, Available: true}
	switch k := r.IntN(10); {
	case k < 6:
		j.Space = access.Space{Kind: access.Shared}
	case k < 9:
		j.Space = access.Space{Kind: access.Mounted}
		j.Mounted, j.ShowHidden = true, r.IntN(2) == 0
	default:
		j.Space = access.Space{Kind: access.Personal, OwnerID: me}
		if r.IntN(3) == 0 {
			j.Space.OwnerID = other
		}
	}
	exec(`INSERT INTO spaces (id, name, type) VALUES (?, ?, 'managed')`, space, fmt.Sprintf("Random %d", space))
	levels := []string{"none", "drop", "read", "write", "full"}
	entry := func(node any) {
		pt, pid := "user", int64(me)
		switch r.IntN(4) {
		case 0:
			pid = other
		case 1, 2:
			pt, pid = "group", groups[r.IntN(len(groups))]
		}
		exec(`INSERT OR IGNORE INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, ?, ?, ?, ?)`,
			space, node, pt, pid, levels[r.IntN(len(levels))])
	}
	// The root mostly lets the caller read, so that most trees are compared.
	exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, NULL, 'user', ?, ?)`,
		space, me, levels[2+r.IntN(3)])
	if r.IntN(3) == 0 {
		entry(nil)
	}
	var dirs []string
	for k := range 1 + r.IntN(14) {
		id := fmt.Sprintf("r%d-%d", space, k)
		var parent any
		if len(dirs) > 0 && r.IntN(4) > 0 {
			parent = dirs[r.IntN(len(dirs))]
		}
		name := fmt.Sprintf("%s %d", word, k)
		if r.IntN(7) == 0 {
			name = "." + word + " " + fmt.Sprint(k)
		}
		isDir := r.IntN(2) == 0
		var deleted any
		if r.IntN(10) == 0 {
			deleted = 1
		}
		exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, inherit_acl, hidden_without_access, deleted_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, space, parent, name, isDir, r.IntN(4) > 0, r.IntN(3) == 0, deleted)
		for range r.IntN(3) * r.IntN(2) {
			entry(id)
		}
		if isDir {
			dirs = append(dirs, id)
		}
	}
	return randomTree{space: space, word: word, judge: j}
}

// On random trees (spaces shared, mounted and personal, groups, entries at
// any level, inheritance breaks, hidden folders, trash, dot names), the
// candidates of both sources are exactly the nodes reachAll reaches.
func TestSearchHiddenMatchesTheAccessRules(t *testing.T) {
	t.Parallel()
	f := newFilesTest(t)
	ctx := t.Context()
	r := rand.New(rand.NewPCG(151, 2026)) //nolint:gosec // a fixed seed: the same trees at each run
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Ten trees share a word ("qaa", "qab"…): each search still meets the
	// names of nine other spaces, which must not come out. One word for all
	// 700 made each search read the 5 000 names of every space: 15 of the
	// 23 minutes of internal/api under -race (#337).
	var trees []randomTree
	for i := range 700 {
		g := i / 10
		word := "q" + string(rune('a'+g/26)) + string(rune('a'+g%26))
		trees = append(trees, insertRandomTree(ctx, t, tx, r, int64(20000+i), word))
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	compared, reached := 0, 0
	for _, tr := range trees {
		root, err := f.srv.q.ListSpaceRootACL(ctx, tr.space)
		if err != nil {
			t.Fatal(err)
		}
		if !access.Allows(access.Effective(tr.judge.Person, tr.judge.Space, buildChain(nil, root)), access.List) {
			continue // reachJudge leaves the space out
		}
		sp := store.Space{ID: tr.space}
		reach, err := newSpaceReach(ctx, f.srv.q, sp, tr.judge)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for k := range 15 {
			ids = append(ids, fmt.Sprintf("r%d-%d", tr.space, k))
		}
		nodes, err := f.srv.q.ListNodesByID(ctx, ids)
		if err != nil {
			t.Fatal(err)
		}
		got, err := reach.reachAll(ctx, nodes)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{}
		for _, g := range got {
			want = append(want, g.Node.ID)
		}
		slices.Sort(want)
		h, err := f.srv.searchHiddenOf(ctx, []int64{tr.space}, map[int64]store.Space{tr.space: sp},
			map[int64]recentJudge{tr.space: tr.judge}, map[int64]*spaceReach{})
		if err != nil {
			t.Fatal(err)
		}
		fts, err := newFTSSource(f.db, tr.word, []int64{tr.space})
		if err != nil {
			t.Fatal(err)
		}
		scan, err := newScanSource(f.db, tr.word[1:], []int64{tr.space})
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
			if ids := candidateIDs(t, src); !slices.Equal(ids, want) {
				t.Errorf("space %d (%+v), %s: candidates %q, reachAll %q", tr.space, tr.judge, name, ids, want)
			}
		}
		compared++
		reached += len(want)
	}
	if compared < 500 {
		t.Errorf("%d trees compared, want 500 at least", compared)
	}
	t.Logf("%d trees compared, %d nodes reached", compared, reached)
}

// Two people who search the same spaces share a cached scan only when the
// same is hidden from them: the admin's scan, which holds the hidden
// folder of Team, is not served to alex.
func TestSearchScanCacheKeepsHiddenApart(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	spaces := []int64{700}
	for _, c := range []struct {
		who  string
		u    store.User
		want bool
	}{{"admin", f.admin, true}, {"alex", f.alex, false}} {
		scan, err := newScanSource(f.db, "ec", spaces)
		if err != nil {
			t.Fatal(err)
		}
		scan.cache = &f.srv.searchScans
		if err := scan.hide(f.hiddenFor(c.u, spaces)); err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(candidateIDs(t, scan), "t-hidden-f"); got != c.want {
			t.Errorf("%s: t-hidden-f a candidate = %v, want %v", c.who, got, c.want)
		}
	}
}
