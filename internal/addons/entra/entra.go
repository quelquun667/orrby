// Package entra is the Entra ID addon (#131): the people and the groups of
// Microsoft Entra ID, read through Microsoft Graph at a set interval, the
// way the ldap addon reads Active Directory. People sign in through the
// sso addon, set for the same tenant (owner's decision, 2026-12-15).
//
// It speaks Graph and decides nothing: it hands the core one full read
// (Host.Directory().ApplySync), and the core creates, updates, disables or
// holds. A read that fails hands nothing, so nobody is disabled. It never
// checks a password nor signs anyone in.
//
// Security: the addresses come from a closed list of clouds, never typed;
// a nextLink is followed only to the cloud's Graph host, in https; no
// redirect is followed; the client secret is in the vault, never returned,
// and erased when the cloud, the tenant or the application change; the
// access token lives in memory for one sync; Microsoft's error texts are
// never logged nor returned, only a key and an AADSTS code.
package entra

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// ID is the Entra ID addon's id.
const ID = "entra"

// secretField holds the client secret, with the cloud, the tenant and the
// application it was given for.
const secretField = "client_secret"

// The reasons of a directory.entra_secret_cleared line.
const (
	reasonByHand          = "by_hand"
	reasonSettingsChanged = "settings_changed"
)

// Addon is the Entra ID addon.
type Addon struct {
	mu       sync.Mutex
	host     addon.Host
	settings Settings
	status   Status
	lastRun  time.Time
	// warnedDay is the UTC day of the last directory.entra_secret_expiring
	// line (in memory: a restart may write a second one that day).
	warnedDay string
	// tests and searches are the times of the recent ones (rate limits).
	tests, searches []time.Time

	syncMu sync.Mutex

	// resolve gives a cloud's addresses and the CA its client trusts (nil:
	// the system's); wait sleeps between two tries. The tests replace them.
	resolve func(cloud string) (Endpoints, *x509.CertPool, bool)
	wait    func(ctx context.Context, d time.Duration) error
}

// New returns an Entra ID addon, not started: no client, no goroutine.
func New() *Addon {
	return &Addon{settings: defaultSettings(), resolve: resolveCloud, wait: sleepCtx}
}

// sleepCtx waits d, or until ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

var (
	_ addon.Addon              = (*Addon)(nil)
	_ addon.Configurable       = (*Addon)(nil)
	_ addon.SettingsNormalizer = (*Addon)(nil)
	_ addon.SyncRecorder       = (*Addon)(nil)
	_ addon.Router             = (*Addon)(nil)
	_ addon.TenantLinker       = (*Addon)(nil)
)

// Manifest describes the Entra ID addon: no table, one task (the sync,
// checked every minute, run at the set interval). It needs the sso addon,
// through which people sign in.
func (a *Addon) Manifest() addon.Manifest {
	return addon.Manifest{
		ID:             ID,
		NameKey:        "addon_entra_name",
		DescriptionKey: "addon_entra_description",
		Version:        "0.1.0",
		// Estimated as the ldap addon (measured 2026-11-26 at about 3 MiB):
		// one task, no table, a client made for each sync.
		Idle:         addon.IdleCost{MemoryBytes: 3 << 20, Tasks: 1},
		Capabilities: []string{addon.CapDirectory},
		Requires:     []string{"sso"},
		ForServer:    true,
	}
}

// Migrations: none, the addon has no table.
func (a *Addon) Migrations() fs.FS { return nil }

// Start keeps the host and starts the sync task; the settings come with
// Apply, which the core calls right after.
func (a *Addon) Start(_ context.Context, h addon.Host) error {
	a.mu.Lock()
	a.host, a.status, a.lastRun, a.warnedDay = h, Status{}, time.Time{}, ""
	a.mu.Unlock()
	h.Every("sync", time.Minute, time.Minute, a.tick)
	return nil
}

// Stop forgets the host.
func (a *Addon) Stop(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.host = nil
	return nil
}

func (a *Addon) running() (addon.Host, Settings, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.host == nil {
		return nil, Settings{}, addon.ErrStopped
	}
	return a.host, a.settings, nil
}

