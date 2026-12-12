package calendar

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// windowSeed is the data of the window benches: cals calendars of
// distinct owners, each shared with user 1 for reading, of perCal events
// each: single events of an hour over 2026, one a day by turns, and one
// in ten a daily series from January without an end. With exceptions,
// one series in ten of each calendar has an occurrence deleted and
// another moved on its own, inside the month the benches view.
type windowSeed struct {
	cals, perCal int
	exceptions   bool
}

// seedWindow builds the database of s and returns the handler of the
// calendar, called by user 1.
func seedWindow(tb testing.TB, s windowSeed) (http.Handler, *sql.DB) {
	tb.Helper()
	db, err := sql.Open("sqlite", "file:bench"+strconv.FormatInt(dbSeq.Add(1), 10)+
		"?mode=memory&cache=shared&_pragma=foreign_keys(1)")
	if err != nil {
		tb.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	tb.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL);
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO users (username) SELECT 'user' || i FROM n`, s.cals+1); err != nil {
		tb.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		tb.Fatal(err)
	}
	if _, err := p.Up(ctx); err != nil {
		tb.Fatal(err)
	}
	h := &addontest.Host{AddonID: ID, Database: db, CallerID: 1, Accounts: map[addon.UserID]addon.Account{},
		SharesRows: map[string]addontest.ShareRow{}, Clock: time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)}
	start := time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)
	for owner := addon.UserID(2); owner <= addon.UserID(s.cals+1); owner++ {
		h.Accounts[owner] = addon.Account{ID: owner, Username: "user" + strconv.FormatInt(int64(owner), 10)}
		c := cal{owner: owner, name: "Agenda", colour: "teal"}
		if err := insertCalendar(ctx, db, &c); err != nil {
			tb.Fatal(err)
		}
		h.SharesRows[c.objectID()] = addontest.ShareRow{Owner: owner,
			Entries: []addonshare.Entry{{Kind: addonshare.KindUser, ID: 1, Level: addonshare.Read}}}
		if _, err := db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < ? - 1)
			INSERT INTO a_calendar_events (id, owner_id, calendar_id, title, title_key, colour, text_bytes, all_day,
				start_local, end_local, tz, start_at, end_at, repeat, anchor_day, anchor_month, created_at, updated_at)
			SELECT ? * 100000 + i, ?, ?, 'Event ' || i, 'event ' || i, 'teal', 8, 0,
				strftime('%Y-%m-%dT%H:%M', ? / 1000 + (i % 365) * 86400, 'unixepoch'),
				strftime('%Y-%m-%dT%H:%M', ? / 1000 + (i % 365) * 86400 + 3600, 'unixepoch'), 'UTC',
				? + (i % 365) * 86400000, ? + (i % 365) * 86400000 + 3600000,
				CASE WHEN i % 10 = 0 THEN 'daily' ELSE 'none' END, 1, 1, 0, 0 FROM n`,
			s.perCal, int64(owner), int64(owner), c.id, start.UnixMilli(), start.UnixMilli(), start.UnixMilli(),
			start.UnixMilli()); err != nil {
			tb.Fatal(err)
		}
		if !s.exceptions {
			continue
		}
		// Series i % 100 == 0 (they start on day i % 365 of 2026): the
		// occurrence of 5 November is deleted, that of 6 November moved
		// to the afternoon of 20 November.
		moved := time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)
		if _, err := db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 100 FROM n WHERE i < ? - 100)
			INSERT INTO a_calendar_exceptions (event_id, owner_id, calendar_id, occurrence, cancelled, title, start_local,
				end_local, tz, start_at, end_at, updated_at)
			SELECT ? * 100000 + i, ?, ?, '2026-11-05T08:00', 1, '', '', '', '', NULL, NULL, 0 FROM n
			UNION ALL SELECT ? * 100000 + i, ?, ?, '2026-11-06T08:00', 0, 'Moved ' || i, '2026-11-20T15:00',
				'2026-11-20T16:00', 'UTC', ?, ?, 0 FROM n`,
			s.perCal, int64(owner), int64(owner), c.id, int64(owner), int64(owner), c.id,
			moved.UnixMilli(), moved.Add(time.Hour).UnixMilli()); err != nil {
			tb.Fatal(err)
		}
	}
	h.Accounts[1] = addon.Account{ID: 1, Username: "user1"}
	a := New()
	if err := a.Start(ctx, h); err != nil {
		tb.Fatal(err)
	}
	return a.Handler(), db
}

// benchWindow serves the month view of the benches (42 days, limit 2 000)
// over and over.
func benchWindow(b *testing.B, s windowSeed, more bool) {
	api, _ := seedWindow(b, s)
	ctx := b.Context()
	target := "/occurrences?from=2026-11-01T00:00:00Z&to=2026-12-13T00:00:00Z&limit=2000"
	want := `"more":` + strconv.FormatBool(more)
	for b.Loop() {
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			b.Fatalf("window = %d %.200s", rec.Code, rec.Body)
		}
	}
}

// BenchmarkWindowTenSmall is the view of ten calendars of 500 events: what
// a person keeps (the contract estimates it under 10 ms). With one event in
// ten a daily series, the month holds 21 000 occurrences: the view stops
// at the limit.
func BenchmarkWindowTenSmall(b *testing.B) {
	benchWindow(b, windowSeed{cals: 10, perCal: 500}, true)
}

// BenchmarkWindowOneCalendar is the view of one calendar of 10 000 events:
// the case of 1.8.0, where each person had one.
func BenchmarkWindowOneCalendar(b *testing.B) {
	benchWindow(b, windowSeed{cals: 1, perCal: 10000}, true)
}

// TestWindowSameAnswer pins the answer of the window, byte for byte, on
// the data of the benches cut down (3 calendars of 400 events, with
// occurrences deleted and moved on their own), for several windows and
// limits: a change made for speed must not change what a person sees.
func TestWindowSameAnswer(t *testing.T) {
	api, db := seedWindow(t, windowSeed{cals: 3, perCal: 400, exceptions: true})
	// The ids of calendars are drawn at random: each is written as its
	// owner before the sum.
	var names []string
	rows, err := db.QueryContext(t.Context(), `SELECT id, owner_id FROM a_calendar_calendars`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id, owner int64
		if err := rows.Scan(&id, &owner); err != nil {
			t.Fatal(err)
		}
		names = append(names, strconv.FormatInt(id, 10), "calendar-of-"+strconv.FormatInt(owner, 10))
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatal(err)
	}
	ids := strings.NewReplacer(names...)
	for _, c := range []struct{ query, sum string }{
		{"from=2026-11-01T00:00:00Z&to=2026-12-13T00:00:00Z&limit=2000",
			"1355cba5fbd7a9b83990d2e54119f8f0d2399f517ee5ff8af70a8b523ba21883"},
		{"from=2026-11-01T00:00:00Z&to=2026-12-13T00:00:00Z&limit=137",
			"d430024d096874bbaef3b11d622bcb4e610550700996d0c10b618fa47d8f7460"},
		{"from=2026-11-04T08:30:00Z&to=2026-11-07T00:00:00Z&limit=2000",
			"95812a77b00c7418028da6e1471afcdc8ba309fcb0571f1c88f6c48942d358c7"},
		{"from=2026-11-20T15:30:00Z&to=2026-11-21T00:00:00Z&limit=2000",
			"8bbe664cbea78456076793e12fb7bcbd652e2fff62ef1f7a7cf9d3c5e92225d8"},
		{"from=2025-12-31T00:00:00Z&to=2026-01-02T12:00:00Z&limit=2000",
			"0ba13454b924ee513719a05ece25d5d9a171c696c30412572937d001b6eb0821"},
	} {
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/occurrences?"+c.query, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %.200s", c.query, rec.Code, rec.Body)
		}
		body := ids.Replace(rec.Body.String())
		sum := sha256.Sum256([]byte(body))
		if got := hex.EncodeToString(sum[:]); got != c.sum {
			t.Errorf("%s: sum %s, want %s (%d bytes, %d occurrences)", c.query, got, c.sum,
				len(body), strings.Count(body, `"title"`))
		}
	}
}

// TestWindowAllDayFirst: in the merge of the series, an occurrence over
// the whole day comes before a timed one that starts at the same moment,
// whatever their titles.
func TestWindowAllDayFirst(t *testing.T) {
	api, db := seedWindow(t, windowSeed{cals: 1, perCal: 1})
	day := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO a_calendar_events (id, owner_id, calendar_id, title, title_key,
			colour, text_bytes, all_day, start_local, end_local, tz, start_at, end_at, repeat, anchor_day, anchor_month,
			created_at, updated_at)
		SELECT 900001, 2, id, 'A timed', 'a timed', 'teal', 7, 0, '2026-11-02T00:00', '2026-11-02T01:00', 'UTC', ?, ?,
			'daily', 2, 11, 0, 0 FROM a_calendar_calendars
		UNION ALL SELECT 900002, 2, id, 'B all day', 'b all day', 'teal', 9, 1, '2026-11-02T00:00', '2026-11-03T00:00', 'UTC',
			?, ?, 'daily', 2, 11, 0, 0 FROM a_calendar_calendars`,
		day.UnixMilli(), day.Add(time.Hour).UnixMilli(), day.UnixMilli(), day.Add(24*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"/occurrences?from=2026-11-03T00:00:00Z&to=2026-11-05T00:00:00Z&limit=10", nil))
	b, a := strings.Index(rec.Body.String(), `"B all day"`), strings.Index(rec.Body.String(), `"A timed"`)
	if rec.Code != http.StatusOK || b < 0 || a < 0 || b > a {
		t.Fatalf("window = %d %.600s", rec.Code, rec.Body)
	}
}
