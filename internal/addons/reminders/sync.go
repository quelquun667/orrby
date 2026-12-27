package reminders

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addon/ical"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// Each list of reminders is a collection of CalDAV (#68, 1.9.0): the
// caldav addon reaches them through Host.CalendarSync. Every write of a
// reminder (the web, a PUT, an import, a deletion, a move) goes through
// writeItem, deleteItem or moveItem, which take the next revision of the
// list (a_reminders_lists.seq) and keep the traces of deletions
// (a_reminders_removed).

// kind is the collection's name in the sync tokens.
const kind = string(addon.SyncReminders)

// withExtra scans the columns of scan, then extra.
type withExtra struct {
	s     scanner
	extra any
}

func (w withExtra) Scan(dest ...any) error { return w.s.Scan(append(dest, w.extra)...) }

func newEpoch() string {
	var b [4]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails (Go 1.24)
	return hex.EncodeToString(b[:])
}

// readSync reads the list id and the state of its collection.
func readSync(ctx context.Context, q querier, id int64) (list, error) { return listByID(ctx, q, id) }

// setHome keeps the browser's zone, sent by the page, as the list's.
func setHome(ctx context.Context, q querier, listID int64, tz string) error {
	_, err := q.ExecContext(ctx, `UPDATE a_reminders_lists SET home_tz = ? WHERE id = ?`, tz, listID)
	return err
}

// bump takes the next revision of the list's collection.
func bump(ctx context.Context, q querier, listID int64) (int64, error) {
	var seq int64
	err := q.QueryRowContext(ctx, `UPDATE a_reminders_lists SET seq = seq + 1 WHERE id = ? RETURNING seq`, listID).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errNotFound
	}
	return seq, err
}

// writeItem is the one write of a reminder's columns: it inserts (prev
// nil) or updates the row with cols, keeps text (nil: the columns are the
// truth, the text is generated), in the list l, whose owner owns the
// reminder (S5), and takes the next revision of l. A new row
// gets a random id, its uid ("<id>@orrby" when cols has none) and its name
// (cols.href, else calobj.DefaultHref), and clears a trace of that name.
// The stamps the text does not give are taken: created from prev or now,
// updated now, a done time now (or prev's). The caller checks the
// ceilings, and purges the traces once its writes are done (purgeGone).
func writeItem(ctx context.Context, tx *sql.Tx, h addon.Host, l list, prev *reminder, text []byte, cols reminder) (reminder, error) {
	owner := l.owner
	seq, err := bump(ctx, tx, l.id)
	if err != nil {
		return reminder{}, err
	}
	now := msOf(h.Now())
	r := cols
	r.owner, r.list, r.revision, r.hasText, r.textSize = owner, l.id, seq, text != nil, int64(len(text))
	if prev != nil {
		r.id, r.uid, r.href = prev.id, prev.uid, prev.href
		if r.created == 0 {
			r.created = prev.created
		}
	}
	if r.created == 0 {
		r.created = now
	}
	if r.updated == 0 {
		r.updated = now
	}
	if r.doneAt.Valid && r.doneAt.Int64 == 0 {
		r.doneAt.Int64 = now
		if prev != nil && prev.doneAt.Valid {
			r.doneAt.Int64 = prev.doneAt.Int64
		}
	}
	if r.due == nil {
		r.repeat, r.rule = Once, nil
	}
	var ical any
	if text != nil {
		ical = string(text) // TEXT, as the Calendar writes it: a []byte would be a BLOB
	}
	args := []any{r.title, sortKey(r.title), r.note, r.size(), r.dueLocal(), r.tz, r.dueAt, string(r.repeat),
		r.aDay, r.aMonth, r.doneAt, r.created, r.updated, ical, r.revision, encodeRule(r.rule), r.ruleForeign,
		encodeShape(r.shape)}
	const set = `title = ?, title_key = ?, note = ?, text_bytes = ?, due_local = ?, tz = ?, due_at = ?, repeat = ?,
		anchor_day = ?, anchor_month = ?, done_at = ?, created_at = ?, updated_at = ?, ical = ?, revision = ?,
		rule = ?, rule_foreign = ?, shape = ?`
	if prev != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE a_reminders_reminders SET `+set+` WHERE id = ? AND list_id = ?`,
			append(args, r.id, l.id)...); err != nil {
			return reminder{}, err
		}
		return r, nil
	}
	for range 8 {
		r.id = newReminderID()
		r.uid, r.href = cols.uid, cols.href
		if r.uid == "" {
			r.uid = strconv.FormatInt(r.id, 10) + "@orrby"
		}
		if r.href == "" {
			// Orrby's choice: its UID's name, unless a device took it for
			// another reminder; then a name of its id.
			r.href = calobj.DefaultHref(r.uid, r.id)
			var taken bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM a_reminders_reminders
				WHERE list_id = ? AND href = ?)`, l.id, r.href).Scan(&taken); err != nil {
				return reminder{}, err
			}
			if taken {
				r.href = "orrby-" + strconv.FormatInt(r.id, 10) + ".ics"
			}
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO a_reminders_reminders (title, title_key, note, text_bytes,
			due_local, tz, due_at, repeat, anchor_day, anchor_month, done_at, created_at, updated_at, ical, revision,
			rule, rule_foreign, shape, id, owner_id, uid, href, list_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
			append(args, r.id, int64(owner), r.uid, r.href, l.id)...)
		if err != nil {
			return reminder{}, uniqueRefusal(err)
		}
		if k, err := res.RowsAffected(); err != nil {
			return reminder{}, err
		} else if k == 0 {
			continue // an id drawn twice: draw again
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM a_reminders_gone WHERE owner_id = ? AND href = ?`,
			int64(owner), r.href); err != nil {
			return reminder{}, err
		}
		return r, nil
	}
	return reminder{}, errors.New("reminders: no free id")
}

// deleteItem deletes r of the list l and its links (as the web does), and
// leaves the trace of its name for the clients that synchronise. The
// caller purges the traces once its writes are done (purgeGone).
func deleteItem(ctx context.Context, tx *sql.Tx, h addon.Host, l list, r reminder) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM a_reminders_reminders WHERE id = ? AND list_id = ?`, r.id, l.id); err != nil {
		return err
	}
	if err := h.Links().UnlinkObjectIn(ctx, tx, strconv.FormatInt(r.id, 10)); err != nil {
		return err
	}
	return leaveTrace(ctx, tx, h, l.id, r.href)
}

