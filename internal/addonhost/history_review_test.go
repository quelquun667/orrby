package addonhost

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addons/history"
)

func reviewTeam(e *historyEnv) {
	e.exec(`INSERT INTO spaces (id, name, type) VALUES (300, 'Team', 'managed')`)
	e.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
		VALUES (300, NULL, 'user', (SELECT id FROM users WHERE username = 'sam'), 'read')`)
}

func TestReviewSettingsBounds(t *testing.T) {
	e := newHistoryEnv(t)
	mustApply(t, e.reg, Change{ID: history.ID})
	put := func(body string) *httptest.ResponseRecorder {
		return e.do(http.MethodPut, "/api/v1/admin/addons/history/settings", body, e.admin)
	}
	for _, b := range []string{`{"retentionDays":"30"}`, `{"retentionDays":30.5}`, `{"retentionDays":null}`,
		`{"retentionDays":366}`, `{"retentionDays":0}`, `{"retentionDays":true}`, `{"unquotedMaxBytes":999999999}`,
		`{"unquotedMaxBytes":1000000000000001}`, `{"unquotedMaxBytes":"5"}`, `{"unquotedMaxBytes":-1}`,
		`{"other":1}`, `{"RetentionDays":30}`, `{"retentionDays":30,"retentionDays":400}`} {
		if rec := put(b); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("PUT %s: %d %s, want 422", b, rec.Code, rec.Body)
		}
	}
	for _, b := range []string{`{}`, `{"retentionDays":1}`, `{"retentionDays":365}`, `{"unquotedMaxBytes":null}`,
		`{"unquotedMaxBytes":1000000000}`, `{"unquotedMaxBytes":1000000000000000}`} {
		if rec := put(b); rec.Code != http.StatusOK {
			t.Errorf("PUT %s: %d %s, want 200", b, rec.Code, rec.Body)
		}
	}
	e.want(put(`{"retentionDays":77,"unquotedMaxBytes":4242424242}`), http.StatusOK)
	if s := e.logs.String(); strings.Contains(s, "4242424242") || strings.Contains(s, "77") && strings.Contains(s, "retention") {
		t.Errorf("the settings reached the log: %s", s)
	}
	// Without Origin: CSRF refused.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1/admin/addons/history/settings", strings.NewReader(`{}`))
	for _, c := range e.admin {
		req.AddCookie(c)
	}
	req.Header.Set("Origin", "http://evil.test")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("PUT settings from another site: %d, want 403", rec.Code)
	}
}

func TestReviewRoutesShape(t *testing.T) {
	e := newHistoryEnv(t)
	reviewTeam(e)
	mustApply(t, e.reg, Change{ID: history.ID})
	ids := make([]string, 1001)
	for i := range ids {
		ids[i] = `"11111111-1111-4111-8111-111111111111"`
	}
	now := strconv.FormatInt(time.Now().Unix(), 10)
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/count", `{"trash":true,"nodeIds":[]}`},
		{"POST", "/count", `{"trash":true,"nodeIds":["11111111-1111-4111-8111-111111111111"]}`},
		{"POST", "/count", `{}`},
		{"POST", "/count", `{"nodeIds":[]}`},
		{"POST", "/count", `{"nodeIds":[` + strings.Join(ids, ",") + `]}`},
		{"POST", "/count", `{"nodeIds":["x"],"extra":1}`},
		{"POST", "/restore", `{"spaceId":300,"nodeId":"11111111-1111-4111-8111-111111111111","at":5,"dryRun":true}`},
		{"POST", "/restore", `{"spaceId":300,"at":5}`},
		{"POST", "/restore", `{"spaceId":300,"at":5,"dryRun":false,"expect":""}`},
		{"POST", "/restore", `{"spaceId":300,"at":"5","dryRun":true}`},
		{"POST", "/restore", `{"spaceId":0,"at":5,"dryRun":true}`},
		{"POST", "/restore", `{"spaceId":300,"at":0,"dryRun":true}`},
		{"POST", "/restore", `{"spaceId":300,"at":5,"dryRun":true}{}`},
		{"POST", "/restore", `{"spaceId":300,"at":5,"dryRun":true,"pad":"` + strings.Repeat("a", 70000) + `"}`},
		{"GET", "/spaces/300/activity?limit=0", ""},
		{"GET", "/spaces/300/activity?limit=10001", ""},
		{"GET", "/spaces/300/activity?from=10&to=5", ""},
		{"GET", "/spaces/300/activity?from=abc", ""},
		{"GET", "/spaces/300/activity?folder=nope", ""},
		{"GET", "/spaces/0/children?at=" + now, ""},
		{"GET", "/spaces/300/children?at=-1", ""},
	} {
		code, body := e.historyOf(c.method, c.path, c.body, e.user)
		if code != http.StatusUnprocessableEntity || codeOf(body) != "validation" {
			t.Errorf("%s %s %.80s: %d %v, want 422 validation", c.method, c.path, c.body, code, body)
		}
	}
	// POST without Origin / from another site: refused before the addon.
	for _, origin := range []string{"", "http://evil.test"} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/addons/history/restore",
			strings.NewReader(`{"spaceId":300,"at":5,"dryRun":true}`))
		for _, c := range e.user {
			req.AddCookie(c)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("POST restore, Origin %q: %d, want 403", origin, rec.Code)
		}
	}
	// No session.
	if code, _ := e.historyOf("GET", "/usage", "", nil); code != http.StatusUnauthorized {
		t.Errorf("usage without a session: %d, want 401", code)
	}
}

// Erase deletes exactly the objects kept only for the history, and the
// impact counts exactly those.
func TestReviewEraseExactObjects(t *testing.T) {
	e := newHistoryEnv(t)
	reviewTeam(e)
	mustApply(t, e.reg, Change{ID: history.ID})
	const f1, f2, f3, f4 = "11111111-1111-4111-8111-000000000001", "11111111-1111-4111-8111-000000000002",
		"11111111-1111-4111-8111-000000000003", "11111111-1111-4111-8111-000000000004"
	k := make([]string, 10)
	for i := range k {
		k[i] = e.object()
	}
	ins := func(id, key string) {
		e.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key) VALUES (?, 300, NULL, ?, 0, 4, ?)`, id, id[30:], key)
	}
	ins(f1, k[0])
	e.exec(`UPDATE nodes SET object_key = ? WHERE id = ?`, k[1], f1) // k0 old only
	ins(f2, k[2])
	e.exec(`UPDATE nodes SET object_key = ? WHERE id = ?`, k[3], f2) // k2 old
	e.exec(`UPDATE nodes SET object_key = ? WHERE id = ?`, k[2], f2) // k2 current again, k3 old only
	ins(f3, k[4])
	e.exec(`UPDATE nodes SET object_key = ? WHERE id = ?`, k[5], f3)                  // k4 old only
	e.exec(`UPDATE nodes SET deleted_at = 2000, trash_batch = 'b1' WHERE id = ?`, f3) // k5 in the trash
	ins(f4, k[6])
	e.exec(`UPDATE nodes SET object_key = ? WHERE id = ?`, k[7], f4) // k6 old ...
	ins("11111111-1111-4111-8111-000000000005", k[6])                // ... but also another file's content
	const f6 = "11111111-1111-4111-8111-000000000006"
	ins(f6, k[8])
	e.exec(`UPDATE nodes SET object_key = ? WHERE id = ?`, k[9], f6)                          // k8 old ...
	e.exec(`INSERT INTO thumbnails (node_id, size, object_key) VALUES (?, 256, ?)`, f6, k[8]) // ... but also a thumbnail's object
	imp, err := e.reg.Impact(t.Context(), history.ID)
	if err != nil {
		t.Fatal(err)
	}
	var versions, bytes int64 = -1, -1
	for _, c := range imp.Counts {
		switch c.LabelKey {
		case "addon_history_impact_versions":
			versions = c.Count
		case "addon_history_impact_bytes":
			bytes = c.Count
		}
	}
	mustApply(t, e.reg, Change{ID: history.ID, Remove: true, Erase: true})
	gone := []string{}
	for i, key := range k {
		if !e.stored(key) {
			gone = append(gone, "k"+strconv.Itoa(i))
		}
	}
	if strings.Join(gone, ",") != "k0,k3,k4" {
		t.Errorf("erased objects %v, want k0,k3,k4", gone)
	}
	if versions != 3 || bytes != 12 {
		t.Errorf("impact %d versions %d bytes, want 3 and 12 (k0, k3, k4)", versions, bytes)
	}
}

