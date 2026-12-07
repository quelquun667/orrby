package calendar

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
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
		// The repeat as a rule (#68), null when none; ruleForeign the
		// RRULE of a device outside the subset, shown by its first date.
		Rule        *recur.Rule `json:"rule"`
		RuleForeign *string     `json:"ruleForeign"`
		// What the text of a device holds that Orrby does not show:
		// untitled (title is then ""), the fields cut (read only in the
		// web), what is kept (alarms, attendees...), the zone (known,
		// guessed, unknown) and a floating time.
		Untitled  bool     `json:"untitled"`
		Truncated []string `json:"truncated"`
		Kept      []string `json:"kept"`
		Zone      string   `json:"zone"`
		Floating  bool     `json:"floating"`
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
	if r, ok := storedRuleOf(e); ok {
		j.Rule = &r
	}
	if e.foreign != "" {
		j.RuleForeign = &e.foreign
	}
	j.Untitled = e.shape.Untitled && f.title == untitledTitle
	if j.Untitled {
		j.Title = ""
	}
	j.Truncated, j.Kept = nonNil(e.shape.Truncated), nonNil(e.shape.Kept)
	j.Zone, j.Floating = orDefault(e.shape.Zone, "known"), e.shape.Floating
	return j
}

// nonNil is list, [] for none.
func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// storedRuleOf is the rule of a repeating event as the API shows it: with
// its Count or Until; a row before 1.6 as recur.LegacyRule.
func storedRuleOf(e event) (recur.Rule, bool) {
	switch {
	case !e.series().repeats():
		return recur.Rule{}, false
	case e.hasRule:
		return e.rule, true
	}
	return recur.Series{Start: e.start, Rule: recur.LegacyRule(e.repeat, e.until)}.Canon(), true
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
	Field   string            `json:"field,omitempty"`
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
	// the end away. Repeat and Until are those of an older page: with Rule
	// in the same request, 422 rule conflict.
	Until *string `json:"until"`
	// Rule is the repeat (#68): a RepeatRule, or null for none.
	Rule json.RawMessage `json:"rule"`
	// ReplaceRule lets Rule (or Repeat) replace the rule of a device.
	ReplaceRule bool `json:"replaceRule"`
	// HomeTZ is the browser's zone, sent apart from tz: it becomes the
	// collection's zone (home_tz), that of the floating times and whole
	// days a device writes next. Nothing else changes it.
	HomeTZ *string `json:"homeTz"`
}

