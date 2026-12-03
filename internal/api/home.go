package api

// The home page (phase 5): GET /home answers what its blocks show in one
// call, the first page a person opens (HomeResponse in
// web/src/lib/api/types.ts).

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/quota"
	"github.com/quelquun667/orrby/internal/storage"
)

const (
	// homeRecentDefault and homeRecentMax bound ?recent=.
	homeRecentDefault = 8
	homeRecentMax     = 50
	// recentPage is how many candidates one query of a space reads.
	recentPage = 100
	// recentScanMax is how many candidates of one space are judged at most:
	// a space whose newest files are all out of the caller's sight costs at
	// most this many rows, and shows nothing older.
	recentScanMax = 2000
)

// ---- The route ----

type diskJSON struct {
	TotalBytes int64 `json:"totalBytes"`
	FreeBytes  int64 `json:"freeBytes"`
}

type homeUsageJSON struct {
	Categories     []categoryUsageJSON `json:"categories"`
	UsedBytes      int64               `json:"usedBytes"`
	QuotaBytes     *int64              `json:"quotaBytes"`
	EffectiveQuota *effectiveQuotaJSON `json:"effectiveQuota,omitempty"`
}

type homeSpaceJSON struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	// UsedBytes is null when the caller reaches only part of the space and
	// the total of what they reach is not known (spaceused.go).
	UsedBytes *int64 `json:"usedBytes"`
}

type recentJSON struct {
	nodeJSON
	SpaceName string         `json:"spaceName"`
	SpaceKind string         `json:"spaceKind"`
	Path      []pathItemJSON `json:"path"`
}

type homeResponse struct {
	Audience string          `json:"audience"`
	Usage    homeUsageJSON   `json:"usage"`
	Disk     *diskJSON       `json:"disk"`
	Spaces   []homeSpaceJSON `json:"spaces"`
	Recent   []recentJSON    `json:"recent"`
	// Layout is the account's home layout (home_layout.go): the one it
	// saved, or the default of the audience.
	Layout homeLayoutJSON `json:"layout"`
}

