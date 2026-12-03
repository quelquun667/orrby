package api

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Quotas and file type filtering (#274): the routes, the effective quota
// in every check of room, team spaces counting in their own quota, and the
// file type rules at upload creation, rename and drop.

func meQuota(t *testing.T, e *testEnv, c *http.Cookie) effectiveQuotaJSON {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(c))
	wantStatus(t, rec, http.StatusOK)
	got := decodeAs[struct {
		User struct {
			Quota          any                 `json:"quota"`
			EffectiveQuota *effectiveQuotaJSON `json:"effectiveQuota"`
		} `json:"user"`
	}](t, rec)
	if got.User.Quota != nil {
		t.Error("GET /auth/me shows the person's own quota settings (administration only)")
	}
	if got.User.EffectiveQuota == nil {
		t.Fatal("GET /auth/me has no effectiveQuota")
	}
	return *got.User.EffectiveQuota
}

func limitIs(q effectiveQuotaJSON, want int64) bool {
	if want < 0 {
		return q.LimitBytes == nil
	}
	return q.LimitBytes != nil && *q.LimitBytes == want
}

func TestUpdateUserQuota(t *testing.T) {
	u := newUploadEnv(t)
	path := userPath(u.alex.ID)
	set := func(q map[string]any) int {
		return u.do(http.MethodPatch, path, map[string]any{"quota": q}, withCookie(u.adminC)).Code
	}
	if code := set(map[string]any{"bytes": 1000, "unlimited": false, "alertPercent": 80, "fullMode": "warn"}); code != http.StatusOK {
		t.Fatalf("PATCH quota: %d", code)
	}
	if n := u.count(`SELECT count(*) FROM users WHERE id = ? AND quota_bytes = 1000 AND quota_alert_percent = 80 AND quota_full_mode = 'warn' AND quota_unlimited = 0`, u.alex.ID); n != 1 {
		t.Fatal("quota not saved")
	}
	q := meQuota(t, u.testEnv, u.alexC)
	if !limitIs(q, 1000) || q.Source != "own" || q.AlertPercent != 80 || q.FullMode != "warn" || q.State != "ok" {
		t.Errorf("effective quota = %+v", q)
	}
	// The administration's view carries the settings too.
	rec := u.do(http.MethodGet, "/api/v1/admin/users", nil, withCookie(u.adminC))
	if !strings.Contains(rec.Body.String(), `"quota":{"bytes":1000,"unlimited":false,"alertPercent":80,"fullMode":"warn"}`) {
		t.Errorf("admin list without the quota settings: %s", rec.Body.String())
	}

	bad := []struct {
		q     map[string]any
		field string
	}{
		{map[string]any{"bytes": -1}, "quota.bytes"},
		{map[string]any{"bytes": 5, "unlimited": true}, "quota.unlimited"},
		{map[string]any{"alertPercent": 0}, "quota.alertPercent"},
		{map[string]any{"fullMode": "stop"}, "quota.fullMode"},
		{map[string]any{"other": 1}, "quota"},
	}
	for _, c := range bad {
		got := wantError(t, u.do(http.MethodPatch, path, map[string]any{"isAdmin": true, "quota": c.q}, withCookie(u.adminC)),
			http.StatusUnprocessableEntity, "validation")
		if got.Fields[c.field] != "invalid" {
			t.Errorf("%v: fields %v, want %s invalid", c.q, got.Fields, c.field)
		}
	}
	if n := u.count("SELECT count(*) FROM users WHERE id = ? AND is_admin = 1", u.alex.ID); n != 0 {
		t.Error("the account became an administrator by a refused PATCH")
	}
	// Unlimited, then back to inherited; null keeps the quota.
	if code := set(map[string]any{"bytes": nil, "unlimited": true, "alertPercent": nil, "fullMode": nil}); code != http.StatusOK {
		t.Fatalf("PATCH unlimited: %d", code)
	}
	if q := meQuota(t, u.testEnv, u.alexC); !limitIs(q, -1) || q.Source != "own" {
		t.Errorf("unlimited: %+v", q)
	}
	wantStatus(t, u.do(http.MethodPatch, path, map[string]any{"quota": nil}, withCookie(u.adminC)), http.StatusOK)
	if q := meQuota(t, u.testEnv, u.alexC); q.Source != "own" {
		t.Errorf("a null quota changed it: %+v", q)
	}
	// Not an administrator: 403.
	wantStatus(t, u.do(http.MethodPatch, path, map[string]any{"quota": map[string]any{"bytes": 1}}, withCookie(u.alexC)), http.StatusForbidden)
}

