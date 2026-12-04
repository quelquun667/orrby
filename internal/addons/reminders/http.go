package reminders

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
)

// The limits of the API (web/src/lib/addons/reminders/types.ts).
const (
	maxTitle     = 300 // characters of a title
	maxQuery     = 200 // characters of a search
	defaultLimit = 200
	maxLimit     = 500
	searchLimit  = 20
	// maxRequest bounds a request: a 10 000-byte note may take six times
	// more once escaped in JSON ("\u0001").
	maxRequest = 6*MaxNote + 8<<10
)

// Handler serves the Reminders API under /api/v1/addons/reminders/ (the
// routes and their answers are in web/src/lib/addons/reminders/types.ts).
// Every route that names a reminder of another account answers 404
// not_found, byte for byte as for one that does not exist.
func (a *Addon) Handler() http.Handler {
	mux := http.NewServeMux()
	route := func(pattern string, fn func(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			h, err := a.h()
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the Reminders addon is stopped")
				return
			}
			caller, ok := h.Caller(r.Context())
			if !ok {
				writeError(w, http.StatusUnauthorized, "unauthenticated", "no session")
				return
			}
			fn(w, r, h, caller)
		})
	}
	route("GET /reminders", a.listRoute)
	route("POST /reminders", a.createRoute)
	route("GET /reminders/{id}", a.getRoute)
	route("PATCH /reminders/{id}", a.updateRoute)
	route("DELETE /reminders/{id}", a.deleteRoute)
	route("GET /reminders/{id}/links", a.linksRoute)
	route("PUT /reminders/{id}/links/{node}", a.linkRoute)
	route("DELETE /reminders/{id}/links/{link}", a.unlinkRoute)
	route("GET /search", a.searchRoute)
	route("GET /summary", a.summaryRoute)
	route("GET /export", a.exportRoute)
	route("POST /import/merge", a.importRoute(false))
	route("POST /import/replace", a.importRoute(true))
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such route")
	})
	return mux
}

// The JSON of the API (types.ts).
type (
	dueJSON struct {
		Date string `json:"date"`
		Time string `json:"time"`
		TZ   string `json:"tz"`
	}
	reminderJSON struct {
		ID      string   `json:"id"`
		Title   string   `json:"title"`
		Note    *string  `json:"note,omitempty"`
		Excerpt *string  `json:"excerpt,omitempty"`
		Due     *dueJSON `json:"due"`
		DueAt   *string  `json:"dueAt"`
		Repeat  Repeat   `json:"repeat"`
		Done    bool     `json:"done"`
		DoneAt  *string  `json:"doneAt"`
		Created string   `json:"created"`
		Updated string   `json:"updated"`
	}
	linkJSON struct {
		LinkID int64           `json:"linkId"`
		State  addon.LinkState `json:"state"`
		NodeID *string         `json:"nodeId"`
		Name   *string         `json:"name"`
		Path   *string         `json:"path"`
		IsDir  *bool           `json:"isDir"`
	}
)

func stamp(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z07:00") }

func optStamp(v sql.NullInt64) *string {
	if !v.Valid {
		return nil
	}
	s := stamp(v.Int64)
	return &s
}

func toJSON(r reminder, full bool) reminderJSON {
	j := reminderJSON{ID: strconv.FormatInt(r.id, 10), Title: r.title, DueAt: optStamp(r.dueAt),
		Repeat: r.repeat, Done: r.doneAt.Valid, DoneAt: optStamp(r.doneAt),
		Created: stamp(r.created), Updated: stamp(r.updated)}
	if r.due != nil {
		j.Due = &dueJSON{Date: r.due.Date(), Time: r.due.Clock(), TZ: r.tz}
	}
	if full {
		j.Note = &r.note
	} else {
		ex := oneLine(r.note, 160)
		j.Excerpt = &ex
	}
	return j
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

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, struct {
		Error errorDetail `json:"error"`
	}{errorDetail{Code: code, Message: message}})
}

func writeFields(w http.ResponseWriter, fields map[string]string) {
	writeJSON(w, http.StatusUnprocessableEntity, struct {
		Error errorDetail `json:"error"`
	}{errorDetail{Code: "validation", Message: "invalid fields", Fields: fields}})
}

