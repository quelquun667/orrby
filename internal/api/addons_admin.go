package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// Administration > Components (#118): every compiled addon with its state,
// what erasing one would delete, and the page's pending changes applied in
// one call. The registry (*addonhost.Registry) does the work through
// AddonAdmin; this file reads the requests and shapes the answers of
// web/src/lib/api/types.ts (AdminAddonsResponse, AddonImpact).

// The errors of AddonAdmin.ApplyChanges and AddonAdmin.Impact that refuse a
// request: nothing changed when one of them is returned.
var (
	// ErrAddonInvalid: no change, an id listed twice, an unknown action, or
	// data / confirmName where they do not belong (400 bad_request).
	ErrAddonInvalid = errors.New("addons: invalid change")
	// ErrAddonNotFound: no addon with this id in this build (404
	// addon_not_found).
	ErrAddonNotFound = errors.New("addons: no such addon in this build")
	// ErrAddonConfirmMismatch: an erase whose typed name is not the addon's
	// id (422 addon_confirm_mismatch).
	ErrAddonConfirmMismatch = errors.New("addons: the typed name is not the addon's id")
	// ErrAddonBusy: another change is running, or a start of the addon that
	// overran its time has not returned yet (409 addon_busy).
	ErrAddonBusy = errors.New("addons: another change is running")
	// ErrAddonNoData: an erase of an addon with nothing to erase, never
	// added or erased already (409 addon_no_data).
	ErrAddonNoData = errors.New("addons: nothing to erase")
	// ErrAddonChanged: a change chosen when the addon was in another state
	// than it is now (AddonChange.From), say an erase chosen on a removed
	// addon that another admin or the command added again since: erasing
	// would delete what was added meanwhile (409 addon_changed).
	ErrAddonChanged = errors.New("addons: the component was added or removed since the change was chosen")
	// ErrAddonOneDirectory: the change would leave the AD/LDAP directory
	// and Entra ID added together (409 addon_one_directory; owner's
	// decision, 2026-12-15).
	ErrAddonOneDirectory = errors.New("addons: one directory at a time")
	// ErrAddonUnknownTables: an erase of an addon whose prefix names tables
	// (or views, indexes, triggers) that its manifest does not own, left by
	// another version or made by hand: erasing would leave them or drop what
	// is not the addon's, so the whole plan is refused, nothing changed nor
	// copied (409 addon_unknown_tables; the log names them).
	ErrAddonUnknownTables = errors.New("addons: the database holds tables named like the component's that it does not own")
)

// The values of AddonChange.From.
const (
	// AddonFromAdded: the addon was added (running, in error or waiting
	// for Tools) when the change was chosen.
	AddonFromAdded = "added"
	// AddonFromRemoved: it was not added: removed with its data kept, or
	// never added with some of its data left (links, secrets).
	AddonFromRemoved = "removed"
)

// AddonChange is one pending change of the Components page (AddonChange in
// types.ts). Data, ConfirmName and From are pointers so that a field sent
// where it does not belong is told apart from an absent one.
type AddonChange struct {
	ID string `json:"id"`
	// Action is "add" or "remove".
	Action string `json:"action"`
	// Data is "keep" or "erase", with remove only (keep when absent).
	Data *string `json:"data,omitempty"`
	// ConfirmName is the name typed to erase, with an erase only.
	ConfirmName *string `json:"confirmName,omitempty"`
	// From is the addon's state when the change was chosen (AddonFromAdded
	// or AddonFromRemoved): required with an erase, optional otherwise. A
	// plan with a change whose From is not the addon's state any more is
	// refused whole (ErrAddonChanged), before the copy and before anything
	// changes: an erase chosen on a removed addon never deletes what was
	// created after another admin added it again.
	From *string `json:"from,omitempty"`
	// AddedAt (erase only) is the addon's addedAt when the erase was chosen
	// (RFC 3339, as GET /admin/addons gives it), absent or null when it had
	// none (no row: only data left). With From, it tells the state seen
	// apart from the same state reached again: an erase chosen on a removed
	// addon that another admin added, filled and removed again since is
	// refused whole (ErrAddonChanged) when the addon's added_at differs.
	AddedAt *string `json:"addedAt,omitempty"`
}