// leaveTrace takes the next revision of the list listID and keeps there
// the trace of the name href, gone from it.
func leaveTrace(ctx context.Context, tx *sql.Tx, h addon.Host, listID int64, href string) error {
	seq, err := bump(ctx, tx, listID)
	if err != nil {
		return err
	}
	if href != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO a_reminders_removed (list_id, href, seq, gone_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (list_id, href) DO UPDATE SET seq = excluded.seq, gone_at = excluded.gone_at`,
			listID, href, seq, msOf(h.Now())); err != nil {
			return err
		}
	}
	return nil
}

// moveItem moves r from the list from to the list to, of the same owner:
// it keeps its id and its links, leaves a trace in from and enters to
// with a new revision. A UID to already holds is errUIDConflict, and
// nothing changes; a name to already holds gives it orrby-<id>.ics. The
// caller purges the traces of both lists.
func moveItem(ctx context.Context, tx *sql.Tx, h addon.Host, from, to list, r reminder) (reminder, error) {
	// The caller checks the owners (errOtherOwner); the base refuses a
	// reminder in a list of another owner anyway (a_reminders_list_bu).
	var taken bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM a_reminders_reminders
		WHERE list_id = ? AND uid = ? AND id <> ?)`, to.id, r.uid, r.id).Scan(&taken); err != nil {
		return reminder{}, err
	}
	if taken {
		return reminder{}, errUIDConflict
	}
	href := r.href
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM a_reminders_reminders
		WHERE list_id = ? AND href = ? AND id <> ?)`, to.id, href, r.id).Scan(&taken); err != nil {
		return reminder{}, err
	}
	if taken {
		href = "orrby-" + strconv.FormatInt(r.id, 10) + ".ics"
	}
	if err := leaveTrace(ctx, tx, h, from.id, r.href); err != nil {
		return reminder{}, err
	}
	seq, err := bump(ctx, tx, to.id)
	if err != nil {
		return reminder{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE a_reminders_reminders SET list_id = ?, href = ?, revision = ? WHERE id = ?`,
		to.id, href, seq, r.id); err != nil {
		return reminder{}, uniqueRefusal(err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM a_reminders_removed WHERE list_id = ? AND href = ?`, to.id, href); err != nil {
		return reminder{}, err
	}
	r.list, r.href, r.revision = to.id, href, seq
	return r, nil
}

// sqliteConstraintUnique is the extended code of SQLite for a unique index
// refused (SQLITE_CONSTRAINT_UNIQUE).
const sqliteConstraintUnique = 2067

// uniqueRefusal is the refusal of a unique index met by two writes at once
// (the second read before the first wrote), answered as the check before
// it would have: another reminder's UID, or a name just taken (412). It is
// known by its extended code, then by its column.
func uniqueRefusal(err error) error {
	var coded interface{ Code() int }
	if !errors.As(err, &coded) || coded.Code() != sqliteConstraintUnique {
		return err
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "a_reminders_reminders.uid"):
		return &calobj.Refusal{Status: 403, Code: "caldav_uid_conflict", Element: nsC + "no-uid-conflict"}
	case strings.Contains(msg, "a_reminders_reminders.href"):
		return preconditionFailed()
	}
	return err
}

// purgeGone keeps the traces of 90 days, 10 000 at most (calobj.GonePurge),
// in the list listID, and raises its floor past the highest one deleted: a
// token older than it is refused, and its client reloads everything.
func purgeGone(ctx context.Context, tx *sql.Tx, listID int64, now time.Time) error {
	var count int
	var oldest sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT count(*), min(gone_at) FROM a_reminders_removed WHERE list_id = ?`,
		listID).Scan(&count, &oldest); err != nil {
		return err
	}
	if count == 0 {
		return nil
	}
	before, keep := calobj.GonePurge(now, count, time.UnixMilli(oldest.Int64))
	if before.IsZero() && keep >= count {
		return nil
	}
	cut := int64(-1 << 62)
	if !before.IsZero() {
		cut = msOf(before)
	}
	const victims = `list_id = ? AND (gone_at < ? OR seq NOT IN
		(SELECT seq FROM a_reminders_removed WHERE list_id = ? ORDER BY seq DESC LIMIT ?))`
	args := []any{listID, cut, listID, keep}
	var top sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT max(seq) FROM a_reminders_removed WHERE `+victims, args...).Scan(&top); err != nil {
		return err
	}
	if !top.Valid {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM a_reminders_removed WHERE `+victims, args...); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE a_reminders_lists SET floor = max(floor, ?) WHERE id = ?`, top.Int64+1, listID)
	return err
}

// syncError is the refusal of a write as CalDAV answers it: a
// *calobj.Refusal as is, the ceilings and a full disk in 507.
func syncError(err error) error {
	var ref *calobj.Refusal
	switch {
	case errors.As(err, &ref):
		return &addon.SyncError{Status: ref.Status, Code: ref.Code, Element: ref.Element, Href: ref.Href}
	case errors.Is(err, errTooMany):
		return &addon.SyncError{Status: 507, Code: "reminders_too_many", Element: "{DAV:}quota-not-exceeded"}
	case errors.Is(err, errTooMuchText):
		return &addon.SyncError{Status: 507, Code: "reminders_too_much_text", Element: "{DAV:}quota-not-exceeded"}
	case errors.Is(err, addon.ErrDiskFull):
		return &addon.SyncError{Status: 507, Code: "reminders_disk_full", Element: "{DAV:}sufficient-disk-space"}
	}
	return err
}

func preconditionFailed() error {
	return &addon.SyncError{Status: 412, Code: "caldav_precondition_failed"}
}

// readOnly is the refusal of a write below Edit (need-privileges): bind
// for a new item, write-content for one that exists, unbind for a deletion.
func readOnly(privilege string) error {
	return &addon.SyncError{Status: 403, Code: "caldav_read_only", Element: "{DAV:}need-privileges", Privilege: privilege}
}

// SyncKind names the collections: lists of reminders (VTODO).
func (a *Addon) SyncKind() addon.SyncKind { return addon.SyncReminders }

// colourFor is the colour of l as person's devices show it: the one a
// device of theirs set, else theirs in the web, else the one a device of
// the owner set, else the list's.
func colourFor(l list, v view) string {
	switch {
	case v.davColour != "":
		return v.davColour
	case v.colour != "":
		return hexOf(v.colour)
	case l.davColour != "":
		return l.davColour
	}
	return hexOf(l.colour)
}

// resolve reads the collection key for person: its list and person's level
// on it. addon.ErrSyncNotFound for a key person may not see: None, a list
// shared with them and hidden, their own legacy list under t-<id> (it has
// one address, reminders/), another kind, an unknown list.
func (a *Addon) resolve(ctx context.Context, h addon.Host, person addon.UserID, key string) (list, addonshare.Level, error) {
	var l list
	switch {
	case key == kind:
		err := inTx(ctx, h, func(tx *sql.Tx) error {
			var err error
			l, err = scanList(tx.QueryRowContext(ctx, `SELECT `+listColumns+` FROM a_reminders_lists
				WHERE owner_id = ? AND legacy = 1`, int64(person)))
			if errors.Is(err, sql.ErrNoRows) {
				// An account without any list gets its legacy one, as its
				// first use made its collection before 1.9.0.
				if l, err = ensureDefault(ctx, tx, person); err == nil && !l.legacy {
					return addon.ErrSyncNotFound
				}
			}
			return err
		})
		if err != nil {
			return list{}, addonshare.None, err
		}
	case strings.HasPrefix(key, keyPrefix):
		id, ok := parseListID(strings.TrimPrefix(key, keyPrefix))
		if !ok {
			return list{}, addonshare.None, addon.ErrSyncNotFound
		}
		var err error
		if l, err = listByID(ctx, h.DB(), id); errors.Is(err, errNotFound) || err == nil && l.legacy && l.owner == person {
			return list{}, addonshare.None, addon.ErrSyncNotFound
		} else if err != nil {
			return list{}, addonshare.None, err
		}
	default:
		return list{}, addonshare.None, addon.ErrSyncNotFound
	}
	lv, err := levelOf(ctx, h, person, l)
	if err != nil {
		return list{}, addonshare.None, err
	}
	if lv == addonshare.None {
		return list{}, addonshare.None, addon.ErrSyncNotFound
	}
	if l.owner != person {
		v, err := viewOf(ctx, h.DB(), person, l.id)
		if err != nil {
			return list{}, addonshare.None, err
		}
		if v.hidden {
			return list{}, addonshare.None, addon.ErrSyncNotFound
		}
	}
	return l, lv, nil
}

// Collections lists the collections person sees: their own lists (the
// legacy one first, then by order and id; 50 at most, hidden ones
// included), then those shared with them and not hidden (by the owner's
// name, the name, the id), 100 in all.
func (a *Addon) Collections(ctx context.Context, person addon.UserID) ([]addon.SyncCollectionRef, error) {
	h, err := a.h()
	if err != nil {
		return nil, err
	}
	own, err := listsOf(ctx, h.DB(), person)
	if err != nil {
		return nil, err
	}
	out := make([]addon.SyncCollectionRef, 0, len(own)+1)
	if len(own) == 0 {
		// Made at its first use (Collection).
		out = append(out, addon.SyncCollectionRef{Key: kind, Level: addonshare.Owner, Owner: person})
	}
	for _, l := range own[:min(len(own), MaxListsPerAccount)] {
		out = append(out, addon.SyncCollectionRef{Key: l.key(), Level: addonshare.Owner, Owner: person})
	}
	sh, err := h.Shares()
	if err != nil {
		return nil, err
	}
	shared, err := sh.SharedWith(ctx, person)
	if err != nil {
		return nil, err
	}
	others, err := sharedLists(ctx, h, person, shared)
	if err != nil || len(others) == 0 {
		return out, err
	}
	vs, err := views(ctx, h.DB(), person)
	if err != nil {
		return nil, err
	}
	sort.Slice(others, func(i, j int) bool {
		a, b := others[i], others[j]
		if a.ownerName != b.ownerName {
			return a.ownerName < b.ownerName
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.id < b.id
	})
	for _, s := range others {
		if len(out) >= maxCollections {
			break
		}
		if vs[s.id].hidden {
			continue
		}
		out = append(out, addon.SyncCollectionRef{Key: s.key(), Level: s.level, Owner: s.owner, OwnerName: s.ownerName})
	}
	return out, nil
}

// Collection is the collection key as person sees it: its token, the name
// its owner or a device set, and person's colour and order.
func (a *Addon) Collection(ctx context.Context, person addon.UserID, key string) (addon.SyncCollection, error) {
	h, err := a.h()
	if err != nil {
		return addon.SyncCollection{}, err
	}
	l, lv, err := a.resolve(ctx, h, person, key)
	if err != nil {
		return addon.SyncCollection{}, err
	}
	gen, err := h.SyncGeneration(ctx)
	if err != nil {
		return addon.SyncCollection{}, err
	}
	v, err := viewOf(ctx, h.DB(), person, l.id)
	if err != nil {
		return addon.SyncCollection{}, err
	}
	c := addon.SyncCollection{Token: calobj.Token(key, gen, l.epoch, l.seq), Name: l.name, Colour: colourFor(l, v),
		Order: l.ordering, HomeZone: l.home().String(), Level: lv}
	if v.ordering.Valid {
		c.Order = int(v.ordering.Int64)
	}
	if l.owner != person {
		acct, err := h.Account(ctx, l.owner)
		if err != nil && !errors.Is(err, addon.ErrNotFound) {
			return addon.SyncCollection{}, err
		}
		c.OwnerName = acct.Username
	}
	return c, nil
}

// textBatch bounds the texts read in one short transaction.
const textBatch = 100

// beforeTexts, set by tests only, runs between the read of a list and the
// read of its texts (#76); nil in production, where it costs a comparison
// per batch.
var beforeTexts func()

// withText scans the columns of scan, then the kept text.
type withText struct {
	s    scanner
	text *[]byte
}

func (w withText) Scan(dest ...any) error { return w.s.Scan(append(dest, w.text)...) }

// emit hands the rows to fn as SyncItems, with their texts read by
// batches of textBatch when withData: a long answer does not hold the
// database. The row is read again with its text, and the item takes its
// ETag from that read (#76): a reminder written between the two reads goes
// with its new text and its new ETag (its revision, above the token, sends
// it again next time). One deleted or moved since the list was read is
// left out: the trace of its name says so next time.
func emit(ctx context.Context, h addon.Host, gen, epoch string, rows []reminder, withData bool, fn func(addon.SyncItem) error) error {
	type read struct {
		r    reminder
		text []byte
	}
	for start := 0; start < len(rows); start += textBatch {
		batch := rows[start:min(start+textBatch, len(rows))]
		if beforeTexts != nil {
			beforeTexts()
		}
		got := map[int64]read{}
		if withData {
			ids := make([]string, len(batch))
			for i, r := range batch {
				ids[i] = strconv.FormatInt(r.id, 10)
			}
			q, err := h.DB().QueryContext(ctx, `SELECT `+columns+`, ical FROM a_reminders_reminders
				WHERE id IN (SELECT value FROM json_each(?))`, idsJSON(ids))
			if err != nil {
				return err
			}
			for q.Next() {
				var text []byte
				r, err := scan(withText{s: q, text: &text})
				if err != nil {
					_ = q.Close()
					return err
				}
				got[r.id] = read{r: r, text: text}
			}
			_ = q.Close()
			if err := q.Err(); err != nil {
				return err
			}
		}
		for _, r := range batch {
			var data []byte
			if withData {
				g, ok := got[r.id]
				if !ok || g.r.list != r.list || g.r.href != r.href {
					continue // deleted or moved since the list was read
				}
				r, data = g.r, g.text
			}
			if !r.hasText {
				data = generate(r)
			}
			it := addon.SyncItem{Href: r.href, UID: r.uid, ETag: calobj.ETag(gen, epoch, r.revision),
				Modified: time.UnixMilli(r.updated).UTC(), Size: r.textSize}
			if data != nil {
				it.Size = int64(len(data))
			}
			if withData {
				it.Data = data
			}
			if err := fn(it); err != nil {
				return err
			}
		}
	}
	return nil
}

// rowsWhere reads the rows of the list listID matching where, with the
// list, in one read.
func rowsWhere(ctx context.Context, h addon.Host, listID int64, where string, args ...any) ([]reminder, list, error) {
	var out []reminder
	var l list
	err := inTx(ctx, h, func(tx *sql.Tx) error {
		var err error
		if l, err = readSync(ctx, tx, listID); err != nil {
			return err
		}
		// where is one of the constant conditions of this file; the values are arguments.
		rows, err := tx.QueryContext(ctx, `SELECT `+columns+` FROM a_reminders_reminders WHERE list_id = ? AND `+ //nolint:gosec // G202: see above
			where, append([]any{listID}, args...)...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			r, err := scan(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if errors.Is(err, errNotFound) {
		err = addon.ErrSyncNotFound // deleted since it was resolved
	}
	return out, l, err
}

// Items lists every reminder of the collection key.
func (a *Addon) Items(ctx context.Context, person addon.UserID, key string, withData bool, fn func(addon.SyncItem) error) error {
	h, l, _, gen, err := a.open(ctx, person, key)
	if err != nil {
		return err
	}
	rows, cur, err := rowsWhere(ctx, h, l.id, `1 ORDER BY id`)
	if err != nil {
		return err
	}
	return emit(ctx, h, gen, cur.epoch, rows, withData, fn)
}

// open resolves the collection key for person, with the generation of the
// tokens.
func (a *Addon) open(ctx context.Context, person addon.UserID, key string) (addon.Host, list, addonshare.Level, string, error) {
	h, err := a.h()
	if err != nil {
		return nil, list{}, addonshare.None, "", err
	}
	l, lv, err := a.resolve(ctx, h, person, key)
	if err != nil {
		return nil, list{}, addonshare.None, "", err
	}
	gen, err := h.SyncGeneration(ctx)
	return h, l, lv, gen, err
}

// Get gives the reminders of the collection key named in hrefs; a name
// that names none is left out.
func (a *Addon) Get(ctx context.Context, person addon.UserID, key string, hrefs []string, withData bool,
	fn func(addon.SyncItem) error) error {
	h, l, _, gen, err := a.open(ctx, person, key)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(hrefs))
	for _, n := range hrefs {
		if calobj.ValidHref(n) {
			names = append(names, n)
		}
	}
	rows, cur, err := rowsWhere(ctx, h, l.id, `href IN (SELECT value FROM json_each(?))`, jsonStrings(names))
	if err != nil {
		return err
	}
	byHref := map[string]reminder{}
	for _, r := range rows {
		byHref[r.href] = r
	}
	ordered := make([]reminder, 0, len(rows))
	for _, n := range names {
		if r, ok := byHref[n]; ok {
			ordered = append(ordered, r)
			delete(byHref, n)
		}
	}
	return emit(ctx, h, gen, cur.epoch, ordered, withData, fn)
}

// Query gives the reminders of the collection key a calendar-query may
// match: by UID through its index, and by a time-range (RFC 4791, 9.9) on
// the times of each to-do; a repeating one is given when its series starts
// before the range ends (an item too many costs the client nothing).
func (a *Addon) Query(ctx context.Context, person addon.UserID, key string, q addon.SyncQuery, withData bool,
	fn func(addon.SyncItem) error) error {
	h, l, _, gen, err := a.open(ctx, person, key)
	if err != nil {
		return err
	}
	where, args := `1`, []any{}
	if q.UID != "" {
		where, args = `uid = ?`, []any{q.UID}
	}
	rows, cur, err := rowsWhere(ctx, h, l.id, where+` ORDER BY id`, args...)
	if err != nil || q.Range == nil {
		if err != nil {
			return err
		}
		return emit(ctx, h, gen, cur.epoch, rows, withData, fn)
	}
	rng := calobj.SyncRange{Start: q.Range.Start, End: q.Range.End}
	var kept []reminder
	for i, r := range rows {
		if i%256 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		text, err := textOf(ctx, h.DB(), r)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if todoMeets(ctx, text, columnsDerived(r).loc, rng) { // read where its columns were
			kept = append(kept, r)
		}
	}
	return emit(ctx, h, gen, cur.epoch, kept, withData, fn)
}

// todoMeets reports whether the to-do of text meets rng; a text it cannot
// read is given (by excess).
func todoMeets(ctx context.Context, text []byte, home *time.Location, rng calobj.SyncRange) bool {
	res, err := calobj.Parse(ctx, text, kind)
	if err != nil {
		return true
	}
	m := res.Master
	at := func(name string) *time.Time {
		p, ok := m.Get(name)
		if !ok {
			return nil
		}
		c, loc, _, _, err := timeOf(p, res.Cal, zonesOf(res), home, false) // an instant: the clock does not change it
		if err != nil {
			return nil
		}
		t := Instant(c, loc)
		return &t
	}
	stamp := func(name string) *time.Time {
		if ms := stampOf(m, name); ms != 0 {
			t := time.UnixMilli(ms)
			return &t
		}
		return nil
	}
	t := calobj.TodoTimes{Start: at("DTSTART"), Due: at("DUE"), Completed: stamp("COMPLETED"), Created: stamp("CREATED")}
	if m.Has("RRULE") || m.Has("RDATE") || len(res.Overrides) > 0 {
		first := t.Start
		if first == nil {
			first = t.Due
		}
		return first == nil || rng.End.IsZero() || first.Before(rng.End)
	}
	return calobj.TodoMeets(t, rng)
}

// Changes gives what changed in the collection key since token ("" : the
// first time, everything): the reminders written since, and the names
// deleted since, then the new token. A token of another collection, epoch
// or generation, older than floor or from the future is
// addon.ErrSyncTokenInvalid.
func (a *Addon) Changes(ctx context.Context, person addon.UserID, key, token string, withData bool,
	fn func(addon.SyncChange) error) (string, error) {
	h, l, _, gen, err := a.open(ctx, person, key)
	if err != nil {
		return "", err
	}
	var rows []reminder
	var gone []string
	var cur list
	err = inTx(ctx, h, func(tx *sql.Tx) error {
		var err error
		if cur, err = readSync(ctx, tx, l.id); err != nil {
			return err
		}
		since := int64(-1)
		if token != "" {
			seq, ok := calobj.TokenValid(token, key, gen, cur.epoch, cur.floor, cur.seq)
			if !ok {
				return addon.ErrSyncTokenInvalid
			}
			since = seq
		}
		q, err := tx.QueryContext(ctx, `SELECT `+columns+` FROM a_reminders_reminders
			WHERE list_id = ? AND revision > ? ORDER BY revision`, cur.id, since)
		if err != nil {
			return err
		}
		for q.Next() {
			r, err := scan(q)
			if err != nil {
				_ = q.Close()
				return err
			}
			rows = append(rows, r)
		}
		_ = q.Close()
		if err := q.Err(); err != nil || token == "" {
			return err
		}
		g, err := tx.QueryContext(ctx, `SELECT href FROM a_reminders_removed WHERE list_id = ? AND seq > ? ORDER BY seq`,
			cur.id, since)
		if err != nil {
			return err
		}
		defer func() { _ = g.Close() }()
		for g.Next() {
			var href string
			if err := g.Scan(&href); err != nil {
				return err
			}
			gone = append(gone, href)
		}
		return g.Err()
	})
	if errors.Is(err, errNotFound) {
		err = addon.ErrSyncNotFound
	}
	if err != nil {
		return "", err
	}
	for _, href := range gone {
		if err := fn(addon.SyncChange{Href: href, Gone: true}); err != nil {
			return "", err
		}
	}
	err = emit(ctx, h, gen, cur.epoch, rows, withData, func(it addon.SyncItem) error {
		return fn(addon.SyncChange{Href: it.Href, Item: it})
	})
	if err != nil {
		return "", err
	}
	return calobj.Token(key, gen, cur.epoch, cur.seq), nil
}

// zonesOf are the VTIMEZONEs of a resource.
func zonesOf(res *calobj.Resource) *ical.Zones {
	zones := &ical.Zones{}
	for _, c := range res.Cal.Children {
		if c.Name == "VTIMEZONE" {
			zones.Add(c)
		}
	}
	return zones
}

// jsonStrings is a JSON array of strings, for json_each.
func jsonStrings(list []string) string {
	b, _ := json.Marshal(list) // strings always marshal
	return string(b)
}

// byHref reads the reminder of the list listID named href; nil when none.
func byHref(ctx context.Context, q querier, listID int64, href string) (*reminder, error) {
	r, err := scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM a_reminders_reminders WHERE list_id = ? AND href = ?`,
		listID, href))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// Put writes the text a device sent under p.Href in the collection key,
