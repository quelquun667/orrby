package api

// Reachability and file categories, shared by the pages that list files
// across spaces (home Recents today; search, favourites and the like next).
// The rule: a file is shown only if the caller could reach it by browsing.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

// ---- Categories (pure) ----

// fileCategory is a layer of the "Space" block.
type fileCategory string

// The categories, in the order the block stacks them (the trash on top).
const (
	catImage    fileCategory = "image"
	catVideo    fileCategory = "video"
	catAudio    fileCategory = "audio"
	catDocument fileCategory = "document"
	catArchive  fileCategory = "archive"
	catOther    fileCategory = "other"
	catTrash    fileCategory = "trash"
)

var categoryOrder = []fileCategory{catImage, catVideo, catAudio, catDocument, catArchive, catOther, catTrash}

// documentTypes and archiveTypes are the media types outside text/* that
// are a document or an archive (the types internal/preview detects, and the
// common ones a mounted space guesses from the extension).
var (
	documentTypes = map[string]bool{
		"application/pdf": true, "application/rtf": true, "application/epub+zip": true,
		"application/msword": true, "application/vnd.ms-excel": true, "application/vnd.ms-powerpoint": true,
		"application/json": true, "application/xml": true, "application/x-yaml": true, "application/toml": true,
		"application/sql": true, "application/javascript": true, "application/x-sh": true,
	}
	archiveTypes = map[string]bool{
		"application/zip": true, "application/gzip": true, "application/x-gzip": true, "application/x-tar": true,
		"application/x-7z-compressed": true, "application/vnd.rar": true, "application/x-rar-compressed": true,
		"application/x-bzip2": true, "application/x-xz": true, "application/zstd": true,
		"application/x-zstd": true, "application/vnd.debian.binary-package": true,
		"application/x-iso9660-image": true, "application/x-apple-diskimage": true,
	}
)

// categoryOf is the category of a live file of media type mime (as stored
// in nodes.mime: read from the content, parameters possible). An empty or
// unknown type is "other".
func categoryOf(mime string) fileCategory {
	t, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(mime)), ";")
	t = strings.TrimSpace(t)
	switch {
	case t == "":
		return catOther
	case strings.HasPrefix(t, "image/"):
		return catImage
	case strings.HasPrefix(t, "video/"):
		return catVideo
	case strings.HasPrefix(t, "audio/"):
		return catAudio
	case strings.HasPrefix(t, "text/"), documentTypes[t],
		strings.HasPrefix(t, "application/vnd.openxmlformats-officedocument."),
		strings.HasPrefix(t, "application/vnd.oasis.opendocument."):
		return catDocument
	case archiveTypes[t]:
		return catArchive
	}
	return catOther
}

// usageRow is one line of SpaceUsageByType.
type usageRow struct {
	Mime    string
	Trashed bool
	Bytes   int64
	Files   int64
}

type categoryUsageJSON struct {
	Category fileCategory `json:"category"`
	Bytes    int64        `json:"bytes"`
	Files    int64        `json:"files"`
}

// usageByCategory adds the rows up by category, every category present and
// in categoryOrder; trashed files go to the trash whatever their type.
func usageByCategory(rows []usageRow) []categoryUsageJSON {
	out := make([]categoryUsageJSON, len(categoryOrder))
	at := make(map[fileCategory]int, len(categoryOrder))
	for i, c := range categoryOrder {
		out[i].Category = c
		at[c] = i
	}
	for _, r := range rows {
		c := catTrash
		if !r.Trashed {
			c = categoryOf(r.Mime)
		}
		out[at[c]].Bytes += r.Bytes
		out[at[c]].Files += r.Files
	}
	return out
}

// ---- Who sees what in Recents (pure) ----

// recentJudge is what holds for every file of one space.
type recentJudge struct {
	Person access.Person
	Space  access.Space
	// Mounted: an existing folder on the server; Available: open now (not
	// offline); ShowHidden: its names starting with a dot are shown.
	Mounted, Available, ShowHidden bool
}

// recentCandidate is one file of the space.
type recentCandidate struct {
	Name           string
	IsDir, Trashed bool
	// Folders are the names of the folders it is in, from the space root down.
	Folders []string
	// ParentChain is the access chain of the folder it is in; FileChain its
	// own (ParentChain with the file's node first).
	ParentChain access.Chain
	FileChain   access.Chain
}