func TestEffectiveQuotaFromGroupsThenServer(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`INSERT INTO groups (id, name, quota_bytes) VALUES (7, 'IT', 50)`)
	u.exec(`INSERT INTO groups (id, name, quota_bytes, quota_full_mode) VALUES (8, 'HR', 50, 'warn')`)
	u.exec(`INSERT INTO group_members (group_id, user_id) VALUES (7, ?), (8, ?)`, u.alex.ID, u.alex.ID)
	// Same bytes: the softer mode wins (owner's decision, 2026-11-25).
	q := meQuota(t, u.testEnv, u.alexC)
	if !limitIs(q, 50) || q.Source != "group" || q.GroupID == nil || *q.GroupID != 8 || q.FullMode != "warn" {
		t.Fatalf("group quota = %+v", q)
	}
	u.exec(`DELETE FROM group_members WHERE group_id = 8`)
	// A person without a quota of their own whose group gives 50 is refused at 50.
	wantError(t, u.create(u.alexC, 51, u.alexMeta("a.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	u.mustCreate(u.alexC, 50, u.alexMeta("b.bin"))

	// The server's default once no group gives one.
	u.exec(`DELETE FROM group_members`)
	wantStatus(t, u.do(http.MethodPatch, "/api/v1/admin/quotas", map[string]any{"defaultBytes": 70, "alertPercent": 60}, withCookie(u.adminC)), http.StatusOK)
	if q := meQuota(t, u.testEnv, u.alexC); !limitIs(q, 70) || q.Source != "server" || q.AlertPercent != 60 || q.State != "ok" {
		t.Errorf("server default = %+v (an unfinished upload is not used bytes)", q)
	}
	// Back to "none" (DeleteSetting).
	rec := u.do(http.MethodPatch, "/api/v1/admin/quotas", map[string]any{"defaultBytes": nil}, withCookie(u.adminC))
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"defaultBytes":null`) || u.count(`SELECT count(*) FROM settings WHERE key = 'quota_default_bytes'`) != 0 {
		t.Errorf("default not removed: %s", rec.Body.String())
	}
	if q := meQuota(t, u.testEnv, u.alexC); !limitIs(q, -1) || q.Source != "none" {
		t.Errorf("no quota = %+v", q)
	}
}

func TestAdminQuotasRoute(t *testing.T) {
	u := newUploadEnv(t)
	rec := u.do(http.MethodGet, "/api/v1/admin/quotas", nil, withCookie(u.adminC))
	wantStatus(t, rec, http.StatusOK)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"defaultBytes":null,"alertPercent":90,"fullMode":"block"}` {
		t.Errorf("defaults = %s", got)
	}
	bad := map[string]any{"defaultBytes": -1, "alertPercent": 101, "fullMode": "x"}
	got := wantError(t, u.do(http.MethodPatch, "/api/v1/admin/quotas", bad, withCookie(u.adminC)), http.StatusUnprocessableEntity, "validation")
	if len(got.Fields) != 3 {
		t.Errorf("fields = %v", got.Fields)
	}
	wantStatus(t, u.do(http.MethodPatch, "/api/v1/admin/quotas", map[string]any{"nope": 1}, withCookie(u.adminC)), http.StatusBadRequest)
	if n := u.count(`SELECT count(*) FROM settings WHERE key LIKE 'quota_%'`); n != 0 {
		t.Errorf("a refused PATCH wrote %d settings", n)
	}
	rec = u.do(http.MethodPatch, "/api/v1/admin/quotas", map[string]any{"fullMode": "warn"}, withCookie(u.adminC))
	if got := strings.TrimSpace(rec.Body.String()); got != `{"defaultBytes":null,"alertPercent":90,"fullMode":"warn"}` {
		t.Errorf("after PATCH = %s", got)
	}
	for _, m := range []string{http.MethodGet, http.MethodPatch} {
		wantError(t, u.do(m, "/api/v1/admin/quotas", map[string]any{}, withCookie(u.alexC)), http.StatusForbidden, "forbidden")
		wantError(t, u.do(m, "/api/v1/admin/file-types", map[string]any{}, withCookie(u.alexC)), http.StatusForbidden, "forbidden")
	}
}

func TestAdminFileTypesRoute(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`INSERT INTO spaces (id, name, type, read_only) VALUES (200, 'IT', 'managed', 0)`)
	u.exec(`INSERT INTO groups (id, name) VALUES (7, 'IT')`)
	put := func(rules ...map[string]any) int {
		return u.do(http.MethodPut, "/api/v1/admin/file-types", map[string]any{"rules": rules}, withCookie(u.adminC)).Code
	}
	rule := func(scope string, group, space any, kind, pattern, effect string) map[string]any {
		return map[string]any{"scope": scope, "groupId": group, "spaceId": space, "kind": kind, "pattern": pattern, "effect": effect}
	}
	if r := put(rule("server", nil, nil, "extension", " EXE ", "deny"), rule("space", nil, 200, "extension", "exe", "allow"),
		rule("group", 7, nil, "mime", "video/*", "deny")); r != http.StatusOK {
		t.Fatalf("PUT: %d", r)
	}
	if n := u.count(`SELECT count(*) FROM file_type_rules`); n != 3 {
		t.Fatalf("%d rules, want 3", n)
	}
	first := u.count(`SELECT id FROM file_type_rules WHERE scope = 'server' AND pattern = 'exe'`)
	// The same list again keeps the rules (same ids); a missing one goes.
	put(rule("server", nil, nil, "extension", "exe", "deny"), rule("space", nil, 200, "extension", "exe", "allow"))
	if u.count(`SELECT id FROM file_type_rules WHERE scope = 'server' AND pattern = 'exe'`) != first || u.count(`SELECT count(*) FROM file_type_rules`) != 2 {
		t.Error("PUT did not keep the unchanged rules or did not delete the missing one")
	}
	rec := u.do(http.MethodGet, "/api/v1/admin/file-types", nil, withCookie(u.adminC))
	if !strings.Contains(rec.Body.String(), `"refused30d":0`) || !strings.Contains(rec.Body.String(), `"pattern":"exe"`) {
		t.Errorf("GET = %s", rec.Body.String())
	}
	bad := []struct {
		rule  map[string]any
		field string
		code  string
	}{
		{rule("space", nil, u.alexSpace, "extension", "exe", "deny"), "spaceId", "invalid"},
		{rule("space", nil, 999, "extension", "exe", "deny"), "spaceId", "invalid"},
		{rule("group", 99, nil, "extension", "exe", "deny"), "groupId", "invalid"},
		{rule("server", 7, nil, "extension", "exe", "deny"), "groupId", "invalid"},
		{rule("server", nil, nil, "extension", ".exe", "deny"), "pattern", "invalid"},
		{rule("server", nil, nil, "extension", strings.Repeat("a", 33), "deny"), "pattern", "too_long"},
		{rule("server", nil, nil, "mime", "video", "deny"), "pattern", "invalid"},
		{rule("server", nil, nil, "other", "exe", "deny"), "kind", "invalid"},
		{rule("server", nil, nil, "extension", "exe", "maybe"), "effect", "invalid"},
		{rule("server", nil, nil, "extension", "EXE", "allow"), "pattern", "taken"},
	}
	for _, c := range bad {
		got := wantError(t, u.do(http.MethodPut, "/api/v1/admin/file-types",
			map[string]any{"rules": []map[string]any{rule("server", nil, nil, "extension", "exe", "deny"), c.rule}}, withCookie(u.adminC)),
			http.StatusUnprocessableEntity, "validation")
		if got.Fields["rules.1."+c.field] != c.code {
			t.Errorf("%v: fields %v, want rules.1.%s %s", c.rule, got.Fields, c.field, c.code)
		}
	}
	if n := u.count(`SELECT count(*) FROM file_type_rules`); n != 2 {
		t.Errorf("a refused PUT changed the rules: %d", n)
	}
}

func TestFileTypeBlockedAtUploadRenameAndInTeamSpaces(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`INSERT INTO spaces (id, name, type, read_only) VALUES (200, 'IT', 'managed', 0)`)
	u.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, u.alex.ID)
	u.exec(`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', 'exe', 'deny', 1)`)
	u.exec(`INSERT INTO file_type_rules (scope, space_id, kind, pattern, effect, created_at) VALUES ('space', 200, 'extension', 'exe', 'allow', 1)`)
	// Administrators too (owner's decision, 2026-11-25).
	admin := tusMeta("spaceId", strconv.FormatInt(u.adminSpace, 10), "filename", "tool.EXE")
	wantError(t, u.create(u.adminC, 3, admin), http.StatusUnsupportedMediaType, "file_type_blocked")
	wantError(t, u.create(u.alexC, 3, u.alexMeta("tool.exe")), http.StatusUnsupportedMediaType, "file_type_blocked")
	// The IT space lifts the server's refusal for the same pattern.
	u.mustCreate(u.alexC, 3, tusMeta("spaceId", "200", "filename", "tool.exe"))
	u.mustCreate(u.alexC, 3, u.alexMeta("tool.txt"))
	// A rename may not turn a.txt into a.exe.
	id := u.putFile(u.alexSpace, "notes.txt", []byte("abc"))
	wantError(t, u.do(http.MethodPatch, "/api/v1/nodes/"+id, map[string]any{"name": "notes.exe"}, withCookie(u.alexC)),
		http.StatusUnsupportedMediaType, "file_type_blocked")
	if n := u.count(`SELECT count(*) FROM nodes WHERE id = ? AND name = 'notes.txt'`, id); n != 1 {
		t.Error("the refused rename changed the name")
	}
	wantStatus(t, u.do(http.MethodPatch, "/api/v1/nodes/"+id, map[string]any{"name": "notes.md"}, withCookie(u.alexC)), http.StatusOK)
}

