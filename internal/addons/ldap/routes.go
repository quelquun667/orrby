package ldap

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
)

// The routes of the directory addon, under /api/v1/addons/ldap/, for
// administrators only (the core checks the Origin of every change):
//
//	GET    /status                       -> 200 Status
//	PUT    /password  {password}          -> 204: the service account's password, for the saved servers
//	DELETE /password                      -> 204
//	POST   /test      {settings?, password?} -> 200 TestReport
//	POST   /sync                          -> 200 Report ("Sync now"; "Apply anyway" on a held sync is the core's route)
//	GET    /groups?q=                     -> 200 {groups: GroupHit[]}
//
// The password is never returned: Status only says whether it is set.

// Handler serves the routes.
func (a *Addon) Handler() http.Handler { return http.HandlerFunc(a.serve) }

const maxBody = 128 << 10

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func (a *Addon) serve(w http.ResponseWriter, r *http.Request) {
	h, _, err := a.running()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the directory addon is stopped")
		return
	}
	who, ok := h.Caller(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "sign in first")
		return
	}
	if !who.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "administrators only")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	switch {
	case r.URL.Path == "/status" && r.Method == http.MethodGet:
		st, err := a.statusNow(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "the status could not be read")
			return
		}
		writeJSON(w, http.StatusOK, st)
	case r.URL.Path == "/password" && r.Method == http.MethodPut:
		a.putPassword(w, r, h)
	case r.URL.Path == "/password" && r.Method == http.MethodDelete:
		if err := h.Secrets().Delete(r.Context(), secretField); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "the password could not be erased")
			return
		}
		h.Logger().Info("directory service password erased", "actor", who.Username)
		recordAdmin(r.Context(), h, addon.DirectoryEvent{Action: addon.DirectoryLDAPSecretCleared, Reason: reasonByHand})
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/test" && r.Method == http.MethodPost:
		a.postTest(w, r)
	case r.URL.Path == "/sync" && r.Method == http.MethodPost:
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Minute)
		defer cancel()
		rep, err := a.Sync(ctx)
		switch {
		case errors.Is(err, errSyncRunning):
			writeError(w, http.StatusConflict, "addon_ldap_sync_running", "a sync is already running")
		case err != nil:
			st, _ := a.statusNow(r.Context())
			writeError(w, http.StatusBadGateway, orDefault(st.LastError, keySearch), "the sync failed")
		default:
			h.Logger().Info("directory sync run by hand", "actor", who.Username, "held", rep.Held)
			recordAdmin(r.Context(), h, addon.DirectoryEvent{Action: addon.DirectorySyncRun, Report: &rep})
			writeJSON(w, http.StatusOK, toReport(rep))
		}
	case r.URL.Path == "/groups" && r.Method == http.MethodGet:
		q := r.URL.Query().Get("q")
		if len(q) > 256 || !utf8.ValidString(q) || hasControl(q) {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid search")
			return
		}
		hits, err := a.searchGroups(r.Context(), q)
		if err != nil {
			writeError(w, http.StatusBadGateway, problem(err), "the directory could not be searched")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"groups": hits})
	default:
		writeError(w, http.StatusNotFound, "not_found", "not found")
	}
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// putPassword stores the service account's password for the servers of
// the saved settings: once they change, it is erased.
func (a *Addon) putPassword(w http.ResponseWriter, r *http.Request, h addon.Host) {
	var body struct {
		Password string `json:"password"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	if strings.TrimSpace(body.Password) == "" || len(body.Password) > 1024 {
		writeError(w, http.StatusUnprocessableEntity, "addon_ldap_password_invalid", "enter the service account's password")
		return
	}
	_, s, err := a.running()
	if err != nil || !s.Configured() {
		writeError(w, http.StatusConflict, keyNotConfigured, "save the server's address first")
		return
	}
	if err := setPassword(r.Context(), h, s, body.Password); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "the password could not be stored")
		return
	}
	who, _ := h.Caller(r.Context())
	h.Logger().Info("directory service password set", "actor", who.Username)
	recordAdmin(r.Context(), h, addon.DirectoryEvent{Action: addon.DirectoryLDAPSecretSet,
		Target: strings.Join(s.Servers, " ")})
	w.WriteHeader(http.StatusNoContent)
}

// postTest tries the sent settings (the saved ones without), with the sent
// password or, for the same servers only, the stored one.
func (a *Addon) postTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Settings json.RawMessage `json:"settings"`
		Password string          `json:"password"`
	}
	if r.ContentLength != 0 && json.NewDecoder(r.Body).Decode(&body) != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	_, s, err := a.running()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the directory addon is stopped")
		return
	}
	if len(body.Settings) > 0 {
		if s, err = ParseSettings(body.Settings); err != nil {
			fields := map[string]string{}
			var fe *addon.FieldError
			for _, e := range unjoin(err) {
				if errors.As(e, &fe) {
					fields[fe.Field] = fe.Key
				}
			}
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": map[string]any{
				"code": "validation", "message": "invalid fields", "fields": fields}})
			return
		}
	}
	rep, err := a.test(r.Context(), s, body.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "the test could not run")
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func unjoin(err error) []error {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		return j.Unwrap()
	}
	return []error{err}
}
