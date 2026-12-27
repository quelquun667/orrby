package reminders

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
)

// seed1131 are rows 1.13.1 wrote (a67e2d58), read on that build by its own
// paths: a PUT for each, then a tick in the web in summer for coche.ics.
// plantes.ics and coche.ics are series a device wrote in UTC, read on the
// clock of the list (Europe/Paris).
var seed1131 = []struct {
	id                   int64
	href, uid, due, tz   string
	dueAt                int64
	repeat               string
	aDay, aMonth         int
	rule                 string
	revision, created, u int64
	text                 string
}{
	{10, "plantes.ics", "utc-series@example.com", "2027-01-05T00:30", "Europe/Paris", 1799105400000, "daily", 5, 1,
		`{"freq":"daily","interval":1,"count":200,"wkst":1}`, 2, 1794906000000, 1794906000000,
		"BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Example//Tasks//EN\r\nBEGIN:VTODO\r\nUID:utc-series@example.com\r\nDTSTAMP:20261101T080000Z\r\nSUMMARY:Arroser le jardin\r\nDTSTART:20270104T233000Z\r\nDUE:20270104T233000Z\r\nRRULE:FREQ=DAILY;COUNT=200\r\nEXDATE:20270630T233000Z\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"},
	{11, "coche.ics", "utc-ticked@example.com", "2027-07-01T00:30", "Europe/Paris", 1814394600000, "daily", 1, 7,
		`{"freq":"daily","interval":1,"wkst":1}`, 6, 1794906000000, 1814310000000,
		"BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Example//Tasks//EN\r\nBEGIN:VTODO\r\nUID:utc-ticked@example.com\r\nDTSTAMP:20270629T230000Z\r\nSUMMARY:Arroser le jardin\r\nDTSTART:20270630T223000Z\r\nDUE:20270630T223000Z\r\nRRULE:FREQ=DAILY\r\nLAST-MODIFIED:20270629T230000Z\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"},
	{12, "zone.ics", "tzid-series@example.com", "2027-01-04T08:30", "Europe/Paris", 1799047800000, "weekly", 4, 1,
		`{"freq":"weekly","interval":1,"days":[1],"wkst":1}`, 4, 1794906000000, 1794906000000,
		"BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Example//Tasks//EN\r\nBEGIN:VTODO\r\nUID:tzid-series@example.com\r\nDTSTAMP:20261101T080000Z\r\nSUMMARY:Arroser le jardin\r\nDTSTART;TZID=Europe/Paris:20270104T083000\r\nDUE;TZID=Europe/Paris:20270104T083000\r\nRRULE:FREQ=WEEKLY\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"},
	{13, "unique.ics", "utc-once@example.com", "2027-07-06T01:30", "Europe/Paris", 1814830200000, "none", 6, 7,
		"", 5, 1794906000000, 1794906000000,
		"BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Example//Tasks//EN\r\nBEGIN:VTODO\r\nUID:utc-once@example.com\r\nDTSTAMP:20261101T080000Z\r\nSUMMARY:Arroser le jardin\r\nDUE:20270705T233000Z\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"},
	{14, "autre.ics", "autre@example.com", "2027-03-10T08:30", "UTC", 1804667400000, "none", 10, 3,
		"", 1, 1794906000000, 1794906000000,
		"BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Example//Tasks//EN\r\nBEGIN:VTODO\r\nUID:autre@example.com\r\nDTSTAMP:20261101T080000Z\r\nSUMMARY:Arroser le jardin\r\nDUE:20270310T083000Z\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"},
	// A series written in UTC whose first occurrence is closed: its next
	// one, in summer, is due an hour later on UTC's clock than on the
	// list's (due_at moves).
	{15, "mensuel.ics", "utc-monthly@example.com", "2027-04-02T00:30", "Europe/Paris", 1806618600000, "monthly", 2, 3,
		`{"freq":"monthly","interval":1,"monthDay":2,"wkst":1}`, 3, 1794906000000, 1794906000000,
		"BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Example//Tasks//EN\r\nBEGIN:VTODO\r\nUID:utc-monthly@example.com\r\nDTSTAMP:20261101T080000Z\r\nSUMMARY:Arroser le jardin\r\nDTSTART:20270301T233000Z\r\nDUE:20270301T233000Z\r\nRRULE:FREQ=MONTHLY\r\nEXDATE:20270301T233000Z\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"},
}

