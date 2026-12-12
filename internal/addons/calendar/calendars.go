package calendar

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/recur"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// Several calendars per account (1.9.0), each shared through the core
// (Host.Shares) with accounts and groups, to read or to change. The level
// of a person on a calendar (addonshare.Level) decides every route: None
// answers as for a calendar that does not exist (S2), Read may look,
// Edit may change the events, and only the owner renames, deletes, shares,
// links, exports and imports (S3, S6). An event's owner_id is always its
// calendar's owner, whoever wrote it: the ceilings are the owner's (S5).

// cal is a row of a_calendar_calendars.
type cal struct {
	id         int64
	owner      addon.UserID
	legacy     bool
	name       string
	colour     string // the web palette's name
	davColour  string // "#RRGGBBAA" set by a device, "" for none
	ordering   int
	epoch      string
	seq, floor int64
	homeTZ     string
	created    int64
}

// calColumns are the columns scanCal reads, in its order.
const calColumns = `id, owner_id, legacy, name, colour, dav_colour, ordering, epoch, seq, floor, home_tz, created_at`

func scanCal(s scanner) (cal, error) {
	var c cal
	var owner int64
	err := s.Scan(&c.id, &owner, &c.legacy, &c.name, &c.colour, &c.davColour, &c.ordering, &c.epoch, &c.seq, &c.floor,
		&c.homeTZ, &c.created)
	c.owner = addon.UserID(owner)
	return c, err
}

// home is the zone of the floating times and whole days of c: that of the
// last change made in the web, UTC before any.
func (c cal) home() *time.Location {
	if loc, ok := recur.LoadZone(c.homeTZ); ok {
		return loc
	}
	return time.UTC
}

// objectID is c's id in the core's tables (addon_shares).
func (c cal) objectID() string { return strconv.FormatInt(c.id, 10) }

// The ceilings of the calendars.
const (
	// MaxCalendarsPerAccount is how many calendars an account owns.
	MaxCalendarsPerAccount = 50
	// maxShown is how many calendars a person shows at once.
	maxShown = 50
	// maxCalendarName is the longest name, in characters.
	maxCalendarName = 100
	// maxCollections is how many collections the CalDAV home lists.
	maxCollections = 100
)

var (
	// errReadOnly: the person may see the calendar, not change it (403).
	errReadOnly = errors.New("calendar: read only")
	// errNotOwner: the action is its owner's (403).
	errNotOwner = errors.New("calendar: not the owner")
	// errLast: the last calendar of an account stays (409).
	errLast = errors.New("calendar: the last calendar")
	// errTooManyCalendars: the account owns MaxCalendarsPerAccount.
	errTooManyCalendars = errors.New("calendar: too many calendars")
	// errTooManyShown: the person shows maxShown calendars.
	errTooManyShown = errors.New("calendar: too many calendars shown")
	// errUIDConflict: the calendar a move goes to has the UID already.
	errUIDConflict = errors.New("calendar: the UID is in the calendar already")
	// errTokenRefused: an API token never sees nor changes who has access,
	// nor takes data out (the core refuses it first).
	errTokenRefused = errors.New("calendar: not with a token")
)

// ownerLimit is a ceiling of an owner met by another person: the answer
// names the owner (details.owner).
type ownerLimit struct {
	err   error
	owner string
}

func (o ownerLimit) Error() string { return o.err.Error() }
func (o ownerLimit) Unwrap() error { return o.err }

// withOwner names c's owner in a ceiling met by caller on c, when the
// owner is someone else.
func withOwner(ctx context.Context, h addon.Host, caller addon.Account, c cal, err error) error {
	if err == nil || c.owner == caller.ID || (!errors.Is(err, errTooMany) && !errors.Is(err, errTooMuchText)) {
		return err
	}
	return ownerLimit{err: err, owner: ownerName(ctx, h, c.owner)}
}

// ownerName is the username of id, "" when it is gone.
func ownerName(ctx context.Context, h addon.Host, id addon.UserID) string {
	acct, err := h.Account(ctx, id)
	if err != nil {
		return ""
	}
	return acct.Username
}

