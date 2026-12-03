package addonhost

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addons/history"
)

// The restore routes of the history component through the real core: the
// Reader of internal/history, the core's deletion of the queued objects,
// and the JSON of the contract (HistoryRestoreResponse).

const (
	rsD      = "33333333-3333-4333-8333-333333333301" // D, a folder of the root
	rsA      = "33333333-3333-4333-8333-333333333302" // a.txt in D, renamed b.txt
	rsSecret = "33333333-3333-4333-8333-333333333303" // Secret in D, narrowed, deleted for good
	rsN      = "33333333-3333-4333-8333-333333333304" // n.txt, added to D after the date
	rsF      = "33333333-3333-4333-8333-333333333305" // f.txt at the root, two contents
	rsO      = "33333333-3333-4333-8333-333333333306" // o.txt, added to D after the dry run
)

// restoreEnv is historyEnv with the component added, a shared space 300
// whose history starts at 1000, and sam with "full" on its root.
func restoreEnv(t *testing.T) *historyEnv {
	t.Helper()
	e := newHistoryEnv(t)
	e.exec(`INSERT INTO spaces (id, name, type) VALUES (300, 'Team', 'managed')`)
	e.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
		VALUES (300, NULL, 'user', (SELECT id FROM users WHERE username = 'sam'), 'full')`)
	mustApply(t, e.reg, Change{ID: history.ID})
	e.exec(`UPDATE history_spaces SET floor_at = 1000 WHERE space_id = 300`)
	return e
}

// gesture runs stmts and dates the lines and blobs they wrote at t.
func (e *historyEnv) gesture(t int64, stmts ...string) {
	e.t.Helper()
	for _, s := range stmts {
		e.exec(s)
	}
	e.exec(`UPDATE node_history SET at = ? WHERE at > 100000`, t)
	e.exec(`UPDATE history_blobs SET released_at = ? WHERE released_at > 100000`, t)
}

func rsNode(id, parent, name string, dir bool, key string, t int64) string {
	p, k, size, mime := "NULL", "NULL", 0, ""
	if parent != "" {
		p = "'" + parent + "'"
	}
	if !dir {
		k, size, mime = "'"+key+"'", 4, "text/plain"
	}
	return fmt.Sprintf(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key, created_at, updated_at)
		VALUES ('%s', 300, %s, '%s', %v, %d, '%s', %s, %d, %d)`, id, p, name, dir, size, mime, k, t, t)
}

// folderGestures: D holds a.txt and Secret (narrowed: sam does not reach
// it) at 1100; at 1200 a.txt is renamed b.txt and n.txt added; at 1300
// Secret is deleted for good.
func (e *historyEnv) folderGestures() {
	e.t.Helper()
	e.gesture(1100, rsNode(rsD, "", "D", true, "", 1100), rsNode(rsA, rsD, "a.txt", false, e.object(), 1100),
		rsNode(rsSecret, rsD, "Secret", true, "", 1100), `UPDATE nodes SET inherit_acl = 0 WHERE id = '`+rsSecret+`'`)
	e.gesture(1200, `UPDATE nodes SET name = 'b.txt' WHERE id = '`+rsA+`'`, rsNode(rsN, rsD, "n.txt", false, e.object(), 1200))
	e.gesture(1300, `DELETE FROM nodes WHERE id = '`+rsSecret+`'`)
}

func (e *historyEnv) restore(body string) (int, map[string]any) {
	e.t.Helper()
	return e.historyOf(http.MethodPost, "/restore", body, e.user)
}

// dryRun answers the plan of restoring target ("nodeId":"…" or
// "spaceId":…) to at, and its fingerprint.
func (e *historyEnv) dryRun(target string, at int64) (map[string]any, string) {
	e.t.Helper()
	code, body := e.restore(fmt.Sprintf(`{%s,"at":%d,"dryRun":true}`, target, at))
	if code != http.StatusOK {
		e.t.Fatalf("dry run of %s at %d: %d %v", target, at, code, body)
	}
	for _, k := range []string{"done", "remaining", "at", "undo", "node"} {
		if _, ok := body[k]; ok {
			e.t.Errorf("dry run answers %q: %v", k, body)
		}
	}
	plan := body["plan"].(map[string]any)
	fp, _ := plan["fingerprint"].(string)
	if fp == "" {
		e.t.Fatalf("dry run without a fingerprint: %v", body)
	}
	return plan, fp
}

func (e *historyEnv) apply(target string, at int64, expect string) (int, map[string]any) {
	e.t.Helper()
	return e.restore(fmt.Sprintf(`{%s,"at":%d,"dryRun":false,"expect":%q}`, target, at, expect))
}

func (e *historyEnv) names() string {
	e.t.Helper()
	rows, err := e.db.QueryContext(e.t.Context(),
		`SELECT name || CASE WHEN deleted_at IS NULL THEN '' ELSE '(trash)' END FROM nodes WHERE parent_id = ? ORDER BY name`, rsD)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, s)
	}
	return strings.Join(out, ",")
}

