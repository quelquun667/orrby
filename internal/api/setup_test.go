package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/setup"
)

func TestSetupRunsOnce(t *testing.T) {
	e := newEnv(t)

	rec := e.do(http.MethodGet, "/api/v1/setup/status", nil)
	wantStatus(t, rec, http.StatusOK)
	if got := rec.Body.String(); got != "{\"done\":false}\n" {
		t.Errorf("status before setup = %s", got)
	}

	rec = e.do(http.MethodGet, "/api/v1/setup/mounts", nil)
	wantStatus(t, rec, http.StatusOK)
	var mounts struct{ Mounts []setup.Mount }
	if err := json.NewDecoder(rec.Body).Decode(&mounts); err != nil {
		t.Fatal(err)
	}
	want := []setup.Mount{
		{Path: filepath.Join(e.mounts, "movies"), Name: "movies"},
		{Path: filepath.Join(e.mounts, "music"), Name: "music"},
	}
	if !reflect.DeepEqual(mounts.Mounts, want) {
		t.Errorf("mounts = %v, want %v", mounts.Mounts, want)
	}

	// Phase 3 (PR #90): the test runs; empty settings are refused field by field.
	wantError(t, e.do(http.MethodPost, "/api/v1/setup/test-storage", map[string]any{}), http.StatusUnprocessableEntity, "validation")

	body := setupBody("admin")
	body["audience"] = "team"
	body["storage"] = map[string]any{"mode": "both", "backend": "local", "mounts": []any{
		map[string]any{"path": filepath.Join(e.mounts, "music"), "readOnly": true},
		map[string]any{"path": filepath.Join(e.mounts, "movies"), "readOnly": false},
	}}
	rec = e.do(http.MethodPost, "/api/v1/setup", body)
	wantStatus(t, rec, http.StatusCreated)
	cookie := sessionCookieOf(t, rec)
	admin := decodeUser(t, rec)
	if admin.Username != "admin" || !admin.IsAdmin || admin.Source != "local" || admin.Disabled ||
		admin.QuotaBytes != nil || admin.UsedBytes != 0 || admin.CreatedAt == "" ||
		admin.LastLoginAt == nil || *admin.LastLoginAt != e.clock.UTC().Format(time.RFC3339) {
		t.Errorf("admin = %+v", admin)
	}

	// The admin is logged in.
	rec = e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(cookie))
	wantStatus(t, rec, http.StatusOK)
	if me := decodeUser(t, rec); me.ID != admin.ID {
		t.Errorf("me = %+v, want the admin", me)
	}

	// Spaces, access entries and settings.
	if n := e.count("SELECT count(*) FROM spaces WHERE type = 'managed' AND owner_id = ?", admin.ID); n != 1 {
		t.Errorf("%d personal spaces, want 1", n)
	}
	if n := e.count("SELECT count(*) FROM spaces WHERE type = 'mounted'"); n != 2 {
		t.Errorf("%d mounted spaces, want 2", n)
	}
	// The admin role gives full control; mounted spaces have no root entries
	// yet (per-user access comes with #34).
	if n := e.count(`SELECT count(*) FROM spaces s JOIN acl_entries a ON a.space_id = s.id
		WHERE s.type = 'mounted' AND a.node_id IS NULL`); n != 0 {
		t.Errorf("%d root access entries on mounted spaces, want 0", n)
	}
	if n := e.count("SELECT count(*) FROM spaces WHERE type = 'mounted' AND read_only = 1 AND root_path = ?",
		filepath.Join(e.mounts, "music")); n != 1 {
		t.Error("the music mount is not read-only")
	}
	if n := e.count("SELECT count(*) FROM acl_entries"); n != 0 {
		t.Errorf("%d access entries, want 0", n)
	}
	for key, value := range map[string]string{
		"setup_done": "true", "audience": "team", "storage_mode": "both", "storage_backend": "local",
	} {
		if n := e.count("SELECT count(*) FROM settings WHERE key = ? AND value = ?", key, value); n != 1 {
			t.Errorf("setting %s != %q", key, value)
		}
	}

	// Done for good.
	rec = e.do(http.MethodGet, "/api/v1/setup/status", nil)
	if got := rec.Body.String(); got != "{\"done\":true}\n" {
		t.Errorf("status after setup = %s", got)
	}
	wantError(t, e.do(http.MethodPost, "/api/v1/setup", setupBody("other")), http.StatusConflict, "setup_done")
	wantError(t, e.do(http.MethodGet, "/api/v1/setup/mounts", nil), http.StatusConflict, "setup_done")
	wantError(t, e.do(http.MethodPost, "/api/v1/setup/test-storage", map[string]any{}), http.StatusConflict, "setup_done")
	if n := e.count("SELECT count(*) FROM users"); n != 1 {
		t.Errorf("%d users, want 1", n)
	}
}

