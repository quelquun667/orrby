package api

// What the files routes (files.go) and the upload routes (upload.go) share:
// who may do what in a folder, how a node is created, its JSON form.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/files"
	"github.com/quelquun667/orrby/internal/inflight"
)

// errNodeNotFound answers a space or node the caller may not see exactly
// like one that does not exist.
var errNodeNotFound = &apiError{status: http.StatusNotFound, code: "not_found", message: "No such file or folder."}

// spaceKind maps a space row to its kind for the access rules.
func spaceKind(sp store.Space) access.SpaceKind {
	switch {
	case sp.Type == "mounted":
		return access.Mounted
	case sp.OwnerID.Valid:
		return access.Personal
	default:
		return access.Shared
	}
}

// personOf is the user as the access rules see them: id, groups, admin.
func personOf(ctx context.Context, q *store.Queries, u store.User) (access.Person, error) {
	groups, err := q.ListUserGroupIDs(ctx, u.ID)
	if err != nil {
		return access.Person{}, fmt.Errorf("list groups of user %d: %w", u.ID, err)
	}
	// The role read with the session, unless it was withdrawn since
	// (#352): asked in the write transaction, a withdrawal cannot slip in.
	return access.Person{UserID: u.ID, GroupIDs: groups, IsAdmin: u.IsAdmin && !inflight.AdminWithdrawn(ctx)}, nil
}

// folderAccess is what a caller may do in one folder of a space.
type folderAccess struct {
	Space store.Space
	// Folder is the folder; nil for the space root.
	Folder *store.Node
	// Path holds the folders from the space root down to Folder included;
	// empty at the root.
	Path []store.Node
	// Level is the caller's level in the folder, Read at most in a read-only
	// space.
	Level access.Level
	// Chain is the folder's access chain, for nodes inside it: prepend a
	// child's own access.Node to get the child's chain.
	Chain access.Chain
	// ACL indexes every access entry of the space, for the chains of the
	// nodes under the folder (childChain): built once per request, never
	// once per node (#339).
	ACL aclIndex
	// Person is the caller as the access rules see them.
	Person access.Person
}

// accessFolder resolves a folder of a space for the user; folderID "" is the
// space root. It returns errNodeNotFound when the space or folder does not
// exist, is not the user's to see (level None, or hidden from them), is a
// file, is trashed, or belongs to another space. Callers check Level with
// access.Allows for what they do.
func accessFolder(ctx context.Context, q *store.Queries, u store.User, spaceID int64, folderID string) (folderAccess, error) {
	sp, err := q.GetSpace(ctx, spaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return folderAccess{}, errNodeNotFound
	}
	if err != nil {
		return folderAccess{}, fmt.Errorf("get space %d: %w", spaceID, err)
	}
	fa := folderAccess{Space: sp}
	if folderID != "" {
		path, err := q.NodeAncestors(ctx, folderID)
		if err != nil {
			return folderAccess{}, fmt.Errorf("ancestors of %s: %w", folderID, err)
		}
		if len(path) == 0 {
			return folderAccess{}, errNodeNotFound
		}
		folder := path[len(path)-1]
		// A live node has live ancestors (trashing stamps a whole subtree), so
		// checking the folder is enough.
		if folder.SpaceID != spaceID || !folder.IsDir || folder.DeletedAt.Valid {
			return folderAccess{}, errNodeNotFound
		}
		fa.Folder, fa.Path = &folder, path
	}

	entries, err := q.ListSpaceACL(ctx, spaceID)
	if err != nil {
		return folderAccess{}, fmt.Errorf("list access entries of space %d: %w", spaceID, err)
	}
	fa.ACL = newACLIndex(entries)
	fa.Chain = fa.ACL.chain(fa.Path)
	if fa.Person, err = personOf(ctx, q, u); err != nil {
		return folderAccess{}, err
	}
	as := access.Space{Kind: spaceKind(sp), OwnerID: sp.OwnerID.Int64}
	fa.Level = access.Effective(fa.Person, as, fa.Chain)
	if sp.ReadOnly && fa.Level > access.Read {
		fa.Level = access.Read
	}
	if fa.Level == access.None || !visibleAlong(fa.Person, as, fa.Chain) {
		return folderAccess{}, errNodeNotFound
	}
	return fa, nil
}

