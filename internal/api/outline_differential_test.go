package api

// Differential test of the outline read of #336 (cross-check, 2026-11-27):
// spaceOutline (the person's grants first, then the entries of the nodes on
// the ways only) must give exactly what two references give, over random
// spaces with a fixed seed:
//   - old: the read before the PR's fix: every entry of the space, ways
//     down to the nodes that grant the person something;
//   - full: every entry of the space, a way down to EVERY node (no
//     Grants shortcut at all).

import (
	"database/sql"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

func oldSpaceOutline(t *testing.T, s *Server, p access.Person, sp store.Space, level access.Level) access.Outline {
	t.Helper()
	ctx := t.Context()
	as := spaceRules(sp)
	if level > access.None || as.Kind == access.Personal || p.IsAdmin {
		return access.Outline{Root: level}
	}
	entries, err := s.q.ListSpaceACL(ctx, sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	ix := newACLIndex(entries)
	root := access.Node{Entries: ix.root, InheritACL: true}
	var ids []string
	for id, own := range ix.byNode {
		if access.Grants(p, access.Node{Entries: own}) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return access.OutlineOf(p, as, false, root, nil)
	}
	byID := map[string]store.Node{}
	for start := 0; start < len(ids); start += outlineBatch {
		rows, err := s.q.OutlineNodes(ctx, ids[start:min(start+outlineBatch, len(ids))])
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range rows {
			byID[n.ID] = n
		}
	}
	ways := make([]access.Way, 0, len(ids))
	for _, id := range ids {
		if way, ok := wayDown(byID, ix, sp.ID, id); ok {
			ways = append(ways, way)
		}
	}
	hideDots, err := s.hidesDots(ctx, s.q, sp)
	if err != nil {
		t.Fatal(err)
	}
	return access.OutlineOf(p, as, hideDots, root, ways)
}

// fullSpaceOutline walks a way to every node of the space, from the rows
// the generator wrote (not from OutlineNodes).
func fullSpaceOutline(t *testing.T, s *Server, p access.Person, sp store.Space, level access.Level, nodes []store.Node) access.Outline {
	t.Helper()
	ctx := t.Context()
	as := spaceRules(sp)
	if level > access.None || as.Kind == access.Personal || p.IsAdmin {
		return access.Outline{Root: level}
	}
	entries, err := s.q.ListSpaceACL(ctx, sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	ix := newACLIndex(entries)
	root := access.Node{Entries: ix.root, InheritACL: true}
	byID := map[string]store.Node{}
	for _, n := range nodes {
		byID[n.ID] = n
	}
	var ways []access.Way
	for _, n := range nodes {
		if way, ok := wayDown(byID, ix, sp.ID, n.ID); ok {
			ways = append(ways, way)
		}
	}
	hideDots, err := s.hidesDots(ctx, s.q, sp)
	if err != nil {
		t.Fatal(err)
	}
	return access.OutlineOf(p, as, hideDots, root, ways)
}

func trueKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		if v {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func describeOutline(o access.Outline) string {
	return fmt.Sprintf("root=%v listed=%v open=%v passages=%v", o.Root, o.Listed(), trueKeys(o.Open), trueKeys(o.Passages))
}

func TestOutlineReadDifferential(t *testing.T) {
	f := usedWorld(t)
	ctx := t.Context()
	// A fixed seed: the same cases on every run.
	rng := rand.New(rand.NewPCG(336, 27112026)) //nolint:gosec // not for secrets
	levels := []string{"none", "drop", "read", "write", "full"}
	// 400 spaces take minutes under -race: the Long tests run them all,
	// the short suite a tenth.
	cases := 400
	if testing.Short() {
		cases = 40
	}
	compared, withOpen, withPassage := 0, 0, 0
	for c := range cases {
		spaceID := int64(10000 + c)
		mounted := c%3 == 2
		readOnly := mounted && c%6 == 2
		if mounted {
			ro := 0
			if readOnly {
				ro = 1
			}
			f.exec(`INSERT INTO spaces (id, name, type, root_path, read_only) VALUES (?, ?, 'mounted', '/mnt/x', ?)`, spaceID, "S"+strconv.Itoa(c), ro)
			f.exec(`INSERT INTO mounts (space_id, show_hidden) VALUES (?, ?)`, spaceID, c%4 == 0)
		} else {
			f.exec(`INSERT INTO spaces (id, name, type) VALUES (?, ?, 'managed')`, spaceID, "S"+strconv.Itoa(c))
		}
		// The people: the person (user 7, groups 3 and 4, or no group), and
		// principals that must not count: user 3 and 4 (the numbers of the
		// groups), group 7 (the number of the person), group 9, user 9.
		person := access.Person{UserID: 7, GroupIDs: []int64{3, 4}}
		switch c % 4 {
		case 1:
			person.GroupIDs = nil
		case 2:
			person.GroupIDs = []int64{4}
		}
		type pr struct {
			typ string
			id  int64
		}
		pool := []pr{{"user", 7}, {"user", 7}, {"group", 3}, {"group", 4}, {"user", 3}, {"user", 4}, {"group", 7}, {"group", 9}, {"user", 9}}

		nNodes := 3 + rng.IntN(38)
		dirs := []string{""}
		used := map[string]bool{}
		for j := range nNodes {
			parent := dirs[rng.IntN(len(dirs))]
			isDir := rng.IntN(5) > 0
			name := "n" + strconv.Itoa(j)
			switch rng.IntN(8) {
			case 0:
				name = ".dot" + strconv.Itoa(j)
			case 1:
				name = "Same" // duplicates under another parent only
			}
			if used[parent+"/"+name] {
				name += strconv.Itoa(j)
			}
			used[parent+"/"+name] = true
			id := fmt.Sprintf("d%d-n%d", c, j)
			var pa any
			if parent != "" {
				pa = parent
			}
			inherit, hidden := 1, 0
			if rng.IntN(5) == 0 {
				inherit = 0
			}
			if rng.IntN(5) == 0 {
				hidden = 1
			}
			var deleted any
			if rng.IntN(10) == 0 {
				deleted = 12345
			}
			f.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, inherit_acl, hidden_without_access, deleted_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				id, spaceID, pa, name, isDir, inherit, hidden, deleted)
			if isDir {
				dirs = append(dirs, id)
			}
			// Entries: 0 to 3 distinct principals, any level.
			if rng.IntN(100) < 45 {
				seen := map[pr]bool{}
				for range 1 + rng.IntN(3) {
					e := pool[rng.IntN(len(pool))]
					if seen[e] {
						continue
					}
					seen[e] = true
					f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, ?, ?, ?, ?)`,
						spaceID, id, e.typ, e.id, levels[rng.IntN(len(levels))])
				}
			}
		}
		// Root entries: mostly none for the person (a closed root), sometimes
		// an entry of another principal or a level none, rarely open.
		seenRoot := map[pr]bool{}
		for range rng.IntN(3) {
			e := pool[rng.IntN(len(pool))]
			if seenRoot[e] {
				continue
			}
			seenRoot[e] = true
			lvl := "none"
			if (e == pr{"user", 7} || e == pr{"group", 3}) && rng.IntN(4) != 0 {
				lvl = "none"
			} else if rng.IntN(3) == 0 {
				lvl = levels[rng.IntN(len(levels))]
			}
			f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, NULL, ?, ?, ?)`, spaceID, e.typ, e.id, lvl)
		}
		all := f.allNodes(t, spaceID)
		sp, err := f.srv.q.GetSpace(ctx, spaceID)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []access.Person{person, {UserID: 8, GroupIDs: []int64{9}}, {UserID: 9}, {UserID: 7, GroupIDs: []int64{3, 4}, IsAdmin: c%10 == 0}} {
			level, err := rootLevel(ctx, f.srv.q, p, sp)
			if err != nil {
				t.Fatal(err)
			}
			got, err := f.srv.spaceOutline(ctx, f.srv.q, p, sp, level)
			if err != nil {
				t.Fatal(err)
			}
			for name, want := range map[string]access.Outline{
				"old":  oldSpaceOutline(t, f.srv, p, sp, level),
				"full": fullSpaceOutline(t, f.srv, p, sp, level, all),
			} {
				compared++
				if describeOutline(got) != describeOutline(want) {
					t.Errorf("case %d (space %d, %s) person %+v vs %s:\n new  %s\n %-5s%s", c, spaceID, sp.Type, p, name, describeOutline(got), name, describeOutline(want))
				}
				for _, n := range all {
					if got.Passage(n.ID) != want.Passage(n.ID) || got.Shows(n.ID) != want.Shows(n.ID) {
						t.Errorf("case %d person %+v vs %s: Passage/Shows differ on %s", c, p, name, n.ID)
					}
				}
				if got.Passage("") != want.Passage("") || got.Listed() != want.Listed() {
					t.Errorf("case %d person %+v vs %s: Passage(root)/Listed differ", c, p, name)
				}
			}
			if len(got.Open) > 0 {
				withOpen++
			}
			if len(got.Passages) > 0 {
				withPassage++
			}
		}
	}
	// Personal space: early return in both.
	sp, err := f.srv.q.GetSpace(ctx, f.alexSpace)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []access.Person{{UserID: f.alex.ID}, {UserID: 99}} {
		level, _ := rootLevel(ctx, f.srv.q, p, sp)
		got, err := f.srv.spaceOutline(ctx, f.srv.q, p, sp, level)
		if err != nil {
			t.Fatal(err)
		}
		if want := oldSpaceOutline(t, f.srv, p, sp, level); describeOutline(got) != describeOutline(want) {
			t.Errorf("personal space, person %d: %s vs %s", p.UserID, describeOutline(got), describeOutline(want))
		}
	}
	t.Logf("%d comparisons, %d outlines with an open folder, %d with a passage", compared, withOpen, withPassage)
	// The generator must reach both shapes often (400 cases gave 884 and
	// 598, 40 cases 90 and 52).
	if withOpen < cases/4 || withPassage < cases/8 {
		t.Errorf("the generator is too weak: %d open, %d passages", withOpen, withPassage)
	}
}

// allNodes reads every node row of a space (trashed ones included).
func (f *filesEnv) allNodes(t *testing.T, space int64) []store.Node {
	t.Helper()
	rows, err := f.srv.db.QueryContext(t.Context(), `SELECT id, space_id, parent_id, name, is_dir, inherit_acl, hidden_without_access, deleted_at FROM nodes WHERE space_id = ? ORDER BY rowid`, space)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []store.Node
	for rows.Next() {
		var n store.Node
		var parent sql.NullString
		var del sql.NullInt64
		if err := rows.Scan(&n.ID, &n.SpaceID, &parent, &n.Name, &n.IsDir, &n.InheritAcl, &n.HiddenWithoutAccess, &del); err != nil {
			t.Fatal(err)
		}
		n.ParentID = parent
		n.DeletedAt = del
		out = append(out, n)
	}
	return out
}
