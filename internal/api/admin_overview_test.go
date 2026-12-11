package api

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/db/store"
)

// GET /admin/overview (#278, admin_overview.go): AdminOverview in types.ts.

const overviewPath = "/api/v1/admin/overview"

type overviewBody struct {
	Disk struct {
		TotalBytes     int64  `json:"totalBytes"`
		UsedBytes      int64  `json:"usedBytes"`
		FreeBytes      int64  `json:"freeBytes"`
		Growth30dBytes *int64 `json:"growth30dBytes"`
	} `json:"disk"`
	Split struct {
		PersonalBytes         int64 `json:"personalBytes"`
		TeamBytes             int64 `json:"teamBytes"`
		VersionsAndTrashBytes int64 `json:"versionsAndTrashBytes"`
	} `json:"split"`
	TopUsers   []overviewEntryJSON `json:"topUsers"`
	TopGroups  []overviewEntryJSON `json:"topGroups"`
	TeamSpaces []overviewEntryJSON `json:"teamSpaces"`
	// The total of the card of the team spaces (#298).
	TeamSpacesBytes int64               `json:"teamSpacesBytes"`
	Watch           []overviewEntryJSON `json:"watch"`
	Refused30d      struct {
		Quota    int `json:"quota"`
		FileType int `json:"fileType"`
	} `json:"refused30d"`
	Findings []checkup.Finding `json:"findings"`
}

func TestAdminOverviewRefusals(t *testing.T) {
	u := newUploadEnv(t)
	wantError(t, u.do(http.MethodGet, overviewPath, nil), http.StatusUnauthorized, "unauthenticated")
	wantError(t, u.do(http.MethodGet, overviewPath, nil, withCookie(u.alexC)), http.StatusForbidden, "forbidden")
	// Never with a token, an administrator's included.
	tok := u.newToken(u.adminC, "read")
	wantError(t, u.do(http.MethodGet, overviewPath, nil, bearer(tok.Secret)), http.StatusForbidden, "token_not_allowed")
	// Read only.
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		if rec := u.do(m, overviewPath, map[string]any{}, withCookie(u.adminC)); rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusNotFound {
			t.Errorf("%s answered %d", m, rec.Code)
		}
	}
}

func TestAdminOverviewEmpty(t *testing.T) {
	u := newUploadEnv(t)
	rec := u.do(http.MethodGet, overviewPath, nil, withCookie(u.adminC))
	wantStatus(t, rec, http.StatusOK)
	// Every list is a list, never null.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"topUsers", "topGroups", "teamSpaces", "watch", "findings"} {
		if string(raw[k]) == "null" || raw[k] == nil {
			t.Errorf("%s = %s, want a list", k, raw[k])
		}
	}
	got := decodeJSONBody[overviewBody](t, rec)
	if got.Disk.UsedBytes != 0 || got.Disk.Growth30dBytes != nil || got.Split.PersonalBytes != 0 || len(got.TopUsers) != 0 || len(got.Watch) != 0 {
		t.Errorf("empty server: %+v", got)
	}
	if got.Refused30d.Quota != 0 || got.Refused30d.FileType != 0 {
		t.Errorf("refused30d = %+v", got.Refused30d)
	}
}

// The refused uploads of the overview come from the audit log
// (upload.refused, #277), by quota and by file type.
func TestAdminOverviewCountsRefusals(t *testing.T) {
	u := newUploadEnv(t)
	admin := store.User{ID: u.admin.ID, Username: "admin"}
	u.srv.noteRefusedUpload(t.Context(), admin, store.Space{}, "a.exe", 10, errFileTypeBlocked)
	u.srv.noteRefusedUpload(t.Context(), admin, store.Space{}, "b.exe", 10, errFileTypeBlocked)
	u.srv.noteRefusedUpload(t.Context(), admin, store.Space{}, "big.iso", 10, errQuotaExceeded)
	rec := u.do(http.MethodGet, overviewPath, nil, withCookie(u.adminC))
	wantStatus(t, rec, http.StatusOK)
	got := decodeJSONBody[overviewBody](t, rec)
	if got.Refused30d.Quota != 1 || got.Refused30d.FileType != 2 {
		t.Errorf("refused30d = %+v, want 1 by quota and 2 by file type", got.Refused30d)
	}
}

