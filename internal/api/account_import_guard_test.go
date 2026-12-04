package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/agecrypt"
)

// manyEntries is an archive of n empty stored entries under files/.
func manyEntries(t *testing.T, n int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := range n {
		if _, err := zw.CreateRaw(&zip.FileHeader{Name: fmt.Sprintf("files/%07d", i), Method: zip.Store}); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// lieAboutCount rewrites the count of entries the zip64 end record of data
// declares (zip.Writer writes one past 65 535 entries) to n.
func lieAboutCount(t *testing.T, data []byte, n uint64) []byte {
	t.Helper()
	out := bytes.Clone(data)
	p := bytes.LastIndex(out, []byte{0x50, 0x4b, 0x06, 0x06})
	if p < 0 {
		t.Fatal("no zip64 end record")
	}
	binary.LittleEndian.PutUint64(out[p+24:], n)
	binary.LittleEndian.PutUint64(out[p+32:], n)
	return out
}

// The entries are counted on the central directory before zip.NewReader
// reads it: the declared count, then the headers themselves, from where
// zip.NewReader starts, a prefix before the archive or not.
func TestZipEntriesOver(t *testing.T) {
	five := manyEntries(t, 5)
	for _, tc := range []struct {
		name string
		data []byte
		most int
		want bool
	}{
		{"under", five, 5, false},
		{"over", five, 4, true},
		{"prefixed under", append(bytes.Repeat([]byte("x"), 100), five...), 5, false},
		{"prefixed over", append(bytes.Repeat([]byte("x"), 100), five...), 4, true},
		{"not a zip", []byte("nothing here"), 0, false},
	} {
		if got := zipEntriesOver(bytes.NewReader(tc.data), int64(len(tc.data)), tc.most); got != tc.want {
			t.Errorf("%s: zipEntriesOver = %v, want %v", tc.name, got, tc.want)
		}
	}
	// A zip64 end record that lies, by a multiple of 65 536 as
	// zip.NewReader checks only the low 16 bits: the headers still count.
	many := manyEntries(t, 70_000)
	liar := lieAboutCount(t, many, 70_000&0xffff)
	if zr, err := zip.NewReader(bytes.NewReader(liar), int64(len(liar))); err != nil || len(zr.File) != 70_000 {
		t.Fatalf("the lie should pass zip.NewReader: %v", err)
	}
	if !zipEntriesOver(bytes.NewReader(liar), int64(len(liar)), 60_000) {
		t.Error("a lying count let 70 000 entries pass a bound of 60 000")
	}
}

// An archive of 400 000 tiny entries (40 MB) is refused before
// zip.NewReader keeps its 94 MB of headers, by the request and by the task,
// whether its end record tells the truth or not.
func TestAccountImportEntriesBeforeReading(t *testing.T) {
	const n = 400_000
	honest := manyEntries(t, n)
	liar := lieAboutCount(t, honest, n&0xffff)
	it := newImportTest(t)
	for name, data := range map[string][]byte{"honest": honest, "lying": liar} {
		arc := it.archiveIn(it.alexSpace, "", name+".zip", data)
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, code, body := it.startImport(it.alexC, arc, importMerge)
		runtime.ReadMemStats(&after)
		e, _ := body["error"].(map[string]any)
		if code != http.StatusUnprocessableEntity || e["code"] != "import_invalid" || e["reason"] != "too_many_entries" {
			t.Errorf("%s: %d %v", name, code, body)
		}
		if grew := after.TotalAlloc - before.TotalAlloc; grew > 16<<20 {
			t.Errorf("%s: the refusal allocated %d MiB", name, grew>>20)
		}
		// The task checks it again (an encrypted archive reaches it only).
		params := []byte(`{"mode":"merge"}`)
		task := addonTask(it.alex.ID, params, 1)
		task.InputNodeID = arc
		if _, err := (importKind{s: it.srv}).Run(t.Context(), task, func(float64) {}); taskErrorCode(err) != "import_invalid" {
			t.Errorf("%s: the task: %v", name, err)
		}
	}
}

// Without the history (the default), a merge that changes a file puts the
// old one in the trash, which counts: the request counts the new file
// whole, and refuses at once what does not fit, writing nothing.
func TestAccountImportQuotaWithoutHistory(t *testing.T) {
	it := newImportTest(t)
	it.addFile("plan", it.alexSpace, "", "plan.txt", "old plan") // 8 bytes
	data := buildZip(t, []zipItem{manifestItem(), {name: "files/plan.txt", body: "new plan!!", method: zip.Deflate}})
	arc := it.archiveIn(it.alexSpace, "", "a.zip", data)
	used := it.count(`SELECT coalesce(sum(size),0) FROM nodes WHERE space_id = ?`, it.alexSpace)
	// Room for the growth (2 bytes), not for the whole new file (10).
	it.exec(`UPDATE users SET quota_bytes = ? WHERE id = ?`, used+5, it.alex.ID)
	nodes := it.count(`SELECT count(*) FROM nodes`)
	_, code, body := it.startImport(it.alexC, arc, importMerge)
	e, _ := body["error"].(map[string]any)
	if code != http.StatusUnprocessableEntity || e["code"] != "import_over_quota" || e["need"] != float64(10) {
		t.Errorf("start: %d %v", code, body)
	}
	if it.count(`SELECT count(*) FROM nodes`) != nodes || it.count(`SELECT count(*) FROM nodes WHERE deleted_at IS NOT NULL`) != 0 ||
		it.count(`SELECT count(*) FROM tasks`) != 0 {
		t.Error("the refused import wrote something")
	}
}

// Without the history, a changed file follows the rule of an upload that
// replaces it: the old file in the trash, a new file, told apart from a
// new version in the summary.
func TestAccountImportReplacedWithoutHistory(t *testing.T) {
	it := newImportTest(t)
	it.addFile("plan", it.alexSpace, "", "plan.txt", "old plan")
	data := buildZip(t, []zipItem{manifestItem(), {name: "files/plan.txt", body: "new plan!!", method: zip.Deflate}})
	arc := it.archiveIn(it.alexSpace, "", "a.zip", data)
	rep := it.mustImport(it.alexC, arc, importMerge)
	if rep.Files.Replaced != 1 || rep.Files.Updated != 0 || rep.Files.Added != 0 {
		t.Errorf("summary: %+v", rep.Files)
	}
	if it.count(`SELECT count(*) FROM nodes WHERE id = 'plan' AND deleted_at IS NOT NULL`) != 1 {
		t.Error("the old file is not in the trash")
	}
	if got := it.tree(it.alexSpace); got["plan.txt"] != "new plan!!" {
		t.Errorf("tree = %v", got)
	}
	if it.count(`SELECT count(*) FROM audit_log WHERE action = 'account.import' AND details LIKE '%"replaced":1%'`) != 1 {
		t.Error("the audit line does not count the replaced file")
	}
}

// The spool files of an import cut by a stop go when the task worker
// starts; the other spool files stay.
func TestAccountImportSpoolCleanedAtStart(t *testing.T) {
	f := newFilesTest(t)
	dir := filepath.Join(f.srv.uploadDir, spoolDirName)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"import-123", "import-456", "put-789"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	go func() { f.srv.TaskWorker(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the task worker did not stop")
	}
	left, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(left) != 1 || filepath.Base(left[0]) != "put-789" {
		t.Errorf("left in the spool: %q", left)
	}
}

// One import at a time per person, and no one waits for another person's.
func TestAccountImportLockPerPerson(t *testing.T) {
	it := newImportTest(t)
	samID := it.createUser(it.adminC, "sam", false)
	samC := sessionCookieOf(t, it.login("sam", userPassword, false))
	var samSpace int64
	if err := it.db.QueryRowContext(t.Context(), `SELECT id FROM spaces WHERE owner_id = ?`, samID).Scan(&samSpace); err != nil {
		t.Fatal(err)
	}
	data := buildZip(t, []zipItem{manifestItem(), {name: "files/a.txt", body: "a", method: zip.Deflate}})
	alexArc := it.archiveIn(it.alexSpace, "", "a.zip", data)
	samArc := it.archiveIn(samSpace, "", "a.zip", data)
	// alex's request is checking (a long copy, a key derived): held here.
	release, ok := it.srv.imports.begin(it.alex.ID)
	if !ok {
		t.Fatal("begin")
	}
	defer release()
	if _, code, body := it.startImport(it.alexC, alexArc, importMerge); code != http.StatusConflict {
		t.Errorf("alex's second import: %d %v", code, body)
	}
	answered := make(chan int, 1)
	go func() {
		rec := it.do(http.MethodPost, "/api/v1/account/import", map[string]any{"node": samArc, "mode": importMerge}, withCookie(samC))
		answered <- rec.Code
	}()
	select {
	case code := <-answered:
		if code != http.StatusAccepted {
			t.Errorf("sam's import: %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("sam's import waits for alex's")
	}
}

// The passphrase of an import that will not run goes at once: its task
// cancelled while queued, its account deleted.
func TestAccountImportPassphraseForgotten(t *testing.T) {
	defer agecrypt.SetWorkFactorForTests(10)()
	// No task worker: the tasks stay queued.
	f := newFilesTest(t, func(o *Options) { o.Addons = newImportAddons(t) })
	plain := buildZip(t, []zipItem{manifestItem(), {name: "files/s.txt", body: "s", method: zip.Deflate}})
	var enc bytes.Buffer
	w, err := agecrypt.Encrypt(&enc, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(plain)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.addFile("arc", f.alexSpace, "", "a.zip.age", enc.String())
	start := func() int64 {
		t.Helper()
		rec := f.do(http.MethodPost, "/api/v1/account/import", map[string]any{"node": "arc", "mode": "merge", "passphrase": "correct horse battery"}, withCookie(f.alexC))
		wantStatus(t, rec, http.StatusAccepted)
		if f.srv.imports.held() != 1 {
			t.Fatalf("held: %d", f.srv.imports.held())
		}
		return decodeAs[importStartedJSON](t, rec).Task
	}
	id := start()
	wantStatus(t, f.do(http.MethodPost, fmt.Sprintf("/api/v1/tasks/%d/cancel", id), nil, withCookie(f.alexC)), http.StatusNoContent)
	if n := f.srv.imports.held(); n != 0 {
		t.Errorf("after the cancel of the queued task: %d held", n)
	}
	start()
	wantStatus(t, f.do(http.MethodDelete, fmt.Sprintf("/api/v1/admin/users/%d", f.alex.ID), nil, withCookie(f.adminC)), http.StatusNoContent)
	if n := f.srv.imports.held(); n != 0 {
		t.Errorf("after the account was deleted: %d held", n)
	}
}

// The hourly purge of the tasks forgets the passphrases of the imports that
// ended without going through a route: a task finished or erased in the
// database.
func TestAccountImportPassphraseForgottenByPurge(t *testing.T) {
	defer agecrypt.SetWorkFactorForTests(10)()
	f := newFilesTest(t, func(o *Options) { o.Addons = newImportAddons(t) })
	plain := buildZip(t, []zipItem{manifestItem(), {name: "files/s.txt", body: "s", method: zip.Deflate}})
	var enc bytes.Buffer
	w, err := agecrypt.Encrypt(&enc, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(plain)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.addFile("arc", f.alexSpace, "", "a.zip.age", enc.String())
	start := func() int64 {
		t.Helper()
		rec := f.do(http.MethodPost, "/api/v1/account/import", map[string]any{"node": "arc", "mode": "merge", "passphrase": "correct horse battery"}, withCookie(f.alexC))
		wantStatus(t, rec, http.StatusAccepted)
		return decodeAs[importStartedJSON](t, rec).Task
	}
	if _, err := f.db.ExecContext(t.Context(), `UPDATE tasks SET state = 'done' WHERE id = ?`, start()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(t.Context(), `DELETE FROM tasks WHERE id = ?`, start()); err != nil {
		t.Fatal(err)
	}
	if n := f.srv.imports.held(); n != 2 {
		t.Fatalf("held before the purge: %d", n)
	}
	f.srv.PurgeTasks(t.Context())
	if n := f.srv.imports.held(); n != 0 {
		t.Errorf("after the hourly purge: %d passphrases still held", n)
	}
}

// An API token never reaches /account: 403 token_not_allowed, before any
// confirmation is asked.
func TestAccountImportTokenRefused(t *testing.T) {
	it := newImportTest(t)
	data := buildZip(t, []zipItem{manifestItem(), {name: "files/a.txt", body: "a", method: zip.Deflate}})
	arc := it.archiveIn(it.alexSpace, "", "a.zip", data)
	tok := it.newToken(it.alexC, "read")
	for _, mode := range []string{importMerge, importReplace} {
		rec := it.do(http.MethodPost, "/api/v1/account/import", map[string]any{"node": arc, "mode": mode}, bearer(tok.Secret))
		wantError(t, rec, http.StatusForbidden, "token_not_allowed")
	}
	if it.count(`SELECT count(*) FROM tasks`) != 0 {
		t.Error("a token queued an import")
	}
}
