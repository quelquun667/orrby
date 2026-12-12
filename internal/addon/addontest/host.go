// Package addontest helps test addons and the code that runs them: Host is
// an in-memory addon.Host, and the sample package (built only with the
// build tag addontest) is an addon used by the registry tests and CI. None
// of it is shipped: only tests import it.
package addontest

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
)

// Host is an in-memory addon.Host. Fill the exported fields before Start;
// Go and Every run their function synchronously once (Every with no wait),
// so tests stay deterministic. It is safe for concurrent use once filled.
type Host struct {
	// AddonID is returned by ID.
	AddonID string
	// MaxTasks is how many tasks an account may have queued or running,
	// for Tasks().Room (0: 100, the core's cap). Enqueue does not check it.
	MaxTasks int
	// Database is returned by DB.
	Database *sql.DB
	// Accounts are the known accounts.
	Accounts map[addon.UserID]addon.Account
	// CallerID is the account Caller returns; 0 means no caller. Its
	// Session is "session-<id>" unless the account sets one.
	CallerID addon.UserID
	// Files are the known nodes, keyed by id.
	Files map[string]addon.Node
	// Content holds file contents, keyed by node id.
	Content map[string][]byte
	// Levels gives each account's access level per node id; a missing
	// entry is access.None.
	Levels map[addon.UserID]map[string]access.Level
	// Feed is the change feed, oldest first; Oldest is the first sequence
	// still kept (0 keeps everything).
	Feed   []addon.Change
	Oldest int64
	// Clock is returned by Now; the zero value means time.Now. A test that
	// moves it while a goroutine of the addon may call Now (a socket, a
	// loop) uses SetClock instead of writing the field.
	Clock time.Time
	// Log receives the Logger's output; nil discards it.
	Log io.Writer
	// Media is returned by Tools; nil gives a Tools service that is never
	// available.
	Media addon.Tools
	// Loopback answers APIFor (#279), as the core's api.Server.LoopbackFor
	// does; nil: APIFor fails with addon.ErrNoLoopback.
	Loopback func(r *http.Request) (http.RoundTripper, error)
	// Spooler answers Spool, as the core's api.Server.SpoolFile does; nil:
	// Spool fails with addon.ErrNoLoopback.
	Spooler func() (*os.File, error)
	// Dir answers Directory (#303); nil: Directory fails with
	// addon.ErrNoDirectory.
	Dir addon.Directory
	// CanFunc, when set, answers Can instead of Levels.
	CanFunc func(ctx context.Context, viewer addon.UserID, nodeID string, action access.Action) (bool, error)
	// Conversions is returned by Converter; nil gives a Converter that is
	// never available.
	Conversions addon.Converter
	// Past is returned by History; nil gives a History whose every method
	// answers ErrNoHistory.
	Past addon.History
	// CoreThumbnails holds the nodes that have thumbnails Orrby made
	// itself: PutThumbnails refuses them with ErrHasThumbnails.
	CoreThumbnails map[string]bool
	// FreeRoom, when set, is the free room RequireRoom sees, in bytes less
	// the margin: a write of more than that is refused with ErrDiskFull.
	// Nil means plenty of room.
	FreeRoom *int64
	// UnlinkErr, when set, is what UnlinkObjectIn returns without removing
	// anything: the addon must then keep the object whose delete it was
	// part of.
	UnlinkErr error
	// BlobQuota, when it has an entry for an account, is how many bytes
	// the objects of Blobs may take for it; no entry means no quota.
	BlobQuota map[addon.UserID]int64
	// BlobDeleteErr, when set, is what Blobs().Delete returns without
	// deleting anything.
	BlobDeleteErr error
	// CallerReadOnly makes Caller answer as for a request made with an API
	// token that may only read (#68): ByToken and ReadOnly set, IsAdmin
	// cleared, as the core's Caller does.
	CallerReadOnly bool
	// Sources is what CalendarSync returns (#68), whatever the addon's id:
	// the core gives them to caldav only (addon.CalendarSyncAllowed), the
	// test decides here. NewSyncSource builds an in-memory one.
	Sources []addon.SyncSource
	// Closed holds the accounts that may no longer use this component
	// (#78): SessionAlive answers false for them, and CalendarSyncFor no
	// source.
	Closed map[addon.UserID]bool
	// Generation is what SyncGeneration returns ("" gives "00000000");
	// SetGeneration changes it while the addon runs, as a restore does.
	// GenerationErr, when set, is returned instead.
	Generation    string
	GenerationErr error
	// Shares (1.9.0): Groups maps an account to its groups; GroupNames
	// names the groups that exist; DisabledAccounts are accounts turned
	// off; SharesRows are the shares kept, by object id; ShareJournal the
	// lines Set and ForgetIn wrote. NoShares makes Shares answer
	// addon.ErrNoShares even for calendar and reminders.
	Groups           map[addon.UserID][]int64
	GroupNames       map[int64]string
	DisabledAccounts map[addon.UserID]bool
	SharesRows       map[string]ShareRow
	// Admins are the accounts Reach serves (S9): any other caller gets
	// addon.ErrShareNotAdmin, as the core's rule does. MissingGroups are the
	// directory groups absent at the last sync (ShareView.DirectoryMissing).
	Admins        map[addon.UserID]bool
	MissingGroups map[int64]bool
	ShareJournal  []ShareLine
	NoShares      bool

	clockMu  sync.Mutex
	mu       sync.Mutex
	ended    map[string]bool
	blobs    map[string]fakeBlob
	saved    map[string]SavedFile
	savedAs  map[string]savedKey
	secrets  map[string]addon.Secret
	links    []fakeLink
	nextID   int64
	unlinked bool // UnlinkObjectIn wrote a row: settle reads the table
	thumbs   map[string][]addon.Thumbnail
	ran      []string
	every    map[string]func(ctx context.Context)
	onDelete func(key string)
	reserved map[addon.UserID]int64
	stopped  bool
	kinds    map[string]addon.TaskKind
	tasks    []*FakeTask
}

