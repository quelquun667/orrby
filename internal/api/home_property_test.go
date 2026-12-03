package api

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/space"
)

// The trees TestHomeRecentProperty draws.
const (
	// propTrees is 400, a tenth under the race detector (SQLite crawls there).
	propTrees      = 400
	propSharedID   = 700
	propMountedID  = 701
	propGroupIn    = 501 // alex is a member
	propGroupOut   = 502 // alex is not
	propShownLimit = homeRecentMax
)

// propNode is a node of a drawn tree.
type propNode struct {
	ID, Parent, Name   string // Parent "" at the space root
	Space              int64
	IsDir, Trashed     bool
	InheritACL, Hidden bool
	Entries            []access.Entry
	UpdatedAt          int64
	Mtime              sql.NullInt64
}

// propTree is one drawn world: the nodes of four spaces and the entries
// of the two team spaces' roots.
type propTree struct {
	Nodes      []*propNode
	RootACL    map[int64][]access.Entry
	Online     bool // the mounted space
	ShowHidden bool
}

func drawEntries(r *rand.Rand, max int, adminID, alexID int64) []access.Entry {
	principals := []access.Entry{
		{Type: access.User, ID: alexID}, {Type: access.Group, ID: propGroupIn},
		{Type: access.Group, ID: propGroupOut}, {Type: access.User, ID: adminID},
	}
	var out []access.Entry
	for _, i := range r.Perm(len(principals))[:r.IntN(max+1)] {
		e := principals[i]
		e.Level = access.Level(r.IntN(int(access.Write) + 1)) // none to write
		out = append(out, e)
	}
	return out
}

// drawTree draws the four spaces' trees: folders inside earlier folders,
// inheritance cut now and then, hidden nodes, entries for alex, his
// group, another group and the admin, a whole subtree or a file in the
// trash, dot names, dates that tie.
func drawTree(r *rand.Rand, alexSpace, adminSpace, alexID, adminID int64) propTree {
	t := propTree{Online: r.IntN(4) > 0, ShowHidden: r.IntN(3) == 0, RootACL: map[int64][]access.Entry{
		propSharedID: drawEntries(r, 3, adminID, alexID), propMountedID: drawEntries(r, 3, adminID, alexID),
	}}
	n := 0
	for _, sp := range []struct {
		id             int64
		folders, files int
	}{{propSharedID, 8, 12}, {propMountedID, 8, 12}, {alexSpace, 3, 8}, {adminSpace, 1, 4}} {
		var folders []*propNode
		add := func(isDir bool) *propNode {
			n++
			p := &propNode{ID: fmt.Sprintf("p%d", n), Space: sp.id, IsDir: isDir,
				InheritACL: r.IntN(5) > 0, Hidden: r.IntN(5) == 0, UpdatedAt: int64(1 + r.IntN(20))}
			p.Name = p.ID
			if r.IntN(6) == 0 {
				p.Name = "." + p.ID
			}
			if k := r.IntN(len(folders) + 1); k < len(folders) {
				p.Parent = folders[k].ID
			}
			if r.IntN(2) == 0 {
				p.Entries = drawEntries(r, 2, adminID, alexID)
			}
			if sp.id == propMountedID && r.IntN(2) == 0 {
				p.Mtime = sql.NullInt64{Int64: int64(1 + r.IntN(20)), Valid: true}
			}
			t.Nodes = append(t.Nodes, p)
			return p
		}
		for range r.IntN(sp.folders + 1) {
			folders = append(folders, add(true))
		}
		for range 1 + r.IntN(sp.files) {
			add(false)
		}
	}
	// The trash: a whole subtree, now and then a single file.
	if r.IntN(3) == 0 {
		top := t.Nodes[r.IntN(len(t.Nodes))]
		in := map[string]bool{top.ID: true}
		for _, p := range t.Nodes { // parents come before their children
			if in[p.ID] || in[p.Parent] {
				in[p.ID], p.Trashed = true, true
			}
		}
	}
	return t
}

