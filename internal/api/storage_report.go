package api

// The Storage page (#135): GET /storage/report, /storage/folders/{id} and
// /storage/duplicates; the shapes are StorageReport, StorageFolderResponse
// and DuplicatesResponse in web/src/lib/api/types.ts.
//
// Each answer comes from one pass over the live nodes of the space (or, for
// a folder, over its ancestors and its subtree), judged by reachStorage
// (storage_reach.go): whatever sits below an unreachable ancestor is out of
// every number, and GET /storage/folders/{id} of it is 404 not_found. The
// reading stops after storageBudget and the answer says partial; what was
// not read is not counted, never guessed. An answer is kept storageMemoTTL
// per caller and space (per folder for a folder); a trash, a restore or an
// emptied trash of the caller drops theirs.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

const (
	// storageMemoTTL is how long an answer is kept (types.ts: 60 s).
	storageMemoTTL = 60 * time.Second
	// storageMemoMax is how many answers are kept at most.
	storageMemoMax = 64
	// storageBudgetDefault bounds the reading of one answer (types.ts: 2 s).
	storageBudgetDefault = 2 * time.Second
	// storageComputeTimeout bounds one computation, reading and judging: a
	// database that hangs gives an error, not a goroutine that never ends.
	storageComputeTimeout = 10 * time.Second
	// storageRunningMax is how many computations run at once, all callers
	// together; storageUserRunningMax how many one caller starts at once.
	// It stays below storageRunningMax: one account asking for folder after
	// folder of a huge space must leave a computation to the others.
	storageRunningMax     = 2
	storageUserRunningMax = 1
	// storageQueueEvery is how often a computation queues the files of its
	// space worth hashing (QueueHashCandidates). The triggers of migration
	// 00024 queue every file that lands next to a file of its size; this
	// pass is for the files of before 0.2 and for those the worker gave up
	// on (hashMaxAttempts), which it would otherwise read again in full at
	// every computation of every caller, endlessly.
	storageQueueEvery = 24 * time.Hour
)

// ---- JSON ----

type storageSpaceJSON struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// storageItemJSON is a StorageItem.
type storageItemJSON struct {
	nodeJSON
	TotalBytes int64 `json:"totalBytes"`
	TotalFiles int64 `json:"totalFiles"`
}

type oldFilesJSON struct {
	OlderThan string       `json:"olderThan"`
	Files     int64        `json:"files"`
	Bytes     int64        `json:"bytes"`
	Biggest   []placedJSON `json:"biggest"`
}

type rootFilesJSON struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}

type storageReportJSON struct {
	Space        storageSpaceJSON    `json:"space"`
	Categories   []categoryUsageJSON `json:"categories"`
	TotalBytes   int64               `json:"totalBytes"`
	TotalFiles   int64               `json:"totalFiles"`
	Extensions   []storageExtension  `json:"extensions"`
	BiggestFiles []placedJSON        `json:"biggestFiles"`
	Folders      []storageItemJSON   `json:"folders"`
	RootFiles    rootFilesJSON       `json:"rootFiles"`
	Old          oldFilesJSON        `json:"old"`
	Partial      bool                `json:"partial"`
	ComputedAt   string              `json:"computedAt"`
}

type storageFolderJSON struct {
	Space    storageSpaceJSON  `json:"space"`
	Folder   storageItemJSON   `json:"folder"`
	Path     []pathItemJSON    `json:"path"`
	Children []storageItemJSON `json:"children"`
	Partial  bool              `json:"partial"`
}

type duplicateGroupJSON struct {
	SHA256      string       `json:"sha256"`
	Size        int64        `json:"size"`
	WastedBytes int64        `json:"wastedBytes"`
	Copies      []placedJSON `json:"copies"`
}

type duplicatesJSON struct {
	Space       storageSpaceJSON     `json:"space"`
	Groups      []duplicateGroupJSON `json:"groups"`
	WastedBytes int64                `json:"wastedBytes"`
	Hashing     int64                `json:"hashing"`
	NextCursor  *string              `json:"nextCursor"`
}