type fakeLink struct {
	id       int64
	objectID string
	nodeID   string
	by       addon.UserID
}

var _ addon.Host = (*Host)(nil)

// Stop makes every later call that starts work answer addon.ErrStopped.
func (h *Host) Stop() { h.mu.Lock(); h.stopped = true; h.mu.Unlock() }

// Ran returns the names given to Go and Every, in call order.
func (h *Host) Ran() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.ran...)
}

// Thumbnails returns what PutThumbnails stored for a node.
func (h *Host) Thumbnails(nodeID string) []addon.Thumbnail {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.thumbs[nodeID]
}

// ID returns AddonID.
func (h *Host) ID() string { return h.AddonID }

// DB returns Database.
func (h *Host) DB() *sql.DB { return h.Database }

// Caller returns the account CallerID names.
func (h *Host) Caller(context.Context) (addon.Account, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	a, ok := h.Accounts[h.CallerID]
	if a.Session == "" {
		a.Session = fmt.Sprintf("session-%d", h.CallerID)
	}
	if h.CallerReadOnly {
		a.ByToken, a.ReadOnly, a.IsAdmin = true, true, false
	}
	return a, ok && h.CallerID != 0
}

// SessionAlive is true while id is in Accounts, is not Closed, and session
// was not ended (EndSession, RemoveAccount).
func (h *Host) SessionAlive(_ context.Context, id addon.UserID, session string) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.Accounts[id]
	return ok && !h.Closed[id] && session != "" && !h.ended[session], nil
}

// APIFor calls Loopback.
func (h *Host) APIFor(r *http.Request) (http.RoundTripper, error) {
	if h.Loopback == nil {
		return nil, addon.ErrNoLoopback
	}
	return h.Loopback(r)
}