// homeDiskShown reports whether a caller sees the server's disk on the home
// page (owner's decision, 16/11/2026): an account with a quota sees its quota only, not
// how much room the server has left ("there is room, raise my quota"),
// unless the admin setting homeDiskForQuotaUsers is on. An admin, or an
// account without a quota, always sees it.
func homeDiskShown(isAdmin, hasQuota, forQuotaUsers bool) bool {
	return isAdmin || !hasQuota || forQuotaUsers
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	limit := homeRecentDefault
	if v := r.URL.Query().Get("recent"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > homeRecentMax {
			writeError(w, http.StatusBadRequest, "bad_request", "recent must be a number from 0 to 50.")
			return
		}
		limit = n
	}
	u := currentSession(r).user
	forQuotaUsers, err := s.homeDiskForQuotaUsers(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// The effective quota (#274): the person's, their groups', or the
	// server's default.
	eff, err := quota.ForUser(r.Context(), s.q, u)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	showDisk := homeDiskShown(u.IsAdmin, eff.Limit != nil, forQuotaUsers)
	// What the answer depends on besides the files is in the key: a change
	// of the setting, the quota or the admin flag is seen at once.
	key := homeKey{user: u.ID, limit: limit, admin: u.IsAdmin, quota: effectiveKey(eff), disk: showDisk}
	timeout := cmp.Or(s.homeTimeout, homeComputeTimeout)
	resp, err := s.homeMemo.wait(r.Context(), s.now(), key, func() (homeResponse, error) {
		// Callers waiting on this computation share it: one leaving does
		// not cancel it for the others, but it never runs past timeout.
		// It ends with the server too (Close).
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), timeout)
		defer cancel()
		defer context.AfterFunc(s.life.ctx, cancel)()
		return s.homeOf(ctx, u, limit, showDisk)
	})
	if err != nil {
		if r.Context().Err() != nil {
			return // the caller left: nobody reads the answer
		}
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// homeMemoTTL is how long an answer of GET /home is kept for its user: a
// reload or a second tab within it costs nothing, and a file added meanwhile
// shows at most this late. A user's deletion, a star and a saved layout
// drop that user's answers (forget); the memo is short, and what is not in
// its key (access entries, group memberships) shows at most this late too.
const homeMemoTTL = 2 * time.Second

// homeMemoMax is how many answers the memo keeps before it drops the stale
// ones.
const homeMemoMax = 1024

// homeComputeTimeout bounds one computation of GET /home: a database that
// hangs gives an error, not a goroutine that never ends.
const homeComputeTimeout = 10 * time.Second

type homeKey struct {
	user  int64
	limit int
	// What the answer depends on besides the files and access: the admin
	// flag, the quota, and whether the disk is shown (homeDiskShown).
	admin bool
	quota string // effectiveKey
	disk  bool
}

// effectiveKey is an effective quota as a comparable value.
func effectiveKey(e quota.Effective) string {
	limit := "none"
	if e.Limit != nil {
		limit = strconv.FormatInt(*e.Limit, 10)
	}
	return fmt.Sprintf("%s/%s/%d/%d/%s", limit, e.Source, e.GroupID, e.AlertPercent, e.Mode)
}

type homeMemoEntry struct {
	done chan struct{} // closed once resp and err are set
	at   time.Time     // when the computation started
	resp homeResponse
	err  error
}

func (e *homeMemoEntry) finished() bool {
	select {
	case <-e.done:
		return true
	default:
		return false
	}
}

// homeMemo keeps the answers of GET /home a short while, by key. Concurrent
// calls for one key wait for the computation under way instead of starting
// their own, however long it takes, so one key costs one computation at a
// time. Its zero value is ready.
type homeMemo struct {
	// life ends the computations with the server (nil: never).
	life *lifetime
	mu   sync.Mutex
	m    map[homeKey]*homeMemoEntry
	// running is each user's computations under way, kept in m or
	// forgotten: a user starts at most homeUserRunningMax at a time.
	running map[int64][]*homeMemoEntry
}

// homeUserRunningMax bounds one user's computations under way: one per key
// would let a user asking ?recent=0 to 50 in turn, leaving each at once,
// run 51 on a slow database. A caller over it waits for one to end.
const homeUserRunningMax = 2

// get is wait with a context that is never done.
func (m *homeMemo) get(now time.Time, key homeKey, compute func() (homeResponse, error)) (homeResponse, error) {
	return m.wait(context.Background(), now, key, compute)
}

// wait returns the answer for key: the one under way, the one computed less
// than homeMemoTTL before now, or a new one from compute, which runs on its
// own goroutine. It returns ctx's error as soon as ctx is done, leaving the
// computation to the others. An error is handed to the callers waiting on
// it, and not kept.
func (m *homeMemo) wait(ctx context.Context, now time.Time, key homeKey, compute func() (homeResponse, error)) (homeResponse, error) {
	for {
		e, busy := m.start(now, key, compute)
		if busy != nil {
			select {
			case <-busy.done:
				continue // one of the user's computations ended: try again
			case <-ctx.Done():
				return homeResponse{}, ctx.Err()
			}
		}
		select {
		case <-e.done:
			return e.resp, e.err
		case <-ctx.Done():
			return homeResponse{}, ctx.Err()
		}
	}
}

// start returns the entry of key, kept or new, or, when a new one is needed
// and its user has homeUserRunningMax under way, one of these to wait for.
func (m *homeMemo) start(now time.Time, key homeKey, compute func() (homeResponse, error)) (e, busy *homeMemoEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.m[key]
	if !ok || (e.finished() && (now.Sub(e.at) >= homeMemoTTL || now.Sub(e.at) < 0)) {
		if running := m.running[key.user]; len(running) >= homeUserRunningMax {
			return nil, running[0]
		}
		if m.m == nil {
			m.m = map[homeKey]*homeMemoEntry{}
		}
		if len(m.m) >= homeMemoMax {
			for k, old := range m.m {
				if old.finished() && (now.Sub(old.at) >= homeMemoTTL || now.Sub(old.at) < 0) {
					delete(m.m, k)
				}
			}
		}
		e = &homeMemoEntry{done: make(chan struct{}), at: now}
		m.m[key] = e
		if m.running == nil {
			m.running = map[int64][]*homeMemoEntry{}
		}
		m.running[key.user] = append(m.running[key.user], e)
		// Counted from here, in the caller: a computation is never missed
		// by Close nor by a test that waits for the server to settle.
		_, leave, ok := m.life.enter()
		go m.run(key, e, compute, leave, ok)
	}
	return e, nil
}

// run computes e; a failed (or panicking) computation leaves the memo
// before anyone is told.
func (m *homeMemo) run(key homeKey, e *homeMemoEntry, compute func() (homeResponse, error), leave func(), ok bool) {
	// Counted until e is done and the memo is told, so that Close (and a
	// test that waits for the server to settle) sees it all.
	if ok {
		defer leave()
	}
	defer close(e.done)
	defer func() {
		if p := recover(); p != nil {
			e.err = fmt.Errorf("home: panic: %v", p)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if e.err != nil && m.m[key] == e {
			delete(m.m, key)
		}
		left := slices.DeleteFunc(m.running[key.user], func(r *homeMemoEntry) bool { return r == e })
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
	e.resp, e.err = compute()
}

// forget drops every answer of user, kept or under way (a caller already
// waiting still gets its answer).
func (m *homeMemo) forget(user int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.m {
		if k.user == user {
			delete(m.m, k)
		}
	}
}

// homeOf computes GET /home for u; showDisk is homeDiskShown's answer.
func (s *Server) homeOf(ctx context.Context, u store.User, limit int, showDisk bool) (homeResponse, error) {
	resp := homeResponse{Audience: "personal", Spaces: []homeSpaceJSON{}, Recent: []recentJSON{}}
	audience, err := s.setting(ctx, "audience", "personal")
	if err != nil {
		return resp, err
	}
	if audience == "team" {
		resp.Audience = audience
	}
	if resp.Layout, err = s.homeLayoutOf(ctx, u.ID, resp.Audience); err != nil {
		return resp, err
	}
	p, err := personOf(ctx, s.q, u)
	if err != nil {
		return resp, err
	}
	all, err := s.q.ListSpaces(ctx)
	if err != nil {
		return resp, fmt.Errorf("list spaces: %w", err)
	}

	// The quota counts the personal space, trash included (UsedBytes).
	var rows []usageRow
	for _, sp := range all {
		if sp.OwnerID.Valid && sp.OwnerID.Int64 == u.ID {
			got, err := s.q.SpaceUsageByType(ctx, sp.ID)
			if err != nil {
				return resp, fmt.Errorf("usage of space %d: %w", sp.ID, err)
			}
			for _, g := range got {
				rows = append(rows, usageRow{Mime: g.Mime, Trashed: g.Trashed != 0, Bytes: g.Bytes, Files: g.Files})
				resp.Usage.UsedBytes += g.Bytes
			}
		}
	}
	resp.Usage.Categories = usageByCategory(rows)
	st, err := quota.Load(ctx, s.q, quota.Subject{UserID: u.ID})
	if err != nil {
		return resp, err
	}
	resp.Usage.QuotaBytes = st.Limit
	resp.Usage.EffectiveQuota = toEffectiveQuotaJSON(st.Effective, st.Used)
	if showDisk {
		if resp.Disk, err = s.homeDisk(ctx); err != nil {
			return resp, err
		}
	}

	until := s.usedBytesUntil()
	for _, sp := range orderSpaces(all, u.ID) {
		if spaceKind(sp) == access.Personal {
			continue
		}
		level, err := rootLevel(ctx, s.q, p, sp)
		if err != nil {
			return resp, err
		}
		// Listed when the root or a folder below it is open to them (#321).
		listed, err := s.spaceListed(ctx, p, sp, level)
		if err != nil {
			return resp, err
		}
		if !listed {
			continue
		}
		used, err := s.spaceUsed(ctx, p, sp, level, until)
		if err != nil {
			return resp, err
		}
		resp.Spaces = append(resp.Spaces, homeSpaceJSON{ID: sp.ID, Name: sp.Name, Kind: kindName(sp), UsedBytes: used})
	}

	if limit > 0 {
		if resp.Recent, err = s.recentFiles(ctx, p, all, limit); err != nil {
			return resp, err
		}
	}
	return resp, nil
}

// homeDisk is the disk the managed files are kept on, or nil on S3 or when
// it cannot be read in time.
func (s *Server) homeDisk(ctx context.Context) (*diskJSON, error) {
	backend, err := s.setting(ctx, storage.SettingKind, storage.KindLocal)
	if err != nil || backend != storage.KindLocal || s.dataDir == "" {
		return nil, err
	}
	total, free, err := s.statDisk(ctx)
	if err != nil {
		s.logger.WarnContext(ctx, "home: disk usage", "error", err.Error())
		return nil, nil //nolint:nilnil // the block shows no disk
	}
	d := roundDisk(total, free)
	return &d, nil
}

// homeDiskTimeout is how long the home page waits for statfs: a data
// folder on a network share that no longer answers shows no disk.
const homeDiskTimeout = 2 * time.Second

// errDiskSlow is statfs taking longer than the wait.
var errDiskSlow = errors.New("statfs did not answer in time")

// diskProbe runs one statfs at a time on its own goroutine: one that never
// returns (a hung network share) holds one goroutine, not one per request.
type diskProbe struct {
	mu   sync.Mutex
	call *diskCall // the statfs under way, nil when none
}

type diskCall struct {
	done        chan struct{} // closed once total, free and err are set
	started     time.Time     // when the statfs began
	total, free uint64
	err         error
}

// statDisk measures the data folder's disk, joining the statfs under way if
// any, and gives up after the server's disk timeout or when ctx is done.
func (s *Server) statDisk(ctx context.Context) (total, free uint64, err error) {
	s.diskProbe.mu.Lock()
	c := s.diskProbe.call
	if c == nil {
		c = &diskCall{done: make(chan struct{}), started: time.Now()}
		s.diskProbe.call = c
		stat, dir := s.diskStats, s.dataDir
		if stat == nil {
			stat = statfsDisk
		}
		go func() {
			defer close(c.done)
			c.total, c.free, c.err = stat(dir)
			s.diskProbe.mu.Lock()
			s.diskProbe.call = nil
			s.diskProbe.mu.Unlock()
		}()
	}
	s.diskProbe.mu.Unlock()
	timeout := cmp.Or(s.diskTimeout, homeDiskTimeout)
	if time.Since(c.started) >= timeout && !c.finished() {
		// A statfs already late (a network share that stopped answering):
		// waiting again would add the timeout to every home page.
		return 0, 0, errDiskSlow
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-c.done:
		return c.total, c.free, c.err
	case <-t.C:
		return 0, 0, errDiskSlow
	case <-ctx.Done():
		return 0, 0, ctx.Err()
	}
}

func (c *diskCall) finished() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// gib is the step the disk is shown in.
const gib = 1 << 30

// roundDisk rounds the disk's size to the nearest GiB and its free space
// down to a GiB, for everyone: in bytes, the free space would let any user
// follow what the others store.
func roundDisk(total, free uint64) diskJSON {
	total, free = min(total, math.MaxInt64), min(free, math.MaxInt64)
	t := total / gib * gib
	if total%gib >= gib/2 {
		t += gib
	}
	return diskJSON{TotalBytes: clampInt64(t), FreeBytes: clampInt64(free / gib * gib)}
}

func statfsDisk(path string) (total, free uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, fmt.Errorf("statfs %s: %w", path, err)
	}
	bs := uint64(st.Bsize) //nolint:gosec // G115: a block size is positive
	return st.Blocks * bs, st.Bavail * bs, nil
}

func clampInt64(v uint64) int64 {
	if v > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(v)
}

// recentItem is a file found for Recents.
type recentItem struct {
	Node  store.Node
	Space store.Space
	Path  []store.Node
	At    int64
}

// recentFiles returns the newest files the person may see, across their
// spaces, newest first: the limit newest of each space, merged.
func (s *Server) recentFiles(ctx context.Context, p access.Person, all []store.Space, limit int) ([]recentJSON, error) {
	found, err := s.recentItems(ctx, p, all, limit, firstRecent)
	if err != nil {
		return nil, err
	}
	out, err := recentView(ctx, s.q, p.UserID, found)
	if err != nil {
		return nil, err
	}
	return out, s.markLinkedRecent(ctx, p.UserID, out)
}

// recentItems returns the limit newest files the person may see across
// their spaces that come after the cursor before, newest first: the limit
// newest of each space after it, merged. Files are ordered by their recent
// time then their id, both descending, so pages never overlap.
func (s *Server) recentItems(ctx context.Context, p access.Person, all []store.Space, limit int, before recentCursor) ([]recentItem, error) {
	var found []recentItem
	for _, sp := range all {
		j, ok, err := s.reachJudge(ctx, p, sp)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		got, err := recentInSpace(ctx, s.q, sp, j, limit, before)
		if err != nil {
			return nil, err
		}
		found = append(found, got...)
	}
	slices.SortStableFunc(found, func(a, b recentItem) int {
		if c := cmp.Compare(b.At, a.At); c != 0 {
			return c
		}
		return strings.Compare(b.Node.ID, a.Node.ID)
	})
	if len(found) > limit {
		found = found[:limit]
	}
	return found, nil
}

// recentView converts recent files for user, with their stars.
func recentView(ctx context.Context, q *store.Queries, user int64, found []recentItem) ([]recentJSON, error) {
	out := make([]recentJSON, len(found))
	marks := make([]*nodeJSON, len(found))
	for i, it := range found {
		nj := toNodeJSON(it.Node, 0)
		nj.ModifiedAt = isoTime(it.At)
		out[i] = recentJSON{nodeJSON: nj, SpaceName: it.Space.Name, SpaceKind: kindName(it.Space), Path: pathJSON(it.Path)}
		marks[i] = &out[i].nodeJSON
	}
	if err := markNodes(ctx, q, user, marks); err != nil {
		return nil, err
	}
	return out, nil
}

// recentCursor is a place in the recent files: the files after it are
// older, or as old with a smaller id.
type recentCursor struct {
	At int64
	ID string
}

// firstRecent is the cursor before the first page.
var firstRecent = recentCursor{At: math.MaxInt64}

// recentInSpace pages through a space's files after the cursor before,
// newest first, and keeps the first limit ones the caller reaches
// (spaceReach).
func recentInSpace(ctx context.Context, q *store.Queries, sp store.Space, j recentJudge, limit int, before recentCursor) ([]recentItem, error) {
	reach, err := newSpaceReach(ctx, q, sp, j)
	if err != nil {
		return nil, err
	}
	var out []recentItem
	params := store.ListRecentFilesParams{SpaceID: sp.ID, BeforeAt: sql.NullInt64{Int64: before.At, Valid: true}, BeforeID: before.ID, PageSize: recentPage}
	for scanned := 0; scanned < recentScanMax; {
		rows, err := q.ListRecentFiles(ctx, params)
		if err != nil {
			return nil, fmt.Errorf("recent files of space %d: %w", sp.ID, err)
		}
		nodes := make([]store.Node, len(rows))
		at := make(map[string]int64, len(rows))
		for i, row := range rows {
			nodes[i] = row.Node
			at[row.Node.ID] = row.RecentAt
		}
		scanned += len(rows)
		reached, err := reach.Reach(ctx, nodes)
		if err != nil {
			return nil, err
		}
		for _, r := range reached {
			out = append(out, recentItem{Node: r.Node, Space: sp, Path: r.Path, At: at[r.Node.ID]})
			if len(out) == limit {
				return out, nil
			}
		}
		if len(rows) < recentPage {
			break
		}
		last := rows[len(rows)-1]
		params.BeforeAt.Int64, params.BeforeID = last.RecentAt, last.Node.ID
	}
	return out, nil
}
