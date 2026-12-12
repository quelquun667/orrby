package reminders

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// The lists of reminders (1.9.0): each account has its own lists, shared
// with accounts and groups to read or to edit through the core
// (Host.Shares). A reminder belongs to one list, and its owner_id stays the
// list's owner (the owner pays, S5). The list of before 1.9.0, legacy, keeps
// the CalDAV address reminders/; the others are t-<id>.

// list is a row of a_reminders_lists: a list and its CalDAV collection.
type list struct {
	id     int64
	owner  addon.UserID
	legacy bool
	// name is "" for a legacy list never named: the web shows "Reminders".
	name string
	// colour is a name of Colours, set in the web.
	colour string
	// davColour is the colour a device set (#RRGGBBAA), "" for none.
	davColour  string
	ordering   int
	epoch      string
	seq, floor int64
	homeTZ     string
	created    int64
}

// listColumns are the columns scanList reads, in its order.
const listColumns = `id, owner_id, legacy, name, colour, dav_colour, ordering, epoch, seq, floor, home_tz, created_at`

func scanList(s scanner) (list, error) {
	var l list
	var owner int64
	err := s.Scan(&l.id, &owner, &l.legacy, &l.name, &l.colour, &l.davColour, &l.ordering, &l.epoch, &l.seq,
		&l.floor, &l.homeTZ, &l.created)
	l.owner = addon.UserID(owner)
	return l, err
}

// objectID is the list's id as the core's shares name it.
func (l list) objectID() string { return strconv.FormatInt(l.id, 10) }

// keyPrefix starts the CalDAV key of a list other than one's legacy list.
const keyPrefix = "t-"

// key is the list's CalDAV collection for its owner: "reminders" for the
// legacy list, t-<id> for any other.
func (l list) key() string {
	if l.legacy {
		return kind
	}
	return keyPrefix + l.objectID()
}

// home is the zone of the list's floating times and dates: the browser's,
// sent apart by the page (input.HomeTZ), else UTC. A text kept is read
// again in the zone of its columns (tz), never in this one.
func (l list) home() *time.Location {
	if loc, ok := loadZone(l.homeTZ); ok {
		return loc
	}
	return time.UTC
}

// The ceilings of the lists.
const (
	// MaxListsPerAccount bounds the lists one account owns.
	MaxListsPerAccount = 50
	// maxShown bounds the lists shown at once (not hidden): the listing,
	// the search and the badge read at most these.
	maxShown = 50
	// maxListName bounds a list's name, in characters.
	maxListName = 100
	// maxCollections bounds the CalDAV collections of one kind a person
	// sees: their own (50 at most), then the shared ones.
	maxCollections = 100
)

// The refusals of the lists (fail answers them).
var (
	errTooManyLists = errors.New("reminders: too many lists")
	errListLast     = errors.New("reminders: the last list of an account")
	errTooManyShown = errors.New("reminders: too many lists shown")
	errUIDConflict  = errors.New("reminders: the list already holds this UID")
	errOtherOwner   = errors.New("reminders: a reminder moves between lists of the same owner only")
)

// Colours are the colours of a list (ListColour in types.ts), in the order
// of the web app.
var Colours = []string{"teal", "blue", "green", "amber", "red", "violet", "grey"}

// paletteHex is each colour as a device reads it (#RRGGBBAA): the values
// of the web app's palette (web/src/lib/addons/calendar/view.ts), opaque.
var paletteHex = map[string]string{
	"teal": "#0E7490FF", "blue": "#2563EBFF", "green": "#15803DFF", "amber": "#B45309FF",
	"red": "#B91C1CFF", "violet": "#6D28D9FF", "grey": "#52525BFF",
}

// hexOf is the device colour of a palette name; teal's for an unknown one.
func hexOf(name string) string {
	if h, ok := paletteHex[name]; ok {
		return h
	}
	return paletteHex[Colours[0]]
}

// parseListID reads a list id of a path: decimal, no sign nor leading
// zero, from 1 to 2^53 - 1.
func parseListID(s string) (int64, bool) {
	if s == "" || len(s) > 16 || s[0] == '0' || strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' }) {
		return 0, false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	return id, err == nil && id >= 1 && id <= maxReminderID
}