// ValidName applies the core's name rules (files.ValidateName, which an
// addon's test may not import): not empty, at most 255 bytes, not "." nor
// "..", valid UTF-8, no space at either end, no "/", no control or hidden
// format character (Unicode Cf, but the two joiners).
func (h *Host) ValidName(name string) bool {
	if name == "" || len(name) > 255 || name == "." || name == ".." ||
		!utf8.ValidString(name) || strings.TrimSpace(name) != name {
		return false
	}
	for _, r := range name {
		if r == '/' || unicode.IsControl(r) || (r != '\u200C' && r != '\u200D' && unicode.Is(unicode.Cf, r)) {
			return false
		}
	}
	return true
}

// Spool calls Spooler.
func (h *Host) Spool() (*os.File, error) {
	if h.Spooler == nil {
		return nil, addon.ErrNoLoopback
	}
	return h.Spooler()
}

// Directory returns Dir, or addon.ErrNoDirectory without one.
func (h *Host) Directory() (addon.Directory, error) {
	if h.Dir == nil {
		return nil, addon.ErrNoDirectory
	}
	return h.Dir, nil
}

// CalendarSync returns Sources (#68).
func (h *Host) CalendarSync() []addon.SyncSource {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.Sources)
}

// CalendarSyncFor returns Sources, only those of kinds when given, or none
// for an account in Closed (#78).
func (h *Host) CalendarSyncFor(_ context.Context, owner addon.UserID, kinds ...addon.SyncKind) ([]addon.SyncSource, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.Closed[owner] {
		return nil, nil
	}
	var out []addon.SyncSource
	for _, s := range h.Sources {
		if len(kinds) == 0 || slices.Contains(kinds, s.SyncKind()) {
			out = append(out, s)
		}
	}
	return out, nil
}

// SyncGeneration returns Generation, "00000000" when empty, or
// GenerationErr.
func (h *Host) SyncGeneration(context.Context) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.GenerationErr != nil {
		return "", h.GenerationErr
	}
	if h.Generation == "" {
		return "00000000", nil
	}
	return h.Generation, nil
}

// SetGeneration changes what SyncGeneration returns, as the restore of a
// server backup does, while the addon may be reading it.
func (h *Host) SetGeneration(g string) {
	h.mu.Lock()
	h.Generation = g
	h.mu.Unlock()
}

// SameOrigin is true when r's Origin is http(s) on r's Host, as the core
// decides without ORRBY_BASE_URL nor a trusted proxy.
func (h *Host) SameOrigin(r *http.Request) bool {
	u, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil &&
		u.Host != "" && strings.EqualFold(u.Host, r.Host)
}

// EndSession ends session, as a logout does.
func (h *Host) EndSession(session string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ended == nil {
		h.ended = map[string]bool{}
	}
	h.ended[session] = true
}

// RemoveAccount deletes the account id from Accounts, under the Host's
// lock (a socket may be checking it).
func (h *Host) RemoveAccount(id addon.UserID) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.Accounts, id)
}

// Account returns an account of Accounts.
func (h *Host) Account(_ context.Context, id addon.UserID) (addon.Account, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if a, ok := h.Accounts[id]; ok {
		return a, nil
	}
	return addon.Account{}, fmt.Errorf("account %d: %w", id, addon.ErrNotFound)
}

func (h *Host) level(viewer addon.UserID, nodeID string) access.Level {
	if _, ok := h.Files[nodeID]; !ok {
		return access.None
	}
	return h.Levels[viewer][nodeID]
}

// Can applies access.Allows to the level in Levels.
// CanFunc, when set, answers instead (a test reaching the real core).
func (h *Host) Can(ctx context.Context, viewer addon.UserID, nodeID string, action access.Action) (bool, error) {
	if h.CanFunc != nil {
		return h.CanFunc(ctx, viewer, nodeID, action)
	}
	return access.Allows(h.level(viewer, nodeID), action), nil
}

// Nodes returns the read-only lookups over Files.
func (h *Host) Nodes() addon.Nodes { return fakeNodes{h} }