// recentVisible reports whether a file may appear in the caller's Recents:
// only a file they could reach by browsing, then open. Browsing lists
// every folder from the space root down to the one the file is in, so each
// of them needs a level that lists it (read at least: a drop box shows
// nothing, a folder without access is a dead end even when something below
// it grants more); the file itself needs read at least. A listable folder
// or readable file is never hidden from the caller (hidden_without_access
// only hides from someone with no access), so that rule needs no check of
// its own. On top of that: no folder, no trash, no file of a mounted space
// that is offline (it cannot be opened), and no hidden name (starting with
// a dot) where the mounted space does not show them.
func recentVisible(j recentJudge, c recentCandidate) bool {
	if c.IsDir || c.Trashed || len(c.ParentChain) == 0 || len(c.FileChain) != len(c.ParentChain)+1 {
		return false
	}
	return recentFolderOK(j, c.Folders, c.ParentChain) && recentFileOK(j, c.Name, c.FileChain)
}

// recentFolderOK is the part of recentVisible that holds for every file of
// one folder: folders are its path from the space root down, chain its
// access chain.
func recentFolderOK(j recentJudge, folders []string, chain access.Chain) bool {
	if j.Mounted && !j.Available {
		return false
	}
	for _, name := range folders {
		if !nameShown(j, name) {
			return false
		}
	}
	for i := range chain {
		if !access.Allows(access.Effective(j.Person, j.Space, chain[i:]), access.List) {
			return false
		}
	}
	return true
}

// recentFileOK is the rest of recentVisible: the file's own name and level
// (fileChain is its chain, its own node first).
func recentFileOK(j recentJudge, name string, fileChain access.Chain) bool {
	return nameShown(j, name) && access.Allows(access.Effective(j.Person, j.Space, fileChain), access.View)
}

// nameShown reports whether a name is shown in the judge's space: a dot
// name is hidden in a mounted space that does not show them.
func nameShown(j recentJudge, name string) bool {
	return !j.Mounted || j.ShowHidden || !strings.HasPrefix(name, ".")
}

// ---- Reachability of many files, in batches ----

// reachJudge returns what holds for every file of sp for person p: the
// judge to hand to a spaceReach. ok is false when nothing of the space is
// reachable for p, and the space need not be read at all: somebody else's
// personal space (an admin's included), a space whose root p may not list
// (browsing starts with a listing of it), or a mounted space that is
// offline.
func (s *Server) reachJudge(ctx context.Context, p access.Person, sp store.Space) (j recentJudge, ok bool, err error) {
	kind := spaceKind(sp)
	if kind == access.Personal && sp.OwnerID.Int64 != p.UserID {
		return j, false, nil // nobody else's personal space is theirs to see
	}
	level, err := rootLevel(ctx, s.q, p, sp)
	if err != nil {
		return j, false, err
	}
	if !access.Allows(level, access.List) {
		return j, false, nil
	}
	j = recentJudge{Person: p, Space: access.Space{Kind: kind, OwnerID: sp.OwnerID.Int64}, Mounted: kind == access.Mounted}
	if j.Mounted {
		_, err := s.openMount(sp.ID)
		if j.Available = err == nil; !j.Available {
			return j, false, nil
		}
		// No mounts row yet: hidden names are not shown, the default.
		m, err := s.q.GetMount(ctx, sp.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return j, false, fmt.Errorf("get the mounts row of %d: %w", sp.ID, err)
		}
		j.ShowHidden = err == nil && m.ShowHidden
	}
	return j, true, nil
}

// reachedNode is a file that is reachable, with the folders it is in.
type reachedNode struct {
	Node store.Node
	// Path is the folders from the space root down to the one the file is
	// in; empty for a file at the root.
	Path []store.Node
}

// spaceReach judges the files of one space for one caller, in batches: the
// access entries are read once, and each folder is judged once however many
// files it holds. Not safe for concurrent use.
type spaceReach struct {
	q     *store.Queries
	space store.Space
	judge recentJudge
	acl   aclIndex
	// folders are the folders judged so far, by id ("" is the space root).
	folders map[string]reachFolder
}

// reachFolder is a folder judged once (recentFolderOK) for all its files.
type reachFolder struct {
	path  []store.Node
	chain access.Chain
	// ok: the folder is listed by browsing, its path included, and neither
	// it nor a folder above it is in the trash.
	ok bool
}

// newSpaceReach reads the access entries of sp. judge is reachJudge's.
func newSpaceReach(ctx context.Context, q *store.Queries, sp store.Space, judge recentJudge) (*spaceReach, error) {
	entries, err := q.ListSpaceACL(ctx, sp.ID)
	if err != nil {
		return nil, fmt.Errorf("list access entries of space %d: %w", sp.ID, err)
	}
	r := &spaceReach{q: q, space: sp, judge: judge, acl: newACLIndex(entries)}
	r.folders = map[string]reachFolder{"": r.judged(nil)}
	return r, nil
}

