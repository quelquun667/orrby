package reminders

import (
	"database/sql"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// TestMigrate190: a base of 1.8.0 (migrations 1 to 4) moves to the lists of
// 1.9.0 field by field: every column of every reminder kept, each in the
// legacy list of its owner, the collection line and the traces copied, the
// tokens and the ETags the same; the base refuses a reminder outside a list
// of its owner; Down gives the base of before back.
func TestMigrate190(t *testing.T) {
	db, p := openV3(t)
	ctx := t.Context()
	if _, err := p.UpTo(ctx, 4); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// alex: 20 reminders and his collection line; camille: 2 reminders, no
	// line, one with the UID of one of alex's; leo: nothing.
	exec(`INSERT INTO a_reminders_sync (owner_id, epoch, seq, floor, home_tz, name, colour, ordering)
		VALUES (1, '0a1b2c3d', 41, 7, 'Europe/Paris', 'Perso', '#FF0000FF', 3)`)
	for i := 1; i <= 20; i++ {
		var due, dueAt, done, ical any
		rep, rule, uid, href := "none", "", fmt.Sprintf("%d@orrby", 100+i), fmt.Sprintf("%d@orrby.ics", 100+i)
		switch {
		case i%5 == 0: // no date
		case i == 3: // a repeating reminder ticked
			due, dueAt, rep, done = "2026-11-20T08:00", int64(1795161600000), "weekly", int64(1795161700000)
			rule = `{"freq":"weekly","interval":1,"wkst":1}`
		default:
			due, dueAt = fmt.Sprintf("2026-12-%02dT09:00", i), int64(1796000000000+i)
		}
		if i == 1 {
			uid, href = "shared-uid", "shared-uid.ics"
		}
		if i%4 == 0 { // a device's text and name
			href = fmt.Sprintf("device-%d.ics", i)
			ical = string(devTodo(uid, fmt.Sprintf("Tâche %d", i)))
		}
		exec(`INSERT INTO a_reminders_reminders (id, owner_id, title, title_key, note, text_bytes, due_local, tz, due_at,
			repeat, anchor_day, anchor_month, done_at, created_at, updated_at, uid, href, ical, revision, rule)
			VALUES (?, 1, ?, ?, 'note', 10, ?, 'Europe/Paris', ?, ?, 20, 11, ?, 1763370000000, 1763370000000, ?, ?, ?, ?, ?)`,
			100+i, fmt.Sprintf("Tâche %d", i), fmt.Sprintf("tâche %d", i), due, dueAt, rep, done, uid, href, ical, 20+i, rule)
	}
	for i, uid := range []string{"shared-uid", "pain@device"} {
		exec(`INSERT INTO a_reminders_reminders (id, owner_id, title, title_key, note, created_at, updated_at, uid, href, revision)
			VALUES (?, 2, 'Pain', 'pain', '', 1, 1, ?, ?, ?)`, 200+i, uid, uid+".ics", i+1)
	}
	for i := range 5 {
		exec(`INSERT INTO a_reminders_gone (owner_id, href, seq, gone_at) VALUES (1, ?, ?, ?)`,
			fmt.Sprintf("gone-%d.ics", i), 8+i, 1763380000000+i)
	}
	var cols string
	if err := db.QueryRowContext(ctx, `SELECT group_concat(name, ', ') FROM pragma_table_info('a_reminders_reminders')`).Scan(&cols); err != nil {
		t.Fatal(err)
	}
	snap := func(q string) string {
		t.Helper()
		rows, err := db.QueryContext(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		n, _ := rows.Columns()
		var b strings.Builder
		for rows.Next() {
			vals := make([]any, len(n))
			ptrs := make([]any, len(n))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(&b, vals...)
		}
		return b.String()
	}
	rowsQ := `SELECT ` + cols + ` FROM a_reminders_reminders ORDER BY id`
	goneQ := `SELECT href, seq, gone_at FROM a_reminders_gone ORDER BY href`
	before, goneBefore := snap(rowsQ), snap(goneQ)
	syncBefore := snap(`SELECT * FROM a_reminders_sync`)
	match := ownerMatch(alex, matchQuery("tâche"))
	found := func() int {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM a_reminders_search WHERE a_reminders_search MATCH ?`, match).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if found() != 20 {
		t.Fatalf("the index finds %d of alex's reminders", found())
	}

	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	check := func(round int) {
		t.Helper()
		if got := snap(rowsQ); got != before {
			t.Errorf("round %d: the reminders changed:\n%s\nwant\n%s", round, got, before)
		}
		if n := countIn(t, db, `SELECT count(*) FROM a_reminders_reminders r WHERE list_id IS NOT
			(SELECT id FROM a_reminders_lists l WHERE l.owner_id = r.owner_id AND l.legacy = 1)`); n != 0 {
			t.Errorf("round %d: %d reminders outside the legacy list of their owner", round, n)
		}
		if got := snap(`SELECT legacy, name, colour, dav_colour, ordering, epoch, seq, floor, home_tz FROM a_reminders_lists
			WHERE owner_id = 1`); got != "1 Perso teal #FF0000FF 3 0a1b2c3d 41 7 Europe/Paris\n" {
			t.Errorf("round %d: alex's list = %q", round, got)
		}
		var epoch string
		var seq int64
		if err := db.QueryRowContext(ctx, `SELECT epoch, seq FROM a_reminders_lists WHERE owner_id = 2 AND legacy = 1 AND name = ''`).
			Scan(&epoch, &seq); err != nil || !regexp.MustCompile(`^[0-9a-f]{8}$`).MatchString(epoch) || seq != 0 {
			t.Errorf("round %d: camille's list = %q %d %v", round, epoch, seq, err)
		}
		if n := countIn(t, db, `SELECT count(*) FROM a_reminders_lists WHERE owner_id = 3`); n != 0 {
			t.Errorf("round %d: leo has %d lists", round, n)
		}
		if got := snap(`SELECT r.href, r.seq, r.gone_at FROM a_reminders_removed r JOIN a_reminders_lists l ON l.id = r.list_id
			AND l.owner_id = 1 AND l.legacy = 1 ORDER BY r.href`); got != goneBefore {
			t.Errorf("round %d: traces %q, want %q", round, got, goneBefore)
		}
		if n := countIn(t, db, `SELECT (SELECT count(*) FROM a_reminders_sync) + (SELECT count(*) FROM a_reminders_gone)`); n != 0 {
			t.Errorf("round %d: %d rows stay in the old tables", round, n)
		}
	}
	check(1)
	if err := addon.Validate(New().Manifest(), New().Migrations()); err != nil {
		t.Errorf("manifest: %v", err)
	}

	// The tokens and the ETags of before 1.9.0 hold.
	e := envOn(t, db)
	gen, err := e.h.SyncGeneration(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.a.Collection(ctx, alex, "reminders")
	if err != nil || c.Token != calobj.Token("reminders", gen, "0a1b2c3d", 41) || c.Name != "Perso" || c.Colour != "#FF0000FF" ||
		c.Order != 3 || c.HomeZone != "Europe/Paris" {
		t.Errorf("collection = %+v, %v", c, err)
	}
	err = e.a.Items(ctx, alex, "reminders", false, func(it addon.SyncItem) error {
		var rev int64
		if err := db.QueryRowContext(ctx, `SELECT revision FROM a_reminders_reminders WHERE owner_id = 1 AND href = ?`, it.Href).Scan(&rev); err != nil {
			return err
		}
		if it.ETag != calobj.ETag(gen, "0a1b2c3d", rev) {
			t.Errorf("%s: ETag %s", it.Href, it.ETag)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_, gone, _, err := e.changes(alex, calobj.Token("reminders", gen, "0a1b2c3d", 10))
	if err != nil || len(gone) != 2 {
		t.Errorf("a token of before 1.9.0 = %v gone, %v", gone, err)
	}
	// A migrated list is shared as a new one is.
	l := legacyList(t, db, alex)
	e.expect(camille, http.MethodGet, "/reminders/101", "", http.StatusNotFound, "not_found")
	e.share(l.objectID(), alex, user(camille, addonshare.Read))
	e.expect(camille, http.MethodGet, "/reminders/101", "", http.StatusOK, "")
	e.expect(camille, http.MethodPatch, "/reminders/101", `{"title":"x"}`, http.StatusForbidden, "reminders_read_only")
	delete(e.h.SharesRows, l.objectID())

	// The base refuses a reminder outside a list of its owner, and a list
	// that changes owner.
	theirs := legacyList(t, db, camille)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO a_reminders_reminders (id, owner_id, title, title_key, note, created_at, updated_at) VALUES (900, 1, 'x', 'x', '', 0, 0)`, nil},
		{`INSERT INTO a_reminders_reminders (id, owner_id, title, title_key, note, created_at, updated_at, list_id) VALUES (901, 1, 'x', 'x', '', 0, 0, ?)`, []any{theirs.id}},
		{`UPDATE a_reminders_reminders SET list_id = ? WHERE id = 101`, []any{theirs.id}},
		{`UPDATE a_reminders_lists SET owner_id = 2 WHERE id = ?`, []any{l.id}},
	} {
		if _, err := db.ExecContext(ctx, q.sql, q.args...); err == nil || !strings.Contains(err.Error(), "reminders:") {
			t.Errorf("%s = %v", q.sql, err)
		}
	}

	// Down gives the base of 1.8.0 back; Up again migrates it again.
	if _, err := p.DownTo(ctx, 4); err != nil {
		t.Fatal(err)
	}
	if got := snap(rowsQ); got != before {
		t.Errorf("after Down:\n%s\nwant\n%s", got, before)
	}
	if got := snap(goneQ); got != goneBefore {
		t.Errorf("traces after Down: %q", got)
	}
	if got := snap(`SELECT * FROM a_reminders_sync WHERE owner_id = 1`); got != syncBefore {
		t.Errorf("collection line after Down: %q, want %q", got, syncBefore)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	check(2)

	// Deleting a list deletes its reminders and their place in the index.
	exec(`DELETE FROM a_reminders_lists WHERE owner_id = 1`)
	if n := countIn(t, db, `SELECT count(*) FROM a_reminders_reminders WHERE owner_id = 1`); n != 0 || found() != 0 {
		t.Errorf("after the list: %d reminders, %d in the index", n, found())
	}
}

// countIn counts with a query.
func countIn(t *testing.T, db *sql.DB, q string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), q).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}