// Removing the component ends its recording in the same step: when ending
// it fails, the removal fails, the recording and the data stay as they were,
// and a second try (the fault gone) removes it.
func TestReviewRemoveEndsRecordingOrFails(t *testing.T) {
	e := newHistoryEnv(t)
	reviewTeam(e)
	mustApply(t, e.reg, Change{ID: history.ID})
	e.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key) VALUES ('11111111-1111-4111-8111-0000000000a1', 300, NULL, 'a', 0, 4, ?)`, e.object())
	e.exec(`UPDATE nodes SET object_key = ? WHERE id = '11111111-1111-4111-8111-0000000000a1'`, e.object())
	lines := e.n(`SELECT count(*) FROM node_history`)
	blobs := e.n(`SELECT count(*) FROM history_blobs`)
	if e.n(`SELECT count(*) FROM history_spaces WHERE recording = 1`) == 0 || lines == 0 || blobs == 0 {
		t.Fatalf("setup: nothing recorded (%d lines, %d blobs)", lines, blobs)
	}
	e.exec(`CREATE TRIGGER refuse_stop BEFORE UPDATE ON history_spaces BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if out, err := e.reg.Apply(t.Context(), Plan{Changes: []Change{{ID: history.ID, Remove: true}}}); err == nil {
		t.Fatalf("the removal succeeded though ending the recording failed: %+v", out)
	}
	if n := e.n(`SELECT count(*) FROM history_spaces WHERE recording = 1`); n == 0 {
		t.Error("the recording stopped though the removal failed")
	}
	if e.n(`SELECT count(*) FROM node_history`) != lines || e.n(`SELECT count(*) FROM history_blobs`) != blobs {
		t.Error("history data changed by a failed removal")
	}
	if e.n(`SELECT count(*) FROM addons WHERE id = ? AND state = 'removed'`, history.ID) != 0 {
		t.Error("the component is marked removed after a failed removal")
	}
	e.exec(`DROP TRIGGER refuse_stop`)
	mustApply(t, e.reg, Change{ID: history.ID, Remove: true})
	if n := e.n(`SELECT count(*) FROM history_spaces WHERE recording = 1`); n != 0 {
		t.Errorf("%d spaces still recording after the second try", n)
	}
	if e.n(`SELECT count(*) FROM node_history`) != lines || e.n(`SELECT count(*) FROM history_blobs`) != blobs {
		t.Error("removing (data kept) erased history data")
	}
}
