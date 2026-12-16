package addonhost

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/files"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/tools"
)

// maxChanges bounds one page of Host.Changes.
const maxChanges = 1000

// errNotYet answers the parts of the Host whose core side is missing: a
// core without the media methods (registry tests) stores no thumbnail.
var errNotYet = errors.New("addon host: not available in this version")

// mediaCore is what Host.Tools and Host.PutThumbnails need of the API server
// (*api.Server): the Tools jobs on a file, and the thumbnails an addon makes.
// A Core without them (tests) has a Tools service that is never available.
type mediaCore interface {
	ToolsAvailable(ctx context.Context) bool
	ProbeMedia(ctx context.Context, nodeID string) (tools.Probe, string, error)
	MediaPoster(ctx context.Context, nodeID string, o tools.PosterOptions) ([]byte, string, error)
	PutAddonThumbnails(ctx context.Context, addonID, nodeID string, thumbs []api.AddonThumbnail) error
}

// maxFiles bounds one page of Nodes.Files.
const maxFiles = 1000

// host is the addon.Host of one started addon.
type host struct {
	r      *Registry
	id     string
	group  *scheduler.Group
	logger *slog.Logger
	// loopback: the addon is granted Host.APIFor (#279), set from its
	// manifest before Start.
	loopback bool
	// directory: the addon is granted Host.Directory (#303), and dirOp
	// what it may do there; both set from its manifest before Start.
	directory bool
	dirOp     func(addon.DirectoryOp) bool
	// calsync: the addon is granted Host.CalendarSync (#68).
	calsync bool
	// shares: the addon is granted Host.Shares (1.9.0).
	shares bool
	// stopped is set when the addon is stopped or put in error: the Host
	// then answers ErrStopped and starts no task.
	stopped atomic.Bool

	// kinds are the task kinds the addon registered, and dropped is set
	// once its stop took them off the queue (both under kmu).
	kmu     sync.Mutex
	kinds   []string
	dropped bool
}

var _ addon.Host = (*host)(nil)

func newHost(r *Registry, id string, g *scheduler.Group) *host {
	return &host{r: r, id: id, group: g, logger: r.logger.With("addon", id)}
}

func (h *host) live() error {
	if h.stopped.Load() {
		return addon.ErrStopped
	}
	return nil
}

func (h *host) ID() string { return h.id }

func (h *host) DB() *sql.DB { return h.r.db }

func accountOf(u store.User) addon.Account {
	// Language: the account's preferences come with v0.2's second schema
	// wave (#132); until then the web app's choice is not on the server.
	return addon.Account{ID: addon.UserID(u.ID), Username: u.Username, IsAdmin: u.IsAdmin}
}

func (h *host) Caller(ctx context.Context) (addon.Account, bool) {
	u, ok := api.RequestUser(ctx)
	if !ok || h.stopped.Load() {
		return addon.Account{}, false
	}
	a := accountOf(u)
	a.Session = hex.EncodeToString(api.RequestSession(ctx))
	a.ByToken = api.RequestIsTokenOf(ctx, u.ID)
	a.ReadOnly = api.RequestTokenReadOnly(ctx, u.ID)
	return a, true
}

// SessionAlive reads the session again: alive while it has not expired,
// belongs to account id, that account is enabled, and it may still use this
// addon (#78: the rule read at each call, so a socket closed to it ends at
// its next check). A deleted account's sessions go with it (ON DELETE
// CASCADE), so an id given to a new account never finds the old session.
func (h *host) SessionAlive(ctx context.Context, id addon.UserID, session string) (bool, error) {
	if err := h.live(); err != nil {
		return false, err
	}
	hash, err := hex.DecodeString(session)
	if err != nil || len(hash) == 0 {
		return false, nil
	}
	sess, err := h.r.q.GetSessionByTokenHash(ctx, store.GetSessionByTokenHashParams{TokenHash: hash, Now: h.r.now().Unix()})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("session of account %d: %w", id, err)
	}
	if sess.UserID != int64(id) {
		return false, nil
	}
	u, err := h.r.q.GetUserByID(ctx, sess.UserID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("account %d: %w", id, err)
	}
	if u.Disabled {
		return false, nil
	}
	return h.r.addonAllowed(ctx, sess.UserID, h.id)
}