// insert replaces the drawn spaces' content in the database.
func (t propTree) insert(f *filesTest, alexSpace, adminSpace int64) {
	tx, err := f.db.BeginTx(f.t.Context(), nil)
	if err != nil {
		f.t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		if _, err := tx.ExecContext(f.t.Context(), q, args...); err != nil {
			f.t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`DELETE FROM spaces WHERE id IN (?, ?)`, propSharedID, propMountedID)
	exec(`DELETE FROM nodes WHERE space_id IN (?, ?)`, alexSpace, adminSpace)
	exec(`INSERT INTO spaces (id, name, type) VALUES (?, 'Team', 'managed')`, propSharedID)
	exec(`INSERT INTO spaces (id, name, type, root_path) VALUES (?, 'Disk', 'mounted', '/mnt/disk')`, propMountedID)
	exec(`INSERT INTO mounts (space_id, state, show_hidden) VALUES (?, 'ready', ?)`, propMountedID, t.ShowHidden)
	entry := func(sp int64, node any, e access.Entry) {
		pt := "user"
		if e.Type == access.Group {
			pt = "group"
		}
		exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, ?, ?, ?, ?)`,
			sp, node, pt, e.ID, e.Level.String())
	}
	for sp, es := range t.RootACL {
		for _, e := range es {
			entry(sp, nil, e)
		}
	}
	for _, p := range t.Nodes {
		var parent, deleted, rel any
		if p.Parent != "" {
			parent = p.Parent
		}
		if p.Trashed {
			deleted = 1
		}
		if p.Space == propMountedID {
			rel = p.ID
		}
		exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, rel_path, mtime, updated_at, deleted_at,
			inherit_acl, hidden_without_access) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.ID, p.Space, parent, p.Name, p.IsDir, rel, p.Mtime, p.UpdatedAt, deleted, p.InheritACL, p.Hidden)
		for _, e := range p.Entries {
			entry(p.Space, p.ID, e)
		}
	}
	if err := tx.Commit(); err != nil {
		f.t.Fatal(err)
	}
}

// browse is what Recents must hold, found the way the explorer goes: from
// each space root, listing a folder only when the level allows it, showing
// a child only when access.CanSee lets it (and its name is shown), going
// into shown folders, keeping shown files the person may view. Newest
// first, ids breaking ties.
func (t propTree) browse(p access.Person, alexSpace, adminSpace int64, alexID, adminID int64) []string {
	children := map[string][]*propNode{}
	for _, n := range t.Nodes {
		if !n.Trashed {
			key := fmt.Sprint(n.Space, "/", n.Parent)
			children[key] = append(children[key], n)
		}
	}
	type found struct {
		id string
		at int64
	}
	var out []found
	var walk func(sp int64, rules access.Space, mounted bool, folder string, chain access.Chain)
	walk = func(sp int64, rules access.Space, mounted bool, folder string, chain access.Chain) {
		if !access.Allows(access.Effective(p, rules, chain), access.List) {
			return
		}
		for _, c := range children[fmt.Sprint(sp, "/", folder)] {
			cc := append(access.Chain{{Entries: c.Entries, InheritACL: c.InheritACL, HiddenWithoutAccess: c.Hidden}}, chain...)
			if !access.CanSee(p, rules, cc) || mounted && !t.ShowHidden && strings.HasPrefix(c.Name, ".") {
				continue
			}
			switch {
			case c.IsDir:
				walk(sp, rules, mounted, c.ID, cc)
			case access.Allows(access.Effective(p, rules, cc), access.View):
				at := c.UpdatedAt
				if c.Mtime.Valid {
					at = c.Mtime.Int64
				}
				out = append(out, found{c.ID, at})
			}
		}
	}
	walk(propSharedID, access.Space{Kind: access.Shared}, false, "", access.Chain{{Entries: t.RootACL[propSharedID], InheritACL: true}})
	if t.Online {
		walk(propMountedID, access.Space{Kind: access.Mounted}, true, "", access.Chain{{Entries: t.RootACL[propMountedID], InheritACL: true}})
	}
	walk(alexSpace, access.Space{Kind: access.Personal, OwnerID: alexID}, false, "", access.Chain{{InheritACL: true}})
	walk(adminSpace, access.Space{Kind: access.Personal, OwnerID: adminID}, false, "", access.Chain{{InheritACL: true}})
	slices.SortFunc(out, func(a, b found) int {
		if c := cmp.Compare(b.at, a.at); c != 0 {
			return c
		}
		return strings.Compare(b.id, a.id)
	})
	ids := make([]string, len(out))
	for i, o := range out {
		ids[i] = o.id
	}
	return ids
}

// Recents hold a file if and only if browsing reaches it and the person
// may open it, on random trees, for alex and for the admin.
func TestHomeRecentProperty(t *testing.T) {
	t.Parallel()
	f := newFilesTest(t)
	f.exec(`INSERT INTO groups (id, name) VALUES (?, 'in'), (?, 'out')`, propGroupIn, propGroupOut)
	f.exec(`INSERT INTO group_members (group_id, user_id) VALUES (?, ?)`, propGroupIn, f.alex.ID)
	r := rand.New(rand.NewPCG(16, 11)) //nolint:gosec // G404: a fixed seed, for trees drawn the same each run
	people := map[string]access.Person{}
	for name, u := range map[string]int64{"alex": f.alex.ID, "admin": f.admin.ID} {
		user, err := f.srv.q.GetUserByID(t.Context(), u)
		if err != nil {
			t.Fatal(err)
		}
		if people[name], err = personOf(t.Context(), f.srv.q, user); err != nil {
			t.Fatal(err)
		}
	}
	shown := 0
	trees := propTrees
	if raceEnabled {
		trees = propTrees / 10
	}
	for i := range trees {
		tree := drawTree(r, f.alexSpace, f.adminSpace, f.alex.ID, f.admin.ID)
		tree.insert(f, f.alexSpace, f.adminSpace)
		f.srv.openMount = func(id int64) (space.Space, error) {
			if id == propMountedID && tree.Online {
				return nil, nil
			}
			return nil, errors.New("offline")
		}
		all, err := f.srv.q.ListSpaces(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"alex", "admin"} {
			p := people[name]
			want := tree.browse(p, f.alexSpace, f.adminSpace, f.alex.ID, f.admin.ID)
			got, err := f.srv.recentFiles(t.Context(), p, all, propShownLimit)
			if err != nil {
				t.Fatal(err)
			}
			ids := make([]string, len(got))
			for k, g := range got {
				ids[k] = g.ID
			}
			if !slices.Equal(ids, want) {
				t.Fatalf("tree %d, %s: recent = %v, browsing reaches %v", i, name, ids, want)
			}
			shown += len(ids)
		}
	}
	t.Logf("%d trees, %d files shown", trees, shown)
}
