package api

import (
	"encoding/json"
	"net/http"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/quelquun667/orrby/internal/update"
)

type fakeUpdates struct {
	wakes, rechecks atomic.Int32
	checking        atomic.Bool
}

func (f *fakeUpdates) Wake()          { f.wakes.Add(1) }
func (f *fakeUpdates) Recheck()       { f.rechecks.Add(1); f.checking.Store(true) }
func (f *fakeUpdates) Checking() bool { return f.checking.Load() }

const keptRelease = `{"latest":"1.2.0","checkedAt":"2026-12-04T08:00:00Z","attemptAt":"2026-12-04T09:00:00Z","error":"status","status":500}`

func decodeMap(t *testing.T, rec interface{ Bytes() []byte }) map[string]any {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal(rec.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func (e *testEnv) aboutUpdates(admin *http.Cookie) map[string]any {
	e.t.Helper()
	rec := e.do(http.MethodGet, "/api/v1/admin/about", nil, withCookie(admin))
	wantStatus(e.t, rec, http.StatusOK)
	u, ok := decodeMap(e.t, rec.Body)["updates"].(map[string]any)
	if !ok {
		e.t.Fatalf("no updates in %s", rec.Body.String())
	}
	return u
}

// meUpdate is GET /auth/me's update, nil when the key is absent.
func (e *testEnv) meUpdate(c *http.Cookie) any {
	e.t.Helper()
	rec := e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(c))
	wantStatus(e.t, rec, http.StatusOK)
	got := decodeMap(e.t, rec.Body)
	if _, ok := got["user"]; !ok {
		e.t.Fatalf("not a /auth/me answer: %v", got)
	}
	return got["update"]
}

func TestUpdatesOnlyAdministratorsSeeThem(t *testing.T) {
	fake := &fakeUpdates{}
	e := newEnv(t, func(o *Options) {
		o.Version = "1.1.0"
		o.Updates = fake
		o.Install = "docker"
	})
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	alex := sessionCookieOf(t, e.login("alex", userPassword, false))

	// Never asked yet: pending, and no notice.
	u := e.aboutUpdates(admin)
	if u["state"] != update.StatePending || u["enabled"] != true || u["latest"] != "" || u["checkedAt"] != nil {
		t.Fatalf("before any request: %v", u)
	}
	if got := e.meUpdate(admin); got != nil {
		t.Fatalf("admin notice before any request: %v", got)
	}

	e.exec(`INSERT INTO settings (key, value) VALUES (?, ?)`, update.SettingState, keptRelease)
	u = e.aboutUpdates(admin)
	want := map[string]any{
		"enabled": true, "checking": false, "state": update.StateAvailable,
		"current": "1.1.0", "latest": "1.2.0",
		"releaseUrl": "https://github.com/quelquun667/orrby/releases/tag/v1.2.0",
		"checkedAt":  "2026-12-04T08:00:00Z", "attemptAt": "2026-12-04T09:00:00Z",
		"error": "status", "errorStatus": float64(500),
		"install": "docker", "arch": runtime.GOARCH,
	}
	for k, v := range want {
		if u[k] != v {
			t.Errorf("updates.%s = %v, want %v", k, u[k], v)
		}
	}
	if len(u) != len(want) {
		t.Errorf("updates = %v, want exactly the keys of %v", u, want)
	}
	got, ok := e.meUpdate(admin).(map[string]any)
	if !ok || got["latest"] != "1.2.0" || got["current"] != "1.1.0" {
		t.Fatalf("admin's /auth/me update = %v", e.meUpdate(admin))
	}

	// Anyone else sees nothing: no field on /auth/me, 403 on the rest.
	if got := e.meUpdate(alex); got != nil {
		t.Fatalf("a non-administrator's /auth/me has update = %v", got)
	}
	wantError(t, e.do(http.MethodGet, "/api/v1/admin/about", nil, withCookie(alex)), http.StatusForbidden, "forbidden")
	wantError(t, e.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"updateCheck": false}, withCookie(alex)),
		http.StatusForbidden, "forbidden")
	if e.count(`SELECT COUNT(*) FROM settings WHERE key = ?`, update.SettingEnabled) != 0 {
		t.Fatal("a non-administrator changed the switch")
	}
}

