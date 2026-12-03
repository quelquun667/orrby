package history

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// maxRequest bounds the body of a request: 1,000 node ids of 36 characters
// with their quotes and commas fit well under it.
const maxRequest = 64 << 10

// maxActivityLimit is the most instants one activity answer gives, and its
// default.
const maxActivityLimit = 10000

// Handler serves the routes of docs/addons.md ("Version history") under
// /api/v1/addons/history/. Each checks the shape of the request (422
// validation, before anything else), then asks the core, which judges the
// caller's rights and gives its errors in the order of the contract.
func (a *Addon) Handler() http.Handler {
	mux := http.NewServeMux()
	route := func(pattern string, fn func(w http.ResponseWriter, r *http.Request, h addon.History, viewer addon.UserID)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			h, err := a.h()
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the version history is stopped")
				return
			}
			caller, ok := h.Caller(r.Context())
			if !ok {
				writeError(w, http.StatusUnauthorized, "unauthenticated", "no session")
				return
			}
			fn(w, r, h.History(), caller.ID)
		})
	}
	route("GET /spaces/{spaceId}/children", a.spaceChildren)
	route("GET /nodes/{id}/children", a.nodeChildren)
	route("GET /nodes/{id}/versions", a.versions)
	route("GET /nodes/{id}/versions/{versionId}/content", a.serveVersion(false))
	route("GET /nodes/{id}/versions/{versionId}/download", a.serveVersion(true))
	route("POST /nodes/{id}/versions/{versionId}/restore", a.restoreVersion)
	route("GET /spaces/{spaceId}/activity", a.activity)
	route("POST /restore", a.restore)
	route("POST /count", a.count)
	route("GET /usage", a.usage)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such route")
	})
	return mux
}

// --- requests ---

// fieldErrors collects the malformed fields of a request.
type fieldErrors map[string]string

func (f fieldErrors) add(field string) { f[field] = "invalid" }

// unix reads a date in Unix seconds: a whole number above 0.
func unix(s string) (time.Time, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 1 {
		return time.Time{}, false
	}
	return time.Unix(n, 0).UTC(), true
}

// spaceID reads a space id: a whole number above 0.
func spaceID(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n >= 1
}

// atOf reads the required ?at= of a children route.
func atOf(r *http.Request, bad fieldErrors) time.Time {
	at, ok := unix(r.URL.Query().Get("at"))
	if !ok {
		bad.add("at")
	}
	return at
}

// decode reads a JSON body into v: unknown fields, trailing data and a
// body over maxRequest are malformed.
func decode(r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, maxRequest+1))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return false
	}
	var rest json.RawMessage
	return errors.Is(dec.Decode(&rest), io.EOF)
}

// --- routes ---

func (a *Addon) spaceChildren(w http.ResponseWriter, r *http.Request, h addon.History, viewer addon.UserID) {
	bad := fieldErrors{}
	id, ok := spaceID(r.PathValue("spaceId"))
	if !ok {
		bad.add("spaceId")
	}
	at := atOf(r, bad)
	if len(bad) > 0 {
		writeFields(w, bad)
		return
	}
	f, err := h.Children(r.Context(), viewer, id, "", at)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, childrenJSON(f))
}

func (a *Addon) nodeChildren(w http.ResponseWriter, r *http.Request, h addon.History, viewer addon.UserID) {
	bad := fieldErrors{}
	at := atOf(r, bad)
	if len(bad) > 0 {
		writeFields(w, bad)
		return
	}
	f, err := h.Children(r.Context(), viewer, 0, r.PathValue("id"), at)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, childrenJSON(f))
}