// loopbackCore is what Host.APIFor needs of the API server (*api.Server):
// its loopback bound to a request (#279).
type loopbackCore interface {
	LoopbackFor(r *http.Request) (http.RoundTripper, error)
}

// APIFor is the core's loopback bound to r (api.Server.LoopbackFor), for an
// addon granted it (addon.LoopbackAllowed, read from its manifest before it
// started); any other addon gets addon.ErrNoLoopback, whatever r is. A core
// without a loopback gives addon.ErrNoAPI.
func (h *host) APIFor(r *http.Request) (http.RoundTripper, error) {
	if !h.loopback {
		return nil, addon.ErrNoLoopback
	}
	if err := h.live(); err != nil {
		return nil, err
	}
	lc, ok := h.r.core.(loopbackCore)
	if !ok {
		return nil, addon.ErrNoAPI
	}
	return lc.LoopbackFor(r)
}

// spoolCore is what Host.Spool needs of the API server (*api.Server).
type spoolCore interface {
	SpoolFile() (*os.File, error)
}

// ValidName is files.ValidateName: "" means the core accepts the name.
func (h *host) ValidName(name string) bool { return files.ValidateName(name) == "" }

// Spool is the core's spool file (api.Server.SpoolFile), for every addon:
// WebDAV keeps a PUT sent in chunks there, and an import (Calendar,
// Reminders, Notes) the file it reads, never in memory nor in os.TempDir.
// The addon bounds what it writes there itself.
//
// It is opened only while the disk of the data keeps the uploads' margin
// free (RequireRoom of 0 bytes: the check and the margin of an upload);
// addon.ErrDiskFull otherwise, before any byte is written. What the addon
// then writes (at most 32 MiB for an import) comes out of that margin.
func (h *host) Spool() (*os.File, error) {
	if err := h.live(); err != nil {
		return nil, err
	}
	sc, ok := h.r.core.(spoolCore)
	if !ok {
		return nil, addon.ErrNoAPI
	}
	if err := h.RequireRoom(context.Background(), 0); err != nil {
		return nil, fmt.Errorf("spool: %w", err)
	}
	return sc.SpoolFile()
}

// directoryCore is what Host.Directory needs of the API server
// (*api.Server): its identity layer (#303).
type directoryCore interface {
	DirectoryLayer() addon.Directory
}

// Directory is the core's identity layer (api.Server.DirectoryLayer), for
// an addon granted it (addon.DirectoryAllowed, read from its manifest
// before it started); any other addon gets addon.ErrNoDirectory. Each
// method then answers addon.ErrNoDirectory unless the addon's id is allowed
// it (addon.DirectoryOpAllowed).
func (h *host) Directory() (addon.Directory, error) {
	if !h.directory {
		return nil, addon.ErrNoDirectory
	}
	if err := h.live(); err != nil {
		return nil, err
	}
	dc, ok := h.r.core.(directoryCore)
	if !ok {
		return nil, addon.ErrNoDirectory
	}
	// The core learns the kind of directory of the addon (owner's decision,
	// 2026-12-15): a sync of the Entra ID addon only touches its own
	// accounts and groups. A core without DirectoryLayerFor (the tests')
	// gives its one layer.
	inner := dc.DirectoryLayer()
	if dk, ok := h.r.core.(directoryKindCore); ok {
		inner = dk.DirectoryLayerFor(addon.DirectoryKindOf(h.id))
	}
	return scopedDirectory{inner: inner, allowed: h.dirOp}, nil
}

// directoryKindCore is the optional part of the API server that gives the
// identity layer of one kind of directory (api.Server.DirectoryLayerFor).
type directoryKindCore interface {
	DirectoryLayerFor(kind string) addon.Directory
}