// AddonInfo is one compiled addon, as the registry knows it.
type AddonInfo struct {
	ID, NameKey, DescriptionKey, Version string
	// MemoryBytes and Tasks are the manifest's idle cost.
	MemoryBytes int64
	Tasks       int
	NeedsTools  bool
	// Stored is the state of its addons row: "added", "removed" (its data
	// kept), or "" without a row (never added, or erased).
	Stored string
	// LastError is addons.last_error ("" when NULL).
	LastError string
	// AddedAt is addons.added_at: when it was last added (zero without row).
	AddedAt time.Time
	// Live is what the registry runs: AddonRunning, AddonInError, or
	// AddonAbsent (not started).
	Live AddonState
	// Reason says why, when Live is AddonInError.
	Reason string
	// Changing: a change of the registry is starting or stopping it right
	// now, so Live says nothing yet; the list shows its row's state.
	Changing bool
	// ForServer: its manifest marks it ForServer, so it has no "Who can
	// use it" (#78).
	ForServer bool
	// RequiredBy lists, for an added addon, the added addons that need it
	// (the rule of the removal's impact); nil otherwise.
	RequiredBy []string
}

// AddonChangeFailed is the error of an ApplyChanges that stopped on a
// change: the changes before it stay done, those after it did not run. Its
// Message is the answer's (500 internal), so that the admin knows what
// changed; the log has the cause.
type AddonChangeFailed struct {
	// Failed is the change that failed ("erase sample"), or "copy the
	// database first" when the copy failed and nothing changed.
	Failed string
	// Done is what the changes before it did ("notes running"); NotRun the
	// changes that did not run ("add tasks"); "" for none.
	Done, NotRun string
	// Backup is the copy of the database taken first ("" without one).
	Backup string
	Err    error
}

func (e *AddonChangeFailed) Error() string { return e.Err.Error() }
func (e *AddonChangeFailed) Unwrap() error { return e.Err }

// Message tells the admin what the apply did, without its cause (the log
// has it).
func (e *AddonChangeFailed) Message() string {
	var b strings.Builder
	fmt.Fprintf(&b, "The change stopped at %q, which failed (see the server log).", e.Failed)
	if e.Done == "" {
		b.WriteString(" Nothing was done before it.")
	} else {
		fmt.Fprintf(&b, " Done before it: %s.", e.Done)
	}
	if e.NotRun != "" {
		fmt.Fprintf(&b, " Not run: %s.", e.NotRun)
	}
	if e.Backup != "" {
		fmt.Fprintf(&b, " The database was copied first to <data>/backups/%s.", filepath.Base(e.Backup))
	}
	return b.String()
}

// AddonImpact is what erasing an addon would delete (AddonImpact in
// types.ts).
type AddonImpact struct {
	ID       string             `json:"id"`
	Counts   []AddonImpactCount `json:"counts"`
	Warnings []string           `json:"warnings"`
	// From and NoData are for the local command (orrby uninstall --erase),
	// not in the JSON: the addon's state as AddonChange.From names it, read
	// with the counts, and true when nothing of the addon is left to erase
	// (the erase would be refused with ErrAddonNoData).
	From   string `json:"-"`
	NoData bool   `json:"-"`
	// AddedAt is the addon's added_at read with the counts (RFC 3339, ""
	// without row), sent with the erase as AddonChange.AddedAt.
	AddedAt string `json:"-"`
}

// AddonImpactCount is one count of the removal dialog (AddonImpactCount).
type AddonImpactCount struct {
	// LabelKey is a message key of the web app that takes {count}.
	LabelKey string `json:"labelKey"`
	Count    int64  `json:"count"`
}