// Changes returns entries of Feed after the cursor.
func (h *Host) Changes(_ context.Context, after int64, limit int) ([]addon.Change, error) {
	if h.Oldest > 0 && after+1 < h.Oldest {
		return nil, addon.ErrCursorExpired
	}
	var out []addon.Change
	for _, c := range h.Feed {
		if c.Seq > after && len(out) < limit {
			out = append(out, c)
		}
	}
	return out, nil
}

// LastChange returns the sequence of the last entry of Feed.
func (h *Host) LastChange(context.Context) (int64, error) {
	if len(h.Feed) == 0 {
		return 0, nil
	}
	return h.Feed[len(h.Feed)-1].Seq, nil
}

// Links returns in-memory links; UnlinkObjectIn follows its transaction.
func (h *Host) Links() addon.Links { return fakeLinks{h} }

// Secrets returns in-memory secrets, checked with addon.SecretName.
func (h *Host) Secrets() addon.Secrets { return fakeSecrets{h} }

// Go records name and runs fn at once, recovering a panic.
func (h *Host) Go(name string, fn func(ctx context.Context)) {
	h.mu.Lock()
	h.ran = append(h.ran, name)
	stopped := h.stopped
	h.mu.Unlock()
	if stopped {
		return
	}
	defer func() { _ = recover() }()
	fn(context.Background())
}

// Every records name and runs fn once, at once. Tick runs it again.
func (h *Host) Every(name string, _, _ time.Duration, fn func(ctx context.Context)) {
	h.mu.Lock()
	if h.every == nil {
		h.every = map[string]func(ctx context.Context){}
	}
	h.every[name] = fn
	h.mu.Unlock()
	h.Go(name, fn)
}

// Tick runs once more, at once, the function given to Every as name, as
// the core's loop would at its next interval; false when Every was never
// called with name. Nothing runs once Stop was called.
func (h *Host) Tick(name string) bool {
	h.mu.Lock()
	fn, ok := h.every[name]
	h.mu.Unlock()
	if ok {
		h.Go(name, fn)
	}
	return ok
}

// HeavySlot gives a slot at once.
func (h *Host) HeavySlot(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return func() {}, nil
}

// Tools returns Media, or a Tools service that is never available.
func (h *Host) Tools() addon.Tools {
	if h.Media == nil {
		return noTools{}
	}
	return h.Media
}

// RequireRoom refuses a write of more than FreeRoom bytes (ErrDiskFull),
// and a negative size as the core does: a write that shrinks has nothing to
// ask.
func (h *Host) RequireRoom(_ context.Context, size int64) error {
	if h.FreeRoom != nil && (size < 0 || size > *h.FreeRoom) {
		return addon.ErrDiskFull
	}
	return nil
}

// History returns Past, or a History whose every method answers
// ErrNoHistory.
func (h *Host) History() addon.History {
	if h.Past == nil {
		return noHistory{}
	}
	return h.Past
}

// ErrNoHistory is what the History of a Host without Past answers.
var ErrNoHistory = errors.New("addontest: no History given to the fake Host")

type noHistory struct{}

func (noHistory) Enable(context.Context, addon.HistorySettings) error { return ErrNoHistory }
func (noHistory) Disable(context.Context) error                       { return ErrNoHistory }
func (noHistory) Children(context.Context, addon.UserID, int64, string, time.Time) (addon.HistoryFolder, error) {
	return addon.HistoryFolder{}, ErrNoHistory
}
func (noHistory) Versions(context.Context, addon.UserID, string) (addon.VersionList, error) {
	return addon.VersionList{}, ErrNoHistory
}
func (noHistory) ServeVersion(http.ResponseWriter, *http.Request, addon.UserID, string, string, bool) error {
	return ErrNoHistory
}
func (noHistory) Activity(context.Context, addon.UserID, int64, string, time.Time, time.Time, int) (addon.HistoryActivity, error) {
	return addon.HistoryActivity{}, ErrNoHistory
}
func (noHistory) Restore(context.Context, addon.UserID, addon.RestoreRequest) (addon.RestoreResult, error) {
	return addon.RestoreResult{}, ErrNoHistory
}
func (noHistory) RestoreVersion(context.Context, addon.UserID, string, string) (addon.VersionRestoreResult, error) {
	return addon.VersionRestoreResult{}, ErrNoHistory
}
func (noHistory) Usage(context.Context, addon.UserID) (addon.HistoryUsage, error) {
	return addon.HistoryUsage{}, ErrNoHistory
}
func (noHistory) Counts(context.Context, addon.UserID, []string) (addon.HistoryCounts, error) {
	return addon.HistoryCounts{}, ErrNoHistory
}
func (noHistory) CountTrash(context.Context, addon.UserID) (addon.HistoryCounts, error) {
	return addon.HistoryCounts{}, ErrNoHistory
}
func (noHistory) CountAll(context.Context) (addon.HistoryCounts, error) {
	return addon.HistoryCounts{}, ErrNoHistory
}
func (noHistory) Erase(context.Context) error { return ErrNoHistory }