func TestAdminOverviewFigures(t *testing.T) {
	u := newUploadEnv(t)
	admin := withCookie(u.adminC)
	u.srv.dataDir = t.TempDir()
	u.srv.diskStats = func(string) (uint64, uint64, error) { return 2000, 1500, nil }

	// A team space with a quota of 100, one without, and a group holding alex.
	rec := u.do(http.MethodPost, tspacePath, map[string]any{"name": "Compta", "access": []any{}, "quota": map[string]any{"bytes": 100}}, admin)
	wantStatus(t, rec, http.StatusCreated)
	compta := decodeJSONBody[teamSpaceJSON](t, rec)
	rec = u.do(http.MethodPost, tspacePath, map[string]any{"name": "Commun", "access": []any{}}, admin)
	wantStatus(t, rec, http.StatusCreated)
	commun := decodeJSONBody[teamSpaceJSON](t, rec)
	rec = u.do(http.MethodPost, groupsPath, map[string]any{"name": "IT", "memberIds": []int64{u.alex.ID}}, admin)
	wantStatus(t, rec, http.StatusCreated)
	wantStatus(t, u.do(http.MethodPatch, "/api/v1/admin/quotas", map[string]any{"defaultBytes": 100}, admin), http.StatusOK)

	// Alex: 80 live bytes and 20 in the trash (an old file: the server is
	// older than 30 days). Compta: 95 bytes; Commun: 30, no quota. An old
	// content of 7 bytes is kept by the history.
	u.addFile("a1", u.alexSpace, "", "a.bin", string(make([]byte, 80)))
	u.addFile("a2", u.alexSpace, "", "old.bin", string(make([]byte, 20)))
	u.exec(`UPDATE nodes SET deleted_at = unixepoch(), created_at = 1000 WHERE id = 'a2'`)
	u.addFile("c1", compta.ID, "", "c.bin", string(make([]byte, 95)))
	u.addFile("k1", commun.ID, "", "k.bin", string(make([]byte, 30)))
	u.exec(`INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at) VALUES ('k', 'a1', ?, 7, 1)`, u.alexSpace)

	rec = u.do(http.MethodGet, overviewPath, nil, admin)
	wantStatus(t, rec, http.StatusOK)
	got := decodeJSONBody[overviewBody](t, rec)

	if got.Split.PersonalBytes != 80 || got.Split.TeamBytes != 125 || got.Split.VersionsAndTrashBytes != 27 {
		t.Errorf("split = %+v, want 80 / 125 / 27", got.Split)
	}
	if got.Disk.UsedBytes != 232 || got.Disk.TotalBytes != 2000 || got.Disk.FreeBytes != 1500 {
		t.Errorf("disk = %+v", got.Disk)
	}
	// 80 + 95 + 30 created these 30 days; the trashed one is old.
	if got.Disk.Growth30dBytes == nil || *got.Disk.Growth30dBytes != 205 {
		t.Errorf("growth = %v, want 205", got.Disk.Growth30dBytes)
	}

	// Alex counts the trash: 100 of 100, full (the server's default quota).
	if len(got.TopUsers) != 1 || got.TopUsers[0].Name != "alex" || got.TopUsers[0].UsedBytes != 100 ||
		got.TopUsers[0].LimitBytes == nil || *got.TopUsers[0].LimitBytes != 100 || got.TopUsers[0].State != "full" || got.TopUsers[0].Kind != "user" {
		t.Errorf("topUsers = %+v", got.TopUsers)
	}
	if len(got.TopGroups) != 1 || got.TopGroups[0].Name != "IT" || got.TopGroups[0].UsedBytes != 100 || got.TopGroups[0].LimitBytes != nil || got.TopGroups[0].Kind != "group" {
		t.Errorf("topGroups = %+v", got.TopGroups)
	}
	if len(got.TeamSpaces) != 2 || got.TeamSpaces[0].Name != "Compta" || got.TeamSpaces[0].State != "alert" ||
		got.TeamSpaces[1].Name != "Commun" || got.TeamSpaces[1].LimitBytes != nil || got.TeamSpaces[1].State != "ok" {
		t.Errorf("teamSpaces = %+v", got.TeamSpaces)
	}
	// The full one first, then the alert; a space with no quota is not there.
	if len(got.Watch) != 2 || got.Watch[0].Name != "alex" || got.Watch[0].State != "full" || got.Watch[1].Name != "Compta" || got.Watch[1].Kind != "space" {
		t.Errorf("watch = %+v", got.Watch)
	}

	// A disabled account is ranked but no longer watched.
	u.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, u.alex.ID)
	got = decodeJSONBody[overviewBody](t, u.do(http.MethodGet, overviewPath, nil, admin))
	if len(got.TopUsers) != 1 || len(got.Watch) != 1 || got.Watch[0].Name != "Compta" {
		t.Errorf("disabled: topUsers %+v, watch %+v", got.TopUsers, got.Watch)
	}
}

