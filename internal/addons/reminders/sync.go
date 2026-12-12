package reminders

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addon/ical"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// The Reminders addon is the collection "reminders" of CalDAV (#68): the
// caldav addon reaches it through Host.CalendarSync. Every write of a
// reminder (the web, a PUT, an import, a deletion) goes through writeItem
// or deleteItem, which take the next revision of the account's collection
// (a_reminders_sync) and keep the traces of deletions (a_reminders_gone).

// kind is the collection's name in the sync tokens.
const kind = string(addon.SyncReminders)

// withExtra scans the columns of scan, then extra.
type withExtra struct {
	s     scanner
	extra any
}

func (w withExtra) Scan(dest ...any) error { return w.s.Scan(append(dest, w.extra)...) }

// syncRow is an account's line of a_reminders_sync.
type syncRow struct {
	epoch, homeTZ, name, colour string
	seq, floor                  int64
	order                       int
}

func newEpoch() string {
	var b [4]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails (Go 1.24)
	return hex.EncodeToString(b[:])
}

// readSync reads owner's collection, created at its first use.
func readSync(ctx context.Context, q querier, owner addon.UserID) (syncRow, error) {
	if _, err := q.ExecContext(ctx, `INSERT INTO a_reminders_sync (owner_id, epoch) VALUES (?, ?)
		ON CONFLICT (owner_id) DO NOTHING`, int64(owner), newEpoch()); err != nil {
		return syncRow{}, err
	}
	var s syncRow
	err := q.QueryRowContext(ctx, `SELECT epoch, seq, floor, home_tz, name, colour, ordering FROM a_reminders_sync
		WHERE owner_id = ?`, int64(owner)).Scan(&s.epoch, &s.seq, &s.floor, &s.homeTZ, &s.name, &s.colour, &s.order)
	return s, err
}

// home is the zone of the collection's floating times and dates: the
// browser's, sent apart by the page (input.HomeTZ), else UTC. A text kept
// is read again in the zone of its columns (tz), never in this one.
func (s syncRow) home() *time.Location {
	if loc, ok := loadZone(s.homeTZ); ok {
		return loc
	}
	return time.UTC
}

// setHome keeps the browser's zone, sent by the page, as the collection's.
func setHome(ctx context.Context, q querier, owner addon.UserID, tz string) error {
	if _, err := readSync(ctx, q, owner); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `UPDATE a_reminders_sync SET home_tz = ? WHERE owner_id = ?`, tz, int64(owner))
	return err
}

// bump takes the next revision of owner's collection.
func bump(ctx context.Context, q querier, owner addon.UserID) (int64, error) {
	if _, err := readSync(ctx, q, owner); err != nil {
		return 0, err
	}
	var seq int64
	err := q.QueryRowContext(ctx, `UPDATE a_reminders_sync SET seq = seq + 1 WHERE owner_id = ? RETURNING seq`,
		int64(owner)).Scan(&seq)
	return seq, err
}

