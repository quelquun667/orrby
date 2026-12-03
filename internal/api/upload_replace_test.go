package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// replaceEnv uploads into Alex's personal space, whose history records
// when recording is set.
type replaceEnv struct {
	*uploadEnv
}

func newReplaceEnv(t *testing.T) *replaceEnv {
	t.Helper()
	return &replaceEnv{newUploadEnv(t)}
}

// record starts (1) or stops (0) the history of Alex's space, as Enable and
// Disable would.
func (r *replaceEnv) record(on int) {
	r.t.Helper()
	r.exec(`INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (?, ?, 0)
		ON CONFLICT (space_id) DO UPDATE SET recording = excluded.recording`, r.alexSpace, on)
}

// send uploads data under name into Alex's root, replacing replaceID when
// it is not "", and returns the node id the finish answered.
func (r *replaceEnv) send(name, data, replaceID string) string {
	r.t.Helper()
	extra := []string{"filetype", "text/plain"}
	if replaceID != "" {
		extra = append(extra, metaReplace, replaceID)
	}
	loc := r.mustCreate(r.alexC, len(data), r.alexMeta(name, extra...))
	rec := r.patch(r.alexC, loc, 0, data)
	wantStatus(r.t, rec, http.StatusNoContent)
	return rec.Header().Get(headerNodeID)
}

func (r *replaceEnv) str(query string, args ...any) string {
	r.t.Helper()
	var s string
	if err := r.db.QueryRowContext(r.t.Context(), query, args...).Scan(&s); err != nil {
		r.t.Fatalf("%s: %v", query, err)
	}
	return s
}

func (r *replaceEnv) keyOf(id string) string {
	r.t.Helper()
	return r.str(`SELECT object_key FROM nodes WHERE id = ?`, id)
}

func (r *replaceEnv) stored(key string) bool {
	_, err := os.Stat(filepath.Join(r.blobDir, "objects", key[:2], key))
	return err == nil
}

