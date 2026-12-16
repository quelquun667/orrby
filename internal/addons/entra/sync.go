package entra

import (
	"context"
	"errors"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// Status is what GET /api/v1/addons/entra/status says (EntraStatus in
// web/src/lib/api/types.ts). It never holds the secret nor the token.
type Status struct {
	SecretSet       bool   `json:"secretSet"`
	SecretExpiresOn string `json:"secretExpiresOn"`
	SecretExpiry    string `json:"secretExpiry"`
	// Running: a sync runs, or "Sync now" asked for one.
	Running bool `json:"running"`
	// LastSync is when the last sync ended, ok or not; nil before any.
	LastSync *time.Time `json:"lastSync"`
	// LastError is the key of the last sync's failure, "" when it worked.
	LastError string `json:"lastError"`
	// RetryAt is the next try after a 429 of the running sync.
	RetryAt *time.Time `json:"retryAt,omitempty"`
	// Failures counts the syncs that failed in a row.
	Failures int     `json:"failures"`
	Report   *Report `json:"report"`
	// History is the latest syncs, the newest first (8 at most).
	History []Run `json:"history"`
	// Groups are the names and sizes of the last read that worked.
	Groups []GroupState `json:"groups"`
	// AdminGroup is the administrators group of the last read that worked,
	// apart from Groups: nil without one, or before any read.
	AdminGroup    *GroupState `json:"adminGroup"`
	GuestsSkipped int         `json:"guestsSkipped"`
}

// GroupState is one synced group of the last read.
type GroupState struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	People  int    `json:"people"`
	Missing bool   `json:"missing"`
}

// maxHistory is how many syncs Status.History keeps.
const maxHistory = 8

// Run is one sync of the history (LdapSyncRun in types.ts).
type Run struct {
	At     time.Time `json:"at"`
	Error  string    `json:"error"`
	Report *Report   `json:"report"`
}

// Report is addon.SyncReport as the routes send it (LdapSyncReport, plus
// heldFor).
type Report struct {
	Held          bool     `json:"held"`
	HeldFor       []string `json:"heldFor"`
	WouldDisable  int      `json:"wouldDisable"`
	Created       int      `json:"created"`
	Updated       int      `json:"updated"`
	Disabled      int      `json:"disabled"`
	Reenabled     int      `json:"reenabled"`
	Missing       int      `json:"missing"`
	Conflicts     int      `json:"conflicts"`
	GroupsCreated int      `json:"groupsCreated"`
	GroupsUpdated int      `json:"groupsUpdated"`
}

func toReport(r addon.SyncReport) Report {
	held := append([]string{}, r.HeldFor...)
	return Report{Held: r.Held, HeldFor: held, WouldDisable: r.WouldDisable, Created: r.Created, Updated: r.Updated,
		Disabled: r.Disabled, Reenabled: r.Reenabled, Missing: r.Missing, Conflicts: r.Conflicts,
		GroupsCreated: r.GroupsCreated, GroupsUpdated: r.GroupsUpdated}
}

// tick writes the secret's warning once a day, then runs the sync once
// its interval passed, with a secret that has not expired.
func (a *Addon) tick(ctx context.Context) {
	a.mu.Lock()
	s, last, h := a.settings, a.lastRun, a.host
	a.mu.Unlock()
	if h == nil {
		return
	}
	now := h.Now()
	expiry := SecretExpiry(now, s.SecretExpiresOn)
	if expiry != "" {
		day := now.UTC().Format(dateLayout)
		a.mu.Lock()
		first := a.warnedDay != day
		a.warnedDay = day
		a.mu.Unlock()
		if first {
			recordAdmin(ctx, h, addon.DirectoryEvent{Action: addon.DirectoryEntraSecretExpiring,
				Target: s.SecretExpiresOn, Reason: expiry})
		}
	}
	if expiry == "expired" {
		a.mu.Lock()
		a.status.LastError = keySecretExpired
		a.mu.Unlock()
		return
	}
	if !s.Configured() || (!last.IsZero() && now.Sub(last) < s.Interval()) {
		return
	}
	if _, err := readSecret(ctx, h, s, true); err != nil {
		return
	}
	if _, err := a.Sync(ctx); err != nil && !errors.Is(err, errSyncRunning) {
		h.Logger().Warn("entra sync failed", "problem", keyOf(err), "code", codeOf(err))
	}
}

// codeOf is the AADSTS code of err, "" for none.
func codeOf(err error) string {
	var p *problemErr
	if errors.As(err, &p) {
		return p.code
	}
	return ""
}

var errSyncRunning = errors.New("entra: a sync is already running")

