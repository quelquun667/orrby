package addonhost

import (
	"encoding/json"
	"net/http"
	"strings"
)

// The bodies of an erase as the page sends them (#173), shared by the tests
// built with and without the addontest tag.

// seen is the addedAt that the page shows for id now (GET /admin/addons),
// as the field an erase sends: `,"addedAt":"…"`, or "" when id has none
// (no row: the page sends none).
func (e *adminEnv) seen(id string) string {
	e.t.Helper()
	rec := e.do(http.MethodGet, "/api/v1/admin/addons", "", e.admin)
	e.want(rec, http.StatusOK)
	var list struct {
		Addons []struct {
			ID      string  `json:"id"`
			AddedAt *string `json:"addedAt"`
		} `json:"addons"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		e.t.Fatal(err)
	}
	for _, a := range list.Addons {
		if a.ID == id {
			if a.AddedAt == nil {
				return ""
			}
			return `,"addedAt":"` + *a.AddedAt + `"`
		}
	}
	e.t.Fatalf("%s is not in the list", id)
	return ""
}

// erase is the page's change that erases id, chosen now on a card in state
// from (its name typed, its addedAt as the list shows it).
func (e *adminEnv) erase(id, from string) string {
	e.t.Helper()
	return `{"id":"` + id + `","action":"remove","data":"erase","confirmName":"` + id + `","from":"` + from + `"` + e.seen(id) + `}`
}

// erases is the body of POST /admin/addons/apply with these changes.
func (*adminEnv) erases(changes ...string) string {
	return `{"changes":[` + strings.Join(changes, ",") + `]}`
}