// writeItem is the one write of a reminder's columns: it inserts (prev
// nil) or updates the row with cols, keeps text (nil: the columns are the
// truth, the text is generated), and takes the next revision. A new row
// gets a random id, its uid ("<id>@orrby" when cols has none) and its name
// (cols.href, else calobj.DefaultHref), and clears a trace of that name.
// The stamps the text does not give are taken: created from prev or now,
// updated now, a done time now (or prev's). The caller checks the
// ceilings, and purges the traces once its writes are done (purgeGone).
func writeItem(ctx context.Context, tx *sql.Tx, h addon.Host, owner addon.UserID, prev *reminder, text []byte, cols reminder) (reminder, error) {
	seq, err := bump(ctx, tx, owner)
	if err != nil {
		return reminder{}, err
	}
	now := msOf(h.Now())
	r := cols
	r.owner, r.revision, r.hasText, r.textSize = owner, seq, text != nil, int64(len(text))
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
		if _, err := tx.ExecContext(ctx, `UPDATE a_reminders_reminders SET `+set+` WHERE id = ? AND owner_id = ?`,
			append(args, r.id, int64(owner))...); err != nil {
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
				WHERE owner_id = ? AND href = ?)`, int64(owner), r.href).Scan(&taken); err != nil {
				return reminder{}, err
			}
			if taken {
				r.href = "orrby-" + strconv.FormatInt(r.id, 10) + ".ics"
			}
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO a_reminders_reminders (title, title_key, note, text_bytes,
			due_local, tz, due_at, repeat, anchor_day, anchor_month, done_at, created_at, updated_at, ical, revision,
			rule, rule_foreign, shape, id, owner_id, uid, href)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
			append(args, r.id, int64(owner), r.uid, r.href)...)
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

// deleteItem deletes r and its links (as the web does), and leaves the
// trace of its name for the clients that synchronise. The caller purges
// the traces once its writes are done (purgeGone).
func deleteItem(ctx context.Context, tx *sql.Tx, h addon.Host, owner addon.UserID, r reminder) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM a_reminders_reminders WHERE id = ? AND owner_id = ?`,
		r.id, int64(owner)); err != nil {
		return err
	}
	if err := h.Links().UnlinkObjectIn(ctx, tx, strconv.FormatInt(r.id, 10)); err != nil {
		return err
	}
	seq, err := bump(ctx, tx, owner)
	if err != nil {
		return err
	}
	if r.href != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO a_reminders_gone (owner_id, href, seq, gone_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (owner_id, href) DO UPDATE SET seq = excluded.seq, gone_at = excluded.gone_at`,
			int64(owner), r.href, seq, msOf(h.Now())); err != nil {
			return err
		}
	}
	return nil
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
// and raises floor past the highest one deleted: a token older than it is
// refused, and its client reloads everything.
func purgeGone(ctx context.Context, tx *sql.Tx, owner addon.UserID, now time.Time) error {
	var count int
	var oldest sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT count(*), min(gone_at) FROM a_reminders_gone WHERE owner_id = ?`,
		int64(owner)).Scan(&count, &oldest); err != nil {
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
	const victims = `owner_id = ? AND (gone_at < ? OR seq NOT IN
		(SELECT seq FROM a_reminders_gone WHERE owner_id = ? ORDER BY seq DESC LIMIT ?))`
	args := []any{int64(owner), cut, int64(owner), keep}
	var top sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT max(seq) FROM a_reminders_gone WHERE `+victims, args...).Scan(&top); err != nil {
		return err
	}
	if !top.Valid {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM a_reminders_gone WHERE `+victims, args...); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE a_reminders_sync SET floor = max(floor, ?) WHERE owner_id = ?`,
		top.Int64+1, int64(owner))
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

// SyncKind names the collection: reminders (VTODO).
func (a *Addon) SyncKind() addon.SyncKind { return addon.SyncReminders }

// syncCollection reads owner's collection: its token, and the name, colour
// and order a device set.
func (a *Addon) syncCollection(ctx context.Context, owner addon.UserID) (addon.SyncCollection, error) {
	h, err := a.h()
	if err != nil {
		return addon.SyncCollection{}, err
	}
	gen, err := h.SyncGeneration(ctx)
	if err != nil {
		return addon.SyncCollection{}, err
	}
	s, err := readSync(ctx, h.DB(), owner)
	if err != nil {
		return addon.SyncCollection{}, err
	}
	return addon.SyncCollection{Token: calobj.Token(kind, gen, s.epoch, s.seq), Name: s.name, Colour: s.colour,
		Order: s.order, HomeZone: s.home().String()}, nil
}

// textBatch bounds the texts read in one short transaction.
const textBatch = 100

// emit hands the rows to fn as SyncItems, with their texts read by
// batches of textBatch when withData: a long answer does not hold the
// database.
func emit(ctx context.Context, h addon.Host, gen, epoch string, rows []reminder, withData bool, fn func(addon.SyncItem) error) error {
	for start := 0; start < len(rows); start += textBatch {
		batch := rows[start:min(start+textBatch, len(rows))]
		texts := map[int64][]byte{}
		if withData {
			ids := make([]string, len(batch))
			for i, r := range batch {
				ids[i] = strconv.FormatInt(r.id, 10)
			}
			q, err := h.DB().QueryContext(ctx, `SELECT id, ical FROM a_reminders_reminders
				WHERE ical IS NOT NULL AND id IN (SELECT value FROM json_each(?))`, idsJSON(ids))
			if err != nil {
				return err
			}
			for q.Next() {
				var id int64
				var text []byte
				if err := q.Scan(&id, &text); err != nil {
					_ = q.Close()
					return err
				}
				texts[id] = text
			}
			_ = q.Close()
			if err := q.Err(); err != nil {
				return err
			}
		}
		for _, r := range batch {
			it := addon.SyncItem{Href: r.href, UID: r.uid, ETag: calobj.ETag(gen, epoch, r.revision),
				Modified: time.UnixMilli(r.updated).UTC(), Size: r.textSize}
			if !r.hasText {
				g := generate(r)
				it.Size = int64(len(g))
				if withData {
					it.Data = g
				}
			} else if withData {
				if it.Data = texts[r.id]; it.Data == nil {
					continue // deleted since the list was read
				}
			}
			if err := fn(it); err != nil {
				return err
			}
		}
	}
	return nil
}

// rowsWhere reads owner's rows matching where, with the collection line,
// in one read.
func rowsWhere(ctx context.Context, h addon.Host, owner addon.UserID, where string, args ...any) ([]reminder, syncRow, error) {
	var out []reminder
	var s syncRow
	err := inTx(ctx, h, func(tx *sql.Tx) error {
		var err error
		if s, err = readSync(ctx, tx, owner); err != nil {
			return err
		}
		// where is one of the constant conditions of this file; the values are arguments.
		rows, err := tx.QueryContext(ctx, `SELECT `+columns+` FROM a_reminders_reminders WHERE owner_id = ? AND `+ //nolint:gosec // G202: see above
			where, append([]any{int64(owner)}, args...)...)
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
	return out, s, err
}

// syncItems lists every reminder of owner.
func (a *Addon) syncItems(ctx context.Context, owner addon.UserID, withData bool, fn func(addon.SyncItem) error) error {
	h, err := a.h()
	if err != nil {
		return err
	}
	gen, err := h.SyncGeneration(ctx)
	if err != nil {
		return err
	}
	rows, s, err := rowsWhere(ctx, h, owner, `1 ORDER BY id`)
	if err != nil {
		return err
	}
	return emit(ctx, h, gen, s.epoch, rows, withData, fn)
}

// syncGet gives the reminders of owner named in hrefs; a name that names none
// is left out.
func (a *Addon) syncGet(ctx context.Context, owner addon.UserID, hrefs []string, withData bool, fn func(addon.SyncItem) error) error {
	h, err := a.h()
	if err != nil {
		return err
	}
	gen, err := h.SyncGeneration(ctx)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(hrefs))
	for _, n := range hrefs {
		if calobj.ValidHref(n) {
			names = append(names, n)
		}
	}
	rows, s, err := rowsWhere(ctx, h, owner, `href IN (SELECT value FROM json_each(?))`, jsonStrings(names))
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
	return emit(ctx, h, gen, s.epoch, ordered, withData, fn)
}

// syncQuery gives the reminders of owner a calendar-query may match: by UID
// through its index, and by a time-range (RFC 4791, 9.9) on the times of
// each to-do; a repeating one is given when its series starts before the
// range ends (an item too many costs the client nothing).
func (a *Addon) syncQuery(ctx context.Context, owner addon.UserID, q addon.SyncQuery, withData bool, fn func(addon.SyncItem) error) error {
	h, err := a.h()
	if err != nil {
		return err
	}
	gen, err := h.SyncGeneration(ctx)
	if err != nil {
		return err
	}
	where, args := `1`, []any{}
	if q.UID != "" {
		where, args = `uid = ?`, []any{q.UID}
	}
	rows, s, err := rowsWhere(ctx, h, owner, where+` ORDER BY id`, args...)
	if err != nil || q.Range == nil {
		if err != nil {
			return err
		}
		return emit(ctx, h, gen, s.epoch, rows, withData, fn)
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
	return emit(ctx, h, gen, s.epoch, kept, withData, fn)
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
		c, loc, _, _, err := timeOf(p, res.Cal, zonesOf(res), home)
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

// syncChanges gives what changed in owner's collection since token ("" : the
// first time, everything): the reminders written since, and the names
// deleted since, then the new token. A token of another collection, epoch
// or generation, older than floor or from the future is
// addon.ErrSyncTokenInvalid.
func (a *Addon) syncChanges(ctx context.Context, owner addon.UserID, token string, withData bool, fn func(addon.SyncChange) error) (string, error) {
	h, err := a.h()
	if err != nil {
		return "", err
	}
	gen, err := h.SyncGeneration(ctx)
	if err != nil {
		return "", err
	}
	var rows []reminder
	var gone []string
	var s syncRow
	err = inTx(ctx, h, func(tx *sql.Tx) error {
		var err error
		if s, err = readSync(ctx, tx, owner); err != nil {
			return err
		}
		since := int64(-1)
		if token != "" {
			seq, ok := calobj.TokenValid(token, kind, gen, s.epoch, s.floor, s.seq)
			if !ok {
				return addon.ErrSyncTokenInvalid
			}
			since = seq
		}
		q, err := tx.QueryContext(ctx, `SELECT `+columns+` FROM a_reminders_reminders
			WHERE owner_id = ? AND revision > ? ORDER BY revision`, int64(owner), since)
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
		g, err := tx.QueryContext(ctx, `SELECT href FROM a_reminders_gone WHERE owner_id = ? AND seq > ? ORDER BY seq`,
			int64(owner), since)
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
	if err != nil {
		return "", err
	}
	for _, href := range gone {
		if err := fn(addon.SyncChange{Href: href, Gone: true}); err != nil {
			return "", err
		}
	}
	err = emit(ctx, h, gen, s.epoch, rows, withData, func(it addon.SyncItem) error {
		return fn(addon.SyncChange{Href: it.Href, Item: it})
	})
	if err != nil {
		return "", err
	}
	return calobj.Token(kind, gen, s.epoch, s.seq), nil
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

// byHref reads owner's reminder named href; nil when none.
func byHref(ctx context.Context, q querier, owner addon.UserID, href string) (*reminder, error) {
	r, err := scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM a_reminders_reminders WHERE owner_id = ? AND href = ?`,
		int64(owner), href))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// syncPut writes the text a device sent under href, kept byte for byte, after