func TestMountedOnlyMode(t *testing.T) {
	e := newEnv(t)
	body := setupBody("admin")
	body["storage"] = map[string]any{"mode": "mounted", "backend": "local", "mounts": []any{
		map[string]any{"path": filepath.Join(e.mounts, "music"), "readOnly": false},
	}}
	rec := e.do(http.MethodPost, "/api/v1/setup", body)
	wantStatus(t, rec, http.StatusCreated)
	admin := sessionCookieOf(t, rec)
	if u := decodeUser(t, rec); u.UsedBytes != 0 {
		t.Errorf("admin = %+v, want usedBytes 0", u)
	}
	// "Existing folders" alone: no managed space for anyone.
	if n := e.count("SELECT count(*) FROM spaces WHERE type = 'managed'"); n != 0 {
		t.Errorf("setup made %d managed spaces in the mounted mode, want 0", n)
	}
	if n := e.count("SELECT count(*) FROM spaces WHERE type = 'mounted'"); n != 1 {
		t.Errorf("%d mounted spaces, want 1", n)
	}

	alexID := e.createUser(admin, "alex", false)
	if n := e.count("SELECT count(*) FROM spaces WHERE type = 'managed'"); n != 0 {
		t.Errorf("user creation made %d managed spaces in the mounted mode, want 0", n)
	}
	rec = e.login("alex", userPassword, false)
	wantStatus(t, rec, http.StatusOK)
	if u := decodeUser(t, rec); u.UsedBytes != 0 {
		t.Errorf("alex = %+v, want usedBytes 0", u)
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/admin/users", nil, withCookie(admin)), http.StatusOK)
	wantStatus(t, e.do(http.MethodDelete, userPath(alexID), nil, withCookie(admin)), http.StatusNoContent)
	if n := e.count("SELECT count(*) FROM users WHERE id = ?", alexID); n != 0 {
		t.Error("alex was not deleted")
	}
}

func TestSetupConcurrent(t *testing.T) {
	e := newEnv(t)
	const n = 6
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			codes[i] = e.do(http.MethodPost, "/api/v1/setup", setupBody("admin"+strconv.Itoa(i))).Code
		})
	}
	wg.Wait()

	created := 0
	for _, c := range codes {
		switch c {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
		default:
			t.Errorf("status %d, want 201 or 409", c)
		}
	}
	if created != 1 {
		t.Errorf("%d setups succeeded, want 1 (codes %v)", created, codes)
	}
	if got := e.count("SELECT count(*) FROM users WHERE is_admin = 1"); got != 1 {
		t.Errorf("%d admins, want 1", got)
	}
	if got := e.count("SELECT count(*) FROM spaces"); got != 1 {
		t.Errorf("%d spaces, want 1", got)
	}
}