// calendarByID reads a calendar; errNotFound when there is none.
func calendarByID(ctx context.Context, q querier, id int64) (cal, error) {
	c, err := scanCal(q.QueryRowContext(ctx, `SELECT `+calColumns+` FROM a_calendar_calendars WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return cal{}, errNotFound
	}
	return c, err
}

// calendarsOf reads owner's calendars, by ordering then id.
func calendarsOf(ctx context.Context, q querier, owner addon.UserID) ([]cal, error) {
	return readCals(ctx, q, `owner_id = ? ORDER BY ordering, id`, int64(owner))
}

// readCals reads the calendars of a condition.
func readCals(ctx context.Context, q querier, where string, args ...any) ([]cal, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+calColumns+` FROM a_calendar_calendars WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []cal
	for rows.Next() {
		c, err := scanCal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// countCalendars counts owner's calendars.
func countCalendars(ctx context.Context, q querier, owner addon.UserID) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM a_calendar_calendars WHERE owner_id = ?`, int64(owner)).Scan(&n)
	return n, err
}

// legacyOf reads owner's calendar of before 1.9.0; errNotFound when none.
func legacyOf(ctx context.Context, q querier, owner addon.UserID) (cal, error) {
	c, err := scanCal(q.QueryRowContext(ctx, `SELECT `+calColumns+` FROM a_calendar_calendars
		WHERE owner_id = ? AND legacy = 1`, int64(owner)))
	if errors.Is(err, sql.ErrNoRows) {
		return cal{}, errNotFound
	}
	return c, err
}

// ensureDefault is owner's default calendar: the legacy one when it is
// there, else the first by ordering. An account without any calendar gets
// a legacy one, with an epoch of its own: the Calendar erased then added
// back starts a new epoch, and the tokens of before are refused.
func ensureDefault(ctx context.Context, q querier, owner addon.UserID) (cal, error) {
	for range 8 {
		list, err := calendarsOf(ctx, q, owner)
		if err != nil {
			return cal{}, err
		}
		for _, c := range list {
			if c.legacy {
				return c, nil
			}
		}
		if len(list) > 0 {
			return list[0], nil
		}
		// Two requests at once: the unique index on the legacy calendar
		// keeps one, the other reads it next turn.
		if _, err := q.ExecContext(ctx, `INSERT INTO a_calendar_calendars (id, owner_id, legacy, epoch, created_at)
			VALUES (?, ?, 1, ?, ?) ON CONFLICT DO NOTHING`, newEventID(), int64(owner), newEpoch(),
			time.Now().UnixMilli()); err != nil {
			return cal{}, err
		}
	}
	return cal{}, errors.New("calendar: no default calendar")
}

// insertCalendar adds a calendar of c.owner named c.name, with a random id
// and an epoch of its own.
func insertCalendar(ctx context.Context, q querier, c *cal) error {
	for range 8 {
		c.id, c.epoch = newEventID(), newEpoch()
		res, err := q.ExecContext(ctx, `INSERT INTO a_calendar_calendars (id, owner_id, legacy, name, colour, ordering,
			epoch, created_at) VALUES (?, ?, 0, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
			c.id, int64(c.owner), c.name, c.colour, c.ordering, c.epoch, c.created)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 1 {
			return err
		}
	}
	return errors.New("calendar: no free id")
}

// levelOf is person's level on c (S1): Owner for its owner, else what the
// core's shares say, the groups and the rule of the component read at
// each call (S4).
func levelOf(ctx context.Context, h addon.Host, person addon.UserID, c cal) (addonshare.Level, error) {
	if person > 0 && person == c.owner {
		return addonshare.Owner, nil
	}
	sh, err := h.Shares()
	if err != nil {
		return addonshare.None, err
	}
	return sh.LevelOf(ctx, person, c.owner, c.objectID())
}

// need answers what a level refuses of an action: errNotFound for None
// (S2), errReadOnly for a write by Read, errNotOwner for an action of the
// owner (S3).
func need(l addonshare.Level, a addonshare.Action) error {
	switch {
	case addonshare.Allows(l, a):
		return nil
	case l == addonshare.None:
		return errNotFound
	case a == addonshare.Write:
		return errReadOnly
	}
	return errNotOwner
}

// levelName is a level as the JSON says it.
func levelName(l addonshare.Level) string {
	switch l {
	case addonshare.Owner:
		return "owner"
	case addonshare.Edit:
		return "edit"
	case addonshare.Read:
		return "read"
	}
	return ""
}

// parseCalendarID reads the id of a calendar in a path or a body.
func parseCalendarID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || id > maxEventID || strconv.FormatInt(id, 10) != raw {
		return 0, false
	}
	return id, true
}

// calendarFor reads the calendar raw names and caller's level on it, and
// refuses what the level does not allow of act (need).
func calendarFor(ctx context.Context, h addon.Host, q querier, caller addon.UserID, raw string,
	act addonshare.Action) (cal, addonshare.Level, error) {
	id, ok := parseCalendarID(raw)
	if !ok {
		return cal{}, addonshare.None, errNotFound
	}
	c, err := calendarByID(ctx, q, id)
	if err != nil {
		return cal{}, addonshare.None, err
	}
	l, err := levelOf(ctx, h, caller, c)
	if err != nil {
		return cal{}, addonshare.None, err
	}
	return c, l, need(l, act)
}

// view is what a person chose for a calendar they see (a_calendar_views).
type view struct {
	hidden            bool
	colour, davColour string
	ordering          sql.NullInt64
}

// viewsOf reads person's choices, by calendar.
func viewsOf(ctx context.Context, q querier, person addon.UserID) (map[int64]view, error) {
	rows, err := q.QueryContext(ctx, `SELECT calendar_id, hidden, colour, dav_colour, ordering FROM a_calendar_views
		WHERE user_id = ?`, int64(person))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]view{}
	for rows.Next() {
		var id int64
		var v view
		if err := rows.Scan(&id, &v.hidden, &v.colour, &v.davColour, &v.ordering); err != nil {
			return nil, err
		}
		out[id] = v
	}
	return out, rows.Err()
}

