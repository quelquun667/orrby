package api

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/quelquun667/orrby/internal/checkup"
)

func TestSetupCheckupJudgesThePlannedFolders(t *testing.T) {
	se := newStorageEnv(t, "")
	music := filepath.Join(se.mounts, "music")
	deeper := filepath.Join(se.mounts, "music", "x")
	rep := decodeInto[checkup.Report](t, se.do(http.MethodPost, "/api/v1/setup/checkup", map[string]any{"backend": "local",
		"mounts": []map[string]any{{"path": music, "readOnly": true}, {"path": deeper, "readOnly": false}}}))
	for _, c := range []struct {
		id     string
		status checkup.Status
		reason string
	}{
		{"mount.1.present", checkup.OK, ""},
		{"mount.1.readable", checkup.OK, ""},
		{"mount.1.writable", checkup.Unchecked, "read_only_space"},
		{"mount.1.data_dir", checkup.OK, ""},
		{"mount.2.present", checkup.Problem, "missing"},
		{"mount.2.writable", checkup.Unchecked, "skipped"},
	} {
		if f := findingOf(rep.Findings, c.id); f.Status != c.status || f.Reason != c.reason {
			t.Errorf("%s = %s %q, want %s %q", c.id, f.Status, f.Reason, c.status, c.reason)
		}
	}
	if f := findingOf(rep.Findings, "mount.1.present"); f.Params["path"] != music || f.Params["name"] != "music" {
		t.Errorf("mount.1.present params = %v, want the path and the name", f.Params)
	}
	for _, id := range []string{"mount.1.indexed", "mount.1.watch", "mount.2.indexed"} {
		if f := findingOf(rep.Findings, id); f.ID != "" {
			t.Errorf("a folder not mounted yet has %s: %+v", id, f)
		}
	}
	many := make([]map[string]any, maxCheckedMounts+1)
	for i := range many {
		many[i] = map[string]any{"path": music}
	}
	wantError(t, se.do(http.MethodPost, "/api/v1/setup/checkup", map[string]any{"backend": "local", "mounts": many}),
		http.StatusUnprocessableEntity, "validation")
}