// Sync reads Graph and hands the whole read to the core, which decides
// everything (the first sync held as a preview, the brake, the conflicts).
// A failure hands nothing: the core disables no one.
func (a *Addon) Sync(ctx context.Context) (addon.SyncReport, error) {
	if !a.syncMu.TryLock() {
		return addon.SyncReport{}, errSyncRunning
	}
	defer a.syncMu.Unlock()
	h, s, err := a.running()
	if err != nil {
		return addon.SyncReport{}, err
	}
	a.mu.Lock()
	a.status.Running = true
	a.mu.Unlock()
	rep, groups, admin, skipped, err := a.sync(ctx, h, s)
	now := h.Now()
	key := keyOf(err)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status.Running, a.status.RetryAt = false, nil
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
	a.status.Groups, a.status.AdminGroup, a.status.GuestsSkipped = groups, admin, skipped
	return rep, nil
}

// RecordAppliedSync adds to the history the sync an administrator applied
// anyway after the core held it (addon.SyncRecorder).
func (a *Addon) RecordAppliedSync(at time.Time, rep addon.SyncReport) {
	r := toReport(rep)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status.History = append([]Run{{At: at, Report: &r}}, a.status.History...)
	if len(a.status.History) > maxHistory {
		a.status.History = a.status.History[:maxHistory]
	}
	a.status.Report = &r
}

// session is what one sync or one test talks to Graph with: a client of its
// own and a token source, made for it and dropped after. A sync tries a
// request up to MaxTries times; interactive (Test, the search of groups)
// gives up sooner, as an administrator waits for the answer.
func (a *Addon) session(h addon.Host, s Settings, secret string, interactive bool) (*reader, error) {
	ep, roots, ok := a.resolve(s.Cloud)
	if !ok {
		return nil, fail(keyNotConfigured)
	}
	client := newClient(roots)
	tok := newTokenSource(ep, s.TenantID, s.ClientID, secret, client, a.wait, h.Now)
	r := newReader(ep, client, tok, a.wait, h.Now)
	if interactive {
		tok.retry, r.retry = interactiveRetry, interactiveRetry
	}
	if !interactive {
		// RetryAt is the next try of the running sync: Test and the search
		// of groups must not write it.
		r.onRetry = func(at time.Time) {
			a.mu.Lock()
			a.status.RetryAt = &at
			a.mu.Unlock()
		}
	}
	return r, nil
}

func (a *Addon) sync(ctx context.Context, h addon.Host, s Settings) (addon.SyncReport, []GroupState, *GroupState, int, error) {
	if !s.Configured() {
		return addon.SyncReport{}, nil, nil, 0, fail(keyNotConfigured)
	}
	if SecretExpiry(h.Now(), s.SecretExpiresOn) == "expired" {
		return addon.SyncReport{}, nil, nil, 0, fail(keySecretExpired)
	}
	dir, err := h.Directory()
	if err != nil {
		return addon.SyncReport{}, nil, nil, 0, fail(keyCore)
	}
	secret, err := readSecret(ctx, h, s, true)
	if err != nil {
		return addon.SyncReport{}, nil, nil, 0, fail(keyNoSecret)
	}
	ctx, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()
	r, err := a.session(h, s, secret, false)
	if err != nil {
		return addon.SyncReport{}, nil, nil, 0, err
	}
	groups, adminIDs, admin, err := r.read(ctx, s)
	if err != nil {
		return addon.SyncReport{}, nil, nil, 0, err
	}
	snap, st, err := ToSnapshot(r.people, groups, adminIDs, s)
	if err != nil {
		return addon.SyncReport{}, nil, nil, 0, err
	}
	rep, err := dir.ApplySync(ctx, snap)
	if err != nil {
		h.Logger().Warn("entra: the core did not take the sync", "err", err)
		return addon.SyncReport{}, nil, nil, 0, fail(keyCore)
	}
	return rep, groupStates(s, groups), admin, st.GuestsSkipped, nil
}

// groupStates are the synced groups of a read, in the settings' order: a
// group not found is missing. Pure.
func groupStates(s Settings, groups []GraphGroup) []GroupState {
	byID := make(map[string]GraphGroup, len(groups))
	for _, g := range groups {
		byID[g.ID] = g
	}
	out := make([]GroupState, 0, len(s.Groups))
	for _, id := range s.Groups {
		g, ok := byID[id]
		out = append(out, GroupState{ID: id, Name: g.DisplayName, People: len(g.MemberIDs), Missing: !ok})
	}
	return out
}

// statusNow is the status with the vault's state.
func (a *Addon) statusNow(ctx context.Context) (Status, error) {
	h, s, err := a.running()
	if err != nil {
		return Status{}, err
	}
	_, serr := readSecret(ctx, h, s, true)
	if serr != nil && !errors.Is(serr, errNoSecret) {
		return Status{}, serr
	}
	a.mu.Lock()
	st := a.status
	a.mu.Unlock()
	st.SecretSet = serr == nil
	st.SecretExpiresOn = s.SecretExpiresOn
	st.SecretExpiry = SecretExpiry(h.Now(), s.SecretExpiresOn)
	st.History = append([]Run{}, st.History...) // never null in the JSON
	st.Groups = append([]GroupState{}, st.Groups...)
	if st.AdminGroup != nil {
		g := *st.AdminGroup
		st.AdminGroup = &g
	}
	if st.Report != nil {
		r := *st.Report
		st.Report = &r
	}
	return st, nil
}
