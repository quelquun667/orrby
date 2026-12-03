// Package history is the core side of the version history (issues #201 and
// #202): the triggers of migration 00027 record every change of a managed
// space, and this package reads them back, records, purges and restores.
// The contract is addon.History (internal/addon/history.go): the errors,
// their order and what each viewer may see are written there.
//
// The work is split by type, each with its own constructor, and the history
// component (work D) puts them together in internal/addonhost/history.go:
//
//   - Reader (this file and access.go, children.go, versions.go,
//     activity.go, counts.go): Children, Versions, ServeVersion, Activity,
//     Usage, Counts, CountTrash, CountAll.
//   - The recording and the purge (work B2): Enable, Disable, Erase.
//   - The restore (work B3, restore.go): Restore, RestoreVersion, methods
//     of the Reader; D forwards them as the reading methods, and passes
//     Config.DeleteBlobs (the thumbnails a restore drops).
//
// D builds the Reader once at start:
//
//	key, err := secretsStore.DeriveKey(history.VersionKeyPurpose, history.VersionKeySize)
//	rd, err := history.NewReader(history.Config{
//		DB: db, Storage: st, VersionKey: key, Logger: logger,
//		UnquotedCap: keeper.UnquotedCap, // the cap the purge applies
//	})
//
// and its addon.History forwards the reading methods to rd. While the
// secret store is locked, DeriveKey fails: D then leaves the history in
// error (version ids cannot be sealed), as the addon host does for any
// addon whose secrets are unreadable.
//
// B3 uses, from this package: (*Reader).OpenVersion (a version id back to
// its history line, ErrNotFound for another node), (*Reader).resolveNode
// and (*Reader).spaceFor (the viewer's rights on a node today), and the
// pure rules of access.go (Judge, Step, Chain, SeesAt, ReachableNow).
package history

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// VersionKeyPurpose and VersionKeySize are what D asks DeriveKey of the
// secret store for the version ids.
const (
	VersionKeyPurpose = "history version ids v1"
	VersionKeySize    = 32
)

// Config holds what a Reader needs.
type Config struct {
	DB      *sql.DB
	Storage storage.Storage
	// VersionKey seals the version ids (at least 32 bytes, from the
	// server's secret key: secrets.Store.DeriveKey).
	VersionKey []byte
	Logger     *slog.Logger
	// Now is the clock (time.Now when nil).
	Now func() time.Time
	// UnquotedCap resolves the cap in force of the spaces without a quota
	// (the default resolved), for Usage: Keeper.UnquotedCap. Nil: the value kept in
	// history_settings, as it is.
	UnquotedCap func(context.Context) (int64, error)
	// DeleteBlobs deletes objects queued in pending_blob_deletes once the
	// transaction that queued them is committed (api: deleteQueuedBlobs):
	// the thumbnails a restore drops. Nil: the hourly cleanup does.
	DeleteBlobs func(ctx context.Context, keys []string)
}

// Reader answers the reading methods of addon.History. It is safe for
// concurrent use.
type Reader struct {
	db          *sql.DB
	q           *store.Queries
	storage     storage.Storage
	logger      *slog.Logger
	now         func() time.Time
	unquotedCap func(context.Context) (int64, error)
	deleteBlobs func(ctx context.Context, keys []string)
	// chunk and pause cut a restore (restore.go): at most chunk changes in
	// one write transaction, the lock given back for pause between two.
	chunk int
	pause time.Duration
	// sleep waits between two chunks (time.Sleep; a fake in tests).
	sleep func(time.Duration)
	// busy holds the spaces a restore is applying to: one restore of a
	// space at a time in this process (ErrRestoreBusy).
	busyMu sync.Mutex
	busy   map[int64]bool
	// ended counts the restores that let their space go, so that a restore
	// that took the hold after its plan knows whether another one ran in
	// between (and reads its plan again).
	ended    uint64
	aead     cipher.AEAD
	nonceKey []byte
}