// judged is the verdict on the folder at the end of path (recentFolderOK;
// the trash is checked by the caller, which has the nodes' flags).
func (r *spaceReach) judged(path []store.Node) reachFolder {
	names := make([]string, len(path))
	for i, fn := range path {
		names[i] = fn.Name
	}
	chain := r.acl.chain(path)
	return reachFolder{path: path, chain: chain, ok: recentFolderOK(r.judge, names, chain)}
}

// Reach returns those of nodes (files of the space) the caller reaches, in
// the order given. A folder, a trashed file, a file in a trashed folder, or
// one whose folder is gone is not reachable. The folders of the whole batch
// are read together, one query per level of the tree, not one per file.
func (r *spaceReach) Reach(ctx context.Context, nodes []store.Node) ([]reachedNode, error) {
	parents := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if n.ParentID.Valid {
			parents = append(parents, n.ParentID.String)
		}
	}
	if err := r.loadFolders(ctx, parents); err != nil {
		return nil, err
	}
	var out []reachedNode
	for _, n := range nodes {
		if n.IsDir || n.DeletedAt.Valid {
			continue
		}
		f := r.folders[n.ParentID.String]
		if f.ok && recentFileOK(r.judge, n.Name, append(access.Chain{r.acl.node(n)}, f.chain...)) {
			out = append(out, reachedNode{Node: n, Path: f.path})
		}
	}
	return out, nil
}

// loadFolders judges the folders of ids not judged yet, reading them and
// their ancestors one batch per level of the tree. A folder that is gone
// shows nothing.
func (r *spaceReach) loadFolders(ctx context.Context, ids []string) error {
	read := map[string]store.Node{}
	var need []string
	wanted := func(id string) {
		if _, ok := r.folders[id]; ok {
			return
		}
		if _, ok := read[id]; ok {
			return
		}
		read[id] = store.Node{} // asked for, until read
		need = append(need, id)
	}
	for _, id := range ids {
		wanted(id)
	}
	for len(need) > 0 {
		nodes, err := r.q.ListNodesByID(ctx, need)
		if err != nil {
			return fmt.Errorf("folders of space %d: %w", r.space.ID, err)
		}
		need = nil
		for _, n := range nodes {
			read[n.ID] = n
		}
		for _, n := range nodes {
			if n.ParentID.Valid {
				wanted(n.ParentID.String)
			}
		}
	}
	var judge func(id string) reachFolder
	judge = func(id string) reachFolder {
		if f, ok := r.folders[id]; ok {
			return f
		}
		r.folders[id] = reachFolder{} // a cycle in the tree shows nothing
		var f reachFolder
		if n := read[id]; n.ID != "" {
			parent := judge(n.ParentID.String)
			if parent.path != nil || !n.ParentID.Valid {
				f = r.judged(append(slices.Clone(parent.path), n))
				f.ok = f.ok && parent.ok && !n.DeletedAt.Valid
			}
		}
		r.folders[id] = f
		return f
	}
	for _, id := range ids {
		judge(id)
	}
	return nil
}

// reachedItem is a file or folder that is reachable (favorites).
type reachedItem struct {
	reachedNode
	// Chain is a folder's own access chain (itself first); nil for a file.
	Chain access.Chain
}

// ReachItems is Reach for files and folders alike, in the order given. A
// folder is reachable when browsing lists it: it, its path and the space
// root may be listed, its name is shown, and neither it nor a folder above
// it is in the trash. A file follows Reach.
func (r *spaceReach) ReachItems(ctx context.Context, nodes []store.Node) ([]reachedItem, error) {
	var files, ids []string
	for _, n := range nodes {
		if n.IsDir {
			ids = append(ids, n.ID)
		} else if n.ParentID.Valid {
			files = append(files, n.ParentID.String)
		}
	}
	if err := r.loadFolders(ctx, append(ids, files...)); err != nil {
		return nil, err
	}
	var out []reachedItem
	for _, n := range nodes {
		if !n.IsDir {
			got, err := r.Reach(ctx, []store.Node{n})
			if err != nil {
				return nil, err
			}
			for _, g := range got {
				out = append(out, reachedItem{reachedNode: g})
			}
			continue
		}
		f := r.folders[n.ID]
		if !f.ok || len(f.path) == 0 {
			continue
		}
		out = append(out, reachedItem{reachedNode: reachedNode{Node: n, Path: f.path[:len(f.path)-1]}, Chain: f.chain})
	}
	return out, nil
}