// listByID reads a list; errNotFound when there is none.
func listByID(ctx context.Context, q querier, id int64) (list, error) {
	l, err := scanList(q.QueryRowContext(ctx, `SELECT `+listColumns+` FROM a_reminders_lists WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return list{}, errNotFound
	}
	return l, err
}

// listsOf reads owner's lists: the legacy one first, then by order and id.
func listsOf(ctx context.Context, q querier, owner addon.UserID) ([]list, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+listColumns+` FROM a_reminders_lists WHERE owner_id = ?
		ORDER BY legacy DESC, ordering, id`, int64(owner))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []list{}
	for rows.Next() {
		l, err := scanList(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// countLists counts owner's lists.
func countLists(ctx context.Context, q querier, owner addon.UserID) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM a_reminders_lists WHERE owner_id = ?`, int64(owner)).Scan(&n)
	return n, err
}

// ensureDefault returns owner's default list: the legacy one, else the
// first by order. An account without any list gets a legacy one, as the
// first use made its collection before 1.9.0; an account that deleted its
// legacy list and kept others does not get it back.
func ensureDefault(ctx context.Context, q querier, owner addon.UserID) (list, error) {
	if _, err := q.ExecContext(ctx, `INSERT INTO a_reminders_lists (id, owner_id, legacy, epoch, created_at)
		SELECT ?, ?, 1, ?, ? WHERE NOT EXISTS (SELECT 1 FROM a_reminders_lists WHERE owner_id = ?)
		ON CONFLICT DO NOTHING`, newReminderID(), int64(owner), newEpoch(), time.Now().UnixMilli(), int64(owner)); err != nil {
		return list{}, err
	}
	l, err := scanList(q.QueryRowContext(ctx, `SELECT `+listColumns+` FROM a_reminders_lists WHERE owner_id = ?
		ORDER BY legacy DESC, ordering, id LIMIT 1`, int64(owner)))
	if errors.Is(err, sql.ErrNoRows) {
		return list{}, errNotFound
	}
	return l, err
}

// levelOf is what person may do with l, read from the core at each request
// (S4): its owner, the entries of its share and the rule of the component.
func levelOf(ctx context.Context, h addon.Host, person addon.UserID, l list) (addonshare.Level, error) {
	sh, err := h.Shares()
	if err != nil {
		return addonshare.None, err
	}
	return sh.LevelOf(ctx, person, l.owner, l.objectID())
}

// listFor reads the list raw of a path and person's level on it, and
// refuses action as permit does: errNotFound for a list person does not
// see, exactly as for one that does not exist.
func listFor(ctx context.Context, q querier, h addon.Host, person addon.UserID, raw string, action addonshare.Action) (list, addonshare.Level, error) {
	id, ok := parseListID(raw)
	if !ok {
		return list{}, addonshare.None, errNotFound
	}
	l, err := listByID(ctx, q, id)
	if err != nil {
		return list{}, addonshare.None, err
	}
	lv, err := levelOf(ctx, h, person, l)
	if err != nil {
		return list{}, addonshare.None, err
	}
	if err := permit(lv, action); err != nil {
		return list{}, lv, err
	}
	return l, lv, nil
}

// seen is a list as one person sees it.
type seen struct {
	list
	level addonshare.Level
	view  view
	// ownerName is the owner's username for a list shared with the person,
	// "" for their own.
	ownerName string
}

// order is the person's order of the list: theirs, else the list's.
func (s seen) order() int {
	if s.view.ordering.Valid {
		return int(s.view.ordering.Int64)
	}
	return s.ordering
}

// visibleLists returns the lists person sees, hidden ones included: their
// own (by their order), then those shared with them (by their order, the
// owner's name, the name). A list shared under another owner than its own
// is left out (a stale row of the core).
func visibleLists(ctx context.Context, h addon.Host, person addon.UserID) ([]seen, error) {
	db := h.DB()
	vs, err := views(ctx, db, person)
	if err != nil {
		return nil, err
	}
	own, err := listsOf(ctx, db, person)
	if err != nil {
		return nil, err
	}
	sh, err := h.Shares()
	if err != nil {
		return nil, err
	}
	shared, err := sh.SharedWith(ctx, person)
	if err != nil {
		return nil, err
	}
	mine := make([]seen, 0, len(own))
	for _, l := range own {
		mine = append(mine, seen{list: l, level: addonshare.Owner, view: vs[l.id]})
	}
	sortSeen(mine)
	others, err := sharedLists(ctx, h, person, shared)
	if err != nil {
		return nil, err
	}
	for i := range others {
		others[i].view = vs[others[i].id]
	}
	sort.SliceStable(others, func(i, j int) bool {
		a, b := others[i], others[j]
		if a.order() != b.order() {
			return a.order() < b.order()
		}
		if a.ownerName != b.ownerName {
			return a.ownerName < b.ownerName
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.id < b.id
	})
	return append(mine, others...), nil
}

// sortSeen sorts one's own lists: by the person's order, then by id.
func sortSeen(list []seen) {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].order() != list[j].order() {
			return list[i].order() < list[j].order()
		}
		return list[i].id < list[j].id
	})
}