// fail answers the error of a store call: 404 for errNotFound (another
// account's reminder included), 500 otherwise, logged.
func fail(w http.ResponseWriter, h addon.Host, err error) {
	switch {
	case errors.Is(err, errNotFound), errors.Is(err, addon.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, addon.ErrTooManyLinks):
		writeError(w, http.StatusConflict, "reminders_too_many_links", "the reminder has too many links")
	case errors.Is(err, errTooMany):
		writeError(w, http.StatusConflict, "reminders_too_many", "you have reached the limit of 10,000 reminders")
	case errors.Is(err, errTooMuchText):
		writeError(w, http.StatusConflict, "reminders_too_much_text", "your reminders have reached the limit of 32 MiB of text")
	case errors.Is(err, addon.ErrDiskFull):
		// 507, with no figure: the free room of the disk is not for everyone.
		writeError(w, http.StatusInsufficientStorage, "reminders_disk_full", "the server does not have enough free space")
	case errors.Is(err, addon.ErrStopped):
		writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the Reminders addon is stopped")
	default:
		h.Logger().Error("reminders request failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

// decode reads one JSON object of at most maxRequest bytes into v, unknown
// fields refused.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequest))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil && !errors.Is(dec.Decode(&struct{}{}), io.EOF) {
		err = errors.New("trailing data")
	}
	if err == nil {
		return true
	}
	if mbe := (*http.MaxBytesError)(nil); errors.As(err, &mbe) {
		writeError(w, http.StatusRequestEntityTooLarge, "reminders_body_too_large", "request too large")
		return false
	}
	writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
	return false
}

// optDue is the due field: absent, null (no date) or a date.
type optDue struct {
	set bool
	v   *dueJSON
}

func (o *optDue) UnmarshalJSON(b []byte) error {
	o.set = true
	if string(b) == "null" {
		return nil
	}
	o.v = &dueJSON{}
	return json.Unmarshal(b, o.v)
}

// input is the body of POST and PATCH /reminders: every field optional,
// except the title of a new reminder.
type input struct {
	Title  *string `json:"title"`
	Note   *string `json:"note"`
	Due    optDue  `json:"due"`
	Repeat *Repeat `json:"repeat"`
	Done   *bool   `json:"done"`
}

// isHiddenFormat reports an invisible format character (Unicode Cf) other
// than the two joiners, refused in titles as Notes refuses them.
func isHiddenFormat(r rune) bool {
	return r != '‌' && r != '‍' && unicode.Is(unicode.Cf, r)
}

// parsed is what check makes of the due field.
type parsed struct {
	due *Civil
	loc *time.Location
}

// check validates in for a creation (create) or a change; it writes the
// answer and returns false on a problem.
func (in *input) check(w http.ResponseWriter, create bool) (parsed, bool) {
	var p parsed
	fields := map[string]string{}
	if in.Title != nil {
		*in.Title = strings.TrimSpace(*in.Title)
	}
	switch {
	case in.Title == nil && create, in.Title != nil && *in.Title == "":
		fields["title"] = "required"
	case in.Title == nil:
	case utf8.RuneCountInString(*in.Title) > maxTitle:
		fields["title"] = "too_long"
	case strings.ContainsFunc(*in.Title, func(r rune) bool { return unicode.IsControl(r) || isHiddenFormat(r) }):
		fields["title"] = "invalid"
	}
	if in.Note != nil {
		if len(*in.Note) > MaxNote {
			fields["note"] = "too_long"
		} else if !utf8.ValidString(*in.Note) {
			fields["note"] = "invalid"
		}
	}
	if in.Due.set && in.Due.v != nil {
		c, err := ParseCivil(in.Due.v.Date, in.Due.v.Time)
		if err != nil {
			fields["due"] = "invalid"
		}
		loc, ok := loadZone(in.Due.v.TZ)
		if !ok {
			fields["tz"] = "invalid"
		}
		p.due, p.loc = &c, loc
	}
	if in.Repeat != nil && !in.Repeat.Valid() {
		fields["repeat"] = "invalid"
	}
	if len(fields) > 0 {
		writeFields(w, fields)
		return p, false
	}
	return p, true
}

// apply puts the fields of in on r, at now. A due date set by the person
// starts a new series: the anchors are its day and month. Marking a
// repeating reminder done brings it to its next time to come (NextAfter)
// and leaves it to do; marking any other reminder done records when.
func (in *input) apply(r *reminder, p parsed, now time.Time) error {
	if in.Title != nil {
		r.title = *in.Title
	}
	if in.Note != nil {
		r.note = *in.Note
	}
	if in.Due.set {
		if p.due == nil {
			r.due, r.tz, r.dueAt = nil, "", sql.NullInt64{}
			r.aDay, r.aMonth = 0, 0
		} else {
			r.due, r.tz = p.due, p.loc.String()
			r.dueAt = sql.NullInt64{Int64: msOf(Instant(*p.due, p.loc)), Valid: true}
			r.aDay, r.aMonth = p.due.Day, int(p.due.Month)
		}
	}
	if in.Repeat != nil {
		r.repeat = *in.Repeat
	}
	if r.repeat == "" {
		r.repeat = Once
	}
	if r.due == nil && r.repeat != Once {
		return errNeedsDate
	}
	if in.Done != nil {
		switch {
		case !*in.Done:
			r.doneAt = sql.NullInt64{}
		case r.doneAt.Valid:
			// Already done: kept as it was.
		case r.repeat != Once:
			loc, ok := loadZone(r.tz)
			if !ok {
				loc = time.UTC
			}
			if next, ok := NextAfter(*r.due, r.repeat, r.aDay, time.Month(r.aMonth), loc, now); ok {
				r.due = &next
				r.dueAt = sql.NullInt64{Int64: msOf(Instant(next, loc)), Valid: true}
				break
			}
			// The series ends with the years allowed: this was the last time.
			r.doneAt = sql.NullInt64{Int64: msOf(now), Valid: true}
		default:
			r.doneAt = sql.NullInt64{Int64: msOf(now), Valid: true}
		}
	}
	return nil
}

// errNeedsDate: a repeat without a due date.
var errNeedsDate = errors.New("reminders: a repeat needs a date")

// inTx runs fn in a transaction of the addon's database.
func inTx(ctx context.Context, h addon.Host, fn func(tx *sql.Tx) error) error {
	tx, err := h.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// failWrite answers the error of a write: the repeat without a date as a
// field error, the rest as fail does.
func failWrite(w http.ResponseWriter, h addon.Host, err error) {
	if errors.Is(err, errNeedsDate) {
		writeFields(w, map[string]string{"repeat": "needs_date"})
		return
	}
	fail(w, h, err)
}

func (a *Addon) createRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var in input
	if !decode(w, r, &in) {
		return
	}
	p, ok := in.check(w, true)
	if !ok {
		return
	}
	now := h.Now()
	rem := reminder{owner: caller.ID, repeat: Once, created: msOf(now), updated: msOf(now)}
	if err := in.apply(&rem, p, now); err != nil {
		failWrite(w, h, err)
		return
	}
	err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		size := textBytes(rem.title, rem.note)
		if err := checkCeilings(r.Context(), tx, caller.ID, 1, size); err != nil {
			return err
		}
		if err := h.RequireRoom(r.Context(), size+rowOverhead); err != nil {
			return err
		}
		id, err := insertReminder(r.Context(), tx, rem)
		rem.id = id
		return err
	})
	if err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusCreated, toJSON(rem, true))
}