// TestReplaceMakesANewVersion: with the history recording, "Replace" keeps
// the node (id, favorite, link, access entry, place) and gives it the new
// content; the old one is an old version, its object kept.
func TestReplaceMakesANewVersion(t *testing.T) {
	t.Parallel()
	r := newReplaceEnv(t)
	id := r.send("notes.txt", "first", "")
	oldKey := r.keyOf(id)
	r.record(1)
	r.exec(`INSERT INTO favorites (user_id, node_id) VALUES (?, ?)`, r.alex.ID, id)
	r.exec(`INSERT INTO addons (id) VALUES ('notes')`)
	r.exec(`INSERT INTO node_links (addon_id, object_id, node_id, space_id, created_by) VALUES ('notes', 'n1', ?, ?, ?)`,
		id, r.alexSpace, r.alex.ID)
	r.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, ?, 'user', ?, 'read')`,
		r.alexSpace, id, r.admin.ID)
	r.exec(`INSERT INTO thumbnails (node_id, size, object_key) VALUES (?, 256, 'thumb-old')`, id)
	r.exec(`UPDATE nodes SET thumb_state = 'ready' WHERE id = ?`, id)
	r.clock = r.clock.Add(time.Hour)

	got := r.send("notes.txt", "second version", id)
	if got != id {
		t.Fatalf("replace answered node %q, want the same node %q", got, id)
	}
	r.wantNode(id, "notes.txt", "second version", "text/plain")
	newKey := r.keyOf(id)
	if newKey == oldKey {
		t.Fatal("the node kept its old object key")
	}
	if n := r.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, r.alexSpace); n != 1 {
		t.Errorf("nodes in the space = %d, want 1 (nothing created, nothing trashed)", n)
	}
	if n := r.count(`SELECT count(*) FROM history_blobs WHERE object_key = ? AND node_id = ? AND size = 5`, oldKey, id); n != 1 {
		t.Error("the old content is not an old version (history_blobs)")
	}
	if n := r.count(`SELECT count(*) FROM node_history WHERE node_id = ? AND kind = 'content' AND object_key = ? AND size = 14`,
		id, newKey); n != 1 {
		t.Errorf("content lines = %d, want 1", n)
	}
	if n := r.count(`SELECT count(*) FROM node_events WHERE node_id = ? AND type = 'update' AND object_key = ? AND user_id = ?`,
		id, newKey, r.alex.ID); n != 1 {
		t.Errorf("update events naming the new key = %d, want 1", n)
	}
	for what, q := range map[string]string{
		"favorite":     `SELECT count(*) FROM favorites WHERE node_id = ?`,
		"link":         `SELECT count(*) FROM node_links WHERE node_id = ?`,
		"access entry": `SELECT count(*) FROM acl_entries WHERE node_id = ?`,
	} {
		if r.count(q, id) != 1 {
			t.Errorf("the %s of the file is gone", what)
		}
	}
	if !r.stored(oldKey) {
		t.Error("the old object was deleted")
	}
	if n := r.count(`SELECT count(*) FROM nodes WHERE id = ? AND updated_at = ? AND thumb_state = 'none'`, id, r.clock.Unix()); n != 1 {
		t.Error("the date or the thumbnail state was not updated")
	}
	if n := r.count(`SELECT count(*) FROM thumbnails WHERE node_id = ?`, id); n != 0 {
		t.Error("the thumbnails of the old content are still there")
	}
}

// TestReplaceSameContentKeepsTheDigest: the same bytes sent again get the
// same digest, which nodes_sha256_change would take for a stale one.
func TestReplaceSameContentKeepsTheDigest(t *testing.T) {
	t.Parallel()
	r := newReplaceEnv(t)
	id := r.send("a.txt", "same", "")
	sum := r.str(`SELECT coalesce(sha256, '') FROM nodes WHERE id = ?`, id)
	if sum == "" {
		t.Fatal("an upload without its digest")
	}
	r.record(1)
	r.send("a.txt", "same", id)
	if got := r.str(`SELECT coalesce(sha256, '') FROM nodes WHERE id = ?`, id); got != sum {
		t.Errorf("sha256 = %q, want %q", got, sum)
	}
	if n := r.count(`SELECT count(*) FROM node_history WHERE node_id = ? AND kind = 'content' AND sha256 = ?`, id, sum); n != 1 {
		t.Error("the content line lacks the digest")
	}
}

// TestReplaceWithoutHistoryTrashes: not recording (no row, or stopped), the
// old file goes to the trash and a new one takes the name, as before.
func TestReplaceWithoutHistoryTrashes(t *testing.T) {
	t.Parallel()
	for _, stopped := range []bool{false, true} {
		r := newReplaceEnv(t)
		id := r.send("notes.txt", "first", "")
		if stopped {
			r.record(0)
		}
		got := r.send("notes.txt", "second", id)
		if got == id || got == "" {
			t.Fatalf("stopped=%v: answered %q, want a new node", stopped, got)
		}
		r.wantNode(got, "notes.txt", "second", "text/plain")
		if n := r.count(`SELECT count(*) FROM nodes WHERE id = ? AND deleted_at IS NOT NULL AND trash_batch IS NOT NULL AND size = 5`, id); n != 1 {
			t.Errorf("stopped=%v: the old file is not in the trash", stopped)
		}
		if n := r.count(`SELECT count(*) FROM node_events WHERE node_id = ? AND type = 'delete'`, id); n != 1 {
			t.Errorf("stopped=%v: no delete event", stopped)
		}
		if n := r.count(`SELECT count(*) FROM history_blobs`); n != 0 {
			t.Errorf("stopped=%v: history_blobs has %d rows", stopped, n)
		}
	}
}

// TestReplaceOfAnotherFileIsNotDone: the named node must be the file of
// that name in the target folder; anything else creates a new file, and a
// node the uploader may not change is refused at the creation.
func TestReplaceOfAnotherFileIsNotDone(t *testing.T) {
	t.Parallel()
	r := newReplaceEnv(t)
	r.record(1)
	id := r.send("a.txt", "aaa", "")
	got := r.send("b.txt", "bbb", id) // another name
	if got == id || r.count(`SELECT count(*) FROM nodes WHERE id = ? AND size = 3 AND deleted_at IS NULL`, id) != 1 {
		t.Fatal("a file of another name was replaced")
	}
	got = r.send("c.txt", "ccc", "no-such-node")
	r.wantNode(got, "c.txt", "ccc", "text/plain")
	// The admin's file, which Alex only reads.
	r.addNode("theirs", r.adminSpace, "", "x.txt", false)
	r.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, NULL, 'user', ?, 'read')`,
		r.adminSpace, r.alex.ID)
	got = r.send("x.txt", "x", "theirs") // into Alex's space: not the same folder
	if got == "theirs" {
		t.Fatal("a file of another space was replaced")
	}
	// A file of a shared space that Alex may read only, in a folder where
	// Alex may write: replacing it is refused, as trashing it is.
	r.exec(`INSERT INTO spaces (id, name, type, read_only) VALUES (200, 'Team', 'managed', 0)`)
	r.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`,
		r.alex.ID)
	r.addNode("ro", 200, "", "ro.txt", false)
	r.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = 'ro'`)
	r.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'ro', 'user', ?, 'read')`,
		r.alex.ID)
	r.exec(`INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (200, 1, 0)`)
	// Refused at the creation, before every byte is sent.
	wantError(t, r.create(r.alexC, 2, tusMeta("spaceId", "200", "filename", "ro.txt", metaReplace, "ro")), http.StatusForbidden, "forbidden")
	if n := r.count(`SELECT count(*) FROM nodes WHERE name LIKE 'ro%'`); n != 1 {
		t.Errorf("files named ro = %d, want 1", n)
	}
}

// TestReplaceInMountedSpace: "Replace" in a mounted space puts the old file
// in the space's trash and the new one takes its name (owner's decision,
// 2026-11-15: Replace trashes the old file), and a mounted space never
// records, even with a history row.
func TestReplaceInMountedSpace(t *testing.T) {
	t.Parallel()
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	m.exec(`INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (?, 1, 0)`, id)
	wantStatus(t, m.tusSend(m.alexC, id, "", "a.txt", "one"), http.StatusNoContent)
	var old string
	if err := m.db.QueryRowContext(t.Context(), `SELECT id FROM nodes WHERE space_id = ? AND name = 'a.txt'`, id).Scan(&old); err != nil {
		t.Fatal(err)
	}
	rec := m.do(http.MethodPost, uploadBasePath, nil, tusOpts(m.alexC, withHeader("Upload-Length", "3"),
		withHeader("Upload-Metadata", tusMeta("spaceId", strconv.FormatInt(id, 10), "filename", "a.txt", metaReplace, old)))...)
	wantStatus(t, rec, http.StatusCreated)
	wantStatus(t, m.do(http.MethodPatch, rec.Header().Get("Location"), "two", tusOpts(m.alexC,
		withHeader("Content-Type", "application/offset+octet-stream"), withHeader("Upload-Offset", "0"))...), http.StatusNoContent)
	if b, _ := os.ReadFile(filepath.Join(m.mounts, "music/a.txt")); string(b) != "two" {
		t.Errorf("a.txt = %q, want the new content", b)
	}
	if n := m.count(`SELECT count(*) FROM nodes WHERE id = ? AND deleted_at IS NOT NULL`, old); n != 1 {
		t.Error("the replaced node of a mounted space is not in its trash")
	}
	if n := m.count(`SELECT (SELECT count(*) FROM node_history) + (SELECT count(*) FROM history_blobs)`); n != 0 {
		t.Errorf("history rows for a mounted space: %d", n)
	}
}

// TestReplaceConcurrent: two "Replace" of the same file finishing at once
// both land, one after the other: both earlier contents are old versions,
// the node names the last one, no object is lost.
func TestReplaceConcurrent(t *testing.T) {
	t.Parallel()
	r := newReplaceEnv(t)
	id := r.send("notes.txt", "first", "")
	first := r.keyOf(id)
	r.record(1)
	gated := newGated(r.srv.storage)
	arrived := make(chan struct{}, 2)
	gated.onPut = func(string) { arrived <- struct{}{} }
	r.srv.storage = gated
	locA := r.mustCreate(r.alexC, 3, r.alexMeta("notes.txt", metaReplace, id))
	locB := r.mustCreate(r.alexC, 3, r.alexMeta("notes.txt", metaReplace, id))
	done := make(chan *httptest.ResponseRecorder, 2)
	go func() { done <- r.patch(r.alexC, locA, 0, "AAA") }()
	go func() { done <- r.patch(r.alexC, locB, 0, "BBB") }()
	<-arrived
	<-arrived
	close(gated.release)
	for range 2 {
		rec := <-done
		wantStatus(t, rec, http.StatusNoContent)
		if got := rec.Header().Get(headerNodeID); got != id {
			t.Errorf("a finish answered %q, want %q", got, id)
		}
	}
	last := r.keyOf(id)
	if n := r.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, r.alexSpace); n != 1 {
		t.Errorf("nodes = %d, want 1", n)
	}
	if n := r.count(`SELECT count(*) FROM history_blobs WHERE node_id = ? AND object_key <> ?`, id, last); n != 2 {
		t.Errorf("old versions = %d, want 2 (the first content and the loser)", n)
	}
	if n := r.count(`SELECT count(*) FROM history_blobs WHERE object_key = ?`, first); n != 1 {
		t.Error("the first content is not an old version")
	}
	if n := r.count(`SELECT count(*) FROM node_history WHERE node_id = ? AND kind = 'content'`, id); n != 2 {
		t.Errorf("content lines = %d, want 2", n)
	}
	for _, k := range []string{first, last} {
		if !r.stored(k) {
			t.Errorf("object %s is gone", k)
		}
	}
	if n := r.count(`SELECT count(*) FROM upload_intents`); n != 0 {
		t.Errorf("upload intents left: %d", n)
	}
}

// TestReplaceQuota: the old content of a file replaced in place counts in
// no quota (owner's decision, 2026-11-19): the creation leaves it out, and
// the space used after is the new size only. Without the history the old
// file goes to the trash, which counts: the same upload does not fit.
func TestReplaceQuota(t *testing.T) {
	t.Parallel()
	r := newReplaceEnv(t)
	r.exec(`UPDATE users SET quota_bytes = 100 WHERE id = ?`, r.alex.ID)
	id := r.send("big.bin", strings.Repeat("a", 60), "")
	wantError(t, r.create(r.alexC, 70, r.alexMeta("big.bin", metaReplace, id)), http.StatusRequestEntityTooLarge, "quota_exceeded")
	r.record(1)
	r.send("big.bin", strings.Repeat("b", 70), id)
	if n := r.count(`SELECT CAST(sum(size) AS INTEGER) FROM nodes WHERE space_id = ?`, r.alexSpace); n != 70 {
		t.Errorf("space used = %d, want 70", n)
	}
	// The credit is only the replaced file's: 70 - 70 + 101 does not fit.
	wantError(t, r.create(r.alexC, 101, r.alexMeta("big.bin", metaReplace, id)), http.StatusRequestEntityTooLarge, "quota_exceeded")
	r.mustCreate(r.alexC, 100, r.alexMeta("big.bin", metaReplace, id))
	// Both refused replaces count in upload.refused (#277).
	if n := r.count(`SELECT count(*) FROM audit_log WHERE action = 'upload.refused'
		AND json_extract(details, '$.reason') = 'quota'`); n != 2 {
		t.Errorf("refused uploads logged = %d, want 2", n)
	}
}

// TestReplaceQuotaTwoCreditsAreSafe: the credit is read outside the finish's
// transaction, so two uploads replacing the same file each get it. That
// cannot put the space over its quota: a replace leaves one content, so
// whichever finishes last, the space ends with the other files and one new
// size, and every check counted the earlier uploads' sizes in full. The
// finish checks the quota with the same credit, so the property is on the
// end state.
func TestReplaceQuotaTwoCreditsAreSafe(t *testing.T) {
	t.Parallel()
	for _, aFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("a first %v", aFirst), func(t *testing.T) {
			t.Parallel()
			r := newReplaceEnv(t)
			r.exec(`UPDATE users SET quota_bytes = 200 WHERE id = ?`, r.alex.ID)
			r.send("keep.bin", strings.Repeat("k", 80), "")
			id := r.send("big.bin", strings.Repeat("a", 60), "")
			r.record(1)
			// Used 140: A (100) fits with the credit (80 + 100), and B (20)
			// fits with the credit again (80 + 100 + 20 = 200, the limit).
			locA := r.mustCreate(r.alexC, 100, r.alexMeta("big.bin", metaReplace, id))
			locB := r.mustCreate(r.alexC, 20, r.alexMeta("big.bin", metaReplace, id))
			// A third one does not: one byte over.
			wantError(t, r.create(r.alexC, 1, r.alexMeta("big.bin", metaReplace, id)), http.StatusRequestEntityTooLarge, "quota_exceeded")
			a, b := strings.Repeat("A", 100), strings.Repeat("B", 20)
			order := []func(){
				func() { wantStatus(t, r.patch(r.alexC, locA, 0, a), http.StatusNoContent) },
				func() { wantStatus(t, r.patch(r.alexC, locB, 0, b), http.StatusNoContent) },
			}
			if !aFirst {
				order[0], order[1] = order[1], order[0]
			}
			order[0]()
			order[1]()
			if n := r.count(`SELECT CAST(sum(size) AS INTEGER) FROM nodes WHERE space_id = ?`, r.alexSpace); n > 200 {
				t.Errorf("space used = %d, over the quota of 200", n)
			}
		})
	}
}

// TestReplaceSweepKeepsTheNewKey: the orphan sweep keeps an object named by
// an event; the update event names the new key, so a content replaced
// twice keeps all three objects.
func TestReplaceSweepKeepsTheNewKey(t *testing.T) {
	t.Parallel()
	r := newReplaceEnv(t)
	r.srv.markStorageAtStart(t.Context())
	id := r.send("notes.txt", "one", "")
	k0 := r.keyOf(id)
	r.record(1)
	r.send("notes.txt", "two", id)
	k1 := r.keyOf(id)
	r.send("notes.txt", "three", id)
	k2 := r.keyOf(id)
	stray := "00000000-0000-4000-8000-000000000001"
	if _, err := r.srv.storage.Put(t.Context(), stray, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	old := r.clock.Add(-48 * time.Hour)
	for _, k := range []string{k0, k1, k2, stray} {
		if err := os.Chtimes(filepath.Join(r.blobDir, "objects", k[:2], k), old, old); err != nil {
			t.Fatal(err)
		}
	}
	r.srv.sweepOrphans(t.Context())
	if r.stored(stray) {
		t.Fatal("the sweep did not run: a stray object is still there")
	}
	for _, k := range []string{k0, k1, k2} {
		if !r.stored(k) {
			t.Errorf("object %s was swept", k)
		}
	}
}

// TestReplaceWhoseIntentWasTaken: the content changes in the transaction
// that checks the upload intent. When the cleanup took the intent (the
// object may be gone), the node keeps its old content, no version is made,
// and the next request finishes the upload again under a new key.
func TestReplaceWhoseIntentWasTaken(t *testing.T) {
	t.Parallel()
	r := newReplaceEnv(t)
	id := r.send("notes.txt", "first", "")
	oldKey := r.keyOf(id)
	r.record(1)
	gated := newGated(r.srv.storage)
	var taken string
	gated.onPut = func(key string) {
		if taken == "" {
			taken = key
			if err := intentToPendingDelete(context.Background(), r.srv.q, key, r.clock); err != nil {
				t.Error(err)
			}
		}
	}
	close(gated.release)
	r.srv.storage = gated
	loc := r.mustCreate(r.alexC, 6, r.alexMeta("notes.txt", metaReplace, id))
	wantError(t, r.patch(r.alexC, loc, 0, "second"), http.StatusInternalServerError, "internal")
	if r.keyOf(id) != oldKey || r.count(`SELECT count(*) FROM history_blobs`) != 0 ||
		r.count(`SELECT count(*) FROM node_events WHERE type = 'update'`) != 0 {
		t.Fatal("the node changed although its new object may be gone")
	}
	rec := r.head(r.alexC, loc)
	wantStatus(t, rec, http.StatusOK)
	if rec.Header().Get(headerNodeID) != id {
		t.Fatalf("the second finish answered %q, want %q", rec.Header().Get(headerNodeID), id)
	}
	r.wantNode(id, "notes.txt", "second", "text/plain")
	if k := r.keyOf(id); k == taken || k == oldKey {
		t.Errorf("node key = %s, want a third key", k)
	}
}

// TestReplaceCreditIsCheckedAgainWhenNotReplaced: the creation leaves the
// replaced file's size out of the quota; when the finish does not replace
// it in place (renamed, trashed, history stopped meanwhile), the new file
// counts in full and must fit: 413 quota_exceeded, the space stays within
// its quota.
func TestReplaceCreditIsCheckedAgainWhenNotReplaced(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, change string }{
		{"renamed", `UPDATE nodes SET name = 'old.bin' WHERE id = ?`},
		{"trashed", `UPDATE nodes SET deleted_at = unixepoch(), trash_batch = 'b' WHERE id = ?`},
		{"history stopped", ``},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newReplaceEnv(t)
			r.exec(`UPDATE users SET quota_bytes = 100 WHERE id = ?`, r.alex.ID)
			id := r.send("big.bin", strings.Repeat("a", 60), "")
			r.record(1)
			loc := r.mustCreate(r.alexC, 100, r.alexMeta("big.bin", metaReplace, id))
			if c.change == "" {
				r.record(0)
			} else {
				r.exec(c.change, id)
			}
			wantError(t, r.patch(r.alexC, loc, 0, strings.Repeat("b", 100)), http.StatusRequestEntityTooLarge, "quota_exceeded")
			if n := r.count(`SELECT CAST(sum(size) AS INTEGER) FROM nodes WHERE space_id = ?`, r.alexSpace); n > 100 {
				t.Errorf("space used = %d, over the quota of 100", n)
			}
		})
	}
}

// TestReplaceCreditCannotBeRepeated: renaming the file after each creation
// and starting again does not climb past the quota, round after round.
func TestReplaceCreditCannotBeRepeated(t *testing.T) {
	t.Parallel()
	r := newReplaceEnv(t)
	r.exec(`UPDATE users SET quota_bytes = 100 WHERE id = ?`, r.alex.ID)
	r.record(1)
	id := r.send("f.bin", strings.Repeat("a", 100), "")
	for round := 1; round <= 3; round++ {
		loc := r.mustCreate(r.alexC, 100, r.alexMeta("f.bin", metaReplace, id))
		r.exec(`UPDATE nodes SET name = 'old' || ? WHERE id = ?`, round, id)
		wantError(t, r.patch(r.alexC, loc, 0, strings.Repeat("b", 100)), http.StatusRequestEntityTooLarge, "quota_exceeded")
		if n := r.count(`SELECT CAST(sum(size) AS INTEGER) FROM nodes WHERE space_id = ?`, r.alexSpace); n != 100 {
			t.Fatalf("round %d: space used = %d, want 100", round, n)
		}
		r.exec(`UPDATE nodes SET name = 'f.bin' WHERE id = ?`, id)
	}
}

// TestReplaceNoCreditInSharedSpace: in a shared space the upload counts in
// the uploader's quota, whose used bytes leave the shared space out: the
// replaced file's size is no credit.
// A file of a team space replaced in place leaves the space's own quota
// (owner's decision, 2026-11-25: a team space counts in its own quota), so
// its size is a credit there, as in a personal space.
func TestReplaceCreditInTeamSpace(t *testing.T) {
	t.Parallel()
	r := newReplaceEnv(t)
	r.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	r.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, r.alex.ID)
	team := func(name string, extra ...string) string {
		return tusMeta(append([]string{"spaceId", "200", "filename", name}, extra...)...)
	}
	loc := r.mustCreate(r.alexC, 95, team("t.bin", "filetype", "text/plain"))
	rec := r.patch(r.alexC, loc, 0, strings.Repeat("t", 95))
	wantStatus(t, rec, http.StatusNoContent)
	id := rec.Header().Get(headerNodeID)
	r.send("p.bin", strings.Repeat("p", 90), "")
	r.exec(`UPDATE users SET quota_bytes = 100 WHERE id = ?`, r.alex.ID)
	r.exec(`UPDATE spaces SET quota_bytes = 100 WHERE id = 200`)
	// Without the replace, 95 + 100 does not fit in the space's 100.
	wantError(t, r.create(r.alexC, 100, team("t.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	r.exec(`INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (200, 1, 0)`)
	// Replaced in place, the 95 bytes leave the space's quota: 100 fits.
	r.mustCreate(r.alexC, 100, team("t.bin", metaReplace, id))
}

// TestReplaceDropsThePreviewJobOfTheOldContent: an image with a preview
// still queued, replaced by a PDF (which needs none), leaves no job: the
// worker would otherwise render the old content for the new one.
func TestReplaceDropsThePreviewJobOfTheOldContent(t *testing.T) {
	t.Parallel()
	r := newReplaceEnv(t)
	r.record(1)
	png := "\x89PNG\r\n\x1a\n" + strings.Repeat("\x00", 32)
	id := r.send("pic.png", png, "")
	if r.str(`SELECT mime FROM nodes WHERE id = ?`, id) != "image/png" || r.count(`SELECT count(*) FROM preview_jobs WHERE node_id = ?`, id) != 1 {
		t.Fatal("the image has no preview job to drop")
	}
	r.send("pic.png", "%PDF-1.4\n"+strings.Repeat("x", 32), id)
	if got := r.str(`SELECT mime FROM nodes WHERE id = ?`, id); got != "application/pdf" {
		t.Fatalf("mime = %q, want application/pdf", got)
	}
	if n := r.count(`SELECT count(*) FROM preview_jobs WHERE node_id = ?`, id); n != 0 {
		t.Errorf("preview jobs of the replaced file = %d, want 0", n)
	}
}

// TestReplaceOnlyTheFileOfTheSameFolderAndSpace: a file of the same name in
// another folder, or in another space where the uploader may write, is not
// the file to replace: the upload creates its own file and leaves it alone.
func TestReplaceOnlyTheFileOfTheSameFolderAndSpace(t *testing.T) {
	t.Parallel()
	r := newReplaceEnv(t)
	r.record(1)
	r.addNode("dir", r.alexSpace, "", "d", true)
	r.addNode("inner", r.alexSpace, "dir", "same.txt", false)
	r.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	r.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, r.alex.ID)
	r.exec(`INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (200, 1, 0)`)
	r.addNode("teamfile", 200, "", "same.txt", false)
	for _, other := range []string{"inner", "teamfile"} {
		before := r.count(`SELECT size FROM nodes WHERE id = ?`, other)
		got := r.send("same.txt", "new content", other)
		if got == other {
			t.Fatalf("the file %s of another folder or space was replaced", other)
		}
		if r.count(`SELECT count(*) FROM nodes WHERE id = ? AND size = ? AND deleted_at IS NULL`, other, before) != 1 {
			t.Errorf("the file %s changed", other)
		}
		if r.count(`SELECT count(*) FROM nodes WHERE id = ? AND parent_id IS NULL AND space_id = ?`, got, r.alexSpace) != 1 {
			t.Errorf("the new file is not in the root of Alex's space")
		}
	}
}

// TestSpacesSayWhetherTheHistoryRecords: GET /spaces carries, per space, the
// flag the server decides "Replace" on (history_spaces.recording of a
// managed space), so the dialog and the finish cannot differ: a space
// created after the activation, or after a Disable, says false.
func TestSpacesSayWhetherTheHistoryRecords(t *testing.T) {
	t.Parallel()
	r := newReplaceEnv(t)
	r.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	r.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, r.alex.ID)
	history := func() map[int64]bool {
		rec := r.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(r.alexC))
		wantStatus(t, rec, http.StatusOK)
		out := map[int64]bool{}
		for _, sp := range decodeAs[SpacesBody](t, rec).Spaces {
			out[sp.ID] = sp.History
		}
		return out
	}
	if got := history(); got[r.alexSpace] || got[200] {
		t.Fatalf("history before any activation = %v, want none", got)
	}
	r.record(1)
	if got := history(); !got[r.alexSpace] || got[200] {
		t.Fatalf("history with Alex's space recording = %v, want only Alex's", got)
	}
	r.record(0)
	if got := history(); got[r.alexSpace] {
		t.Fatalf("history after a Disable = %v, want none", got)
	}
}
