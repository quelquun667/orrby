package convert

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/convert/actions"
)

// maxSelection bounds the files of one request.
const maxSelection = 100

// Handler serves the addon's routes, under /api/v1/addons/convert:
//   - GET /status: {"available": bool}, whether conversions can run;
//   - GET /actions/{id}: {"available": bool, "actions": [Offer...]}, the
//     "Convert" menu of a file (empty without the Tools service);
//   - POST /convert {"nodes": [id...], "action": id, "maxSide": n}: one
//     task per file, all of one kind; 202 {"tasks": [{"node", "task"}]}.
//
// A refusal is {"error": {"code", "message", "node"?}}.
func (a *Addon) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", a.serveStatus)
	mux.HandleFunc("GET /actions/{id}", a.serveActions)
	mux.HandleFunc("POST /convert", a.serveConvert)
	return mux
}

func (a *Addon) caller(w http.ResponseWriter, r *http.Request) (addon.Host, addon.Account, bool) {
	h, err := a.h()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Convert is stopping.", "")
		return nil, addon.Account{}, false
	}
	acc, ok := h.Caller(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Sign in first.", "")
		return nil, addon.Account{}, false
	}
	return h, acc, true
}

func (a *Addon) serveStatus(w http.ResponseWriter, r *http.Request) {
	h, _, ok := a.caller(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"available": h.Converter().Available(r.Context())})
}

func (a *Addon) serveActions(w http.ResponseWriter, r *http.Request) {
	h, acc, ok := a.caller(w, r)
	if !ok {
		return
	}
	_, s, _, _, err := gather(r.Context(), h, acc.ID, r.PathValue("id"))
	if err != nil {
		hostError(w, r, h, err, r.PathValue("id"))
		return
	}
	if !s.CanRead {
		writeError(w, http.StatusNotFound, CodeNotFound, "No such file.", "")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Available bool    `json:"available"`
		Actions   []Offer `json:"actions"`
	}{s.Tools, Offers(s)})
}

type convertRequest struct {
	Nodes   []string `json:"nodes"`
	Action  string   `json:"action"`
	MaxSide int      `json:"maxSide"`
}

type queued struct {
	Node string `json:"node"`
	Task int64  `json:"task"`
}

func (a *Addon) serveConvert(w http.ResponseWriter, r *http.Request) {
	h, acc, ok := a.caller(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var req convertRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || len(req.Nodes) == 0 || len(req.Nodes) > maxSelection {
		writeError(w, http.StatusBadRequest, "bad_request", "Name 1 to 100 files, an action and its options.", "")
		return
	}
	act, known := actions.Lookup(req.Action)
	if !known {
		writeError(w, http.StatusBadRequest, CodeBadOption, "Unknown conversion.", "")
		return
	}
	o := actions.Options{MaxSide: req.MaxSide}
	// Every file is checked before any task is queued: a selection starts
	// whole or not at all. A mixed selection is refused before the action
	// is weighed against each file: that is the reason to show.
	type checked struct {
		id, mime   string
		s          Subject
		size, left int64
		limited    bool
	}
	files := make([]checked, 0, len(req.Nodes))
	seen := map[string]bool{}
	for _, id := range req.Nodes {
		if seen[id] {
			continue
		}
		seen[id] = true
		n, s, left, limited, err := gather(ctx, h, acc.ID, id)
		if err != nil {
			hostError(w, r, h, err, id)
			return
		}
		if !s.CanRead {
			writeError(w, http.StatusNotFound, CodeNotFound, "No such file.", id)
			return
		}
		files = append(files, checked{id: id, mime: n.MIME, s: s, size: n.Size, left: left, limited: limited})
	}
	mimes := make([]string, 0, len(files))
	for _, f := range files {
		mimes = append(mimes, f.mime)
	}
	if Mixed(mimes) {
		refuse(w, CodeMixed, "")
		return
	}
	for _, f := range files {
		if code := Decide(f.s, act.ID, o); code != "" {
			refuse(w, code, f.id)
			return
		}
		if !QuotaAllows(f.left, f.limited, Estimate(act, f.size)) {
			refuse(w, CodeQuota, f.id)
			return
		}
	}
	// All or nothing: a selection larger than the room left is not half
	// queued.
	room, err := h.Tasks().Room(ctx, acc.ID)
	if err != nil {
		hostError(w, r, h, err, "")
		return
	}
	if room < len(files) {
		hostError(w, r, h, addon.ErrTooManyTasks, "")
		return
	}
	body, _ := json.Marshal(params{Action: act.ID, MaxSide: o.MaxSide})
	out := []queued{}
	for _, f := range files {
		tid, err := h.Tasks().Enqueue(ctx, addon.TaskRequest{Owner: acc.ID, Kind: Kind, InputNodeID: f.id, Params: body})
		if err != nil {
			hostError(w, r, h, err, f.id)
			return
		}
		out = append(out, queued{Node: f.id, Task: tid})
	}
	writeJSON(w, http.StatusAccepted, map[string][]queued{"tasks": out})
}

// refusals are the status and message of each code a route answers.
var refusals = map[string]struct {
	status int
	msg    string
}{
	CodeToolsMissing: {http.StatusServiceUnavailable, "Conversions need the Tools service."},
	CodeForbidden:    {http.StatusForbidden, "You cannot add a file next to this one."},
	CodeUnsupported:  {http.StatusUnprocessableEntity, "This file cannot be converted this way."},
	CodeTooLarge:     {http.StatusRequestEntityTooLarge, "This file is larger than the conversion limit."},
	CodeBadOption:    {http.StatusBadRequest, "Invalid options for this conversion."},
	CodeQuota:        {http.StatusRequestEntityTooLarge, "The result would not fit in the storage quota."},
	CodeMixed:        {http.StatusUnprocessableEntity, "Select files of one kind: pictures, videos or sounds."},
	CodeDiskFull:     {http.StatusInsufficientStorage, "The server's disk is full."},
	CodeNotFound:     {http.StatusNotFound, "No such file."},
}

func refuse(w http.ResponseWriter, code, node string) {
	rf, ok := refusals[code]
	if !ok {
		rf = refusals[CodeUnsupported]
	}
	writeError(w, rf.status, code, rf.msg, node)
}

// hostError answers an error of the Host.
func hostError(w http.ResponseWriter, r *http.Request, h addon.Host, err error, node string) {
	switch {
	case errors.Is(err, addon.ErrTooManyTasks):
		writeError(w, http.StatusTooManyRequests, "too_many_tasks", "Too many tasks are waiting: try again later.", "")
	case errors.Is(err, addon.ErrStopped):
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Convert is stopping.", "")
	case codeOf(err) != "":
		refuse(w, codeOf(err), node)
	default:
		h.Logger().ErrorContext(r.Context(), "convert: a request failed", "error", err.Error())
		writeError(w, http.StatusInternalServerError, "internal", "Something went wrong.", "")
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message, node string) {
	type detail struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Node    string `json:"node,omitempty"`
	}
	writeJSON(w, status, struct {
		Error detail `json:"error"`
	}{detail{code, message, node}})
}