// The total of the team spaces' card is what its lines add up to, trash
// included, as in their quotas (#298): Split.TeamBytes leaves the trash out.
func TestAdminOverviewTeamSpacesTotalCountsTheTrash(t *testing.T) {
	u := newUploadEnv(t)
	admin := withCookie(u.adminC)
	create := func(name string) teamSpaceJSON {
		rec := u.do(http.MethodPost, tspacePath, map[string]any{"name": name, "access": []any{}}, admin)
		wantStatus(t, rec, http.StatusCreated)
		return decodeJSONBody[teamSpaceJSON](t, rec)
	}
	compta, commun := create("Compta"), create("Commun")
	u.addFile("c1", compta.ID, "", "c.bin", string(make([]byte, 95)))
	u.addFile("c2", compta.ID, "", "trashed.bin", string(make([]byte, 5)))
	u.exec(`UPDATE nodes SET deleted_at = unixepoch() WHERE id = 'c2'`)
	u.addFile("k1", commun.ID, "", "k.bin", string(make([]byte, 30)))

	got := decodeJSONBody[overviewBody](t, u.do(http.MethodGet, overviewPath, nil, admin))
	var lines int64
	for _, e := range got.TeamSpaces {
		lines += e.UsedBytes
	}
	if got.TeamSpacesBytes != 130 || got.TeamSpacesBytes != lines {
		t.Errorf("teamSpacesBytes = %d, lines add up to %d, want 130", got.TeamSpacesBytes, lines)
	}
	if got.Split.TeamBytes != 125 || got.Split.VersionsAndTrashBytes != 5 {
		t.Errorf("split = %+v, want 125 live and 5 in the trash", got.Split)
	}
}

func TestAdminOverviewGrowthNeedsHistory(t *testing.T) {
	u := newUploadEnv(t)
	u.addFile("a1", u.alexSpace, "", "a.bin", "12345")
	rec := u.do(http.MethodGet, overviewPath, nil, withCookie(u.adminC))
	if g := decodeJSONBody[overviewBody](t, rec).Disk.Growth30dBytes; g != nil {
		t.Errorf("growth = %d on a server whose files are all new, want null", *g)
	}
}

func TestAdminOverviewFindings(t *testing.T) {
	u := newUploadEnv(t)
	u.srv.dataDir = t.TempDir()
	u.srv.diskStats = func(string) (uint64, uint64, error) { return 100 * gib, gib, nil } // 1 % free
	got := decodeJSONBody[overviewBody](t, u.do(http.MethodGet, overviewPath, nil, withCookie(u.adminC)))
	var free *checkup.Finding
	for i, f := range got.Findings {
		if f.Status != checkup.Problem && f.Status != checkup.Warning {
			t.Errorf("finding %s is %s: only problems and warnings are listed", f.ID, f.Status)
		}
		if f.ID == "disk.free" {
			free = &got.Findings[i]
		}
	}
	if free == nil || free.Status != checkup.Problem {
		t.Fatalf("findings = %+v, want disk.free as a problem", got.Findings)
	}
	if got.Findings[0].Status != checkup.Problem {
		t.Errorf("problems come first: %+v", got.Findings)
	}
}

