package api

// The Storage page (#135): who sees what, and the numbers, as pure functions
// over the rows of one space. The handlers (storage_report.go) read the rows
// and the access entries, and hand them here; nothing in this file touches
// the database.
//
// The rule is the one of Recents (recentVisible): a file counts only if the
// caller could reach it by browsing, then open it. Browsing goes down from
// the space root through folders the caller may list whose names are shown,
// so whatever sits below a dead end (a folder without read, a drop box, a
// dot folder of a mounted space that hides them) is out of every number at
// any depth, even when something below it grants more.

import (
	"cmp"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/access"
)

// storageRow is one live node of a space as the Storage page reads it.
type storageRow struct {
	ID string
	// ParentID is "" at the space root.
	ParentID             string
	Name, Mime           string
	IsDir                bool
	Size                 int64
	CreatedAt, UpdatedAt int64
	InheritACL, Hidden   bool // inherit_acl, hidden_without_access
	// SHA256 is "" while the content hash is unknown.
	SHA256     string
	ThumbState string
	// Queued: the file waits in hash_jobs for its hash.
	Queued bool
}

// storageTree is what one caller reaches of the rows of one space.
type storageTree struct {
	rows []storageRow
	// parent is the index of each row's folder; -1 at the space root, and
	// for a row whose folder was not read (it is never reached).
	parent []int32
	// reached: a folder that browsing lists and goes into (not a dead end),
	// or a file that counts.
	reached []bool
	// bytes and files: what a reached folder holds at any depth, reached
	// files only; a reached file's own size and 1.
	bytes, files []int64
	// childCount is, for a reached folder, the items a listing of it shows
	// (visibleChildren's rule), dead ends included.
	childCount []int64
	// order lists the reached rows, each after its folder.
	order []int32
}

// reachStorage judges every row for the judge's caller. rows may come in
// any order and hold duplicates (the first one counts); a row whose folder is
// missing, is a file, or forms a cycle is never reached.
func reachStorage(j recentJudge, acl aclIndex, rows []storageRow) *storageTree {
	n := len(rows)
	t := &storageTree{rows: rows, parent: make([]int32, n), reached: make([]bool, n),
		bytes: make([]int64, n), files: make([]int64, n), childCount: make([]int64, n)}
	at := make(map[string]int32, n)
	for i, r := range rows {
		if _, dup := at[r.ID]; !dup {
			at[r.ID] = int32(i)
		}
	}
	// The children of each folder, in one array: kids[first[p]:first[p+1]].
	first := make([]int32, n+1)
	var top []int32
	for i, r := range rows {
		t.parent[i] = -1
		if at[r.ID] != int32(i) {
			continue
		}
		if r.ParentID == "" {
			top = append(top, int32(i))
		} else if p, ok := at[r.ParentID]; ok && rows[p].IsDir {
			t.parent[i] = p
			first[p+1]++
		}
	}
	for p := range n {
		first[p+1] += first[p]
	}
	kids, fill := make([]int32, first[n]), slices.Clone(first[:n])
	for i, p := range t.parent {
		if p >= 0 {
			kids[fill[p]] = int32(i)
			fill[p]++
		}
	}

	root := acl.chain(nil)
	if !recentFolderOK(j, nil, root) {
		return t
	}
	chains := make(map[int32]access.Chain)
	var buf access.Chain
	// visit judges the children of folder f (-1: the root), whose chain is fc.
	visit := func(f int32, fc access.Chain, children []int32) {
		for _, c := range children {
			r := rows[c]
			own := access.Node{Entries: acl.byNode[r.ID], InheritACL: r.InheritACL, HiddenWithoutAccess: r.Hidden}
			buf = append(append(buf[:0], own), fc...)
			shown := nameShown(j, r.Name)
			if f >= 0 && shown && access.CanSee(j.Person, j.Space, buf) {
				t.childCount[f]++
			}
			if !shown {
				continue
			}
			level := access.Effective(j.Person, j.Space, buf)
			switch {
			case r.IsDir && access.Allows(level, access.List):
				chains[c] = slices.Clone(buf)
			case !r.IsDir && access.Allows(level, access.View):
			default:
				continue
			}
			t.reached[c] = true
			t.order = append(t.order, c)
		}
	}
	visit(-1, root, top)
	for k := 0; k < len(t.order); k++ {
		if f := t.order[k]; rows[f].IsDir {
			visit(f, chains[f], kids[first[f]:first[f+1]])
			delete(chains, f) // its children have theirs now
		}
	}
	for k := len(t.order) - 1; k >= 0; k-- {
		i := t.order[k]
		if !rows[i].IsDir {
			t.bytes[i], t.files[i] = rows[i].Size, 1
		}
		if p := t.parent[i]; p >= 0 {
			t.bytes[p] += t.bytes[i]
			t.files[p] += t.files[i]
		}
	}
	return t
}

