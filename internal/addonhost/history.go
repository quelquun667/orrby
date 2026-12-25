package addonhost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/history"
	"github.com/quelquun667/orrby/internal/storage"
)

// ErrHistoryNotImplemented is what Host.History answers on a host with no
// core, or a core without a Keeper (registry tests).
var ErrHistoryNotImplemented = errors.New("addon host: version history: not implemented yet")

// historyCore is what Host.History needs of the API server (*api.Server):
// the Keeper (Enable, Disable, Erase, the hourly purge), the storage the
// Reader serves old contents from, the deletion of the objects a restore
// queues (its dropped thumbnails), and the "linked by me" badge of the node
// a restore answers (only the core may ask the linking addons). A Core
// without them (tests) has no version history.
type historyCore interface {
	History() *history.Keeper
	HistoryStorage() storage.Storage
	HistoryDeleteBlobs(ctx context.Context, keys []string)
	HistoryLinkedByMe(ctx context.Context, viewer addon.UserID, v *addon.NodeView) error
}

// historyParts holds the Reader of the version history, built once the
// secret store gives its key; registry.hist caches it.
type historyParts struct {
	mu sync.Mutex
	rd *history.Reader
}

// History returns the core's version history. It does not need the addon
// started: the erase of a removed history addon goes through it.
func (h *host) History() addon.History {
	if h.r == nil || h.r.core == nil {
		return pendingHistory{}
	}
	hc, ok := h.r.core.(historyCore)
	if !ok || hc.History() == nil {
		return pendingHistory{}
	}
	rd, err := h.r.historyReader(hc)
	return coreHistory{k: hc.History(), rd: rd, rdErr: err, mark: hc.HistoryLinkedByMe, logger: h.r.logger}
}

// historyReader builds the Reader once. While the secret store is locked
// the key cannot be derived: the error is returned and the next call tries
// again, so that the history works once the store is unlocked.
func (r *Registry) historyReader(hc historyCore) (*history.Reader, error) {
	r.hist.mu.Lock()
	defer r.hist.mu.Unlock()
	if r.hist.rd != nil {
		return r.hist.rd, nil
	}
	if r.vault == nil {
		return nil, errors.New("addon host: version history: no secret store to seal the version ids")
	}
	key, err := r.vault.DeriveKey(history.VersionKeyPurpose, history.VersionKeySize)
	if err != nil {
		return nil, fmt.Errorf("addon host: version history: derive the key of the version ids: %w", err)
	}
	k := hc.History()
	rd, err := history.NewReader(history.Config{
		DB: r.db, Storage: hc.HistoryStorage(), VersionKey: key, Logger: r.logger, Now: r.now,
		UnquotedCap: k.UnquotedCap, DeleteBlobs: hc.HistoryDeleteBlobs,
	})
	if err != nil {
		return nil, fmt.Errorf("addon host: version history: %w", err)
	}
	r.hist.rd = rd
	return rd, nil
}

var _ api.AddonVaultReset = (*Registry)(nil)

// VaultReset is api.AddonVaultReset, called once the secrets store was reset
// (`orrby secrets reset`, Administration > Storage). It takes r.applying,
// then r.mu, in the order Apply takes them; the history addon's Start and
// Apply never wait on the core's storage lock the reset holds. A reset of an
// open store keeps its key, so a Reader already built stays right; a locked
// store had none built (historyReader builds it on the next call, with the
// new key: the version ids derive from secret.key, so a link to a version
// made before the reset no longer opens, while the version stays). The
// history addon, put in error because the store was locked (Enable answers
// the Reader's error, which matches secrets.ErrLocked: running.vaultLocked,
// set by failedRun), starts again with the stored settings, as adding it
// again would: no restart of Orrby is needed (#142). Nothing else starts
// again: not a running history, not one whose migration failed (it would
// migrate again without a copy of the database before), not one in error
// for another reason (its tasks panicked, its Start failed otherwise), not
// one whose start that overran its time has not returned yet.
func (r *Registry) VaultReset(ctx context.Context) {
	r.applying.Lock()
	defer r.applying.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.byID[historyAddonID]
	if r.core == nil || r.closed || e == nil {
		return
	}
	cur := e.cur.Load()
	if cur == nil || cur.state != api.AddonInError || cur.migrationFailed || !cur.vaultLocked || !r.settled(e) {
		return
	}
	ctx = context.WithoutCancel(ctx)
	state, _, err := storedRow(ctx, r.db, e.id)
	if err != nil || state != "added" {
		if err != nil {
			r.logger.Warn("vault reset: the version history stays in error", "addon", e.id, "error", err.Error())
		}
		return
	}
	var settings string
	if err := r.db.QueryRowContext(ctx, `SELECT settings FROM addons WHERE id = ?`, e.id).Scan(&settings); err != nil {
		r.logger.Warn("vault reset: the version history stays in error", "addon", e.id, "error", err.Error())
		return
	}
	r.logger.Info("vault reset: the version history starts again", "addon", e.id)
	r.startLocked(ctx, e, settings, priorCopy{})
}

