package api

// GET /search (#121): files and folders found by name across the caller's
// spaces, for the Ctrl+K palette. Only what the caller could reach by
// browsing and then open (the rule of reach.go): never a trashed item, an
// item of an offline mounted space, a dot name a mount hides, or anything
// of somebody else's personal space, the admin's view included.
//
// Names are matched folded (case and accents ignored, searchfold.go). A
// query of 3 characters or more is answered by the name index
// (nodes_name_fts, trigram); one of 2 characters, which a trigram index
// cannot answer, by a scan of that index's content folded in Go.
//
// Order: exact names (tier 0), then names that start with the query
// (tier 1), then the others (tier 2); inside a tier, the order the names
// entered the index. The cursor is the last candidate looked at, as
// "<tier>.<index rowid>" (sealed on the wire, searchcursor.go): the next page
// starts right after it. A full page always has a cursor, set at its last
// result, whether or not anything follows: telling would take candidates the
// caller cannot reach, and a cursor must not show that one exists.
//
// Cost bound: candidates are read in batches, and a request looks at
// searchCandidateMax of them at most; when its page is not full by then, it
// returns what it has with a cursor. Only candidates the caller may reach
// count (#151): the candidate queries leave out other people's spaces, the
// trash, and every sub-tree the caller cannot list (a hidden folder, a
// folder that breaks inheritance or whose entries give too little, a dot
// name a mount hides), so hidden names can neither fill a page nor be
// counted through an empty page and its cursor. Which nodes shut their
// sub-tree is decided by internal/access in Go (searchHidden); once per
// request, one query walks down from those nodes to list the folders they
// shut (searchShutSQL), and the candidate queries leave out what is in that
// list or right under it.
//
// Limit: the name index still matches the hidden rows before the query
// leaves them out, which takes time, as it does for the names of other
// people's spaces; the walk down costs the number of folders shut, not the
// depth of the names that match. With 10,000 matching names, a search takes
// about 90 ms when they are in a hidden folder, 200 ms when they are 64
// folders down in it, 100 ms when they are visible 8 folders down, against
// 50 ms when they are names of another account (TestSearchHiddenMeasure,
// 2026-11-26; a walk up from each name took 145 ms, 6.8 s and 360 ms). The
// time no longer stops at the bound, but the page and the cursor tell
// nothing.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

const (
	searchMinRunes     = 2
	searchLimitDefault = 20
	searchLimitMax     = 50
	// searchCandidateMax is how many candidates one request looks at, at
	// most, before it answers with a cursor.
	searchCandidateMax = 5000
	// searchBatchFirst and searchBatchMax size the batches of candidates:
	// small first (most pages fill from the first one), doubling after.
	searchBatchFirst = 100
	searchBatchMax   = 1000
	// searchAddonTimeout is the time each addon gets to answer.
	searchAddonTimeout = 500 * time.Millisecond
	// searchExactSlack bounds the length of an exact name: folding never
	// adds characters and drops only combining marks, so a name that folds
	// to n characters has at most n*searchExactSlack of them (three marks
	// on every letter).
	searchExactSlack = 4
)

// Searcher is an added addon that answers searches with its own objects
// (the "Notes" group of the palette). Search gets searchAddonTimeout; an
// addon that takes longer, fails or panics is listed as unavailable.
type Searcher interface {
	AddonID() string
	Search(ctx context.Context, user store.User, q string) ([]AddonSearchItem, error)
}

// AddonSearch is implemented by the addon registry next to AddonRoutes
// (*addonhost.Registry).
type AddonSearch interface {
	// Searchers lists the added addons that answer searches, in the order
	// of the registry; one in error fails at once (unavailable).
	Searchers() []Searcher
}

// AddonSearchItem is one object an addon found (AddonSearchItem in types.ts).
type AddonSearchItem struct {
	ID     string  `json:"id"`
	Title  string  `json:"title"`
	Detail *string `json:"detail"`
	Path   string  `json:"path"`
}

type addonSearchGroupJSON struct {
	Addon string            `json:"addon"`
	Items []AddonSearchItem `json:"items"`
}

// placedJSON is a PlacedNode of types.ts.
type placedJSON struct {
	nodeJSON
	SpaceName string         `json:"spaceName"`
	SpaceKind string         `json:"spaceKind"`
	Path      []pathItemJSON `json:"path"`
}