type noTools struct{}

func (noTools) Available(context.Context) bool { return false }

func (noTools) Probe(context.Context, string) (addon.Media, error) {
	return addon.Media{}, addon.ErrToolsUnavailable
}

func (noTools) Poster(context.Context, string, float64, int) ([]byte, string, error) {
	return nil, "", addon.ErrToolsUnavailable
}

// Version is the content version of a node of the fake, what a fake Tools
// returns in Media.Version and from Poster: its size, time and place (a
// move in a mounted space changes the version a Tools job reads).
func Version(n addon.Node) string {
	return fmt.Sprintf("%d|%d|%d|%s|%s", n.Size, n.Modified.UnixNano(), n.SpaceID, n.ParentID, n.Name)
}

// PutThumbnails stores thumbnails of a known node, as the Host does: a
// thumbnail whose Version is set and is not the node's (Version) is
// ErrNotFound, and nothing is kept.
func (h *Host) PutThumbnails(_ context.Context, nodeID string, thumbs []addon.Thumbnail) error {
	n, ok := h.Files[nodeID]
	if !ok {
		return addon.ErrNotFound
	}
	if h.CoreThumbnails[nodeID] {
		return fmt.Errorf("node %s: %w", nodeID, addon.ErrHasThumbnails)
	}
	for _, th := range thumbs {
		if th.Version != "" && th.Version != Version(n) {
			return fmt.Errorf("node %s changed: %w", nodeID, addon.ErrNotFound)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.thumbs == nil {
		h.thumbs = map[string][]addon.Thumbnail{}
	}
	h.thumbs[nodeID] = append([]addon.Thumbnail(nil), thumbs...)
	return nil
}

// Logger writes text lines to Log, tagged with the addon id.
func (h *Host) Logger() *slog.Logger {
	w := h.Log
	if w == nil {
		w = io.Discard
	}
	return slog.New(slog.NewTextHandler(w, nil)).With("addon", h.AddonID)
}

// SetClock sets Clock under a lock of its own, so a goroutine of the addon
// that calls Now at the same time does not race with the test.
func (h *Host) SetClock(t time.Time) {
	h.clockMu.Lock()
	h.Clock = t
	h.clockMu.Unlock()
}

// Now returns Clock, or the real time when Clock is zero. Its lock is not
// mu: Now is called with mu held (SaveAs).
func (h *Host) Now() time.Time {
	h.clockMu.Lock()
	c := h.Clock
	h.clockMu.Unlock()
	if c.IsZero() {
		return time.Now()
	}
	return c
}

type fakeNodes struct{ h *Host }

func (n fakeNodes) Get(_ context.Context, viewer addon.UserID, id string) (addon.Node, error) {
	if !access.Allows(n.h.level(viewer, id), access.List) {
		return addon.Node{}, addon.ErrNotFound
	}
	return n.h.Files[id], nil
}

func (n fakeNodes) Path(ctx context.Context, viewer addon.UserID, id string) (string, error) {
	node, err := n.Get(ctx, viewer, id)
	if err != nil {
		return "", err
	}
	path := "/" + node.Name
	for p := node.ParentID; p != ""; p = n.h.Files[p].ParentID {
		path = "/" + n.h.Files[p].Name + path
	}
	return path, nil
}

func (n fakeNodes) Stat(_ context.Context, id string) (addon.Node, error) {
	node, ok := n.h.Files[id]
	if !ok {
		return addon.Node{}, addon.ErrNotFound
	}
	return node, nil
}

// maxFiles bounds one page of Nodes.Files, as the Host does.
const maxFiles = 1000

// Files returns the live files of Files whose type starts with mimePrefix,
// after the id after, by id, limit of them (1 to maxFiles) as the Host.
func (n fakeNodes) Files(_ context.Context, mimePrefix, after string, limit int) ([]addon.Node, error) {
	limit = min(max(limit, 1), maxFiles)
	var out []addon.Node
	for _, node := range n.h.Files {
		if !node.IsDir && !node.Trashed && node.ID > after && strings.HasPrefix(node.MIME, mimePrefix) {
			out = append(out, node)
		}
	}
	slices.SortFunc(out, func(a, b addon.Node) int { return strings.Compare(a.ID, b.ID) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

type nopCloser struct{ *bytes.Reader }

func (nopCloser) Close() error { return nil }

func (n fakeNodes) Open(_ context.Context, id string) (io.ReadSeekCloser, error) {
	data, ok := n.h.Content[id]
	if !ok {
		return nil, addon.ErrNotFound
	}
	return nopCloser{bytes.NewReader(data)}, nil
}

type fakeLinks struct{ h *Host }

func (l fakeLinks) Link(ctx context.Context, by addon.UserID, objectID, nodeID string) error {
	if !access.Allows(l.h.level(by, nodeID), access.View) {
		return addon.ErrNotFound
	}
	if err := l.settle(ctx); err != nil {
		return err
	}
	l.h.mu.Lock()
	defer l.h.mu.Unlock()
	for _, k := range l.h.links {
		if k.objectID == objectID && k.nodeID == nodeID {
			return nil
		}
	}
	l.h.nextID++
	l.h.links = append(l.h.links, fakeLink{l.h.nextID, objectID, nodeID, by})
	return nil
}

func (l fakeLinks) Unlink(ctx context.Context, objectID string, linkID int64) error {
	if err := l.settle(ctx); err != nil {
		return err
	}
	l.h.mu.Lock()
	defer l.h.mu.Unlock()
	l.h.links = filterLinks(l.h.links, func(k fakeLink) bool { return k.id != linkID || k.objectID != objectID })
	return nil
}

// UnlinkObjectIn writes the object's id in a table of the addon's database
// (addontest_unlinked), by tx: the links go when tx commits and stay when it
// rolls back, as the core's do. settle applies the committed rows before the
// links are next used, outside any transaction. A test that reads the links
// while tx is open and the database has one connection waits for it.
func (l fakeLinks) UnlinkObjectIn(ctx context.Context, tx *sql.Tx, objectID string) error {
	if l.h.UnlinkErr != nil {
		return l.h.UnlinkErr
	}
	if tx == nil {
		return l.UnlinkObject(ctx, objectID)
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS addontest_unlinked (object_id TEXT NOT NULL)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO addontest_unlinked (object_id) VALUES (?)`, objectID); err != nil {
		return err
	}
	l.h.mu.Lock()
	l.h.unlinked = true
	l.h.mu.Unlock()
	return nil
}

// settle removes the links of the objects UnlinkObjectIn unlinked in a
// transaction that committed. The mark is cleared before the table is read:
// an UnlinkObjectIn that commits later sets it again.
func (l fakeLinks) settle(ctx context.Context) error {
	l.h.mu.Lock()
	pending := l.h.unlinked
	l.h.unlinked = false
	l.h.mu.Unlock()
	if !pending {
		return nil
	}
	rows, err := l.h.Database.QueryContext(ctx, `SELECT object_id FROM addontest_unlinked`)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil // every transaction that wrote it rolled back
		}
		return err
	}
	gone := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		gone[id] = true
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if len(gone) == 0 {
		return nil
	}
	if _, err := l.h.Database.ExecContext(ctx, `DELETE FROM addontest_unlinked`); err != nil {
		return err
	}
	l.h.mu.Lock()
	defer l.h.mu.Unlock()
	l.h.links = filterLinks(l.h.links, func(k fakeLink) bool { return !gone[k.objectID] })
	return nil
}

func (l fakeLinks) UnlinkObject(ctx context.Context, objectID string) error {
	if err := l.settle(ctx); err != nil {
		return err
	}
	l.h.mu.Lock()
	defer l.h.mu.Unlock()
	l.h.links = filterLinks(l.h.links, func(k fakeLink) bool { return k.objectID != objectID })
	return nil
}

func filterLinks(in []fakeLink, keep func(fakeLink) bool) []fakeLink {
	out := in[:0]
	for _, k := range in {
		if keep(k) {
			out = append(out, k)
		}
	}
	return out
}

func (l fakeLinks) OfObject(ctx context.Context, viewer addon.UserID, objectID string) ([]addon.LinkedNode, error) {
	if err := l.settle(ctx); err != nil {
		return nil, err
	}
	l.h.mu.Lock()
	links := append([]fakeLink(nil), l.h.links...)
	l.h.mu.Unlock()
	var out []addon.LinkedNode
	for _, k := range links {
		if k.objectID != objectID {
			continue
		}
		ln := addon.LinkedNode{LinkID: k.id, State: addon.LinkUnavailable}
		if node, ok := l.h.Files[k.nodeID]; ok && access.Allows(l.h.level(viewer, k.nodeID), access.View) {
			ln.State, ln.NodeID, ln.Name, ln.IsDir = addon.LinkLive, node.ID, node.Name, node.IsDir
			if node.Trashed {
				ln.State = addon.LinkTrashed
			}
			ln.Path, _ = fakeNodes(l).Path(context.Background(), viewer, k.nodeID)
		}
		out = append(out, ln)
	}
	return out, nil
}

func (l fakeLinks) OfObjects(ctx context.Context, viewer addon.UserID, objectIDs []string) (map[string][]addon.LinkedNode, error) {
	out := make(map[string][]addon.LinkedNode, len(objectIDs))
	for _, id := range objectIDs {
		nodes, err := l.OfObject(ctx, viewer, id)
		if err != nil {
			return nil, err
		}
		out[id] = nodes
	}
	return out, nil
}

func (l fakeLinks) OfNode(ctx context.Context, viewer addon.UserID, nodeID string) ([]string, error) {
	if !access.Allows(l.h.level(viewer, nodeID), access.View) {
		return nil, addon.ErrNotFound
	}
	if err := l.settle(ctx); err != nil {
		return nil, err
	}
	l.h.mu.Lock()
	defer l.h.mu.Unlock()
	var out []string
	for _, k := range l.h.links {
		if k.nodeID == nodeID {
			out = append(out, k.objectID)
		}
	}
	return out, nil
}

type fakeSecrets struct{ h *Host }

func (s fakeSecrets) Get(_ context.Context, field string) (addon.Secret, error) {
	name, err := addon.SecretName(s.h.AddonID, field)
	if err != nil {
		return addon.Secret{}, err
	}
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	v, ok := s.h.secrets[name]
	if !ok {
		return addon.Secret{}, addon.ErrNotFound
	}
	return v, nil
}

func (s fakeSecrets) Put(_ context.Context, field string, value addon.Secret) error {
	name, err := addon.SecretName(s.h.AddonID, field)
	if err != nil {
		return err
	}
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	if s.h.secrets == nil {
		s.h.secrets = map[string]addon.Secret{}
	}
	s.h.secrets[name] = value
	return nil
}

func (s fakeSecrets) Delete(_ context.Context, field string) error {
	name, err := addon.SecretName(s.h.AddonID, field)
	if err != nil {
		return err
	}
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	delete(s.h.secrets, name)
	return nil
}
