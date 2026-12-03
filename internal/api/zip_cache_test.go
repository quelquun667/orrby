package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// #329: a public zip keeps the folders it read on the way up, never its
// files (about 5 MB for 50,000 entries before). Each file is vetted as
// streamZip vets it, then the zip is sent whole, files and all.
func TestPublicZipKeepsOnlyFolders(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.newTeamSpace()
	f.addNode("docs", 200, "", "Docs", true)
	f.addNode("sub", 200, "docs", "Sub", true)
	const n = 20
	for i := range n {
		f.addFile("f"+strconv.Itoa(i), 200, "sub", "f"+strconv.Itoa(i)+".txt", "data")
	}
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "docs"})
	row, err := f.srv.q.GetShareLink(t.Context(), l.Link.ID)
	if err != nil {
		t.Fatal(err)
	}
	z := f.srv.newLinkZip(row)
	for i := range n {
		node, err := f.srv.q.GetNode(t.Context(), "f"+strconv.Itoa(i))
		if err != nil {
			t.Fatal(err)
		}
		if err := z.vet(t.Context(), zipEntry{Path: "sub/" + node.Name, Node: node}); err != nil {
			t.Fatalf("vet %s: %v", node.Name, err)
		}
	}
	if len(z.folders) != 2 {
		t.Errorf("the zip keeps %d nodes, want the 2 folders (docs, sub)", len(z.folders))
	}
	for id := range z.folders {
		if id != "docs" && id != "sub" {
			t.Errorf("the zip keeps %s, which is not a folder", id)
		}
	}
	// The zip itself sends every file.
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/public/"+l.token+"/zip?folder=sub", nil))
	wantStatus(t, rec, http.StatusOK)
	if got := len(readZip(t, rec)); got != n+1 {
		t.Errorf("the zip holds %d entries, want %d (the folder and its files)", got, n+1)
	}
}