// A folder restored in two steps (the dry run, then the restore with its
// fingerprint), a change in between refused as plan_changed, a narrowed
// folder sam does not reach left deleted (rights_gone), then "Undo".
func TestHistoryRestoreFolderRoute(t *testing.T) {
	e := restoreEnv(t)
	e.folderGestures()
	const target = `"nodeId":"` + rsD + `"`
	plan, fp := e.dryRun(target, 1150)
	if plan["moved"] != float64(1) || plan["trashed"] != float64(1) {
		t.Errorf("plan %v, want a.txt renamed (moved) and n.txt trashed", plan)
	}
	skipped, _ := plan["skipped"].([]any)
	if len(skipped) != 1 || skipped[0].(map[string]any)["reason"] != "rights_gone" ||
		skipped[0].(map[string]any)["id"] != rsSecret {
		t.Errorf("skipped %v, want Secret as rights_gone", plan["skipped"])
	}

	// The tree changes after the dry run: the old fingerprint is refused.
	e.gesture(1400, rsNode(rsO, rsD, "o.txt", false, e.object(), 1400))
	if code, body := e.apply(target, 1150, fp); code != http.StatusConflict || codeOf(body) != "plan_changed" {
		t.Fatalf("restore with a stale fingerprint: %d %v, want 409 plan_changed", code, body)
	}
	if got := e.names(); got != "b.txt,n.txt,o.txt" {
		t.Fatalf("a refused restore changed the tree: %s", got)
	}

	_, fp = e.dryRun(target, 1150)
	code, body := e.apply(target, 1150, fp)
	if code != http.StatusOK {
		t.Fatalf("restore: %d %v", code, body)
	}
	if body["done"] != float64(3) || body["remaining"] != float64(0) {
		t.Errorf("done %v remaining %v, want 3 and 0", body["done"], body["remaining"])
	}
	at, _ := body["at"].(float64)
	if at < float64(time.Now().Add(-time.Minute).Unix()) {
		t.Fatalf("at = %v, want the instant of the restore", body["at"])
	}
	undo, _ := body["undo"].(map[string]any)
	if len(undo) != 1 || undo["nodeId"] != rsD {
		t.Errorf("undo %v, want {nodeId: D}", body["undo"])
	}
	node, _ := body["node"].(map[string]any)
	if node["id"] != rsD || node["linkedByMe"] != false {
		t.Errorf("node %v, want D with linkedByMe false", body["node"])
	}
	skipped, _ = body["plan"].(map[string]any)["skipped"].([]any)
	if len(skipped) != 1 || skipped[0].(map[string]any)["reason"] != "rights_gone" {
		t.Errorf("skipped of the restore %v, want rights_gone", skipped)
	}
	if got := e.names(); got != "a.txt,n.txt(trash),o.txt(trash)" {
		t.Errorf("tree after the restore: %s, want a.txt, n.txt and o.txt in the trash", got)
	}
	if n := e.n(`SELECT count(*) FROM nodes WHERE id = ?`, rsSecret); n != 0 {
		t.Error("sam brought back a narrowed folder he does not reach")
	}

	// Undo: the same restore of undo to at - 1.
	undoTarget := `"nodeId":"` + undo["nodeId"].(string) + `"`
	_, fp = e.dryRun(undoTarget, int64(at)-1)
	if code, body := e.apply(undoTarget, int64(at)-1, fp); code != http.StatusOK {
		t.Fatalf("undo: %d %v", code, body)
	}
	if got := e.names(); got != "b.txt,n.txt,o.txt" {
		t.Errorf("tree after undo: %s, want b.txt,n.txt,o.txt as before the restore", got)
	}
}

// An old version made the content again: the answer of the contract, the
// thumbnails of the content it replaces deleted from storage right after
// the commit (DeleteBlobs), then undone.
func TestHistoryRestoreVersionRoute(t *testing.T) {
	e := restoreEnv(t)
	k1, k2, thumb := e.object(), e.object(), e.object()
	e.gesture(1100, rsNode(rsF, "", "f.txt", false, k1, 1100))
	e.gesture(1200, `UPDATE nodes SET object_key = '`+k2+`' WHERE id = '`+rsF+`'`)
	e.exec(`INSERT INTO thumbnails (node_id, size, object_key, content_type) VALUES (?, 256, ?, 'image/webp')`, rsF, thumb)

	code, body := e.historyOf(http.MethodGet, "/nodes/"+rsF+"/versions", "", e.user)
	if code != http.StatusOK {
		t.Fatalf("versions: %d %v", code, body)
	}
	var old string
	for _, v := range body["versions"].([]any) {
		if vm := v.(map[string]any); vm["current"] == false {
			old = vm["id"].(string)
		}
	}
	if old == "" {
		t.Fatalf("no old version in %v", body)
	}
	code, body = e.historyOf(http.MethodPost, "/nodes/"+rsF+"/versions/"+old+"/restore", "", e.user)
	if code != http.StatusOK {
		t.Fatalf("restore version: %d %v", code, body)
	}
	node, _ := body["node"].(map[string]any)
	at, _ := body["at"].(float64)
	if node["id"] != rsF || node["linkedByMe"] != false || at == 0 {
		t.Fatalf("answer %v, want f.txt, linkedByMe false and at", body)
	}
	if n := e.n(`SELECT count(*) FROM nodes WHERE id = ? AND object_key = ?`, rsF, k1); n != 1 {
		t.Fatal("the old content is not the content again")
	}
	if e.stored(thumb) {
		t.Error("the thumbnail of the replaced content is still stored after the restore")
	}
	if n := e.n(`SELECT count(*) FROM pending_blob_deletes WHERE object_key = ?`, thumb); n != 0 {
		t.Errorf("the thumbnail is still queued for delete (%d)", n)
	}

	// Undo: the file restored to at - 1.
	target := `"nodeId":"` + rsF + `"`
	_, fp := e.dryRun(target, int64(at)-1)
	if code, body := e.apply(target, int64(at)-1, fp); code != http.StatusOK || body["undo"] == nil {
		t.Fatalf("undo: %d %v", code, body)
	}
	if n := e.n(`SELECT count(*) FROM nodes WHERE id = ? AND object_key = ?`, rsF, k2); n != 1 {
		t.Error("undo did not put the newer content back")
	}
}