func (a *Addon) getRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	rem, err := ownedReminder(r.Context(), h.DB(), caller, r.PathValue("id"), View)
	if err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, toJSON(rem, true))
}

func (a *Addon) updateRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var in input
	if !decode(w, r, &in) {
		return
	}
	p, ok := in.check(w, false)
	if !ok {
		return
	}
	var rem reminder
	err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		var err error
		if rem, err = ownedReminder(r.Context(), tx, caller, r.PathValue("id"), Edit); err != nil {
			return err
		}
		before := textBytes(rem.title, rem.note)
		now := h.Now()
		if err := in.apply(&rem, p, now); err != nil {
			return err
		}
		rem.updated = msOf(now)
		if grow := textBytes(rem.title, rem.note) - before; grow > 0 {
			if err := checkCeilings(r.Context(), tx, caller.ID, 0, grow); err != nil {
				return err
			}
			if err := h.RequireRoom(r.Context(), grow); err != nil {
				return err
			}
		}
		return saveReminder(r.Context(), tx, rem)
	})
	if err != nil {
		failWrite(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, toJSON(rem, true))
}

func (a *Addon) deleteRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		rem, err := ownedReminder(r.Context(), tx, caller, r.PathValue("id"), Delete)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(r.Context(), `DELETE FROM a_reminders_reminders WHERE id = ? AND owner_id = ?`,
			rem.id, int64(caller.ID)); err != nil {
			return err
		}
		// The links go with the reminder, in the same transaction.
		return h.Links().UnlinkObjectIn(r.Context(), tx, strconv.FormatInt(rem.id, 10))
	})
	if err != nil {
		fail(w, h, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// untilParam reads the end of the caller's day, an RFC 3339 moment sent by
// the browser (the lists and counts do not know its time zone otherwise).
func untilParam(s string, fallback time.Time) (int64, bool) {
	if s == "" {
		return msOf(fallback), true
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0, false
	}
	return msOf(t), true
}

// listRoute serves GET /reminders?list=&until=&sort=&order=&node=&limit=.
func (a *Addon) listRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	qv := r.URL.Query()
	l := listQuery{owner: caller.ID, list: qv.Get("list"), sort: qv.Get("sort"), limit: defaultLimit}
	bad := func() { writeError(w, http.StatusBadRequest, "bad_request", "invalid query") }
	switch l.list {
	case "":
		l.list = listTodo
	case listTodo, listToday, listScheduled, listDone:
	default:
		bad()
		return
	}
	if l.sort == "" {
		l.sort = "due"
		if l.list == listDone {
			l.sort = "done"
		}
	}
	if _, ok := sorts[l.sort]; !ok {
		bad()
		return
	}
	switch qv.Get("order") {
	case "":
		l.desc = l.sort == "created" || l.sort == "done"
	case "asc":
	case "desc":
		l.desc = true
	default:
		bad()
		return
	}
	var ok bool
	if l.until, ok = untilParam(qv.Get("until"), h.Now()); !ok || (l.list == listToday && qv.Get("until") == "") {
		bad()
		return
	}
	if s := qv.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxLimit {
			bad()
			return
		}
		l.limit = n
	}
	if node := qv.Get("node"); node != "" {
		// The reminders linked to a node the caller may read (404
		// otherwise); the owner filter of the listing keeps the caller's own.
		ids, err := h.Links().OfNode(r.Context(), caller.ID, node)
		if err != nil {
			fail(w, h, err)
			return
		}
		s := idsJSON(ids)
		l.linked = &s
	}
	list, more, err := listReminders(r.Context(), h.DB(), l)
	if err != nil {
		fail(w, h, err)
		return
	}
	out := struct {
		Reminders []reminderJSON `json:"reminders"`
		More      bool           `json:"more"`
	}{Reminders: make([]reminderJSON, len(list)), More: more}
	for i, rem := range list {
		out.Reminders[i] = toJSON(rem, false)
	}
	writeJSON(w, http.StatusOK, out)
}