func TestUpdatesSwitch(t *testing.T) {
	fake := &fakeUpdates{}
	e := newEnv(t, func(o *Options) {
		o.Version = "1.1.0"
		o.Updates = fake
	})
	admin := e.setupAdmin()
	e.exec(`INSERT INTO settings (key, value) VALUES (?, ?)`, update.SettingState, keptRelease)
	const path = "/api/v1/admin/settings"

	rec := e.do(http.MethodGet, path, nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if decodeMap(t, rec.Body)["updateCheck"] != true {
		t.Fatalf("the check is not on by default: %s", rec.Body.String())
	}

	// Off: the notice goes, the page says off and shows nothing kept.
	rec = e.do(http.MethodPatch, path, map[string]any{"updateCheck": false}, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if decodeMap(t, rec.Body)["updateCheck"] != false {
		t.Fatalf("PATCH answer %s", rec.Body.String())
	}
	if fake.wakes.Load() != 1 || fake.rechecks.Load() != 0 {
		t.Fatalf("turned off: %d wakes, %d rechecks; want 1, 0", fake.wakes.Load(), fake.rechecks.Load())
	}
	if got := e.meUpdate(admin); got != nil {
		t.Fatalf("notice with the check off: %v", got)
	}
	u := e.aboutUpdates(admin)
	if u["state"] != update.StateOff || u["enabled"] != false || u["latest"] != "" || u["releaseUrl"] != "" || u["error"] != "" {
		t.Fatalf("off: %v", u)
	}
	if e.count(`SELECT COUNT(*) FROM audit_log WHERE target_kind = 'setting' AND target_id = ?`, update.SettingEnabled) != 1 {
		t.Error("the switch was not written to the audit log")
	}

	// Saving off again changes nothing.
	wantStatus(t, e.do(http.MethodPatch, path, map[string]any{"updateCheck": false}, withCookie(admin)), http.StatusOK)
	if fake.wakes.Load() != 1 {
		t.Errorf("off saved twice woke the checker %d times", fake.wakes.Load())
	}

	// Back on: the checker asks at once, and the page says it is checking.
	wantStatus(t, e.do(http.MethodPatch, path, map[string]any{"updateCheck": true}, withCookie(admin)), http.StatusOK)
	if fake.rechecks.Load() != 1 {
		t.Fatalf("turned back on: %d rechecks, want 1", fake.rechecks.Load())
	}
	if u := e.aboutUpdates(admin); u["checking"] != true || u["state"] != update.StateAvailable {
		t.Fatalf("back on: %v", u)
	}
	if e.meUpdate(admin) == nil {
		t.Fatal("no notice once back on")
	}

	for _, bad := range []any{nil, "false", 0} {
		rec := e.do(http.MethodPatch, path, map[string]any{"updateCheck": bad}, withCookie(admin))
		wantStatus(t, rec, http.StatusUnprocessableEntity)
	}
}

// A build that is not a release shows the latest release, never a notice.
func TestUpdatesUnreleasedBuild(t *testing.T) {
	for _, version := range []string{"dev", "9e8dbb0", "v1.1.0-3-g9e8dbb0"} {
		e := newEnv(t, func(o *Options) { o.Version = version })
		admin := e.setupAdmin()
		e.exec(`INSERT INTO settings (key, value) VALUES (?, ?)`, update.SettingState, keptRelease)
		if got := e.meUpdate(admin); got != nil {
			t.Errorf("%s: notice %v", version, got)
		}
		u := e.aboutUpdates(admin)
		if u["state"] != update.StateUnreleased || u["latest"] != "1.2.0" || u["install"] != "binary" {
			t.Errorf("%s: %v", version, u)
		}
	}
}

// The image run by Podman is told apart from the one run by Docker: the
// `install` of GET /admin/about is the kind the app gives (update.DetectInstall):
// this test proves the normalisation of the value, not the detection.
func TestUpdatesInstallKinds(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"docker", "docker"}, {"podman", "podman"}, {"", "binary"}, {"k8s", "binary"},
	} {
		e := newEnv(t, func(o *Options) {
			o.Version = "1.1.0"
			o.Updates = &fakeUpdates{}
			o.Install = c.in
		})
		admin := e.setupAdmin()
		if got := e.aboutUpdates(admin)["install"]; got != c.want {
			t.Errorf("Install %q: install = %v, want %q", c.in, got, c.want)
		}
	}
}

// A build made by make carries the tag's v ("v1.1.0"): the pages say 1.1.0.
func TestUpdatesCurrentHasNoLeadingV(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.Version = "v1.1.0" })
	admin := e.setupAdmin()
	e.exec(`INSERT INTO settings (key, value) VALUES (?, ?)`, update.SettingState, keptRelease)
	if u := e.aboutUpdates(admin); u["current"] != "1.1.0" || u["state"] != update.StateAvailable {
		t.Errorf("about: current %v, state %v; want 1.1.0, available", u["current"], u["state"])
	}
	got, ok := e.meUpdate(admin).(map[string]any)
	if !ok || got["current"] != "1.1.0" {
		t.Errorf("/auth/me update = %v; want current 1.1.0", e.meUpdate(admin))
	}
}

// Once Orrby runs the latest release, the notice goes by itself.
func TestUpdatesNoticeGoesAfterTheUpdate(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.Version = "1.2.0" })
	admin := e.setupAdmin()
	e.exec(`INSERT INTO settings (key, value) VALUES (?, ?)`, update.SettingState, keptRelease)
	if got := e.meUpdate(admin); got != nil {
		t.Fatalf("notice on the latest release: %v", got)
	}
	if u := e.aboutUpdates(admin); u["state"] != update.StateUpToDate {
		t.Fatalf("state %v", u["state"])
	}
}
