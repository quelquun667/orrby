package api

import (
	"net/http"
	"testing"
)

// A passage shows no date, count or mark at any level; a folder open to
// the person keeps every field, among the children and as the folder of its
// own listing, even below a closed root (found by the counter-check of #336).
func TestPassageAndOpenFolderFields(t *testing.T) {
	t.Parallel()
	f := deepWorld(t)
	// A second open folder at the root of the way, with a mark and dates.
	f.addNode("r-open", 200, "", "Open", true)
	f.addNode("r-open-sub", 200, "r-open", "Sub2", true)
	f.grant("r-open", "write")
	f.exec(`UPDATE nodes SET created_at = 1000000000, updated_at = 1234567890 WHERE id IN ('r-open', 'r-open-sub')`)
	for _, id := range []string{"r-svc", "r-sub", "r-open"} {
		f.exec(`INSERT INTO favorites (user_id, node_id) VALUES (?, ?)`, f.alex.ID, id)
	}
	for _, path := range []string{"/api/v1/spaces/200/children", "/api/v1/nodes/r-svc/children", "/api/v1/nodes/r-sub/children"} {
		got := passageNodes(t, f, path)
		for id, n := range got {
			if id == "r-open" {
				continue
			}
			if n["passage"] == true {
				wantPassage(t, path+" "+id, n)
			}
		}
	}
	root := passageNodes(t, f, "/api/v1/spaces/200/children")
	open := root["r-open"]
	for _, k := range []string{"createdAt", "modifiedAt", "childCount", "spaceId", "parentId", "name", "isDir", "size", "mime", "thumbnail", "favorite", "linkedByMe", "shared"} {
		if _, ok := open[k]; !ok {
			t.Errorf("open folder lacks field %s: %v", k, open)
		}
	}
	if open["passage"] != nil || open["favorite"] != true || open["childCount"] != float64(1) || open["createdAt"] == "" {
		t.Errorf("open folder fields wrong: %v", open)
	}
	// Open folder as the folder of its listing.
	rec := f.do(http.MethodGet, "/api/v1/nodes/r-open/children", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	op := passageNodes(t, f, "/api/v1/nodes/r-open/children")
	if fo := op["folder"]; fo["passage"] != nil || fo["createdAt"] == "" || fo["modifiedAt"] == "" || fo["favorite"] != true || fo["childCount"] == nil {
		t.Errorf("open folder as folder lost fields: %v", fo)
	}
	// HR (open, below two passages): children and folder normal.
	hr := passageNodes(t, f, "/api/v1/nodes/r-hr/children")
	if fo := hr["folder"]; fo["passage"] != nil || fo["createdAt"] == "" || fo["childCount"] == nil {
		t.Errorf("HR folder lost fields: %v", fo)
	}
}
