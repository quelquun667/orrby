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
	"github.com/quelquun667/orrby/internal/addon/ical"
	"github.com/quelquun667/orrby/internal/addon/recur"
	"github.com/quelquun667/orrby/internal/addonshare"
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
	route("GET /calendars", a.calendarsRoute)
	route("POST /calendars", a.createCalendarRoute)
	route("PATCH /calendars/{cid}", a.updateCalendarRoute)
	route("DELETE /calendars/{cid}", a.deleteCalendarRoute)
	route("PUT /calendars/{cid}/view", a.viewRoute)
	route("GET /calendars/{cid}/shares", a.sharesRoute)
	route("PUT /calendars/{cid}/shares", a.putSharesRoute)
	route("GET /calendars/{cid}/shares/preview", a.previewRoute)
	route("GET /calendars/{cid}/export", a.calendarExportRoute)
	route("POST /calendars/{cid}/import/merge", a.calendarImportRoute(false))
	route("POST /calendars/{cid}/import/replace", a.calendarImportRoute(true))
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
		Occurrence  *string `json:"occurrence"`
		Title       string  `json:"title"`
		Place       string  `json:"place"`
		Description *string `json:"description,omitempty"`
		// Colour is null when the event takes its calendar's (1.9.0).
		Colour *string `json:"colour"`
		// CalendarID is its calendar; Level what the caller may do there.
		CalendarID string       `json:"calendarId"`
		Level      string       `json:"level"`
		AllDay     bool         `json:"allDay"`
		Start      civilJSON    `json:"start"`
		End        civilJSON    `json:"end"`
		TZ         string       `json:"tz"`
		StartAt    string       `json:"startAt"`
		EndAt      string       `json:"endAt"`
		Repeat     recur.Repeat `json:"repeat"`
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
	j := eventJSON{ID: strconv.FormatInt(e.id, 10), Title: f.title, Place: f.place, CalendarID: strconv.FormatInt(e.calendar, 10),
		AllDay: f.allDay, Start: civilOut(f.start), End: civilOut(f.end), TZ: f.tz,
		StartAt: stamp(start), EndAt: stamp(end), Repeat: e.repeat, Moved: moved,
		Created: stamp(time.UnixMilli(e.created)), Updated: stamp(time.UnixMilli(e.updated))}
	if key != "" {
		j.Occurrence = &key
	}
	if f.colour != "" {
		c := f.colour
		j.Colour = &c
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
	Details map[string]string `json:"details,omitempty"`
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
	var ol ownerLimit
	if errors.As(err, &ol) {
		code, message := "calendar_too_many", "the owner of this calendar has reached the limit of 10,000 events"
		if errors.Is(err, errTooMuchText) {
			code, message = "calendar_too_much_text", "the events of the owner of this calendar have reached the limit of 32 MiB of text"
		}
		writeJSON(w, http.StatusConflict, struct {
			Error errorDetail `json:"error"`
		}{errorDetail{Code: code, Message: message, Details: map[string]string{"owner": ol.owner}}})
		return
	}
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
	case errors.Is(err, errReadOnly):
		writeError(w, http.StatusForbidden, "calendar_read_only", "this calendar is shared with you to read only")
	case errors.Is(err, errNotOwner):
		writeError(w, http.StatusForbidden, "calendar_not_owner", "only the owner of this calendar may do this")
	case errors.Is(err, errTokenRefused):
		writeError(w, http.StatusForbidden, "token_not_allowed", "an API token may not do this")
	case errors.Is(err, errLast):
		writeError(w, http.StatusConflict, "calendar_last", "your last calendar cannot be deleted")
	case errors.Is(err, errTooManyCalendars):
		writeError(w, http.StatusConflict, "calendar_too_many_calendars", "you have reached the limit of 50 calendars")
	case errors.Is(err, errTooManyShown):
		writeError(w, http.StatusConflict, "calendar_too_many_shown", "at most 50 calendars show at once")
	case errors.Is(err, errUIDConflict):
		writeError(w, http.StatusConflict, "calendar_uid_conflict", "this event is in that calendar already")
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
	Title       *string `json:"title"`
	Place       *string `json:"place"`
	Description *string `json:"description"`
	// Colour is a name, or null to take the calendar's (1.9.0).
	Colour json.RawMessage `json:"colour"`
	// CalendarID is the calendar of a new event (absent: the default one),
	// or the one an event moves to.
	CalendarID *string       `json:"calendarId"`
	AllDay     *bool         `json:"allDay"`
	Start      *civilJSON    `json:"start"`
	End        *civilJSON    `json:"end"`
	TZ         *string       `json:"tz"`
	Repeat     *recur.Repeat `json:"repeat"`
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

// homeTZ is the zone in.HomeTZ names, "" when none (apply checked it) or
// when who does not own the calendar c: the zone is a setting of the
// calendar, and a person who may only change events leaves it as it is.
func (in *input) homeTZ(c cal, who addon.UserID) string {
	if in.HomeTZ == nil || c.owner != who {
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
	if len(in.Colour) > 0 {
		var c *string
		if json.Unmarshal(in.Colour, &c) != nil || (c != nil && !validColour(*c)) {
			bad["colour"] = "invalid"
		}
		f.colour = ""
		if c != nil {
			f.colour = *c
		}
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
func save(ctx context.Context, tx *sql.Tx, h addon.Host, e *event, c cal, cur state, after derived,
	homeTZ string) (event, error) {
	now := h.Now()
	home := e.readZone()
	if cur.res == nil {
		after.updated = msOf(now)
		return writeItem(ctx, tx, h, c, e, after, writeOpts{ceilings: true, homeTZ: homeTZ})
	}
	after = offUTC(cur.res.Master, after, home)
	// A series written in UTC that leaves UTC's clock keeps the moment of
	// its UNTIL: the last day is the one that moment falls on in the new
	// zone, as the text will be read back.
	if day, _, ok := keptUntil(cur.res, cur.d, after, home); ok {
		after.rule.Until = day
		after.until = day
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
	return writeItem(ctx, tx, h, c, e, d, writeOpts{text: text, ceilings: true, homeTZ: homeTZ})
}

// offUTC is after, asked of a series written in UTC (m, read on UTC's
// clock, #135) that no longer is one (no repeat, another zone): its UTC
// times are moved to home's clock, the same moments, since its text keeps
// them in UTC and reads them there; the main start when it no longer
// repeats, else the occurrences changed on their own.
func offUTC(m *ical.Component, after derived, home *time.Location) derived {
	repeats := after.series().repeats() || after.foreign != ""
	if !startsUTC(m) || !repeatsText(m) || repeats && !after.f.allDay && after.f.tz == "UTC" {
		return after
	}
	on := func(t times) times {
		if t.allDay || t.tz != "UTC" {
			return t
		}
		start, end := t.moments()
		return times{start: wallOf(start.In(home)), end: wallOf(end.In(home)), tz: home.String()}
	}
	if !repeats {
		after.f.times = on(after.f.times)
		return after
	}
	xs := make([]exception, len(after.xs))
	for i, x := range after.xs {
		if !x.cancelled {
			x.times = on(x.times)
		}
		xs[i] = x
	}
	after.xs = xs
	return after
}

// keptUntil is, for a series written in UTC that leaves UTC's clock (a
// repeat in another zone than UTC), the last day its UNTIL names read in the
// new zone (day) and the UNTIL as written (raw), when the change keeps that
// UNTIL: the day sent is the one the series had on UTC's clock, or the one
// its UNTIL falls on in the new zone (what the web shows). The UNTIL then
// stays the same moment, in UTC with its Z (RFC 5545, 3.3.10), so that the
// occurrences are the same: its day on UTC's clock would be the end of
// another day in the new zone. When the moment of the start changes, the
// moment is not kept (raw is empty): the last day is the one the form
// showed (the UNTIL read with the old start time, in the new zone) and the
// UNTIL is the end of that day in the new zone. Any other day is the end of
// that day in the new zone.
func keptUntil(res *calobj.Resource, before, after derived, home *time.Location) (day recur.Civil, raw string, ok bool) {
	m := res.Master
	repeats := after.series().repeats() || after.foreign != ""
	if !startsUTC(m) || !repeatsText(m) || !repeats || after.f.allDay || after.f.tz == "UTC" ||
		!before.hasRule || !after.hasRule || before.rule.Until == (recur.Civil{}) || after.rule.Until == (recur.Civil{}) {
		return recur.Civil{}, "", false
	}
	rules := m.All("RRULE")
	if len(rules) != 1 {
		return recur.Civil{}, "", false
	}
	for _, part := range strings.Split(rules[0].Value, ";") {
		if k, v, cut := strings.Cut(part, "="); cut && strings.EqualFold(strings.TrimSpace(k), "UNTIL") {
			raw = strings.TrimSpace(v)
		}
	}
	if d, err := ical.ParseDateTime(ical.Prop{Name: "UNTIL", Value: raw}); err != nil || !d.UTC {
		return recur.Civil{}, "", false
	}
	// The form showed the day of the old start's clock in the new zone: when
	// the moment of the start changes, the day is read with that clock.
	t := after.f.times
	moved := recur.Instant(before.f.start, before.f.zone()) != recur.Instant(t.start, t.zone())
	if moved {
		t.start = wallOf(recur.Instant(before.f.start, before.f.zone()).In(t.zone()))
	}
	day, err := newZoneReader(res.Cal, m, home).untilDay(t)(raw)
	if err != nil || after.rule.Until != before.rule.Until && after.rule.Until != day {
		return recur.Civil{}, "", false
	}
	if moved {
		raw = ""
	}
	return day, raw, true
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
	// A new event takes its calendar's colour unless one is chosen.
	e := event{owner: caller.ID, repeat: recur.Once, created: now, updated: now}
	if bad := in.apply(&e.fields, true); len(bad) > 0 {
		writeFields(w, bad)
		return
	}
	d := derivedOf(e, nil)
	if err := applyRule(&d, &in, d); err != nil {
		failWrite(w, h, err)
		return
	}
	ctx := r.Context()
	var l addonshare.Level
	err := inTx(ctx, h, func(tx *sql.Tx) error {
		var c cal
		var err error
		if in.CalendarID == nil {
			c, err = ensureDefault(ctx, tx, caller.ID)
			l = addonshare.Owner
		} else {
			c, l, err = calendarFor(ctx, h, tx, caller.ID, *in.CalendarID, addonshare.Write)
		}
		if err != nil {
			return err
		}
		e, err = writeItem(ctx, tx, h, c, nil, d, writeOpts{ceilings: true, homeTZ: in.homeTZ(c, caller.ID)})
		return withOwner(ctx, h, caller, c, err)
	})
	if err != nil {
		failWrite(w, h, err)
		return
	}
	out := toJSON(e, e.fields, "", false, true)
	out.Level = levelName(l)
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
	e, _, l, err := eventFor(r.Context(), h, h.DB(), caller, r.PathValue("id"), addonshare.View)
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
	out.Level = levelName(l)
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
		e, ec, l, err := eventFor(ctx, h, tx, caller, r.PathValue("id"), addonshare.Write)
		if err != nil {
			return err
		}
		key, c, err := occurrenceOf(r, e)
		if err != nil {
			return err
		}
		if in.CalendarID != nil && *in.CalendarID != ec.objectID() {
			if key != "" {
				return fieldErrors{"calendarId": "not_for_one"}
			}
			if ec, l, err = moveEvent(ctx, tx, h, caller, &e, ec, *in.CalendarID); err != nil {
				return err
			}
		}
		defer func() { out.Level = levelName(l) }()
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
			saved, err := save(ctx, tx, h, &e, ec, cur, after, in.homeTZ(ec, caller.ID))
			if err != nil {
				return withOwner(ctx, h, caller, ec, err)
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
		if shift, ok := keptKeys(cur.d, after); !ok {
			after.xs, after.sameXs = nil, false
		} else if shift != 0 {
			// A series on UTC's clock moved to the browser's at the same
			// moments: its exceptions stay, keyed on the new clock.
			after.xs, after.sameXs = movedKeys(after.xs, shift), false
		}
		saved, err := save(ctx, tx, h, &e, ec, cur, after, in.homeTZ(ec, caller.ID))
		if err != nil {
			return withOwner(ctx, h, caller, ec, err)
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
		e, ec, _, err := eventFor(ctx, h, tx, caller, r.PathValue("id"), addonshare.Write)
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
		_, err = save(ctx, tx, h, &e, ec, cur, after, "")
		return withOwner(ctx, h, caller, ec, err)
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
	var ids []int64
	if raw := qv.Get("calendars"); raw != "" {
		parts := strings.Split(raw, ",")
		if len(parts) > maxShown {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid query")
			return
		}
		ids = []int64{}
		for _, p := range parts {
			id, ok := parseCalendarID(p)
			if !ok {
				writeError(w, http.StatusBadRequest, "bad_request", "invalid query")
				return
			}
			ids = append(ids, id)
		}
	}
	seenList, err := a.visible(r.Context(), h, caller.ID)
	if err != nil {
		fail(w, h, err)
		return
	}
	shownList := shownIDs(seenList, ids)
	levels := map[int64]addonshare.Level{}
	for _, s := range shownList {
		levels[s.c.id] = s.level
	}
	list, more, err := window(r.Context(), h.DB(), calIDs(shownList), from, to, limit)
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
		out.Occurrences[i].Level = levelName(levels[s.e.calendar])
	}
	writeJSON(w, http.StatusOK, out)
}

// linkedRoute serves GET /events?node=&limit=: the events of every
// calendar the caller sees (Read is enough, hidden ones included) linked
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
	seenList, err := a.visible(r.Context(), h, caller.ID)
	if err != nil {
		fail(w, h, err)
		return
	}
	levels := levelsOf(seenList)
	list, err := linkedEvents(r.Context(), h.DB(), calIDs(seenList), objectIDsJSON(ids), limit)
	if err != nil {
		fail(w, h, err)
		return
	}
	out := struct {
		Events []eventJSON `json:"events"`
	}{Events: make([]eventJSON, len(list))}
	for i, e := range list {
		out.Events[i] = toJSON(e, e.fields, "", false, false)
		out.Events[i].Level = levelName(levels[e.calendar])
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *Addon) linksRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	e, _, _, err := eventFor(r.Context(), h, h.DB(), caller, r.PathValue("id"), addonshare.View)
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
	e, _, _, err := eventFor(r.Context(), h, h.DB(), caller, r.PathValue("id"), addonshare.Link)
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
	e, _, _, err := eventFor(r.Context(), h, h.DB(), caller, r.PathValue("id"), addonshare.Link)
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
	hits, levels, err := a.searchShown(r.Context(), h, caller.ID, q, limit)
	if err != nil {
		fail(w, h, err)
		return
	}
	out := struct {
		Events []eventJSON `json:"events"`
	}{Events: make([]eventJSON, len(hits))}
	for i, x := range hits {
		out.Events[i] = toJSON(x.e, x.e.fields, "", false, false)
		out.Events[i].Level = levelName(levels[x.e.calendar])
	}
	writeJSON(w, http.StatusOK, out)
}

// eventFor reads the event {id}, its calendar and caller's level there,
// and refuses what the level does not allow of act: errNotFound for None,
// byte for byte as for an event that does not exist (S2), errReadOnly or
// errNotOwner for a person who sees it (S3).
func eventFor(ctx context.Context, h addon.Host, q querier, caller addon.Account, rawID string,
	act addonshare.Action) (event, cal, addonshare.Level, error) {
	e, err := eventByID(ctx, q, rawID)
	if err != nil {
		return event{}, cal{}, addonshare.None, err
	}
	c, err := calendarByID(ctx, q, e.calendar)
	if err != nil {
		return event{}, cal{}, addonshare.None, err
	}
	l, err := levelOf(ctx, h, caller.ID, c)
	if err != nil {
		return event{}, cal{}, addonshare.None, err
	}
	if err := need(l, act); err != nil {
		return event{}, cal{}, addonshare.None, err
	}
	return e, c, l, nil
}

// moveEvent moves e from the calendar from to the one raw names, in tx:
// a calendar of the same owner where caller may change the events (owner's
// decision, 2026-12-12), else 422 calendarId other_owner. A calendar that
// has the event's UID already refuses it (409), nothing changed. The event
// keeps its id and its links; a trace leaves from, and its name is
// orrby-<id>.ics when to has its own already. The write that follows gives
// it a revision of to.
func moveEvent(ctx context.Context, tx *sql.Tx, h addon.Host, caller addon.Account, e *event, from cal,
	raw string) (cal, addonshare.Level, error) {
	other := fieldErrors{"calendarId": "other_owner"}
	id, ok := parseCalendarID(raw)
	if !ok {
		return cal{}, addonshare.None, other
	}
	to, err := calendarByID(ctx, tx, id)
	if errors.Is(err, errNotFound) {
		return cal{}, addonshare.None, other
	}
	if err != nil {
		return cal{}, addonshare.None, err
	}
	l, err := levelOf(ctx, h, caller.ID, to)
	if err != nil {
		return cal{}, addonshare.None, err
	}
	if to.owner != from.owner || !addonshare.Allows(l, addonshare.Write) {
		return cal{}, addonshare.None, other
	}
	var taken bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM a_calendar_events WHERE calendar_id = ? AND uid = ?)`,
		to.id, e.uid).Scan(&taken); err != nil {
		return cal{}, addonshare.None, err
	}
	if taken {
		return cal{}, addonshare.None, errUIDConflict
	}
	seq, err := bump(ctx, tx, from.id, h.Now())
	if err != nil {
		return cal{}, addonshare.None, err
	}
	if err := leaveTrace(ctx, tx, from.id, e.href, seq, h.Now()); err != nil {
		return cal{}, addonshare.None, err
	}
	href := e.href
	if href != "" {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM a_calendar_events WHERE calendar_id = ? AND href = ?)`,
			to.id, href).Scan(&taken); err != nil {
			return cal{}, addonshare.None, err
		}
		if taken {
			href = "orrby-" + strconv.FormatInt(e.id, 10) + ".ics"
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM a_calendar_removed WHERE calendar_id = ? AND href = ?`,
			to.id, href); err != nil {
			return cal{}, addonshare.None, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE a_calendar_events SET calendar_id = ?, href = nullif(?, '') WHERE id = ?`,
		to.id, href, e.id); err != nil {
		return cal{}, addonshare.None, err
	}
	e.calendar, e.href = to.id, href
	return to, l, nil
}

// levelsOf maps each calendar of list to the person's level.
func levelsOf(list []seen) map[int64]addonshare.Level {
	out := make(map[int64]addonshare.Level, len(list))
	for _, s := range list {
		out[s.c.id] = s.level
	}
	return out
}

// searchShown runs the text search in the calendars viewer shows (hidden
// ones left out), with viewer's level on each.
func (a *Addon) searchShown(ctx context.Context, h addon.Host, viewer addon.UserID, query string,
	limit int) ([]hit, map[int64]addonshare.Level, error) {
	list, err := a.visible(ctx, h, viewer)
	if err != nil {
		return nil, nil, err
	}
	list = shownIDs(list, nil)
	var owners []addon.UserID
	for _, s := range list {
		if !slices.Contains(owners, s.c.owner) {
			owners = append(owners, s.c.owner)
		}
	}
	hits, err := search(ctx, h.DB(), owners, calIDs(list), query, limit)
	return hits, levelsOf(list), err
}
