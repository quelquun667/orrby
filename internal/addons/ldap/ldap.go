// Package ldap is the directory addon (#304): people of Active Directory
// or of another LDAP server sign in to Orrby with their directory password,
// and a sync brings the people and the groups the administrator chose.
//
// It speaks LDAP and decides nothing: it hands the core what the directory
// says, through Host.Directory (a Snapshot, the domain's password rule) and
// PasswordVerifier, and the core creates, links or disables the accounts,
// holds a sync that would disable too many of them, and opens sessions.
//
// Security (plan v0.7 §2.1): TLS only (ldaps://, or ldap:// with StartTLS,
// never plain, never InsecureSkipVerify); every value from a person goes
// through ldap.EscapeFilter; an empty password is refused before any call;
// the bind of a person is on a fresh connection; the service account's
// password is in the vault, never returned, and erased when the servers,
// the custom CA or the service account change.
package ldap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
)

// ID is the directory addon's id.
const ID = "ldap"

// secretField holds the service account's password, with the servers it
// was given for.
const secretField = "bind_password"

// maxBinds bounds the sign-ins checked against the directory at once
// (plan v0.7 §1.3); beyond, VerifyBusy.
const maxBinds = 8

// Addon is the directory addon.
type Addon struct {
	mu       sync.Mutex
	host     addon.Host
	settings Settings
	status   Status
	lastRun  time.Time

	binds  chan struct{}
	syncMu sync.Mutex

	// groups caches, outside AD, the members of each group for the
	// sign-ins (F5 of the review): 5 minutes, emptied by a sync and by
	// new settings.
	groups *groupCache
	// clock and pause are the floor of a refused sign-in (minRefusal),
	// replaced by the tests.
	clock func() time.Time
	pause func(ctx context.Context, d time.Duration)
}

// New returns a directory addon, not started.
func New() *Addon {
	return &Addon{binds: make(chan struct{}, maxBinds), groups: &groupCache{}, clock: time.Now, pause: sleepCtx}
}

// sleepCtx waits d, or until ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// The reasons of a directory.ldap_secret_cleared line.
const (
	reasonByHand          = "by_hand"
	reasonSettingsChanged = "settings_changed"
)

// maxAuditTarget bounds the servers written to the journal (audit's
// MaxDetailString).
const maxAuditTarget = 256

// recordAdmin writes e to the core's journal (area "directory"). The
// action is already done: a line that cannot be written is logged.
func recordAdmin(ctx context.Context, h addon.Host, e addon.DirectoryEvent) {
	if len(e.Target) > maxAuditTarget {
		cut := maxAuditTarget
		for cut > 0 && !utf8.RuneStart(e.Target[cut]) {
			cut--
		}
		e.Target = e.Target[:cut]
	}
	dir, err := h.Directory()
	if err == nil {
		err = dir.RecordAdminAction(ctx, e)
	}
	if err != nil {
		h.Logger().Warn("directory: the journal line could not be written", "action", string(e.Action), "err", err)
	}
}

var (
	_ addon.Addon            = (*Addon)(nil)
	_ addon.Configurable     = (*Addon)(nil)
	_ addon.PasswordVerifier = (*Addon)(nil)
	_ addon.SyncRecorder     = (*Addon)(nil)
	_ addon.Router           = (*Addon)(nil)
)

// Manifest describes the directory addon: no table, one task (the sync,
// checked every minute, run at the set interval).
func (a *Addon) Manifest() addon.Manifest {
	return addon.Manifest{
		ID:             ID,
		NameKey:        "addon_ldap_name",
		DescriptionKey: "addon_ldap_description",
		Version:        "0.1.0",
		// Measured on 2026-11-26: 51.8 MB resident without the component,
		// 54.1 to 55.2 MB with it set up and synced: about 3 MiB.
		Idle:         addon.IdleCost{MemoryBytes: 3 << 20, Tasks: 1},
		Capabilities: []string{addon.CapDirectory},
		ForServer:    true,
	}
}

// Migrations: none, the addon has no table.
func (a *Addon) Migrations() fs.FS { return nil }