// Validate checks settings without side effects.
func (a *Addon) Validate(_ context.Context, settings json.RawMessage) error {
	_, err := ParseSettings(settings)
	return err
}

// Apply switches to settings that passed Validate. When the cloud, the
// tenant or the application are not the ones the client secret was given
// for, the secret is erased: it is never sent to another tenant than the
// one it was typed for.
func (a *Addon) Apply(ctx context.Context, settings json.RawMessage) error {
	s, err := ParseSettings(settings)
	if err != nil {
		return err
	}
	h, _, err := a.running()
	if err != nil {
		return err
	}
	if _, err := readSecret(ctx, h, s, true); err != nil && !errors.Is(err, errNoSecret) {
		return err
	}
	a.mu.Lock()
	a.settings = s
	a.mu.Unlock()
	return nil
}

// LinkTenant is the tenant and its issuer on its cloud, both "" while the
// addon is stopped or not set up (addon.TenantLinker). Never blocks on the
// network.
func (a *Addon) LinkTenant() (tenantID, issuer string) {
	a.mu.Lock()
	s, h := a.settings, a.host
	a.mu.Unlock()
	if h == nil || s.TenantID == "" || s.ClientID == "" {
		return "", ""
	}
	ep, ok := CloudEndpoints(s.Cloud)
	if !ok {
		return "", ""
	}
	return s.TenantID, ep.IssuerOf(s.TenantID)
}

// stored is the vault's value: the secret and what it was given for.
type stored struct {
	Cloud    string `json:"cloud"`
	TenantID string `json:"tenantId"`
	ClientID string `json:"clientId"`
	Secret   string `json:"secret"`
}

var errNoSecret = errors.New("entra: no client secret")

// errSecretOther: a secret is stored, for another cloud, tenant or
// application; the test asks for it again.
var errSecretOther = fmt.Errorf("%w for these settings", errNoSecret)

// sameBinding reports whether v was given for s's cloud, tenant and
// application. Pure.
func sameBinding(v stored, s Settings) bool {
	return v.TenantID != "" && v.ClientID != "" && v.Cloud == s.Cloud && v.TenantID == s.TenantID && v.ClientID == s.ClientID
}

// readSecret returns the client secret for s. One given for another cloud,
// tenant or application is erased (erase) and written to the journal, or
// only not returned (a test of settings not saved yet).
func readSecret(ctx context.Context, h addon.Host, s Settings, erase bool) (string, error) {
	sec, err := h.Secrets().Get(ctx, secretField)
	if errors.Is(err, addon.ErrNotFound) {
		return "", errNoSecret
	}
	if err != nil {
		return "", err
	}
	var v stored
	if json.Unmarshal([]byte(sec.Reveal()), &v) != nil || v.Secret == "" || !sameBinding(v, s) {
		if !erase {
			return "", errSecretOther
		}
		if err := h.Secrets().Delete(ctx, secretField); err != nil {
			return "", fmt.Errorf("entra: erase the client secret: %w", err)
		}
		h.Logger().Warn("the Entra ID cloud, tenant or application changed: the client secret was erased")
		recordAdmin(ctx, h, addon.DirectoryEvent{Action: addon.DirectoryEntraSecretCleared, Reason: reasonSettingsChanged})
		return "", errNoSecret
	}
	return v.Secret, nil
}

// putSecret stores the client secret for s's cloud, tenant and application.
func putSecret(ctx context.Context, h addon.Host, s Settings, secret string) error {
	//nolint:gosec // G117: this JSON goes to the vault (Host.Secrets), never to a response or a log
	b, err := json.Marshal(stored{Cloud: s.Cloud, TenantID: s.TenantID, ClientID: s.ClientID, Secret: secret})
	if err != nil {
		return err
	}
	return h.Secrets().Put(ctx, secretField, addon.NewSecret(string(b)))
}

// recordAdmin writes e to the core's journal (area "directory"). The
// action is already done: a line that cannot be written is logged.
func recordAdmin(ctx context.Context, h addon.Host, e addon.DirectoryEvent) {
	dir, err := h.Directory()
	if err == nil {
		err = dir.RecordAdminAction(ctx, e)
	}
	if err != nil {
		h.Logger().Warn("directory: the journal line could not be written", "action", string(e.Action), "err", err)
	}
}
