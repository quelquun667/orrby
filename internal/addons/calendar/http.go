package calendar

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
	"github.com/quelquun667/orrby/internal/addon/recur"
)

// The limits of the API (web/src/lib/addons/calendar/types.ts).
const (
	maxTitle     = 300 // characters of a title
	maxPlace     = 300 // characters of a place
	maxQuery     = 200 // characters of a search
	searchLimit  = 20
	defaultLimit = 1000
	maxLimit     = 2000
	// maxWindow is the longest window of GET /occurrences: a month view
	// shows six weeks, the list of what is coming two months.
	maxWindow = 120 * 24 * time.Hour
	// maxRequest bounds a request: a 10 000-byte description may take six
	// times more once escaped in JSON ("\u0001").
	maxRequest = 6*MaxDescription + 8<<10
)

// Handler serves the Calendar API under /api/v1/addons/calendar/ (the
// routes and their answers are in web/src/lib/addons/calendar/types.ts).
// Every route that names an event of another account answers 404
// not_found, byte for byte as for one that does not exist.
func (a *Addon) Handler() http.Handler {
	mux := http.NewServeMux()
	route := func(pattern string, fn func(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			h, err := a.h()
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the Calendar addon is stopped")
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
	route("GET /occurrences", a.windowRoute)
	route("GET /events", a.linkedRoute)
	route("POST /events", a.createRoute)
	route("GET /events/{id}", a.getRoute)
	route("PATCH /events/{id}", a.updateRoute)
	route("DELETE /events/{id}", a.deleteRoute)
	route("GET /events/{id}/links", a.linksRoute)
	route("PUT /events/{id}/links/{node}", a.linkRoute)
	route("DELETE /events/{id}/links/{link}", a.unlinkRoute)
	route("GET /search", a.searchRoute)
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
	civilJSON struct {
		Date string `json:"date"`
		Time string `json:"time"`
	}
	eventJSON struct {
		ID string `json:"id"`
		// Occurrence is the key of one occurrence of a repeating event, null
		// for the event itself or one that does not repeat.
		Occurrence  *string      `json:"occurrence"`
		Title       string       `json:"title"`
		Place       string       `json:"place"`
		Description *string      `json:"description,omitempty"`
		Colour      string       `json:"colour"`
		AllDay      bool         `json:"allDay"`
		Start       civilJSON    `json:"start"`
		End         civilJSON    `json:"end"`
		TZ          string       `json:"tz"`
		StartAt     string       `json:"startAt"`
		EndAt       string       `json:"endAt"`
		Repeat      recur.Repeat `json:"repeat"`
		// Until is the last day of a repeating event, included
		// ("2026-06-30"), null when it repeats without end.
		Until   *string `json:"until"`
		Moved   bool    `json:"moved"`
		Created string  `json:"created"`
		Updated string  `json:"updated"`
		// Exceptions is the number of occurrences of a repeating event
		// changed or deleted on their own, those past its last day left
		// out: in the answers of GET, POST and PATCH /events/{id}, absent
		// from the other answers and for an event that does not repeat.
		// Saving "all" with another start, a change of "all day" or another
		// repeat drops them (keepsExceptions); the answer then says 0.
		Exceptions *int `json:"exceptions,omitempty"`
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

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z07:00") }

func civilOut(c recur.Civil) civilJSON { return civilJSON{Date: c.Date(), Time: c.Clock()} }

// toJSON is e as JSON, with the fields f of one occurrence of it (key) or of
// the event itself (key ""), and the description when full.
func toJSON(e event, f fields, key string, moved, full bool) eventJSON {
	start, end := f.moments()
	j := eventJSON{ID: strconv.FormatInt(e.id, 10), Title: f.title, Place: f.place, Colour: f.colour,
		AllDay: f.allDay, Start: civilOut(f.start), End: civilOut(f.end), TZ: f.tz,
		StartAt: stamp(start), EndAt: stamp(end), Repeat: e.repeat, Moved: moved,
		Created: stamp(time.UnixMilli(e.created)), Updated: stamp(time.UnixMilli(e.updated))}
	if key != "" {
		j.Occurrence = &key
	}
	if u := untilText(e); u != "" {
		j.Until = &u
	}
	if full {
		j.Description = &f.description
	}
	return j
}

// withExceptions sets the number of exceptions of a repeating event e in j.
func withExceptions(ctx context.Context, q querier, j *eventJSON, e event) error {
	if !e.series().repeats() {
		return nil
	}
	var n int
	until := untilText(e)
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM a_calendar_exceptions
		WHERE event_id = ? AND (? = '' OR substr(occurrence, 1, 10) <= ?)`, e.id, until, until).Scan(&n); err != nil {
		return err
	}
	j.Exceptions = &n
	return nil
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
// account's event included), 500 otherwise, logged.
func fail(w http.ResponseWriter, h addon.Host, err error) {
	switch {
	case errors.Is(err, errNotFound), errors.Is(err, addon.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, addon.ErrTooManyLinks):
		writeError(w, http.StatusConflict, "calendar_too_many_links", "the event has too many links")
	case errors.Is(err, errTooMany):
		writeError(w, http.StatusConflict, "calendar_too_many", "you have reached the limit of 10,000 events")
	case errors.Is(err, errTooManyExceptions):
		writeError(w, http.StatusConflict, "calendar_too_many_exceptions",
			"this repeating event has reached the limit of 1,000 changed occurrences")
	case errors.Is(err, errTooMuchText):
		writeError(w, http.StatusConflict, "calendar_too_much_text", "your events have reached the limit of 32 MiB of text")
	case errors.Is(err, addon.ErrDiskFull):
		// 507, with no figure: the free room of the disk is not for everyone.
		writeError(w, http.StatusInsufficientStorage, "calendar_disk_full", "the server does not have enough free space")
	case errors.Is(err, addon.ErrStopped):
		writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the Calendar addon is stopped")
	default:
		h.Logger().Error("calendar request failed", "err", err)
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
		writeError(w, http.StatusRequestEntityTooLarge, "calendar_body_too_large", "request too large")
		return false
	}
	writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
	return false
}

// input is the body of POST and PATCH /events: every field optional,
// except the title, start, end and time zone of a new event.
type input struct {
	Title       *string       `json:"title"`
	Place       *string       `json:"place"`
	Description *string       `json:"description"`
	Colour      *string       `json:"colour"`
	AllDay      *bool         `json:"allDay"`
	Start       *civilJSON    `json:"start"`
	End         *civilJSON    `json:"end"`
	TZ          *string       `json:"tz"`
	Repeat      *recur.Repeat `json:"repeat"`
	// Until is the last day of a repeating event ("2026-06-30"); "" takes
	// the end away.
	Until *string `json:"until"`
}

// isHiddenFormat reports an invisible format character (Unicode Cf) other
// than the two joiners, refused in titles as Notes refuses them.
func isHiddenFormat(r rune) bool {
	return r != '‌' && r != '‍' && unicode.Is(unicode.Cf, r)
}

// line checks a one-line text field: trimmed, at most n characters, no
// control or hidden format character.
func line(s *string, n int, required bool) string {
	*s = strings.TrimSpace(*s)
	switch {
	case *s == "" && required:
		return "required"
	case utf8.RuneCountInString(*s) > n:
		return "too_long"
	case strings.ContainsFunc(*s, func(r rune) bool { return unicode.IsControl(r) || isHiddenFormat(r) }):
		return "invalid"
	}
	return ""
}

// apply puts the fields of in on f, and returns the problems by field: a
// new event (create) needs a title, a start, an end and a time zone. An
// event over whole days takes the dates of start and end, their times
// ignored.
func (in *input) apply(f *fields, create bool) map[string]string {
	bad := map[string]string{}
	set := func(field, code string) {
		if code != "" {
			bad[field] = code
		}
	}
	if create {
		for field, missing := range map[string]bool{"title": in.Title == nil, "start": in.Start == nil,
			"end": in.End == nil, "tz": in.TZ == nil} {
			if missing {
				bad[field] = "required"
			}
		}
	}
	if in.Title != nil {
		set("title", line(in.Title, maxTitle, true))
		f.title = *in.Title
	}
	if in.Place != nil {
		set("place", line(in.Place, maxPlace, false))
		f.place = *in.Place
	}
	if in.Description != nil {
		switch {
		case len(*in.Description) > MaxDescription:
			bad["description"] = "too_long"
		case !utf8.ValidString(*in.Description):
			bad["description"] = "invalid"
		}
		f.description = *in.Description
	}
	if in.Colour != nil {
		if !validColour(*in.Colour) {
			bad["colour"] = "invalid"
		}
		f.colour = *in.Colour
	}
	if in.AllDay != nil {
		f.allDay = *in.AllDay
	}
	read := func(field string, v *civilJSON, into *recur.Civil) {
		if v == nil {
			return
		}
		clock := v.Time
		if f.allDay {
			clock = "00:00"
		}
		c, err := recur.ParseCivil(v.Date, clock)
		if err != nil {
			bad[field] = "invalid"
			return
		}
		*into = c
	}
	read("start", in.Start, &f.start)
	read("end", in.End, &f.end)
	if f.allDay {
		f.start.Hour, f.start.Minute, f.end.Hour, f.end.Minute = 0, 0, 0, 0
	}
	if in.TZ != nil {
		loc, ok := recur.LoadZone(*in.TZ)
		if !ok {
			bad["tz"] = "invalid"
		} else {
			f.tz = loc.String()
		}
	}
	if len(bad) == 0 {
		set(checkTimes(f.times))
	}
	return bad
}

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

// fieldErrors is a validation found inside a transaction.
type fieldErrors map[string]string

func (fieldErrors) Error() string { return "calendar: invalid fields" }

// failWrite answers the error of a write: field errors as 422, the rest as
// fail does.
func failWrite(w http.ResponseWriter, h addon.Host, err error) {
	var fe fieldErrors
	if errors.As(err, &fe) {
		writeFields(w, fe)
		return
	}
	fail(w, h, err)
}

// setSeries puts the repeat of in on e and works out what follows from its
// fields: the anchors of the series are the day and month of its first
// occurrence, and the moments are those of that occurrence.
func setSeries(e *event, in *input) map[string]string {
	if in.Repeat != nil {
		if !in.Repeat.Valid() {
			return map[string]string{"repeat": "invalid"}
		}
		e.repeat = *in.Repeat
	}
	if in.Until != nil {
		e.until = recur.Civil{}
		if *in.Until != "" {
			u, err := recur.ParseCivil(*in.Until, "00:00")
			if err != nil {
				return map[string]string{"until": "invalid"}
			}
			e.until = u
		}
	}
	if !e.series().repeats() {
		// Only a repeating event has a last day.
		e.until = recur.Civil{}
	}
	if field, code := checkUntil(e.series()); field != "" {
		return map[string]string{field: code}
	}
	e.aDay, e.aMonth = e.start.Day, int(e.start.Month)
	start, end := e.moments()
	e.startAt, e.endAt = msOf(start), msOf(end)
	return nil
}

func (a *Addon) createRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var in input
	if !decode(w, r, &in) {
		return
	}
	now := msOf(h.Now())
	e := event{owner: caller.ID, fields: fields{colour: Colours[0]}, repeat: recur.Once, created: now, updated: now}
	if bad := in.apply(&e.fields, true); len(bad) > 0 {
		writeFields(w, bad)
		return
	}
	if bad := setSeries(&e, &in); len(bad) > 0 {
		writeFields(w, bad)
		return
	}
	err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		size := e.textBytes()
		if err := checkCeilings(r.Context(), tx, caller.ID, 1, size); err != nil {
			return err
		}
		if err := h.RequireRoom(r.Context(), size+rowOverhead); err != nil {
			return err
		}
		id, err := insertEvent(r.Context(), tx, e)
		e.id = id
		return err
	})
	if err != nil {
		fail(w, h, err)
		return
	}
	out := toJSON(e, e.fields, "", false, true)
	if e.series().repeats() {
		out.Exceptions = new(int) // a new series has none
	}
	writeJSON(w, http.StatusCreated, out)
}

// occurrenceOf reads the occurrence key of the query (?occurrence=) of a
// repeating event e: "" when there is none (the whole event), errNotFound
// when it is not one of e's occurrences.
func occurrenceOf(r *http.Request, e event) (string, recur.Civil, error) {
	raw := r.URL.Query().Get("occurrence")
	if raw == "" {
		return "", recur.Civil{}, nil
	}
	c, err := recur.ParseStored(raw)
	if err != nil || !e.series().repeats() || !e.series().isOccurrence(c) {
		return "", recur.Civil{}, errNotFound
	}
	return c.String(), c, nil
}

// occurrenceFields are the fields of one occurrence of e: those of its
// exception when it was changed on its own, or the event's moved to it.
// errNotFound when it was deleted.
func occurrenceFields(ctx context.Context, q querier, e event, key string, c recur.Civil) (fields, bool, error) {
	x, found, err := exceptionOf(ctx, q, e.id, key)
	switch {
	case err != nil:
		return fields{}, false, err
	case found && x.cancelled:
		return fields{}, false, errNotFound
	case found:
		return x.fields, true, nil
	}
	f := e.fields
	f.times = e.series().at(c)
	return f, false, nil
}

func (a *Addon) getRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	e, err := ownedEvent(r.Context(), h.DB(), caller, r.PathValue("id"), View)
	if err != nil {
		fail(w, h, err)
		return
	}
	key, c, err := occurrenceOf(r, e)
	if err != nil {
		fail(w, h, err)
		return
	}
	out := toJSON(e, e.fields, "", false, true)
	if key != "" {
		f, moved, err := occurrenceFields(r.Context(), h.DB(), e, key, c)
		if err != nil {
			fail(w, h, err)
			return
		}
		out = toJSON(e, f, key, moved, true)
	}
	if err := withExceptions(r.Context(), h.DB(), &out, e); err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// updateRoute serves PATCH /events/{id}: the whole event ("all"), or with
// ?occurrence= one occurrence of a repeating event on its own ("this one").
func (a *Addon) updateRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var in input
	if !decode(w, r, &in) {
		return
	}
	var out eventJSON
	err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		e, err := ownedEvent(r.Context(), tx, caller, r.PathValue("id"), Edit)
		if err != nil {
			return err
		}
		key, c, err := occurrenceOf(r, e)
		if err != nil {
			return err
		}
		now := msOf(h.Now())
		if key != "" {
			out, err = updateOne(r.Context(), tx, h, e, key, c, &in, now)
			return err
		}
		old, before := e.series(), e.textBytes()
		if bad := in.apply(&e.fields, false); len(bad) > 0 {
			return fieldErrors(bad)
		}
		if bad := setSeries(&e, &in); len(bad) > 0 {
			return fieldErrors(bad)
		}
		e.updated = now
		if grow := e.textBytes() - before; grow > 0 {
			if err := checkCeilings(r.Context(), tx, caller.ID, 0, grow); err != nil {
				return err
			}
			if err := h.RequireRoom(r.Context(), grow); err != nil {
				return err
			}
		}
		if !keepsExceptions(old, e.series()) {
			if err := deleteExceptions(r.Context(), tx, e.id); err != nil {
				return err
			}
		}
		if err := saveEvent(r.Context(), tx, e); err != nil {
			return err
		}
		out = toJSON(e, e.fields, "", false, true)
		return withExceptions(r.Context(), tx, &out, e)
	})
	if err != nil {
		failWrite(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// updateOne changes one occurrence of e on its own: the repeat belongs to
// the event, not to one of its occurrences.
func updateOne(ctx context.Context, tx *sql.Tx, h addon.Host, e event, key string, c recur.Civil, in *input, now int64) (eventJSON, error) {
	if in.Repeat != nil {
		return eventJSON{}, fieldErrors{"repeat": "not_for_one"}
	}
	if in.Until != nil {
		return eventJSON{}, fieldErrors{"until": "not_for_one"}
	}
	f, found, err := occurrenceFields(ctx, tx, e, key, c)
	if err != nil {
		return eventJSON{}, err
	}
	before := int64(0)
	if found {
		before = f.textBytes()
	}
	if bad := in.apply(&f, false); len(bad) > 0 {
		return eventJSON{}, fieldErrors(bad)
	}
	if grow := f.textBytes() - before; grow > 0 || !found {
		if err := checkCeilings(ctx, tx, e.owner, 0, grow); err != nil {
			return eventJSON{}, err
		}
		if err := h.RequireRoom(ctx, max(grow, 0)+rowOverhead); err != nil {
			return eventJSON{}, err
		}
	}
	start, end := f.moments()
	x := exception{eventID: e.id, owner: e.owner, occurrence: key, fields: f,
		startAt: msOf(start), endAt: msOf(end), updated: now}
	if err := putException(ctx, tx, x); err != nil {
		return eventJSON{}, err
	}
	out := toJSON(e, f, key, true, true)
	return out, withExceptions(ctx, tx, &out, e)
}

// deleteRoute serves DELETE /events/{id}: the whole event and its links,
// or with ?occurrence= one occurrence of a repeating event.
func (a *Addon) deleteRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		e, err := ownedEvent(r.Context(), tx, caller, r.PathValue("id"), Delete)
		if err != nil {
			return err
		}
		key, _, err := occurrenceOf(r, e)
		if err != nil {
			return err
		}
		if key != "" {
			return putException(r.Context(), tx, exception{eventID: e.id, owner: e.owner, occurrence: key,
				cancelled: true, fields: fields{colour: Colours[0]}, updated: msOf(h.Now())})
		}
		if err := deleteExceptions(r.Context(), tx, e.id); err != nil {
			return err
		}
		if _, err = tx.ExecContext(r.Context(), `DELETE FROM a_calendar_events WHERE id = ? AND owner_id = ?`,
			e.id, int64(caller.ID)); err != nil {
			return err
		}
		// The links go with the event, in the same transaction.
		return h.Links().UnlinkObjectIn(r.Context(), tx, strconv.FormatInt(e.id, 10))
	})
	if err != nil {
		fail(w, h, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// limitParam reads ?limit=, def when absent.
func limitParam(s string, def int) (int, bool) {
	if s == "" {
		return def, true
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > maxLimit {
		return 0, false
	}
	return n, true
}

// windowRoute serves GET /occurrences?from=&to=&limit=: the occurrences of
// the caller's events between two moments (RFC 3339, sent by the browser
// for the days it shows).
func (a *Addon) windowRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	qv := r.URL.Query()
	from, err1 := time.Parse(time.RFC3339Nano, qv.Get("from"))
	to, err2 := time.Parse(time.RFC3339Nano, qv.Get("to"))
	limit, ok := limitParam(qv.Get("limit"), defaultLimit)
	if err1 != nil || err2 != nil || !to.After(from) || to.Sub(from) > maxWindow || !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid query")
		return
	}
	list, more, err := window(r.Context(), h.DB(), caller.ID, from, to, limit)
	if err != nil {
		fail(w, h, err)
		return
	}
	out := struct {
		Occurrences []eventJSON `json:"occurrences"`
		More        bool        `json:"more"`
	}{Occurrences: make([]eventJSON, len(list)), More: more}
	for i, s := range list {
		key := ""
		if s.e.series().repeats() {
			key = s.o.key
		}
		f := s.e.fields
		f.times = s.o.t
		out.Occurrences[i] = toJSON(s.e, f, key, s.moved, false)
	}
	writeJSON(w, http.StatusOK, out)
}

// linkedRoute serves GET /events?node=&limit=: the caller's events linked
// to a file or folder they may read (404 otherwise).
func (a *Addon) linkedRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	qv := r.URL.Query()
	limit, ok := limitParam(qv.Get("limit"), defaultLimit)
	node := qv.Get("node")
	if !ok || node == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid query")
		return
	}
	ids, err := h.Links().OfNode(r.Context(), caller.ID, node)
	if err != nil {
		fail(w, h, err)
		return
	}
	list, err := linkedEvents(r.Context(), h.DB(), caller.ID, objectIDsJSON(ids), limit)
	if err != nil {
		fail(w, h, err)
		return
	}
	out := struct {
		Events []eventJSON `json:"events"`
	}{Events: make([]eventJSON, len(list))}
	for i, e := range list {
		out.Events[i] = toJSON(e, e.fields, "", false, false)
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *Addon) linksRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	e, err := ownedEvent(r.Context(), h.DB(), caller, r.PathValue("id"), View)
	if err != nil {
		fail(w, h, err)
		return
	}
	nodes, err := h.Links().OfObject(r.Context(), caller.ID, strconv.FormatInt(e.id, 10))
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
	e, err := ownedEvent(r.Context(), h.DB(), caller, r.PathValue("id"), Link)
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
	if err := h.Links().Link(r.Context(), caller.ID, strconv.FormatInt(e.id, 10), r.PathValue("node")); err != nil {
		fail(w, h, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *Addon) unlinkRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	e, err := ownedEvent(r.Context(), h.DB(), caller, r.PathValue("id"), Link)
	if err != nil {
		fail(w, h, err)
		return
	}
	linkID, err := strconv.ParseInt(r.PathValue("link"), 10, 64)
	if err != nil || linkID <= 0 {
		fail(w, h, errNotFound)
		return
	}
	// Unlink takes the link only when it belongs to this event.
	if err := h.Links().Unlink(r.Context(), strconv.FormatInt(e.id, 10), linkID); err != nil {
		fail(w, h, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// searchRoute serves GET /search?q=&limit=.
func (a *Addon) searchRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	qv := r.URL.Query()
	q := qv.Get("q")
	limit, ok := limitParam(qv.Get("limit"), searchLimit)
	if utf8.RuneCountInString(q) > maxQuery || !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid query")
		return
	}
	hits, err := search(r.Context(), h.DB(), caller.ID, q, limit)
	if err != nil {
		fail(w, h, err)
		return
	}
	out := struct {
		Events []eventJSON `json:"events"`
	}{Events: make([]eventJSON, len(hits))}
	for i, x := range hits {
		out.Events[i] = toJSON(x.e, x.e.fields, "", false, false)
	}
	writeJSON(w, http.StatusOK, out)
}