func (a *Addon) versions(w http.ResponseWriter, r *http.Request, h addon.History, viewer addon.UserID) {
	l, err := h.Versions(r.Context(), viewer, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	out := versionsJSON{Floor: l.Floor.Unix(), Versions: make([]versionJSON, 0, len(l.Versions))}
	for _, v := range l.Versions {
		out.Versions = append(out.Versions, toVersionJSON(v))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *Addon) serveVersion(download bool) func(http.ResponseWriter, *http.Request, addon.History, addon.UserID) {
	return func(w http.ResponseWriter, r *http.Request, h addon.History, viewer addon.UserID) {
		// The core writes the content and its headers itself; an error
		// comes back before anything was written.
		if err := h.ServeVersion(w, r, viewer, r.PathValue("id"), r.PathValue("versionId"), download); err != nil {
			fail(w, err)
		}
	}
}

func (a *Addon) restoreVersion(w http.ResponseWriter, r *http.Request, h addon.History, viewer addon.UserID) {
	res, err := h.RestoreVersion(r.Context(), viewer, r.PathValue("id"), r.PathValue("versionId"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, versionRestoreJSON{Node: res.Node, At: unixOrNil(res.At)})
}

func (a *Addon) activity(w http.ResponseWriter, r *http.Request, h addon.History, viewer addon.UserID) {
	q := r.URL.Query()
	bad := fieldErrors{}
	id, ok := spaceID(r.PathValue("spaceId"))
	if !ok {
		bad.add("spaceId")
	}
	var from, to time.Time
	if s := q.Get("from"); s != "" {
		if from, ok = unix(s); !ok {
			bad.add("from")
		}
	}
	if s := q.Get("to"); s != "" {
		if to, ok = unix(s); !ok {
			bad.add("to")
		}
	}
	if !from.IsZero() && !to.IsZero() && to.Before(from) {
		bad.add("to")
	}
	limit := maxActivityLimit
	if s := q.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxActivityLimit {
			bad.add("limit")
		}
		limit = n
	}
	if len(bad) > 0 {
		writeFields(w, bad)
		return
	}
	act, err := h.Activity(r.Context(), viewer, id, q.Get("folder"), from, to, limit)
	if err != nil {
		fail(w, err)
		return
	}
	out := activityJSON{Floor: act.Floor.Unix(), Changes: make([]changeJSON, 0, len(act.Changes)), More: act.More}
	for _, c := range act.Changes {
		out.Changes = append(out.Changes, changeJSON{At: c.At.Unix(), N: c.N})
	}
	writeJSON(w, http.StatusOK, out)
}

// restoreWriteTimeout is how long a restore's answer may take to be written
// (about 26 s for addon.MaxRestoreChanges on a small server).
const restoreWriteTimeout = 10 * time.Minute

// restoreRequest is HistoryRestoreRequest.
type restoreRequest struct {
	NodeID  *string `json:"nodeId"`
	SpaceID *int64  `json:"spaceId"`
	At      int64   `json:"at"`
	DryRun  bool    `json:"dryRun"`
	Expect  *string `json:"expect"`
}

func (a *Addon) restore(w http.ResponseWriter, r *http.Request, h addon.History, viewer addon.UserID) {
	var req restoreRequest
	if !decode(r, &req) {
		writeError(w, http.StatusUnprocessableEntity, "validation", "the body is not a restore request")
		return
	}
	bad := fieldErrors{}
	if (req.NodeID == nil) == (req.SpaceID == nil) {
		bad.add("nodeId")
	}
	if req.SpaceID != nil && *req.SpaceID < 1 {
		bad.add("spaceId")
	}
	if req.At < 1 {
		bad.add("at")
	}
	if !req.DryRun && (req.Expect == nil || *req.Expect == "") {
		bad.add("expect")
	}
	if len(bad) > 0 {
		writeFields(w, bad)
		return
	}
	in := addon.RestoreRequest{At: time.Unix(req.At, 0).UTC(), DryRun: req.DryRun}
	if req.NodeID != nil {
		in.NodeID = *req.NodeID
	} else {
		in.SpaceID = *req.SpaceID
	}
	if req.Expect != nil {
		in.Expect = *req.Expect
	}
	leave, ok := a.gate.enter(viewer, !req.DryRun)
	if !ok {
		writeBusy(w)
		return
	}
	defer leave()
	if !req.DryRun {
		// The restore goes to its end even when the request is cut; give
		// its answer the time it takes rather than the server's 60 s. A
		// writer that cannot set it (tests) keeps the server's.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(restoreWriteTimeout))
	}
	res, err := h.Restore(r.Context(), viewer, in)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toRestoreJSON(res, req.DryRun))
}

// countRequest is the body of POST /count.
type countRequest struct {
	NodeIDs []string `json:"nodeIds"`
	Trash   bool     `json:"trash"`
}

func (a *Addon) count(w http.ResponseWriter, r *http.Request, h addon.History, viewer addon.UserID) {
	var req countRequest
	if !decode(r, &req) {
		writeError(w, http.StatusUnprocessableEntity, "validation", "the body is not a count request")
		return
	}
	trash := req.Trash && req.NodeIDs == nil
	if !trash && (req.Trash || len(req.NodeIDs) < 1 || len(req.NodeIDs) > addon.MaxCountIDs) {
		writeFields(w, fieldErrors{"nodeIds": "invalid"})
		return
	}
	leave, ok := a.gate.enter(viewer, false)
	if !ok {
		writeBusy(w)
		return
	}
	defer leave()
	var (
		c   addon.HistoryCounts
		err error
	)
	if trash {
		c, err = h.CountTrash(r.Context(), viewer)
	} else {
		c, err = h.Counts(r.Context(), viewer, req.NodeIDs)
	}
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, countJSON{Versions: c.Versions, Bytes: c.Bytes})
}

