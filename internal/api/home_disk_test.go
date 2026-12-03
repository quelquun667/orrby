package api

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

func TestHomeDiskShown(t *testing.T) {
	for _, c := range []struct {
		admin, quota, setting, want bool
	}{
		{false, false, false, true},
		{false, false, true, true},
		{false, true, false, false}, // a quota account sees its quota only
		{false, true, true, true},
		{true, false, false, true},
		{true, true, false, true}, // an admin always sees the disk
		{true, false, true, true},
		{true, true, true, true},
	} {
		if got := homeDiskShown(c.admin, c.quota, c.setting); got != c.want {
			t.Errorf("homeDiskShown(admin %v, quota %v, setting %v) = %v, want %v", c.admin, c.quota, c.setting, got, c.want)
		}
	}
}

func adminSettingsOK(t *testing.T, rec *httptest.ResponseRecorder, want bool) {
	t.Helper()
	wantStatus(t, rec, http.StatusOK)
	if got := decodeAs[adminSettingsJSON](t, rec); got.HomeDiskForQuotaUsers != want {
		t.Errorf("homeDiskForQuotaUsers = %v, want %v", got.HomeDiskForQuotaUsers, want)
	}
}

func TestAdminSettingsRoutes(t *testing.T) {
	f := newFilesTest(t)
	const path = "/api/v1/admin/settings"
	on := map[string]any{"homeDiskForQuotaUsers": true}

	wantStatus(t, f.do(http.MethodGet, path, nil), http.StatusUnauthorized)
	wantStatus(t, f.do(http.MethodPatch, path, on), http.StatusUnauthorized)
	wantStatus(t, f.do(http.MethodGet, path, nil, withCookie(f.alexC)), http.StatusForbidden)
	wantStatus(t, f.do(http.MethodPatch, path, on, withCookie(f.alexC)), http.StatusForbidden)
	// The same cross-site guard as every other change.
	wantStatus(t, f.do(http.MethodPatch, path, on, withCookie(f.adminC), withHeader("Origin", "https://elsewhere.example")),
		http.StatusForbidden)

	adminSettingsOK(t, f.do(http.MethodGet, path, nil, withCookie(f.adminC)), false)
	adminSettingsOK(t, f.do(http.MethodPatch, path, map[string]any{}, withCookie(f.adminC)), false)
	if n := f.count(`SELECT count(*) FROM settings WHERE key = ?`, settingHomeDiskForQuotaUsers); n != 0 {
		t.Errorf("an empty PATCH wrote the setting")
	}

	for _, c := range []struct{ body, bad string }{
		{`{"homeDiskForQuotaUsers": "true"}`, "homeDiskForQuotaUsers"},
		{`{"homeDiskForQuotaUsers": null}`, "homeDiskForQuotaUsers"},
		{`{"homeDiskForQuotaUsers": 1}`, "homeDiskForQuotaUsers"},
		{`{"homeDiskForQuotaUsers": true, "other": true}`, "other"},
	} {
		rec := f.do(http.MethodPatch, path, c.body, withCookie(f.adminC))
		wantStatus(t, rec, http.StatusUnprocessableEntity)
		e := decodeAs[errorBody](t, rec).Error
		if e.Code != "validation" || e.Fields[c.bad] != "invalid" || len(e.Fields) != 1 {
			t.Errorf("%s: error = %+v, want validation on %s", c.body, e, c.bad)
		}
	}
	for _, body := range []string{`null`, `[]`, `"x"`, `{`} {
		wantStatus(t, f.do(http.MethodPatch, path, body, withCookie(f.adminC)), http.StatusBadRequest)
	}
	adminSettingsOK(t, f.do(http.MethodGet, path, nil, withCookie(f.adminC)), false)

	adminSettingsOK(t, f.do(http.MethodPatch, path, on, withCookie(f.adminC)), true)
	adminSettingsOK(t, f.do(http.MethodPatch, path, map[string]any{}, withCookie(f.adminC)), true)
	adminSettingsOK(t, f.do(http.MethodGet, path, nil, withCookie(f.adminC)), true)

	// Kept in the database: a new server on it reads it back.
	srv, err := NewServer(Options{
		Logger: f.srv.logger, DB: f.db, MountsDir: f.mounts, PasswordParams: f.srv.params,
		Storage: f.srv.storage, UploadDir: f.srv.uploadDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.srv, f.h = srv, srv.Handler(testFrontend)
	adminSettingsOK(t, f.do(http.MethodGet, path, nil, withCookie(f.adminC)), true)
	adminSettingsOK(t, f.do(http.MethodPatch, path, map[string]any{"homeDiskForQuotaUsers": false}, withCookie(f.adminC)), false)
	if v := f.count(`SELECT count(*) FROM settings WHERE key = ? AND value = 'false'`, settingHomeDiskForQuotaUsers); v != 1 {
		t.Errorf("setting not stored as \"false\"")
	}
}

// homeDiskOf is the disk alex or the admin gets on the home page.
func homeDiskOf(t *testing.T, f *filesTest, c *http.Cookie) *diskJSON {
	t.Helper()
	return decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home?recent=0", nil, withCookie(c))).Disk
}

// A quota account sees the disk only with the setting on; an admin always.
// The clock stands still: a change shows at once, never through the memo.
func TestHomeDiskForQuotaAccounts(t *testing.T) {
	f := newFilesTest(t)
	now := time.Now()
	f.srv.now = func() time.Time { return now }
	f.srv.diskStats = func(string) (uint64, uint64, error) { return 100 * gib, 30 * gib, nil }
	if f.srv.dataDir == "" {
		f.srv.dataDir = t.TempDir()
	}
	if homeDiskOf(t, f, f.alexC) == nil {
		t.Fatal("no quota: no disk")
	}
	f.exec(`UPDATE users SET quota_bytes = 1000 WHERE id = ?`, f.alex.ID)
	if d := homeDiskOf(t, f, f.alexC); d != nil {
		t.Errorf("quota account: disk = %+v, want null", d)
	}
	f.exec(`UPDATE users SET quota_bytes = 1000 WHERE id = ?`, f.admin.ID)
	if homeDiskOf(t, f, f.adminC) == nil {
		t.Errorf("admin with a quota: no disk")
	}
	setting := func(on bool) {
		t.Helper()
		adminSettingsOK(t, f.do(http.MethodPatch, "/api/v1/admin/settings",
			map[string]any{"homeDiskForQuotaUsers": on}, withCookie(f.adminC)), on)
	}
	setting(true)
	if d := homeDiskOf(t, f, f.alexC); d == nil || *d != (diskJSON{TotalBytes: 100 * gib, FreeBytes: 30 * gib}) {
		t.Errorf("setting on: disk = %+v", d)
	}
	setting(false)
	if d := homeDiskOf(t, f, f.alexC); d != nil {
		t.Errorf("setting off again: disk = %+v, want null", d)
	}
	f.exec(`UPDATE users SET quota_bytes = NULL WHERE id = ?`, f.alex.ID)
	if homeDiskOf(t, f, f.alexC) == nil {
		t.Errorf("quota removed: no disk")
	}
}

// A new quota shows at once, the clock standing still.
func TestHomeMemoQuotaChange(t *testing.T) {
	f := newFilesTest(t)
	now := time.Now()
	f.srv.now = func() time.Time { return now }
	quotaOf := func() *int64 {
		t.Helper()
		return decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home?recent=0", nil, withCookie(f.alexC))).Usage.QuotaBytes
	}
	for _, q := range []int64{1000, 2000} {
		f.exec(`UPDATE users SET quota_bytes = ? WHERE id = ?`, q, f.alex.ID)
		if got := quotaOf(); got == nil || *got != q {
			t.Errorf("quota = %v, want %d", got, q)
		}
	}
}

// A deleted user's answers leave the memo: the next user given the same id
// does not get them.
func TestHomeMemoForgetsDeletedUser(t *testing.T) {
	f := newFilesTest(t)
	now := time.Now()
	f.srv.now = func() time.Time { return now }
	bobID := f.createUser(f.adminC, "bob", false)
	var space int64
	if err := f.db.QueryRowContext(t.Context(), `SELECT id FROM spaces WHERE owner_id = ?`, bobID).Scan(&space); err != nil {
		t.Fatal(err)
	}
	f.addFile("bobs", space, "", "bob.txt", "b")
	bobC := sessionCookieOf(t, f.login("bob", userPassword, false))
	if names := recentNames(decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home", nil, withCookie(bobC))).Recent); names != "bob.txt" {
		t.Fatalf("bob's recent = %s", names)
	}
	wantStatus(t, f.do(http.MethodDelete, userPath(bobID), nil, withCookie(f.adminC)), http.StatusNoContent)
	f.srv.homeMemo.mu.Lock()
	for k := range f.srv.homeMemo.m {
		if k.user == bobID {
			t.Errorf("the memo still holds %+v", k)
		}
	}
	f.srv.homeMemo.mu.Unlock()

	carlID := f.createUser(f.adminC, "carl", false)
	if carlID != bobID {
		t.Logf("carl got id %d, bob had %d: no reuse to check", carlID, bobID)
		return
	}
	carlC := sessionCookieOf(t, f.login("carl", userPassword, false))
	if names := recentNames(decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home", nil, withCookie(carlC))).Recent); names != "" {
		t.Errorf("carl (bob's old id) sees %s", names)
	}
}

// gateDB holds every query named name until gate is closed or the query's
// context is done.
type gateDB struct {
	store.DBTX
	name  string
	gate  chan struct{}
	calls atomic.Int32
}

func (d *gateDB) hold(ctx context.Context, query string) error {
	if queryName(query) != d.name {
		return nil
	}
	d.calls.Add(1)
	select {
	case <-d.gate:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *gateDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if err := d.hold(ctx, query); err != nil {
		return nil, err
	}
	return d.DBTX.QueryContext(ctx, query, args...)
}

// within runs fn and reports whether it returned within d.
func within(t *testing.T, d time.Duration, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Errorf("%s: still waiting after %v", what, d)
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: never happened", what)
		}
	}
}

// homeLeaving asks for the home page and leaves after wait.
func homeLeaving(f *filesTest, c *http.Cookie, target string, wait time.Duration) int {
	ctx, cancel := context.WithTimeout(f.t.Context(), wait)
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	r.AddCookie(c)
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, r)
	return rec.Code
}