// sharedLists reads the lists of shared (Shares().SharedWith), with the
// name of their owners, in no order.
func sharedLists(ctx context.Context, h addon.Host, person addon.UserID, shared []addon.SharedObject) ([]seen, error) {
	if len(shared) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(shared))
	want := map[int64]addon.SharedObject{}
	for _, o := range shared {
		if id, ok := parseListID(o.ObjectID); ok {
			ids = append(ids, o.ObjectID)
			want[id] = o
		}
	}
	rows, err := h.DB().QueryContext(ctx, `SELECT `+listColumns+` FROM a_reminders_lists
		WHERE id IN (SELECT value FROM json_each(?))`, idsJSON(ids))
	if err != nil {
		return nil, err
	}
	var out []seen
	for rows.Next() {
		l, err := scanList(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		o := want[l.id]
		if o.Owner != l.owner || l.owner == person || (o.Level != addonshare.Read && o.Level != addonshare.Edit) {
			continue
		}
		out = append(out, seen{list: l, level: o.Level})
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	names := map[addon.UserID]string{}
	for i := range out {
		n, ok := names[out[i].owner]
		if !ok {
			if acct, err := h.Account(ctx, out[i].owner); err == nil {
				n = acct.Username
			} else if !errors.Is(err, addon.ErrNotFound) {
				return nil, err
			}
			names[out[i].owner] = n
		}
		out[i].ownerName = n
	}
	return out, nil
}

// shown are the lists of vs not hidden, maxShown at most, in their order.
func shown(vs []seen) []seen {
	out := make([]seen, 0, min(len(vs), maxShown))
	for _, s := range vs {
		if !s.view.hidden && len(out) < maxShown {
			out = append(out, s)
		}
	}
	return out
}

// scope is the lists a listing, a search or a count reads: their ids, as
// a JSON array for json_each, and the level of each.
type scope struct {
	ids    string
	owners []addon.UserID
	levels map[int64]addonshare.Level
}

func scopeOf(vs []seen) scope {
	s := scope{levels: map[int64]addonshare.Level{}}
	ids := make([]int64, 0, len(vs))
	for _, x := range vs {
		ids = append(ids, x.id)
		s.levels[x.id] = x.level
		if !slices.Contains(s.owners, x.owner) {
			s.owners = append(s.owners, x.owner)
		}
	}
	b, _ := json.Marshal(ids) // a slice of int64 always marshals
	s.ids = string(b)
	return s
}

// levelName is a level as the JSON writes it.
func levelName(l addonshare.Level) string {
	switch l {
	case addonshare.Read:
		return "read"
	case addonshare.Edit:
		return "edit"
	case addonshare.Owner:
		return "owner"
	}
	return ""
}

// The JSON of the lists (types.ts: ReminderListInfo, SharesResponse).
type (
	ownerJSON struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	listJSON struct {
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
	shareEntryJSON struct {
		Kind  string `json:"kind"`
		ID    int64  `json:"id"`
		Level string `json:"level"`
	}
	shareViewJSON struct {
		Kind             string `json:"kind"`
		ID               int64  `json:"id"`
		Level            string `json:"level"`
		Name             string `json:"name"`
		Disabled         bool   `json:"disabled"`
		DirectoryMissing bool   `json:"directoryMissing"`
	}
	sharesJSON struct {
		Entries []shareViewJSON `json:"entries"`
		// People is present for an administrator only (S9).
		People *int `json:"people,omitempty"`
	}
)

// infoOf is the JSON of a list seen; shared is the count of its entries
// (its owner only).
func infoOf(s seen, shared int) listJSON {
	j := listJSON{ID: s.objectID(), Name: s.name, Legacy: s.legacy, Colour: s.colour, Level: levelName(s.level),
		Hidden: s.view.hidden, Ordering: s.order(), Shared: shared}
	if !slices.Contains(Colours, j.Colour) {
		j.Colour = Colours[0]
	}
	if s.level != addonshare.Owner {
		j.Owner, j.Shared = &ownerJSON{ID: int64(s.owner), Name: s.ownerName}, 0
	}
	if s.view.colour != "" {
		c := s.view.colour
		j.MyColour = &c
	}
	return j
}

// seenOne is the list l as person sees it, at level lv.
func seenOne(ctx context.Context, h addon.Host, q querier, person addon.UserID, l list, lv addonshare.Level) (seen, error) {
	v, err := viewOf(ctx, q, person, l.id)
	if err != nil {
		return seen{}, err
	}
	s := seen{list: l, level: lv, view: v}
	if l.owner != person {
		if acct, err := h.Account(ctx, l.owner); err == nil {
			s.ownerName = acct.Username
		}
	}
	return s, nil
}

// entriesShared counts the entries of the share of l, for its owner.
func entriesShared(ctx context.Context, h addon.Host, s seen) (int, error) {
	if s.level != addonshare.Owner {
		return 0, nil
	}
	sh, err := h.Shares()
	if err != nil {
		return 0, err
	}
	es, err := sh.Of(ctx, s.objectID())
	return len(es), err
}

// writeList answers one list as person sees it.
func writeList(w http.ResponseWriter, r *http.Request, h addon.Host, person addon.UserID, l list, lv addonshare.Level, status int) {
	s, err := seenOne(r.Context(), h, h.DB(), person, l, lv)
	if err != nil {
		fail(w, h, err)
		return
	}
	n, err := entriesShared(r.Context(), h, s)
	if err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, status, infoOf(s, n))
}

// listsRoute serves GET /lists: the caller's lists (made at their first
// use), then those shared with them, hidden ones included.
func (a *Addon) listsRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	if err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		_, err := ensureDefault(r.Context(), tx, caller.ID)
		return err
	}); err != nil {
		fail(w, h, err)
		return
	}
	vs, err := visibleLists(r.Context(), h, caller.ID)
	if err != nil {
		fail(w, h, err)
		return
	}
	out := struct {
		Lists []listJSON `json:"lists"`
	}{Lists: make([]listJSON, 0, len(vs))}
	for _, s := range vs {
		n, err := entriesShared(r.Context(), h, s)
		if err != nil {
			fail(w, h, err)
			return
		}
		out.Lists = append(out.Lists, infoOf(s, n))
	}
	writeJSON(w, http.StatusOK, out)
}

