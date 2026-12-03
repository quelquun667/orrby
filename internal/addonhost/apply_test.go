package addonhost

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/scheduler"
)

// applyRegistry is a booted registry whose copies go to backups.
func applyRegistry(t *testing.T, database *sql.DB, backups string, drain time.Duration, addons ...addon.Addon) *Registry {
	t.Helper()
	var reg *Registry
	sched := scheduler.New(scheduler.Options{
		MinBackoff: time.Millisecond, MaxBackoff: time.Millisecond,
		OnTooManyPanics: func(owner string) { reg.TooManyPanics(owner) },
	})
	reg = New(Options{DB: database, Addons: addons, Scheduler: sched, StartTimeout: 2 * time.Second,
		BackupDir: backups, DrainTimeout: drain})
	t.Cleanup(func() {
		reg.Stop()
		_ = sched.Stop(context.Background())
	})
	if err := reg.Boot(t.Context(), fakeCore{}); err != nil {
		t.Fatal(err)
	}
	return reg
}

func mustApply(t *testing.T, reg *Registry, changes ...Change) Outcome {
	t.Helper()
	out, err := reg.Apply(t.Context(), Plan{Changes: changes})
	if err != nil {
		t.Fatalf("apply %+v: %v", changes, err)
	}
	return out
}