// historyAddonID is internal/addons/history.ID, which this package does not
// import (the addons register through Options.Addons).
const historyAddonID = "history"

// coreHistory is addon.History over internal/history: the Keeper starts,
// stops and erases, the Reader reads. The rights are judged there, from the
// viewer each call names. Without a Reader (the secret store locked), the
// reading methods and Enable answer rdErr: the history addon then goes in
// error rather than record what it could not show; Disable, Erase and
// CountAll need no key and still work.
type coreHistory struct {
	k     *history.Keeper
	rd    *history.Reader
	rdErr error
	// mark sets LinkedByMe on the node a restore answers.
	mark   func(ctx context.Context, viewer addon.UserID, v *addon.NodeView) error
	logger *slog.Logger
}

var _ addon.History = coreHistory{}

func (c coreHistory) Enable(ctx context.Context, s addon.HistorySettings) error {
	if c.rdErr != nil {
		return c.rdErr
	}
	return c.k.Enable(ctx, s)
}

func (c coreHistory) Disable(ctx context.Context) error { return c.k.Disable(ctx) }

func (c coreHistory) Children(ctx context.Context, viewer addon.UserID, spaceID int64, folderID string, at time.Time) (addon.HistoryFolder, error) {
	if c.rdErr != nil {
		return addon.HistoryFolder{}, c.rdErr
	}
	return c.rd.Children(c.as(ctx, viewer), viewer, spaceID, folderID, at)
}

func (c coreHistory) Versions(ctx context.Context, viewer addon.UserID, nodeID string) (addon.VersionList, error) {
	if c.rdErr != nil {
		return addon.VersionList{}, c.rdErr
	}
	return c.rd.Versions(c.as(ctx, viewer), viewer, nodeID)
}

func (c coreHistory) ServeVersion(w http.ResponseWriter, r *http.Request, viewer addon.UserID, nodeID, versionID string, download bool) error {
	if c.rdErr != nil {
		return c.rdErr
	}
	return c.rd.ServeVersion(w, r.WithContext(c.as(r.Context(), viewer)), viewer, nodeID, versionID, download)
}

func (c coreHistory) Activity(ctx context.Context, viewer addon.UserID, spaceID int64, folderID string, from, to time.Time, limit int) (addon.HistoryActivity, error) {
	if c.rdErr != nil {
		return addon.HistoryActivity{}, c.rdErr
	}
	return c.rd.Activity(c.as(ctx, viewer), viewer, spaceID, folderID, from, to, limit)
}

// as is ctx for the Reader, which reads the viewer's account again by its id
// to judge their rights: a request made with an API token of the viewer
// never has the administrator source (history.WithoutAdmin).
func (c coreHistory) as(ctx context.Context, viewer addon.UserID) context.Context {
	if api.RequestIsTokenOf(ctx, int64(viewer)) {
		return history.WithoutAdmin(ctx, viewer)
	}
	return ctx
}

// Restore forwards to the Reader (internal/history/restore.go), then sets
// the badge of the node it answers.
func (c coreHistory) Restore(ctx context.Context, viewer addon.UserID, req addon.RestoreRequest) (addon.RestoreResult, error) {
	if c.rdErr != nil {
		return addon.RestoreResult{}, c.rdErr
	}
	res, err := c.rd.Restore(c.as(ctx, viewer), viewer, req)
	if err == nil && res.Node != nil {
		c.linked(ctx, viewer, res.Node)
	}
	return res, err
}