// pathOf is the folders row i is in, from the space root down (not i).
func (t *storageTree) pathOf(i int32) []int32 {
	var up []int32
	for p := t.parent[i]; p >= 0; p = t.parent[p] {
		up = append(up, p)
	}
	slices.Reverse(up)
	return up
}

// ---- The numbers (pure) ----

// storageListMax is the length of the lists of a report: the biggest files,
// the biggest old files, and a page of duplicate groups.
const storageListMax = 50

// storageAges are the ages of the old lists, as GET /storage/report takes
// them, and how many years each is.
var storageAges = []storageAge{{"1y", 1}, {"2y", 2}, {"5y", 5}}

type storageAge struct {
	name  string
	years float64
}

// oldCutoff is the time before which a file not modified is old: years of
// 365.25 days before now, as the web mock counts them.
func oldCutoff(now time.Time, years float64) int64 {
	return now.Add(-time.Duration(years * 365.25 * 24 * float64(time.Hour))).Unix()
}

// extensionOf is a name's extension as the report groups it: lower case,
// without the dot; "" without one, or for a name that only starts with a
// dot (".bashrc").
func extensionOf(name string) string {
	ext := path.Ext(name)
	if ext == "" || len(ext) == len(name) {
		return ""
	}
	return strings.ToLower(ext[1:])
}

// storageOld is the old files for one age.
type storageOld struct {
	files, bytes int64
	biggest      []int32
}

// storageExtension is ExtensionUsage.
type storageExtension struct {
	Extension string `json:"extension"`
	Files     int64  `json:"files"`
	Bytes     int64  `json:"bytes"`
}

// storageGroup is a duplicate group: the indices of its copies, oldest
// first.
type storageGroup struct {
	sha256 string
	size   int64
	copies []int32
}

func (g storageGroup) wasted() int64 { return g.size * int64(len(g.copies)-1) }

// storageSums is what a report and the duplicates of one space say, as row
// indices into the tree.
type storageSums struct {
	// categories are the live lines, in categoryOrder (the trash line is
	// the handler's: it is not in the tree).
	categories []categoryUsageJSON
	extensions []storageExtension
	biggest    []int32
	// folders are the reached folders at the space root, biggest first.
	folders              []int32
	rootFiles, rootBytes int64
	old                  []storageOld // by storageAges
	groups               []storageGroup
	wastedBytes, hashing int64
}

// biggerFirst orders files or folders by their totals, biggest first, then
// by name and id, so that the order never depends on how the rows came.
func (t *storageTree) biggerFirst(a, b int32) int {
	return cmp.Or(cmp.Compare(t.bytes[b], t.bytes[a]), strings.Compare(t.rows[a].Name, t.rows[b].Name),
		strings.Compare(t.rows[a].ID, t.rows[b].ID))
}