func TestSetupValidation(t *testing.T) {
	e := newEnv(t)
	mount := func(p string) map[string]any { return map[string]any{"path": p, "readOnly": false} }
	music := filepath.Join(e.mounts, "music")
	tests := []struct {
		name   string
		edit   func(b map[string]any)
		fields map[string]string
	}{
		{"short username", func(b map[string]any) {
			b["admin"] = map[string]any{"username": "ab", "password": adminPassword}
		}, map[string]string{"admin.username": "too_short"}},
		{"bad username and no password", func(b map[string]any) {
			b["admin"] = map[string]any{"username": "Admin"}
		}, map[string]string{"admin.username": "invalid", "admin.password": "required"}},
		{"short password", func(b map[string]any) {
			b["admin"] = map[string]any{"username": "admin", "password": "123456789"}
		}, map[string]string{"admin.password": "too_short"}},
		{"no audience", func(b map[string]any) { delete(b, "audience") }, map[string]string{"audience": "required"}},
		{"bad audience", func(b map[string]any) { b["audience"] = "world" }, map[string]string{"audience": "invalid"}},
		{"S3", func(b map[string]any) {
			b["storage"] = map[string]any{"mode": "managed", "backend": "s3", "s3": map[string]any{"bucket": "b"}}
		}, map[string]string{ // phase 3 (PR #90): S3 is accepted, its fields are checked
			"storage.s3.endpoint": "required", "storage.s3.bucket": "invalid",
			"storage.s3.accessKey": "required", "storage.s3.secretKey": "required",
		}},
		{"bad mode", func(b map[string]any) {
			b["storage"] = map[string]any{"mode": "cloud", "backend": "local"}
		}, map[string]string{"storage.mode": "invalid"}},
		{"mounted without mounts", func(b map[string]any) {
			b["storage"] = map[string]any{"mode": "mounted", "backend": "local", "mounts": []any{}}
		}, map[string]string{"storage.mounts": "required"}},
	}
	for _, bad := range []string{
		filepath.Join(e.mounts, "music") + "/../../etc",
		e.mounts + "/../music",
		filepath.Join(e.mounts, "missing"),
		e.mounts,
		"/etc",
		"music",
	} {
		tests = append(tests, struct {
			name   string
			edit   func(b map[string]any)
			fields map[string]string
		}{"mount " + bad, func(b map[string]any) {
			b["storage"] = map[string]any{"mode": "mounted", "backend": "local", "mounts": []any{mount(music), mount(bad)}}
		}, map[string]string{"storage.mounts": "invalid"}})
	}
	tests = append(tests, struct {
		name   string
		edit   func(b map[string]any)
		fields map[string]string
	}{"duplicate mount", func(b map[string]any) {
		b["storage"] = map[string]any{"mode": "both", "backend": "local", "mounts": []any{mount(music), mount(music)}}
	}, map[string]string{"storage.mounts": "invalid"}})

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := setupBody("admin")
			tt.edit(body)
			got := wantError(t, e.do(http.MethodPost, "/api/v1/setup", body), http.StatusUnprocessableEntity, "validation")
			if !reflect.DeepEqual(got.Fields, tt.fields) {
				t.Errorf("fields = %v, want %v", got.Fields, tt.fields)
			}
		})
		// Each bad request counts against the setup rate limit; start afresh.
		e.srv.setupByIP.Reset("192.0.2.1")
	}

	wantError(t, e.do(http.MethodPost, "/api/v1/setup", "{not json"), http.StatusBadRequest, "bad_request")
	if n := e.count("SELECT count(*) FROM users"); n != 0 {
		t.Errorf("%d users after refused setups, want 0", n)
	}
	if n := e.count("SELECT count(*) FROM settings WHERE key <> '" + hostCookiesSinceKey + "'"); n != 0 {
		t.Errorf("%d settings after refused setups, want 0", n)
	}
}

// A client counts as its IPv6 /64 for setup too: new addresses in the same
// /64 share one budget, another /64 has its own.
func TestSetupRateLimitIPv6Prefix(t *testing.T) {
	e := newEnv(t)
	bad := setupBody("ab")
	for i := range setupMaxPerIP {
		remote := fmt.Sprintf("[2001:db8:5:6::%x]:4000", i+1)
		wantStatus(t, e.do(http.MethodPost, "/api/v1/setup", bad, withRemote(remote)), http.StatusUnprocessableEntity)
	}
	rec := e.do(http.MethodPost, "/api/v1/setup", bad, withRemote("[2001:db8:5:6::ffff]:4000"))
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	wantStatus(t, e.do(http.MethodPost, "/api/v1/setup", bad, withRemote("[2001:db8:5:7::1]:4000")), http.StatusUnprocessableEntity)
}

func TestSetupRateLimited(t *testing.T) {
	e := newEnv(t)
	bad := setupBody("ab")
	for range setupMaxPerIP {
		wantStatus(t, e.do(http.MethodPost, "/api/v1/setup", bad), http.StatusUnprocessableEntity)
	}
	rec := e.do(http.MethodPost, "/api/v1/setup", setupBody("admin"))
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if got := rec.Header().Get("Retry-After"); got != "900" {
		t.Errorf("Retry-After = %q, want 900", got)
	}
}