// A trailing dot or space, a joiner or the case never hide a refused
// extension from an upload, and a refusal of a type family holds on the
// types the machine may not know (the built-in table).
func TestFileTypeBlockedReadsTheNormalNameAndTheBuiltInTypes(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', 'exe', 'deny', 1)`)
	u.exec(`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'mime', 'video/*', 'deny', 1)`)
	for _, name := range []string{"tool.exe.", "tool.exe..", "tool.EXE", "tool.exe\u200d", "tool.ex\u200ce", "film.mov", "film.mkv", "film.avi", "film.wmv"} {
		if res := u.create(u.alexC, 3, u.alexMeta(name)); res.Code != http.StatusUnsupportedMediaType {
			t.Errorf("%q: %d, want 415", name, res.Code)
		}
	}
	u.mustCreate(u.alexC, 3, u.alexMeta("tool.exe.txt"))
}

func TestTeamSpaceCountsInItsOwnQuota(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`INSERT INTO spaces (id, name, type, read_only, quota_bytes) VALUES (200, 'HR', 'managed', 0, 100)`)
	u.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, u.alex.ID)
	u.exec(`UPDATE users SET quota_bytes = 100 WHERE id = ?`, u.alex.ID)
	team := func(name string) string { return tusMeta("spaceId", "200", "filename", name) }
	// A file of the team space, sent by Alex: it counts in the space only.
	loc := u.mustCreate(u.alexC, 90, team("payroll.bin"))
	wantStatus(t, u.patch(u.alexC, loc, 0, strings.Repeat("x", 90)), http.StatusNoContent)
	if q := meQuota(t, u.testEnv, u.alexC); q.UsedBytes != 0 {
		t.Errorf("the team file counts %d bytes in the uploader's quota", q.UsedBytes)
	}
	wantError(t, u.create(u.alexC, 11, team("more.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	u.mustCreate(u.alexC, 10, team("fits.bin"))
	// Alex's own quota is whole.
	u.mustCreate(u.alexC, 100, u.alexMeta("mine.bin"))
	// The space shows where it stands.
	rec := u.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(u.alexC))
	if !strings.Contains(rec.Body.String(), `"quotaBytes":100,"quotaState":"alert","quotaUsedBytes":90`) {
		t.Errorf("spaces = %s", rec.Body.String())
	}
	// The same for a person who reaches only part of the space (#298): the
	// state and the figure it is read from are the space's, not their own.
	u.exec(`DELETE FROM acl_entries WHERE space_id = 200`)
	u.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, u.alex.ID)
	rec = u.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(u.alexC))
	if !strings.Contains(rec.Body.String(), `"quotaState":"alert","quotaUsedBytes":90`) {
		t.Errorf("spaces for a reader = %s", rec.Body.String())
	}
	// Once a folder below the root stops inheriting, the reader reaches
	// only part of the space: they keep the state (a range) but not the
	// figure, which would tell the size of what they do not see.
	u.exec(`INSERT INTO nodes (id, space_id, name, is_dir, inherit_acl) VALUES ('hr-pay', 200, 'Pay', 1, 0)`)
	rec = u.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(u.alexC))
	if body := rec.Body.String(); !strings.Contains(body, `"quotaState":"alert"`) || strings.Contains(body, `"quotaUsedBytes":90`) {
		t.Errorf("spaces for a reader of part of the space = %s", body)
	}
}