// NewReader builds a Reader.
func NewReader(c Config) (*Reader, error) {
	if c.DB == nil || c.Storage == nil {
		return nil, errors.New("history: reader: a database and a storage are needed")
	}
	if len(c.VersionKey) < 32 {
		return nil, errors.New("history: reader: the version key is too short")
	}
	keys, err := hkdf.Key(sha256.New, c.VersionKey, nil, "orrby history version ids: seal and nonce", 64)
	if err != nil {
		return nil, fmt.Errorf("history: reader: %w", err)
	}
	block, err := aes.NewCipher(keys[:32])
	if err != nil {
		return nil, fmt.Errorf("history: reader: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("history: reader: %w", err)
	}
	r := &Reader{db: c.DB, q: store.New(c.DB), storage: c.Storage, logger: c.Logger, now: c.Now,
		unquotedCap: c.UnquotedCap, deleteBlobs: c.DeleteBlobs, chunk: restoreChunk, pause: restorePause,
		sleep: time.Sleep, busy: map[int64]bool{}, aead: aead, nonceKey: keys[32:]}
	if r.logger == nil {
		r.logger = slog.New(slog.DiscardHandler)
	}
	if r.now == nil {
		r.now = time.Now
	}
	return r, nil
}

// ---- Version ids ----

// sealVersion names the history line id of nodeID: AES-GCM, the line id as
// the secret, the node id as the additional data, the nonce derived from
// both (so one version keeps one id).
func (r *Reader) sealVersion(nodeID string, lineID int64) string {
	var plain [8]byte
	binary.BigEndian.PutUint64(plain[:], uint64(lineID)) //nolint:gosec // G115: a line id is positive
	nonce := r.nonce(nodeID, plain[:])
	out := r.aead.Seal(nonce, nonce, plain[:], []byte(nodeID))
	return base64.RawURLEncoding.EncodeToString(out)
}

func (r *Reader) nonce(nodeID string, plain []byte) []byte {
	m := hmac.New(sha256.New, r.nonceKey)
	m.Write([]byte(nodeID))
	m.Write([]byte{0})
	m.Write(plain)
	return m.Sum(nil)[:r.aead.NonceSize()]
}

// OpenVersion returns the history line a version id names on nodeID:
// ErrNotFound for an id that was not sealed by this server, or for another
// node. It does not read the database (the caller reads the line, and
// answers ErrNotFound when it is gone).
func (r *Reader) OpenVersion(nodeID, versionID string) (int64, error) {
	raw, err := base64.RawURLEncoding.DecodeString(versionID)
	ns := r.aead.NonceSize()
	if err != nil || len(raw) != ns+8+r.aead.Overhead() {
		return 0, addon.ErrNotFound
	}
	plain, err := r.aead.Open(nil, raw[:ns], raw[ns:], []byte(nodeID))
	if err != nil || !hmac.Equal(raw[:ns], r.nonce(nodeID, plain)) {
		return 0, addon.ErrNotFound
	}
	id := int64(binary.BigEndian.Uint64(plain)) //nolint:gosec // G115: sealed from a positive id
	if id < 1 {
		return 0, addon.ErrNotFound
	}
	return id, nil
}

// ---- Common steps ----

// readTx runs fn in a read transaction: every query of one answer sees the
// same state.
func (r *Reader) readTx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("history: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	return fn(r.q.WithTx(tx))
}

type withoutAdminKey struct{}

// WithoutAdmin returns ctx marking viewer as never an administrator: the
// request was made with an API token, and a token never gets the source
// "admin" of the access rules.
func WithoutAdmin(ctx context.Context, viewer addon.UserID) context.Context {
	return context.WithValue(ctx, withoutAdminKey{}, viewer)
}

// AdminDropped reports whether ctx was marked by WithoutAdmin for viewer.
func AdminDropped(ctx context.Context, viewer addon.UserID) bool {
	v, ok := ctx.Value(withoutAdminKey{}).(addon.UserID)
	return ok && v == viewer
}

// person is the viewer as the access rules see them; ErrNotFound for an
// unknown or disabled account.
func person(ctx context.Context, q *store.Queries, viewer addon.UserID) (access.Person, error) {
	u, err := q.GetUserByID(ctx, int64(viewer))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && u.Disabled) {
		return access.Person{}, addon.ErrNotFound
	}
	if err != nil {
		return access.Person{}, fmt.Errorf("history: get user %d: %w", viewer, err)
	}
	groups, err := q.ListUserGroupIDs(ctx, u.ID)
	if err != nil {
		return access.Person{}, fmt.Errorf("history: groups of user %d: %w", u.ID, err)
	}
	if AdminDropped(ctx, viewer) {
		u.IsAdmin = false
	}
	return access.Person{UserID: u.ID, GroupIDs: groups, IsAdmin: u.IsAdmin}, nil
}