// kept byte for byte. Below Edit it is refused before the text is read
// (need-privileges). Then the checks of the contract in their order: the
// text (calobj.Parse), the conditions, the UID (another reminder's of the
// list, or a changed one), the dates, the ceilings of the list's owner. A
// text the same as the one kept writes nothing.
func (a *Addon) Put(ctx context.Context, person addon.UserID, key string, p addon.SyncPut) (addon.SyncPutResult, error) {
	h, l, lv, gen, err := a.open(ctx, person, key)
	if err != nil {
		return addon.SyncPutResult{}, err
	}
	if lv < addonshare.Edit {
		privilege := "bind"
		if calobj.ValidHref(p.Href) {
			prev, err := byHref(ctx, h.DB(), l.id, p.Href)
			if err != nil {
				return addon.SyncPutResult{}, err
			}
			if prev != nil {
				privilege = "write-content"
			}
		}
		return addon.SyncPutResult{}, readOnly(privilege)
	}
	if !calobj.ValidHref(p.Href) {
		// As the Calendar answers it.
		return addon.SyncPutResult{}, syncError(&calobj.Refusal{Status: 403, Code: "caldav_invalid_object",
			Element: nsC + "valid-calendar-object-resource"})
	}
	res, err := calobj.Parse(ctx, p.Body, kind)
	if err != nil {
		return addon.SyncPutResult{}, syncError(err)
	}
	var out addon.SyncPutResult
	err = inTx(ctx, h, func(tx *sql.Tx) error {
		cur, err := readSync(ctx, tx, l.id)
		if err != nil {
			return err
		}
		prev, err := byHref(ctx, tx, cur.id, p.Href)
		if err != nil {
			return err
		}
		current := ""
		if prev != nil {
			current = calobj.ETag(gen, cur.epoch, prev.revision)
		}
		if !calobj.Conditions(current, p.IfMatch, p.IfNoneMatch) {
			return preconditionFailed()
		}
		// Another reminder's UID first, then a UID changed: the order of
		// the Calendar, so that both answer a PUT alike.
		var other string
		err = tx.QueryRowContext(ctx, `SELECT href FROM a_reminders_reminders WHERE list_id = ? AND uid = ? AND href <> ?`,
			cur.id, res.UID, p.Href).Scan(&other)
		switch {
		case err == nil:
			return &calobj.Refusal{Status: 403, Code: "caldav_uid_conflict", Element: nsC + "no-uid-conflict", Href: other}
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if prev != nil && prev.uid != res.UID {
			return &calobj.Refusal{Status: 403, Code: "caldav_uid_changed", Element: nsC + "valid-calendar-object-resource"}
		}
		d, err := deriveTodo(res, cur.home())
		if err != nil {
			return err
		}
		if prev != nil && prev.hasText {
			kept, err := loadText(ctx, tx, prev.id)
			if err != nil {
				return err
			}
			if bytes.Equal(kept, p.Body) {
				out.ETag = current
				return nil
			}
		}
		if err := roomFor(ctx, tx, h, cur.owner, prev, int64(len(p.Body))); err != nil {
			return err
		}
		d.href = p.Href
		r, err := writeItem(ctx, tx, h, cur, prev, p.Body, d.reminder)
		if err != nil {
			return err
		}
		out = addon.SyncPutResult{ETag: calobj.ETag(gen, cur.epoch, r.revision), Created: prev == nil}
		return purgeGone(ctx, tx, cur.id, h.Now())
	})
	if errors.Is(err, errNotFound) {
		return addon.SyncPutResult{}, addon.ErrSyncNotFound
	}
	if err != nil {
		return addon.SyncPutResult{}, syncError(err)
	}
	return out, nil
}

// roomFor checks the ceilings and the disk for a write that takes prev
// (nil: a new reminder) to size bytes of text.
func roomFor(ctx context.Context, q querier, h addon.Host, owner addon.UserID, prev *reminder, size int64) error {
	add, grow := 1, size+rowOverhead
	if prev != nil {
		add, grow = 0, size-prev.size()
	}
	if err := checkCeilings(ctx, q, owner, add, min(grow, size)); err != nil {
		return err
	}
	if grow > 0 {
		return h.RequireRoom(ctx, grow)
	}
	return nil
}

// Delete deletes the reminder href of the collection key and its links,
// as the web does; need-privileges (unbind) below Edit,
// addon.ErrSyncNotFound when there is none.
func (a *Addon) Delete(ctx context.Context, person addon.UserID, key, href string, ifMatch []string) error {
	h, l, lv, gen, err := a.open(ctx, person, key)
	if err != nil {
		return err
	}
	if lv < addonshare.Edit {
		return readOnly("unbind")
	}
	err = inTx(ctx, h, func(tx *sql.Tx) error {
		cur, err := readSync(ctx, tx, l.id)
		if err != nil {
			return err
		}
		prev, err := byHref(ctx, tx, cur.id, href)
		if err != nil {
			return err
		}
		if prev == nil {
			return addon.ErrSyncNotFound
		}
		if !calobj.Conditions(calobj.ETag(gen, cur.epoch, prev.revision), ifMatch, false) {
			return preconditionFailed()
		}
		if err := deleteItem(ctx, tx, h, cur, *prev); err != nil {
			return err
		}
		return purgeGone(ctx, tx, cur.id, h.Now())
	})
	if errors.Is(err, errNotFound) {
		return addon.ErrSyncNotFound
	}
	return err
}

// SetProps keeps what a device set on the collection key; it does not move
// the sync token. The owner's name, colour and order go on the list; anyone
// else's colour and order go in their views, and a name is refused
// (addon.ErrSyncNameRefused), nothing kept.
func (a *Addon) SetProps(ctx context.Context, person addon.UserID, key string, p addon.SyncProps) error {
	h, l, lv, _, err := a.open(ctx, person, key)
	if err != nil {
		return err
	}
	if lv != addonshare.Owner {
		if p.Name != nil {
			return addon.ErrSyncNameRefused
		}
		return inTx(ctx, h, func(tx *sql.Tx) error {
			v, err := viewOf(ctx, tx, person, l.id)
			if err != nil {
				return err
			}
			if p.Colour != nil {
				v.davColour = *p.Colour
			}
			if p.Order != nil {
				v.ordering = sql.NullInt64{Int64: int64(*p.Order), Valid: true}
			}
			return putView(ctx, tx, person, l.id, v)
		})
	}
	if p.Name != nil && *p.Name == "" && !l.legacy {
		// "" puts back the default name, which only the legacy list has:
		// another list keeps its name.
		p.Name = nil
	}
	return inTx(ctx, h, func(tx *sql.Tx) error {
		for _, set := range []struct {
			col string
			v   any
			ok  bool
		}{{"name", p.Name, p.Name != nil}, {"dav_colour", p.Colour, p.Colour != nil}, {"ordering", p.Order, p.Order != nil}} {
			if !set.ok {
				continue
			}
			// col is one of the three constant names above.
			if _, err := tx.ExecContext(ctx, `UPDATE a_reminders_lists SET `+set.col+` = ? WHERE id = ?`, //nolint:gosec // G202: see above
				deref(set.v), l.id); err != nil {
				return err
			}
		}
		return nil
	})
}

// deref is the value of a *string or a *int.
func deref(v any) any {
	switch x := v.(type) {
	case *string:
		return *x
	case *int:
		return *x
	}
	return v
}