// buildChain is the access chain of the last folder of path (the deepest
// first), ending with the space root's entries. path runs from the root
// down. It indexes entries for this one chain: a caller that builds more
// chains of the space keeps an aclIndex instead.
func buildChain(path []store.Node, entries []store.AclEntry) access.Chain {
	return newACLIndex(entries).chain(path)
}

// aclIndex holds the access entries of one space by node, for callers that
// build many chains of the space: reading the entries once, not once per
// chain.
type aclIndex struct {
	byNode map[string][]access.Entry
	root   []access.Entry
}

// aclIndexBuilds counts the calls of newACLIndex, for the tests that keep
// it out of the loops over nodes (#339).
var aclIndexBuilds atomic.Int64

func newACLIndex(entries []store.AclEntry) aclIndex {
	aclIndexBuilds.Add(1)
	ix := aclIndex{byNode: map[string][]access.Entry{}}
	for _, e := range entries {
		level, err := access.ParseLevel(e.Level)
		if err != nil {
			continue // the CHECK constraint keeps this from happening
		}
		pt := access.User
		if e.PrincipalType == "group" {
			pt = access.Group
		}
		entry := access.Entry{Type: pt, ID: e.PrincipalID, Level: level}
		if e.NodeID.Valid {
			ix.byNode[e.NodeID.String] = append(ix.byNode[e.NodeID.String], entry)
		} else {
			ix.root = append(ix.root, entry)
		}
	}
	return ix
}

// node is one node's step of a chain: its own entries and flags.
func (ix aclIndex) node(n store.Node) access.Node {
	return access.Node{Entries: ix.byNode[n.ID], InheritACL: n.InheritAcl, HiddenWithoutAccess: n.HiddenWithoutAccess}
}

// chain is buildChain's chain.
func (ix aclIndex) chain(path []store.Node) access.Chain {
	chain := make(access.Chain, 0, len(path)+1)
	for i := len(path) - 1; i >= 0; i-- {
		chain = append(chain, ix.node(path[i]))
	}
	return append(chain, access.Node{Entries: ix.root, InheritACL: true})
}

// visibleAlong reports whether every folder of the chain is visible to the
// person: a hidden folder hides what is inside it too.
func visibleAlong(p access.Person, s access.Space, chain access.Chain) bool {
	for i := range chain {
		if !access.CanSee(p, s, chain[i:]) {
			return false
		}
	}
	return true
}

// newNode describes a node to create.
type newNode struct {
	SpaceID  int64
	ParentID string // "" for the space root
	Name     string // already checked with files.ValidateName
	IsDir    bool
	// Rename takes the first free "name (2)" when the name is used;
	// otherwise a used name is a 422 `name: taken`.
	Rename    bool
	Size      int64
	Mime      string
	ObjectKey string // files only
	SHA256    string // "" when unknown
	UserID    int64
	Now       time.Time
}

// createNode creates a node in a live folder and records its creation in
// the history. Run it in a transaction, after accessFolder has checked the
// folder and the caller's level in that same transaction.
func createNode(ctx context.Context, q *store.Queries, n newNode) (store.Node, error) {
	parent := sql.NullString{String: n.ParentID, Valid: n.ParentID != ""}
	names, err := q.ListChildNames(ctx, store.ListChildNamesParams{SpaceID: n.SpaceID, ParentID: parent})
	if err != nil {
		return store.Node{}, fmt.Errorf("list names in %q: %w", n.ParentID, err)
	}
	used := make(map[string]bool, len(names))
	for _, name := range names {
		used[name] = true
	}
	name := n.Name
	if used[name] {
		if !n.Rename {
			return store.Node{}, &apiError{
				status: http.StatusUnprocessableEntity, code: "validation",
				message: "A file or folder with this name already exists here.",
				fields:  map[string]string{"name": auth.FieldTaken},
			}
		}
		name = files.UniqueName(name, n.IsDir, func(s string) bool { return used[s] })
	}
	now := n.Now.Unix()
	node, err := q.CreateNode(ctx, store.CreateNodeParams{
		ID:         uuid.NewString(),
		SpaceID:    n.SpaceID,
		ParentID:   parent,
		Name:       name,
		IsDir:      n.IsDir,
		Size:       n.Size,
		Mime:       n.Mime,
		ObjectKey:  sql.NullString{String: n.ObjectKey, Valid: n.ObjectKey != ""},
		Sha256:     sql.NullString{String: n.SHA256, Valid: n.SHA256 != ""},
		CreatedAt:  now,
		UpdatedAt:  now,
		ThumbState: initialThumbState(n.IsDir, n.Mime),
	})
	if err != nil {
		return store.Node{}, fmt.Errorf("create node %q: %w", name, err)
	}
	err = recordEvent(ctx, q, nodeEvent{Node: node, Type: "create", UserID: n.UserID, At: n.Now})
	return node, err
}