func TestAttentionFindings(t *testing.T) {
	in := []checkup.Finding{
		{ID: "a", Status: checkup.OK},
		{ID: "b", Status: checkup.Warning},
		{ID: "c", Status: checkup.Unchecked},
		{ID: "d", Status: checkup.Problem},
		{ID: "e", Status: checkup.Warning},
		{ID: "f", Status: checkup.Problem},
	}
	out := attentionFindings(in)
	var order string
	for _, f := range out {
		order += f.ID
	}
	if order != "dfbe" {
		t.Errorf("order = %q, want dfbe", order)
	}
	if got := attentionFindings(nil); got == nil || len(got) != 0 {
		t.Errorf("attentionFindings(nil) = %#v, want an empty list", got)
	}
}

func TestGrowthOf(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	day := int64(24 * 3600)
	for _, c := range []struct {
		name   string
		oldest int64
		ok     bool
	}{
		{"no file", 0, false},
		{"29 days of history", now.Unix() - 29*day, false},
		{"30 days of history", now.Unix() - 31*day, true},
		{"a year", now.Unix() - 365*day, true},
	} {
		g, ok := growthOf(42, c.oldest, now, 30)
		if ok != c.ok || (ok && g != 42) {
			t.Errorf("%s: growthOf = %d, %v", c.name, g, ok)
		}
	}
}

// The overview never shows what is inside a personal space (an administrator
// sees the room a person takes, not a file name), and it stays quick on a
// big server: 200 people, 10 000 files.
func TestAdminOverviewScaleAndNoFileNames(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 200)
		INSERT INTO users (username, password_hash) SELECT 'person' || i, NULL FROM n`)
	u.exec(`INSERT INTO spaces (name, type, owner_id) SELECT username, 'managed', id FROM users WHERE username LIKE 'person%'`)
	u.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 10000)
		INSERT INTO nodes (id, space_id, name, is_dir, size)
		SELECT 'big' || i, (SELECT id FROM spaces WHERE name = 'person' || (1 + i % 200)), 'SECRET-contract-' || i || '.pdf', 0, 1000 + i FROM n`)

	// Adapted (#337): the best of 3 tries is measured. One try took 2.04 s on
	// a loaded CT, about 70 times the 30 ms of an idle machine. A defect that
	// makes the overview slow, such as a query that grows with the square of
	// the files, is slow on every try.
	//
	// Adapted (1.7.1): the race detector slows the overview about forty-five
	// times (24 ms without it, 1.1 s with it on the same CT), and the CI on
	// GitHub's runners measured 2.0 to 2.2 s at best. A query that grows with
	// the square of the files still takes far longer than 20 s under it.
	limit := 2 * time.Second
	if raceEnabled {
		limit = 20 * time.Second
	}
	var rec *httptest.ResponseRecorder
	best := time.Duration(math.MaxInt64)
	for try := 1; try <= 3 && best > limit; try++ {
		start := time.Now()
		rec = u.do(http.MethodGet, overviewPath, nil, withCookie(u.adminC))
		took := time.Since(start)
		wantStatus(t, rec, http.StatusOK)
		t.Logf("overview with 200 people and 10 000 files, try %d: %v", try, took)
		best = min(best, took)
	}
	if best > limit {
		t.Errorf("overview took %v at best with 10 000 files and 200 people (limit %v)", best, limit)
	}
	body := rec.Body.String()
	for _, leak := range []string{"SECRET", "contract", ".pdf", "big1"} {
		if strings.Contains(body, leak) {
			t.Errorf("the response holds %q: an administrator must not see file names", leak)
		}
	}
	got := decodeJSONBody[overviewBody](t, rec)
	if len(got.TopUsers) != 10 {
		t.Fatalf("topUsers has %d entries, want the 10 largest", len(got.TopUsers))
	}
	for i := 1; i < len(got.TopUsers); i++ {
		if got.TopUsers[i].UsedBytes > got.TopUsers[i-1].UsedBytes {
			t.Errorf("topUsers not sorted at %d: %+v", i, got.TopUsers)
		}
	}
	if got.Split.PersonalBytes != 10000*1000+10000*10001/2 {
		t.Errorf("personalBytes = %d", got.Split.PersonalBytes)
	}
}