// spaceCtx is one space as one viewer sees it.
type spaceCtx struct {
	sp    store.Space
	judge Judge
	acl   aclIndex
}

// spaceFor reads a space and its access entries; ErrNotFound when it does
// not exist.
func spaceFor(ctx context.Context, q *store.Queries, p access.Person, spaceID int64) (spaceCtx, error) {
	sp, err := q.GetSpace(ctx, spaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return spaceCtx{}, addon.ErrNotFound
	}
	if err != nil {
		return spaceCtx{}, fmt.Errorf("history: get space %d: %w", spaceID, err)
	}
	entries, err := q.ListSpaceACL(ctx, spaceID)
	if err != nil {
		return spaceCtx{}, fmt.Errorf("history: access entries of space %d: %w", spaceID, err)
	}
	return spaceCtx{
		sp:    sp,
		judge: Judge{Person: p, Space: access.Space{Kind: SpaceKind(sp), OwnerID: sp.OwnerID.Int64}, ReadOnly: sp.ReadOnly},
		acl:   newACLIndex(entries),
	}, nil
}

// folderNow resolves a folder the viewer may list today (folderID "" is
// the root of spaceID; with a folder, spaceID 0 takes the folder's space):
// ErrNotFound otherwise. path runs from the root down to the folder.
func folderNow(ctx context.Context, q *store.Queries, p access.Person, spaceID int64, folderID string) (spaceCtx, []store.Node, access.Chain, error) {
	var path []store.Node
	if folderID != "" {
		var err error
		if path, err = q.NodeAncestors(ctx, folderID); err != nil {
			return spaceCtx{}, nil, nil, fmt.Errorf("history: ancestors of %s: %w", folderID, err)
		}
		if len(path) == 0 {
			return spaceCtx{}, nil, nil, addon.ErrNotFound
		}
		f := path[len(path)-1]
		if !f.IsDir || f.DeletedAt.Valid || (spaceID != 0 && f.SpaceID != spaceID) {
			return spaceCtx{}, nil, nil, addon.ErrNotFound
		}
		spaceID = f.SpaceID
	}
	sc, err := spaceFor(ctx, q, p, spaceID)
	if err != nil {
		return spaceCtx{}, nil, nil, err
	}
	chain := sc.acl.chain(path)
	if !sc.judge.FolderListable(chain) {
		return spaceCtx{}, nil, nil, addon.ErrNotFound
	}
	return sc, path, chain, nil
}

// nodeNow is a node the viewer may address today (live, or in the trash
// for a trash they may act on).
type nodeNow struct {
	sc    spaceCtx
	node  store.Node
	chain access.Chain // the node's own chain
	level access.Level
}

// resolveNode resolves a file or folder the viewer may see today: its
// folder may be listed and the node is not hidden from them (the listing's
// rule). A node in the trash is seen only when the top-level item it went
// with is in the viewer's trash (inTrashOf). ErrNotFound otherwise. The
// caller checks the level for what it does (View for a content, Modify for
// a change).
func resolveNode(ctx context.Context, q *store.Queries, p access.Person, nodeID string) (nodeNow, error) {
	path, err := q.NodeAncestors(ctx, nodeID)
	if err != nil {
		return nodeNow{}, fmt.Errorf("history: ancestors of %s: %w", nodeID, err)
	}
	if len(path) == 0 {
		return nodeNow{}, addon.ErrNotFound
	}
	n := path[len(path)-1]
	sc, err := spaceFor(ctx, q, p, n.SpaceID)
	if err != nil {
		return nodeNow{}, err
	}
	parent := sc.acl.chain(path[:len(path)-1])
	own := sc.acl.node(n)
	if !ReachableNow(sc.judge, parent, own) {
		return nodeNow{}, addon.ErrNotFound
	}
	chain := append(access.Chain{own}, parent...)
	level := sc.judge.Level(chain)
	if n.DeletedAt.Valid {
		ok, err := inTrashOf(ctx, q, sc, path)
		if err != nil {
			return nodeNow{}, err
		}
		if !ok {
			return nodeNow{}, addon.ErrNotFound
		}
	}
	return nodeNow{sc: sc, node: n, chain: chain, level: level}, nil
}