// Two uploads near the limit that start at the same time: the room is
// reserved under one lock, so only one of them gets it.
func TestTwoUploadsNearTheLimitAtOnce(t *testing.T) {
	for _, team := range []bool{false, true} {
		u := newUploadEnv(t)
		meta := u.alexMeta
		if team {
			u.exec(`INSERT INTO spaces (id, name, type, read_only, quota_bytes) VALUES (200, 'HR', 'managed', 0, 100)`)
			u.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, u.alex.ID)
			meta = func(name string, _ ...string) string { return tusMeta("spaceId", "200", "filename", name) }
		} else {
			u.exec(`INSERT INTO groups (id, name, quota_bytes) VALUES (7, 'IT', 100)`)
			u.exec(`INSERT INTO group_members (group_id, user_id) VALUES (7, ?)`, u.alex.ID)
		}
		codes := make([]int, 8)
		var wg sync.WaitGroup
		for i := range codes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				codes[i] = u.create(u.alexC, 60, meta("f"+strconv.Itoa(i)+".bin")).Code
			}()
		}
		wg.Wait()
		created := 0
		for _, c := range codes {
			switch c {
			case http.StatusCreated:
				created++
			case http.StatusRequestEntityTooLarge:
			default:
				t.Errorf("team %v: status %d", team, c)
			}
		}
		if created != 1 {
			t.Errorf("team %v: %d uploads of 60 created against a quota of 100, want 1 (%v)", team, created, codes)
		}
	}
}