// AddonAdmin is Administration > Components as the API sees it
// (*addonhost.Registry). The registry given as Options.Addons serves these
// routes when it implements it too; the local command (#119) calls the same
// methods without HTTP.
type AddonAdmin interface {
	// Catalog lists the compiled addons with their stored and live state.
	Catalog(ctx context.Context) ([]AddonInfo, error)
	// Impact says what erasing the addon would delete, added or removed
	// with its data kept (ErrAddonNotFound for an addon not in this build).
	Impact(ctx context.Context, id string) (AddonImpact, error)
	// ApplyChanges checks the changes whole, then applies them in order in
	// one change of the registry, logged with actor ("user alex (1)"), and
	// returns the Catalog as that change left it (no other change runs in
	// between). When it returns an error that wraps one of the ErrAddon*
	// errors, nothing changed.
	ApplyChanges(ctx context.Context, actor string, changes []AddonChange) ([]AddonInfo, error)
}

// adminAddonJSON is one addon of GET /admin/addons (AdminAddon).
type adminAddonJSON struct {
	ID             string            `json:"id"`
	NameKey        string            `json:"nameKey"`
	DescriptionKey string            `json:"descriptionKey"`
	Version        string            `json:"version"`
	State          *string           `json:"state"`
	LastError      *string           `json:"lastError"`
	IdleCost       addonIdleCostJSON `json:"idleCost"`
	NeedsTools     bool              `json:"needsTools"`
	AddedAt        *string           `json:"addedAt"`
	// Audience is "people" or "server" (#78).
	Audience string `json:"audience"`
	// Access is who can use it (fillAddonAccess), null for a component
	// that serves the server.
	Access *addonAccessJSON `json:"access"`
	// RequiredBy lists the ids of the added components that need this one,
	// for an added one: removing it puts them in error. Never null: [] when
	// none, and for a component not added.
	RequiredBy []string `json:"requiredBy"`
}

// addonIdleCostJSON is AddonIdleCost.
type addonIdleCostJSON struct {
	MemoryBytes int64 `json:"memoryBytes"`
	Tasks       int   `json:"tasks"`
}

// adminAddonsJSON is AdminAddonsResponse.
type adminAddonsJSON struct {
	Addons         []adminAddonJSON `json:"addons"`
	ToolsAvailable bool             `json:"toolsAvailable"`
	// ToolsChecking: the Tools service is being checked, so toolsAvailable
	// is the last answer, which may change (#344).
	ToolsChecking bool `json:"toolsChecking"`
	// ToolsAnswered: a check of the Tools service has ended since Orrby
	// started, so toolsAvailable is a real answer, kept while toolsChecking
	// says the next check runs (#160). False until the first check ends,
	// then true until Orrby stops.
	ToolsAnswered bool `json:"toolsAnswered"`
	// ToolsUnneeded: the Tools container answers and no added component needs
	// it, so it keeps running for nothing and the page says how to stop it
	// (owner's decision, 2026-12-03: Orrby never stops a container itself).
	ToolsUnneeded bool `json:"toolsUnneeded"`
}

// applyAddonsJSON is ApplyAddonsRequest.
type applyAddonsJSON struct {
	Changes []AddonChange `json:"changes"`
}

// notStarted is the lastError of an addon marked added that the registry
// does not run: the addons table could not be read at boot, or a change is
// starting it right now.
const notStarted = "not started: add it again, or restart Orrby"