// SameOrigin is the core's check of the Origin (api.Server.SameOrigin);
// false without a core or once the addon stopped.
func (h *host) SameOrigin(r *http.Request) bool {
	if h.live() != nil || h.r.core == nil {
		return false
	}
	return h.r.core.SameOrigin(r)
}

func (h *host) Account(ctx context.Context, id addon.UserID) (addon.Account, error) {
	if err := h.live(); err != nil {
		return addon.Account{}, err
	}
	u, err := h.r.q.GetUserByID(ctx, int64(id))
	if errors.Is(err, sql.ErrNoRows) {
		return addon.Account{}, fmt.Errorf("account %d: %w", id, addon.ErrNotFound)
	}
	if err != nil {
		return addon.Account{}, fmt.Errorf("account %d: %w", id, err)
	}
	// Never an administrator during a request made with an API token.
	return accountOf(api.RequestPerson(ctx, u)), nil
}

// level is viewer's level on a live node they may see; ok false otherwise.
func (h *host) level(ctx context.Context, viewer addon.UserID, nodeID string) (store.Node, access.Level, bool, error) {
	if err := h.live(); err != nil {
		return store.Node{}, access.None, false, err
	}
	if h.r.core == nil {
		return store.Node{}, access.None, false, errors.New("addon host: no core")
	}
	return h.r.core.NodeLevel(ctx, int64(viewer), nodeID)
}

func (h *host) Can(ctx context.Context, viewer addon.UserID, nodeID string, action access.Action) (bool, error) {
	_, level, ok, err := h.level(ctx, viewer, nodeID)
	if err != nil || !ok {
		return false, err
	}
	return access.Allows(level, action), nil
}

func (h *host) Nodes() addon.Nodes { return nodes{h} }