// The "warn" mode lets an upload past the limit through and says so: the
// person's quota and their space show "over".
func TestWarnModeLetsThroughAndWarns(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`UPDATE users SET quota_bytes = 100, quota_full_mode = 'warn' WHERE id = ?`, u.alex.ID)
	loc := u.mustCreate(u.alexC, 150, u.alexMeta("big.bin"))
	wantStatus(t, u.patch(u.alexC, loc, 0, strings.Repeat("x", 150)), http.StatusNoContent)
	q := meQuota(t, u.testEnv, u.alexC)
	if q.State != "over" || q.UsedBytes != 150 || q.FullMode != "warn" {
		t.Errorf("effective quota = %+v, want over", q)
	}
	rec := u.do(http.MethodGet, "/api/v1/home", nil, withCookie(u.alexC))
	if !strings.Contains(rec.Body.String(), `"state":"over"`) {
		t.Errorf("home = %s", rec.Body.String())
	}
	// The same in block mode is refused, and reading still works.
	u.exec(`UPDATE users SET quota_full_mode = 'block' WHERE id = ?`, u.alex.ID)
	wantError(t, u.create(u.alexC, 1, u.alexMeta("one.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	if q := meQuota(t, u.testEnv, u.alexC); q.State != "full" {
		t.Errorf("block past the limit = %+v, want full", q)
	}
}