// Start keeps the host and starts the sync task; the settings come with
// Apply, which the core calls right after.
func (a *Addon) Start(_ context.Context, h addon.Host) error {
	a.mu.Lock()
	a.host, a.status, a.lastRun = h, Status{}, time.Time{}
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

// Apply switches to settings that passed Validate. When the servers, the
// custom CA or the service account's DN are not the ones the service
// account's password was given for, the password is erased: it is never
// sent to another server than the one it was typed for, nor to one checked
// against another CA (plan v0.7 §2.1; owner's decision, 2026-11-26: a new
// CA would let whoever holds the server's name on the network take it).
func (a *Addon) Apply(ctx context.Context, settings json.RawMessage) error {
	s, err := ParseSettings(settings)
	if err != nil {
		return err
	}
	h, _, err := a.running()
	if err != nil {
		return err
	}
	if _, err := password(ctx, h, s); err != nil && !errors.Is(err, errNoPassword) {
		return err
	}
	a.mu.Lock()
	a.settings = s
	a.mu.Unlock()
	a.groups.clear()
	return nil
}

// stored is the vault's value: the password and what it was given for,
// the servers, the SHA-256 of the custom CA and the service account's DN
// (binding).
type stored struct {
	Servers  []string `json:"servers"`
	CA       string   `json:"ca"`
	BindDN   string   `json:"bindDn"`
	Password string   `json:"password"`
}

// binding is what the service password is tied to: the servers, the
// SHA-256 of the custom CA ("" for none) and the service account's DN. A
// password is only ever sent with the binding it was typed for. Pure.
func binding(s Settings) stored {
	ca := ""
	if c := strings.TrimSpace(s.CACert); c != "" {
		sum := sha256.Sum256([]byte(c))
		ca = hex.EncodeToString(sum[:])
	}
	return stored{Servers: s.Servers, CA: ca, BindDN: s.BindDN}
}

// sameBinding reports whether v was given for s's servers, CA and service
// account. Pure.
func sameBinding(v stored, s Settings) bool {
	b := binding(s)
	return sameServers(v.Servers, b.Servers) && v.CA == b.CA && v.BindDN != "" && v.BindDN == b.BindDN
}

// errPasswordOther: a password is stored, but for other servers, another
// CA or another service account; Test asks for it again.
var errPasswordOther = fmt.Errorf("%w for these settings", errNoPassword)

// password returns the service account's password for s, and erases it
// when it was given for another binding: errNoPassword then.
func password(ctx context.Context, h addon.Host, s Settings) (string, error) {
	return readPassword(ctx, h, s, true)
}

// readPassword is password; without erase, a password given for another
// binding is only not returned (Test of settings not saved yet), with
// errPasswordOther.
func readPassword(ctx context.Context, h addon.Host, s Settings, erase bool) (string, error) {
	sec, err := h.Secrets().Get(ctx, secretField)
	if errors.Is(err, addon.ErrNotFound) {
		return "", errNoPassword
	}
	if err != nil {
		return "", err
	}
	var v stored
	if json.Unmarshal([]byte(sec.Reveal()), &v) != nil || v.Password == "" || !sameBinding(v, s) {
		if !erase {
			return "", errPasswordOther
		}
		if err := h.Secrets().Delete(ctx, secretField); err != nil {
			return "", fmt.Errorf("ldap: erase the service password: %w", err)
		}
		h.Logger().Warn("the directory servers, CA or service account changed: the service account's password was erased")
		recordAdmin(ctx, h, addon.DirectoryEvent{Action: addon.DirectoryLDAPSecretCleared, Reason: reasonSettingsChanged})
		return "", errNoPassword
	}
	return v.Password, nil
}

// setPassword stores the service account's password for the current
// servers, CA and service account.
func setPassword(ctx context.Context, h addon.Host, s Settings, pw string) error {
	v := binding(s)
	v.Password = pw
	//nolint:gosec // G117: this JSON goes to the vault (Host.Secrets), never to a response or a log
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return h.Secrets().Put(ctx, secretField, addon.NewSecret(string(b)))
}

// sameServers compares two lists of servers, as ParseServer writes them,
// in order. Pure.
func sameServers(a, b []string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	for i := range a {
		ua, ka := ParseServer(a[i])
		ub, kb := ParseServer(b[i])
		if ka != "" || kb != "" || ua.String() != ub.String() {
			return false
		}
	}
	return true
}

// Status is what GET /api/v1/addons/ldap/status says of the sync
// (LdapStatus in web/src/lib/api/types.ts).
type Status struct {
	PasswordSet bool `json:"passwordSet"`
	// LastSync is when the last sync ended, ok or not; nil before any.
	LastSync *time.Time `json:"lastSync"`
	// LastError is the message key of the last sync's failure, "" when it
	// worked.
	LastError string `json:"lastError"`
	// Failures counts the syncs that failed in a row (a banner shows
	// from 3).
	Failures int `json:"failures"`
	// Report is the last applied or held sync.
	Report *Report `json:"report"`
	// History is the latest syncs, the newest first, at most maxHistory
	// (the screen's "Latest syncs"); it starts again with the process.
	History []Run `json:"history"`
}

// maxHistory is how many syncs Status.History keeps.
const maxHistory = 8

// Run is one sync of the history (LdapSyncRun in types.ts): when it ended,
// the message key of its failure ("" when it worked), and its report (nil
// when it failed).
type Run struct {
	At     time.Time `json:"at"`
	Error  string    `json:"error"`
	Report *Report   `json:"report"`
}

// Report is addon.SyncReport as the routes send it (LdapSyncReport in
// web/src/lib/api/types.ts).
type Report struct {
	Held          bool `json:"held"`
	WouldDisable  int  `json:"wouldDisable"`
	Created       int  `json:"created"`
	Updated       int  `json:"updated"`
	Disabled      int  `json:"disabled"`
	Reenabled     int  `json:"reenabled"`
	Missing       int  `json:"missing"`
	Conflicts     int  `json:"conflicts"`
	GroupsCreated int  `json:"groupsCreated"`
	GroupsUpdated int  `json:"groupsUpdated"`
}

func toReport(r addon.SyncReport) Report {
	return Report{Held: r.Held, WouldDisable: r.WouldDisable, Created: r.Created, Updated: r.Updated,
		Disabled: r.Disabled, Reenabled: r.Reenabled, Missing: r.Missing, Conflicts: r.Conflicts,
		GroupsCreated: r.GroupsCreated, GroupsUpdated: r.GroupsUpdated}
}

// tick runs the sync once its interval passed.
func (a *Addon) tick(ctx context.Context) {
	a.mu.Lock()
	s, last, h := a.settings, a.lastRun, a.host
	a.mu.Unlock()
	if h == nil || !s.Configured() || (!last.IsZero() && h.Now().Sub(last) < s.Interval()) {
		return
	}
	if _, err := a.Sync(ctx); err != nil && !errors.Is(err, errSyncRunning) {
		h.Logger().Warn("directory sync failed", "err", err)
	}
}

var errSyncRunning = errors.New("ldap: a sync is already running")

// Sync reads the directory and hands it to the core, which decides
// everything (the brake, the conflicts, the rescue admin; "Apply anyway"
// on a held sync is the core's own admin route). A failure hands nothing:
// the core disables no one.
func (a *Addon) Sync(ctx context.Context) (addon.SyncReport, error) {
	if !a.syncMu.TryLock() {
		return addon.SyncReport{}, errSyncRunning
	}
	defer a.syncMu.Unlock()
	h, s, err := a.running()
	if err != nil {
		return addon.SyncReport{}, err
	}
	a.groups.clear()
	rep, key, err := a.sync(ctx, h, s)
	now := h.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lastRun = now
	a.status.LastSync = &now
	a.status.LastError = key
	run := Run{At: now, Error: key}
	if err == nil {
		r := toReport(rep)
		run.Report = &r
	}
	// A new slice each time: statusNow hands out copies, never this one.
	a.status.History = append([]Run{run}, a.status.History...)
	if len(a.status.History) > maxHistory {
		a.status.History = a.status.History[:maxHistory]
	}
	if err != nil {
		a.status.Failures++
		return addon.SyncReport{}, err
	}
	a.status.Failures = 0
	a.status.Report = run.Report
	return rep, nil
}

// RecordAppliedSync adds to the history (and to the last report) the sync an
// administrator applied anyway after the brake held it (addon.SyncRecorder).
// It leaves the last sync's date, its error and the failures count as they
// are: nothing was read from the directory.
func (a *Addon) RecordAppliedSync(at time.Time, rep addon.SyncReport) {
	r := toReport(rep)
	a.mu.Lock()
	defer a.mu.Unlock()
	// A new slice each time: statusNow hands out copies, never this one.
	a.status.History = append([]Run{{At: at, Report: &r}}, a.status.History...)
	if len(a.status.History) > maxHistory {
		a.status.History = a.status.History[:maxHistory]
	}
	a.status.Report = &r
}

// The message keys of a failed sync or test (LdapProblem in types.ts).
const (
	keyNotConfigured = "addon_ldap_not_configured"
	keyNoPassword    = "addon_ldap_no_password"    //nolint:gosec // G101: a message key, not a credential
	keyPasswordAgain = "addon_ldap_password_again" //nolint:gosec // G101: a message key, not a credential
	keyUnreachable   = "addon_ldap_unreachable"
	keyTLS           = "addon_ldap_tls"
	keyBind          = "addon_ldap_bind"
	keySearch        = "addon_ldap_search"
	keyGroupMissing  = "addon_ldap_group_missing"
	keyTooMany       = "addon_ldap_too_many"
	keyCore          = "addon_ldap_core"
)

// problem names an error for the screen.
func problem(err error) string {
	var te *errTLS
	var be *errBind
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errNoPassword):
		return keyNoPassword
	case errors.As(err, &te):
		return keyTLS
	case errors.As(err, &be):
		if unreachable(be.err) {
			return keyUnreachable
		}
		return keyBind
	case errors.Is(err, errGroupMissing):
		return keyGroupMissing
	case errors.Is(err, errTooMany):
		return keyTooMany
	case unreachable(err):
		return keyUnreachable
	}
	return keySearch
}