// storageSpaceAnswer is one pass over a space: the report for every age, and
// every duplicate group.
type storageSpaceAnswer struct {
	report storageReportJSON // Old is old[0]
	old    []oldFilesJSON    // by storageAges
	groups []duplicateGroupJSON
	wasted int64
	hashed int64 // the duplicates' `hashing`
}

// ---- Handlers ----

// storageReport: GET /storage/report?space=&olderThan=1y|2y|5y (StorageReport).
func (s *Server) storageReport(w http.ResponseWriter, r *http.Request) {
	age := 0
	if v := r.URL.Query().Get("olderThan"); v != "" || r.URL.Query().Has("olderThan") {
		age = slices.IndexFunc(storageAges, func(a storageAge) bool { return a.name == v })
		if age < 0 {
			writeError(w, http.StatusBadRequest, "bad_request", "olderThan must be 1y, 2y or 5y.")
			return
		}
	}
	ans, err := s.storageSpace(r)
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	// The stars are the caller's now, on copies: the kept answer is shared.
	out := ans.report
	out.Old = ans.old[age]
	out.BiggestFiles, out.Folders = slices.Clone(out.BiggestFiles), slices.Clone(out.Folders)
	out.Old.Biggest = slices.Clone(out.Old.Biggest)
	var marks []*nodeJSON
	for i := range out.BiggestFiles {
		marks = append(marks, &out.BiggestFiles[i].nodeJSON)
	}
	for i := range out.Folders {
		marks = append(marks, &out.Folders[i].nodeJSON)
	}
	for i := range out.Old.Biggest {
		marks = append(marks, &out.Old.Biggest[i].nodeJSON)
	}
	if err := markNodes(r.Context(), s.q, currentSession(r).user.ID, marks); err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// storageCursor is a page of duplicate groups: "o:<offset>", as the web
// mock has it.
var storageCursor = regexp.MustCompile(`^o:(\d{1,9})$`)

// storageDuplicates: GET /storage/duplicates?space=&cursor= (DuplicatesResponse).
func (s *Server) storageDuplicates(w http.ResponseWriter, r *http.Request) {
	offset := 0
	if r.URL.Query().Has("cursor") {
		m := storageCursor.FindStringSubmatch(r.URL.Query().Get("cursor"))
		if m == nil {
			writeError(w, http.StatusBadRequest, "bad_request", "Invalid cursor.")
			return
		}
		offset, _ = strconv.Atoi(m[1])
	}
	ans, err := s.storageSpace(r)
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	out := duplicatesJSON{Space: ans.report.Space, Groups: []duplicateGroupJSON{}, WastedBytes: ans.wasted, Hashing: ans.hashed}
	var marks []*nodeJSON
	if offset < len(ans.groups) {
		end := min(offset+storageListMax, len(ans.groups))
		out.Groups = slices.Clone(ans.groups[offset:end])
		for g := range out.Groups {
			out.Groups[g].Copies = slices.Clone(out.Groups[g].Copies)
			for i := range out.Groups[g].Copies {
				marks = append(marks, &out.Groups[g].Copies[i].nodeJSON)
			}
		}
		if end < len(ans.groups) {
			next := "o:" + strconv.Itoa(end)
			out.NextCursor = &next
		}
	}
	if err := markNodes(r.Context(), s.q, currentSession(r).user.ID, marks); err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// storageFolder: GET /storage/folders/{id} (StorageFolderResponse).
func (s *Server) storageFolder(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentSession(r).user
	id := chi.URLParam(r, "id")
	ans, err := func() (*storageFolderJSON, error) {
		n, err := s.q.GetNode(ctx, id)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (!n.IsDir || n.DeletedAt.Valid)) {
			return nil, errNodeNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("get node %s: %w", id, err)
		}
		sp, p, err := s.storageSpaceOf(ctx, u, strconv.FormatInt(n.SpaceID, 10))
		if err != nil {
			return nil, err
		}
		got, err := s.storageMemo.wait(ctx, s.now(), storageKey{user: u.ID, space: sp.ID, folder: id},
			func(ctx context.Context) (any, error) { return s.computeStorageFolder(ctx, p, sp, id) })
		if err != nil {
			return nil, err
		}
		kept, _ := got.(*storageFolderJSON)
		if kept == nil {
			return nil, errNodeNotFound // kept too: an unreachable folder costs one pass a minute
		}
		ans := *kept // the stars are the caller's now, on a copy
		ans.Children = slices.Clone(ans.Children)
		marks := []*nodeJSON{&ans.Folder.nodeJSON}
		for i := range ans.Children {
			marks = append(marks, &ans.Children[i].nodeJSON)
		}
		return &ans, markNodes(ctx, s.q, u.ID, marks)
	}()
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ans)
}