// A database that hangs: callers leave on their own context, one key runs
// one computation however long it takes, and the computation itself gives
// up after the server's timeout.
func TestHomeSlowDatabase(t *testing.T) {
	f := newFilesTest(t)
	db := &gateDB{DBTX: f.db, name: "ListSpaces", gate: make(chan struct{})}
	t.Cleanup(func() {
		close(db.gate)
		waitFor(t, "every computation done", func() bool {
			f.srv.homeMemo.mu.Lock()
			defer f.srv.homeMemo.mu.Unlock()
			for _, e := range f.srv.homeMemo.m {
				if !e.finished() {
					return false
				}
			}
			return true
		})
	})
	f.srv.q = store.New(db)
	now := time.Now()
	f.srv.now = func() time.Time { return now }

	within(t, time.Second, "a caller that leaves", func() { homeLeaving(f, f.alexC, "/api/v1/home", 20*time.Millisecond) })
	waitFor(t, "the computation started", func() bool { return db.calls.Load() == 1 })
	now = now.Add(3 * homeMemoTTL) // still under way, past the memo's time
	within(t, time.Second, "a second caller that leaves", func() { homeLeaving(f, f.alexC, "/api/v1/home", 20*time.Millisecond) })
	if n := db.calls.Load(); n != 1 {
		t.Errorf("%d computations of one key under way, want 1", n)
	}

	f.srv.homeTimeout = 50 * time.Millisecond
	within(t, 2*time.Second, "a computation past the timeout", func() {
		if code := homeLeaving(f, f.alexC, "/api/v1/home?recent=1", time.Minute); code != http.StatusInternalServerError {
			t.Errorf("status = %d, want 500", code)
		}
	})
}

