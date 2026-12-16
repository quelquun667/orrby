package entra

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
)

// The routes of the Entra ID addon, under /api/v1/addons/entra/, for
// administrators only (the core checks the Origin of every change, and asks
// the password again before PUT and DELETE /secret):
//
//	GET    /status                    -> 200 Status
//	POST   /test    {settings, secret?} -> 200 TestReport (nothing saved)
//	GET    /groups?q=                 -> 200 {groups: GroupHit[]}
//	POST   /sync                      -> 202 {running: true} ("Sync now")
//	PUT    /secret  {secret}          -> 204: the client secret, for the saved tenant
//	DELETE /secret                    -> 204
//
// The secret is never returned: Status only says whether it is set.

// Handler serves the routes.
func (a *Addon) Handler() http.Handler { return http.HandlerFunc(a.serve) }

const maxBody = 64 << 10

// The rate limits, per addon and per minute.
const (
	testsPerMinute    = 6
	searchesPerMinute = 30
	maxSecretBytes    = 1024
)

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
		writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the Entra ID addon is stopped")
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
	case r.URL.Path == "/secret" && r.Method == http.MethodPut:
		a.putSecretRoute(w, r, h)
	case r.URL.Path == "/secret" && r.Method == http.MethodDelete:
		if err := h.Secrets().Delete(r.Context(), secretField); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "the secret could not be erased")
			return
		}
		h.Logger().Info("entra client secret erased", "actor", who.Username)
		recordAdmin(r.Context(), h, addon.DirectoryEvent{Action: addon.DirectoryEntraSecretCleared, Reason: reasonByHand})
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/test" && r.Method == http.MethodPost:
		a.postTest(w, r, h)
	case r.URL.Path == "/sync" && r.Method == http.MethodPost:
		a.postSync(w, r, h)
	case r.URL.Path == "/groups" && r.Method == http.MethodGet:
		a.getGroups(w, r, h)
	default:
		writeError(w, http.StatusNotFound, "not_found", "not found")
	}
}

// allow reports whether one more call fits in limit per minute, and
// counts it.
func (a *Addon) allow(times *[]time.Time, limit int, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	kept := (*times)[:0]
	for _, t := range *times {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	*times = kept
	if len(kept) >= limit {
		return false
	}
	*times = append(kept, now)
	return true
}

// validSecret: 1 to 1,024 bytes, every character printable. Pure.
func validSecret(s string) bool {
	if s == "" || len(s) > maxSecretBytes || !utf8.ValidString(s) {
		return false
	}
	for _, c := range s {
		if !unicode.IsPrint(c) {
			return false
		}
	}
	return true
}

// putSecretRoute stores the client secret for the cloud, tenant and
// application of the saved settings: once they change, it is erased.
func (a *Addon) putSecretRoute(w http.ResponseWriter, r *http.Request, h addon.Host) {
	var body struct {
		Secret string `json:"secret"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	if !validSecret(body.Secret) {
		writeError(w, http.StatusUnprocessableEntity, "addon_entra_secret_invalid", "enter the client secret")
		return
	}
	_, s, err := a.running()
	if err != nil || s.TenantID == "" || s.ClientID == "" {
		writeError(w, http.StatusConflict, keyNotConfigured, "save the tenant and the application first")
		return
	}
	if err := putSecret(r.Context(), h, s, body.Secret); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "the secret could not be stored")
		return
	}
	who, _ := h.Caller(r.Context())
	h.Logger().Info("entra client secret set", "actor", who.Username)
	recordAdmin(r.Context(), h, addon.DirectoryEvent{Action: addon.DirectoryEntraSecretSet, Target: s.Cloud})
	w.WriteHeader(http.StatusNoContent)
}

// postSync starts a sync and answers at once (a read of Graph may take
// longer than the server lets a response wait): the status says running
// until it ends.
func (a *Addon) postSync(w http.ResponseWriter, r *http.Request, h addon.Host) {
	_, s, err := a.running()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the Entra ID addon is stopped")
		return
	}
	if !s.Configured() {
		writeError(w, http.StatusConflict, keyNotConfigured, "set the tenant, the application and a group first")
		return
	}
	if SecretExpiry(h.Now(), s.SecretExpiresOn) == "expired" {
		writeError(w, http.StatusConflict, "addon_entra_secret_expired", "the client secret expired")
		return
	}
	a.mu.Lock()
	busy := a.status.Running
	if !busy && a.syncMu.TryLock() {
		a.syncMu.Unlock()
		a.status.Running = true
	} else {
		busy = true
	}
	a.mu.Unlock()
	if busy {
		writeError(w, http.StatusConflict, "addon_entra_sync_running", "a sync is already running")
		return
	}
	who, _ := h.Caller(r.Context())
	journal := context.WithoutCancel(r.Context()) // the actor and the address of this request
	h.Go("sync_now", func(ctx context.Context) {
		rep, err := a.Sync(ctx)
		if err != nil {
			if !errors.Is(err, errSyncRunning) {
				h.Logger().Warn("entra sync failed", "problem", keyOf(err), "code", codeOf(err))
			}
			if errors.Is(err, addon.ErrStopped) {
				a.mu.Lock()
				a.status.Running = false
				a.mu.Unlock()
			}
			return
		}
		h.Logger().Info("entra sync run by hand", "actor", who.Username, "held", rep.Held)
		recordAdmin(journal, h, addon.DirectoryEvent{Action: addon.DirectorySyncRun, Report: &rep})
	})
	writeJSON(w, http.StatusAccepted, map[string]bool{"running": true})
}

func unjoin(err error) []error {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		return j.Unwrap()
	}
	return []error{err}
}

// writeFields answers 422 with the field errors of err.
func writeFields(w http.ResponseWriter, err error) {
	fields := map[string]string{}
	var fe *addon.FieldError
	for _, e := range unjoin(err) {
		if errors.As(e, &fe) {
			fields[fe.Field] = fe.Key
		}
	}
	writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": map[string]any{
		"code": "addon_settings_invalid", "message": "invalid fields", "fields": fields}})
}