// RestoreVersion forwards to the Reader, then sets the badge of the file.
func (c coreHistory) RestoreVersion(ctx context.Context, viewer addon.UserID, nodeID, versionID string) (addon.VersionRestoreResult, error) {
	if c.rdErr != nil {
		return addon.VersionRestoreResult{}, c.rdErr
	}
	res, err := c.rd.RestoreVersion(c.as(ctx, viewer), viewer, nodeID, versionID)
	if err == nil {
		c.linked(ctx, viewer, &res.Node)
	}
	return res, err
}

// linked sets LinkedByMe on v. The restore is committed: a failure leaves
// the badge off (the next listing shows it) rather than answer an error for
// a change that was made.
func (c coreHistory) linked(ctx context.Context, viewer addon.UserID, v *addon.NodeView) {
	if c.mark == nil {
		return
	}
	if err := c.mark(ctx, viewer, v); err != nil && ctx.Err() == nil && c.logger != nil {
		c.logger.Warn("history: linked-by-me badge of a restored node", "node", v.ID, "error", err)
	}
}

func (c coreHistory) Usage(ctx context.Context, viewer addon.UserID) (addon.HistoryUsage, error) {
	if c.rdErr != nil {
		return addon.HistoryUsage{}, c.rdErr
	}
	return c.rd.Usage(c.as(ctx, viewer), viewer)
}

func (c coreHistory) Counts(ctx context.Context, viewer addon.UserID, nodeIDs []string) (addon.HistoryCounts, error) {
	if c.rdErr != nil {
		return addon.HistoryCounts{}, c.rdErr
	}
	return c.rd.Counts(c.as(ctx, viewer), viewer, nodeIDs)
}

func (c coreHistory) CountTrash(ctx context.Context, viewer addon.UserID) (addon.HistoryCounts, error) {
	if c.rdErr != nil {
		return addon.HistoryCounts{}, c.rdErr
	}
	return c.rd.CountTrash(c.as(ctx, viewer), viewer)
}

func (c coreHistory) CountAll(ctx context.Context) (addon.HistoryCounts, error) {
	return c.k.CountAll(ctx)
}

func (c coreHistory) Erase(ctx context.Context) error { return c.k.Erase(ctx) }

// pendingHistory answers ErrHistoryNotImplemented everywhere: the history
// of a host with no core, or of a core without a Keeper.
type pendingHistory struct{}

func (pendingHistory) Enable(context.Context, addon.HistorySettings) error {
	return ErrHistoryNotImplemented
}

func (pendingHistory) Disable(context.Context) error { return ErrHistoryNotImplemented }

func (pendingHistory) Children(context.Context, addon.UserID, int64, string, time.Time) (addon.HistoryFolder, error) {
	return addon.HistoryFolder{}, ErrHistoryNotImplemented
}

func (pendingHistory) Versions(context.Context, addon.UserID, string) (addon.VersionList, error) {
	return addon.VersionList{}, ErrHistoryNotImplemented
}

func (pendingHistory) ServeVersion(http.ResponseWriter, *http.Request, addon.UserID, string, string, bool) error {
	return ErrHistoryNotImplemented
}

func (pendingHistory) Activity(context.Context, addon.UserID, int64, string, time.Time, time.Time, int) (addon.HistoryActivity, error) {
	return addon.HistoryActivity{}, ErrHistoryNotImplemented
}

func (pendingHistory) Restore(context.Context, addon.UserID, addon.RestoreRequest) (addon.RestoreResult, error) {
	return addon.RestoreResult{}, ErrHistoryNotImplemented
}

func (pendingHistory) RestoreVersion(context.Context, addon.UserID, string, string) (addon.VersionRestoreResult, error) {
	return addon.VersionRestoreResult{}, ErrHistoryNotImplemented
}

func (pendingHistory) Usage(context.Context, addon.UserID) (addon.HistoryUsage, error) {
	return addon.HistoryUsage{}, ErrHistoryNotImplemented
}

func (pendingHistory) Counts(context.Context, addon.UserID, []string) (addon.HistoryCounts, error) {
	return addon.HistoryCounts{}, ErrHistoryNotImplemented
}

func (pendingHistory) CountTrash(context.Context, addon.UserID) (addon.HistoryCounts, error) {
	return addon.HistoryCounts{}, ErrHistoryNotImplemented
}

func (pendingHistory) CountAll(context.Context) (addon.HistoryCounts, error) {
	return addon.HistoryCounts{}, ErrHistoryNotImplemented
}

func (pendingHistory) Erase(context.Context) error { return ErrHistoryNotImplemented }