// storageSpace returns the pass over the space of the request's `space`
// parameter, kept or new.
func (s *Server) storageSpace(r *http.Request) (*storageSpaceAnswer, error) {
	ctx := r.Context()
	u := currentSession(r).user
	sp, p, err := s.storageSpaceOf(ctx, u, r.URL.Query().Get("space"))
	if err != nil {
		return nil, err
	}
	got, err := s.storageMemo.wait(ctx, s.now(), storageKey{user: u.ID, space: sp.ID},
		func(ctx context.Context) (any, error) { return s.computeStorageSpace(ctx, p, sp) })
	if err != nil {
		return nil, err
	}
	return got.(*storageSpaceAnswer), nil
}

// storageSpaceOf resolves a `space` parameter ("" for the caller's personal
// space): 404 for a space the caller cannot open (one GET /spaces does not
// list: nobody else's personal space, an admin's included), 503
// space_offline for a mounted space that is offline.
func (s *Server) storageSpaceOf(ctx context.Context, u store.User, param string) (store.Space, access.Person, error) {
	var sp store.Space
	p, err := personOf(ctx, s.q, u)
	if err != nil {
		return sp, p, err
	}
	if param == "" {
		sp, err = s.q.GetPersonalSpace(ctx, sql.NullInt64{Int64: u.ID, Valid: true})
	} else {
		id, perr := strconv.ParseInt(param, 10, 64)
		if perr != nil {
			return sp, p, errNodeNotFound
		}
		sp, err = s.q.GetSpace(ctx, id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return sp, p, errNodeNotFound
	}
	if err != nil {
		return sp, p, fmt.Errorf("get space %q: %w", param, err)
	}
	level, err := rootLevel(ctx, s.q, p, sp)
	if err != nil {
		return sp, p, err
	}
	if level == access.None {
		return sp, p, errNodeNotFound
	}
	if spaceKind(sp) == access.Mounted {
		if _, err := s.openMount(sp.ID); err != nil {
			return sp, p, errSpaceOffline
		}
	}
	return sp, p, nil
}

// ---- Computing ----

func storageSpaceRef(sp store.Space) storageSpaceJSON {
	return storageSpaceJSON{ID: sp.ID, Name: sp.Name, Kind: kindName(sp)}
}

// computeStorageSpace makes the pass over the space: queue the files worth
// hashing (those of before 0.2 included), read the live nodes, judge them,
// and add up.
func (s *Server) computeStorageSpace(ctx context.Context, p access.Person, sp store.Space) (any, error) {
	start, now := time.Now(), s.now()
	deadline := start.Add(budgetOr(s.storageBudget, storageBudgetDefault))
	j, ok, err := s.reachJudge(ctx, p, sp)
	if err != nil {
		return nil, err
	}
	var rows []storageRow
	partial := false
	var acl aclIndex
	if ok {
		if s.storageQueued.due(now, sp.ID) {
			if _, err := s.QueueHashCandidates(ctx, sp.ID); err != nil {
				s.storageQueued.undo(sp.ID)
				s.logger.Warn("storage report: queue the files to hash", "space", sp.ID, "err", err)
			}
		}
		entries, err := s.q.ListSpaceACL(ctx, sp.ID)
		if err != nil {
			return nil, fmt.Errorf("list access entries of space %d: %w", sp.ID, err)
		}
		acl = newACLIndex(entries)
		if rows, partial, err = s.readStorageRows(ctx, deadline, storageSpaceSQL, sp.ID); err != nil {
			return nil, err
		}
		if err := s.markQueued(ctx, sp.ID, rows); err != nil {
			return nil, err
		}
	}
	t := reachStorage(j, acl, rows)
	sums := sumStorage(t, now)

	ans := &storageSpaceAnswer{wasted: sums.wastedBytes, hashed: sums.hashing}
	rep := &ans.report
	rep.Space, rep.Partial, rep.ComputedAt = storageSpaceRef(sp), partial, now.UTC().Format(time.RFC3339)
	rep.Categories = sums.categories
	if j.Space.Kind == access.Personal && ok && j.Person.UserID == sp.OwnerID.Int64 {
		// The quota counts the trash: its line in the caller's own space.
		trash := &rep.Categories[len(rep.Categories)-1]
		err := s.db.QueryRowContext(ctx, storageTrashSQL, sp.ID).Scan(&trash.Bytes, &trash.Files)
		if err != nil {
			return nil, fmt.Errorf("trash of space %d: %w", sp.ID, err)
		}
	}
	for _, c := range rep.Categories {
		rep.TotalBytes += c.Bytes
		rep.TotalFiles += c.Files
	}
	rep.Extensions = append([]storageExtension{}, sums.extensions...)
	paths := map[int32][]pathItemJSON{}
	rep.BiggestFiles = placedRows(t, sp, sums.biggest, paths)
	rep.Folders = make([]storageItemJSON, len(sums.folders))
	for k, i := range sums.folders {
		rep.Folders[k] = storageItemOf(t, sp, i)
	}
	rep.RootFiles = rootFilesJSON{Files: sums.rootFiles, Bytes: sums.rootBytes}
	ans.old = make([]oldFilesJSON, len(storageAges))
	for a, age := range storageAges {
		o := sums.old[a]
		ans.old[a] = oldFilesJSON{OlderThan: age.name, Files: o.files, Bytes: o.bytes, Biggest: placedRows(t, sp, o.biggest, paths)}
	}
	ans.groups = make([]duplicateGroupJSON, len(sums.groups))
	for k, g := range sums.groups {
		ans.groups[k] = duplicateGroupJSON{SHA256: g.sha256, Size: g.size, WastedBytes: g.wasted(),
			Copies: placedRows(t, sp, g.copies, paths)}
	}
	return ans, nil
}

// computeStorageFolder makes the pass over one folder: its ancestors and its
// subtree. A folder the caller does not reach gives a nil answer.
func (s *Server) computeStorageFolder(ctx context.Context, p access.Person, sp store.Space, id string) (any, error) {
	deadline := time.Now().Add(budgetOr(s.storageBudget, storageBudgetDefault))
	j, ok, err := s.reachJudge(ctx, p, sp)
	if err != nil || !ok {
		return (*storageFolderJSON)(nil), err
	}
	entries, err := s.q.ListSpaceACL(ctx, sp.ID)
	if err != nil {
		return nil, fmt.Errorf("list access entries of space %d: %w", sp.ID, err)
	}
	up, err := s.q.NodeAncestors(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("ancestors of %s: %w", id, err)
	}
	var rows []storageRow
	for _, n := range up {
		if n.ID != id && !n.DeletedAt.Valid && n.SpaceID == sp.ID {
			rows = append(rows, rowOf(n))
		}
	}
	down, partial, err := s.readStorageRows(ctx, deadline, storageSubtreeSQL, id, sp.ID)
	if err != nil {
		return nil, err
	}
	t := reachStorage(j, newACLIndex(entries), append(rows, down...))
	at := int32(-1)
	for i := int32(0); int(i) < len(t.rows); i++ {
		if t.rows[i].ID == id {
			at = i
			break
		}
	}
	if at < 0 || !t.reached[at] || !t.rows[at].IsDir {
		return (*storageFolderJSON)(nil), nil
	}
	ans := &storageFolderJSON{Space: storageSpaceRef(sp), Folder: storageItemOf(t, sp, at),
		Path: []pathItemJSON{}, Children: []storageItemJSON{}, Partial: partial}
	for _, f := range t.pathOf(at) {
		ans.Path = append(ans.Path, pathItemJSON{ID: t.rows[f].ID, Name: t.rows[f].Name})
	}
	var kids []int32
	for _, i := range t.order {
		if t.parent[i] == at {
			kids = append(kids, i)
		}
	}
	slices.SortFunc(kids, t.biggerFirst)
	for _, i := range kids {
		ans.Children = append(ans.Children, storageItemOf(t, sp, i))
	}
	return ans, nil
}

func budgetOr(v, fallback time.Duration) time.Duration {
	if v == 0 {
		return fallback
	}
	return v
}

// ---- Reading ----

// storageColumns are a storageRow's, Queued aside.
const storageColumns = `n.id, coalesce(n.parent_id, ''), n.name, n.is_dir, n.size, n.mime, n.created_at,
    coalesce(n.mtime, n.updated_at), n.inherit_acl, n.hidden_without_access, coalesce(n.sha256, ''), n.thumb_state`

// storageSpaceSQL reads the live nodes of a space, in no order.
const storageSpaceSQL = `SELECT ` + storageColumns + ` FROM nodes n WHERE n.space_id = ? AND n.deleted_at IS NULL`

// storageSubtreeSQL reads a folder and the live nodes below it, each after
// its folder. Live nodes under a trashed one are not read (nothing is live
// under a trashed folder anyway). The recursion carries the columns itself:
// joined to nodes afterwards, the queue was read once per node of the space
// (over 10 s for a folder of a space of 100,000 files), and the rows come
// as the recursion makes them, so the reading budget holds.
var storageSubtreeSQL = `WITH RECURSIVE down(id, parent_id, name, is_dir, size, mime, created_at, updated_at,
    inherit_acl, hidden_without_access, sha256, thumb_state) AS (
    SELECT ` + storageColumns + ` FROM nodes n WHERE n.id = ?1
    UNION ALL
    SELECT ` + storageColumnsC + ` FROM down CROSS JOIN nodes c
    WHERE c.space_id = ?2 AND c.parent_id = down.id AND c.deleted_at IS NULL)
SELECT * FROM down`

// storageColumnsC are storageColumns read from the alias c.
var storageColumnsC = strings.ReplaceAll(storageColumns, "n.", "c.")

// storageQueuedSQL lists the live files of a space that wait for their hash.
const storageQueuedSQL = `SELECT j.node_id FROM hash_jobs j JOIN nodes n ON n.id = j.node_id
WHERE n.space_id = ? AND n.deleted_at IS NULL`

// storageTrashSQL is the trash of a space: bytes and files.
const storageTrashSQL = `SELECT coalesce(sum(size), 0), count(*) FROM nodes
WHERE space_id = ? AND is_dir = 0 AND deleted_at IS NOT NULL`

// readStorageRows reads rows until deadline; partial says it stopped there.
func (s *Server) readStorageRows(ctx context.Context, deadline time.Time, query string, args ...any) ([]storageRow, bool, error) {
	// The deadline also interrupts a statement that is slow to give its next
	// row: what was read so far is the partial answer.
	qctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	cut := func() bool { return qctx.Err() != nil && ctx.Err() == nil }
	var rows []storageRow
	res, err := s.db.QueryContext(qctx, query, args...)
	if err != nil {
		if cut() {
			return rows, true, nil
		}
		return nil, false, fmt.Errorf("read the nodes: %w", err)
	}
	defer func() { _ = res.Close() }() // read only: nothing to lose
	for k := 0; res.Next(); k++ {
		if k&63 == 0 && time.Now().After(deadline) {
			return rows, true, nil
		}
		var r storageRow
		err := res.Scan(&r.ID, &r.ParentID, &r.Name, &r.IsDir, &r.Size, &r.Mime, &r.CreatedAt,
			&r.UpdatedAt, &r.InheritACL, &r.Hidden, &r.SHA256, &r.ThumbState)
		if err != nil {
			if cut() {
				return rows, true, nil
			}
			return nil, false, fmt.Errorf("read a node: %w", err)
		}
		rows = append(rows, r)
	}
	if err := res.Err(); err != nil {
		if cut() {
			return rows, true, nil
		}
		return nil, false, fmt.Errorf("read the nodes: %w", err)
	}
	return rows, false, nil
}

// markQueued flags the rows that wait for their hash.
func (s *Server) markQueued(ctx context.Context, spaceID int64, rows []storageRow) error {
	res, err := s.db.QueryContext(ctx, storageQueuedSQL, spaceID)
	if err != nil {
		return fmt.Errorf("files to hash in space %d: %w", spaceID, err)
	}
	defer func() { _ = res.Close() }() // read only: nothing to lose
	queued := map[string]bool{}
	for res.Next() {
		var id string
		if err := res.Scan(&id); err != nil {
			return fmt.Errorf("files to hash in space %d: %w", spaceID, err)
		}
		queued[id] = true
	}
	if err := res.Err(); err != nil {
		return fmt.Errorf("files to hash in space %d: %w", spaceID, err)
	}
	for i := range rows {
		rows[i].Queued = queued[rows[i].ID]
	}
	return nil
}

// rowOf is a node as a storageRow.
func rowOf(n store.Node) storageRow {
	return storageRow{ID: n.ID, ParentID: n.ParentID.String, Name: n.Name, Mime: n.Mime, IsDir: n.IsDir,
		Size: n.Size, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt, InheritACL: n.InheritAcl,
		Hidden: n.HiddenWithoutAccess, SHA256: n.Sha256.String, ThumbState: n.ThumbState}
}

// nodeOfRow is a row as the node toNodeJSON reads.
func nodeOfRow(sp store.Space, r storageRow) store.Node {
	return store.Node{ID: r.ID, SpaceID: sp.ID, ParentID: sql.NullString{String: r.ParentID, Valid: r.ParentID != ""},
		Name: r.Name, IsDir: r.IsDir, Size: r.Size, Mime: r.Mime, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		ThumbState: r.ThumbState}
}

// storageItemOf is a reached row with what it holds.
func storageItemOf(t *storageTree, sp store.Space, i int32) storageItemJSON {
	return storageItemJSON{nodeJSON: toNodeJSON(nodeOfRow(sp, t.rows[i]), t.childCount[i]),
		TotalBytes: t.bytes[i], TotalFiles: t.files[i]}
}

// placedRows are reached rows with their place; paths keeps the path of
// each folder once.
func placedRows(t *storageTree, sp store.Space, ids []int32, paths map[int32][]pathItemJSON) []placedJSON {
	out := make([]placedJSON, len(ids))
	for k, i := range ids {
		p := t.parent[i]
		path, ok := paths[p]
		if !ok {
			path = []pathItemJSON{}
			if p >= 0 {
				for _, f := range append(t.pathOf(p), p) {
					path = append(path, pathItemJSON{ID: t.rows[f].ID, Name: t.rows[f].Name})
				}
			}
			paths[p] = path
		}
		out[k] = placedJSON{nodeJSON: toNodeJSON(nodeOfRow(sp, t.rows[i]), 0), SpaceName: sp.Name,
			SpaceKind: kindName(sp), Path: path}
	}
	return out
}

// ---- Memo ----

// storageKey names a kept answer: a space's pass (folder "") or a folder's.
type storageKey struct {
	user   int64
	space  int64
	folder string
}

type storageEntry struct {
	done chan struct{} // closed once val and err are set
	at   time.Time
	val  any
	err  error
}

func (e *storageEntry) finished() bool {
	select {
	case <-e.done:
		return true
	default:
		return false
	}
}

func (e *storageEntry) stale(now time.Time) bool {
	return e.finished() && (now.Sub(e.at) >= storageMemoTTL || now.Sub(e.at) < 0)
}

// storageMemo keeps the answers of the Storage page, by caller and space or
// folder. Concurrent calls for one key wait for the computation under way.
// At most storageRunningMax computations run at once, storageUserRunningMax
// of one caller. Its zero value is ready.
type storageMemo struct {
	// life ends the computations with the server (nil: never).
	life    *lifetime
	mu      sync.Mutex
	m       map[storageKey]*storageEntry
	running map[int64][]*storageEntry
	slots   chan struct{}
}

// wait returns the answer for key: kept, under way, or new from compute,
// which runs on its own goroutine with a context of its own (bounded by
// storageComputeTimeout). It returns ctx's error as soon as ctx is done.
func (m *storageMemo) wait(ctx context.Context, now time.Time, key storageKey, compute func(context.Context) (any, error)) (any, error) {
	for {
		e, busy := m.start(now, key, compute)
		if busy != nil {
			select {
			case <-busy.done:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if e.finished() {
			return e.val, e.err // a kept answer wins over a caller that is late
		}
		select {
		case <-e.done:
			return e.val, e.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// cached returns the answer kept for key when it is finished, fresh and
// whole; it never starts a computation nor waits for one.
func (m *storageMemo) cached(now time.Time, key storageKey) (any, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.m[key]
	if !ok || !e.finished() || e.stale(now) || e.err != nil {
		return nil, false
	}
	return e.val, true
}

func (m *storageMemo) start(now time.Time, key storageKey, compute func(context.Context) (any, error)) (e, busy *storageEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.m[key]; ok && !e.stale(now) {
		return e, nil
	}
	if running := m.running[key.user]; len(running) >= storageUserRunningMax {
		return nil, running[0]
	}
	if m.m == nil {
		m.m = map[storageKey]*storageEntry{}
		m.running = map[int64][]*storageEntry{}
		m.slots = make(chan struct{}, storageRunningMax)
	}
	if len(m.m) >= storageMemoMax {
		m.evict(now)
	}
	e = &storageEntry{done: make(chan struct{}), at: now}
	m.m[key] = e
	m.running[key.user] = append(m.running[key.user], e)
	// Counted from here, in the caller: a computation is never missed by
	// Close nor by a test that waits for the server to settle.
	life, leave, ok := m.life.enter()
	go m.run(key, e, compute, life, leave, ok)
	return e, nil
}

// evict drops the stale answers, then the oldest finished ones, until there
// is room for one more.
func (m *storageMemo) evict(now time.Time) {
	for k, e := range m.m {
		if e.stale(now) {
			delete(m.m, k)
		}
	}
	for len(m.m) >= storageMemoMax {
		var oldest storageKey
		var at *storageEntry
		for k, e := range m.m {
			if e.finished() && (at == nil || e.at.Before(at.at)) {
				oldest, at = k, e
			}
		}
		if at == nil {
			return // all under way: bounded by storageRunningMax and the users
		}
		delete(m.m, oldest)
	}
}

func (m *storageMemo) run(key storageKey, e *storageEntry, compute func(context.Context) (any, error), life context.Context, leave func(), ok bool) {
	// Counted until e is done and the memo is told, so that Close (and a
	// test that waits for the server to settle) sees it all.
	if ok {
		defer leave()
	}
	defer close(e.done)
	defer func() {
		if p := recover(); p != nil {
			e.err = fmt.Errorf("storage: panic: %v", p)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if e.err != nil && m.m[key] == e {
			delete(m.m, key)
		}
		left := slices.DeleteFunc(m.running[key.user], func(r *storageEntry) bool { return r == e })
		if len(left) == 0 {
			delete(m.running, key.user)
		} else {
			m.running[key.user] = left
		}
	}()
	if !ok {
		e.err = errServerClosed
		return
	}
	select {
	case m.slots <- struct{}{}:
	case <-life.Done():
		e.err = errServerClosed
		return
	}
	defer func() { <-m.slots }()
	ctx, cancel := context.WithTimeout(life, storageComputeTimeout)
	defer cancel()
	e.val, e.err = compute(ctx)
}

// forget drops every answer of user (a caller already waiting still gets
// its answer).
func (m *storageMemo) forget(user int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.m {
		if k.user == user {
			delete(m.m, k)
		}
	}
}

// ---- Queueing the files to hash ----

// storageQueueTimes is when the Storage page last queued the files of each
// space worth hashing; one entry per space. Its zero value is ready.
type storageQueueTimes struct {
	mu sync.Mutex
	at map[int64]time.Time
}

// due reports whether the files of space are to be queued at now (never, or
// storageQueueEvery ago), and if so counts it done.
func (q *storageQueueTimes) due(now time.Time, space int64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if last, ok := q.at[space]; ok && now.Sub(last) < storageQueueEvery && !now.Before(last) {
		return false
	}
	if q.at == nil {
		q.at = map[int64]time.Time{}
	}
	q.at[space] = now
	return true
}

// undo forgets a queueing that failed: the next computation tries again.
func (q *storageQueueTimes) undo(space int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.at, space)
}
