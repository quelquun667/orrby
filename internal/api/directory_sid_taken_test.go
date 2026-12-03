package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// #9: a row "To link" whose SID another directory account carries says so
// (sidTaken, local.directory), and so does a row whose name a directory
// account holds (local.directory): Link cannot work there, and the page does
// not offer it. The server's guard stays: Link still answers 409.
func TestDirectoryConflictsSayWhatLinkCannotDo(t *testing.T) {
	const sid = "S-1-5-21-1-2-3-1104"
	f := &fakeDirectory{verify: func(req addon.VerifyRequest) (addon.VerifyResult, error) {
		return addon.VerifyResult{Status: addon.VerifyOK, Active: true, Member: true,
			User: &addon.DirectoryUser{ExternalID: "g-noe", Username: "noe", SID: sid}}, nil
	}}
	e, admin := newDirEnv(t, f)
	e.exec(`INSERT INTO users (username, source, external_id, directory_sid, disabled, disabled_by)
		VALUES ('old', 'ldap', 'g-old', ?, 1, 'directory')`, sid)
	wantStatus(t, e.login("noe", "Directory-pass1", false), http.StatusUnauthorized)
	alexID := e.createUser(admin, "alex", false)
	louID := e.count(`SELECT id FROM users WHERE username = 'lou'`)
	e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at)
		VALUES ('user', 'ldap', 'g-alex', 'alex', ?, 1), ('user', 'ldap', 'g-lou2', 'lou', ?, 1)`, alexID, louID)
	e.exec(`INSERT INTO groups (name, source, external_id, directory_sid) VALUES ('staff', 'ldap', 'g-staff', 'S-1-5-21-9')`)
	e.exec(`INSERT INTO groups (name, source) VALUES ('team', 'local')`)
	e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at)
		VALUES ('group', 'ldap', 'g-crew', 'crew', (SELECT id FROM groups WHERE name = 'staff'), 1),
		       ('group', 'ldap', 'g-team', 'team', (SELECT id FROM groups WHERE name = 'team'), 1)`)

	rec := e.do(http.MethodGet, "/api/v1/admin/directory/conflicts", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	var list struct {
		Conflicts []struct {
			ID         int    `json:"id"`
			WantedName string `json:"wantedName"`
			SIDTaken   *bool  `json:"sidTaken"`
			Local      *struct {
				Name      string `json:"name"`
				Directory *bool  `json:"directory"`
			} `json:"local"`
		} `json:"conflicts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	want := map[string]struct{ sidTaken, directory bool }{
		"noe":  {true, true},   // old carries noe's SID
		"alex": {false, false}, // a local account holds the name: Link works
		"lou":  {false, true},  // a directory account holds the name
		"crew": {true, true},   // a directory group carries crew's SID
		"team": {false, false}, // a local group holds the name
	}
	ids := map[string]int{}
	for _, c := range list.Conflicts {
		w, ok := want[c.WantedName]
		if !ok || c.SIDTaken == nil || c.Local == nil || c.Local.Directory == nil {
			t.Fatalf("row %+v", c)
		}
		if *c.SIDTaken != w.sidTaken || *c.Local.Directory != w.directory {
			t.Errorf("%s: sidTaken %v, local.directory %v; want %+v", c.WantedName, *c.SIDTaken, *c.Local.Directory, w)
		}
		ids[c.WantedName] = c.ID
		delete(want, c.WantedName)
	}
	if len(want) != 0 {
		t.Errorf("rows missing: %v", want)
	}
	// The guard stays: Link on a row the page no longer offers it for.
	for _, name := range []string{"noe", "lou", "crew"} {
		rec := e.do(http.MethodPost, "/api/v1/admin/directory/conflicts/"+dirItoa(ids[name])+"/link",
			map[string]any{}, withCookie(admin))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"conflict_stale"`) {
			t.Errorf("Link %s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	// And Link still works where the page offers it.
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/directory/conflicts/"+dirItoa(ids["alex"])+"/link",
		map[string]any{}, withCookie(admin)), http.StatusNoContent)
}