// the checks of the contract in their order: the text (calobj.Parse), the
// conditions, the UID (another reminder's, or a changed one), the dates,
// the ceilings. A text the same as the one kept writes nothing.
func (a *Addon) syncPut(ctx context.Context, owner addon.UserID, p addon.SyncPut) (addon.SyncPutResult, error) {
	h, err := a.h()
	if err != nil {
		return addon.SyncPutResult{}, err
	}
	gen, err := h.SyncGeneration(ctx)
	if err != nil {
		return addon.SyncPutResult{}, err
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
		s, err := readSync(ctx, tx, owner)
		if err != nil {
			return err
		}
		prev, err := byHref(ctx, tx, owner, p.Href)
		if err != nil {
			return err
		}
		current := ""
		if prev != nil {
			current = calobj.ETag(gen, s.epoch, prev.revision)
		}
		if !calobj.Conditions(current, p.IfMatch, p.IfNoneMatch) {
			return preconditionFailed()
		}
		// Another reminder's UID first, then a UID changed: the order of
		// the Calendar, so that both answer a PUT alike.
		var other string
		err = tx.QueryRowContext(ctx, `SELECT href FROM a_reminders_reminders WHERE owner_id = ? AND uid = ? AND href <> ?`,
			int64(owner), res.UID, p.Href).Scan(&other)
		switch {
		case err == nil:
			return &calobj.Refusal{Status: 403, Code: "caldav_uid_conflict", Element: nsC + "no-uid-conflict", Href: other}
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if prev != nil && prev.uid != res.UID {
			return &calobj.Refusal{Status: 403, Code: "caldav_uid_changed", Element: nsC + "valid-calendar-object-resource"}
		}
		d, err := deriveTodo(res, s.home())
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
		if err := roomFor(ctx, tx, h, owner, prev, int64(len(p.Body))); err != nil {
			return err
		}
		d.href = p.Href
		r, err := writeItem(ctx, tx, h, owner, prev, p.Body, d.reminder)
		if err != nil {
			return err
		}
		out = addon.SyncPutResult{ETag: calobj.ETag(gen, s.epoch, r.revision), Created: prev == nil}
		return purgeGone(ctx, tx, owner, h.Now())
	})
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

// syncDelete deletes owner's reminder href and its links, as the web does;
// addon.ErrSyncNotFound when there is none.
func (a *Addon) syncDelete(ctx context.Context, owner addon.UserID, href string, ifMatch []string) error {
	h, err := a.h()
	if err != nil {
		return err
	}
	gen, err := h.SyncGeneration(ctx)
	if err != nil {
		return err
	}
	return inTx(ctx, h, func(tx *sql.Tx) error {
		s, err := readSync(ctx, tx, owner)
		if err != nil {
			return err
		}
		prev, err := byHref(ctx, tx, owner, href)
		if err != nil {
			return err
		}
		if prev == nil {
			return addon.ErrSyncNotFound
		}
		if !calobj.Conditions(calobj.ETag(gen, s.epoch, prev.revision), ifMatch, false) {
			return preconditionFailed()
		}
		if err := deleteItem(ctx, tx, h, owner, *prev); err != nil {
			return err
		}
		return purgeGone(ctx, tx, owner, h.Now())
	})
}

// syncSetProps keeps the name, colour and order a device set on the
// collection; they do not move the sync token.
func (a *Addon) syncSetProps(ctx context.Context, owner addon.UserID, p addon.SyncProps) error {
	h, err := a.h()
	if err != nil {
		return err
	}
	return inTx(ctx, h, func(tx *sql.Tx) error {
		if _, err := readSync(ctx, tx, owner); err != nil {
			return err
		}
		if p.Name != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE a_reminders_sync SET name = ? WHERE owner_id = ?`, *p.Name, int64(owner)); err != nil {
				return err
			}
		}
		if p.Colour != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE a_reminders_sync SET colour = ? WHERE owner_id = ?`, *p.Colour, int64(owner)); err != nil {
				return err
			}
		}
		if p.Order != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE a_reminders_sync SET ordering = ? WHERE owner_id = ?`, *p.Order, int64(owner)); err != nil {
				return err
			}
		}
		return nil
	})
}

// The source by collection (1.9.0). A person has one collection here, of
// before 1.9.0, under the key of its kind, at the level Owner: any other
// key is not found. The collections of 1.9.0 come with their own tables.

// legacyOwner is the owner of the collection key for person: person, for
// the key of the kind.
func legacyOwner(person addon.UserID, key string) (addon.UserID, error) {
	if key != string(addon.SyncReminders) {
		return 0, addon.ErrSyncNotFound
	}
	return person, nil
}

// Collections lists the collections person sees: their own.
func (a *Addon) Collections(_ context.Context, person addon.UserID) ([]addon.SyncCollectionRef, error) {
	return []addon.SyncCollectionRef{{Key: string(addon.SyncReminders), Level: addonshare.Owner, Owner: person}}, nil
}

// Collection is person's collection key: its token and what a device set.
func (a *Addon) Collection(ctx context.Context, person addon.UserID, key string) (addon.SyncCollection, error) {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return addon.SyncCollection{}, err
	}
	c, err := a.syncCollection(ctx, owner)
	c.Level = addonshare.Owner
	return c, err
}

// Items lists the items of the collection key.
func (a *Addon) Items(ctx context.Context, person addon.UserID, key string, withData bool, fn func(addon.SyncItem) error) error {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return err
	}
	return a.syncItems(ctx, owner, withData, fn)
}

// Get reads the items of the collection key named by hrefs.
func (a *Addon) Get(ctx context.Context, person addon.UserID, key string, hrefs []string, withData bool,
	fn func(addon.SyncItem) error) error {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return err
	}
	return a.syncGet(ctx, owner, hrefs, withData, fn)
}

// Query lists the items of the collection key that meet q.
func (a *Addon) Query(ctx context.Context, person addon.UserID, key string, q addon.SyncQuery, withData bool,
	fn func(addon.SyncItem) error) error {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return err
	}
	return a.syncQuery(ctx, owner, q, withData, fn)
}

// Changes lists what changed in the collection key since token.
func (a *Addon) Changes(ctx context.Context, person addon.UserID, key, token string, withData bool,
	fn func(addon.SyncChange) error) (string, error) {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return "", err
	}
	return a.syncChanges(ctx, owner, token, withData, fn)
}

// Put writes one resource of the collection key.
func (a *Addon) Put(ctx context.Context, person addon.UserID, key string, p addon.SyncPut) (addon.SyncPutResult, error) {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return addon.SyncPutResult{}, err
	}
	return a.syncPut(ctx, owner, p)
}

// Delete removes one resource of the collection key.
func (a *Addon) Delete(ctx context.Context, person addon.UserID, key, href string, ifMatch []string) error {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return err
	}
	return a.syncDelete(ctx, owner, href, ifMatch)
}

// SetProps keeps what a device sets on the collection key.
func (a *Addon) SetProps(ctx context.Context, person addon.UserID, key string, p addon.SyncProps) error {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return err
	}
	return a.syncSetProps(ctx, owner, p)
}
