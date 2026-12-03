package directory

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
)

// The decisions of Directory.ApplyRights (#308), pure: which folder each
// imported path names, which entries a folder gets, and the fingerprint
// that ties an application to its preview. internal/api runs them in one
// transaction.

// SpaceFolder is a live folder of a space.
type SpaceFolder struct {
	ID       string
	ParentID string // "" at the space root
	Name     string
}

// MatchFolders finds each path of the import among the folders of a space,
// name by name from the root ("" is the root, found as ""): an exact name
// first, otherwise a case-insensitive one (after NFC) when only one sibling
// has it (Windows names are case-insensitive). It returns the node id of each path
// found and the paths not found, in the order given.
func MatchFolders(folders []SpaceFolder, paths []string) (found map[string]string, missing []string) {
	children := map[string][]SpaceFolder{}
	for _, f := range folders {
		children[f.ParentID] = append(children[f.ParentID], f)
	}
	found = map[string]string{}
	for _, p := range paths {
		if _, done := found[p]; done {
			continue
		}
		id, ok := "", true
		if p != "" {
			for name := range strings.SplitSeq(p, "/") {
				if id, ok = child(children[id], name); !ok {
					break
				}
			}
		}
		if !ok {
			missing = append(missing, p)
			continue
		}
		found[p] = id
	}
	return found, missing
}

// child is the folder named name among siblings: exactly, or else the only
// one whose name matches without case.
func child(siblings []SpaceFolder, name string) (string, bool) {
	var fold []string
	nfc := norm.NFC.String(name)
	for _, s := range siblings {
		if s.Name == name {
			return s.ID, true
		}
		if strings.EqualFold(norm.NFC.String(s.Name), nfc) {
			fold = append(fold, s.ID)
		}
	}
	if len(fold) == 1 {
		return fold[0], true
	}
	return "", false
}

// ImportedEntries is the entries a folder gets from an import: exactly the
// imported ones, never one above its imported level. A principal named
// twice keeps the lower of its two levels. It refuses (ok false) an entry
// whose kind is not user or group, whose id is not positive, or whose level
// is not drop, read, write or full: "none" is never imported (Windows' Deny
// rules are reported, not imported).
func ImportedEntries(in []addon.RightsEntry) (out []access.Entry, ok bool) {
	at := map[access.Entry]int{}
	for _, e := range in {
		var pt access.PrincipalType
		switch e.Principal.Kind {
		case "user":
			pt = access.User
		case "group":
			pt = access.Group
		default:
			return nil, false
		}
		if e.Principal.ID < 1 || e.Level <= access.None || e.Level > access.Full {
			return nil, false
		}
		k := access.Entry{Type: pt, ID: e.Principal.ID}
		if i, seen := at[k]; seen {
			out[i].Level = min(out[i].Level, e.Level)
			continue
		}
		at[k] = len(out)
		out = append(out, access.Entry{Type: pt, ID: e.Principal.ID, Level: e.Level})
	}
	slices.SortFunc(out, func(a, b access.Entry) int {
		return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.ID, b.ID))
	})
	return out, true
}

// RightsState is what the fingerprint of a space covers: its live folders
// with their inheritance and hidden flags, and every access entry of the
// space, in any order.
type RightsState struct {
	Folders []StateFolder
	Entries []StateEntry
}

// StateFolder is a folder of RightsState.
type StateFolder struct {
	ID, ParentID, Name string
	Inherit, Hidden    bool
}

// StateEntry is an access entry of RightsState ("" node: the space root).
type StateEntry struct {
	NodeID, Kind string
	ID           int64
	Level        string
}