// keepTop adds i to top, kept sorted by less and at most storageListMax
// long.
func keepTop(top []int32, i int32, less func(a, b int32) int) []int32 {
	if len(top) == storageListMax && less(i, top[len(top)-1]) >= 0 {
		return top
	}
	at, _ := slices.BinarySearchFunc(top, i, less)
	top = slices.Insert(top, at, i)
	if len(top) > storageListMax {
		top = top[:storageListMax]
	}
	return top
}

// sumStorage computes the numbers of the reached rows. Empty files are in
// every number but the duplicates: they waste no room, and the mounted
// spaces never hash them, so grouping them would depend on the space.
//
// hashing counts a queued file only when another reached file has its size:
// a file is queued as soon as any live file of the space has its size
// (migration 00024, QueueHashCandidates), so a queued file without a reached
// twin would tell the caller that a file of that size sits where they cannot
// go. With a reached twin, the file is queued whatever is out of reach.
func sumStorage(t *storageTree, now time.Time) storageSums {
	s := storageSums{categories: usageByCategory(nil), old: make([]storageOld, len(storageAges))}
	catAt := make(map[fileCategory]int, len(categoryOrder))
	for i, c := range categoryOrder {
		catAt[c] = i
	}
	cutoffs := make([]int64, len(storageAges))
	for a, age := range storageAges {
		cutoffs[a] = oldCutoff(now, age.years)
	}
	exts := map[string]*storageExtension{}
	type content struct {
		size   int64
		sha256 string
	}
	groups := map[content][]int32{}
	sizes := map[int64]int{} // reached files of at least one byte, by size
	var queued []int64       // the sizes of the reached files that are queued
	for _, i := range t.order {
		r := t.rows[i]
		if r.IsDir {
			if t.parent[i] < 0 {
				s.folders = append(s.folders, i)
			}
			continue
		}
		c := &s.categories[catAt[categoryOf(r.Mime)]]
		c.Bytes += r.Size
		c.Files++
		ext := extensionOf(r.Name)
		e := exts[ext]
		if e == nil {
			e = &storageExtension{Extension: ext}
			exts[ext] = e
		}
		e.Files++
		e.Bytes += r.Size
		s.biggest = keepTop(s.biggest, i, t.biggerFirst)
		if t.parent[i] < 0 {
			s.rootFiles++
			s.rootBytes += r.Size
		}
		for a := range storageAges {
			if r.UpdatedAt < cutoffs[a] {
				o := &s.old[a]
				o.files++
				o.bytes += r.Size
				o.biggest = keepTop(o.biggest, i, t.biggerFirst)
			}
		}
		if r.Size > 0 {
			sizes[r.Size]++
			if r.Queued {
				queued = append(queued, r.Size)
			}
		}
		if r.Size > 0 && r.SHA256 != "" {
			k := content{r.Size, r.SHA256}
			groups[k] = append(groups[k], i)
		}
	}
	for _, size := range queued {
		if sizes[size] > 1 {
			s.hashing++
		}
	}
	for _, e := range exts {
		s.extensions = append(s.extensions, *e)
	}
	slices.SortFunc(s.extensions, func(a, b storageExtension) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), strings.Compare(a.Extension, b.Extension))
	})
	slices.SortFunc(s.folders, t.biggerFirst)
	for _, copies := range groups {
		if len(copies) < 2 {
			continue
		}
		slices.SortFunc(copies, func(a, b int32) int {
			return cmp.Or(cmp.Compare(t.rows[a].UpdatedAt, t.rows[b].UpdatedAt), strings.Compare(t.rows[a].ID, t.rows[b].ID))
		})
		g := storageGroup{sha256: t.rows[copies[0]].SHA256, size: t.rows[copies[0]].Size, copies: copies}
		s.groups = append(s.groups, g)
		s.wastedBytes += g.wasted()
	}
	slices.SortFunc(s.groups, func(a, b storageGroup) int {
		return cmp.Or(cmp.Compare(b.wasted(), a.wasted()), strings.Compare(a.sha256, b.sha256),
			cmp.Compare(a.size, b.size))
	})
	return s
}