// viewOf reads person's choices for one calendar (the zero view for none).
func viewOf(ctx context.Context, q querier, person addon.UserID, calID int64) (view, error) {
	var v view
	err := q.QueryRowContext(ctx, `SELECT hidden, colour, dav_colour, ordering FROM a_calendar_views
		WHERE user_id = ? AND calendar_id = ?`, int64(person), calID).Scan(&v.hidden, &v.colour, &v.davColour, &v.ordering)
	if errors.Is(err, sql.ErrNoRows) {
		return view{}, nil
	}
	return v, err
}

// putView keeps person's choices for a calendar.
func putView(ctx context.Context, q querier, person addon.UserID, calID int64, v view) error {
	_, err := q.ExecContext(ctx, `INSERT INTO a_calendar_views (user_id, calendar_id, hidden, colour, dav_colour, ordering)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (user_id, calendar_id) DO UPDATE SET hidden = excluded.hidden,
		colour = excluded.colour, dav_colour = excluded.dav_colour, ordering = excluded.ordering`,
		int64(person), calID, v.hidden, v.colour, v.davColour, v.ordering)
	return err
}

// seen is a calendar a person sees, with their level and their choices.
type seen struct {
	c         cal
	level     addonshare.Level
	v         view
	ownerName string // "" for one's own
}

// mine reports one of the person's own calendars.
func (s seen) mine() bool { return s.level == addonshare.Owner }