// Fingerprint hashes a space's rights state together with an import and
// its choice to replace the root entries: any change to one of them, since a preview, gives another fingerprint.
func Fingerprint(spaceID int64, st RightsState, folders []addon.RightsFolder, replaceRoot bool) string {
	fs := slices.Clone(st.Folders)
	slices.SortFunc(fs, func(a, b StateFolder) int { return strings.Compare(a.ID, b.ID) })
	es := slices.Clone(st.Entries)
	slices.SortFunc(es, func(a, b StateEntry) int {
		return cmp.Or(strings.Compare(a.NodeID, b.NodeID), strings.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
	})
	b, _ := json.Marshal(struct { //nolint:errchkjson // plain values only
		Space   int64
		Folders []StateFolder
		Entries []StateEntry
		Import  []addon.RightsFolder
		Root    bool
	}{spaceID, fs, es, folders, replaceRoot})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Changes reports whether applying w alters the rights st holds on its
// folder: its own entries, or (below the root) its inheritance. The
// journal keeps a line only for such a folder, so the same file applied
// twice names no folder the second time. A folder st does not know
// counts as changed.
func (st RightsState) Changes(w FolderWrite) bool {
	if w.Node != "" {
		i := slices.IndexFunc(st.Folders, func(f StateFolder) bool { return f.ID == w.Node })
		if i < 0 || st.Folders[i].Inherit == w.Cut {
			return true
		}
	}
	var old []string
	for _, e := range st.Entries {
		if e.NodeID == w.Node {
			old = append(old, fmt.Sprintf("%s %d %s", e.Kind, e.ID, e.Level))
		}
	}
	fresh := make([]string, len(w.Entries))
	for i, e := range w.Entries {
		kind := "user"
		if e.Type == access.Group {
			kind = "group"
		}
		fresh[i] = fmt.Sprintf("%s %d %s", kind, e.ID, e.Level)
	}
	slices.Sort(old)
	slices.Sort(fresh)
	return !slices.Equal(old, fresh)
}

// FolderWrite is what applying an import does to one folder found.
type FolderWrite struct {
	Path    string
	Node    string // "" for the space root
	Cut     bool   // the folder no longer inherits (never at the root)
	Entries []access.Entry
	// Manual: the folder is locked (Cut, no entry) for this reason.
	Manual string
}

// RightsPlan is what an import does to a space.
type RightsPlan struct {
	Writes     []FolderWrite
	Manual     []addon.ManualFolder
	Conflicts  [][]string
	RootManual bool
	RootEmpty  bool
	// Invalid is the path of the first folder whose entries are invalid
	// (ImportedEntries), when HasInvalid.
	Invalid    string
	HasInvalid bool
}

// Blocked reports whether the plan may only be previewed.
func (p RightsPlan) Blocked() bool { return len(p.Conflicts) > 0 || p.RootManual }

// CappedUsers lists the users the caps of an import name, for the core to
// read their groups.
func CappedUsers(folders []addon.RightsFolder) []int64 {
	var out []int64
	for _, f := range folders {
		for _, c := range f.Caps {
			if c.Principal.Kind == "user" && !slices.Contains(out, c.Principal.ID) {
				out = append(out, c.Principal.ID)
			}
		}
	}
	slices.Sort(out)
	return out
}

// PlanRights decides what an import does to a space whose rights are st,
// once MatchFolders found its paths (owner's decisions, 2026-11-26):
//   - two paths found on one folder are a conflict, and block;
//   - a folder found takes the imported entries and inheritance; a manual
//     one is locked (inheritance cut, no entry);
//   - the root of the share replaces the space root only with
//     replaceRoot, and never with nothing (RootEmpty); a manual root
//     blocks, since the space root cannot be locked;
//   - each user capped by a Deny is checked against the space as it will
//     be (access.Effective with their groups, groupsOf): above the cap,
//     the folder is locked (addon.ManualDenyViaGroup), or the whole import
//     blocks at the root. Locking only lowers levels, so one pass is
//     enough.
func PlanRights(st RightsState, found map[string]string, folders []addon.RightsFolder, replaceRoot bool,
	groupsOf map[int64][]int64) RightsPlan {
	var p RightsPlan
	byNode := map[string][]string{}
	var nodes []string
	for _, f := range folders {
		node, ok := found[f.Path]
		if !ok {
			continue
		}
		if _, seen := byNode[node]; !seen {
			nodes = append(nodes, node)
		}
		byNode[node] = append(byNode[node], f.Path)
	}
	for _, n := range nodes {
		if len(byNode[n]) > 1 {
			p.Conflicts = append(p.Conflicts, byNode[n])
		}
	}

	at := map[string]int{} // node -> index in p.Writes
	for _, f := range folders {
		node, ok := found[f.Path]
		if !ok {
			continue
		}
		if f.Manual != "" {
			p.Manual = append(p.Manual, addon.ManualFolder{Path: f.Path, Reason: f.Manual})
			if node == "" {
				p.RootManual = true
				continue
			}
			at[node] = len(p.Writes)
			p.Writes = append(p.Writes, FolderWrite{Path: f.Path, Node: node, Cut: true, Manual: f.Manual})
			continue
		}
		if node == "" && !replaceRoot {
			continue
		}
		entries, ok := ImportedEntries(f.Entries)
		if !ok {
			p.Invalid, p.HasInvalid = f.Path, true
			return p
		}
		if node == "" && len(entries) == 0 {
			p.RootEmpty = true
			continue
		}
		at[node] = len(p.Writes)
		p.Writes = append(p.Writes, FolderWrite{Path: f.Path, Node: node, Cut: f.CutInheritance && node != "",
			Entries: entries})
	}

	sim := newSimulation(st, p.Writes)
	for _, f := range folders {
		node, ok := found[f.Path]
		if !ok || f.Manual != "" || len(f.Caps) == 0 {
			continue
		}
		over := false
		for _, c := range f.Caps {
			if c.Principal.Kind != "user" {
				over = true // a cap on a group cannot be checked: lock
				break
			}
			person := access.Person{UserID: c.Principal.ID, GroupIDs: groupsOf[c.Principal.ID]}
			if sim.effective(person, node) > c.Level {
				over = true
				break
			}
		}
		if !over {
			continue
		}
		p.Manual = append(p.Manual, addon.ManualFolder{Path: f.Path, Reason: addon.ManualDenyViaGroup})
		if node == "" {
			p.RootManual = true
			continue
		}
		lock := FolderWrite{Path: f.Path, Node: node, Cut: true, Manual: addon.ManualDenyViaGroup}
		if i, written := at[node]; written {
			p.Writes[i] = lock
		} else {
			at[node] = len(p.Writes)
			p.Writes = append(p.Writes, lock)
		}
	}
	return p
}

// simulation is a space's rights once writes are applied.
type simulation struct {
	parent  map[string]string
	inherit map[string]bool
	entries map[string][]access.Entry // "" is the space root
}

func newSimulation(st RightsState, writes []FolderWrite) simulation {
	s := simulation{parent: map[string]string{}, inherit: map[string]bool{}, entries: map[string][]access.Entry{}}
	for _, f := range st.Folders {
		s.parent[f.ID], s.inherit[f.ID] = f.ParentID, f.Inherit
	}
	for _, e := range st.Entries {
		level, err := access.ParseLevel(e.Level)
		if err != nil {
			continue
		}
		pt := access.User
		if e.Kind == "group" {
			pt = access.Group
		}
		s.entries[e.NodeID] = append(s.entries[e.NodeID], access.Entry{Type: pt, ID: e.ID, Level: level})
	}
	for _, w := range writes {
		s.entries[w.Node] = w.Entries
		if w.Node != "" {
			s.inherit[w.Node] = !w.Cut
		}
	}
	return s
}

// effective is the level person gets on node in a team or mounted space.
func (s simulation) effective(person access.Person, node string) access.Level {
	var chain access.Chain
	for range len(s.parent) + 1 {
		chain = append(chain, access.Node{Entries: s.entries[node], InheritACL: node == "" || s.inherit[node]})
		if node == "" {
			break
		}
		node = s.parent[node]
	}
	return access.Effective(person, access.Space{Kind: access.Shared}, chain)
}

// MaxAuditPaths bounds the folder paths written to the journal.
const MaxAuditPaths = 200

// AuditPaths is the list of changed folders the journal keeps: the first
// MaxAuditPaths, then "… and N others".
func AuditPaths(paths []string) []string {
	if len(paths) <= MaxAuditPaths {
		return slices.Clone(paths)
	}
	out := slices.Clone(paths[:MaxAuditPaths])
	return append(out, fmt.Sprintf("… and %d others", len(paths)-MaxAuditPaths))
}