// listInput is the body of POST and PATCH /lists.
type listInput struct {
	Name     *string `json:"name"`
	Colour   *string `json:"colour"`
	Ordering *int    `json:"ordering"`
}

// badName is the field error of a list's name, "" for a good one; empty
// is the error of "" (required, or "" for a legacy list: back to its
// default name).
func badName(name string) string {
	switch {
	case name == "":
		return "required"
	case utf8.RuneCountInString(name) > maxListName:
		return "too_long"
	case !utf8.ValidString(name) || strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || isHiddenFormat(r) }):
		return "invalid"
	}
	return ""
}

// check validates in; legacy lets a name be "" (the default name back).
func (in *listInput) check(w http.ResponseWriter, create, legacy bool) bool {
	fields := map[string]string{}
	if in.Name != nil {
		*in.Name = strings.TrimSpace(*in.Name)
		if bad := badName(*in.Name); bad != "" && !(bad == "required" && legacy) {
			fields["name"] = bad
		}
	} else if create {
		fields["name"] = "required"
	}
	if in.Colour != nil && !slices.Contains(Colours, *in.Colour) {
		fields["colour"] = "invalid"
	}
	if len(fields) > 0 {
		writeFields(w, fields)
		return false
	}
	return true
}

// createListRoute serves POST /lists.
func (a *Addon) createListRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var in listInput
	if !decode(w, r, &in) || !in.check(w, true, false) {
		return
	}
	l := list{owner: caller.ID, name: *in.Name, colour: Colours[0], epoch: newEpoch(), created: msOf(h.Now())}
	if in.Colour != nil {
		l.colour = *in.Colour
	}
	err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		// The legacy list first: an account's first list is the one of its
		// devices, at reminders/.
		if _, err := ensureDefault(r.Context(), tx, caller.ID); err != nil {
			return err
		}
		n, err := countLists(r.Context(), tx, caller.ID)
		if err != nil {
			return err
		}
		if n >= MaxListsPerAccount {
			return errTooManyLists
		}
		if in.Ordering != nil {
			l.ordering = *in.Ordering
		} else if err := tx.QueryRowContext(r.Context(), `SELECT coalesce(max(ordering) + 1, 0) FROM a_reminders_lists
			WHERE owner_id = ?`, int64(caller.ID)).Scan(&l.ordering); err != nil {
			return err
		}
		for range 8 {
			l.id = newReminderID()
			res, err := tx.ExecContext(r.Context(), `INSERT INTO a_reminders_lists (id, owner_id, name, colour, ordering, epoch,
				created_at) VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
				l.id, int64(l.owner), l.name, l.colour, l.ordering, l.epoch, l.created)
			if err != nil {
				return err
			}
			if k, err := res.RowsAffected(); err != nil || k == 1 {
				return err
			}
		}
		return errors.New("reminders: no free list id")
	})
	if err != nil {
		fail(w, h, err)
		return
	}
	writeList(w, r, h, caller.ID, l, addonshare.Owner, http.StatusCreated)
}

// updateListRoute serves PATCH /lists/{lid}: its owner renames it, sets
// its colour (a device's goes) or its order.
func (a *Addon) updateListRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var in listInput
	if !decode(w, r, &in) {
		return
	}
	var l list
	var checked bool
	err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		var err error
		if l, _, err = listFor(r.Context(), tx, h, caller.ID, r.PathValue("lid"), addonshare.Manage); err != nil {
			return err
		}
		if !in.check(w, false, l.legacy) {
			return nil
		}
		checked = true
		if in.Name != nil {
			l.name = *in.Name
		}
		if in.Colour != nil {
			l.colour, l.davColour = *in.Colour, ""
		}
		if in.Ordering != nil {
			l.ordering = *in.Ordering
		}
		_, err = tx.ExecContext(r.Context(), `UPDATE a_reminders_lists SET name = ?, colour = ?, dav_colour = ?, ordering = ?
			WHERE id = ?`, l.name, l.colour, l.davColour, l.ordering, l.id)
		return err
	})
	switch {
	case err != nil:
		fail(w, h, err)
	case checked:
		writeList(w, r, h, caller.ID, l, addonshare.Owner, http.StatusOK)
	}
}

// deleteListRoute serves DELETE /lists/{lid}: its reminders, their links,
// its shares and everyone's views go with it; never the last list of an
// account.
func (a *Addon) deleteListRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		l, _, err := listFor(r.Context(), tx, h, caller.ID, r.PathValue("lid"), addonshare.Manage)
		if err != nil {
			return err
		}
		n, err := countLists(r.Context(), tx, l.owner)
		if err != nil {
			return err
		}
		if n <= 1 {
			return errListLast
		}
		return deleteList(r.Context(), tx, h, caller.ID, l)
	})
	if err != nil {
		fail(w, h, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteList deletes l in tx: the links of its reminders, its shares (one
// share.forget line by the core), the views, its traces, then the list,
// whose trigger deletes its reminders.
func deleteList(ctx context.Context, tx *sql.Tx, h addon.Host, by addon.UserID, l list) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM a_reminders_reminders WHERE list_id = ?`, l.id)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, strconv.FormatInt(id, 10))
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := h.Links().UnlinkObjectIn(ctx, tx, id); err != nil {
			return err
		}
	}
	sh, err := h.Shares()
	if err != nil {
		return err
	}
	if err := sh.ForgetIn(ctx, tx, by, l.objectID()); err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM a_reminders_views WHERE list_id = ?`,
		`DELETE FROM a_reminders_removed WHERE list_id = ?`,
		`DELETE FROM a_reminders_lists WHERE id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, l.id); err != nil {
			return err
		}
	}
	return nil
}

