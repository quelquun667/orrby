package notes

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
)

// The accounts of the tests: Alex and Camille are two members, Léo an
// administrator (who sees no more of the notes of others).
const (
	alex    addon.UserID = 1
	camille addon.UserID = 2
	leo     addon.UserID = 3
)

// queryCount counts the queries (QueryContext on a connection) of every
// database opened by open; the tests of this package do not run in
// parallel.
var queryCount atomic.Int64

var registerCounting sync.Once

// countingConn counts the queries that return rows.
type countingConn struct{ driver.Conn }

// failQuery, when set, may fail a query before it runs (an error in the
// middle of an export).
var failQuery atomic.Pointer[func(q string) error]

func (c countingConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	queryCount.Add(1)
	if f := failQuery.Load(); f != nil {
		if err := (*f)(q); err != nil {
			return nil, err
		}
	}
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

func (c countingConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}

func (c countingConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, q)
}

func (c countingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

type countingDriver struct{ driver.Driver }

func (d countingDriver) Open(name string) (driver.Conn, error) {
	c, err := d.Driver.Open(name)
	if err != nil {
		return nil, err
	}
	return countingConn{c}, nil
}

var dbSeq atomic.Int64

// open returns a database with a users table (Alex, Camille, Léo) and the
// Notes migrations applied in their own goose version table, as the
// registry does it.
func open(t *testing.T) *sql.DB {
	t.Helper()
	registerCounting.Do(func() {
		plain, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		sql.Register("sqlite-counting", countingDriver{plain.Driver()})
		_ = plain.Close()
	})
	db, err := sql.Open("sqlite-counting", "file:notes"+strconv.FormatInt(dbSeq.Add(1), 10)+
		"?mode=memory&cache=shared&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	migrate(t, db)
	return db
}

// migrate gives db a users table (Alex, Camille, Léo) and applies the Notes
// migrations, up to version to when it is above 0.
func migrate(t *testing.T, db *sql.DB, to ...int64) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL);
		INSERT INTO users (username) VALUES ('alex'), ('camille'), ('leo')`); err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if len(to) > 0 {
		_, err = p.UpTo(t.Context(), to[0])
	} else {
		_, err = p.Up(t.Context())
	}
	if err != nil {
		t.Fatal(err)
	}
}

// env is a started Notes addon on a fake Host.
type env struct {
	t   *testing.T
	a   *Addon
	h   *addontest.Host
	db  *sql.DB
	api http.Handler
}

// newEnv starts Notes with three accounts and three nodes: "doc" (a file)
// and "dir" (a folder) that Alex and Camille may read, "secret" that only
// Alex may read.
func newEnv(t *testing.T) *env {
	t.Helper()
	return envOn(t, open(t))
}

// envOn is newEnv on the database db, with the Notes migrations applied.
func envOn(t *testing.T, db *sql.DB) *env {
	t.Helper()
	h := &addontest.Host{
		AddonID:  ID,
		Database: db,
		Accounts: map[addon.UserID]addon.Account{
			alex:    {ID: alex, Username: "alex", Language: "fr"},
			camille: {ID: camille, Username: "camille", Language: "fr"},
			leo:     {ID: leo, Username: "leo", IsAdmin: true, Language: "en"},
		},
		Files: map[string]addon.Node{
			"dir":    {ID: "dir", SpaceID: 1, Name: "Projets", IsDir: true},
			"doc":    {ID: "doc", SpaceID: 1, ParentID: "dir", Name: "plan.txt"},
			"secret": {ID: "secret", SpaceID: 1, Name: "secret.txt"},
		},
		Levels: map[addon.UserID]map[string]access.Level{
			alex:    {"dir": access.Read, "doc": access.Read, "secret": access.Read},
			camille: {"dir": access.Read, "doc": access.Read},
			leo:     {"dir": access.Read, "doc": access.Read},
		},
		Clock: time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC),
	}
	a := New()
	if err := a.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Stop(context.Background()) })
	return &env{t: t, a: a, h: h, db: db, api: a.Handler()}
}

// tick moves the clock forward by one second.
func (e *env) tick() { e.h.Clock = e.h.Clock.Add(time.Second) }

// do sends a request as who and returns the answer.
func (e *env) do(who addon.UserID, method, target, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	e.h.CallerID = who
	req := httptest.NewRequestWithContext(e.t.Context(), method, target, strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.api.ServeHTTP(rec, req)
	return rec
}

// must sends a request and fails the test unless it answers want; it
// decodes the JSON answer into out when out is not nil.
func (e *env) must(who addon.UserID, method, target, body string, want int, out any) {
	e.t.Helper()
	rec := e.do(who, method, target, body)
	if rec.Code != want {
		e.t.Fatalf("%s %s as %d = %d %s, want %d", method, target, who, rec.Code, rec.Body, want)
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%s %s: %v in %s", method, target, err, rec.Body)
		}
	}
}

// apiNote is a note as the API returns it.
type apiNote struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	Body       *string `json:"body"`
	Excerpt    *string `json:"excerpt"`
	NotebookID *int64  `json:"notebookId"`
	TagIDs     []int64 `json:"tagIds"`
	Pinned     bool    `json:"pinned"`
	Created    string  `json:"created"`
	Updated    string  `json:"updated"`
	// LinkedFolders is only in the list.
	LinkedFolders *[]struct {
		NodeID  string `json:"nodeId"`
		Name    string `json:"name"`
		Path    string `json:"path"`
		Trashed bool   `json:"trashed"`
	} `json:"linkedFolders"`
}

type apiList struct {
	Notes      []apiNote `json:"notes"`
	NextCursor *string   `json:"nextCursor"`
}

type apiLabel struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Notes int64  `json:"notes"`
}

// note creates a note as who and returns it.
func (e *env) note(who addon.UserID, body string) apiNote {
	e.t.Helper()
	var n apiNote
	e.must(who, http.MethodPost, "/notes", body, http.StatusCreated, &n)
	return n
}

// label creates a notebook or tag as who and returns its id.
func (e *env) label(who addon.UserID, kind, name string) int64 {
	e.t.Helper()
	var l apiLabel
	e.must(who, http.MethodPost, "/"+kind, `{"name":`+strconv.Quote(name)+`}`, http.StatusCreated, &l)
	return l.ID
}

// ids returns the ids of a list of notes.
func ids(notes []apiNote) []string {
	out := make([]string, len(notes))
	for i, n := range notes {
		out[i] = n.ID
	}
	return out
}

// countRows counts with a query.
func (e *env) countRows(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRowContext(e.t.Context(), query, args...).Scan(&n); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
	return n
}