// A statfs that hangs: the home page answers without the disk, and the
// next calls join the statfs under way instead of starting their own.
func TestHomeSlowStatfs(t *testing.T) {
	f := newFilesTest(t)
	release := make(chan struct{})
	var calls atomic.Int32
	f.srv.diskStats = func(string) (uint64, uint64, error) {
		calls.Add(1)
		<-release
		return 100 * gib, 30 * gib, nil
	}
	if f.srv.dataDir == "" {
		f.srv.dataDir = t.TempDir()
	}
	f.srv.diskTimeout = 50 * time.Millisecond
	now := time.Now()
	f.srv.now = func() time.Time { return now }
	for range 2 {
		var d *diskJSON
		within(t, 2*time.Second, "home with statfs hung", func() { d = homeDiskOf(t, f, f.adminC) })
		if d != nil {
			t.Errorf("disk = %+v, want null", d)
		}
		now = now.Add(homeMemoTTL) // a new computation, not the memo
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("%d statfs started, want 1 (the hung one joined)", n)
	}
	close(release)
	waitFor(t, "statfs done", func() bool {
		f.srv.diskProbe.mu.Lock()
		defer f.srv.diskProbe.mu.Unlock()
		return f.srv.diskProbe.call == nil
	})
	now = now.Add(homeMemoTTL)
	if d := homeDiskOf(t, f, f.adminC); d == nil {
		t.Errorf("statfs answering again: no disk")
	}
}