// secondUser adds an account, "kim", with "full" on the root of the shared
// space 300 (so it can change what sam changes), and returns its cookies.
func (e *historyEnv) secondUser() []*http.Cookie {
	e.t.Helper()
	e.want(e.do(http.MethodPost, "/api/v1/admin/users",
		`{"username":"kim","password":"user-password-2","isAdmin":false}`, e.admin), http.StatusCreated)
	e.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
		VALUES (300, NULL, 'user', (SELECT id FROM users WHERE username = 'kim'), 'full')`)
	rec := e.do(http.MethodPost, "/api/v1/auth/login", `{"username":"kim","password":"user-password-2","remember":false}`, nil)
	e.want(rec, http.StatusOK)
	return rec.Result().Cookies()
}

// Two restores of the same space at once, by two accounts that can both
// change it: one goes through, the other answers 409 restore_busy and
// changes nothing. The database is held by a write transaction while both
// run, so that the first cannot end before the second asks, whichever comes
// first. (Two restores of one account never get this far: see
// TestHistoryRestoreSameAccountRefused.)
func TestHistoryRestoreBusyRoute(t *testing.T) {
	e := restoreEnv(t)
	e.folderGestures()
	kim := e.secondUser()
	const target = `"nodeId":"` + rsD + `"`
	_, fp := e.dryRun(target, 1150)
	body := fmt.Sprintf(`{%s,"at":1150,"dryRun":false,"expect":%q}`, target, fp)

	ctx := t.Context()
	conn, err := e.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	type answer struct {
		code int
		body map[string]any
	}
	answers := make(chan answer, 2)
	var wg sync.WaitGroup
	for _, who := range [][]*http.Cookie{e.user, kim} {
		wg.Go(func() {
			code, out := e.historyOf(http.MethodPost, "/restore", body, who)
			answers <- answer{code, out}
		})
	}
	// The busy one answers without writing; the other waits for the lock.
	first := <-answers
	if _, err := conn.ExecContext(context.WithoutCancel(ctx), `ROLLBACK`); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	second := <-answers
	if first.code != http.StatusConflict || codeOf(first.body) != "restore_busy" {
		t.Errorf("first answer %d %v, want 409 restore_busy", first.code, first.body)
	}
	if second.code != http.StatusOK || second.body["done"] != float64(2) {
		t.Errorf("second answer %d %v, want 200 with 2 changes", second.code, second.body)
	}
	if got := e.names(); got != "a.txt,n.txt(trash)" {
		t.Errorf("tree %s, want the restore applied once", got)
	}
}

// Two restores of one account at once: the second answers 429 rate_limited
// (the account's bound), before the core's lock could answer 409. The
// database is held by a write transaction, so that the first is still
// running when the second asks.
func TestHistoryRestoreSameAccountRefused(t *testing.T) {
	e := restoreEnv(t)
	e.folderGestures()
	const target = `"nodeId":"` + rsD + `"`
	_, fp := e.dryRun(target, 1150)

	ctx := t.Context()
	conn, err := e.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	type answer struct {
		code int
		body map[string]any
	}
	answers := make(chan answer, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			code, body := e.apply(target, 1150, fp)
			answers <- answer{code, body}
		})
	}
	first := <-answers // the refused one answers at once
	if _, err := conn.ExecContext(context.WithoutCancel(ctx), `ROLLBACK`); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	second := <-answers
	if first.code != http.StatusTooManyRequests || codeOf(first.body) != "rate_limited" {
		t.Errorf("refused answer %d %v, want 429 rate_limited", first.code, first.body)
	}
	if second.code != http.StatusOK || second.body["done"] != float64(2) {
		t.Errorf("admitted answer %d %v, want 200 with 2 changes", second.code, second.body)
	}
}