// visible lists the calendars person sees: their own (the default one
// made first, by ordering then id), then those shared with them, hidden
// ones included (by owner's name, then name, then id).
func (a *Addon) visible(ctx context.Context, h addon.Host, person addon.UserID) ([]seen, error) {
	var own []cal
	var views map[int64]view
	err := inTx(ctx, h, func(tx *sql.Tx) error {
		if _, err := ensureDefault(ctx, tx, person); err != nil {
			return err
		}
		var err error
		if own, err = calendarsOf(ctx, tx, person); err != nil {
			return err
		}
		views, err = viewsOf(ctx, tx, person)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make([]seen, 0, len(own))
	for _, c := range own {
		out = append(out, seen{c: c, level: addonshare.Owner, v: views[c.id]})
	}
	sh, err := h.Shares()
	if err != nil {
		return nil, err
	}
	objs, err := sh.SharedWith(ctx, person)
	if err != nil || len(objs) == 0 {
		return out, err
	}
	want := map[int64]addon.SharedObject{}
	ids := make([]int64, 0, len(objs))
	for _, o := range objs {
		if id, ok := parseCalendarID(o.ObjectID); ok && o.Owner != person {
			want[id] = o
			ids = append(ids, id)
		}
	}
	shared, err := readCals(ctx, h.DB(), `id IN (SELECT value FROM json_each(?))`, idsJSON(ids))
	if err != nil {
		return nil, err
	}
	names := map[addon.UserID]string{}
	var more []seen
	for _, c := range shared {
		o := want[c.id]
		if o.Owner != c.owner || o.Level < addonshare.Read {
			continue // a row of before the calendar's owner (never: the owner does not change)
		}
		if _, ok := names[c.owner]; !ok {
			names[c.owner] = ownerName(ctx, h, c.owner)
		}
		more = append(more, seen{c: c, level: min(o.Level, addonshare.Edit), v: views[c.id], ownerName: names[c.owner]})
	}
	slices.SortFunc(more, func(x, y seen) int {
		return cmp.Or(strings.Compare(x.ownerName, y.ownerName), strings.Compare(x.c.name, y.c.name), cmp.Compare(x.c.id, y.c.id))
	})
	return append(out, more...), nil
}

// shownIDs are the calendars of list a window shows: those not hidden, or
// with only those of ids when asked (a filter: an id not seen is left out,
// a hidden one asked for is shown), maxShown at most.
func shownIDs(list []seen, ids []int64) []seen {
	var out []seen
	for _, s := range list {
		if (ids == nil && !s.v.hidden) || (ids != nil && slices.Contains(ids, s.c.id)) {
			out = append(out, s)
		}
	}
	if len(out) > maxShown {
		out = out[:maxShown]
	}
	return out
}

// calIDs are the ids of list.
func calIDs(list []seen) []int64 {
	out := make([]int64, len(list))
	for i, s := range list {
		out[i] = s.c.id
	}
	return out
}

// calendarJSON is a CalendarInfo (types.ts).
type calendarJSON struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Legacy   bool       `json:"legacy"`
	Colour   string     `json:"colour"`
	Level    string     `json:"level"`
	Owner    *ownerJSON `json:"owner"`
	Hidden   bool       `json:"hidden"`
	MyColour *string    `json:"myColour"`
	Ordering int        `json:"ordering"`
	Shared   int        `json:"shared"`
}

type ownerJSON struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// infoOf is s as JSON; shared is the count of its share's entries (the
// owner's only).
func infoOf(s seen, shared int) calendarJSON {
	j := calendarJSON{ID: s.c.objectID(), Name: s.c.name, Legacy: s.c.legacy, Colour: s.c.colour,
		Level: levelName(s.level), Hidden: s.v.hidden, Ordering: s.c.ordering}
	if !s.mine() {
		j.Owner = &ownerJSON{ID: int64(s.c.owner), Name: s.ownerName}
		j.Ordering = 0
	}
	if s.v.ordering.Valid {
		j.Ordering = int(s.v.ordering.Int64)
	}
	if s.v.colour != "" {
		c := s.v.colour
		j.MyColour = &c
	}
	if s.mine() {
		j.Shared = shared
	}
	return j
}

// info is s as JSON, the count of its entries read for the owner.
func info(ctx context.Context, h addon.Host, s seen) (calendarJSON, error) {
	if !s.mine() {
		return infoOf(s, 0), nil
	}
	sh, err := h.Shares()
	if err != nil {
		return calendarJSON{}, err
	}
	entries, err := sh.Of(ctx, s.c.objectID())
	return infoOf(s, len(entries)), err
}

// The routes of the calendars (/calendars).

func (a *Addon) calendarsRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	list, err := a.visible(r.Context(), h, caller.ID)
	if err != nil {
		fail(w, h, err)
		return
	}
	out := struct {
		Calendars []calendarJSON `json:"calendars"`
	}{Calendars: make([]calendarJSON, len(list))}
	for i, s := range list {
		if out.Calendars[i], err = info(r.Context(), h, s); err != nil {
			fail(w, h, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// calendarInput is a CalendarInput (types.ts).
type calendarInput struct {
	Name     *string `json:"name"`
	Colour   *string `json:"colour"`
	Ordering *int    `json:"ordering"`
}

// apply puts in on c, and returns the problems by field. An empty name
// gives the legacy calendar its default name back.
func (in calendarInput) apply(c *cal, create bool) map[string]string {
	bad := map[string]string{}
	switch {
	case in.Name != nil:
		name := *in.Name
		if code := line(&name, maxCalendarName, !c.legacy); code != "" {
			bad["name"] = code
		}
		c.name = name
	case create:
		bad["name"] = "required"
	}
	if in.Colour != nil {
		if !validColour(*in.Colour) {
			bad["colour"] = "invalid"
		}
		// A colour chosen in the web takes the place of a device's.
		c.colour, c.davColour = *in.Colour, ""
	}
	if in.Ordering != nil {
		c.ordering = *in.Ordering
	}
	return bad
}

func (a *Addon) createCalendarRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var in calendarInput
	if !decode(w, r, &in) {
		return
	}
	c := cal{owner: caller.ID, colour: Colours[0], created: msOf(h.Now())}
	if bad := in.apply(&c, true); len(bad) > 0 {
		writeFields(w, bad)
		return
	}
	ctx := r.Context()
	err := inTx(ctx, h, func(tx *sql.Tx) error {
		if _, err := ensureDefault(ctx, tx, caller.ID); err != nil {
			return err
		}
		n, err := countCalendars(ctx, tx, caller.ID)
		if err != nil {
			return err
		}
		if n >= MaxCalendarsPerAccount {
			return errTooManyCalendars
		}
		if in.Ordering == nil {
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(ordering), 0) + 1 FROM a_calendar_calendars
				WHERE owner_id = ?`, int64(caller.ID)).Scan(&c.ordering); err != nil {
				return err
			}
		}
		if err := h.RequireRoom(ctx, rowOverhead); err != nil {
			return err
		}
		return insertCalendar(ctx, tx, &c)
	})
	if err != nil {
		failWrite(w, h, err)
		return
	}
	writeJSON(w, http.StatusCreated, infoOf(seen{c: c, level: addonshare.Owner}, 0))
}

func (a *Addon) updateCalendarRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var in calendarInput
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	var out seen
	err := inTx(ctx, h, func(tx *sql.Tx) error {
		c, _, err := calendarFor(ctx, h, tx, caller.ID, r.PathValue("cid"), addonshare.Manage)
		if err != nil {
			return err
		}
		if bad := in.apply(&c, false); len(bad) > 0 {
			return fieldErrors(bad)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE a_calendar_calendars SET name = ?, colour = ?, dav_colour = ?,
			ordering = ? WHERE id = ?`, c.name, c.colour, c.davColour, c.ordering, c.id); err != nil {
			return err
		}
		v, err := viewOf(ctx, tx, caller.ID, c.id)
		out = seen{c: c, level: addonshare.Owner, v: v}
		return err
	})
	if err != nil {
		failWrite(w, h, err)
		return
	}
	j, err := info(ctx, h, out)
	if err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

// deleteCalendar deletes c in tx: the links of its events, its share
// (one share.forget line when it had entries, written as by), then the
// row, whose triggers take its events, their exceptions and the choices of
// each person.
func deleteCalendar(ctx context.Context, tx *sql.Tx, h addon.Host, by addon.UserID, c cal) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM a_calendar_events WHERE calendar_id = ?`, c.id)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := h.Links().UnlinkObjectIn(ctx, tx, strconv.FormatInt(id, 10)); err != nil {
			return err
		}
	}
	sh, err := h.Shares()
	if err != nil {
		return err
	}
	if err := sh.ForgetIn(ctx, tx, by, c.objectID()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM a_calendar_exceptions WHERE calendar_id = ?`, c.id); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM a_calendar_calendars WHERE id = ?`, c.id)
	return err
}

func (a *Addon) deleteCalendarRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	ctx := r.Context()
	err := inTx(ctx, h, func(tx *sql.Tx) error {
		c, _, err := calendarFor(ctx, h, tx, caller.ID, r.PathValue("cid"), addonshare.Manage)
		if err != nil {
			return err
		}
		n, err := countCalendars(ctx, tx, c.owner)
		if err != nil {
			return err
		}
		if n <= 1 {
			return errLast
		}
		return deleteCalendar(ctx, tx, h, caller.ID, c)
	})
	if err != nil {
		failWrite(w, h, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// viewInput is a CalendarViewInput (types.ts): colour null takes the
// calendar's back.
type viewInput struct {
	Hidden   *bool           `json:"hidden"`
	Colour   json.RawMessage `json:"colour"`
	Ordering *int            `json:"ordering"`
}

func (a *Addon) viewRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var in viewInput
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	c, l, err := calendarFor(ctx, h, h.DB(), caller.ID, r.PathValue("cid"), addonshare.Arrange)
	if err != nil {
		fail(w, h, err)
		return
	}
	var colour *string
	if len(in.Colour) > 0 {
		if json.Unmarshal(in.Colour, &colour) != nil || (colour != nil && !validColour(*colour)) {
			writeFields(w, map[string]string{"colour": "invalid"})
			return
		}
	}
	var shownNow int
	if in.Hidden != nil && !*in.Hidden {
		list, err := a.visible(ctx, h, caller.ID)
		if err != nil {
			fail(w, h, err)
			return
		}
		for _, s := range list {
			if !s.v.hidden && s.c.id != c.id {
				shownNow++
			}
		}
	}
	var out seen
	err = inTx(ctx, h, func(tx *sql.Tx) error {
		v, err := viewOf(ctx, tx, caller.ID, c.id)
		if err != nil {
			return err
		}
		if in.Hidden != nil {
			if !*in.Hidden && v.hidden && shownNow >= maxShown {
				return errTooManyShown
			}
			v.hidden = *in.Hidden
		}
		if len(in.Colour) > 0 {
			v.colour, v.davColour = "", ""
			if colour != nil {
				v.colour = *colour
			}
		}
		if in.Ordering != nil {
			v.ordering = sql.NullInt64{Int64: int64(*in.Ordering), Valid: true}
		}
		out = seen{c: c, level: l, v: v}
		if c.owner != caller.ID {
			out.ownerName = ownerName(ctx, h, c.owner)
		}
		return putView(ctx, tx, caller.ID, c.id, v)
	})
	if err != nil {
		failWrite(w, h, err)
		return
	}
	j, err := info(ctx, h, out)
	if err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

// The share of a calendar (S6: its owner's; S9: the count of the people
// for administrators only).

type shareEntryJSON struct {
	Kind  string `json:"kind"`
	ID    int64  `json:"id"`
	Level string `json:"level"`
}

type shareViewJSON struct {
	shareEntryJSON
	Name             string `json:"name"`
	Disabled         bool   `json:"disabled"`
	DirectoryMissing bool   `json:"directoryMissing"`
}

type sharesJSON struct {
	Entries []shareViewJSON `json:"entries"`
	People  *int            `json:"people,omitempty"`
}

// peopleOf is how many people entries let in, nil unless the core counts
// it for by: an administrator (S9). For anyone else the field is absent.
func peopleOf(ctx context.Context, sh addon.Shares, by, owner addon.UserID, entries []addonshare.Entry) (*int, error) {
	n, err := sh.Reach(ctx, by, owner, entries)
	if errors.Is(err, addon.ErrShareNotAdmin) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &n, nil
}

// sharesOut is the answer of GET and PUT .../shares.
func sharesOut(ctx context.Context, sh addon.Shares, by addon.UserID, c cal, list []addon.ShareView) (sharesJSON, error) {
	out := sharesJSON{Entries: make([]shareViewJSON, len(list))}
	entries := make([]addonshare.Entry, len(list))
	for i, v := range list {
		entries[i] = v.Entry
		out.Entries[i] = shareViewJSON{shareEntryJSON: shareEntryJSON{Kind: v.Kind, ID: v.ID, Level: levelName(v.Level)},
			Name: v.Name, Disabled: v.Disabled, DirectoryMissing: v.DirectoryMissing}
	}
	var err error
	out.People, err = peopleOf(ctx, sh, by, c.owner, entries)
	return out, err
}

func (a *Addon) sharesRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	if caller.ByToken {
		fail(w, h, errTokenRefused)
		return
	}
	ctx := r.Context()
	c, _, err := calendarFor(ctx, h, h.DB(), caller.ID, r.PathValue("cid"), addonshare.Share)
	if err != nil {
		fail(w, h, err)
		return
	}
	sh, err := h.Shares()
	if err != nil {
		fail(w, h, err)
		return
	}
	list, err := sh.Of(ctx, c.objectID())
	if err != nil {
		fail(w, h, err)
		return
	}
	out, err := sharesOut(ctx, sh, caller.ID, c, list)
	if err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// shareLevel reads the level of an entry: read or edit.
func shareLevel(s string) addonshare.Level {
	switch s {
	case "read":
		return addonshare.Read
	case "edit":
		return addonshare.Edit
	}
	return addonshare.None
}

func (a *Addon) putSharesRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	if caller.ByToken {
		fail(w, h, errTokenRefused)
		return
	}
	var in struct {
		Entries []shareEntryJSON `json:"entries"`
	}
	if !decode(w, r, &in) {
		return
	}
	entries := make([]addonshare.Entry, len(in.Entries))
	for i, e := range in.Entries {
		entries[i] = addonshare.Entry{Kind: e.Kind, ID: e.ID, Level: shareLevel(e.Level)}
	}
	ctx := r.Context()
	sh, err := h.Shares()
	if err != nil {
		fail(w, h, err)
		return
	}
	var out sharesJSON
	err = inTx(ctx, h, func(tx *sql.Tx) error {
		c, _, err := calendarFor(ctx, h, tx, caller.ID, r.PathValue("cid"), addonshare.Share)
		if err != nil {
			return err
		}
		list, err := sh.Set(ctx, tx, caller.ID, c.owner, c.objectID(), entries)
		if err != nil {
			return shareFields(err)
		}
		out, err = sharesOut(ctx, sh, caller.ID, c, list)
		return err
	})
	if err != nil {
		failWrite(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// shareFields is a refusal of Shares.Set as the fields of a 422.
func shareFields(err error) error {
	var unknown *addon.ShareUnknown
	switch {
	case errors.As(err, &unknown):
		return fieldErrors{unknown.Field: "unknown"}
	case errors.Is(err, addon.ErrShareTooMany):
		return fieldErrors{"entries": "too_many"}
	case errors.Is(err, addonshare.ErrSelf):
		return fieldErrors{"entries": "self"}
	case errors.Is(err, addon.ErrShareInvalid):
		return fieldErrors{"entries": "invalid"}
	}
	return err
}

// noRoute is the answer of a route that does not exist.
func noRoute(w http.ResponseWriter) { writeError(w, http.StatusNotFound, "not_found", "no such route") }

// previewRoute serves GET .../shares/preview?user=&group=&level=: the
// count of the people of a draft (user and group repeated, level read or
// edit, read when absent; the same form as the Reminders'), for an
// administrator only; anyone else meets a route that does not exist (S9).
func (a *Addon) previewRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	if caller.ByToken {
		fail(w, h, errTokenRefused)
		return
	}
	if !caller.IsAdmin {
		noRoute(w)
		return
	}
	ctx := r.Context()
	c, _, err := calendarFor(ctx, h, h.DB(), caller.ID, r.PathValue("cid"), addonshare.Share)
	if err != nil {
		fail(w, h, err)
		return
	}
	qv := r.URL.Query()
	level := addonshare.Read
	if s := qv.Get("level"); s != "" {
		if level = shareLevel(s); level == addonshare.None {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid query")
			return
		}
	}
	var entries []addonshare.Entry
	for kind, key := range map[string]string{addonshare.KindUser: "user", addonshare.KindGroup: "group"} {
		for _, raw := range qv[key] {
			id, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || id <= 0 {
				writeError(w, http.StatusBadRequest, "bad_request", "invalid query")
				return
			}
			entries = append(entries, addonshare.Entry{Kind: kind, ID: id, Level: level})
		}
	}
	if len(entries) > addonshare.MaxEntries {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid query")
		return
	}
	sh, err := h.Shares()
	if err != nil {
		fail(w, h, err)
		return
	}
	people, err := peopleOf(ctx, sh, caller.ID, c.owner, entries)
	switch {
	case err != nil:
		fail(w, h, err)
	case people == nil:
		noRoute(w)
	default:
		writeJSON(w, http.StatusOK, struct {
			People int `json:"people"`
		}{*people})
	}
}

// paletteHex is the web palette (web/src/lib/addons/calendar/view.ts,
// COLOURS) as a device's "#RRGGBBAA": the colour CalDAV shows of a
// calendar no device coloured.
var paletteHex = map[string]string{
	"teal": "#0E7490FF", "blue": "#2563EBFF", "green": "#15803DFF", "amber": "#B45309FF",
	"red": "#B91C1CFF", "violet": "#6D28D9FF", "grey": "#52525BFF",
}