// adminAddonOf decides how the page shows one addon. The addons row says
// whether it is listed as added; the registry says how it runs:
//
//   - no row: never added, or erased (state null);
//   - removed: its data kept (state "removed");
//   - added and running: "added", or "waiting_tools" when it needs the
//     Tools service and the service does not answer;
//   - added and being started or stopped by a change: "added";
//   - added but in error, or not run at all: "error", with why.
func adminAddonOf(a AddonInfo, toolsAvailable bool) adminAddonJSON {
	out := adminAddonJSON{
		ID: a.ID, NameKey: a.NameKey, DescriptionKey: a.DescriptionKey, Version: a.Version,
		IdleCost:   addonIdleCostJSON{MemoryBytes: a.MemoryBytes, Tasks: a.Tasks},
		NeedsTools: a.NeedsTools,
		Audience:   audiencePeople,
		RequiredBy: []string{},
	}
	if a.Stored == "added" && len(a.RequiredBy) > 0 {
		out.RequiredBy = slices.Clone(a.RequiredBy)
	}
	if a.ForServer {
		out.Audience = audienceServer
	}
	if a.Stored == "" {
		return out
	}
	at := isoTime(a.AddedAt.Unix())
	out.AddedAt = &at
	state := "removed"
	if a.Stored == "added" {
		switch {
		case a.Live == AddonRunning && a.NeedsTools && !toolsAvailable:
			state = "waiting_tools"
		case a.Live == AddonRunning:
			state = "added"
		case a.Changing:
			// Being started (or started again) or stopped by the change
			// that runs: added, as its row says, until that change ends.
			state = "added"
		default:
			state = "error"
			why := cmp.Or(a.LastError, notStarted)
			if a.Live == AddonInError {
				why = cmp.Or(a.Reason, why)
			}
			out.LastError = &why
		}
	}
	out.State = &state
	return out
}

// addonAdmin returns the registry's Administration side, or nil when there
// is none (tests without addons).
// AddonRow is one addon as Administration > Components shows it, for the
// local command (orrby list, #119).
type AddonRow struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	// State is the page's: "" (never added, or erased), "added",
	// "waiting_tools", "error" or "removed".
	State string `json:"state"`
	// LastError says why, with "error".
	LastError string `json:"lastError,omitempty"`
	// AddedAt is when it was last added (RFC 3339), "" without row: what
	// an erase saved while Orrby is stopped expects (AddonChange.AddedAt).
	AddedAt string `json:"addedAt,omitempty"`
}

// AddonRows turns infos (AddonAdmin.Catalog or ApplyChanges) into the rows
// the page shows, sorted by id, with the same states.
func (s *Server) AddonRows(_ context.Context, infos []AddonInfo) []AddonRow {
	list := s.adminAddonsWith(infos, s.toolsState)
	out := make([]AddonRow, 0, len(list.Addons))
	for _, a := range list.Addons {
		row := AddonRow{ID: a.ID, Version: a.Version}
		if a.State != nil {
			row.State = *a.State
		}
		if a.LastError != nil {
			row.LastError = *a.LastError
		}
		if a.AddedAt != nil {
			row.AddedAt = *a.AddedAt
		}
		out = append(out, row)
	}
	return out
}

func (s *Server) addonAdmin() AddonAdmin {
	a, _ := s.addons.(AddonAdmin)
	return a
}

// adminAddons builds GET /admin/addons: every compiled addon, sorted by id,
// with who can use each one that serves people.
func (s *Server) adminAddons(ctx context.Context) (adminAddonsJSON, error) {
	admin := s.addonAdmin()
	if admin == nil {
		return s.adminAddonsWith(nil, s.toolsState), nil
	}
	infos, err := admin.Catalog(ctx)
	if err != nil {
		return adminAddonsJSON{}, fmt.Errorf("list the addons: %w", err)
	}
	out := s.adminAddonsWith(infos, s.toolsState)
	if err := s.fillAddonAccess(ctx, &out); err != nil {
		return adminAddonsJSON{}, err
	}
	return out, nil
}