func (a *Addon) usage(w http.ResponseWriter, r *http.Request, h addon.History, viewer addon.UserID) {
	u, err := h.Usage(r.Context(), viewer)
	if err != nil {
		fail(w, err)
		return
	}
	out := usageJSON{Spaces: make([]spaceUsageJSON, 0, len(u.Spaces)),
		UnquotedBytes: u.UnquotedBytes, UnquotedMaxBytes: u.UnquotedMaxBytes}
	for _, s := range u.Spaces {
		j := spaceUsageJSON{SpaceID: s.SpaceID, Bytes: s.Bytes, Versions: s.Versions}
		if s.Floor != nil {
			f := s.Floor.Unix()
			j.Floor = &f
		}
		if s.CapBytes > 0 {
			c := s.CapBytes
			j.CapBytes = &c
		}
		out.Spaces = append(out.Spaces, j)
	}
	writeJSON(w, http.StatusOK, out)
}

// --- errors ---

// answer is the status and code of one error of the contract.
type answer struct {
	err    error
	status int
	code   string
}

// answers are the core's errors in the order of the contract
// (internal/addon/history.go): when an error wraps several, the first
// listed wins, so that an answer never tells apart what the caller may not
// reach.
var answers = []answer{
	{addon.ErrInvalidRequest, http.StatusUnprocessableEntity, "validation"},
	{addon.ErrNotFound, http.StatusNotFound, "not_found"},
	{addon.ErrHistoryUnavailable, http.StatusConflict, "history_unavailable"},
	{addon.ErrBeforeFloor, http.StatusUnprocessableEntity, "before_floor"},
	{addon.ErrNotThen, http.StatusUnprocessableEntity, "not_then"},
	{addon.ErrForbidden, http.StatusForbidden, "forbidden"},
	{addon.ErrInTrash, http.StatusConflict, "in_trash"},
	{addon.ErrVersionGone, http.StatusGone, "version_gone"},
	{addon.ErrRestoreBusy, http.StatusConflict, "restore_busy"},
	{addon.ErrPlanChanged, http.StatusConflict, "plan_changed"},
	{addon.ErrRestoreTooLarge, http.StatusRequestEntityTooLarge, "restore_too_large"},
	{addon.ErrQuotaExceeded, http.StatusRequestEntityTooLarge, "quota_exceeded"},
	{addon.ErrDiskFull, http.StatusInsufficientStorage, "disk_full"},
	{addon.ErrStopped, http.StatusServiceUnavailable, "addon_in_error"},
}

// fail answers an error of the core. Anything else is 500, with no detail
// (the core logs its own failures).
func fail(w http.ResponseWriter, err error) {
	for _, a := range answers {
		if !errors.Is(err, a.err) {
			continue
		}
		if a.code == "before_floor" {
			var bf *addon.BeforeFloorError
			if errors.As(err, &bf) {
				writeJSON(w, a.status, struct {
					Error floorDetail `json:"error"`
				}{floorDetail{Code: a.code, Message: "before the start of the history", Floor: bf.Floor.Unix()}})
				return
			}
		}
		writeError(w, a.status, a.code, strings.TrimPrefix(a.err.Error(), "addon: "))
		return
	}
	writeError(w, http.StatusInternalServerError, "internal", "internal error")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type errorDetail struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

type floorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Floor   int64  `json:"floor"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, struct {
		Error errorDetail `json:"error"`
	}{errorDetail{Code: code, Message: message}})
}

func writeFields(w http.ResponseWriter, fields fieldErrors) {
	writeJSON(w, http.StatusUnprocessableEntity, struct {
		Error errorDetail `json:"error"`
	}{errorDetail{Code: "validation", Message: "invalid fields", Fields: fields}})
}