// optColour is the colour of a view: absent, null (the list's) or a name.
type optColour struct {
	set bool
	v   *string
}

func (o *optColour) UnmarshalJSON(b []byte) error {
	o.set = true
	if string(b) == "null" {
		return nil
	}
	return json.Unmarshal(b, &o.v)
}

// viewInput is the body of PUT /lists/{lid}/view.
type viewInput struct {
	Hidden   *bool     `json:"hidden"`
	Colour   optColour `json:"colour"`
	Ordering *int      `json:"ordering"`
}

// viewRoute serves PUT /lists/{lid}/view: what the caller chose for a list
// they see (S7): hidden, their colour, their order.
func (a *Addon) viewRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var in viewInput
	if !decode(w, r, &in) {
		return
	}
	if in.Colour.v != nil && !slices.Contains(Colours, *in.Colour.v) {
		writeFields(w, map[string]string{"colour": "invalid"})
		return
	}
	l, lv, err := listFor(r.Context(), h.DB(), h, caller.ID, r.PathValue("lid"), addonshare.Arrange)
	if err != nil {
		fail(w, h, err)
		return
	}
	v, err := viewOf(r.Context(), h.DB(), caller.ID, l.id)
	if err != nil {
		fail(w, h, err)
		return
	}
	if in.Hidden != nil {
		if v.hidden && !*in.Hidden {
			vs, err := visibleLists(r.Context(), h, caller.ID)
			if err != nil {
				fail(w, h, err)
				return
			}
			if len(shown(vs)) >= maxShown {
				fail(w, h, errTooManyShown)
				return
			}
		}
		v.hidden = *in.Hidden
	}
	if in.Colour.set {
		v.colour, v.davColour = "", ""
		if in.Colour.v != nil {
			v.colour = *in.Colour.v
		}
	}
	if in.Ordering != nil {
		v.ordering = sql.NullInt64{Int64: int64(*in.Ordering), Valid: true}
	}
	if err := putView(r.Context(), h.DB(), caller.ID, l.id, v); err != nil {
		fail(w, h, err)
		return
	}
	writeList(w, r, h, caller.ID, l, lv, http.StatusOK)
}

