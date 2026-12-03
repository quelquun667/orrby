package api

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

// storageCase is a random space for the property test: rows, access
// entries and a caller.
type storageCase struct {
	rows    []storageRow
	entries []store.AclEntry
	judge   recentJudge
	sp      store.Space
}

func randomStorageCase(r *rand.Rand) storageCase {
	var c storageCase
	kind := []access.SpaceKind{access.Personal, access.Shared, access.Mounted}[r.IntN(3)]
	c.sp = store.Space{ID: 7, Type: "managed"}
	if kind == access.Personal {
		c.sp.OwnerID.Int64, c.sp.OwnerID.Valid = int64(1+r.IntN(2)), true
	}
	if kind == access.Mounted {
		c.sp.Type = "mounted"
	}
	person := access.Person{UserID: 1, IsAdmin: r.IntN(8) == 0}
	if r.IntN(2) == 0 {
		person.GroupIDs = []int64{10}
	}
	c.judge = recentJudge{Person: person, Space: access.Space{Kind: kind, OwnerID: c.sp.OwnerID.Int64},
		Mounted: kind == access.Mounted, Available: r.IntN(10) != 0, ShowHidden: r.IntN(2) == 0}
	levels := []string{"none", "drop", "read", "read", "write", "full"}
	grant := func(node string) {
		e := store.AclEntry{SpaceID: 7, PrincipalType: "user", PrincipalID: int64(1 + r.IntN(2)), Level: levels[r.IntN(len(levels))]}
		if r.IntN(3) == 0 {
			e.PrincipalType, e.PrincipalID = "group", 10
		}
		if node != "" {
			e.NodeID.String, e.NodeID.Valid = node, true
		}
		c.entries = append(c.entries, e)
	}
	for range 1 + r.IntN(2) {
		grant("")
	}
	n := 5 + r.IntN(60)
	var folders []string
	for i := range n {
		row := storageRow{ID: fmt.Sprintf("n%02d", i), IsDir: r.IntN(3) == 0, InheritACL: r.IntN(6) != 0,
			Hidden: r.IntN(5) == 0, UpdatedAt: int64(r.IntN(10)) * 365 * 86400}
		if len(folders) > 0 && r.IntN(4) != 0 {
			row.ParentID = folders[r.IntN(len(folders))]
		}
		switch r.IntN(20) {
		case 0:
			row.ParentID = "gone" // a folder that was not read
		case 1:
			row.ParentID = fmt.Sprintf("n%02d", r.IntN(n)) // maybe a file, maybe itself, maybe below
		}
		row.Name = []string{"a.pdf", "b.JPG", ".hidden", "c", "d.tar.gz", "e.", "f.mp4"}[r.IntN(7)]
		if row.IsDir {
			folders = append(folders, row.ID)
		} else {
			row.Size = int64(r.IntN(4)) * 100
			row.Mime = []string{"image/jpeg", "video/mp4", "text/plain", "", "application/zip"}[r.IntN(5)]
			row.Queued = r.IntN(5) == 0
			if r.IntN(2) == 0 {
				row.SHA256 = []string{"h1", "h2"}[r.IntN(2)]
			}
		}
		if r.IntN(4) == 0 {
			grant(row.ID)
		}
		c.rows = append(c.rows, row)
	}
	if r.IntN(10) == 0 && n > 0 {
		c.rows = append(c.rows, c.rows[r.IntN(n)]) // read twice
	}
	r.Shuffle(len(c.rows), func(a, b int) { c.rows[a], c.rows[b] = c.rows[b], c.rows[a] })
	return c
}

// storageBrute is the reference: each row judged on its own, with the
// rules of Recents (recentVisible, recentFolderOK) and of a listing
// (visibleChildren), its path walked from scratch.
type storageBrute struct {
	reached    map[string]bool
	bytes      map[string]int64
	files      map[string]int64
	childCount map[string]int64
}