// summaryRoute serves GET /summary?until=: the counts of the lists and of
// the overdue reminders (the sidebar badge).
func (a *Addon) summaryRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	now := h.Now()
	until, ok := untilParam(r.URL.Query().Get("until"), now)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid query")
		return
	}
	s, err := summarize(r.Context(), h.DB(), caller.ID, msOf(now), until)
	if err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, s)
}

func (a *Addon) linksRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	rem, err := ownedReminder(r.Context(), h.DB(), caller, r.PathValue("id"), View)
	if err != nil {
		fail(w, h, err)
		return
	}
	nodes, err := h.Links().OfObject(r.Context(), caller.ID, strconv.FormatInt(rem.id, 10))
	if err != nil {
		fail(w, h, err)
		return
	}
	out := struct {
		Links []linkJSON `json:"links"`
	}{Links: make([]linkJSON, len(nodes))}
	for i, ln := range nodes {
		j := linkJSON{LinkID: ln.LinkID, State: ln.State}
		if ln.State == addon.LinkLive || ln.State == addon.LinkTrashed {
			j.NodeID, j.Name, j.Path, j.IsDir = &ln.NodeID, &ln.Name, &ln.Path, &ln.IsDir
		}
		out.Links[i] = j
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *Addon) linkRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	rem, err := ownedReminder(r.Context(), h.DB(), caller, r.PathValue("id"), Link)
	if err != nil {
		fail(w, h, err)
		return
	}
	// A link takes a row in the core's table: refuse it when the disk is short.
	if err := h.RequireRoom(r.Context(), linkOverhead); err != nil {
		fail(w, h, err)
		return
	}
	// The core checks that the caller may read the node (404 otherwise).
	if err := h.Links().Link(r.Context(), caller.ID, strconv.FormatInt(rem.id, 10), r.PathValue("node")); err != nil {
		fail(w, h, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *Addon) unlinkRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	rem, err := ownedReminder(r.Context(), h.DB(), caller, r.PathValue("id"), Link)
	if err != nil {
		fail(w, h, err)
		return
	}
	linkID, err := strconv.ParseInt(r.PathValue("link"), 10, 64)
	if err != nil || linkID <= 0 {
		fail(w, h, errNotFound)
		return
	}
	// Unlink takes the link only when it belongs to this reminder.
	if err := h.Links().Unlink(r.Context(), strconv.FormatInt(rem.id, 10), linkID); err != nil {
		fail(w, h, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// searchRoute serves GET /search?q=&limit=.
func (a *Addon) searchRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	qv := r.URL.Query()
	q, limit := qv.Get("q"), searchLimit
	if utf8.RuneCountInString(q) > maxQuery {
		writeError(w, http.StatusBadRequest, "bad_request", "query too long")
		return
	}
	if s := qv.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxLimit {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid limit")
			return
		}
		limit = n
	}
	hits, err := search(r.Context(), h.DB(), caller.ID, q, limit)
	if err != nil {
		fail(w, h, err)
		return
	}
	out := struct {
		Reminders []reminderJSON `json:"reminders"`
	}{Reminders: make([]reminderJSON, len(hits))}
	for i, x := range hits {
		j := toJSON(x.r, false)
		if x.snippet != "" {
			j.Excerpt = &x.snippet
		}
		out.Reminders[i] = j
	}
	writeJSON(w, http.StatusOK, out)
}