// nodeEvent is one line of a node's history (the time machine, v0.3).
type nodeEvent struct {
	Node store.Node // the node after the change
	// Type is create, update, rename, move, delete or restore.
	Type        string
	OldParentID sql.NullString // rename and move: before the change
	OldName     sql.NullString
	UserID      int64
	At          time.Time
}

func recordEvent(ctx context.Context, q *store.Queries, e nodeEvent) error {
	err := q.InsertNodeEvent(ctx, store.InsertNodeEventParams{
		NodeID:      e.Node.ID,
		SpaceID:     e.Node.SpaceID,
		Type:        e.Type,
		OldParentID: e.OldParentID,
		OldName:     e.OldName,
		ObjectKey:   e.Node.ObjectKey,
		Size:        sql.NullInt64{Int64: e.Node.Size, Valid: !e.Node.IsDir},
		At:          e.At.Unix(),
		UserID:      sql.NullInt64{Int64: e.UserID, Valid: e.UserID != 0},
	})
	if err != nil {
		return fmt.Errorf("record %s of %s: %w", e.Type, e.Node.ID, err)
	}
	return nil
}

// nodeJSON is a node as the API sends it (FileNode in web/src/lib/api/types.ts).
type nodeJSON struct {
	ID       string  `json:"id"`
	SpaceID  int64   `json:"spaceId"`
	ParentID *string `json:"parentId"`
	Name     string  `json:"name"`
	IsDir    bool    `json:"isDir"`
	Size     int64   `json:"size"`
	Mime     string  `json:"mime"`
	// CreatedAt and ModifiedAt are left out of a passage (passageJSON).
	CreatedAt  string `json:"createdAt,omitempty"`
	ModifiedAt string `json:"modifiedAt,omitempty"`
	ChildCount *int64 `json:"childCount,omitempty"`
	// Thumbnail is none, pending, ready or failed (previews.go).
	Thumbnail string `json:"thumbnail"`
	// Favorite: the caller starred the node (#131). LinkedByMe: an object
	// the caller owns and sees is linked to it (#123). False until those
	// issues fill them; always sent.
	Favorite   bool `json:"favorite"`
	LinkedByMe bool `json:"linkedByMe"`
	// Shared: a link the caller made points to it and works (markShared).
	Shared bool `json:"shared"`
	// Passage: a closed folder on the way down from a closed root to a folder
	// open to the caller (#321); see passageJSON.
	Passage bool `json:"passage,omitempty"`
}

// toNodeJSON converts a node; childCount is used for folders only.
func toNodeJSON(n store.Node, childCount int64) nodeJSON {
	j := nodeJSON{
		ID:         n.ID,
		SpaceID:    n.SpaceID,
		Name:       n.Name,
		IsDir:      n.IsDir,
		Size:       n.Size,
		Mime:       n.Mime,
		CreatedAt:  isoTime(n.CreatedAt),
		ModifiedAt: isoTime(n.UpdatedAt),
		Thumbnail:  nodeThumbState(n),
	}
	if n.ParentID.Valid {
		parent := n.ParentID.String
		j.ParentID = &parent
	}
	if n.IsDir {
		j.ChildCount = &childCount
	}
	return j
}
