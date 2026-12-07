package addonhost

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/history"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
	"github.com/quelquun667/orrby/internal/secrets"
)

// testDB returns a migrated database.
func testDB(t *testing.T) *sql.DB {
	t.Helper()
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if _, err := db.Migrate(t.Context(), database, filepath.Join(dir, "backups"), nil); err != nil {
		t.Fatal(err)
	}
	return database
}

func markAdded(t *testing.T, database *sql.DB, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if _, err := database.ExecContext(t.Context(), `INSERT INTO addons (id) VALUES (?)`, id); err != nil {
			t.Fatal(err)
		}
	}
}

func lastError(t *testing.T, database *sql.DB, id string) sql.NullString {
	t.Helper()
	var s sql.NullString
	if err := database.QueryRowContext(t.Context(), `SELECT last_error FROM addons WHERE id = ?`, id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// fake is a configurable addon.
type fake struct {
	id         string
	requires   []string
	migrations fs.FS
	start      func(ctx context.Context, h addon.Host) error
	// onStop runs at the start of Stop (nil: nothing).
	onStop func()
	// erase is the manifest's Erase hook (nil: none).
	erase   func(ctx context.Context, h addon.Host) error
	started atomic.Int32
	stopped atomic.Int32
	host    atomic.Pointer[addon.Host]
}

func (f *fake) Manifest() addon.Manifest {
	m := addon.Manifest{ID: f.id, NameKey: "addon_x_name", DescriptionKey: "addon_x_description",
		Version: "0.1.0", Requires: f.requires}
	if f.migrations != nil {
		m.Tables = []addon.Table{{Name: "a_" + f.id + "_items"}}
	}
	m.Erase = f.erase
	return m
}

func (f *fake) Migrations() fs.FS { return f.migrations }

func (f *fake) Start(ctx context.Context, h addon.Host) error {
	f.started.Add(1)
	f.host.Store(&h)
	if f.start != nil {
		return f.start(ctx, h)
	}
	return nil
}

func (f *fake) Stop(context.Context) error {
	if f.onStop != nil {
		f.onStop()
	}
	f.stopped.Add(1)
	return nil
}

// routed is a fake with an API.
type routed struct{ *fake }

func (routed) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
}

func items(id string, extra string) fs.FS {
	return fstest.MapFS{"00001_items.sql": {Data: []byte(
		"-- +goose Up\nCREATE TABLE a_" + id + "_items (id INTEGER PRIMARY KEY);\n" + extra +
			"-- +goose Down\nDROP TABLE a_" + id + "_items;\n")}}
}

func newRegistry(t *testing.T, database *sql.DB, addons ...addon.Addon) (*Registry, *scheduler.Scheduler) {
	t.Helper()
	return newRegistryWith(t, database, nil, addons...)
}

// newRegistryWith is newRegistry with a vault for the Host's secrets.
func newRegistryWith(t *testing.T, database *sql.DB, vault *secrets.Store, addons ...addon.Addon) (*Registry, *scheduler.Scheduler) {
	t.Helper()
	var reg *Registry
	sched := scheduler.New(scheduler.Options{
		MinBackoff: time.Millisecond, MaxBackoff: time.Millisecond,
		OnTooManyPanics: func(owner string) { reg.TooManyPanics(owner) },
	})
	reg = New(Options{DB: database, Addons: addons, Scheduler: sched, Secrets: vault, StartTimeout: 200 * time.Millisecond})
	t.Cleanup(func() {
		reg.Stop()
		_ = sched.Stop(context.Background())
	})
	return reg, sched
}

func tableExists(t *testing.T, database *sql.DB, name string) bool {
	t.Helper()
	var n int
	if err := database.QueryRowContext(t.Context(),
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// Boot migrates and starts the added addons only; an addon that fails is in
// error with its reason stored, and the others start anyway.
func TestBoot(t *testing.T) {
	database := testDB(t)
	ok := routed{&fake{id: "good", migrations: items("good", "")}}
	asleep := &fake{id: "asleep", migrations: items("asleep", "")}
	badSQL := &fake{id: "badsql", migrations: items("badsql", "INSERT INTO a_badsql_items (nope) VALUES (1);\n")}
	panics := &fake{id: "panics", start: func(context.Context, addon.Host) error { panic("boom") }}
	fails := &fake{id: "fails", start: func(context.Context, addon.Host) error { return errors.New("no way") }}
	release := make(chan struct{})
	blocks := &fake{id: "blocks", start: func(context.Context, addon.Host) error { <-release; return nil }}
	markAdded(t, database, "good", "badsql", "panics", "fails", "blocks", "unknown")
	// A previous error is cleared by a successful start.
	if _, err := database.ExecContext(t.Context(), `UPDATE addons SET last_error = 'old' WHERE id = 'good'`); err != nil {
		t.Fatal(err)
	}

	reg, _ := newRegistry(t, database, ok, asleep, badSQL, panics, fails, blocks)
	// Registered after the registry's cleanup, so it runs before it: Stop
	// waits for the Start that overran its time.
	t.Cleanup(func() { close(release) })
	if err := reg.Boot(t.Context(), nil); err != nil {
		t.Fatal(err)
	}

	if h, state := reg.Route("good"); state != api.AddonRunning || h == nil {
		t.Fatalf("good: %v %v", h, state)
	}
	if !tableExists(t, database, "a_good_items") || !tableExists(t, database, "a_good_goose_db_version") {
		t.Fatal("good: its table or its goose version table is missing")
	}
	if tableExists(t, database, "a_asleep_items") || asleep.started.Load() != 0 {
		t.Fatal("an addon that is not added was migrated or started")
	}
	if _, state := reg.Route("asleep"); state != api.AddonAbsent {
		t.Fatalf("asleep: %v", state)
	}
	if lastError(t, database, "good").Valid {
		t.Fatal("good: last_error not cleared")
	}
	want := map[string]string{
		"badsql": "migrations: ", "panics": "start: panic: boom", "fails": "start: no way",
		"blocks": "start: did not return within",
	}
	for id, prefix := range want {
		if _, state := reg.Route(id); state != api.AddonInError {
			t.Errorf("%s: state %v", id, state)
		}
		if got := lastError(t, database, id); !strings.HasPrefix(got.String, prefix) {
			t.Errorf("%s: last_error %q, want %q...", id, got.String, prefix)
		}
	}
	if badSQL.started.Load() != 0 {
		t.Error("badsql started despite its failed migration")
	}
	if panics.stopped.Load() != 1 || fails.stopped.Load() != 1 {
		t.Error("an addon whose Start failed was not stopped")
	}
	added := reg.Added()
	if len(added) != 5 || added[0].ID != "good" || added[0].InError || len(added[0].Menu) != 0 || !added[1].InError {
		t.Errorf("Added = %+v", added)
	}
}

// A schema newer than the build's migrations is refused.
func TestBootRefusesANewerAddonSchema(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "good")
	if _, err := database.ExecContext(t.Context(), `CREATE TABLE a_good_goose_db_version (
		id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL, is_applied INTEGER NOT NULL,
		tstamp TIMESTAMP DEFAULT (datetime('now')));
		INSERT INTO a_good_goose_db_version (version_id, is_applied) VALUES (0, 1), (7, 1);`); err != nil {
		t.Fatal(err)
	}
	good := &fake{id: "good", migrations: items("good", "")}
	reg, _ := newRegistry(t, database, good)
	if err := reg.Boot(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if _, state := reg.Route("good"); state != api.AddonInError || good.started.Load() != 0 {
		t.Fatalf("state %v, started %d", state, good.started.Load())
	}
	if got := lastError(t, database, "good"); !strings.Contains(got.String, "newer") {
		t.Fatalf("last_error %q", got.String)
	}
}

// Three panics of a task put the addon in error and unmount it; its Host
// then refuses work. The core's tasks are not affected.
func TestTooManyPanics(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "flaky")
	flaky := routed{&fake{id: "flaky", start: func(_ context.Context, h addon.Host) error {
		h.Go("explodes", func(context.Context) { panic("task boom") })
		return nil
	}}}
	reg, sched := newRegistry(t, database, flaky)
	core := sched.Group("core")
	var coreRuns atomic.Int32
	if err := core.Every("core task", 0, time.Millisecond, func(context.Context) { coreRuns.Add(1) }); err != nil {
		t.Fatal(err)
	}
	if err := reg.Boot(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	schedtest.Eventually(t, "the addon in error", func() bool {
		_, state := reg.Route("flaky")
		return state == api.AddonInError
	})
	if h, _ := reg.Route("flaky"); h != nil {
		t.Fatal("an addon in error keeps its handler")
	}
	schedtest.Eventually(t, "the addon stopped", func() bool { return flaky.stopped.Load() == 1 })
	if got := lastError(t, database, "flaky"); got.String != "tasks: too many panics" {
		t.Fatalf("last_error %q", got.String)
	}
	h := *flaky.host.Load()
	if _, err := h.LastChange(t.Context()); !errors.Is(err, addon.ErrStopped) {
		t.Fatalf("Host after the error: %v", err)
	}
	before := coreRuns.Load()
	schedtest.Eventually(t, "the core's task to keep running", func() bool { return coreRuns.Load() > before })
	// The core's owner never touches an addon, even one named "core".
	reg.TooManyPanics("core")
}

// Stop stops the running addons and unmounts them.
func TestStop(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "good")
	good := &fake{id: "good"}
	reg, _ := newRegistry(t, database, good)
	if err := reg.Boot(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	reg.Stop()
	if _, state := reg.Route("good"); state != api.AddonAbsent || good.stopped.Load() != 1 {
		t.Fatalf("after Stop: %v, stopped %d", state, good.stopped.Load())
	}
}

// fakeCore answers NodeLevel from a table, and AddonAllowed (#78) from
// closed (an account and the addons it may no longer use) or err.
type fakeCore struct {
	levels map[int64]map[string]access.Level
	closed map[int64]map[string]bool
	err    error
}

func (c fakeCore) AddonAllowed(_ context.Context, user int64, id string) (bool, error) {
	if c.err != nil {
		return false, c.err
	}
	return !c.closed[user][id], nil
}

func (c fakeCore) NodeLevel(_ context.Context, user int64, node string) (store.Node, access.Level, bool, error) {
	l, ok := c.levels[user][node]
	if !ok {
		return store.Node{}, access.None, false, nil
	}
	return store.Node{ID: node, Name: node + ".txt"}, l, true, nil
}

func (fakeCore) OpenNode(context.Context, store.Node) (io.ReadSeekCloser, error) {
	return nil, errors.New("not here")
}

func (fakeCore) SameOrigin(*http.Request) bool { return false }

func startedHost(t *testing.T, database *sql.DB, core Core) (*Registry, addon.Host) {
	t.Helper()
	markAdded(t, database, "probe")
	probe := &fake{id: "probe"}
	reg, _ := newRegistry(t, database, probe)
	if err := reg.Boot(t.Context(), core); err != nil {
		t.Fatal(err)
	}
	return reg, *probe.host.Load()
}

// Can and Nodes().Get follow the core's access rules: a node viewer may not
// see is false or ErrNotFound, never an error that tells it exists.
func TestHostAccess(t *testing.T) {
	database := testDB(t)
	core := fakeCore{levels: map[int64]map[string]access.Level{1: {"doc": access.Read}}}
	reg, h := startedHost(t, database, core)
	ctx := t.Context()
	for _, c := range []struct {
		user   addon.UserID
		node   string
		action access.Action
		want   bool
	}{
		{1, "doc", access.View, true},
		{1, "doc", access.Modify, false},
		{2, "doc", access.View, false},
		{1, "nope", access.View, false},
	} {
		got, err := h.Can(ctx, c.user, c.node, c.action)
		if err != nil || got != c.want {
			t.Errorf("Can(%d, %s, %v) = %v, %v", c.user, c.node, c.action, got, err)
		}
	}
	if n, err := h.Nodes().Get(ctx, 1, "doc"); err != nil || n.Name != "doc.txt" {
		t.Errorf("Get: %+v %v", n, err)
	}
	if _, err := h.Nodes().Get(ctx, 2, "doc"); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("Get without access: %v", err)
	}
	if _, err := h.Account(ctx, 42); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("Account of nobody: %v", err)
	}
	// An administrator's account read during a request made with their API
	// token is not an administrator's (#276).
	if _, err := database.ExecContext(ctx, `INSERT INTO users (id, username, is_admin) VALUES (9, 'boss', 1)`); err != nil {
		t.Fatal(err)
	}
	if a, err := h.Account(ctx, 9); err != nil || !a.IsAdmin {
		t.Errorf("Account of an administrator: %+v %v", a, err)
	}
	tokenCtx := api.ContextWithAPIToken(ctx, store.User{ID: 9, Username: "boss", IsAdmin: true})
	// The version history reads the account again by its id: the host marks
	// a token request of that account for it, and only that account.
	var ch coreHistory
	if !history.AdminDropped(ch.as(tokenCtx, 9), 9) || history.AdminDropped(ch.as(tokenCtx, 8), 8) || history.AdminDropped(ch.as(ctx, 9), 9) {
		t.Error("coreHistory.as: the token's own account only must lose the administrator source")
	}
	if a, err := h.Account(tokenCtx, 9); err != nil || a.IsAdmin {
		t.Errorf("Account of an administrator with a token: %+v %v, want no administrator flag", a, err)
	}
	reg.Stop()
	if _, err := h.Can(ctx, 1, "doc", access.View); !errors.Is(err, addon.ErrStopped) {
		t.Errorf("Can after Stop: %v", err)
	}
}

// The change feed: kinds of the contract, pages by cursor, and
// ErrCursorExpired once changes after the cursor were purged or for a
// cursor past the newest change.
func TestHostChanges(t *testing.T) {
	database := testDB(t)
	_, h := startedHost(t, database, fakeCore{})
	ctx := t.Context()
	exec := func(q string) {
		t.Helper()
		if _, err := database.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if last, err := h.LastChange(ctx); err != nil || last != 0 {
		t.Fatalf("empty feed: %d %v", last, err)
	}
	if got, err := h.Changes(ctx, 0, 10); err != nil || len(got) != 0 {
		t.Fatalf("empty feed: %v %v", got, err)
	}
	exec(`INSERT INTO node_changes (node_id, space_id, kind) VALUES
		('a', 1, 'create'), ('a', 1, 'content'), ('a', 1, 'move'),
		('a', 1, 'trash'), ('a', 1, 'restore'), ('a', 1, 'delete')`)
	all, err := h.Changes(ctx, 0, 100)
	if err != nil || len(all) != 6 {
		t.Fatalf("Changes: %v %v", all, err)
	}
	kinds := []addon.ChangeKind{addon.ChangeCreated, addon.ChangeContent, addon.ChangeMoved,
		addon.ChangeTrashed, addon.ChangeRestored, addon.ChangeDeleted}
	for i, c := range all {
		if c.Kind != kinds[i] || c.Seq != int64(i+1) || c.NodeID != "a" {
			t.Errorf("change %d: %+v", i, c)
		}
	}
	page, err := h.Changes(ctx, 2, 2)
	if err != nil || len(page) != 2 || page[0].Seq != 3 || page[1].Seq != 4 {
		t.Fatalf("page after 2: %+v %v", page, err)
	}
	if _, err := h.Changes(ctx, 7, 10); !errors.Is(err, addon.ErrCursorExpired) {
		t.Fatalf("a cursor past the newest change: %v", err)
	}

	// The first three are purged: a cursor at 3 still reads on, one at 2
	// missed a change.
	exec(`DELETE FROM node_changes WHERE seq <= 3`)
	if got, err := h.Changes(ctx, 3, 10); err != nil || len(got) != 3 {
		t.Fatalf("cursor at the purge line: %v %v", got, err)
	}
	if _, err := h.Changes(ctx, 2, 10); !errors.Is(err, addon.ErrCursorExpired) {
		t.Fatalf("cursor behind the purge: %v", err)
	}
	// Everything purged: the newest is still known.
	exec(`DELETE FROM node_changes`)
	if last, err := h.LastChange(ctx); err != nil || last != 6 {
		t.Fatalf("LastChange after a full purge: %d %v", last, err)
	}
	if got, err := h.Changes(ctx, 6, 10); err != nil || len(got) != 0 {
		t.Fatalf("up to date after a full purge: %v %v", got, err)
	}
	if _, err := h.Changes(ctx, 5, 10); !errors.Is(err, addon.ErrCursorExpired) {
		t.Fatalf("behind a full purge: %v", err)
	}
}

// The core's owner never touches an addon, even one whose id is "core".
func TestTooManyPanicsOfTheCoreLeavesAnAddonCoreAlone(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "core")
	core := &fake{id: "core"}
	reg, _ := newRegistry(t, database, core)
	if err := reg.Boot(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	reg.TooManyPanics("core")
	if _, state := reg.Route("core"); state != api.AddonRunning || core.stopped.Load() != 0 {
		t.Fatalf("addon core after the core's panics: %v, stopped %d", state, core.stopped.Load())
	}
	reg.TooManyPanics("addon:core")
	if _, state := reg.Route("core"); state != api.AddonInError {
		t.Fatalf("addon core after its own panics: %v", state)
	}
}

// The registry keeps the menu entries of a manifest that open a page of
// the addon itself, even when Validate was never run on it.
func TestMenuOfKeepsTheAddonsOwnPages(t *testing.T) {
	m := addon.Manifest{ID: "notes", Menu: []addon.MenuEntry{
		{ID: "notes", LabelKey: "addon_notes_menu", Path: "/a/notes", Icon: "notebook-pen"},
		{ID: "admin", LabelKey: "addon_notes_admin", Path: "/admin", Icon: "shield"},
		{ID: "other", LabelKey: "addon_notes_other", Path: "/a/notesx", Icon: "x"},
		{ID: "up", LabelKey: "addon_notes_up", Path: "/a/notes/../../admin", Icon: "x"},
	}}
	got := menuOf(m)
	if len(got) != 1 || got[0] != (api.AddonMenuEntry{ID: "notes", LabelKey: "addon_notes_menu", Path: "/a/notes", Icon: "notebook-pen"}) {
		t.Errorf("menuOf = %+v, want only the /a/notes entry", got)
	}
	if got := menuOf(addon.Manifest{ID: "videopreviews"}); got == nil || len(got) != 0 {
		t.Errorf("menuOf without a menu = %#v, want an empty list", got)
	}
}