// sharesOut is the answer of GET and PUT …/shares: the entries, and the
// count of the people they reach for an administrator only (S9; the core
// refuses it to anyone else too).
func sharesOut(ctx context.Context, sh addon.Shares, caller addon.Account, owner addon.UserID, es []addon.ShareView) (sharesJSON, error) {
	out := sharesJSON{Entries: make([]shareViewJSON, 0, len(es))}
	entries := make([]addonshare.Entry, 0, len(es))
	for _, e := range es {
		out.Entries = append(out.Entries, shareViewJSON{Kind: e.Kind, ID: e.ID, Level: levelName(e.Level), Name: e.Name,
			Disabled: e.Disabled, DirectoryMissing: e.DirectoryMissing})
		entries = append(entries, e.Entry)
	}
	if !caller.IsAdmin || caller.ByToken {
		return out, nil
	}
	n, err := sh.Reach(ctx, caller.ID, owner, entries)
	switch {
	case errors.Is(err, addon.ErrShareNotAdmin):
		return out, nil
	case err != nil:
		return out, err
	}
	out.People = &n
	return out, nil
}

// sharesRoute serves GET /lists/{lid}/shares (its owner).
func (a *Addon) sharesRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	l, _, err := listFor(r.Context(), h.DB(), h, caller.ID, r.PathValue("lid"), addonshare.Share)
	if err != nil {
		fail(w, h, err)
		return
	}
	sh, err := h.Shares()
	if err != nil {
		fail(w, h, err)
		return
	}
	es, err := sh.Of(r.Context(), l.objectID())
	if err != nil {
		fail(w, h, err)
		return
	}
	out, err := sharesOut(r.Context(), sh, caller, l.owner, es)
	if err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// levelOfName reads a level of the JSON of a share: read or edit; None for
// anything else, which addonshare.Check refuses.
func levelOfName(s string) addonshare.Level {
	switch s {
	case "read":
		return addonshare.Read
	case "edit":
		return addonshare.Edit
	}
	return addonshare.None
}