// Every setup route but the status needs the code from the logs; a wrong or
// missing one changes nothing.
func TestSetupCodeRequired(t *testing.T) {
	e := newEnv(t)
	code := e.srv.SetupCode()
	if len(code) != 14 || code[4] != '-' || code[9] != '-' {
		t.Fatalf("SetupCode() = %q, want XXXX-XXXX-XXXX", code)
	}

	routes := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/setup/verify-code", nil},
		{http.MethodGet, "/api/v1/setup/mounts", nil},
		{http.MethodPost, "/api/v1/setup/test-storage", map[string]any{}},
		{http.MethodPost, "/api/v1/setup", setupBody("admin")},
	}
	for i, rt := range routes {
		// One client per route, so the wrong codes stay under the rate limit.
		remote := fmt.Sprintf("192.0.2.%d:4000", i+1)
		for _, typed := range []string{"", "AAAA-AAAA", code + "X"} {
			rec := e.do(rt.method, rt.path, rt.body, withHeader(setupCodeHeader, typed), withRemote(remote))
			wantError(t, rec, http.StatusForbidden, "setup_code_invalid")
		}
	}
	if n := e.count("SELECT count(*) FROM users"); n != 0 {
		t.Errorf("%d users after setups without the code, want 0", n)
	}
	if n := e.count("SELECT count(*) FROM settings WHERE key <> '" + hostCookiesSinceKey + "'"); n != 0 {
		t.Errorf("%d settings after setups without the code, want 0", n)
	}

	// The status stays public, and a typed code may differ in case and spacing.
	wantStatus(t, e.do(http.MethodGet, "/api/v1/setup/status", nil, withHeader(setupCodeHeader, "")), http.StatusOK)
	typed := " " + strings.ToLower(strings.ReplaceAll(code, "-", " ")) + " "
	rec := e.do(http.MethodPost, "/api/v1/setup/verify-code", nil, withHeader(setupCodeHeader, typed))
	wantStatus(t, rec, http.StatusNoContent)
	if rec.Body.Len() != 0 {
		t.Errorf("verify-code body = %q, want empty", rec.Body.String())
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/setup", setupBody("admin"), withHeader(setupCodeHeader, typed)), http.StatusCreated)
}

// The code is good for one setup: forgotten once setup is done, never made
// again by a restart, and new at each start of a fresh instance.
func TestSetupCodeLifetime(t *testing.T) {
	e := newEnv(t)
	code := e.srv.SetupCode()
	restart := func() *Server {
		t.Helper()
		srv, err := NewServer(Options{
			Logger: e.srv.logger, DB: e.db, MountsDir: e.mounts,
			PasswordParams: auth.Params{Memory: 64, Time: 1, Threads: 1},
		})
		if err != nil {
			t.Fatalf("NewServer() error = %v", err)
		}
		return srv
	}
	if again := restart().SetupCode(); again == "" || again == code {
		t.Errorf("code after a restart before setup = %q, want a new one (was %q)", again, code)
	}

	e.setupAdmin()
	if got := e.srv.SetupCode(); got != "" {
		t.Errorf("SetupCode() after setup = %q, want empty", got)
	}
	rec := e.do(http.MethodPost, "/api/v1/setup/verify-code", nil, withHeader(setupCodeHeader, code))
	wantError(t, rec, http.StatusConflict, "setup_done")
	if got := restart().SetupCode(); got != "" {
		t.Errorf("SetupCode() after a restart once set up = %q, want empty", got)
	}
}

// Wrong codes are limited per client; right ones do not count, and once the
// limit is hit even the right code waits.
func TestSetupCodeRateLimited(t *testing.T) {
	e := newEnv(t)
	code := e.srv.SetupCode()
	verify := func(typed, remote string) *httptest.ResponseRecorder {
		return e.do(http.MethodPost, "/api/v1/setup/verify-code", nil,
			withHeader(setupCodeHeader, typed), withRemote(remote))
	}
	const client, other = "192.0.2.10:4000", "192.0.2.11:4000"
	for range 2 * setupCodeMaxPerIP {
		wantStatus(t, verify(code, client), http.StatusNoContent)
	}
	for range setupCodeMaxPerIP {
		wantError(t, verify("AAAA-AAAA", client), http.StatusForbidden, "setup_code_invalid")
	}
	rec := verify(code, client)
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if got := rec.Header().Get("Retry-After"); got != "900" {
		t.Errorf("Retry-After = %q, want 900", got)
	}
	// The mounts and the setup itself share the budget.
	wantError(t, e.do(http.MethodGet, "/api/v1/setup/mounts", nil, withRemote(client)), http.StatusTooManyRequests, "rate_limited")
	wantStatus(t, verify(code, other), http.StatusNoContent)
}
