package api

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

func TestSetupMountsRefuseTheDataFolder(t *testing.T) {
	fm := &fakeMounts{spaces: map[int64]*fakeSpace{}, offline: map[int64]bool{}, state: map[int64]space.State{}}
	e := newEnv(t, func(o *Options) {
		o.Mounts = fm
		o.DataDir = filepath.Join(o.MountsDir, "data")
		if err := os.Mkdir(o.DataDir, 0o750); err != nil {
			t.Fatal(err)
		}
	})
	rec := e.do(http.MethodGet, "/api/v1/setup/mounts", nil)
	wantStatus(t, rec, http.StatusOK)
	offered := decodeAs[map[string][]availableMountJSON](t, rec)["mounts"]
	if !slices.ContainsFunc(offered, func(m availableMountJSON) bool { return m.Name == "data" && m.Problem == space.RootIsData }) {
		t.Errorf("offered = %+v, want data with problem is_data", offered)
	}
	body := func(path string) map[string]any {
		b := setupBody("admin")
		b["storage"] = map[string]any{"mode": "both", "backend": "local",
			"mounts": []any{map[string]any{"path": path, "readOnly": true}}}
		return b
	}
	wantError(t, e.do(http.MethodPost, "/api/v1/setup", body(filepath.Join(e.mounts, "data"))), http.StatusUnprocessableEntity, "validation")
	wantStatus(t, e.do(http.MethodPost, "/api/v1/setup", body(filepath.Join(e.mounts, "music"))), http.StatusCreated)
	var id int64
	if err := e.db.QueryRowContext(t.Context(), `SELECT s.id FROM spaces s JOIN mounts m ON m.space_id = s.id WHERE s.type = 'mounted' AND s.read_only = 1`).Scan(&id); err != nil {
		t.Fatalf("no mounts row for the mounted space: %v", err)
	}
	if !fm.called("add:" + strconv.FormatInt(id, 10)) {
		t.Errorf("the first scan was not started after setup: %v", fm.calls)
	}
	if n := e.count(`SELECT count(*) FROM acl_entries WHERE space_id = ?`, id); n != 0 {
		t.Errorf("%d access entries on a new mounted space, want none (admins only)", n)
	}
}
