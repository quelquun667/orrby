package calendar

import (
	"database/sql"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
)

// rowsOf reads every row of a query as maps of column to value, the
// columns of skip left out.
func rowsOf(t *testing.T, db *sql.DB, query string, skip ...string) []map[string]any {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	cols, _ := rows.Columns()
	var out []map[string]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		m := map[string]any{}
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				vals[i] = string(b)
			}
			m[c] = vals[i]
		}
		for _, c := range skip {
			delete(m, c)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// seed180 fills a database at the schema of 1.8.0 (Calendar migrations 1
// to 4): alex with 20 events (3 weekly series, 4 changed occurrences of
// which one deleted, texts kept, names chosen by a device), his collection
// and 5 traces; sam with 2 events, one of alex's UID, and no collection;
// kim with nothing; 2 links in the core.
func seed180(t *testing.T, db *sql.DB) {
	t.Helper()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	insert := `INSERT INTO a_calendar_events (id, owner_id, title, title_key, place, description, colour, text_bytes,
		all_day, start_local, end_local, tz, start_at, end_at, repeat, anchor_day, anchor_month, created_at, updated_at,
		uid, href, revision, ical) VALUES (?, ?, ?, ?, 'Salle', 'Notes', 'blue', 20, 0, ?, ?, 'Europe/Paris', ?, ?, ?, 5, 1,
		1000, 2000, ?, ?, ?, ?)`
	for i := 1; i <= 20; i++ {
		repeat, text := "none", any(nil)
		if i <= 3 {
			repeat = "weekly"
		}
		if i%2 == 0 {
			text = "BEGIN:VCALENDAR\r\nX-KEPT:" + strconv.Itoa(i) + "\r\nEND:VCALENDAR\r\n"
		}
		day := fmt.Sprintf("2026-01-%02d", i)
		exec(insert, 100+i, 1, "Titre "+strconv.Itoa(i), "titre "+strconv.Itoa(i), day+"T09:00", day+"T10:00",
			1767254400000+int64(i)*86400000, 1767258000000+int64(i)*86400000, repeat, "ev"+strconv.Itoa(i)+"@dev",
			"dev-"+strconv.Itoa(i)+".ics", 20+i, text)
	}
	for i := 1; i <= 2; i++ {
		exec(insert, 200+i, 2, "Sam "+strconv.Itoa(i), "sam", "2026-02-01T09:00", "2026-02-01T10:00", 1769932800000,
			1769936400000, "none", "ev"+strconv.Itoa(i)+"@dev", "sam-"+strconv.Itoa(i)+".ics", i, nil)
	}
	for i, x := range []struct {
		event     int
		key       string
		cancelled int
	}{{101, "2026-01-08T09:00", 1}, {101, "2026-01-15T09:00", 0}, {102, "2026-01-09T09:00", 0}, {103, "2026-01-10T09:00", 0}} {
		exec(`INSERT INTO a_calendar_exceptions (event_id, owner_id, occurrence, cancelled, title, start_local, end_local,
			tz, start_at, end_at, updated_at) VALUES (?, 1, ?, ?, ?, ?, ?, 'Europe/Paris', CASE WHEN ? THEN NULL ELSE ? END,
			CASE WHEN ? THEN NULL ELSE ? END, 3000)`, x.event, x.key, x.cancelled, "Changé "+strconv.Itoa(i), x.key, x.key,
			x.cancelled, 1767900000000+int64(i), x.cancelled, 1767903600000+int64(i))
	}
	exec(`INSERT INTO a_calendar_sync (owner_id, epoch, seq, floor, home_tz, name, colour, ordering)
		VALUES (1, 'abcdef01', 41, 7, 'Europe/Paris', 'Perso', '#FF0000FF', 3)`)
	for i := 1; i <= 5; i++ {
		exec(`INSERT INTO a_calendar_gone (owner_id, href, seq, gone_at) VALUES (1, ?, ?, ?)`, "gone-"+strconv.Itoa(i)+".ics",
			7+i, 5000+i)
	}
	exec(`CREATE TABLE node_links (id INTEGER PRIMARY KEY, addon_id TEXT, object_id TEXT, node_id TEXT);
		INSERT INTO node_links (addon_id, object_id, node_id) VALUES ('calendar', '104', 'n1'), ('calendar', '105', 'n2')`)
}

// TestMigrate190: 00005 on a copy of a database of 1.8.0, compared field by
// field; the rules the base keeps; Down then Up; the manifest lists the
// new tables.
func TestMigrate190(t *testing.T) {
	if err := addon.Validate(New().Manifest(), New().Migrations()); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	ctx := t.Context()
	db, err := sql.Open("sqlite", "file:migrate190?mode=memory&cache=shared&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(ctx, `CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL);
		INSERT INTO users (username) VALUES ('alex'), ('sam'), ('kim')`); err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 4); err != nil {
		t.Fatal(err)
	}
	seed180(t, db)
	events := rowsOf(t, db, `SELECT * FROM a_calendar_events ORDER BY id`)
	exceptions := rowsOf(t, db, `SELECT * FROM a_calendar_exceptions ORDER BY event_id, occurrence`)
	syncRow := rowsOf(t, db, `SELECT * FROM a_calendar_sync WHERE owner_id = 1`)
	gone := rowsOf(t, db, `SELECT href, seq, gone_at FROM a_calendar_gone ORDER BY href`)
	links := rowsOf(t, db, `SELECT * FROM node_links ORDER BY id`)
	const gen = "0a0b0c0d"
	etags := map[string]string{}
	for _, e := range events {
		if e["owner_id"] == int64(1) {
			etags[e["href"].(string)] = calobj.ETag(gen, "abcdef01", e["revision"].(int64))
		}
	}
	token := calobj.Token("events", gen, "abcdef01", 41)

	up := func() {
		t.Helper()
		if _, err := p.UpTo(ctx, 5); err != nil {
			t.Fatal(err)
		}
		if got := rowsOf(t, db, `SELECT * FROM a_calendar_events ORDER BY id`, "calendar_id"); !reflect.DeepEqual(got, events) {
			t.Fatalf("events after the migration:\n%v\nwant\n%v", got, events)
		}
		if got := rowsOf(t, db, `SELECT * FROM a_calendar_exceptions ORDER BY event_id, occurrence`, "calendar_id"); !reflect.DeepEqual(got, exceptions) {
			t.Fatalf("exceptions after the migration:\n%v\nwant\n%v", got, exceptions)
		}
		for _, q := range []string{
			`SELECT count(*) FROM a_calendar_events e WHERE calendar_id IS NOT (SELECT id FROM a_calendar_calendars c
				WHERE c.owner_id = e.owner_id AND c.legacy = 1)`,
			`SELECT count(*) FROM a_calendar_exceptions x WHERE calendar_id IS NOT (SELECT id FROM a_calendar_calendars c
				WHERE c.owner_id = x.owner_id AND c.legacy = 1)`,
			`SELECT count(*) FROM a_calendar_sync`, `SELECT count(*) FROM a_calendar_gone`,
			`SELECT count(*) FROM a_calendar_calendars WHERE owner_id = 3`,
		} {
			var n int
			if err := db.QueryRowContext(ctx, q).Scan(&n); err != nil || n != 0 {
				t.Fatalf("%s = %d %v", q, n, err)
			}
		}
		alex, err := legacyOf(ctx, db, 1)
		if err != nil {
			t.Fatal(err)
		}
		if alex.epoch != "abcdef01" || alex.seq != 41 || alex.floor != 7 || alex.homeTZ != "Europe/Paris" || alex.name != "Perso" ||
			alex.davColour != "#FF0000FF" || alex.ordering != 3 || alex.colour != "teal" || !alex.legacy || alex.id <= 0 || alex.id > maxEventID {
			t.Fatalf("alex's legacy calendar = %+v", alex)
		}
		sam, err := legacyOf(ctx, db, 2)
		if err != nil || !regexp.MustCompile(`^[0-9a-f]{8}$`).MatchString(sam.epoch) || sam.seq != 0 || sam.name != "" || sam.colour != "teal" {
			t.Fatalf("sam's legacy calendar = %+v %v", sam, err)
		}
		removed := rowsOf(t, db, `SELECT href, seq, gone_at FROM a_calendar_removed WHERE calendar_id = `+alex.objectID()+` ORDER BY href`)
		if !reflect.DeepEqual(removed, gone) {
			t.Fatalf("traces = %v, want %v", removed, gone)
		}
		if got := rowsOf(t, db, `SELECT * FROM node_links ORDER BY id`); !reflect.DeepEqual(got, links) {
			t.Fatalf("links = %v", got)
		}
		if got := calobj.Token("events", gen, alex.epoch, alex.seq); got != token {
			t.Fatalf("token = %s, want %s", got, token)
		}
		for _, e := range rowsOf(t, db, `SELECT href, revision FROM a_calendar_events WHERE owner_id = 1`) {
			if got := calobj.ETag(gen, alex.epoch, e["revision"].(int64)); got != etags[e["href"].(string)] {
				t.Fatalf("ETag of %s = %s, want %s", e["href"], got, etags[e["href"].(string)])
			}
		}
	}
	up()
	alex, _ := legacyOf(ctx, db, 1)
	sam, _ := legacyOf(ctx, db, 2)

	// The rules of calendar_id, kept by the base (C6, F3).
	for _, q := range []string{
		`INSERT INTO a_calendar_events (id, owner_id, title, title_key, start_local, end_local, tz, start_at, end_at,
			created_at, updated_at) VALUES (900, 1, 't', 't', '2026-01-01T00:00', '2026-01-01T00:00', 'UTC', 0, 0, 0, 0)`,
		`INSERT INTO a_calendar_events (id, owner_id, title, title_key, start_local, end_local, tz, start_at, end_at,
			created_at, updated_at, calendar_id) VALUES (901, 1, 't', 't', '2026-01-01T00:00', '2026-01-01T00:00', 'UTC', 0, 0, 0, 0, ` +
			sam.objectID() + `)`,
		`UPDATE a_calendar_events SET calendar_id = ` + sam.objectID() + ` WHERE id = 104`,
		`UPDATE a_calendar_exceptions SET calendar_id = ` + sam.objectID() + ` WHERE event_id = 102`,
		`UPDATE a_calendar_calendars SET owner_id = 2 WHERE id = ` + alex.objectID(),
	} {
		if _, err := db.ExecContext(ctx, q); err == nil {
			t.Fatalf("the base takes %s", q)
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE a_calendar_calendars SET owner_id = 1, name = 'Perso' WHERE id = `+alex.objectID()); err != nil {
		t.Fatalf("an update that keeps the owner: %v", err)
	}

	// Down, then Up again: the state of before, then migrated again.
	if _, err := p.DownTo(ctx, 4); err != nil {
		t.Fatal(err)
	}
	if got := rowsOf(t, db, `SELECT * FROM a_calendar_events ORDER BY id`); !reflect.DeepEqual(got, events) {
		t.Fatalf("events after Down:\n%v", got)
	}
	if got := rowsOf(t, db, `SELECT * FROM a_calendar_exceptions ORDER BY event_id, occurrence`); !reflect.DeepEqual(got, exceptions) {
		t.Fatalf("exceptions after Down:\n%v", got)
	}
	if got := rowsOf(t, db, `SELECT * FROM a_calendar_sync WHERE owner_id = 1`); !reflect.DeepEqual(got, syncRow) {
		t.Fatalf("alex's collection after Down = %v, want %v", got, syncRow)
	}
	if got := rowsOf(t, db, `SELECT href, seq, gone_at FROM a_calendar_gone ORDER BY href`); !reflect.DeepEqual(got, gone) {
		t.Fatalf("traces after Down = %v", got)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM a_calendar_sync WHERE owner_id = 2`); err != nil {
		t.Fatal(err) // sam had none in 1.8.0; Down gives him his legacy calendar's
	}
	up()

	// Deleting the legacy calendar takes its events, their exceptions and
	// their words in the search index.
	alex, _ = legacyOf(ctx, db, 1)
	if _, err := db.ExecContext(ctx, `DELETE FROM a_calendar_calendars WHERE id = ?`, alex.id); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM a_calendar_events WHERE owner_id = 1)
		+ (SELECT count(*) FROM a_calendar_exceptions WHERE owner_id = 1)
		+ (SELECT count(*) FROM a_calendar_search WHERE a_calendar_search MATCH '"titre"')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d rows of a deleted calendar stay (%v)", n, err)
	}
}