func addonRow(t *testing.T, database *sql.DB, id string) string {
	t.Helper()
	var state string
	err := database.QueryRowContext(t.Context(), `SELECT state FROM addons WHERE id = ?`, id).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func count(t *testing.T, database *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := database.QueryRowContext(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func backups(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, "orrby-before-addons-*.db"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// Add, remove keeping the data, add again: the rows are back. Removing
// marks the row removed and leaves the tables; nothing to do changes
// nothing.
func TestApplyAddRemoveKeepAddAgain(t *testing.T) {
	database := testDB(t)
	dir := t.TempDir()
	f := &fake{id: "items", migrations: items("items", "")}
	reg := applyRegistry(t, database, dir, time.Second, f)

	out := mustApply(t, reg, Change{ID: "items"})
	if out.Backup == "" || len(out.Results) != 1 || !out.Results[0].Changed || out.Results[0].State != api.AddonRunning {
		t.Fatalf("add: %+v", out)
	}
	if _, state := reg.Route("items"); state != api.AddonRunning || addonRow(t, database, "items") != "added" {
		t.Fatalf("after add: route %v, row %q", state, addonRow(t, database, "items"))
	}
	if _, err := database.ExecContext(t.Context(), `INSERT INTO a_items_items (id) VALUES (7)`); err != nil {
		t.Fatal(err)
	}

	out = mustApply(t, reg, Change{ID: "items", Remove: true})
	if out.Backup != "" || out.Results[0].State != api.AddonAbsent {
		t.Fatalf("remove: %+v (a removal keeping the data takes no copy)", out)
	}
	if _, state := reg.Route("items"); state != api.AddonAbsent || f.stopped.Load() != 1 {
		t.Fatalf("after remove: route %v, stopped %d", state, f.stopped.Load())
	}
	if addonRow(t, database, "items") != "removed" || !tableExists(t, database, "a_items_items") {
		t.Fatal("a removal keeping the data must keep the table and mark the row removed")
	}
	out = mustApply(t, reg, Change{ID: "items", Remove: true})
	if out.Results[0].Changed {
		t.Fatalf("removing a removed addon changed something: %+v", out)
	}

	mustApply(t, reg, Change{ID: "items"})
	if n := count(t, database, `SELECT count(*) FROM a_items_items WHERE id = 7`); n != 1 || f.started.Load() != 2 {
		t.Fatalf("added again: rows %d, started %d", n, f.started.Load())
	}
	out = mustApply(t, reg, Change{ID: "items"})
	if out.Results[0].Changed || out.Backup != "" || f.started.Load() != 2 {
		t.Fatalf("adding an added addon changed something: %+v", out)
	}
}

// Erasing drops the addon's tables (shadow tables of its virtual table and
// goose's version table included), its links, its secrets and its row, once
// the database is copied: the copy still has the data.
func TestApplyEraseCopiesThenDropsEverything(t *testing.T) {
	database := testDB(t)
	dir := t.TempDir()
	extra := "CREATE VIRTUAL TABLE a_no_fts USING fts5(title);\nCREATE INDEX a_no_items_id ON a_no_items (id);\n"
	no := &tabled{fake: &fake{id: "no", migrations: items("no", extra)},
		tables: []addon.Table{{Name: "a_no_items"}, {Name: "a_no_fts", Module: "fts5"}}}
	notes := &fake{id: "notes", migrations: items("notes", "")}
	reg := applyRegistry(t, database, dir, time.Second, no, notes)
	mustApply(t, reg, Change{ID: "no"}, Change{ID: "notes"})
	ctx := t.Context()
	for _, q := range []string{
		`INSERT INTO a_no_items (id) VALUES (1)`,
		`INSERT INTO a_no_fts (title) VALUES ('hello')`,
		`INSERT INTO a_notes_items (id) VALUES (1)`,
		`INSERT INTO node_links (addon_id, object_id, space_id, node_gone_at) VALUES ('no', '1', 1, 1), ('notes', '1', 1, 1)`,
		`INSERT INTO secrets (name, value) VALUES ('addon.no.key', x'00'), ('addon.notes.key', x'00'), ('addon.nox', x'00')`,
	} {
		if _, err := database.ExecContext(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	before := backups(t, dir)

	out := mustApply(t, reg, Change{ID: "no", Remove: true, Erase: true})
	if out.Backup == "" || len(backups(t, dir)) != len(before)+1 || !out.Results[0].Changed {
		t.Fatalf("erase: %+v, copies before %v after %v", out, before, backups(t, dir))
	}
	if n := count(t, database, `SELECT count(*) FROM sqlite_master WHERE substr(name, 1, 5) = 'a_no_'`); n != 0 {
		t.Fatalf("%d a_no_ objects left", n)
	}
	if addonRow(t, database, "no") != "" || no.stopped.Load() != 1 {
		t.Fatalf("row %q, stopped %d", addonRow(t, database, "no"), no.stopped.Load())
	}
	if n := count(t, database, `SELECT count(*) FROM node_links WHERE addon_id = 'no'`); n != 0 {
		t.Fatalf("%d links of the erased addon left", n)
	}
	if n := count(t, database, `SELECT count(*) FROM secrets WHERE name = 'addon.no.key'`); n != 0 {
		t.Fatal("the erased addon's secret is left")
	}
	// The other addon, whose id starts with the same letters, is untouched.
	if !tableExists(t, database, "a_notes_items") || !tableExists(t, database, "a_notes_goose_db_version") {
		t.Fatal("erasing no dropped a table of notes")
	}
	if count(t, database, `SELECT count(*) FROM node_links WHERE addon_id = 'notes'`) != 1 ||
		count(t, database, `SELECT count(*) FROM secrets WHERE name IN ('addon.notes.key', 'addon.nox')`) != 2 {
		t.Fatal("erasing no deleted a link or a secret that is not its own")
	}
	if _, state := reg.Route("notes"); state != api.AddonRunning || addonRow(t, database, "notes") != "added" {
		t.Fatalf("notes after erasing no: %v %q", state, addonRow(t, database, "notes"))
	}

	// The copy has the data that was erased.
	cp, err := db.Open(out.Backup)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cp.Close() }()
	if n := count(t, cp, `SELECT count(*) FROM a_no_items`); n != 1 {
		t.Fatalf("the copy has %d rows", n)
	}

	// Added again after an erase: migrated from scratch, empty.
	mustApply(t, reg, Change{ID: "no"})
	if n := count(t, database, `SELECT count(*) FROM a_no_items`); n != 0 {
		t.Fatalf("%d rows after an erase", n)
	}
}

// tabled is a fake whose manifest lists the given tables.
type tabled struct {
	*fake
	tables []addon.Table
}

func (f *tabled) Manifest() addon.Manifest {
	m := f.fake.Manifest()
	m.Tables = f.tables
	return m
}

// An addon whose id is a prefix of another's ("no" and "notes", tables
// a_no_ and a_notes_) erases only its own: with LIKE 'a_no_%' the other's
// tables would match, since "_" is a wildcard.
func TestApplyEraseOfAPrefixIDLeavesTheOther(t *testing.T) {
	database := testDB(t)
	no := &fake{id: "no", migrations: items("no", "")}
	notes := &fake{id: "notes", migrations: items("notes", "")}
	reg := applyRegistry(t, database, t.TempDir(), time.Second, no, notes)
	mustApply(t, reg, Change{ID: "notes"}, Change{ID: "no"})
	mustApply(t, reg, Change{ID: "no", Remove: true, Erase: true})
	if tableExists(t, database, "a_no_items") || !tableExists(t, database, "a_notes_items") {
		t.Fatalf("a_no_items %v, a_notes_items %v",
			tableExists(t, database, "a_no_items"), tableExists(t, database, "a_notes_items"))
	}
	// And the other way round.
	mustApply(t, reg, Change{ID: "no"})
	mustApply(t, reg, Change{ID: "notes", Remove: true, Erase: true})
	if !tableExists(t, database, "a_no_items") || tableExists(t, database, "a_notes_items") {
		t.Fatal("erasing notes touched no")
	}
}

// A table named with the addon's prefix that its manifest does not own makes
// the erase refused before anything changes: no copy, the addon still runs,
// every table is there.
func TestApplyEraseRefusesAnUnknownTable(t *testing.T) {
	database := testDB(t)
	dir := t.TempDir()
	f := &fake{id: "items", migrations: items("items", "")}
	reg := applyRegistry(t, database, dir, time.Second, f)
	mustApply(t, reg, Change{ID: "items"})
	if _, err := database.ExecContext(t.Context(), `CREATE TABLE a_items_extra (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	copies := len(backups(t, dir))

	_, err := reg.Apply(t.Context(), Plan{Changes: []Change{{ID: "items", Remove: true, Erase: true}}})
	if !errors.Is(err, ErrUnknownTables) {
		t.Fatalf("erase with an unknown table: %v", err)
	}
	if !tableExists(t, database, "a_items_extra") || !tableExists(t, database, "a_items_items") {
		t.Fatal("a refused erase dropped a table")
	}
	if _, state := reg.Route("items"); state != api.AddonRunning || f.stopped.Load() != 0 || addonRow(t, database, "items") != "added" {
		t.Fatalf("a refused erase changed the addon: %v, stopped %d", state, f.stopped.Load())
	}
	if len(backups(t, dir)) != copies {
		t.Fatal("a refused erase took a copy")
	}
}

// An erase is refused when the database cannot be copied, and nothing is
// dropped.
func TestApplyEraseNeedsTheCopy(t *testing.T) {
	database := testDB(t)
	f := &fake{id: "items", migrations: items("items", "")}
	dir := t.TempDir()
	reg := applyRegistry(t, database, dir, time.Second, f)
	mustApply(t, reg, Change{ID: "items"})
	// A file where the backups directory should be: no copy can be made.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Apply(t.Context(), Plan{Changes: []Change{{ID: "items", Remove: true, Erase: true}}}); err == nil {
		t.Fatal("erase without a copy went through")
	}
	if !tableExists(t, database, "a_items_items") || addonRow(t, database, "items") != "added" {
		t.Fatal("an erase without a copy changed something")
	}
}

// Two applies at the same time: the second gets ErrBusy at once.
func TestApplyTwoAtOnce(t *testing.T) {
	database := testDB(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	slow := &fake{id: "slow", start: func(context.Context, addon.Host) error {
		close(entered)
		<-release
		return nil
	}}
	other := &fake{id: "other"}
	reg := applyRegistry(t, database, t.TempDir(), time.Second, slow, other)

	first := make(chan error, 1)
	go func() {
		_, err := reg.Apply(context.Background(), Plan{Changes: []Change{{ID: "slow"}}})
		first <- err
	}()
	<-entered
	second := make(chan error, 1)
	go func() {
		_, err := reg.Apply(context.Background(), Plan{Changes: []Change{{ID: "other"}}})
		second <- err
	}()
	select {
	case err := <-second:
		if !errors.Is(err, ErrBusy) {
			t.Errorf("second apply: %v, want ErrBusy", err)
		}
	case <-time.After(time.Second):
		t.Error("the second apply waited instead of answering ErrBusy")
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if other.started.Load() != 0 {
		t.Fatal("the busy apply started its addon")
	}
	// Once the first is done, the next one goes through.
	mustApply(t, reg, Change{ID: "other"})
}

// blocking is an addon whose route blocks until released.
type blocking struct {
	*fake
	inflight atomic.Int32
	release  chan struct{}
	entered  chan struct{}
}

func (b *blocking) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		b.inflight.Add(1)
		defer b.inflight.Add(-1)
		b.entered <- struct{}{}
		<-b.release
		w.WriteHeader(http.StatusTeapot)
	})
}

// A removal lets the requests in flight finish before Stop, and new
// requests get 404 at once (run with -race).
func TestApplyRemoveWaitsForRequestsInFlight(t *testing.T) {
	database := testDB(t)
	b := &blocking{fake: &fake{id: "busy"}, release: make(chan struct{}), entered: make(chan struct{}, 8)}
	var inflightAtStop atomic.Int32
	inflightAtStop.Store(-1)
	b.onStop = func() { inflightAtStop.Store(b.inflight.Load()) }
	reg := applyRegistry(t, database, t.TempDir(), 10*time.Second, b)
	mustApply(t, reg, Change{ID: "busy"})
	h, _ := reg.Route("busy")
	run := reg.byID["busy"].cur.Load()

	const n = 4
	var wg sync.WaitGroup
	codes := make([]int, n)
	for i := range n {
		wg.Go(func() {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x", nil))
			codes[i] = rec.Code
		})
	}
	for range n {
		<-b.entered
	}
	removed := make(chan error, 1)
	go func() {
		_, err := reg.Apply(context.Background(), Plan{Changes: []Change{{ID: "busy", Remove: true}}})
		removed <- err
	}()
	// The route is gone at once for new requests, even through a handler
	// fetched before; the removal waits for the ones in flight.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, state := reg.Route("busy"); state == api.AddonAbsent {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the route still answers during the removal")
		}
		time.Sleep(time.Millisecond)
	}
	waitClosed(t, reg, "busy", run, h)
	select {
	case err := <-removed:
		t.Fatalf("the removal ended with requests in flight: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if b.stopped.Load() != 0 {
		t.Fatal("Stop ran with requests in flight")
	}
	close(b.release)
	wg.Wait()
	if err := <-removed; err != nil {
		t.Fatal(err)
	}
	for i, c := range codes {
		if c != http.StatusTeapot {
			t.Fatalf("request %d in flight got %d", i, c)
		}
	}
	if inflightAtStop.Load() != 0 || b.stopped.Load() != 1 {
		t.Fatalf("Stop ran with %d requests in flight (stopped %d)", inflightAtStop.Load(), b.stopped.Load())
	}
}

// waitClosed waits until the removal closed the addon's gate, then checks
// that a request through h, fetched before the removal, gets 404
// addon_not_found without reaching the addon.
func waitClosed(t *testing.T, reg *Registry, id string, run *running, h http.Handler) {
	t.Helper()
	waitGateClosed(t, run)
	if _, state := reg.Route(id); state != api.AddonAbsent {
		t.Fatalf("route state %v during the removal", state)
	}
	checkRefused(t, h)
}

// waitGateClosed waits, up to 5 s, until the addon's gate is closed.
func waitGateClosed(t *testing.T, run *running) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		run.gate.mu.Lock()
		closed := run.gate.closed
		run.gate.mu.Unlock()
		if closed {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the gate was never closed")
		}
		time.Sleep(time.Millisecond)
	}
}

// checkRefused checks that a request through h, a handler fetched before
// the addon was stopped, gets 404 addon_not_found without reaching the
// addon. A request that reaches it would wait for its release: it is waited
// for 5 s, then the test fails instead of hanging.
func checkRefused(t *testing.T, h http.Handler) {
	t.Helper()
	code := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x", nil))
		code <- rec.Code
	}()
	select {
	case c := <-code:
		if c != http.StatusNotFound {
			t.Fatalf("a request after the stop got %d", c)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a request after the stop reached the addon: its gate let it in")
	}
}

// A request that never ends does not hold the removal past the drain
// timeout: the addon is stopped anyway.
func TestApplyRemoveStopsAfterTheDrainTimeout(t *testing.T) {
	database := testDB(t)
	b := &blocking{fake: &fake{id: "stuck"}, release: make(chan struct{}), entered: make(chan struct{}, 1)}
	reg := applyRegistry(t, database, t.TempDir(), 100*time.Millisecond, b)
	mustApply(t, reg, Change{ID: "stuck"})
	h, _ := reg.Route("stuck")
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x", nil))
	}()
	<-b.entered
	start := time.Now()
	mustApply(t, reg, Change{ID: "stuck", Remove: true})
	if took := time.Since(start); took < 100*time.Millisecond || took > 5*time.Second || b.stopped.Load() != 1 {
		t.Fatalf("removal took %s, stopped %d", took, b.stopped.Load())
	}
	close(b.release)
	<-done
}

// Removing an addon puts the running addons that require it in error.
func TestApplyRemoveFailsTheDependents(t *testing.T) {
	database := testDB(t)
	base := &fake{id: "base"}
	dep := &fake{id: "dep", requires: []string{"base"}}
	reg := applyRegistry(t, database, t.TempDir(), time.Second, base, dep)
	out := mustApply(t, reg, Change{ID: "base"}, Change{ID: "dep"})
	if out.Results[1].State != api.AddonRunning {
		t.Fatalf("dep: %+v", out.Results[1])
	}
	mustApply(t, reg, Change{ID: "base", Remove: true})
	if _, state := reg.Route("dep"); state != api.AddonInError || dep.stopped.Load() != 1 {
		t.Fatalf("dep after removing base: %v, stopped %d", state, dep.stopped.Load())
	}
	if got := lastError(t, database, "dep"); got.String != "requires: base was removed" {
		t.Fatalf("last error %q", got.String)
	}
}

// Plans that make no sense are refused before anything changes, and Apply
// refuses to run before Boot and after Stop.
func TestApplyRefusals(t *testing.T) {
	database := testDB(t)
	f := &fake{id: "items", migrations: items("items", "")}
	reg := New(Options{DB: database, Addons: []addon.Addon{f}, Scheduler: scheduler.New(scheduler.Options{}),
		BackupDir: t.TempDir()})
	if _, err := reg.Apply(t.Context(), Plan{Changes: []Change{{ID: "items"}}}); !errors.Is(err, ErrNotReady) {
		t.Fatalf("before Boot: %v", err)
	}
	if err := reg.Boot(t.Context(), fakeCore{}); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]Plan{
		"empty":        {},
		"twice":        {Changes: []Change{{ID: "items"}, {ID: "items", Remove: true}}},
		"erase an add": {Changes: []Change{{ID: "items", Erase: true}}},
	} {
		if _, err := reg.Apply(t.Context(), p); !errors.Is(err, ErrInvalidPlan) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := reg.Apply(t.Context(), Plan{Changes: []Change{{ID: "items"}, {ID: "ghost"}}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
	if f.started.Load() != 0 || addonRow(t, database, "items") != "" {
		t.Fatal("a refused plan changed something")
	}
	reg.Stop()
	if _, err := reg.Apply(t.Context(), Plan{Changes: []Change{{ID: "items"}}}); !errors.Is(err, ErrNotReady) {
		t.Fatalf("after Stop: %v", err)
	}
}