// homeTZ is the zone in.HomeTZ names, "" when none (apply checked it).
func (in *input) homeTZ() string {
	if in.HomeTZ == nil {
		return ""
	}
	if loc, ok := recur.LoadZone(*in.HomeTZ); ok {
		return loc.String()
	}
	return ""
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
	// An event without a title on the device has the placeholder as its title:
	// an empty title sent for it (the web's field was never filled) changes
	// nothing. Emptying a real title stays refused.
	skipTitle := !create && in.Title != nil && f.title == untitledTitle && strings.TrimSpace(*in.Title) == ""
	if in.Title != nil && !skipTitle {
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
	if in.HomeTZ != nil {
		if _, ok := recur.LoadZone(*in.HomeTZ); !ok {
			bad["homeTz"] = "invalid"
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
	var ce conflictError
	if errors.As(err, &ce) {
		writeJSON(w, http.StatusConflict, struct {
			Error errorDetail `json:"error"`
		}{errorDetail{Code: ce.code, Message: ce.message, Field: ce.field}})
		return
	}
	fail(w, h, err)
}

// conflictError is a 409 found inside a transaction: a device's rule
// changed without replaceRule, a field cut changed.
type conflictError struct{ code, message, field string }

func (c conflictError) Error() string { return "calendar: " + c.code }

// applyRule puts the repeat of in on d, whose repeat was before's: a rule
// (RepeatRule or null), or the repeat and until of an older page, which
// change nothing when they say what is there. A device's rule is replaced
// only with replaceRule.
func applyRule(d *derived, in *input, before derived) error {
	if in.Rule != nil && (in.Repeat != nil || in.Until != nil) {
		return fieldErrors{"rule": "conflict"}
	}
	untilNow := ""
	if before.hasRule && before.until != (recur.Civil{}) {
		untilNow = before.until.Date()
	}
	older := in.Repeat != nil && *in.Repeat != before.repeat() || in.Until != nil && *in.Until != untilNow
	if in.Rule == nil && !older {
		follow(d, before)
		return finishRule(d)
	}
	if before.foreign != "" && !in.ReplaceRule {
		return conflictError{code: "calendar_foreign_rule", message: "the repeat was set on a device"}
	}
	d.foreign, d.foreignUntil = "", recur.Civil{}
	if in.Rule != nil {
		if string(in.Rule) == "null" {
			d.hasRule, d.rule = false, recur.Rule{}
			return finishRule(d)
		}
		var r recur.Rule
		if err := json.Unmarshal(in.Rule, &r); err != nil {
			return fieldErrors{"rule": "invalid"}
		}
		if bad := recur.CheckRule(r, d.f.start); len(bad) > 0 {
			return fieldErrors(bad)
		}
		// WeekStart and a yearly Clamp are not in the JSON: those of the
		// rule in place stay, a new rule takes Monday and the last day.
		r.WeekStart = time.Monday
		if r.Freq == recur.Yearly {
			r.Clamp = true
		}
		if before.hasRule && before.rule.Freq == r.Freq {
			r.WeekStart = before.rule.WeekStart
			if r.Freq == recur.Yearly {
				r.Clamp = before.rule.Clamp
			}
		}
		d.rule, d.hasRule = r, true
		return finishRule(d)
	}
	if in.Repeat != nil {
		if !in.Repeat.Valid() {
			return fieldErrors{"repeat": "invalid"}
		}
		if *in.Repeat != before.repeat() {
			d.rule, d.hasRule = recur.LegacyRule(*in.Repeat, recur.Civil{}), *in.Repeat != recur.Once
		}
	}
	if in.Until != nil && d.hasRule {
		var u recur.Civil
		if *in.Until != "" {
			var err error
			if u, err = recur.ParseCivil(*in.Until, "00:00"); err != nil {
				return fieldErrors{"until": "invalid"}
			}
		}
		d.rule.Until, d.rule.Count = u, 0
	}
	follow(d, before)
	return finishRule(d)
}

// follow keeps a rule on the start when only the start moves: the weekday
// or the day of the month that was the start's becomes the new start's,
// as the anchors of a row before 1.6 did.
func follow(d *derived, before derived) {
	if !d.hasRule || !before.hasRule || d.f.start == before.f.start {
		return
	}
	old := before.f.start
	switch {
	case d.rule.Freq == recur.Weekly && len(d.rule.Days) == 1 && d.rule.Days[0] == naive(old).Weekday():
		d.rule.Days = nil
	case d.rule.Freq == recur.Monthly && d.rule.Nth == 0 && d.rule.MonthDay == old.Day:
		d.rule.MonthDay = 0
	}
}

// finishRule puts d's rule in its canonical form and works out its last
// day; an end before the start is refused.
func finishRule(d *derived) error {
	if !d.hasRule || d.rule.Freq == recur.Once || !d.rule.Freq.Valid() {
		d.hasRule, d.rule, d.until = false, recur.Rule{}, recur.Civil{}
		return nil
	}
	d.rule = recur.Series{Start: d.f.start, Rule: d.rule}.Canon()
	if d.rule.Until != (recur.Civil{}) && d.rule.Until.Date() < d.f.start.Date() {
		return fieldErrors{"until": "before_start"}
	}
	d.until = lastDayOf(d.f.start, d.rule)
	return nil
}

// state is an event as a change starts from: what its columns or its text
// say (d), and its text read (res, nil without one).
type state struct {
	d   derived
	res *calobj.Resource
}

// current reads the state of e: its exceptions, and its text drawn again
// in the zone its columns were drawn in (read_tz), never the collection's
// zone of now: the page sends back the columns, and a text read otherwise
// would look moved (its EXDATE and RECURRENCE-ID then dropped).
func current(ctx context.Context, q querier, e event) (state, error) {
	xs, err := exceptionsOf(ctx, q, e.id)
	if err != nil {
		return state{}, err
	}
	if !e.kept {
		d := derivedOf(e, xs)
		d.sameXs = true
		return state{d: d}, nil
	}
	text, err := textOf(ctx, q, e)
	if err != nil {
		return state{}, err
	}
	res, err := calobj.Parse(ctx, text, string(addon.SyncEvents))
	if err != nil {
		return state{}, err
	}
	d, err := deriveEvent(res, e.readZone())
	return state{d: d, res: res}, err
}

// save writes a change made in the web: on the columns of an event
// without text, else merged into its text, the columns then drawn again
// from the result, which must say what was asked. The text is read and
// merged in the zone of e (read_tz), as current read it. homeTZ, the
// browser's zone, becomes the collection's.
func save(ctx context.Context, tx *sql.Tx, h addon.Host, e *event, cur state, after derived,
	homeTZ string) (event, error) {
	now := h.Now()
	home := e.readZone()
	if cur.res == nil {
		after.updated = msOf(now)
		return writeItem(ctx, tx, h, e.owner, e, after, writeOpts{ceilings: true, homeTZ: homeTZ})
	}
	res, err := merge(cur.res, cur.d, after, home, now)
	if err != nil {
		return event{}, err
	}
	text := res.Encode()
	again, err := calobj.Parse(ctx, text, string(addon.SyncEvents))
	if err != nil {
		return event{}, err
	}
	d, err := deriveEvent(again, home)
	if err != nil {
		return event{}, err
	}
	if d.f != after.f || !sameRepeat(d, after) || !sameExceptions(d.xs, after.xs) {
		h.Logger().Error("calendar: a change does not read back from its text", "event", e.id)
		return event{}, errors.New("calendar: merge diverged")
	}
	return writeItem(ctx, tx, h, e.owner, e, d, writeOpts{text: text, ceilings: true, homeTZ: homeTZ})
}

// sameExceptions compares two lists of exceptions in order of key.
func sameExceptions(a, b []exception) bool {
	return slices.EqualFunc(a, b, sameException)
}

// withException is xs with x in place of the exception of its key.
func withException(xs []exception, x exception) []exception {
	m := map[string]exception{}
	for _, y := range xs {
		m[y.occurrence] = y
	}
	m[x.occurrence] = x
	return sortedExceptions(m)
}

// merge is mergeEvent; a test makes it lose a line, to see save refuse.
var merge = mergeEvent

// truncatedChanged refuses a change of a field Orrby shows cut.
func truncatedChanged(before derived, after fields) error {
	for _, name := range before.shape.Truncated {
		changed := name == "title" && after.title != before.f.title || name == "place" && after.place != before.f.place ||
			name == "description" && after.description != before.f.description
		if changed {
			return conflictError{code: "calendar_truncated", message: "the full text is on your device", field: name}
		}
	}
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
	d := derivedOf(e, nil)
	if err := applyRule(&d, &in, d); err != nil {
		failWrite(w, h, err)
		return
	}
	err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		var err error
		e, err = writeItem(r.Context(), tx, h, caller.ID, nil, d, writeOpts{ceilings: true, homeTZ: in.homeTZ()})
		return err
	})
	if err != nil {
		failWrite(w, h, err)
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
// An event with a text kept takes the change in its text (mergeEvent).
func (a *Addon) updateRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var in input
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	var out eventJSON
	err := inTx(ctx, h, func(tx *sql.Tx) error {
		e, err := ownedEvent(ctx, tx, caller, r.PathValue("id"), Edit)
		if err != nil {
			return err
		}
		key, c, err := occurrenceOf(r, e)
		if err != nil {
			return err
		}
		cur, err := current(ctx, tx, e)
		if err != nil {
			return err
		}
		after := cur.d
		if key != "" {
			switch {
			case in.Rule != nil:
				return fieldErrors{"rule": "not_for_one"}
			case in.Repeat != nil:
				return fieldErrors{"repeat": "not_for_one"}
			case in.Until != nil:
				return fieldErrors{"until": "not_for_one"}
			}
			f, _, err := occurrenceFields(ctx, tx, e, key, c)
			if err != nil {
				return err
			}
			if bad := in.apply(&f, false); len(bad) > 0 {
				return fieldErrors(bad)
			}
			x := exception{occurrence: key, fields: f, updated: msOf(h.Now())}
			after.xs, after.up = withException(cur.d.xs, x), []exception{x}
			saved, err := save(ctx, tx, h, &e, cur, after, in.homeTZ())
			if err != nil {
				return err
			}
			out = toJSON(saved, f, key, true, true)
			return withExceptions(ctx, tx, &out, saved)
		}
		if bad := in.apply(&after.f, false); len(bad) > 0 {
			return fieldErrors(bad)
		}
		if err := truncatedChanged(cur.d, after.f); err != nil {
			return err
		}
		if err := applyRule(&after, &in, cur.d); err != nil {
			return err
		}
		if !keepsExceptions(cur.d.series(), after.series()) {
			after.xs, after.sameXs = nil, false
		}
		saved, err := save(ctx, tx, h, &e, cur, after, in.homeTZ())
		if err != nil {
			return err
		}
		out = toJSON(saved, saved.fields, "", false, true)
		return withExceptions(ctx, tx, &out, saved)
	})
	if err != nil {
		failWrite(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// deleteRoute serves DELETE /events/{id}: the whole event and its links,
// with a trace for the devices, or with ?occurrence= one occurrence of a
// repeating event (an EXDATE in a text kept).
func (a *Addon) deleteRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	ctx := r.Context()
	err := inTx(ctx, h, func(tx *sql.Tx) error {
		e, err := ownedEvent(ctx, tx, caller, r.PathValue("id"), Delete)
		if err != nil {
			return err
		}
		key, _, err := occurrenceOf(r, e)
		if err != nil {
			return err
		}
		if key == "" {
			return deleteItem(ctx, tx, h, e)
		}
		cur, err := current(ctx, tx, e)
		if err != nil {
			return err
		}
		x := exception{occurrence: key, cancelled: true, fields: fields{colour: Colours[0]}, updated: msOf(h.Now())}
		after := cur.d
		after.xs, after.up = withException(cur.d.xs, x), []exception{x}
		_, err = save(ctx, tx, h, &e, cur, after, "")
		return err
	})
	if err != nil {
		failWrite(w, h, err)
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