type searchResponse struct {
	Folders     []placedJSON           `json:"folders"`
	Files       []placedJSON           `json:"files"`
	Addons      []addonSearchGroupJSON `json:"addons"`
	Unavailable []string               `json:"unavailable"`
	NextCursor  *string                `json:"nextCursor"`
}

// searchPos is a place in the order of the candidates: tier, then index
// rowid. The zero value is before the first one.
type searchPos struct {
	tier  int
	rowid int64
}

func (p searchPos) String() string { return fmt.Sprintf("%d.%d", p.tier, p.rowid) }

func (p searchPos) before(o searchPos) bool {
	return p.tier < o.tier || p.tier == o.tier && p.rowid < o.rowid
}

var searchCursorRE = regexp.MustCompile(`^([012])\.(\d{1,18})$`)

func parseSearchCursor(s string) (searchPos, bool) {
	if s == "" {
		return searchPos{}, true
	}
	m := searchCursorRE.FindStringSubmatch(s)
	if m == nil {
		return searchPos{}, false
	}
	rowid, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return searchPos{}, false
	}
	return searchPos{tier: int(m[1][0] - '0'), rowid: rowid}, true
}

func parseSearchLimit(s string) (int, bool) {
	if s == "" {
		return searchLimitDefault, true
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > searchLimitMax {
		return 0, false
	}
	return n, true
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	qv := r.URL.Query()
	q := strings.TrimSpace(qv.Get("q"))
	if len(q) > searchQueryMaxBytes || utf8.RuneCountInString(q) > searchQueryMaxRunes {
		// No name is that long: nothing could match.
		writeError(w, http.StatusBadRequest, "search_query_too_long",
			"The search is too long: "+strconv.Itoa(searchQueryMaxRunes)+" characters at most.")
		return
	}
	if strings.IndexFunc(q, unicode.IsControl) >= 0 {
		// A NUL cuts the FTS5 phrase short; no name has a control character.
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid query.")
		return
	}
	folded := foldName(q)
	if utf8.RuneCountInString(folded) < searchMinRunes {
		writeError(w, http.StatusBadRequest, "search_query_too_short", "Type at least 2 characters.")
		return
	}
	limit, ok := parseSearchLimit(qv.Get("limit"))
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid limit.")
		return
	}
	u := currentSession(r).user
	from, ok := s.searchCursors.open(qv.Get("cursor"), u.ID, folded)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid cursor.")
		return
	}
	leave, ok := s.searchGate.enter(u.ID)
	if !ok {
		writeSearchBusy(w)
		return
	}
	defer leave()
	p, err := personOf(r.Context(), s.q, u)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	hits, next, err := s.searchNodes(r.Context(), p, folded, from, limit)
	if errors.Is(err, errSearchBusy) {
		writeSearchBusy(w)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	resp := searchResponse{Folders: []placedJSON{}, Files: []placedJSON{}, Addons: []addonSearchGroupJSON{}, Unavailable: []string{}}
	for _, h := range hits {
		j := placedJSON{nodeJSON: toNodeJSON(h.node, h.childCount), SpaceName: h.space.Name,
			SpaceKind: kindName(h.space), Path: pathJSON(h.path)}
		if h.node.IsDir {
			resp.Folders = append(resp.Folders, j)
		} else {
			resp.Files = append(resp.Files, j)
		}
	}
	if next != nil {
		c := s.searchCursors.seal(*next, u.ID, folded)
		resp.NextCursor = &c
	}
	if qv.Get("cursor") == "" {
		var err error
		if resp.Addons, resp.Unavailable, err = s.searchAddons(r.Context(), u, q); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// searchHit is a node found and reachable.
type searchHit struct {
	node       store.Node
	space      store.Space
	path       []store.Node
	childCount int64 // folders: what a listing of it would show the caller
}

// searchNodes returns up to limit reachable nodes whose folded name
// contains fq, after from, and the cursor of the next page (nil when there
// is nothing after).
func (s *Server) searchNodes(ctx context.Context, p access.Person, fq string, from searchPos, limit int) ([]searchHit, *searchPos, error) {
	all, err := s.q.ListSpaces(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list spaces: %w", err)
	}
	judges := map[int64]recentJudge{}
	spaces := map[int64]store.Space{}
	var ids []int64
	for _, sp := range all {
		j, ok, err := s.reachJudge(ctx, p, sp)
		if err != nil {
			return nil, nil, err
		}
		if ok {
			judges[sp.ID], spaces[sp.ID] = j, sp
			ids = append(ids, sp.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil, nil
	}
	reaches := map[int64]*spaceReach{}
	hidden, err := s.searchHiddenOf(ctx, ids, spaces, judges, reaches)
	if err != nil {
		return nil, nil, err
	}
	var src searchSource
	if utf8.RuneCountInString(fq) < 3 {
		var scan *scanSource
		if scan, err = newScanSource(s.db, fq, ids); err == nil {
			scan.cache = &s.searchScans
			scan.gate = &s.searchGate
			err = scan.hide(hidden)
			src = scan
		}
	} else {
		var fts *ftsSource
		if fts, err = newFTSSource(s.db, fq, ids); err == nil {
			err = fts.hide(hidden)
			src = fts
		}
	}
	if err != nil {
		return nil, nil, err
	}
	return s.collectHits(ctx, src, from, limit, judges, spaces, reaches)
}

// collectHits reads the candidates of src after from, in batches, and keeps
// those the caller reaches: up to limit of them, and searchCandidateMax
// candidates looked at, at most.
func (s *Server) collectHits(ctx context.Context, src searchSource, from searchPos, limit int, judges map[int64]recentJudge,
	spaces map[int64]store.Space, reaches map[int64]*spaceReach) ([]searchHit, *searchPos, error) {
	var hits []searchHit
	var hitPos searchPos // the last hit of the page
	pos, read, batch := from, 0, searchBatchFirst
	for {
		if read >= searchCandidateMax {
			// The bound is hit with a short page: it continues after the
			// last candidate looked at (the cursor is sealed).
			return hits, &pos, s.countChildren(ctx, hits, reaches)
		}
		cands, done, err := src.next(ctx, pos, min(batch, searchCandidateMax-read))
		if err != nil {
			return nil, nil, err
		}
		read += len(cands)
		reached, err := s.reachCandidates(ctx, cands, judges, spaces, reaches)
		if err != nil {
			return nil, nil, err
		}
		for _, c := range cands {
			pos = c.pos
			h, ok := reached[c.nodeID]
			if !ok {
				continue
			}
			if hits, hitPos = append(hits, h), c.pos; len(hits) == limit {
				// Whether anything follows is not looked up: it could only
				// be told from candidates the caller cannot reach, whose
				// existence a cursor would then give away. A full page
				// always has a cursor; the next page may be empty.
				return hits, &hitPos, s.countChildren(ctx, hits, reaches)
			}
		}
		if done || len(cands) == 0 {
			return hits, nil, s.countChildren(ctx, hits, reaches)
		}
		batch = min(batch*2, searchBatchMax)
	}
}

// ---- Sub-trees the caller cannot list ----

// searchHidden is what the candidate queries leave out of the spaces
// searched, on top of the trash: every node that shuts itself and its
// sub-tree to the caller. internal/access decides it, here in Go; the
// queries only walk down from those nodes (searchShutSQL) and leave out a
// candidate that is one of them or under one.
//
// Why a few nodes are enough: a node with no entries of its own that
// inherits has its parent's level, so the level only changes at nodes that
// carry entries or break inheritance. Browsing reaches a node when every
// folder above it, and the node itself, gives at least read (the root
// does: reachJudge); that holds exactly when none of those changing nodes
// among them gives less. TestSearchHiddenMatchesTheAccessRules compares
// the queries with reachAll on random trees.
type searchHidden struct {
	// Blocked are the nodes with entries whose level lists nothing for
	// the caller; Granted those that list. Today only a node that breaks
	// inheritance can be blocked (no entry lowers an inherited level), and
	// Cut covers it; Blocked keeps the queries right without relying on it.
	Blocked []string `json:"blocked"`
	Granted []string `json:"granted"`
	// Cut are the spaces where a node that breaks inheritance and has no
	// entries of its own lists nothing for the caller.
	Cut []int64 `json:"cut"`
	// Dots are the mounted spaces that hide names starting with a dot.
	Dots []int64 `json:"dots"`
}

// searchHiddenOf builds searchHidden for the spaces ids, reading each
// space's entries once (the reaches are kept for reachCandidates).
func (s *Server) searchHiddenOf(ctx context.Context, ids []int64, spaces map[int64]store.Space,
	judges map[int64]recentJudge, reaches map[int64]*spaceReach) (searchHidden, error) {
	h := searchHidden{Blocked: []string{}, Granted: []string{}, Cut: []int64{}, Dots: []int64{}}
	for _, id := range ids {
		reach, err := newSpaceReach(ctx, s.q, spaces[id], judges[id])
		if err != nil {
			return h, err
		}
		reaches[id] = reach
		blocked, granted, cut, err := reach.shut(ctx)
		if err != nil {
			return h, err
		}
		h.Blocked, h.Granted = append(h.Blocked, blocked...), append(h.Granted, granted...)
		if cut {
			h.Cut = append(h.Cut, id)
		}
		if !nameShown(reach.judge, ".") {
			h.Dots = append(h.Dots, id)
		}
	}
	return h, nil
}

// shut sorts the nodes of the space that carry entries into those whose
// level lists nothing for the caller (blocked) and the others (granted),
// and tells whether a node that breaks inheritance without entries lists
// nothing (cut). List and View both need read, so a node that may not be
// listed may not be viewed either.
func (r *spaceReach) shut(ctx context.Context) (blocked, granted []string, cut bool, err error) {
	opens := func(chain access.Chain) bool {
		return access.Allows(access.Effective(r.judge.Person, r.judge.Space, chain), access.List)
	}
	cut = !opens(access.Chain{{InheritACL: false}})
	ids := make([]string, 0, len(r.acl.byNode))
	for id := range r.acl.byNode {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	if err := r.loadFolders(ctx, ids); err != nil {
		return nil, nil, false, err
	}
	for _, id := range ids {
		f := r.folders[id]
		switch {
		case len(f.path) == 0:
			// Gone, or under a node that is gone: nothing to reach.
		case opens(f.chain):
			granted = append(granted, id)
		default:
			blocked = append(blocked, id)
		}
	}
	return blocked, granted, cut, nil
}

// searchShutSQL lists, once per request, the nodes of the searched spaces
// that the scope :scope (searchScope's JSON) shuts to the caller and the
// live folders below them; the candidate queries then leave out a node that
// is in the list or whose parent is (searchShutOut).
//
// It walks down from the few nodes that shut a sub-tree instead of up from
// every candidate: a candidate is hidden when it, or a folder above it, shuts
// its sub-tree (blocked; breaks inheritance in a cut space and is not
// granted; a dot name in a dots space) or is in the trash. Trashing marks the
// whole content, so only a trashed node that still has a live child starts a
// walk; and only live folders are walked through, so the list stays a few
// folders when thousands of hidden files match (a file is caught by its
// parent). A cycle in the tree ends the walk (UNION keeps each node once).
const searchShutSQL = `WITH RECURSIVE
  seed(id, space_id) AS (
    SELECT id, space_id FROM nodes WHERE id IN (SELECT value FROM json_each(:scope, '$.blocked'))
    UNION ALL
    SELECT id, space_id FROM nodes WHERE space_id IN (SELECT value FROM json_each(:scope, '$.cut'))
      AND inherit_acl = 0 AND id NOT IN (SELECT value FROM json_each(:scope, '$.granted'))
    UNION ALL
    SELECT id, space_id FROM nodes WHERE space_id IN (SELECT value FROM json_each(:scope, '$.dots'))
      AND substr(name, 1, 1) = '.'
    UNION ALL
    SELECT t.id, t.space_id FROM nodes t WHERE t.deleted_at IS NOT NULL
      AND t.space_id IN (SELECT value FROM json_each(:scope, '$.spaces'))
      AND EXISTS (SELECT 1 FROM nodes c WHERE c.space_id = t.space_id AND c.parent_id = t.id AND c.deleted_at IS NULL)),
  down(id, space_id) AS (
    SELECT id, space_id FROM seed
    UNION
    SELECT c.id, c.space_id FROM nodes c JOIN down ON c.space_id = down.space_id AND c.parent_id = down.id
    WHERE c.is_dir = 1 AND c.deleted_at IS NULL)
SELECT id FROM down`

// searchShutOut keeps the node n of the outer query when neither it nor
// its parent is in :shut (searchShut's JSON array).
const searchShutOut = `n.id NOT IN (SELECT value FROM json_each(:shut))
  AND coalesce(n.parent_id, '') NOT IN (SELECT value FROM json_each(:shut))`

// searchShut runs searchShutSQL for the scope: the ids it lists.
func searchShut(ctx context.Context, db *sql.DB, scope string) ([]string, error) {
	rows, err := db.QueryContext(ctx, searchShutSQL, sql.Named("scope", scope))
	if err != nil {
		return nil, fmt.Errorf("list the hidden sub-trees: %w", err)
	}
	defer func() { _ = rows.Close() }()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("list the hidden sub-trees: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the hidden sub-trees: %w", err)
	}
	return ids, nil
}

// searchScope is the JSON of the spaces searched and of what is hidden in
// them, as the candidate queries read it.
func searchScope(spaceIDs []int64, h searchHidden) (string, error) {
	b, err := json.Marshal(struct {
		Spaces []int64 `json:"spaces"`
		searchHidden
	}{spaceIDs, h})
	return string(b), err
}

// reachCandidates reads the candidates' nodes and keeps those the caller
// reaches, by node id.
func (s *Server) reachCandidates(ctx context.Context, cands []searchCandidate, judges map[int64]recentJudge,
	spaces map[int64]store.Space, reaches map[int64]*spaceReach) (map[string]searchHit, error) {
	if len(cands) == 0 {
		return nil, nil
	}
	ids := make([]string, len(cands))
	for i, c := range cands {
		ids[i] = c.nodeID
	}
	nodes, err := s.q.ListNodesByID(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("read the nodes found: %w", err)
	}
	bySpace := map[int64][]store.Node{}
	for _, n := range nodes {
		if _, ok := judges[n.SpaceID]; ok {
			bySpace[n.SpaceID] = append(bySpace[n.SpaceID], n)
		}
	}
	out := map[string]searchHit{}
	for spaceID, ns := range bySpace {
		reach := reaches[spaceID]
		if reach == nil {
			if reach, err = newSpaceReach(ctx, s.q, spaces[spaceID], judges[spaceID]); err != nil {
				return nil, err
			}
			reaches[spaceID] = reach
		}
		got, err := reach.reachAll(ctx, ns)
		if err != nil {
			return nil, err
		}
		for _, g := range got {
			out[g.Node.ID] = searchHit{node: g.Node, space: spaces[spaceID], path: g.Path}
		}
	}
	return out, nil
}

// reachAll is Reach for files and folders alike: a node is reachable when
// it is not in the trash, the folder it is in is listed by browsing (its
// path included, nothing of it trashed), and the caller may open the node
// itself (read: view a file, list a folder) under a name the space shows.
func (r *spaceReach) reachAll(ctx context.Context, nodes []store.Node) ([]reachedNode, error) {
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
		if n.DeletedAt.Valid {
			continue
		}
		f := r.folders[n.ParentID.String]
		if f.ok && recentFileOK(r.judge, n.Name, append(access.Chain{r.acl.node(n)}, f.chain...)) {
			out = append(out, reachedNode{Node: n, Path: f.path})
		}
	}
	return out, nil
}

// searchChildrenSQL counts, for each folder of ?1 (a JSON array of node ids),
// its live children, and lists those of them that are hidden from people
// without access (their id and whether they inherit): only those can be out
// of a caller's sight, so the others are counted by the database.
const searchChildrenSQL = `SELECT parent_id, count(*),
    coalesce(json_group_array(json_object('id', id, 'inherit', inherit_acl)) FILTER (WHERE hidden_without_access = 1), '[]')
FROM nodes WHERE parent_id IN (SELECT value FROM json_each(?1)) AND deleted_at IS NULL
GROUP BY parent_id`

// countChildren fills the child count of the folders found: what a
// listing of each would show the caller (nodeWithCount's count). One query
// serves the whole page, whatever the number of folders.
func (s *Server) countChildren(ctx context.Context, hits []searchHit, reaches map[int64]*spaceReach) error {
	var folders []string
	byID := map[string]*searchHit{}
	for i := range hits {
		if h := &hits[i]; h.node.IsDir {
			folders = append(folders, h.node.ID)
			byID[h.node.ID] = h
		}
	}
	if len(folders) == 0 {
		return nil
	}
	ids, err := json.Marshal(folders)
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, searchChildrenSQL, string(ids))
	if err != nil {
		return fmt.Errorf("count the children of the folders found: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var parent, hiddenJSON string
		var total int64
		if err := rows.Scan(&parent, &total, &hiddenJSON); err != nil {
			return fmt.Errorf("count the children of the folders found: %w", err)
		}
		h := byID[parent]
		if h == nil {
			continue
		}
		var hidden []struct {
			ID      string `json:"id"`
			Inherit int    `json:"inherit"`
		}
		if err := json.Unmarshal([]byte(hiddenJSON), &hidden); err != nil {
			return fmt.Errorf("read the hidden children of %s: %w", parent, err)
		}
		reach := reaches[h.node.SpaceID]
		chain := append(access.Chain{reach.acl.node(h.node)}, reach.folders[h.node.ParentID.String].chain...)
		h.childCount = total
		for _, c := range hidden {
			own := access.Node{Entries: reach.acl.byNode[c.ID], InheritACL: c.Inherit != 0, HiddenWithoutAccess: true}
			if !access.CanSee(reach.judge.Person, reach.judge.Space, append(access.Chain{own}, chain...)) {
				h.childCount--
			}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("count the children of the folders found: %w", err)
	}
	return nil
}

// ---- Candidates ----

// searchCandidate is an index row whose folded name contains the query.
type searchCandidate struct {
	pos    searchPos
	nodeID string
}

// searchSource gives the candidates in order: next returns up to max of
// them after the position given, and done when there is none after those.
type searchSource interface {
	next(ctx context.Context, after searchPos, max int) (cands []searchCandidate, done bool, err error)
}

// ftsSource reads the candidates of a query of 3 characters or more from
// the name index: tier 0 and 1 are the names whose first characters are
// the query (^"q"), told apart by an exact comparison of the folded name;
// tier 2 the others that contain it. Only nodes of the spaces given, not in
// the trash and not in a sub-tree hide shuts: the cost bound must count only
// what the caller may reach.
type ftsSource struct {
	db       *sql.DB
	fq       string
	phrase   string
	spaceIDs []int64
	scope    string // searchScope's JSON
	shut     string // searchShut's JSON array; "" until the first batch
}

func newFTSSource(db *sql.DB, fq string, spaceIDs []int64) (*ftsSource, error) {
	s := &ftsSource{db: db, fq: fq, phrase: `"` + strings.ReplaceAll(fq, `"`, `""`) + `"`, spaceIDs: spaceIDs}
	return s, s.hide(searchHidden{})
}

// hide leaves out of the candidates the sub-trees h shuts.
func (s *ftsSource) hide(h searchHidden) (err error) {
	s.shut = ""
	s.scope, err = searchScope(s.spaceIDs, h)
	return err
}

// ftsCandidatesSQL reads one batch of a tier: :match the FTS5 query, :after
// the rowid to start after, :scope the scope (searchScope), :shut what it
// shuts (searchShut), :size the batch
// size, :longest the longest name an exact match can have (tier 0; the
// others pass -1).
const ftsCandidatesSQL = `SELECT f.rowid, f.node_id, f.name FROM nodes_name_fts f
JOIN nodes n ON n.id = f.node_id
WHERE f.nodes_name_fts MATCH :match AND f.rowid > :after
  AND n.space_id IN (SELECT value FROM json_each(:scope, '$.spaces')) AND n.deleted_at IS NULL
  AND (:longest < 0 OR length(f.name) <= :longest)
  AND ` + searchShutOut + `
ORDER BY f.rowid LIMIT :size`

// exact reports whether a name the index found with ^"q" is the query
// itself once folded. Tiers 0 and 1 both use it, so they never share or
// lose a name.
func (s *ftsSource) exact(name string) bool {
	return utf8.RuneCountInString(name) <= utf8.RuneCountInString(s.fq)*searchExactSlack && foldName(name) == s.fq
}

func (s *ftsSource) next(ctx context.Context, after searchPos, max int) ([]searchCandidate, bool, error) {
	if s.shut == "" {
		// Once per source, so once per request: every batch reuses it.
		ids, err := searchShut(ctx, s.db, s.scope)
		if err != nil {
			return nil, false, err
		}
		b, err := json.Marshal(ids)
		if err != nil {
			return nil, false, err
		}
		s.shut = string(b)
	}
	var out []searchCandidate
	for tier := after.tier; tier <= 2; tier++ {
		from := int64(0)
		if tier == after.tier {
			from = after.rowid
		}
		for {
			want := max - len(out)
			got, read, last, err := s.batch(ctx, tier, from, want)
			if err != nil {
				return nil, false, err
			}
			out, from = append(out, got...), last
			if len(out) == max {
				return out, false, nil
			}
			if read < want {
				break // this tier is done
			}
		}
	}
	return out, true, nil
}

// batch reads up to want index rows of a tier after the rowid from: the
// candidates among them, how many rows it read and the last rowid read.
func (s *ftsSource) batch(ctx context.Context, tier int, from int64, want int) (out []searchCandidate, read int, last int64, err error) {
	match, longest := "^"+s.phrase, -1
	switch tier {
	case 0:
		longest = utf8.RuneCountInString(s.fq) * searchExactSlack
	case 2:
		match = s.phrase + " NOT ^" + s.phrase
	}
	rows, err := s.db.QueryContext(ctx, ftsCandidatesSQL, sql.Named("match", match), sql.Named("after", from),
		sql.Named("scope", s.scope), sql.Named("shut", s.shut), sql.Named("size", want), sql.Named("longest", longest))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("search the name index: %w", err)
	}
	defer func() { _ = rows.Close() }()
	last = from
	for rows.Next() {
		c := searchCandidate{pos: searchPos{tier: tier}}
		var name string
		if err := rows.Scan(&c.pos.rowid, &c.nodeID, &name); err != nil {
			return nil, 0, 0, fmt.Errorf("search the name index: %w", err)
		}
		read++
		last = c.pos.rowid
		if tier < 2 && s.exact(name) != (tier == 0) {
			continue // an exact name read in tier 1 (tier 0 had it), or a mere prefix in tier 0
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, 0, fmt.Errorf("search the name index: %w", err)
	}
	return out, read, last, nil
}

// scanSource answers a 2-character query: the index cannot (a trigram is 3
// characters), so it reads the index's content once, folds each name the
// way the index does and keeps those that contain the query, in order.
// Only nodes of the spaces given, not in the trash and not in a sub-tree
// hide shuts come out (as for ftsSource), so that names the caller cannot
// reach never use up the cost bound.
type scanSource struct {
	db       *sql.DB
	fq       string
	spaceIDs []int64
	scope    string            // searchScope's JSON
	found    []searchCandidate // nil until read
	cache    *searchScanCache  // the last scans (searchscan.go); nil: none
	gate     *searchGate       // bounds the full reads (searchgate.go); nil: none
}

func newScanSource(db *sql.DB, fq string, spaceIDs []int64) (*scanSource, error) {
	s := &scanSource{db: db, fq: fq, spaceIDs: spaceIDs}
	return s, s.hide(searchHidden{})
}

// hide leaves out of the candidates the sub-trees h shuts.
func (s *scanSource) hide(h searchHidden) (err error) {
	s.scope, err = searchScope(s.spaceIDs, h)
	return err
}

// scanSQL reads the index's content (id, name, node id) of the nodes in the
// spaces of the scope :scope (searchScope) that are not in the trash, with
// their parent. Which of them a sub-tree shuts is told afterwards, for the
// matching names only (searchShut). It goes from the nodes of those spaces
// to their index row by nodes_name_fts_rows: joined on the content's node
// id, which has no index, SQLite built a temporary one over every name of
// the server at each scan (#355).
const scanSQL = `SELECT c.id, c.c0, c.c1, coalesce(n.parent_id, '') FROM nodes n
JOIN nodes_name_fts_rows r ON r.node_id = n.id
JOIN nodes_name_fts_content c ON c.id = r.fts_rowid
WHERE n.space_id IN (SELECT value FROM json_each(:scope, '$.spaces')) AND n.deleted_at IS NULL`

// read fills found: from the cache when the files have not changed since
// (the version is read before the scan, so a change in between only makes
// the entry stale for the next request), by a scan otherwise.
func (s *scanSource) read(ctx context.Context) error {
	if s.cache == nil {
		return s.scan(ctx)
	}
	version, err := changeVersion(ctx, s.db)
	if err != nil {
		return err
	}
	// The scope holds what is hidden from the caller: two people who
	// search the same spaces share an entry only when that is the same.
	key := s.fq + "\x00" + s.scope
	gen := s.cache.generation()
	if found, ok := s.cache.get(key, version, time.Now()); ok {
		s.found = found
		return nil
	}
	if err := s.scan(ctx); err != nil {
		return err
	}
	s.cache.put(key, version, gen, time.Now(), s.found)
	return nil
}

func (s *scanSource) scan(ctx context.Context) error {
	if s.gate != nil {
		release, ok := s.gate.scan()
		if !ok {
			return errSearchBusy
		}
		defer release()
	}
	// Read before the scan: one connection at a time.
	shutIDs, err := searchShut(ctx, s.db, s.scope)
	if err != nil {
		return err
	}
	shut := make(map[string]bool, len(shutIDs))
	for _, id := range shutIDs {
		shut[id] = true
	}
	rows, err := s.db.QueryContext(ctx, scanSQL, sql.Named("scope", s.scope))
	if err != nil {
		return fmt.Errorf("read the name index: %w", err)
	}
	defer func() { _ = rows.Close() }()
	s.found = []searchCandidate{}
	var name, nodeID, parentID string
	var rowid int64
	for rows.Next() {
		if err := rows.Scan(&rowid, &name, &nodeID, &parentID); err != nil {
			return err
		}
		folded := foldName(name)
		tier := 0
		switch {
		case folded == s.fq:
		case strings.HasPrefix(folded, s.fq):
			tier = 1
		case strings.Contains(folded, s.fq):
			tier = 2
		default:
			continue
		}
		if shut[nodeID] || shut[parentID] {
			continue // in a sub-tree the scope shuts
		}
		s.found = append(s.found, searchCandidate{pos: searchPos{tier: tier, rowid: rowid}, nodeID: nodeID})
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read the name index: %w", err)
	}
	slices.SortFunc(s.found, func(a, b searchCandidate) int {
		return cmp.Or(cmp.Compare(a.pos.tier, b.pos.tier), cmp.Compare(a.pos.rowid, b.pos.rowid))
	})
	return nil
}

func (s *scanSource) next(ctx context.Context, after searchPos, max int) ([]searchCandidate, bool, error) {
	if s.found == nil {
		if err := s.read(ctx); err != nil {
			return nil, false, err
		}
	}
	i, _ := slices.BinarySearchFunc(s.found, after, func(c searchCandidate, p searchPos) int {
		if c.pos.before(p) || c.pos == p {
			return -1
		}
		return 1
	})
	end := min(i+max, len(s.found))
	return s.found[i:end], end == len(s.found), nil
}

// ---- Addons ----

// searchAddons asks each added addon that searches, at the same time, and
// waits searchAddonTimeout at most: groups in the order of the addons, and
// the ids of those that did not answer in time (or failed). An addon closed
// to u is not asked, nor listed as unavailable (#78): the rules are read
// once for the request (addonGate), and a read error is returned.
func (s *Server) searchAddons(ctx context.Context, u store.User, q string) ([]addonSearchGroupJSON, []string, error) {
	groups, unavailable := []addonSearchGroupJSON{}, []string{}
	if s.searchers == nil {
		return groups, unavailable, nil
	}
	list, err := s.openSearchers(ctx, u.ID, s.searchers())
	if err != nil {
		return nil, nil, err
	}
	type answer struct {
		items []AddonSearchItem
		ok    bool
	}
	answers := make([]chan answer, len(list))
	ctx, cancel := context.WithTimeout(ctx, searchAddonTimeout)
	defer cancel()
	for i, a := range list {
		answers[i] = make(chan answer, 1) // never blocks a late addon
		go func() {
			defer func() {
				if v := recover(); v != nil {
					s.logger.Error("addon search panicked", "addon", a.AddonID(), "panic", v)
					answers[i] <- answer{}
				}
			}()
			items, err := a.Search(ctx, u, q)
			if err != nil {
				s.logger.Warn("addon search failed", "addon", a.AddonID(), "err", err)
			}
			answers[i] <- answer{items: items, ok: err == nil}
		}()
	}
	var wg sync.WaitGroup
	got := make([]answer, len(list))
	for i := range list {
		wg.Go(func() {
			select {
			case got[i] = <-answers[i]:
			case <-ctx.Done():
			}
		})
	}
	wg.Wait()
	for i, a := range list {
		if !got[i].ok {
			unavailable = append(unavailable, a.AddonID())
			continue
		}
		items := got[i].items
		if items == nil {
			items = []AddonSearchItem{}
		}
		groups = append(groups, addonSearchGroupJSON{Addon: a.AddonID(), Items: items})
	}
	return groups, unavailable, nil
}

// openSearchers keeps the searchers of the addons the account may use (#78),
// in their order, on the rules read once.
func (s *Server) openSearchers(ctx context.Context, userID int64, list []Searcher) ([]Searcher, error) {
	if len(list) == 0 {
		return list, nil
	}
	gate, err := s.addonGateFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Searcher, 0, len(list))
	for _, a := range list {
		ok, err := gate.allowed(ctx, a.AddonID())
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, a)
		}
	}
	return out, nil
}
