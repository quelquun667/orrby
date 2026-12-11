package api

// Orrby's address (#95): ORRBY_BASE_URL when it is set, else the address an
// administrator saved in Administration > Security (the settings key
// base_url), else none. Whatever reads it reads baseURL() on each request
// (an atomic load, no lock, no database): a change applies from the answer
// of PUT /admin/base-url or of `orrby admin reset-address`, without a
// restart. Without an address, Orrby behaves as before 1.8.0.

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/db/store"
)

// baseURLSetting is the settings key of the saved address, kept in its
// normalized form (config.ParseBaseURL). A backup carries it, and a restore
// keeps it unless the assistant was told otherwise.
const baseURLSetting = "base_url"

// effectiveBase is the address in effect: env (ORRBY_BASE_URL) when set,
// else saved, else "" (none). Pure.
func effectiveBase(env, saved string) string {
	if env != "" {
		return env
	}
	return saved
}

// baseURL is Orrby's address in effect ("" when none): an accepted Origin,
// and https makes cookies Secure. Read it once per decision: two reads may
// differ when an administrator changes it meanwhile.
func (s *Server) baseURL() string {
	return effectiveBase(s.envBaseURL, s.savedBaseURL())
}

// savedBaseURL is the address saved in Administration > Security, "" when
// none, whether or not ORRBY_BASE_URL wins over it.
func (s *Server) savedBaseURL() string {
	if p := s.savedBase.Load(); p != nil {
		return *p
	}
	return ""
}

// storeSavedBase puts v in effect as the saved address ("" clears it).
func (s *Server) storeSavedBase(v string) {
	if v == "" {
		s.savedBase.Store(nil)
		return
	}
	s.savedBase.Store(&v)
}

// loadBaseURL reads the saved address at start. A value config.ParseBaseURL
// refuses (the database edited by hand, or restored from elsewhere) is
// ignored with a warning, and never erased: PUT /admin/base-url or the
// command replaces it.
func (s *Server) loadBaseURL(ctx context.Context) error {
	v, err := s.q.GetSetting(ctx, baseURLSetting)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	norm, err := config.ParseBaseURL(v)
	if err != nil {
		s.logger.WarnContext(ctx, "base_url ignored: the address saved in Administration > Security is not "+
			"an http or https address without a path; save it again there", "base_url", clipLog(v))
		return nil
	}
	s.storeSavedBase(norm)
	switch {
	case s.envBaseURL != "":
		s.logger.InfoContext(ctx, "ORRBY_BASE_URL is set and wins over the address saved in Administration > Security",
			"base_url", s.envBaseURL, "saved", norm)
	case strings.HasPrefix(norm, "https://"):
		s.logger.InfoContext(ctx, "Orrby's address is https: session cookies are Secure, so Orrby must be opened over https",
			"base_url", norm, "source", "settings")
	}
	return nil
}

// baseURLJSON is Orrby's address as Administration > Security shows it
// (AdminSettings in web/src/lib/api/types.ts): the one in effect, the saved
// one, and whether ORRBY_BASE_URL wins.
type baseURLJSON struct {
	BaseURL        string `json:"baseUrl"`
	BaseURLSaved   string `json:"baseUrlSaved"`
	BaseURLFromEnv bool   `json:"baseUrlFromEnv"`
}

func (s *Server) baseURLState() baseURLJSON {
	saved := s.savedBaseURL()
	return baseURLJSON{BaseURL: effectiveBase(s.envBaseURL, saved), BaseURLSaved: saved,
		BaseURLFromEnv: s.envBaseURL != ""}
}

// baseURLEvent is the line of a change of the saved address: "" for none.
func baseURLEvent(old, now string) audit.Event {
	return audit.Event{Action: audit.SettingUpdate,
		Details: map[string]any{"setting": baseURLSetting, "old": short(old), "new": short(now)},
		Target:  audit.Target{Kind: audit.TargetSetting, ID: baseURLSetting, Label: baseURLSetting}}
}

// writeBaseURL saves now as the address ("" clears it) with its line, in one
// transaction, then puts it in effect: a failed transaction changes
// nothing. An unchanged value writes nothing. ev completes the line (the
// route's actor, the command's reason). Returns the value it replaced.
func (s *Server) writeBaseURL(ctx context.Context, now string, record func(q *store.Queries, ev audit.Event) error) (string, error) {
	s.baseMu.Lock()
	defer s.baseMu.Unlock()
	var old string
	err := s.withTx(ctx, func(q *store.Queries) error {
		v, err := q.GetSetting(ctx, baseURLSetting)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		default:
			old = v
		}
		if old == now {
			return nil
		}
		if now == "" {
			if _, err := q.DeleteSetting(ctx, baseURLSetting); err != nil {
				return err
			}
		} else if err := q.SetSetting(ctx, store.SetSettingParams{Key: baseURLSetting, Value: now}); err != nil {
			return err
		}
		return record(q, baseURLEvent(old, now))
	})
	if err != nil {
		return "", err
	}
	s.storeSavedBase(now)
	return old, nil
}

// baseURLRequest is the body of PUT /admin/base-url (BaseUrlUpdate in
// web/src/lib/api/types.ts); a missing baseUrl is refused.
type baseURLRequest struct {
	BaseURL *string `json:"baseUrl"`
}

// putBaseURL answers PUT /admin/base-url: {"baseUrl": "https://…"} saves
// Orrby's address, "" clears it. 409 base_url_from_env while ORRBY_BASE_URL
// is set (it wins; the saved address is kept), 422 for an address
// config.ParseBaseURL refuses. The recent confirmation is asked before
// (confirmedRoutes). No refusal of an address that is not the page's: behind
// a proxy that rewrites Host, it is set from the LAN address (#90).
func (s *Server) putBaseURL(w http.ResponseWriter, r *http.Request) {
	var req baseURLRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if s.envBaseURL != "" {
		writeError(w, http.StatusConflict, "base_url_from_env",
			"ORRBY_BASE_URL is set on the server and wins: remove it and restart Orrby to change the address here.")
		return
	}
	if req.BaseURL == nil {
		writeValidation(w, "Give Orrby's address, or an empty one to clear it.", map[string]string{"baseUrl": auth.FieldInvalid})
		return
	}
	now := ""
	if v := strings.TrimSpace(*req.BaseURL); v != "" {
		norm, err := config.ParseBaseURL(v)
		if err != nil {
			writeValidation(w, "Orrby's address must look like https://files.example.com, without a path.",
				map[string]string{"baseUrl": auth.FieldInvalid})
			return
		}
		now = norm
	}
	ctx := r.Context()
	if _, err := s.writeBaseURL(ctx, now, func(q *store.Queries, ev audit.Event) error {
		return s.audit(ctx, q, r, ev)
	}); err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.baseURLState())
}

// ResetBaseURL answers `orrby admin reset-address` (internal/control, the
// local control socket only): it clears the saved address, with its line
// (reason "command"), and Orrby accepts any address again at once, unless
// ORRBY_BASE_URL is set, which it never touches. Returns the address
// cleared ("" when none was saved).
func (s *Server) ResetBaseURL(ctx context.Context) (old string, err error) {
	old, err = s.writeBaseURL(ctx, "", func(q *store.Queries, ev audit.Event) error {
		ev.At = s.now()
		ev.Details["reason"] = "command"
		return audit.Record(ctx, q, ev)
	})
	if err != nil {
		return "", err
	}
	if old != "" {
		s.logger.WarnContext(ctx, "Orrby's saved address cleared from the command line", "old", clipLog(old),
			"orrby_base_url", s.envBaseURL)
	}
	return old, nil
}