// adminAddonsWith shapes the catalog as AdminAddonsResponse. toolsState is
// how the Tools service is asked, once: the last answer and whether a check
// runs. No request of the Components page waits for a health check of the
// Tools service, which in Docker without the Tools container waits for a DNS
// lookup that times out (#301, #344): the page answers at once and asks
// again while a check runs.
func (s *Server) adminAddonsWith(infos []AddonInfo, toolsState func() (available, checking bool)) adminAddonsJSON {
	out := adminAddonsJSON{Addons: []adminAddonJSON{}}
	var checking bool
	// Read before the state: an answer known then is the one toolsState
	// gives, never a later one that its "available" would not match.
	out.ToolsAnswered = s.tools.Answered()
	out.ToolsAvailable, checking = toolsState()
	slices.SortFunc(infos, func(a, b AddonInfo) int { return cmp.Compare(a.ID, b.ID) })
	for _, a := range infos {
		out.Addons = append(out.Addons, adminAddonOf(a, out.ToolsAvailable))
	}
	out.ToolsUnneeded = toolsUnneeded(s.tools.Remote(), out.ToolsAvailable, out.Addons)
	out.ToolsChecking = toolsAwaited(out.Addons, checking, out.ToolsUnneeded)
	return out
}

// toolsUnneeded decides whether the page tells the administrator that the
// Tools container can go: it is a container of its own (container, not the
// ffmpeg inside Orrby), it answers (answers, as of its last check), and no
// component that needs it is listed as added, whatever its state (running,
// waiting for Tools or in error: it comes back to use the container once
// fixed). A component removed, with its data kept or not, or never added,
// does not need it.
func toolsUnneeded(container, answers bool, addons []adminAddonJSON) bool {
	if !container || !answers {
		return false
	}
	for _, a := range addons {
		if !a.NeedsTools || a.State == nil {
			continue
		}
		switch *a.State {
		case "added", "waiting_tools", "error":
			return false
		}
	}
	return true
}

// toolsAwaited: the page has something to wait for only when a check of the
// Tools service runs and its answer can change what the page shows: a
// component of the list waits for that service (#344), or the page says the
// Tools container is no longer needed (unneeded). That notice comes from the
// last answer, which nothing else asks again once no component uses the
// service: after the container is stopped, the check is what takes the
// notice away. Otherwise the page reads nothing again.
func toolsAwaited(addons []adminAddonJSON, checking, unneeded bool) bool {
	if !checking {
		return false
	}
	if unneeded {
		return true
	}
	for _, a := range addons {
		if a.State != nil && *a.State == "waiting_tools" {
			return true
		}
	}
	return false
}

// toolsState is the last answer of the Tools service, and whether a check
// runs: a stale answer is checked again in the background, one check at a
// time (tools.Client.Status).
func (s *Server) toolsState() (available, checking bool) { return s.tools.Status() }