func bruteStorage(c storageCase) storageBrute {
	b := storageBrute{reached: map[string]bool{}, bytes: map[string]int64{}, files: map[string]int64{}, childCount: map[string]int64{}}
	byID := map[string]storageRow{}
	for _, r := range c.rows {
		if _, ok := byID[r.ID]; !ok {
			byID[r.ID] = r
		}
	}
	node := func(r storageRow) store.Node {
		return store.Node{ID: r.ID, Name: r.Name, IsDir: r.IsDir, InheritAcl: r.InheritACL, HiddenWithoutAccess: r.Hidden}
	}
	// path is the folders r is in, from the root down; ok is false when one
	// is missing, is a file, or loops.
	path := func(r storageRow) ([]store.Node, bool) {
		var up []store.Node
		seen := map[string]bool{r.ID: true}
		for p := r.ParentID; p != ""; {
			f, ok := byID[p]
			if !ok || !f.IsDir || seen[p] {
				return nil, false
			}
			seen[p] = true
			up = append(up, node(f))
			p = f.ParentID
		}
		slices.Reverse(up)
		return up, true
	}
	names := func(nodes []store.Node) []string {
		out := make([]string, len(nodes))
		for i, n := range nodes {
			out[i] = n.Name
		}
		return out
	}
	acl := newACLIndex(c.entries)
	for id, r := range byID {
		p, ok := path(r)
		if !ok {
			continue
		}
		if r.IsDir {
			self := append(slices.Clone(p), node(r))
			b.reached[id] = recentFolderOK(c.judge, names(self), acl.chain(self))
			continue
		}
		parent := acl.chain(p)
		b.reached[id] = recentVisible(c.judge, recentCandidate{Name: r.Name, Folders: names(p),
			ParentChain: parent, FileChain: append(access.Chain{acl.node(node(r))}, parent...)})
	}
	for id, r := range byID {
		if !b.reached[id] {
			continue
		}
		p, _ := path(r)
		if r.IsDir {
			self := append(slices.Clone(p), node(r))
			var kids []store.Node
			for _, k := range byID {
				if k.ParentID == id && nameShown(c.judge, k.Name) {
					kids = append(kids, node(k))
				}
			}
			b.childCount[id] = int64(len(visibleChildren(c.judge.Person, c.sp, acl.chain(self), kids, acl)))
			continue
		}
		b.bytes[id], b.files[id] = r.Size, 1
		for _, f := range p {
			b.bytes[f.ID] += r.Size
			b.files[f.ID]++
		}
	}
	return b
}

// reachStorage and sumStorage agree with the reference on random spaces:
// who is reached, what each folder holds, what a listing shows, and every
// number of the report and the duplicates.
func TestStorageReachMatchesBruteForce(t *testing.T) {
	now := time.Unix(10*365*86400, 0)
	var deep, grouped int // cases that reach below a folder, that have a group
	defer func() {
		if !t.Failed() && (deep < 300 || grouped < 300) {
			t.Errorf("only %d cases reach below a folder and %d have a duplicate group: the cases test little", deep, grouped)
		}
	}()
	for seed := range uint64(1500) {
		r := rand.New(rand.NewPCG(seed, 135)) //nolint:gosec // seeded: a failure names its case
		c := randomStorageCase(r)
		got := reachStorage(c.judge, newACLIndex(c.entries), c.rows)
		want := bruteStorage(c)
		first := map[string]int32{}
		for i, row := range c.rows {
			if _, ok := first[row.ID]; !ok {
				first[row.ID] = int32(i)
			}
		}
		for id, i := range first {
			if got.reached[i] != want.reached[id] {
				t.Fatalf("seed %d: %s reached %v, want %v", seed, id, got.reached[i], want.reached[id])
			}
			if !want.reached[id] {
				continue
			}
			if got.bytes[i] != want.bytes[id] || got.files[i] != want.files[id] {
				t.Fatalf("seed %d: %s holds %d B / %d files, want %d / %d", seed, id, got.bytes[i], got.files[i], want.bytes[id], want.files[id])
			}
			if c.rows[i].IsDir && got.childCount[i] != want.childCount[id] {
				t.Fatalf("seed %d: %s lists %d, want %d", seed, id, got.childCount[i], want.childCount[id])
			}
		}
		for i := range c.rows {
			if int32(i) != first[c.rows[i].ID] && got.reached[i] {
				t.Fatalf("seed %d: the second row of %s is reached", seed, c.rows[i].ID)
			}
		}
		sums := sumStorage(got, now)
		checkSums(t, seed, c, want, sums, got, now)
		if slices.ContainsFunc(got.order, func(i int32) bool { return got.parent[i] >= 0 && !c.rows[i].IsDir }) {
			deep++
		}
		if len(sums.groups) > 0 {
			grouped++
		}
	}
}