// historySpace returns the floor of a space the history follows:
// ErrHistoryUnavailable for a mounted space or one never followed.
func historySpace(ctx context.Context, q *store.Queries, sp store.Space) (store.HistorySpace, error) {
	if sp.Type == "mounted" {
		return store.HistorySpace{}, addon.ErrHistoryUnavailable
	}
	hs, err := q.HistorySpace(ctx, sp.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return store.HistorySpace{}, addon.ErrHistoryUnavailable
	}
	if err != nil {
		return store.HistorySpace{}, fmt.Errorf("history: space %d: %w", sp.ID, err)
	}
	return hs, nil
}

// clampAt reads a date asked: seconds only, a date after now read as now.
func (r *Reader) clampAt(t time.Time) int64 {
	return min(t.Unix(), r.now().Unix())
}

// validNodeID reports whether id is a UUID.
func validNodeID(id string) bool {
	_, err := uuid.Parse(id)
	return err == nil && len(id) == 36
}

// unix is a date of the database as a time.
func unix(s int64) time.Time { return time.Unix(s, 0).UTC() }

// ---- Today's nodes, by batch ----

// chunk is the most ids one IN (...) takes.
const chunk = 500

// liveNodes reads the nodes of ids that exist today, by batch.
func liveNodes(ctx context.Context, q *store.Queries, ids []string, into map[string]store.Node) error {
	for i := 0; i < len(ids); i += chunk {
		part := ids[i:min(i+chunk, len(ids))]
		rows, err := q.ListNodesByID(ctx, part)
		if err != nil {
			return fmt.Errorf("history: read nodes: %w", err)
		}
		for _, n := range rows {
			into[n.ID] = n
		}
	}
	return nil
}

// liveFolders judges today's folders of one space, read level by level:
// the chain of each and whether it may be listed (trash ignored: the
// caller tells a node in the trash apart).
type liveFolders struct {
	sc      spaceCtx
	nodes   map[string]store.Node
	chains  map[string]access.Chain
	missing map[string]bool
}

func newLiveFolders(sc spaceCtx) *liveFolders {
	return &liveFolders{sc: sc, nodes: map[string]store.Node{}, chains: map[string]access.Chain{},
		missing: map[string]bool{}}
}

// load reads the folders of ids and their ancestors.
func (lf *liveFolders) load(ctx context.Context, q *store.Queries, ids []string) error {
	need := ids
	for depth := 0; len(need) > 0 && depth < 256; depth++ {
		var ask []string
		seen := map[string]bool{}
		for _, id := range need {
			if _, ok := lf.nodes[id]; ok || lf.missing[id] || seen[id] || id == "" {
				continue
			}
			seen[id] = true
			ask = append(ask, id)
		}
		got := map[string]store.Node{}
		if err := liveNodes(ctx, q, ask, got); err != nil {
			return err
		}
		need = nil
		for _, id := range ask {
			n, ok := got[id]
			if !ok {
				lf.missing[id] = true
				continue
			}
			lf.nodes[id] = n
			if n.ParentID.Valid {
				need = append(need, n.ParentID.String)
			}
		}
	}
	return nil
}

// chain is the chain of folder id today ("" the root); ok false when the
// folder or one above it is gone, or not in this space.
func (lf *liveFolders) chain(id string) (access.Chain, bool) {
	if id == "" {
		return access.Chain{{Entries: lf.sc.acl.root, InheritACL: true}}, true
	}
	if c, ok := lf.chains[id]; ok {
		return c, c != nil
	}
	lf.chains[id] = nil // a cycle shows nothing
	n, ok := lf.nodes[id]
	if !ok || !n.IsDir || n.SpaceID != lf.sc.sp.ID {
		return nil, false
	}
	parent, ok := lf.chain(n.ParentID.String)
	if !ok {
		return nil, false
	}
	c := append(access.Chain{lf.sc.acl.node(n)}, parent...)
	lf.chains[id] = c
	return c, true
}