// seededAt5 is a database at version 5 holding seed1131, then migrated to
// the last version, and a Host on it whose journal goes to log.
func seededAt5(t *testing.T, log *bytes.Buffer) (*sql.DB, *addontest.Host) {
	t.Helper()
	_ = open(t) // registers the counting driver
	db, err := sql.Open("sqlite-counting", "file:remseed"+strconv.FormatInt(dbSeq.Add(1), 10)+
		"?mode=memory&cache=shared&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL);
		INSERT INTO users (username) VALUES ('alex'), ('camille'), ('leo')`)
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 5); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO a_reminders_lists (id, owner_id, legacy, epoch, home_tz, created_at)
		VALUES (7, 1, 1, 'b2dc63c2', 'Europe/Paris', 1794906000000)`)
	for _, r := range seed1131 {
		exec(`INSERT INTO a_reminders_reminders (id, owner_id, list_id, title, title_key, text_bytes, due_local, tz,
			due_at, repeat, anchor_day, anchor_month, created_at, updated_at, uid, href, ical, revision, rule)
			VALUES (?, 1, 7, 'Arroser le jardin', 'arroser le jardin', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.id, len(r.text), r.due, r.tz, r.dueAt, r.repeat, r.aDay, r.aMonth, r.created, r.u, r.uid, r.href,
			r.text, r.revision, r.rule)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	h := &addontest.Host{AddonID: ID, Database: db, Log: log,
		Accounts: map[addon.UserID]addon.Account{alex: {ID: alex, Username: "alex", Language: "fr"}},
		Clock:    time.Date(2027, 7, 2, 9, 0, 0, 0, time.UTC)}
	return db, h
}

// rereadWant are the columns of seed1131 once read again: the two series
// written in UTC on UTC's clock, the others as they were; nowhere a
// revision, a text or an updated_at changed.
func checkReread(t *testing.T, e *env) {
	t.Helper()
	want := map[string]struct {
		due, tz      string
		dueAt        int64
		aDay, aMonth int
		rule         string
	}{
		"plantes.ics": {"2027-01-04T23:30", "UTC", 1799105400000, 4, 1, `{"freq":"daily","interval":1,"count":200,"wkst":1}`},
		"coche.ics":   {"2027-06-30T22:30", "UTC", 1814394600000, 30, 6, `{"freq":"daily","interval":1,"wkst":1}`},
		"mensuel.ics": {"2027-04-01T23:30", "UTC", 1806622200000, 1, 3, `{"freq":"monthly","interval":1,"monthDay":1,"wkst":1}`},
	}
	for _, s := range seed1131 {
		r := e.rowOf(s.href)
		w, moved := want[s.href]
		if !moved {
			w.due, w.tz, w.dueAt, w.aDay, w.aMonth, w.rule = s.due, s.tz, s.dueAt, s.aDay, s.aMonth, s.rule
		}
		if r.due != w.due || r.tz != w.tz || r.dueAt != w.dueAt || r.aDay != w.aDay || r.aMonth != w.aMonth || r.rule != w.rule {
			t.Errorf("%s: %+v, want %+v", s.href, r, w)
		}
		if r.revision != s.revision || r.text != s.text || r.updated != s.u || r.repeat != s.repeat {
			t.Errorf("%s: revision %d, updated %d, repeat %s or its text changed", s.href, r.revision, r.updated, r.repeat)
		}
		if it, ok := e.get(alex, s.href); !ok || it.ETag != `"00000000.b2dc63c2.`+strconv.FormatInt(s.revision, 10)+`"` {
			t.Errorf("%s: ETag %s", s.href, it.ETag)
		}
	}
}

func doneRows(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM a_reminders_utc_reread_done`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestUTCSeriesReread (R4, #135): on the rows 1.13.1 wrote, the first
// Start reads again the columns of the series written in UTC, without
// changing their revision (their ETag), their text or updated_at, writes
// the row "done" and says so in the journal; a second Start reads nothing
// but that row.
func TestUTCSeriesReread(t *testing.T) {
	var log bytes.Buffer
	db, h := seededAt5(t, &log)
	if n := doneRows(t, db); n != 0 {
		t.Fatalf("the migration wrote %d rows done", n)
	}
	a := New()
	if err := a.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, a: a, h: h, db: db, api: a.Handler()}
	checkReread(t, e)
	if n := doneRows(t, db); n != 1 {
		t.Errorf("%d rows done, want 1", n)
	}
	if !strings.Contains(log.String(), "reminders: UTC series read again") || !strings.Contains(log.String(), "reminders=3 left=0") {
		t.Errorf("journal:\n%s", log.String())
	}
	if _, _, next, err := e.changes(alex, ""); err != nil || next == "" {
		t.Fatalf("changes: %v", err)
	}
	_ = a.Stop(t.Context())
	before := queryCount.Load()
	b := New()
	if err := b.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	if n := queryCount.Load() - before; n != 1 {
		t.Errorf("a second Start ran %d queries, want 1 (the row done)", n)
	}
	if n := doneRows(t, db); n != 1 {
		t.Errorf("%d rows done after a second Start", n)
	}
	e.a, e.api = b, b.Handler()
	checkReread(t, e)
	_ = b.Stop(t.Context())
}

// TestUTCSeriesRereadCut (#135, D1): a pass cut after its first
// transaction (rereadBatch 1) leaves no row done; the next Start finishes
// it, to the state of a pass never cut.
func TestUTCSeriesRereadCut(t *testing.T) {
	var log bytes.Buffer
	db, h := seededAt5(t, &log)
	defer func(n int, f func()) { rereadBatch, rereadBatchDone = n, f }(rereadBatch, rereadBatchDone)
	ctx, cancel := context.WithCancel(t.Context())
	rereadBatch, rereadBatchDone = 1, cancel
	a := New()
	if err := a.Start(ctx, h); !errors.Is(err, context.Canceled) {
		t.Fatalf("Start cut: %v, want context.Canceled", err)
	}
	if n := doneRows(t, db); n != 0 {
		t.Errorf("%d rows done after a cut", n)
	}
	e := &env{t: t, a: a, h: h, db: db}
	if r := e.rowOf("plantes.ics"); r.tz != "UTC" {
		t.Errorf("the first transaction did not write: %+v", r)
	}
	if r := e.rowOf("coche.ics"); r.tz != "Europe/Paris" {
		t.Errorf("the pass went past its cut: %+v", r)
	}
	rereadBatchDone = func() {}
	if err := a.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	e.api = a.Handler()
	checkReread(t, e)
	if n := doneRows(t, db); n != 1 {
		t.Errorf("%d rows done, want 1", n)
	}
	_ = a.Stop(t.Context())
}

// TestUTCSeriesRereadSkipsMoved (#135): a reminder whose revision moved
// after the pass listed it was written since, so read the 1.14 way: the
// pass leaves it.
func TestUTCSeriesRereadSkipsMoved(t *testing.T) {
	var log bytes.Buffer
	db, h := seededAt5(t, &log)
	defer func(n int, f func()) { rereadBatch, rereadBatchDone = n, f }(rereadBatch, rereadBatchDone)
	rereadBatch, rereadBatchDone = 1, func() {
		_, _ = db.ExecContext(context.Background(), `UPDATE a_reminders_reminders SET revision = 99 WHERE id = 11`)
	}
	a := New()
	if err := a.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Stop(t.Context()) }()
	e := &env{t: t, a: a, h: h, db: db}
	if r := e.rowOf("plantes.ics"); r.tz != "UTC" {
		t.Errorf("plantes.ics not read again: %+v", r)
	}
	if r := e.rowOf("coche.ics"); r.tz != "Europe/Paris" || r.due != "2027-07-01T00:30" {
		t.Errorf("coche.ics, whose revision moved, was written: %+v", r)
	}
}
