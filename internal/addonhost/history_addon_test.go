package addonhost

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/history"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// historyEnv is adminEnv with a secret store (the version ids are sealed
// with a key derived from it) and the storage kept at hand.
type historyEnv struct {
	*adminEnv
	st *storage.Local
}

func newHistoryEnv(t *testing.T) *historyEnv { return newHistoryEnvWith(t, history.New()) }

// newHistoryEnvWith is newHistoryEnv with the given components registered.
func newHistoryEnvWith(t *testing.T, comps ...addon.Addon) *historyEnv {
	t.Helper()
	e := &adminEnv{t: t, db: testDB(t), backups: t.TempDir(), logs: &syncBuffer{}}
	vault, err := secrets.Open(t.Context(), e.db, nil, filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	sched := scheduler.New(scheduler.Options{OnTooManyPanics: func(owner string) { e.reg.TooManyPanics(owner) }})
	e.reg = New(Options{DB: e.db, Logger: slog.New(slog.NewTextHandler(e.logs, nil)), Addons: comps,
		Scheduler: sched, Secrets: vault, StartTimeout: 2 * time.Second, BackupDir: e.backups, DrainTimeout: time.Second})
	t.Cleanup(func() {
		e.reg.Stop()
		_ = sched.Stop(context.Background())
	})
	st, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := api.NewServer(api.Options{
		Logger: slog.New(slog.DiscardHandler), DB: e.db, MountsDir: t.TempDir(),
		PasswordParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, Storage: st,
		UploadDir: t.TempDir(), Addons: e.reg, Secrets: vault,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.reg.Boot(t.Context(), srv); err != nil {
		t.Fatal(err)
	}
	e.h = srv.Handler(fstest.MapFS{"200.html": {Data: []byte("<!doctype html>")}})
	rec := e.do(http.MethodPost, "/api/v1/setup", `{"admin":{"username":"admin","password":"owner-pass-first-1"},
		"audience":"personal","storage":{"mode":"managed","backend":"local","mounts":[]}}`, nil,
		"X-Setup-Code", srv.SetupCode())
	e.want(rec, http.StatusCreated)
	e.admin = rec.Result().Cookies()
	e.want(e.do(http.MethodPost, "/api/v1/admin/users",
		`{"username":"sam","password":"user-password-1","isAdmin":false}`, e.admin), http.StatusCreated)
	rec = e.do(http.MethodPost, "/api/v1/auth/login", `{"username":"sam","password":"user-password-1","remember":false}`, nil)
	e.want(rec, http.StatusOK)
	e.user = rec.Result().Cookies()
	return &historyEnv{adminEnv: e, st: st}
}

// object stores a new object and returns its key.
func (e *historyEnv) object() string {
	e.t.Helper()
	k := uuid.NewString()
	if _, err := e.st.Put(e.t.Context(), k, strings.NewReader("data")); err != nil {
		e.t.Fatal(err)
	}
	return k
}

func (e *historyEnv) stored(k string) bool {
	e.t.Helper()
	_, err := e.st.Stat(e.t.Context(), k)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		e.t.Fatalf("stat %s: %v", k, err)
	}
	return err == nil
}

func (e *historyEnv) n(query string, args ...any) int { return count(e.t, e.db, query, args...) }

// historyOf answers a route of the component.
func (e *historyEnv) historyOf(method, path, body string, who []*http.Cookie) (int, map[string]any) {
	rec := e.do(method, "/api/v1/addons/history"+path, body, who)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func codeOf(body map[string]any) string {
	if e, ok := body["error"].(map[string]any); ok {
		c, _ := e["code"].(string)
		return c
	}
	return ""
}

// The component through the real core and registry: added, its routes and
// their refusals, a mounted space, removed keeping the data, added again,
// erased (the objects kept only for the history go, and nothing else), and
// erased again.
func TestHistoryAddonThroughTheCore(t *testing.T) {
	e := newHistoryEnv(t)
	ctx := t.Context()
	k1 := e.object()
	e.exec(`INSERT INTO spaces (id, name, type) VALUES (300, 'Team', 'managed')`)
	e.exec(`INSERT INTO spaces (id, name, type, root_path) VALUES (400, 'Disk', 'mounted', '/srv/disk')`)
	e.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key)
		VALUES ('11111111-1111-4111-8111-111111111111', 300, NULL, 'plan.txt', 0, 4, ?)`, k1)
	e.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
		VALUES (300, NULL, 'user', (SELECT id FROM users WHERE username = 'sam'), 'read')`)
	const f1 = "11111111-1111-4111-8111-111111111111"

	// Not added: no route, nothing recorded.
	if code, _ := e.historyOf(http.MethodGet, "/usage", "", e.admin); code != http.StatusNotFound {
		t.Fatalf("usage before the add: %d, want 404", code)
	}
	mustApply(t, e.reg, Change{ID: history.ID})
	if n := e.n(`SELECT count(*) FROM history_spaces WHERE space_id = 300 AND recording = 1`); n != 1 {
		t.Fatalf("space 300 recording rows = %d after the add, want 1", n)
	}
	if n := e.n(`SELECT retention_seconds FROM history_settings`); n != 30*86400 {
		t.Fatalf("retention kept = %d s, want the default 30 days", n)
	}
	// A new content: the old one is an old version, kept by the history only.
	k2 := e.object()
	e.exec(`UPDATE nodes SET object_key = ? WHERE id = ?`, k2, f1)
	if n := e.n(`SELECT count(*) FROM history_blobs WHERE object_key = ?`, k1); n != 1 {
		t.Fatalf("history_blobs rows of the old content = %d, want 1", n)
	}

	now := strconv.FormatInt(time.Now().Unix(), 10)
	code, body := e.historyOf(http.MethodGet, "/nodes/"+f1+"/versions", "", e.user)
	if code != http.StatusOK || len(body["versions"].([]any)) != 2 {
		t.Fatalf("versions: %d %v, want 200 with 2 versions", code, body)
	}
	code, body = e.historyOf(http.MethodGet, "/spaces/300/children?at="+now, "", e.user)
	if code != http.StatusOK || len(body["items"].([]any)) != 1 {
		t.Fatalf("children of the root: %d %v, want 200 with plan.txt", code, body)
	}
	for _, c := range []struct {
		name, path string
		who        []*http.Cookie
		status     int
		code       string
	}{
		{"at missing", "/spaces/300/children", e.user, 422, "validation"},
		{"at zero, before the 404 of an unknown node", "/nodes/22222222-2222-4222-8222-222222222222/children?at=0", e.user, 422, "validation"},
		{"a node id that is not one", "/nodes/nope/children?at=" + now, e.user, 422, "validation"},
		{"an unknown space", "/spaces/999/children?at=" + now, e.user, 404, "not_found"},
		{"a file is not a folder", "/nodes/" + f1 + "/children?at=" + now, e.user, 404, "not_found"},
		{"before the floor", "/spaces/300/children?at=1000", e.user, 422, "before_floor"},
		{"a mounted space", "/spaces/400/children?at=" + now, e.admin, 409, "history_unavailable"},
		{"a mounted space out of reach: 404 before 409", "/spaces/400/children?at=" + now, e.user, 404, "not_found"},
		{"activity of a mounted space", "/spaces/400/activity", e.admin, 409, "history_unavailable"},
		{"a version id of nothing", "/nodes/" + f1 + "/versions/forged/content", e.user, 404, "not_found"},
	} {
		code, body := e.historyOf(http.MethodGet, c.path, "", c.who)
		if code != c.status || codeOf(body) != c.code {
			t.Errorf("%s: got %d %q, want %d %q (%v)", c.name, code, codeOf(body), c.status, c.code, body)
		}
	}
	code, body = e.historyOf(http.MethodPost, "/count", `{"nodeIds":["`+f1+`"]}`, e.admin)
	if code != http.StatusOK || body["versions"] != float64(1) {
		t.Fatalf("count: %d %v, want 1 version", code, body)
	}

	// The removal dialog counts the old versions.
	imp, err := e.reg.Impact(ctx, history.ID)
	if err != nil {
		t.Fatal(err)
	}
	var versions int64 = -1
	for _, c := range imp.Counts {
		if c.LabelKey == "addon_history_impact_versions" {
			versions = c.Count
		}
	}
	if versions != 1 {
		t.Fatalf("impact counts %+v, want 1 old version", imp.Counts)
	}

	// Removed keeping the data: nothing records, what is kept stays.
	mustApply(t, e.reg, Change{ID: history.ID, Remove: true})
	if n := e.n(`SELECT count(*) FROM history_spaces WHERE recording = 1`); n != 0 {
		t.Fatalf("%d spaces still recording after the removal", n)
	}
	if code, _ := e.historyOf(http.MethodGet, "/usage", "", e.admin); code != http.StatusNotFound {
		t.Fatalf("usage once removed: %d, want 404", code)
	}
	if !e.stored(k1) || e.n(`SELECT count(*) FROM history_blobs`) != 1 {
		t.Fatal("the old version is gone after a removal that keeps the data")
	}
	// Added again: recording again, the old version still listed.
	mustApply(t, e.reg, Change{ID: history.ID})
	if n := e.n(`SELECT count(*) FROM history_spaces WHERE space_id = 300 AND recording = 1`); n != 1 {
		t.Fatalf("space 300 recording rows = %d once added again, want 1", n)
	}
	code, body = e.historyOf(http.MethodGet, "/nodes/"+f1+"/versions", "", e.user)
	if code != http.StatusOK || len(body["versions"].([]any)) != 2 {
		t.Fatalf("versions once added again: %d %v, want 2", code, body)
	}

	// Erased: the lines, the settings and the old content go; the file's
	// current content stays.
	mustApply(t, e.reg, Change{ID: history.ID, Remove: true, Erase: true})
	for _, table := range []string{"node_history", "history_blobs", "history_spaces", "history_settings"} {
		if n := e.n(`SELECT count(*) FROM ` + table); n != 0 {
			t.Errorf("%s has %d rows after the erase, want 0", table, n)
		}
	}
	if e.stored(k1) {
		t.Error("the old version kept only for the history is still stored after the erase")
	}
	if !e.stored(k2) {
		t.Error("the file's current content was deleted by the erase")
	}
	if n := e.n(`SELECT count(*) FROM addons WHERE id = ?`, history.ID); n != 0 {
		t.Errorf("the addons row is left after the erase")
	}
	// Erased again: nothing to erase.
	if _, err := e.reg.Apply(ctx, Plan{Changes: []Change{{ID: history.ID, Remove: true, Erase: true}}}); !errors.Is(err, ErrNoData) {
		t.Fatalf("erase again: %v, want ErrNoData", err)
	}
}

// The settings of the component through Administration: refused before it
// is added, checked, handed to the running component (the core keeps the
// retention), stored, and refused to a non-administrator.
func TestHistorySettingsThroughAdministration(t *testing.T) {
	e := newHistoryEnv(t)
	put := func(body string, who []*http.Cookie) *httptest.ResponseRecorder {
		return e.do(http.MethodPut, "/api/v1/admin/addons/history/settings", body, who)
	}
	e.wantError(put(`{"retentionDays":90}`, e.admin), http.StatusConflict, "addon_not_added")
	mustApply(t, e.reg, Change{ID: history.ID})
	e.wantError(put(`{"retentionDays":90}`, e.user), http.StatusForbidden, "forbidden")
	e.wantError(put(`[1]`, e.admin), http.StatusBadRequest, "bad_request")
	rec := put(`{"retentionDays":0,"unquotedMaxBytes":5}`, e.admin)
	e.wantError(rec, http.StatusUnprocessableEntity, "validation")
	if !strings.Contains(rec.Body.String(), `"retentionDays":"addon_history_settings_retention_range"`) ||
		!strings.Contains(rec.Body.String(), `"unquotedMaxBytes":"addon_history_settings_cap_range"`) {
		t.Fatalf("422 without its fields: %s", rec.Body)
	}
	if n := e.n(`SELECT retention_seconds FROM history_settings`); n != 30*86400 {
		t.Fatalf("a refused save changed the retention to %d s", n)
	}
	e.want(put(`{"retentionDays":90, "unquotedMaxBytes":2000000000}`, e.admin), http.StatusOK)
	if n := e.n(`SELECT retention_seconds FROM history_settings`); n != 90*86400 {
		t.Fatalf("retention kept = %d s, want 90 days", n)
	}
	rec = e.do(http.MethodGet, "/api/v1/admin/addons/history/settings", "", e.admin)
	e.want(rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"settings":{"retentionDays":90,"unquotedMaxBytes":2000000000}`) {
		t.Fatalf("GET settings: %s", rec.Body)
	}
	// Added again after a removal: the stored settings come back.
	mustApply(t, e.reg, Change{ID: history.ID, Remove: true})
	mustApply(t, e.reg, Change{ID: history.ID})
	if n := e.n(`SELECT retention_seconds FROM history_settings`); n != 90*86400 {
		t.Fatalf("retention once added again = %d s, want the stored 90 days", n)
	}
	e.wantError(e.do(http.MethodGet, "/api/v1/admin/addons/nope/settings", "", e.admin), http.StatusNotFound, "addon_not_found")
}

// An erase whose hook fails drops nothing, and erasing again finishes it.
func TestEraseHookFailureStopsTheErase(t *testing.T) {
	e := newHistoryEnv(t)
	mustApply(t, e.reg, Change{ID: history.ID})
	failing := errors.New("disk on fire")
	m := addon.Manifest{ID: history.ID, Erase: func(context.Context, addon.Host) error { return failing }}
	e.reg.mu.Lock()
	err := e.reg.eraseLocked(t.Context(), e.reg.byID[history.ID], m)
	e.reg.mu.Unlock()
	if !errors.Is(err, failing) {
		t.Fatalf("eraseLocked with a failing hook: %v, want the hook's error", err)
	}
	if n := e.n(`SELECT count(*) FROM addons WHERE id = ?`, history.ID); n != 1 {
		t.Fatal("the addons row was dropped although the hook failed")
	}
	if n := e.n(`SELECT count(*) FROM history_settings`); n != 1 {
		t.Fatal("the settings were erased although the hook failed")
	}
	mustApply(t, e.reg, Change{ID: history.ID, Remove: true, Erase: true})
	if n := e.n(`SELECT count(*) FROM history_settings`) + e.n(`SELECT count(*) FROM addons WHERE id = ?`, history.ID); n != 0 {
		t.Fatal("erasing again left the settings or the row")
	}
}
