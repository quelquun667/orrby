package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// TestPutNodeAccessResolvesTheNodeFirst: a node the caller may not see
// answers 404 whatever the body holds, so a 422 never tells it exists.
func TestPutNodeAccessResolvesTheNodeFirst(t *testing.T) {
	w := newAccessWorld(t)
	for name, body := range map[string]any{
		"no flags":       map[string]any{"entries": []any{}},
		"a none entry":   accessBody(true, false, "", entry("user", w.kimID, "none")),
		"no such user":   accessBody(true, false, "", entry("user", 999, "read")),
		"cut, no onCut":  accessBody(false, false, ""),
		"a valid change": accessBody(true, false, "", entry("user", w.kimID, "read")),
	} {
		for _, id := range []string{"board", "nope"} {
			rec := w.do(http.MethodPut, "/api/v1/nodes/"+id+"/access", body, withCookie(w.alexC))
			if d := wantError(t, rec, http.StatusNotFound, "not_found"); d.Fields != nil {
				t.Errorf("%s on %s: fields %v", name, id, d.Fields)
			}
		}
		// Below full on a node one sees: 403 before the body, too.
		wantError(t, w.do(http.MethodPut, "/api/v1/nodes/plan/access", body, withCookie(w.kimC)), http.StatusForbidden, "forbidden")
	}
}

// TestPrincipalsIgnoreTrashedFullEntry: a "Full control" entry on a node in
// the trash no longer opens GET /principals.
func TestPrincipalsIgnoreTrashedFullEntry(t *testing.T) {
	w := newAccessWorld(t)
	list := func() *httptest.ResponseRecorder {
		return w.do(http.MethodGet, "/api/v1/principals?q=", nil, withCookie(w.kimC))
	}
	wantStatus(t, list(), http.StatusOK) // witness: kim has full on Board
	wantStatus(t, w.do(http.MethodDelete, "/api/v1/nodes/board", nil, withCookie(w.adminC)), http.StatusNoContent)
	wantError(t, list(), http.StatusForbidden, "forbidden")
	// A full entry on the root of a shared space counts (no node).
	w.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'full')`, w.kimID)
	wantStatus(t, list(), http.StatusOK)
}

// TestFolderPermsLeakZipSelection: downloading several items at once, one
// of them hidden, gives only the reachable ones.
func TestFolderPermsLeakZipSelection(t *testing.T) {
	t.Parallel()
	w := newLeakWorld(t)
	for _, ids := range [][]string{{w.plan, w.sfile}, {w.plan, w.secret}, {w.plan, w.vault, w.cfile}} {
		rec := w.zipFetch(w.alexC, ids...)
		if rec.Code != http.StatusOK {
			wantStatus(t, rec, http.StatusNotFound)
			w.noLeak("refused zip of a selection", rec.Body.String())
			continue
		}
		names := zipNames(readZip(t, rec))
		w.noLeak("zip of a selection", names)
		if !strings.Contains(names, "plan-public.txt") {
			t.Errorf("witness: the selection's zip misses plan-public.txt: %s", names)
		}
	}
}

// TestFolderPermsUploadNeedsMoreThanRead: with read only on a folder, an
// upload into it and a "Replace" of one of its files are refused.
func TestFolderPermsUploadNeedsMoreThanRead(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	u.exec(`INSERT INTO spaces (id, name, type, read_only) VALUES (200, 'Team', 'managed', 0)`)
	u.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, u.alex.ID)
	closed, inside := uuid.NewString(), uuid.NewString()
	u.addNode(closed, 200, "", "Ferme", true)
	u.addFile(inside, 200, closed, "zorglub.txt", "before")
	u.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = ?`, closed)
	u.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, ?, 'user', ?, 'read')`, closed, u.alex.ID)

	if rec := u.create(u.alexC, 4, tusMeta("spaceId", "200", "parentId", closed, "filename", "sent.txt")); rec.Code == http.StatusCreated {
		t.Error("alex may send into a folder he only reads")
	}
	if rec := u.create(u.alexC, 4, tusMeta("spaceId", "200", "parentId", closed, "filename", "zorglub.txt", metaReplace, inside)); rec.Code == http.StatusCreated {
		t.Error("alex may replace a file of a folder he only reads")
	}
	if n := u.count(`SELECT count(*) FROM nodes WHERE parent_id = ?`, closed); n != 1 {
		t.Errorf("the read-only folder holds %d nodes, want 1", n)
	}
	// Witness: with write on the folder, the same upload starts.
	u.exec(`UPDATE acl_entries SET level = 'write' WHERE node_id = ?`, closed)
	wantStatus(t, u.create(u.alexC, 4, tusMeta("spaceId", "200", "parentId", closed, "filename", "sent.txt")), http.StatusCreated)
}
