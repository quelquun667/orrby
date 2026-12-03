package directory

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
)

// Property: whatever the plan, no capped person gets more than the cap, and a
// locked folder (a Deny on a group, or on a SID Orrby does not know) gives
// nothing to a non-administrator. Fixed seed: a failure replays.
func TestPlanRightsNeverAboveTheCapProperty(t *testing.T) {
	r := rand.New(rand.NewSource(310)) //nolint:gosec // a fixed seed: the same draws at each run
	lv := []access.Level{access.Read, access.Write, access.Full}
	draws := 20000
	if testing.Short() {
		draws = 2000
	}
	for it := 0; it < draws; it++ {
		// tree: f0 (root child), f1 under f0, f2 under f1, f3 under f0, f4 root child
		parents := []string{"", "f0", "f1", "f0", ""}
		st := RightsState{}
		for i, p := range parents {
			st.Folders = append(st.Folders, StateFolder{ID: fmt.Sprint("f", i), Name: fmt.Sprint("n", i), ParentID: p, Inherit: r.Intn(4) != 0})
		}
		for _, node := range []string{"", "f0", "f1", "f2", "f3", "f4"} {
			if r.Intn(3) == 0 {
				k := []string{"user", "group"}[r.Intn(2)]
				st.Entries = append(st.Entries, StateEntry{NodeID: node, Kind: k, ID: int64(1 + r.Intn(3)), Level: lv[r.Intn(3)].String()})
			}
		}
		groupsOf := map[int64][]int64{}
		for u := int64(1); u <= 3; u++ {
			for g := int64(1); g <= 3; g++ {
				if r.Intn(2) == 0 {
					groupsOf[u] = append(groupsOf[u], g)
				}
			}
		}
		found := map[string]string{}
		var folders []addon.RightsFolder
		type capAt struct {
			node string
			uid  int64
			lvl  access.Level
		}
		var caps []capAt
		for i := -1; i < 5; i++ {
			if r.Intn(3) == 0 {
				continue
			}
			node, path := "", ""
			if i >= 0 {
				node, path = fmt.Sprint("f", i), fmt.Sprint("n", i)
			}
			found[path] = node
			f := addon.RightsFolder{Path: path, CutInheritance: r.Intn(3) == 0}
			for k := r.Intn(3); k > 0; k-- {
				kind := []string{"user", "group"}[r.Intn(2)]
				f.Entries = append(f.Entries, addon.RightsEntry{Principal: addon.Principal{Kind: kind, ID: int64(1 + r.Intn(3))}, Level: lv[r.Intn(3)]})
			}
			if r.Intn(4) == 0 {
				f.Manual = []string{"deny_group", "deny_unknown"}[r.Intn(2)]
			}
			if r.Intn(2) == 0 {
				u := int64(1 + r.Intn(3))
				l := []access.Level{access.None, access.Read}[r.Intn(2)]
				f.Caps = append(f.Caps, user(u, l))
				if f.Manual == "" {
					caps = append(caps, capAt{node, u, l})
				}
			}
			folders = append(folders, f)
		}
		replace := r.Intn(2) == 0
		p := PlanRights(st, found, folders, replace, groupsOf)
		if p.Blocked() || p.HasInvalid {
			continue
		}
		sim := newSimulation(st, p.Writes)
		for _, c := range caps {
			got := sim.effective(access.Person{UserID: c.uid, GroupIDs: groupsOf[c.uid]}, c.node)
			if got > c.lvl {
				t.Fatalf("iteration %d: user %d gets %v at %q, cap %v\nstate %+v\nplan %+v\nfolders %+v groups %v replace %v", it, c.uid, got, c.node, c.lvl, st, p.Writes, folders, groupsOf, replace)
			}
		}
		for _, w := range p.Writes {
			if w.Manual != "" && w.Node != "" {
				if !w.Cut || len(w.Entries) != 0 {
					t.Fatalf("locked folder not locked %+v", w)
				}
				for u := int64(1); u <= 3; u++ {
					if g := sim.effective(access.Person{UserID: u, GroupIDs: groupsOf[u]}, w.Node); g != access.None {
						t.Fatalf("locked folder %s gives %v to %d (sim)", w.Node, g, u)
					}
				}
			}
		}
	}
}
