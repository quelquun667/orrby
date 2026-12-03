//go:build addontest

package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest/sample"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
)

const testToken = "test-session-token"

// prepareData creates the database of cfg with an account, a live session
// (cookie testToken) and the given addons marked added.
func prepareData(t *testing.T, cfg config.Config, added ...string) {
	t.Helper()
	ctx := t.Context()
	if err := config.PrepareDataDir(cfg.DataDir); err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if _, err := db.Migrate(ctx, database, filepath.Join(cfg.DataDir, "backups"), nil); err != nil {
		t.Fatal(err)
	}
	q := store.New(database)
	u, err := q.CreateUser(ctx, store.CreateUserParams{Username: "alex", Source: "local"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateSession(ctx, store.CreateSessionParams{
		UserID: u.ID, TokenHash: auth.HashSessionToken(testToken),
		ExpiresAt: time.Now().Add(time.Hour).Unix(), DeviceKey: "test",
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range added {
		if _, err := database.ExecContext(ctx, `INSERT INTO addons (id) VALUES (?)`, id); err != nil {
			t.Fatal(err)
		}
	}
}

// running is one Run of Orrby on a test listener.
type running struct {
	base string
	stop context.CancelFunc
	done chan error
	t    *testing.T
}

func startOrrby(t *testing.T, o Options) *running {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	r := &running{base: "http://" + ln.Addr().String(), stop: stop, done: make(chan error, 1), t: t}
	o.Listener = ln
	o.Logger = slog.New(slog.NewTextHandler(t.Output(), nil))
	o.Version = "test"
	go func() { r.done <- Run(ctx, o) }()
	t.Cleanup(r.shutdown)
	// Adapted (#337): the start is not what this test checks; a loaded
	// CI runner took more than 5 s (startupWait, as in shutdown_test.go).
	schedtest.EventuallyWithin(t, "Orrby to answer", startupWait, func() bool {
		status, _ := r.call(t, http.MethodGet, "/healthz", "")
		return status == http.StatusOK
	})
	return r
}

func (r *running) shutdown() {
	if r.stop == nil {
		return
	}
	r.stop()
	r.stop = nil
	if err := <-r.done; err != nil {
		r.t.Errorf("Run: %v", err)
	}
}

func (r *running) call(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, r.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", r.base)
	req.Header.Set("Cookie", "orrby_session="+testToken)
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func testConfig(t *testing.T) config.Config {
	dir := t.TempDir()
	cfg := config.Config{DataDir: filepath.Join(dir, "data"), MountsDir: filepath.Join(dir, "mnt"), HeavyJobs: 1}
	if err := os.Mkdir(cfg.MountsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// The sample addon marked added starts at boot, serves its route behind
// the session, shows in GET /auth/me, and its data survives a restart.
func TestSampleAddonStartsServesAndSurvivesARestart(t *testing.T) {
	cfg := testConfig(t)
	prepareData(t, cfg, sample.ID)

	first := startOrrby(t, Options{Config: cfg})
	if status, body := first.call(t, http.MethodPost, "/api/v1/addons/sample/items", `{"title":"Meeting notes"}`); status != http.StatusCreated {
		t.Fatalf("POST items: %d %s", status, body)
	}
	status, body := first.call(t, http.MethodGet, "/api/v1/auth/me", "")
	var me struct {
		Addons []struct{ ID, State string } `json:"addons"`
	}
	if err := json.Unmarshal([]byte(body), &me); status != http.StatusOK || err != nil {
		t.Fatalf("GET /auth/me: %d %s", status, body)
	}
	if len(me.Addons) != 1 || me.Addons[0].ID != sample.ID || me.Addons[0].State != "added" {
		t.Fatalf("GET /auth/me addons = %+v", me.Addons)
	}
	first.shutdown()

	second := startOrrby(t, Options{Config: cfg})
	status, body = second.call(t, http.MethodGet, "/api/v1/addons/sample/items", "")
	if status != http.StatusOK || !strings.Contains(body, "Meeting notes") {
		t.Fatalf("GET items after a restart: %d %s", status, body)
	}
	// Not added: 404, whatever the path.
	if status, body := second.call(t, http.MethodGet, "/api/v1/addons/other/items", ""); status != http.StatusNotFound ||
		!strings.Contains(body, "addon_not_found") {
		t.Fatalf("an addon that is not added: %d %s", status, body)
	}
}

// broken is an addon whose migrations fail or whose Start fails or panics.
type broken struct {
	id         string
	badSQL     bool
	startPanic bool
	startErr   bool
}

func (b *broken) Manifest() addon.Manifest {
	return addon.Manifest{ID: b.id, NameKey: "addon_x_name", DescriptionKey: "addon_x_description",
		Version: "0.1.0", Tables: []addon.Table{{Name: "a_" + b.id + "_items"}}}
}

func (b *broken) Migrations() fs.FS {
	sqlText := "-- +goose Up\nCREATE TABLE a_" + b.id + "_items (id INTEGER PRIMARY KEY);\n"
	if b.badSQL {
		sqlText += "INSERT INTO a_" + b.id + "_items (missing) VALUES (1);\n"
	}
	return fstest.MapFS{"00001_items.sql": {Data: []byte(sqlText)}}
}

func (b *broken) Start(context.Context, addon.Host) error {
	if b.startPanic {
		panic("boom")
	}
	if b.startErr {
		return errors.New("cannot start")
	}
	return nil
}

func (b *broken) Stop(context.Context) error { return nil }

// An addon whose migration fails, whose Start panics or returns an error is
// in error, with its reason in addons.last_error, and Orrby keeps serving
// files and the other addons.
func TestBrokenAddonsDoNotStopOrrby(t *testing.T) {
	cfg := testConfig(t)
	prepareData(t, cfg, "badsql", "panics", "fails", sample.ID)
	r := startOrrby(t, Options{Config: cfg, addons: []addon.Addon{
		&broken{id: "badsql", badSQL: true}, &broken{id: "panics", startPanic: true},
		&broken{id: "fails", startErr: true}, sample.New(),
	}})
	for _, id := range []string{"badsql", "panics", "fails"} {
		if status, body := r.call(t, http.MethodGet, "/api/v1/addons/"+id+"/x", ""); status != http.StatusServiceUnavailable ||
			!strings.Contains(body, "addon_in_error") {
			t.Errorf("%s: %d %s", id, status, body)
		}
	}
	if status, body := r.call(t, http.MethodGet, "/api/v1/addons/sample/items", ""); status != http.StatusOK {
		t.Errorf("sample next to broken addons: %d %s", status, body)
	}
	if status, body := r.call(t, http.MethodGet, "/api/v1/spaces", ""); status != http.StatusOK {
		t.Errorf("files with broken addons: %d %s", status, body)
	}
	r.shutdown()

	database, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	want := map[string]string{"badsql": "migrations:", "panics": "start: panic: boom", "fails": "start: cannot start"}
	for id, prefix := range want {
		var lastErr sql.NullString
		if err := database.QueryRowContext(t.Context(), `SELECT last_error FROM addons WHERE id = ?`, id).Scan(&lastErr); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(lastErr.String, prefix) {
			t.Errorf("%s: last_error = %q, want it to start with %q", id, lastErr.String, prefix)
		}
	}
	var sampleErr sql.NullString
	if err := database.QueryRowContext(t.Context(), `SELECT last_error FROM addons WHERE id = 'sample'`).Scan(&sampleErr); err != nil || sampleErr.Valid {
		t.Errorf("sample last_error = %v, %v", sampleErr, err)
	}
}

// counted is an addon that counts its Stops; flaky also starts a task that
// panics each time it runs.
type counted struct {
	id    string
	flaky bool
	stops atomic.Int32
}

func (c *counted) Manifest() addon.Manifest {
	return addon.Manifest{ID: c.id, NameKey: "addon_x_name", DescriptionKey: "addon_x_description", Version: "0.1.0"}
}

func (c *counted) Migrations() fs.FS { return nil }

func (c *counted) Start(_ context.Context, h addon.Host) error {
	if c.flaky {
		h.Go("explodes", func(context.Context) { panic("task boom") })
	}
	return nil
}

func (c *counted) Stop(context.Context) error { c.stops.Add(1); return nil }

// An addon whose task panics three times is in error (503) while Orrby keeps
// serving, through the real scheduler of Run; at shutdown Orrby stops the
// addons that still run, once each, and not the one already in error again.
func TestPanickingTaskPutsTheAddonInErrorAndShutdownStopsTheOthers(t *testing.T) {
	cfg := testConfig(t)
	prepareData(t, cfg, "flaky", "steady")
	flaky, steady := &counted{id: "flaky", flaky: true}, &counted{id: "steady"}
	r := startOrrby(t, Options{Config: cfg, addons: []addon.Addon{flaky, steady}})

	deadline := time.Now().Add(20 * time.Second)
	for {
		status, body := r.call(t, http.MethodGet, "/api/v1/addons/flaky/x", "")
		if status == http.StatusServiceUnavailable && strings.Contains(body, "addon_in_error") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("flaky never went in error: %d %s", status, body)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if status, body := r.call(t, http.MethodGet, "/api/v1/spaces", ""); status != http.StatusOK {
		t.Errorf("files with an addon in error: %d %s", status, body)
	}
	if steady.stops.Load() != 0 {
		t.Error("steady stopped before the shutdown")
	}
	r.shutdown()
	if steady.stops.Load() != 1 || flaky.stops.Load() != 1 {
		t.Errorf("Stops after the shutdown: steady %d, flaky %d, want 1 and 1", steady.stops.Load(), flaky.stops.Load())
	}
}