// Changes reads the feed in one read transaction, so a purge between the
// check of the cursor and the read cannot drop changes silently.
func (h *host) Changes(ctx context.Context, after int64, limit int) ([]addon.Change, error) {
	if err := h.live(); err != nil {
		return nil, err
	}
	limit = min(max(limit, 1), maxChanges)
	tx, err := h.r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("changes: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	oldest, newest, err := feedBounds(ctx, tx)
	if err != nil {
		return nil, err
	}
	// Purged past the cursor, or a cursor from the future (a database
	// restored from an older copy): the addon rescans what it follows.
	if after+1 < oldest || after > newest {
		return nil, addon.ErrCursorExpired
	}
	rows, err := store.New(tx).NodeChangesAfter(ctx, store.NodeChangesAfterParams{After: after, Lim: int64(limit)})
	if err != nil {
		return nil, fmt.Errorf("changes: %w", err)
	}
	out := make([]addon.Change, 0, len(rows))
	for _, c := range rows {
		out = append(out, addon.Change{
			Seq: c.Seq, NodeID: c.NodeID, SpaceID: c.SpaceID,
			Kind: changeKinds[c.Kind], At: time.Unix(c.At, 0).UTC(),
		})
	}
	return out, nil
}

// changeKinds maps the kinds written by the triggers on nodes to the
// contract's.
var changeKinds = map[string]addon.ChangeKind{
	"create":  addon.ChangeCreated,
	"content": addon.ChangeContent,
	"move":    addon.ChangeMoved,
	"trash":   addon.ChangeTrashed,
	"restore": addon.ChangeRestored,
	"delete":  addon.ChangeDeleted,
}

// feedBounds returns the oldest sequence still in the feed and the newest
// ever written; with an empty feed, oldest is newest + 1 (all purged).
// sqlite_sequence keeps the newest after a purge (node_changes is
// AUTOINCREMENT); sqlc cannot read it, hence the plain query.
func feedBounds(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (oldest, newest int64, err error) {
	var low sql.NullInt64
	err = q.QueryRowContext(ctx, `
		SELECT coalesce((SELECT seq FROM sqlite_sequence WHERE name = 'node_changes'), 0),
		       (SELECT min(seq) FROM node_changes)`).Scan(&newest, &low)
	if err != nil {
		return 0, 0, fmt.Errorf("changes: read the feed bounds: %w", err)
	}
	if !low.Valid {
		return newest + 1, newest, nil
	}
	return low.Int64, newest, nil
}

func (h *host) LastChange(ctx context.Context) (int64, error) {
	if err := h.live(); err != nil {
		return 0, err
	}
	_, newest, err := feedBounds(ctx, h.r.db)
	return newest, err
}

func (h *host) Links() addon.Links { return links{h} }

func (h *host) Secrets() addon.Secrets { return vault{h} }

func (h *host) Go(name string, fn func(ctx context.Context)) {
	if h.stopped.Load() {
		return
	}
	if err := h.group.Go(name, fn); err != nil {
		h.logger.Warn("addon task not started", "task", name, "error", err.Error())
	}
}

func (h *host) Every(name string, first, interval time.Duration, fn func(ctx context.Context)) {
	if h.stopped.Load() {
		return
	}
	if err := h.group.Every(name, first, interval, fn); err != nil {
		h.logger.Warn("addon task not started", "task", name, "error", err.Error())
	}
}

func (h *host) HeavySlot(ctx context.Context) (func(), error) {
	if err := h.live(); err != nil {
		return nil, err
	}
	if h.r.slots == nil {
		return func() {}, nil
	}
	return h.r.slots.Acquire(ctx)
}

func (h *host) media() (mediaCore, bool) {
	mc, ok := h.r.core.(mediaCore)
	return mc, ok
}

func (h *host) Tools() addon.Tools { return hostTools{h} }

// roomCore is what Host.RequireRoom needs of the API server (*api.Server):
// the free-room check the uploads use.
type roomCore interface {
	DiskRoom(size int64) error
}

// RequireRoom asks the core whether the disk of the data can take size
// more bytes with the uploads' margin left free. A core without the check
// (none in production) refuses: failing open would let a write fill the
// disk.
func (h *host) RequireRoom(_ context.Context, size int64) error {
	if err := h.live(); err != nil {
		return err
	}
	rc, ok := h.r.core.(roomCore)
	if !ok {
		return errNotYet
	}
	if err := rc.DiskRoom(size); err != nil {
		if errors.Is(err, api.ErrNoRoom) {
			return fmt.Errorf("write of %d bytes: %w", size, addon.ErrDiskFull)
		}
		return err
	}
	return nil
}

func (h *host) PutThumbnails(ctx context.Context, nodeID string, thumbs []addon.Thumbnail) error {
	if err := h.live(); err != nil {
		return err
	}
	mc, ok := h.media()
	if !ok {
		return errNotYet
	}
	in := make([]api.AddonThumbnail, len(thumbs))
	for i, th := range thumbs {
		in[i] = api.AddonThumbnail{Size: th.Size, ContentType: th.MIME, Data: th.Data, Version: th.Version}
	}
	err := mc.PutAddonThumbnails(ctx, h.id, nodeID, in)
	switch {
	case errors.Is(err, api.ErrNoFile):
		return fmt.Errorf("node %s: %w", nodeID, addon.ErrNotFound)
	case errors.Is(err, api.ErrHasOwnThumbnails):
		return fmt.Errorf("node %s: %w", nodeID, addon.ErrHasThumbnails)
	}
	return err
}

// hostTools runs the Tools jobs of an addon through the API server.
type hostTools struct{ h *host }

func (t hostTools) Available(ctx context.Context) bool {
	mc, ok := t.h.media()
	return ok && t.h.live() == nil && mc.ToolsAvailable(ctx)
}

func (t hostTools) core() (mediaCore, error) {
	if err := t.h.live(); err != nil {
		return nil, err
	}
	mc, ok := t.h.media()
	if !ok {
		return nil, addon.ErrToolsUnavailable
	}
	return mc, nil
}

func (t hostTools) Probe(ctx context.Context, nodeID string) (addon.Media, error) {
	mc, err := t.core()
	if err != nil {
		return addon.Media{}, err
	}
	p, version, err := mc.ProbeMedia(ctx, nodeID)
	if err != nil {
		return addon.Media{}, toolsError(nodeID, err)
	}
	m := mediaOf(p)
	m.Version = version
	return m, nil
}

func (t hostTools) Poster(ctx context.Context, nodeID string, at float64, width int) ([]byte, string, error) {
	mc, err := t.core()
	if err != nil {
		return nil, "", err
	}
	img, version, err := mc.MediaPoster(ctx, nodeID, tools.PosterOptions{At: &at, Width: width})
	if err != nil {
		return nil, "", toolsError(nodeID, err)
	}
	return img, version, nil
}

// mediaOf keeps what an addon needs of a probe: the duration (of the
// container, else of the first video stream) and the picture size as shown.
func mediaOf(p tools.Probe) addon.Media {
	m := addon.Media{Format: p.Format}
	if p.Duration != nil {
		m.Duration = *p.Duration
	}
	for _, st := range p.Streams {
		if st.Type != "video" {
			continue
		}
		if m.Duration == 0 && st.Duration != nil {
			m.Duration = *st.Duration
		}
		m.Width, m.Height = st.Width, st.Height
		if st.Rotation != nil && (*st.Rotation%180+180)%180 == 90 {
			m.Width, m.Height = st.Height, st.Width
		}
		break
	}
	return m
}

// toolsError sorts an error of a Tools job for the addon: the service is
// not there or cannot take the job now (ErrToolsUnavailable: try again
// later), the file is the problem (ErrUnreadable), or the file is gone,
// moved or changed (ErrNotFound), which includes a job whose file Orrby
// refused or cut while it was read (source_failed): its token no longer
// matched the file. Anything else, a timeout of ffmpeg ("timeout", also a
// 504) included, is returned as it is and counts as a failed try.
func toolsError(nodeID string, err error) error {
	var te *tools.Error
	var ue *url.Error
	switch {
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, api.ErrNoFile):
		return fmt.Errorf("node %s: %w", nodeID, addon.ErrNotFound)
	case errors.Is(err, tools.ErrNotConfigured), errors.As(err, &ue):
		return fmt.Errorf("%w: %w", addon.ErrToolsUnavailable, err)
	case errors.As(err, &te):
		switch {
		case te.Code == "timeout":
			// ffmpeg ran over its limit on this file: the service is up and
			// the video is the problem, so the try counts (a 504 from
			// anything else, as a proxy would answer, is below).
			return err
		case te.Code == "source_failed":
			return fmt.Errorf("node %s: the file was refused to the job or cut: %w: %w", nodeID, addon.ErrNotFound, err)
		case te.Code == "unreadable" || te.Code == "too_large":
			return fmt.Errorf("%w: %w", addon.ErrUnreadable, err)
		case te.Status == http.StatusUnauthorized:
			// The Tools container refused Orrby's shared secret (no_secret,
			// unauthorized): nothing ran, the video is not the problem, so
			// no try is spent on it until both containers mount the volume.
			return fmt.Errorf("%w: %w", addon.ErrToolsUnavailable, err)
		case te.Code == "busy" || te.Code == "url_not_allowed" || te.Status == http.StatusBadGateway ||
			te.Status == http.StatusServiceUnavailable || te.Status == http.StatusGatewayTimeout:
			return fmt.Errorf("%w: %w", addon.ErrToolsUnavailable, err)
		}
	}
	return err
}

func (h *host) Logger() *slog.Logger { return h.logger }

func (h *host) Now() time.Time { return h.r.now() }

// nodes are the read-only node lookups of a Host.
type nodes struct{ h *host }

func nodeOf(n store.Node) addon.Node {
	return addon.Node{
		ID: n.ID, SpaceID: n.SpaceID, ParentID: n.ParentID.String, Name: n.Name, IsDir: n.IsDir,
		Size: n.Size, MIME: n.Mime, Modified: time.Unix(n.UpdatedAt, 0).UTC() /* modifiedAt of the API */, Trashed: n.DeletedAt.Valid,
	}
}

// Get returns the node when viewer may see it: a live node, reached as the
// file routes reach it (accessNode). A trashed node is not found.
func (n nodes) Get(ctx context.Context, viewer addon.UserID, nodeID string) (addon.Node, error) {
	node, _, ok, err := n.h.level(ctx, viewer, nodeID)
	if err != nil {
		return addon.Node{}, err
	}
	if !ok {
		return addon.Node{}, fmt.Errorf("node %s: %w", nodeID, addon.ErrNotFound)
	}
	return nodeOf(node), nil
}

func (n nodes) Path(ctx context.Context, viewer addon.UserID, nodeID string) (string, error) {
	if _, err := n.Get(ctx, viewer, nodeID); err != nil {
		return "", err
	}
	path, err := n.h.r.q.NodeAncestors(ctx, nodeID)
	if err != nil {
		return "", fmt.Errorf("path of %s: %w", nodeID, err)
	}
	names := make([]string, 0, len(path))
	for _, p := range path {
		names = append(names, p.Name)
	}
	return "/" + strings.Join(names, "/"), nil
}

func (n nodes) stat(ctx context.Context, nodeID string) (store.Node, error) {
	if err := n.h.live(); err != nil {
		return store.Node{}, err
	}
	node, err := n.h.r.q.GetNode(ctx, nodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Node{}, fmt.Errorf("node %s: %w", nodeID, addon.ErrNotFound)
	}
	if err != nil {
		return store.Node{}, fmt.Errorf("node %s: %w", nodeID, err)
	}
	return node, nil
}

func (n nodes) Stat(ctx context.Context, nodeID string) (addon.Node, error) {
	node, err := n.stat(ctx, nodeID)
	if err != nil {
		return addon.Node{}, err
	}
	return nodeOf(node), nil
}

func (n nodes) Open(ctx context.Context, nodeID string) (io.ReadSeekCloser, error) {
	node, err := n.stat(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	if n.h.r.core == nil {
		return nil, errors.New("addon host: no core")
	}
	return n.h.r.core.OpenNode(ctx, node)
}

// Files pages through the live files whose type starts with mimePrefix.
func (n nodes) Files(ctx context.Context, mimePrefix, after string, limit int) ([]addon.Node, error) {
	if err := n.h.live(); err != nil {
		return nil, err
	}
	rows, err := n.h.r.q.ListLiveFilesAfter(ctx, store.ListLiveFilesAfterParams{
		Prefix: mimePrefix, After: after, Lim: int64(min(max(limit, 1), maxFiles)),
	})
	if err != nil {
		return nil, fmt.Errorf("list files: %w", err)
	}
	out := make([]addon.Node, len(rows))
	for i, r := range rows {
		out[i] = nodeOf(r)
	}
	return out, nil
}

// vault stores the addon's secrets under addon.<id>.<field>.
type vault struct{ h *host }

func (v vault) name(field string) (string, error) {
	if err := v.h.live(); err != nil {
		return "", err
	}
	if v.h.r.vault == nil {
		return "", errors.New("addon host: no secrets store")
	}
	return addon.SecretName(v.h.id, field)
}

func (v vault) Get(ctx context.Context, field string) (addon.Secret, error) {
	name, err := v.name(field)
	if err != nil {
		return addon.Secret{}, err
	}
	val, err := v.h.r.vault.Get(ctx, name)
	if errors.Is(err, secrets.ErrNotFound) {
		return addon.Secret{}, fmt.Errorf("secret %s: %w", field, addon.ErrNotFound)
	}
	if err != nil {
		return addon.Secret{}, err
	}
	return addon.NewSecret(val.Reveal()), nil
}

func (v vault) Put(ctx context.Context, field string, value addon.Secret) error {
	name, err := v.name(field)
	if err != nil {
		return err
	}
	return v.h.r.vault.Put(ctx, name, secrets.NewValue(value.Reveal()))
}

func (v vault) Delete(ctx context.Context, field string) error {
	name, err := v.name(field)
	if err != nil {
		return err
	}
	if err := v.h.r.vault.Delete(ctx, name); err != nil && !errors.Is(err, secrets.ErrNotFound) {
		return err
	}
	return nil
}