// setSharesRoute serves PUT /lists/{lid}/shares: its owner replaces the
// entries of its share.
func (a *Addon) setSharesRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var in struct {
		Entries []shareEntryJSON `json:"entries"`
	}
	if !decode(w, r, &in) {
		return
	}
	l, _, err := listFor(r.Context(), h.DB(), h, caller.ID, r.PathValue("lid"), addonshare.Share)
	if err != nil {
		fail(w, h, err)
		return
	}
	if in.Entries == nil {
		writeFields(w, map[string]string{"entries": "invalid"})
		return
	}
	entries := make([]addonshare.Entry, 0, len(in.Entries))
	for _, e := range in.Entries {
		entries = append(entries, addonshare.Entry{Kind: e.Kind, ID: e.ID, Level: levelOfName(e.Level)})
	}
	entries = addonshare.Normalize(entries)
	switch err := addonshare.Check(int64(l.owner), entries); {
	case errors.Is(err, addonshare.ErrSelf):
		writeFields(w, map[string]string{"entries": "self"})
		return
	case errors.Is(err, addonshare.ErrTooMany):
		writeFields(w, map[string]string{"entries": "too_many"})
		return
	case err != nil:
		writeFields(w, map[string]string{"entries": "invalid"})
		return
	}
	sh, err := h.Shares()
	if err != nil {
		fail(w, h, err)
		return
	}
	var stored []addon.ShareView
	err = inTx(r.Context(), h, func(tx *sql.Tx) error {
		// Read again in the transaction: a list deleted meanwhile leaves no rows.
		cur, err := listByID(r.Context(), tx, l.id)
		if err != nil {
			return err
		}
		if cur.owner != caller.ID {
			return errNotFound
		}
		stored, err = sh.Set(r.Context(), tx, caller.ID, cur.owner, cur.objectID(), entries)
		return err
	})
	var unknown *addon.ShareUnknown
	switch {
	case errors.As(err, &unknown):
		writeFields(w, map[string]string{unknown.Field: "unknown"})
		return
	case errors.Is(err, addon.ErrShareTooMany):
		writeFields(w, map[string]string{"entries": "too_many"})
		return
	case errors.Is(err, addon.ErrShareInvalid):
		writeFields(w, map[string]string{"entries": "invalid"})
		return
	case err != nil:
		fail(w, h, err)
		return
	}
	out, err := sharesOut(r.Context(), sh, caller, l.owner, stored)
	if err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// noRoute answers as the mux does for a route it does not know.
func noRoute(w http.ResponseWriter) { writeError(w, http.StatusNotFound, "not_found", "no such route") }

// previewRoute serves GET /lists/{lid}/shares/preview?user=&group=&level=:
// the count of the people a draft reaches, for an administrator only;
// anyone else gets the answer of a route that does not exist (S9).
func (a *Addon) previewRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	if !caller.IsAdmin || caller.ByToken {
		noRoute(w)
		return
	}
	l, _, err := listFor(r.Context(), h.DB(), h, caller.ID, r.PathValue("lid"), addonshare.Share)
	if err != nil {
		fail(w, h, err)
		return
	}
	qv := r.URL.Query()
	lv := addonshare.Read
	if s := qv.Get("level"); s != "" {
		if lv = levelOfName(s); lv == addonshare.None {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid query")
			return
		}
	}
	var entries []addonshare.Entry
	for k, kind := range map[string]string{"user": addonshare.KindUser, "group": addonshare.KindGroup} {
		for _, s := range qv[k] {
			id, err := strconv.ParseInt(s, 10, 64)
			if err != nil || id <= 0 || len(entries) >= addonshare.MaxEntries {
				writeError(w, http.StatusBadRequest, "bad_request", "invalid query")
				return
			}
			entries = append(entries, addonshare.Entry{Kind: kind, ID: id, Level: lv})
		}
	}
	sh, err := h.Shares()
	if err != nil {
		fail(w, h, err)
		return
	}
	n, err := sh.Reach(r.Context(), caller.ID, l.owner, addonshare.Normalize(entries))
	switch {
	case errors.Is(err, addon.ErrShareNotAdmin):
		noRoute(w)
		return
	case err != nil:
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		People int `json:"people"`
	}{n})
}