func (a *Addon) sync(ctx context.Context, h addon.Host, s Settings) (addon.SyncReport, string, error) {
	if !s.Configured() {
		return addon.SyncReport{}, keyNotConfigured, errors.New("ldap: no server set")
	}
	dir, err := h.Directory()
	if err != nil {
		return addon.SyncReport{}, keyCore, err
	}
	pw, err := password(ctx, h, s)
	if err != nil {
		return addon.SyncReport{}, problem(err), err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	c, done, err := serviceConn(ctx, s, pw)
	if err != nil {
		return addon.SyncReport{}, problem(err), err
	}
	defer done()
	r := &reader{c: c, s: s, now: h.Now()}
	snap, err := r.snapshot()
	if err != nil {
		return addon.SyncReport{}, problem(err), err
	}
	if s.Kind == KindAD {
		// The domain's rule is the concern of #307; a failure to read it
		// does not stop the sync.
		if d, err := r.domain(); err == nil && d.hasRules {
			if err := dir.ReportPasswordPolicy(ctx, d.policy); err != nil {
				h.Logger().Warn("directory password rule not handed to the core", "err", err)
			}
		}
	}
	rep, err := dir.ApplySync(ctx, snap)
	if err != nil {
		return addon.SyncReport{}, keyCore, err
	}
	return rep, "", nil
}

// statusNow is the status with the vault's state.
func (a *Addon) statusNow(ctx context.Context) (Status, error) {
	h, s, err := a.running()
	if err != nil {
		return Status{}, err
	}
	_, perr := password(ctx, h, s)
	if perr != nil && !errors.Is(perr, errNoPassword) {
		return Status{}, perr
	}
	a.mu.Lock()
	st := a.status
	a.mu.Unlock()
	st.PasswordSet = perr == nil
	st.History = append([]Run{}, st.History...) // never null in the JSON
	if st.Report != nil {
		r := *st.Report
		st.Report = &r
	}
	return st, nil
}