// listAddons: GET /admin/addons (AdminAddonsResponse).
func (s *Server) listAddons(w http.ResponseWriter, r *http.Request) {
	out, err := s.adminAddons(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// addonImpact: GET /admin/addons/{id}/impact (AddonImpact).
func (s *Server) addonImpact(w http.ResponseWriter, r *http.Request) {
	admin := s.addonAdmin()
	if admin == nil {
		WriteAddonNotFound(w)
		return
	}
	imp, err := admin.Impact(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, ErrAddonNotFound) {
		WriteAddonNotFound(w)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, imp)
}

// addonChangesErase reports whether changes erase the data of an addon:
// one of them asks data "erase", whatever its action and the state it was
// chosen from (the registry's check of the typed name reads the same
// field, so no erase goes through unconfirmed). Pure.
func addonChangesErase(changes []AddonChange) bool {
	for _, c := range changes {
		if c.Data != nil && *c.Data == "erase" {
			return true
		}
	}
	return false
}

// applyAddons: POST /admin/addons/apply (ApplyAddonsRequest), the page's
// "Save": the changes in one call, then the new AdminAddonsResponse.
func (s *Server) applyAddons(w http.ResponseWriter, r *http.Request) {
	var in applyAddonsJSON
	if !decodeJSON(w, r, &in) {
		return
	}
	admin := s.addonAdmin()
	if admin == nil {
		WriteAddonNotFound(w)
		return
	}
	sess := currentSession(r)
	// An erase deletes for good: it asks a recent confirmation as the other
	// sensitive actions do, the whole request refused before the copy of
	// the database and before anything changes (owner's decision,
	// 2026-12-03). A removal that keeps the data does not: adding the addon
	// again brings everything back.
	if addonChangesErase(in.Changes) && !s.recentlyConfirmed(w, r, sess) {
		return
	}
	u := sess.user
	actor := fmt.Sprintf("user %s (%d)", u.Username, u.ID)
	infos, err := admin.ApplyChanges(r.Context(), actor, in.Changes)
	if err != nil {
		writeAddonChangeError(w, r, s, err)
		return
	}
	s.auditAloneAll(r, addonChangeEvents(in.Changes)) // #277
	out := s.adminAddonsWith(infos, s.toolsState)
	if err := s.fillAddonAccess(r.Context(), &out); err != nil {
		// #78: the changes are made and journaled; a failed reading of the
		// rules after them does not undo them, so it is no failure of the
		// apply. The list goes out with each component's audience (which
		// reads nothing) and no access (null) on any of them: the page reads
		// it again rather than take null for a component of the server.
		s.logger.WarnContext(r.Context(), "apply: the access rules could not be read after the changes",
			slog.String("request_id", middleware.GetReqID(r.Context())),
			slog.String("error", err.Error()))
		for i := range out.Addons {
			out.Addons[i].Access = nil
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// writeAddonChangeError answers a refused or failed apply.
func writeAddonChangeError(w http.ResponseWriter, r *http.Request, s *Server, err error) {
	var failed *AddonChangeFailed
	switch {
	case errors.Is(err, ErrAddonInvalid):
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrAddonNotFound):
		WriteAddonNotFound(w)
	case errors.Is(err, ErrAddonConfirmMismatch):
		writeError(w, http.StatusUnprocessableEntity, "addon_confirm_mismatch",
			"Type the component's name to erase its data. Nothing was changed.")
	case errors.Is(err, ErrAddonBusy):
		writeError(w, http.StatusConflict, "addon_busy",
			"Another change of the components is running. Try again when it is done.")
	case errors.Is(err, ErrAddonNoData):
		writeError(w, http.StatusConflict, "addon_no_data",
			"There is no data of this component to erase: it was never added, or its data is erased already. Nothing was changed.")
	case errors.Is(err, ErrAddonChanged):
		writeError(w, http.StatusConflict, "addon_changed",
			"A component was added or removed since its change was chosen (another administrator, or the orrby command). Nothing was changed. Read the list again, then choose again.")
	case errors.Is(err, ErrAddonOneDirectory):
		writeError(w, http.StatusConflict, "addon_one_directory",
			"One directory at a time: remove the AD/LDAP directory or Entra ID first. With Entra Connect, the AD/LDAP directory already reads your accounts. Nothing was changed.")
	case errors.Is(err, ErrAddonUnknownTables):
		writeError(w, http.StatusConflict, "addon_unknown_tables",
			"The database holds tables named like a component to erase that it does not own (left by another version of it, or made by hand): the server log names them. Nothing was changed or erased. Remove it with its data kept for now; to erase it, those tables have to go first, with Orrby stopped and the database backed up.")
	case errors.As(err, &failed):
		s.logger.ErrorContext(r.Context(), "request failed",
			slog.String("request_id", middleware.GetReqID(r.Context())),
			slog.String("path", redactPath(r.URL.Path)),
			slog.String("error", err.Error()))
		writeError(w, http.StatusInternalServerError, "internal", failed.Message())
	default:
		s.internalError(w, r, err)
	}
}
