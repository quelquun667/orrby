package reminders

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
	"github.com/quelquun667/orrby/internal/addonshare"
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
	route("GET /lists", a.listsRoute)
	route("POST /lists", a.createListRoute)
	route("PATCH /lists/{lid}", a.updateListRoute)
	route("DELETE /lists/{lid}", a.deleteListRoute)
	route("PUT /lists/{lid}/view", a.viewRoute)
	route("GET /lists/{lid}/shares", a.sharesRoute)
	route("PUT /lists/{lid}/shares", a.setSharesRoute)
	route("GET /lists/{lid}/shares/preview", a.previewRoute)
	route("GET /lists/{lid}/export", a.exportListRoute)
	route("POST /lists/{lid}/import/merge", a.importListRoute(false))
	route("POST /lists/{lid}/import/replace", a.importListRoute(true))
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such route")
	})
	return mux
}

// The JSON of the API (types.ts).
type (
	dueJSON struct {
		Date string `json:"date"`
		// Time is null for a date without a time.
		Time *string `json:"time"`
		TZ   string  `json:"tz"`
	}
	reminderJSON struct {
		ID      string   `json:"id"`
		Title   string   `json:"title"`
		Note    *string  `json:"note,omitempty"`
		Excerpt *string  `json:"excerpt,omitempty"`
		Due     *dueJSON `json:"due"`
		DueAt   *string  `json:"dueAt"`
		Repeat  Repeat   `json:"repeat"`
		// What a device's text says (#68): the rule Orrby understands, the
		// one it does not (ruleForeign), and what the columns cannot show.
		Rule        *recur.Rule `json:"rule"`
		RuleForeign *string     `json:"ruleForeign"`
		Untitled    bool        `json:"untitled"`
		Truncated   []string    `json:"truncated"`
		Kept        []string    `json:"kept"`
		Zone        string      `json:"zone"`
		Floating    bool        `json:"floating"`
		Done        bool        `json:"done"`
		DoneAt      *string     `json:"doneAt"`
		Created     string      `json:"created"`
		Updated     string      `json:"updated"`
		// ListID is its list, Level what the caller may do with it (1.9.0).
		ListID string `json:"listId"`
		Level  string `json:"level"`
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

// keptJSON is shape.kept as the web names it: a priority and sub-tasks are
// "other" there.
func keptJSON(kept []string) []string {
	out := []string{}
	for _, k := range kept {
		if k == "priority" || k == "subtasks" {
			k = "other"
		}
		if !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

func toJSON(r reminder, full bool) reminderJSON {
	j := reminderJSON{ID: strconv.FormatInt(r.id, 10), Title: r.title, DueAt: optStamp(r.dueAt),
		Repeat: r.repeat, Done: r.doneAt.Valid, DoneAt: optStamp(r.doneAt),
		Created: stamp(r.created), Updated: stamp(r.updated),
		Rule: r.effectiveRule(), Untitled: r.shape.Untitled, Truncated: []string{}, Kept: keptJSON(r.shape.Kept),
		Zone: "known", Floating: r.shape.Floating}
	if r.shape.Untitled {
		j.Title = ""
	}
	if r.ruleForeign != "" {
		j.RuleForeign = &r.ruleForeign
	}
	if len(r.shape.Truncated) > 0 {
		j.Truncated = r.shape.Truncated
	}
	if r.shape.Zone != "" {
		j.Zone = r.shape.Zone
	}
	if r.due != nil {
		j.Due = &dueJSON{Date: r.due.Date(), TZ: r.tz}
		if !r.dateOnly {
			clock := r.due.Clock()
			j.Due.Time = &clock
		}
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
	Field   string            `json:"field,omitempty"`
	Fields  map[string]string `json:"fields,omitempty"`
	// Details names the owner of a list whose ceiling was reached by
	// someone else (S5).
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
// account's reminder included), 500 otherwise, logged.
func fail(w http.ResponseWriter, h addon.Host, err error) {
	var paid *ownerCeiling
	switch {
	case errors.As(err, &paid):
		msg := "the owner of the list has reached the limit of 10,000 reminders"
		code := "reminders_too_many"
		if errors.Is(err, errTooMuchText) {
			msg, code = "the reminders of the owner of the list have reached the limit of 32 MiB of text", "reminders_too_much_text"
		}
		writeJSON(w, http.StatusConflict, struct {
			Error errorDetail `json:"error"`
		}{errorDetail{Code: code, Message: msg, Details: map[string]string{"owner": paid.owner}}})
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
	case errors.Is(err, errReadOnly):
		writeError(w, http.StatusForbidden, "reminders_read_only", "this list is shared with you to read only")
	case errors.Is(err, errNotOwner):
		writeError(w, http.StatusForbidden, "reminders_not_owner", "only the owner of the list may do this")
	case errors.Is(err, errTooManyLists):
		writeError(w, http.StatusConflict, "reminders_too_many_lists", "you have reached the limit of 50 lists")
	case errors.Is(err, errListLast):
		writeError(w, http.StatusConflict, "reminders_list_last", "the last list of an account cannot be deleted")
	case errors.Is(err, errTooManyShown):
		writeError(w, http.StatusConflict, "reminders_too_many_shown", "at most 50 lists are shown at once")
	case errors.Is(err, errUIDConflict):
		writeError(w, http.StatusConflict, "reminders_uid_conflict", "the list already holds this reminder")
	case errors.Is(err, errOtherOwner):
		writeFields(w, map[string]string{"listId": "other_owner"})
	default:
		h.Logger().Error("reminders request failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

// ownerCeiling is a ceiling of the owner of a list, reached by someone
// else writing in it (S5: the owner pays): the answer names the owner.
type ownerCeiling struct {
	err   error
	owner string
}

func (e *ownerCeiling) Error() string { return e.err.Error() }
func (e *ownerCeiling) Unwrap() error { return e.err }

// paidBy is err, naming l's owner when it is a ceiling of theirs reached by
// caller, someone else.
func paidBy(ctx context.Context, h addon.Host, caller addon.UserID, l list, err error) error {
	if l.owner == caller || !errors.Is(err, errTooMany) && !errors.Is(err, errTooMuchText) {
		return err
	}
	name := ""
	if acct, e := h.Account(ctx, l.owner); e == nil {
		name = acct.Username
	}
	return &ownerCeiling{err: err, owner: name}
}

// withLevel is j with its list and the caller's level on it.
func withLevel(j reminderJSON, r reminder, lv addonshare.Level) reminderJSON {
	j.ListID, j.Level = strconv.FormatInt(r.list, 10), levelName(lv)
	return j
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

// optRule is the rule field: absent, null (no repeat) or a RepeatRule.
type optRule struct {
	set bool
	v   *recur.Rule
}

func (o *optRule) UnmarshalJSON(b []byte) error {
	o.set = true
	if string(b) == "null" {
		return nil
	}
	o.v = &recur.Rule{}
	return json.Unmarshal(b, o.v)
}

// input is the body of POST and PATCH /reminders: every field optional,
// except the title of a new reminder. repeat (an older page) and rule
// (1.6) say the same thing: not both. replaceRule replaces a device's rule.
type input struct {
	Title       *string `json:"title"`
	Note        *string `json:"note"`
	Due         optDue  `json:"due"`
	Repeat      *Repeat `json:"repeat"`
	Rule        optRule `json:"rule"`
	ReplaceRule bool    `json:"replaceRule"`
	Done        *bool   `json:"done"`
	// HomeTZ is the browser's zone, sent apart from the due date's: it
	// becomes the collection's zone (home_tz), that of the floating times
	// and dates a device writes next. Nothing else changes it.
	HomeTZ *string `json:"homeTz"`
	// ListID is the list of a new reminder (absent: the caller's default
	// list), or the list a reminder moves to (1.9.0).
	ListID *string `json:"listId"`
}

// isHiddenFormat reports an invisible format character (Unicode Cf) other
// than the two joiners, refused in titles as Notes refuses them.
func isHiddenFormat(r rune) bool {
	return r != '‌' && r != '‍' && unicode.Is(unicode.Cf, r)
}

// parsed is what check makes of the due field.
type parsed struct {
	due *Civil
	// dateOnly: the due date came without a time (time null).
	dateOnly bool
	loc      *time.Location
	// home is the browser's zone (input.HomeTZ), "" when not sent.
	home string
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
		// A line break is "\n" in the text of a device (iCalendar has no
		// other); any other control character would break the text.
		*in.Note = strings.ReplaceAll(strings.ReplaceAll(*in.Note, "\r\n", "\n"), "\r", "\n")
		switch {
		case len(*in.Note) > MaxNote:
			fields["note"] = "too_long"
		case !utf8.ValidString(*in.Note),
			strings.ContainsFunc(*in.Note, func(r rune) bool { return r != '\n' && r != '\t' && unicode.IsControl(r) }):
			fields["note"] = "invalid"
		}
	}
	if in.Due.set && in.Due.v != nil {
		clock, dateOnly := "00:00", in.Due.v.Time == nil
		if !dateOnly {
			clock = *in.Due.v.Time
		}
		c, err := ParseCivil(in.Due.v.Date, clock)
		p.dateOnly = dateOnly
		if err != nil {
			fields["due"] = "invalid"
		}
		loc, ok := loadZone(in.Due.v.TZ)
		if !ok {
			fields["tz"] = "invalid"
		}
		p.due, p.loc = &c, loc
	}
	if in.HomeTZ != nil {
		if loc, ok := loadZone(*in.HomeTZ); ok {
			p.home = loc.String()
		} else {
			fields["homeTz"] = "invalid"
		}
	}
	if in.Repeat != nil && !in.Repeat.Valid() {
		fields["repeat"] = "invalid"
	}
	if in.Repeat != nil && in.Rule.set {
		fields["rule"] = "conflict"
	}
	if len(fields) > 0 {
		writeFields(w, fields)
		return p, false
	}
	return p, true
}

// The refusals of a change (failWrite answers them).
var (
	// errNeedsDate: a repeat without a due date.
	errNeedsDate = errors.New("reminders: a repeat needs a date")
	// errForeignRule: a device's rule changed without replaceRule.
	errForeignRule = errors.New("reminders: the rule was set on a device")
	// errDiverged: the text merged does not read as the change asked.
	errDiverged = errors.New("reminders: the merged text does not hold the change")
)

// truncatedError: a field Orrby holds only a view of was changed.
type truncatedError struct{ field string }

func (e *truncatedError) Error() string { return "reminders: " + e.field + " is cut" }

// ruleFields: the fields of recur.CheckRule.
type ruleFields map[string]string

func (ruleFields) Error() string { return "reminders: invalid rule" }

// ruleUnchanged reports a rule field that says what r repeats by already:
// an older page sends it back as it got it.
func ruleUnchanged(v *recur.Rule, r reminder) bool {
	cur := r.effectiveRule()
	if v == nil || cur == nil {
		return v == nil && cur == nil
	}
	return sameRule(v, cur, *r.due)
}

// restart is rule for a series moved from old to start: a weekly day or a
// day of the month that was the old start's follows the new one, as the
// repeats always did.
func restart(rule recur.Rule, old, start Civil) *recur.Rule {
	weekday := func(c Civil) time.Weekday { return time.Date(c.Year, c.Month, c.Day, 0, 0, 0, 0, time.UTC).Weekday() }
	switch rule.Freq {
	case Weekly:
		if len(rule.Days) == 1 && rule.Days[0] == weekday(old) {
			rule.Days = nil
		}
	case Monthly:
		if rule.Nth == 0 && (rule.MonthDay == old.Day || rule.MonthDay == -1 && old.Day == recur.DaysIn(old.Year, old.Month)) {
			rule.MonthDay, rule.Clamp = 0, true
		}
	}
	c := recur.Series{Start: start, Rule: rule}.Canon()
	return &c
}

// columnsDerived is a row written in Orrby (ical NULL) as derived: its
// columns are the truth.
func columnsDerived(r reminder) derived {
	loc, ok := loadZone(r.tz)
	if !ok {
		loc = time.UTC
	}
	d := derived{reminder: r, loc: loc, dueProp: "DUE"}
	if r.due != nil {
		d.start = *r.due
	}
	return d
}

// checkOff is where a repeating reminder ticked in the web goes: the next
// open occurrence to come (nextOpen), its COUNT turned into the UNTIL of
// the same last day; a row written before 1.6 by its repeat and anchors.
// repeats false: it does not repeat; ok false: its series has ended.
func checkOff(d derived, now time.Time) (next Civil, rule *recur.Rule, ok, repeats bool) {
	r := d.reminder
	switch {
	case r.due == nil:
		return Civil{}, nil, false, false
	case r.rule != nil:
		s := recur.Series{Start: d.start, Rule: *r.rule}
		n, found := nextOpen(walkable(s), d.closed, *r.due, d.loc, now)
		if !found {
			return Civil{}, nil, false, true
		}
		nr := *r.rule
		if nr.Count > 0 {
			if last, ok := s.LastDay(); ok {
				nr.Until, nr.Count = last, 0
			}
		}
		c := recur.Series{Start: n, Rule: nr}.Canon()
		return n, &c, true, true
	case r.repeat != Once && r.ruleForeign == "":
		n, found := NextAfter(*r.due, r.repeat, r.aDay, time.Month(r.aMonth), d.loc, now)
		return n, nil, found, true
	}
	return Civil{}, nil, false, false
}

// apply puts the fields of in on d, at now. A field equal to what d holds
// changes nothing. A due date set by the person starts a new series: the
// anchors are its day and month. Marking a repeating reminder done brings
// it to its next time to come and leaves it to do (advanced); marking any
// other reminder done records when.
func (in *input) apply(d *derived, p parsed, now time.Time) (advanced bool, err error) {
	r := &d.reminder
	if in.Title != nil && (*in.Title != r.title || r.shape.Untitled) {
		if slices.Contains(r.shape.Truncated, "title") {
			return false, &truncatedError{"title"}
		}
		r.title, r.shape.Untitled = *in.Title, false
	}
	if in.Note != nil && *in.Note != r.note {
		if slices.Contains(r.shape.Truncated, "description") {
			return false, &truncatedError{"note"}
		}
		r.note = *in.Note
	}
	moved, oldStart := false, d.start
	if in.Due.set {
		switch {
		case p.due == nil && r.due != nil:
			r.due, r.dateOnly, r.tz, r.dueAt, r.aDay, r.aMonth = nil, false, "", sql.NullInt64{}, 0, 0
		case p.due != nil && (r.due == nil || *r.due != *p.due || r.dateOnly != p.dateOnly || r.tz != p.loc.String()):
			due := *p.due
			r.due, r.dateOnly, r.tz, d.loc, d.start = &due, p.dateOnly, p.loc.String(), p.loc, due
			r.dueAt = sql.NullInt64{Int64: msOf(Instant(due, p.loc)), Valid: true}
			r.aDay, r.aMonth = due.Day, int(due.Month)
			moved = true
		}
	}
	foreign := r.ruleForeign != ""
	switch {
	// A device's rule replaced by none: rule null with replaceRule, which
	// ruleUnchanged would take for what is there (effectiveRule is nil).
	case in.Rule.set && (!ruleUnchanged(in.Rule.v, *r) || foreign && in.ReplaceRule):
		if foreign && !in.ReplaceRule {
			return false, errForeignRule
		}
		r.ruleForeign = ""
		if in.Rule.v == nil {
			r.rule, r.repeat = nil, Once
			break
		}
		if r.due == nil {
			return false, errNeedsDate
		}
		rule := *in.Rule.v
		if r.rule != nil {
			rule.WeekStart = r.rule.WeekStart // not in the JSON: the rule in place keeps its own
		}
		if f := recur.CheckRule(rule, *r.due); len(f) > 0 {
			return false, ruleFields(f)
		}
		c := recur.Series{Start: *r.due, Rule: rule}.Canon()
		r.rule, r.repeat, d.start = &c, c.Freq, *r.due
	case in.Repeat != nil && *in.Repeat != r.repeat:
		if foreign && !in.ReplaceRule {
			return false, errForeignRule
		}
		r.ruleForeign = ""
		if *in.Repeat == Once {
			r.rule, r.repeat = nil, Once
			break
		}
		if r.due == nil {
			return false, errNeedsDate
		}
		rule := recur.LegacyRule(*in.Repeat, Civil{})
		if *in.Repeat == Monthly {
			rule.MonthDay = r.due.Day
		}
		c := recur.Series{Start: *r.due, Rule: rule}.Canon()
		r.rule, r.repeat, d.start = &c, c.Freq, *r.due
	case moved && r.rule != nil:
		r.rule = restart(*r.rule, oldStart, *r.due)
	}
	// A rule only a device understands needs its date as much as one of ours.
	if r.due == nil && (r.repeat != Once || r.rule != nil || r.ruleForeign != "") {
		return false, errNeedsDate
	}
	if in.Done != nil {
		switch {
		case !*in.Done:
			r.doneAt = sql.NullInt64{}
		case r.doneAt.Valid:
			// Already done: kept as it was.
		default:
			next, rule, ok, repeats := checkOff(*d, now)
			if repeats && ok {
				r.due, d.start = &next, next
				if rule != nil {
					r.rule = rule
				}
				r.dueAt = sql.NullInt64{Int64: msOf(Instant(next, d.loc)), Valid: true}
				advanced = true
				break
			}
			// Not repeating, or the series ends: this was the last time.
			r.doneAt = sql.NullInt64{Int64: msOf(now), Valid: true}
		}
	}
	return advanced, nil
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

// failWrite answers the error of a write: the repeat without a date and
// the rule as field errors, a device's rule or a field cut in 409, the
// rest as fail does.
func failWrite(w http.ResponseWriter, h addon.Host, err error) {
	var cut *truncatedError
	var rf ruleFields
	switch {
	case errors.Is(err, errNeedsDate):
		writeFields(w, map[string]string{"repeat": "needs_date"})
	case errors.Is(err, errForeignRule):
		writeError(w, http.StatusConflict, "reminders_foreign_rule", "the repeat was set on a device: send replaceRule to replace it")
	case errors.As(err, &cut):
		writeJSON(w, http.StatusConflict, struct {
			Error errorDetail `json:"error"`
		}{errorDetail{Code: "reminders_truncated", Message: "this field is longer on the device: change it there", Field: cut.field}})
	case errors.As(err, &rf):
		writeFields(w, rf)
	default:
		fail(w, h, err)
	}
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
	d := derived{reminder: reminder{owner: caller.ID, repeat: Once, created: msOf(now), updated: msOf(now)}, loc: time.UTC}
	if _, err := in.apply(&d, p, now); err != nil {
		failWrite(w, h, err)
		return
	}
	var rem reminder
	lv := addonshare.Owner
	err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		var l list
		var err error
		if in.ListID != nil {
			l, lv, err = listFor(r.Context(), tx, h, caller.ID, *in.ListID, addonshare.Write)
		} else {
			l, err = ensureDefault(r.Context(), tx, caller.ID)
		}
		if err != nil {
			return err
		}
		d.owner = l.owner
		if err := roomFor(r.Context(), tx, h, l.owner, nil, d.size()); err != nil {
			return paidBy(r.Context(), h, caller.ID, l, err)
		}
		if rem, err = writeItem(r.Context(), tx, h, l, nil, nil, d.reminder); err != nil {
			return err
		}
		if err := purgeGone(r.Context(), tx, l.id, h.Now()); err != nil {
			return err
		}
		if p.home != "" && l.owner == caller.ID {
			return setHome(r.Context(), tx, l.id, p.home)
		}
		return nil
	})
	if err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusCreated, withLevel(toJSON(rem, true), rem, lv))
}

func (a *Addon) getRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	rem, _, lv, err := reminderFor(r.Context(), h.DB(), h, caller.ID, r.PathValue("id"), addonshare.View)
	if err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, withLevel(toJSON(rem, true), rem, lv))
}

// change applies in to rem in tx: on the columns of a row written in Orrby,
// or merged into the kept text, whose columns are then read back
// (deriveTodo) and must hold the change.
func change(ctx context.Context, tx *sql.Tx, h addon.Host, l list, rem reminder, in *input, p parsed) (reminder, error) {
	now := h.Now()
	if !rem.hasText {
		d := columnsDerived(rem)
		if _, err := in.apply(&d, p, now); err != nil {
			return reminder{}, err
		}
		d.updated = msOf(now)
		if err := roomFor(ctx, tx, h, l.owner, &rem, d.size()); err != nil {
			return reminder{}, err
		}
		return writeItem(ctx, tx, h, l, &rem, nil, d.reminder)
	}
	text, err := loadText(ctx, tx, rem.id)
	if err != nil {
		return reminder{}, err
	}
	res, err := calobj.Parse(ctx, text, kind)
	if err != nil {
		return reminder{}, err
	}
	home := columnsDerived(rem).loc
	before, err := deriveTodo(res, home)
	if err != nil {
		return reminder{}, err
	}
	after := before
	advanced, err := in.apply(&after, p, now)
	if err != nil {
		return reminder{}, err
	}
	// A series written in UTC that stops repeating is a reminder due at an
	// instant, read on the clock of its list (as a device's PUT is): its
	// due date moves there, at the same instant; its text keeps its Z.
	unrepeated := after.rule == nil && after.ruleForeign == "" && after.due != nil && !after.dateOnly &&
		after.tz == "UTC" && dueUTC(res.Master) && repeatsText(res.Master)
	if unrepeated {
		at := Instant(*after.due, time.UTC)
		c := civilOf(at.In(l.home()))
		after.due, after.start, after.loc, after.tz = &c, c, l.home(), l.home().String()
		after.aDay, after.aMonth = c.Day, int(c.Month)
	}
	// A series written in UTC that leaves UTC's clock keeps the moment of
	// its UNTIL: the last day is the one that moment falls on in the new
	// zone, as the text will be read back.
	if day, _, ok := keptUntil(res.Master, before, after); ok {
		r := *after.rule
		r.Until = day
		after.rule = &r
	}
	merged := mergeTodo(res, before, after, now, advanced).Encode()
	if p.loc != nil {
		home = p.loc
	}
	if unrepeated {
		home = l.home()
	}
	res2, err := calobj.Parse(ctx, merged, kind)
	if err != nil {
		return reminder{}, err
	}
	cols, err := deriveTodo(res2, home)
	if err != nil {
		return reminder{}, err
	}
	if !sameRequested(after, cols) {
		h.Logger().Error("reminders: a change does not read back from the merged text", "id", rem.id)
		return reminder{}, errDiverged
	}
	if err := roomFor(ctx, tx, h, l.owner, &rem, int64(len(merged))); err != nil {
		return reminder{}, err
	}
	return writeItem(ctx, tx, h, l, &rem, merged, cols.reminder)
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
	var lv addonshare.Level
	err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		var l list
		var err error
		if rem, l, lv, err = reminderFor(r.Context(), tx, h, caller.ID, r.PathValue("id"), addonshare.Write); err != nil {
			return err
		}
		from := l
		if in.ListID != nil && *in.ListID != l.objectID() {
			// A move, between lists of the same owner where the caller writes.
			to, tlv, err := listFor(r.Context(), tx, h, caller.ID, *in.ListID, addonshare.Write)
			if errors.Is(err, errReadOnly) {
				// A list the caller sees but may not write answers as the
				// Calendar does (422 other_owner); one they do not see stays a
				// 404, as an unknown id (S2).
				return errOtherOwner
			}
			if err != nil {
				return err
			}
			if to.owner != l.owner {
				return errOtherOwner
			}
			if rem, err = moveItem(r.Context(), tx, h, l, to, rem); err != nil {
				return err
			}
			l, lv = to, tlv
		}
		if rem, err = change(r.Context(), tx, h, l, rem, &in, p); err != nil {
			return paidBy(r.Context(), h, caller.ID, l, err)
		}
		if err := purgeGone(r.Context(), tx, l.id, h.Now()); err != nil {
			return err
		}
		if from.id != l.id {
			if err := purgeGone(r.Context(), tx, from.id, h.Now()); err != nil {
				return err
			}
		}
		if p.home != "" && l.owner == caller.ID {
			return setHome(r.Context(), tx, l.id, p.home)
		}
		return nil
	})
	if err != nil {
		failWrite(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, withLevel(toJSON(rem, true), rem, lv))
}

func (a *Addon) deleteRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		rem, l, _, err := reminderFor(r.Context(), tx, h, caller.ID, r.PathValue("id"), addonshare.Write)
		if err != nil {
			return err
		}
		// The links go with the reminder, in the same transaction; a trace
		// of its name stays for the devices.
		if err := deleteItem(r.Context(), tx, h, l, rem); err != nil {
			return err
		}
		return purgeGone(r.Context(), tx, l.id, h.Now())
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

// listRoute serves GET /reminders?listId=&list=&until=&sort=&order=&node=&limit=:
// the reminders of one list the caller sees (listId), else of every list
// they see and do not hide (with node, hidden ones included).
func (a *Addon) listRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	qv := r.URL.Query()
	l := listQuery{list: qv.Get("list"), sort: qv.Get("sort"), limit: defaultLimit}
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
	var sc scope
	if raw := qv.Get("listId"); raw != "" {
		one, lv, err := listFor(r.Context(), h.DB(), h, caller.ID, raw, addonshare.View)
		if err != nil {
			fail(w, h, err)
			return
		}
		sc = scopeOf([]seen{{list: one, level: lv}})
	} else {
		vs, err := visibleLists(r.Context(), h, caller.ID)
		if err != nil {
			fail(w, h, err)
			return
		}
		if qv.Get("node") == "" {
			vs = shown(vs)
		}
		sc = scopeOf(vs)
	}
	l.lists = sc.ids
	if node := qv.Get("node"); node != "" {
		// The reminders linked to a node the caller may read (404
		// otherwise); the lists filter of the listing keeps those they see.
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
		out.Reminders[i] = withLevel(toJSON(rem, false), rem, sc.levels[rem.list])
	}
	writeJSON(w, http.StatusOK, out)
}

// summaryRoute serves GET /summary?until=&listId=: the counts of the lists
// and of the overdue reminders (the sidebar badge), over one list the caller
// sees (listId, as the listing), else over every list they see and do not
// hide.
func (a *Addon) summaryRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	now := h.Now()
	qv := r.URL.Query()
	until, ok := untilParam(qv.Get("until"), now)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid query")
		return
	}
	var sc scope
	if raw := qv.Get("listId"); raw != "" {
		one, lv, err := listFor(r.Context(), h.DB(), h, caller.ID, raw, addonshare.View)
		if err != nil {
			fail(w, h, err)
			return
		}
		sc = scopeOf([]seen{{list: one, level: lv}})
	} else {
		vs, err := visibleLists(r.Context(), h, caller.ID)
		if err != nil {
			fail(w, h, err)
			return
		}
		sc = scopeOf(shown(vs))
	}
	s, err := summarize(r.Context(), h.DB(), sc.ids, msOf(now), until)
	if err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, s)
}

func (a *Addon) linksRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	rem, _, _, err := reminderFor(r.Context(), h.DB(), h, caller.ID, r.PathValue("id"), addonshare.View)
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
	rem, _, _, err := reminderFor(r.Context(), h.DB(), h, caller.ID, r.PathValue("id"), addonshare.Link)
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
	rem, _, _, err := reminderFor(r.Context(), h.DB(), h, caller.ID, r.PathValue("id"), addonshare.Link)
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
	vs, err := visibleLists(r.Context(), h, caller.ID)
	if err != nil {
		fail(w, h, err)
		return
	}
	sc := scopeOf(shown(vs))
	hits, err := searchIn(r.Context(), h.DB(), sc, q, limit)
	if err != nil {
		fail(w, h, err)
		return
	}
	out := struct {
		Reminders []reminderJSON `json:"reminders"`
	}{Reminders: make([]reminderJSON, len(hits))}
	for i, x := range hits {
		j := withLevel(toJSON(x.r, false), x.r, sc.levels[x.r.list])
		if x.snippet != "" {
			j.Excerpt = &x.snippet
		}
		out.Reminders[i] = j
	}
	writeJSON(w, http.StatusOK, out)
}