// checkSums checks sumStorage against sums made from the reference.
func checkSums(t *testing.T, seed uint64, c storageCase, want storageBrute, s storageSums, tree *storageTree, now time.Time) {
	t.Helper()
	var files []storageRow
	seen := map[string]bool{}
	for _, r := range c.rows {
		if !r.IsDir && want.reached[r.ID] && !seen[r.ID] {
			seen[r.ID] = true
			files = append(files, r)
		}
	}
	cats := usageByCategory(nil)
	exts := map[string]storageExtension{}
	var rootFiles, rootBytes, hashing, wasted int64
	groups := map[string][]string{}
	// A queued file counts only next to another reached file of its size.
	sizes := map[int64]int{}
	for _, f := range files {
		if f.Size > 0 {
			sizes[f.Size]++
		}
	}
	for _, f := range files {
		cat := slices.IndexFunc(categoryOrder, func(x fileCategory) bool { return x == categoryOf(f.Mime) })
		cats[cat].Bytes += f.Size
		cats[cat].Files++
		e := exts[extensionOf(f.Name)]
		e.Extension, e.Files, e.Bytes = extensionOf(f.Name), e.Files+1, e.Bytes+f.Size
		exts[e.Extension] = e
		if f.ParentID == "" {
			rootFiles, rootBytes = rootFiles+1, rootBytes+f.Size
		}
		if f.Queued && f.Size > 0 && sizes[f.Size] > 1 {
			hashing++
		}
		if f.Size > 0 && f.SHA256 != "" {
			k := fmt.Sprint(f.Size, "/", f.SHA256)
			groups[k] = append(groups[k], f.ID)
		}
	}
	if !slices.Equal(s.categories, cats) {
		t.Fatalf("seed %d: categories %v, want %v", seed, s.categories, cats)
	}
	if len(s.extensions) != len(exts) || rootFiles != s.rootFiles || rootBytes != s.rootBytes || hashing != s.hashing {
		t.Fatalf("seed %d: %d extensions, root %d/%d, hashing %d; want %d, %d/%d, %d", seed,
			len(s.extensions), s.rootFiles, s.rootBytes, s.hashing, len(exts), rootFiles, rootBytes, hashing)
	}
	for _, e := range s.extensions {
		if exts[e.Extension] != e {
			t.Fatalf("seed %d: extension %+v, want %+v", seed, e, exts[e.Extension])
		}
	}
	var wantGroups []string
	for _, ids := range groups {
		if len(ids) > 1 {
			slices.Sort(ids)
			wantGroups = append(wantGroups, strings.Join(ids, ","))
			wasted += c.rowsByID()[ids[0]].Size * int64(len(ids)-1)
		}
	}
	var gotGroups []string
	for _, g := range s.groups {
		ids := make([]string, len(g.copies))
		for k, i := range g.copies {
			ids[k] = tree.rows[i].ID
			if tree.rows[i].Size != g.size || tree.rows[i].SHA256 != g.sha256 || !want.reached[ids[k]] {
				t.Fatalf("seed %d: copy %s does not belong in group %+v", seed, ids[k], g)
			}
		}
		slices.Sort(ids)
		gotGroups = append(gotGroups, strings.Join(ids, ","))
	}
	slices.Sort(wantGroups)
	slices.Sort(gotGroups)
	if !slices.Equal(gotGroups, wantGroups) || s.wastedBytes != wasted {
		t.Fatalf("seed %d: groups %v (%d B), want %v (%d B)", seed, gotGroups, s.wastedBytes, wantGroups, wasted)
	}
	bigFirst := func(a, b storageRow) int {
		return cmp.Or(cmp.Compare(b.Size, a.Size), strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	}
	slices.SortFunc(files, bigFirst)
	ids := func(rows []storageRow) []string {
		out := []string{}
		for _, r := range rows[:min(len(rows), storageListMax)] {
			out = append(out, r.ID)
		}
		return out
	}
	idsOf := func(is []int32) []string {
		out := []string{}
		for _, i := range is {
			out = append(out, tree.rows[i].ID)
		}
		return out
	}
	if !slices.Equal(idsOf(s.biggest), ids(files)) {
		t.Fatalf("seed %d: biggest %v, want %v", seed, idsOf(s.biggest), ids(files))
	}
	for a, age := range storageAges {
		old := slices.DeleteFunc(slices.Clone(files), func(f storageRow) bool { return f.UpdatedAt >= oldCutoff(now, age.years) })
		var bytes int64
		for _, f := range old {
			bytes += f.Size
		}
		if s.old[a].files != int64(len(old)) || s.old[a].bytes != bytes || !slices.Equal(idsOf(s.old[a].biggest), ids(old)) {
			t.Fatalf("seed %d: old %s %+v, want %d files %d B %v", seed, age.name, s.old[a], len(old), bytes, ids(old))
		}
	}
}

func (c storageCase) rowsByID() map[string]storageRow {
	out := map[string]storageRow{}
	for _, r := range c.rows {
		out[r.ID] = r
	}
	return out
}

// A hidden subfolder hides its whole subtree, even a folder below it that
// grants read again, and a duplicate never pairs a reached file with one
// that is not.
func TestStorageReachHiddenSubtree(t *testing.T) {
	alex := access.Person{UserID: 2}
	j := recentJudge{Person: alex, Space: access.Space{Kind: access.Shared}}
	entry := func(node, level string) store.AclEntry {
		e := store.AclEntry{SpaceID: 7, PrincipalType: "user", PrincipalID: 2, Level: level}
		e.NodeID.String, e.NodeID.Valid = node, node != ""
		return e
	}
	rows := []storageRow{
		{ID: "docs", Name: "Docs", IsDir: true, InheritACL: true},
		{ID: "a", ParentID: "docs", Name: "a.pdf", Size: 10, SHA256: "h", InheritACL: true},
		{ID: "secret", ParentID: "docs", Name: "Secret", IsDir: true, Hidden: true},
		{ID: "b", ParentID: "secret", Name: "b.pdf", Size: 10, SHA256: "h", InheritACL: true},
		{ID: "open", ParentID: "secret", Name: "Open", IsDir: true},
		{ID: "c", ParentID: "open", Name: "c.pdf", Size: 10, SHA256: "h", InheritACL: true},
	}
	entries := []store.AclEntry{entry("", "read"), entry("open", "read")}
	tree := reachStorage(j, newACLIndex(entries), rows)
	var reached []string
	for _, i := range tree.order {
		reached = append(reached, tree.rows[i].ID)
	}
	if !slices.Equal(reached, []string{"docs", "a"}) || tree.bytes[0] != 10 || tree.files[0] != 1 || tree.childCount[0] != 1 {
		t.Fatalf("reached %v, docs %d B %d files, lists %d", reached, tree.bytes[0], tree.files[0], tree.childCount[0])
	}
	if s := sumStorage(tree, time.Unix(0, 0)); len(s.groups) != 0 || s.wastedBytes != 0 {
		t.Fatalf("groups %+v betray the hidden copies", s.groups)
	}
}

func TestExtensionOf(t *testing.T) {
	for name, want := range map[string]string{"a.PDF": "pdf", "a.tar.gz": "gz", ".bashrc": "", "noext": "", "e.": "", "..": ""} {
		if got := extensionOf(name); got != want {
			t.Errorf("extensionOf(%q) = %q, want %q", name, got, want)
		}
	}
}
