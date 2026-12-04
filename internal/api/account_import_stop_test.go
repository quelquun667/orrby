package api

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/agecrypt"
	"github.com/quelquun667/orrby/internal/db/store"
)

// importWorker starts the task worker of it's server, and returns the
// function that stops it (Orrby's stop: its context ends) and waits for it.
func importWorker(t *testing.T, it *importTest) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { it.srv.TaskWorker(ctx); close(done) }()
	var once bool
	stop = func() {
		if once {
			return
		}
		once = true
		cancel()
		<-done
	}
	t.Cleanup(stop)
	return stop
}

// waitReached waits until the fake notes addon received the import of alex.
func (it *importTest) waitReached() {
	it.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		it.addons.mu.Lock()
		_, reached := it.addons.received["alex notes"]
		it.addons.mu.Unlock()
		if reached {
			return
		}
		if time.Now().After(deadline) {
			it.t.Fatal("the import never reached the notes")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (it *importTest) summaryOf(id int64) (store.Task, importReportJSON) {
	it.t.Helper()
	task, err := it.srv.q.GetTask(it.t.Context(), id)
	if err != nil {
		it.t.Fatal(err)
	}
	var rep importReportJSON
	if task.Result.Valid {
		if err := json.Unmarshal([]byte(task.Result.String), &rep); err != nil {
			it.t.Fatal(err)
		}
	}
	return task, rep
}

// Orrby stopping in the middle of an import is not a cancel: the summary
// says "interrupted" and what was imported, the task stays running until the
// next start, which fails it with import_interrupted and keeps that
// summary; a retry never keeps it, and says the part done is not known.
func TestAccountImportStopIsNotACancel(t *testing.T) {
	addons := newImportAddons(t)
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	it := &importTest{filesTest: f, addons: addons}
	addons.block = make(chan struct{})
	stop := importWorker(t, it)
	data := buildZip(t, []zipItem{manifestItem(), {name: "files/a.txt", body: "a", method: zip.Deflate},
		{name: "notes/Inbox.md", body: "inbox", method: zip.Deflate}})
	arc := it.archiveIn(it.alexSpace, "", "a.zip", data)
	id, code, body := it.startImport(it.alexC, arc, importMerge)
	if code != http.StatusAccepted {
		t.Fatalf("%d %v", code, body)
	}
	it.waitReached()
	stop() // Orrby stops while the notes are being imported

	task, rep := it.summaryOf(id)
	if task.State != "running" {
		t.Errorf("a stop leaves the task running for the next start, got %s", task.State)
	}
	if rep.Cancelled || !rep.Interrupted || rep.Unknown || rep.Files.State != "done" || rep.Files.Added != 1 {
		t.Errorf("summary after the stop: %+v", rep)
	}
	if got := it.tree(it.alexSpace); got["a.txt"] != "a" {
		t.Errorf("what was imported before the stop is gone: %v", got)
	}
	for _, a := range rep.Addons {
		if a.ID == "calendar" && (a.State != "not_done" || a.Reason != "interrupted") {
			t.Errorf("the addons left after the stop are %+v, not interrupted", a)
		}
	}

	// The next start: failed with import_interrupted, the summary kept.
	addons.mu.Lock()
	addons.block = nil
	addons.mu.Unlock()
	importWorker(t, it)
	task, rep = it.waitTask(id)
	if task.State != "failed" || task.ErrorCode.String != "import_interrupted" {
		t.Fatalf("after the restart: %s %v", task.State, task.ErrorCode)
	}
	if rep.Cancelled || !rep.Interrupted || rep.Unknown || rep.Files.Added != 1 {
		t.Errorf("summary after the restart: %+v", rep)
	}

	// A retry never keeps the old summary.
	wantStatus(t, it.do(http.MethodPost, fmt.Sprintf("/api/v1/tasks/%d/retry", id), nil, withCookie(it.alexC)), http.StatusOK)
	task, rep = it.waitTask(id)
	if task.State != "failed" || task.ErrorCode.String != "import_interrupted" {
		t.Fatalf("after the retry: %s %v", task.State, task.ErrorCode)
	}
	if !rep.Unknown || !rep.Interrupted || rep.Files.Added != 0 || rep.Files.State != "not_done" {
		t.Errorf("a retry kept the old summary: %+v", rep)
	}
}

// After a cut (no summary recorded), the second start says the part already
// done is not known.
func TestAccountImportSecondStartWithoutSummary(t *testing.T) {
	addons := newImportAddons(t)
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	it := &importTest{filesTest: f, addons: addons}
	data := buildZip(t, []zipItem{manifestItem(), {name: "files/a.txt", body: "a", method: zip.Deflate}})
	arc := it.archiveIn(it.alexSpace, "", "a.zip", data)
	id, code, body := it.startImport(it.alexC, arc, importReplace)
	if code != http.StatusAccepted {
		t.Fatalf("%d %v", code, body)
	}
	if _, rep := it.summaryOf(id); rep.Mode != "" {
		t.Fatalf("a queued task has a summary: %+v", rep)
	}
	task := addonTask(it.alex.ID, []byte(`{"mode":"replace"}`), 2)
	task.ID = id
	_, err := (importKind{s: it.srv}).Run(t.Context(), task, func(float64) {})
	if code := taskErrorCode(err); code != "import_interrupted" {
		t.Fatalf("second start: %v", err)
	}
	_, rep := it.summaryOf(id)
	if rep.Mode != importReplace || !rep.Unknown || !rep.Interrupted || rep.Cancelled || rep.Files.State != "not_done" ||
		rep.Files.Reason != "interrupted" || rep.Addons == nil {
		t.Errorf("summary: %+v", rep)
	}
	if it.count(`SELECT count(*) FROM nodes WHERE deleted_at IS NOT NULL`) != 0 {
		t.Error("the second start trashed something")
	}
}

// directFiles runs the files part of an import by itself, for alex, with
// the archive data.
func (it *importTest) directFiles(data []byte, mode string) importFilesJSON {
	it.t.Helper()
	plan, err := planOf(it.t, data, defaultImportLimits)
	if err != nil {
		it.t.Fatal(err)
	}
	user, err := it.srv.q.GetUserByID(it.t.Context(), it.alex.ID)
	if err != nil {
		it.t.Fatal(err)
	}
	sp, err := it.srv.q.GetPersonalSpace(it.t.Context(), sql.NullInt64{Int64: user.ID, Valid: true})
	if err != nil {
		it.t.Fatal(err)
	}
	arc, err := it.srv.q.GetNode(it.t.Context(), it.archiveIn(it.alexSpace, "", "direct.zip", data))
	if err != nil {
		it.t.Fatal(err)
	}
	var rep importFilesJSON
	rep.Skipped = []importSkipJSON{}
	// The account is disabled after the task started: its session user is
	// the one read at the start.
	it.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, it.alex.ID)
	if err := it.srv.importFiles(it.t.Context(), user, sp, arc, plan, mode, &rep, func(float64) {}); err != nil {
		it.t.Fatal(err)
	}
	return rep
}

// An account that lost its right to write while its import runs (disabled,
// deleted, the folder gone) stops the files part at the first refusal: the
// next files are not copied to be refused one by one.
func TestAccountImportAccessLostStopsTheFiles(t *testing.T) {
	for name, items := range map[string][]zipItem{
		"files at the root": {manifestItem(), {name: "files/a.txt", body: "a", method: zip.Deflate},
			{name: "files/b.txt", body: "b", method: zip.Deflate}, {name: "files/c.txt", body: "c", method: zip.Deflate}},
		"folders": {manifestItem(), {name: "files/d1/a.txt", body: "a", method: zip.Deflate},
			{name: "files/d2/b.txt", body: "b", method: zip.Deflate}, {name: "files/d3/c.txt", body: "c", method: zip.Deflate}},
	} {
		t.Run(name, func(t *testing.T) {
			it := newImportTest(t)
			rep := it.directFiles(buildZip(t, items), importMerge)
			if rep.State != "partial" || rep.Reason != "access_lost" || len(rep.Skipped) != 0 || rep.More != 0 ||
				rep.Added != 0 || rep.Folders != 0 {
				t.Errorf("files part: %+v", rep)
			}
			left, _ := filepath.Glob(filepath.Join(it.srv.uploadDir, spoolDirName, "import-*"))
			if len(left) != 0 {
				t.Errorf("spool files left: %q", left)
			}
		})
	}
}

func TestImportAccessLost(t *testing.T) {
	for err, want := range map[error]bool{
		errNodeNotFound:    true,
		errUploadForbidden: true,
		fmt.Errorf("wrapped: %w", errNodeNotFound): true,
		errQuotaExceeded:   false,
		errFileTypeBlocked: false,
		fmt.Errorf("disk"): false,
	} {
		if got := importAccessLost(err); got != want {
			t.Errorf("importAccessLost(%v) = %v, want %v", err, got, want)
		}
	}
}

// The archive and its folders to keep in a replace are read again in the
// transaction that trashes: an archive moved since the task started goes
// neither to the trash nor with it its new folders, and its old folder goes.
func TestAccountImportTrashFollowsAMovedArchive(t *testing.T) {
	it := newImportTest(t)
	it.addNode("fa", it.alexSpace, "", "A", true)
	it.addNode("fb", it.alexSpace, "", "B", true)
	it.addFile("arc", it.alexSpace, "fa", "a.zip", "zip")
	it.addFile("beside", it.alexSpace, "fa", "beside.txt", "beside")
	it.addFile("loose", it.alexSpace, "", "loose.txt", "loose")
	stale, err := it.srv.q.GetNode(t.Context(), "arc")
	if err != nil {
		t.Fatal(err)
	}
	// The person moves the archive to B once the task has started.
	it.exec(`UPDATE nodes SET parent_id = 'fb' WHERE id = 'arc'`)
	user, _ := it.srv.q.GetUserByID(t.Context(), it.alex.ID)
	sp, _ := it.srv.q.GetPersonalSpace(t.Context(), sql.NullInt64{Int64: user.ID, Valid: true})
	n, err := it.srv.importTrash(t.Context(), user, sp, stale)
	if err != nil {
		t.Fatal(err)
	}
	for id, wantTrashed := range map[string]bool{"arc": false, "fb": false, "fa": true, "beside": true, "loose": true} {
		if got := it.deletedAt(id).Valid; got != wantTrashed {
			t.Errorf("%s trashed = %v, want %v", id, got, wantTrashed)
		}
	}
	if n != 3 {
		t.Errorf("trashed %d nodes, want 3", n)
	}
}

// An archive of a folder shared with the caller, or of a team space where
// they have a right, is readable by them, but only an archive of their own
// personal space may be imported: 404.
func TestAccountImportArchiveReadableButNotPersonal(t *testing.T) {
	it := newImportTest(t)
	good := buildZip(t, []zipItem{manifestItem(), {name: "files/a.txt", body: "a", method: zip.Deflate}})
	// A folder of a team space shared with alex alone.
	it.exec(`INSERT INTO spaces (id, name, type) VALUES (902, 'Other team', 'managed')`)
	it.addNode("tf", 902, "", "Shared", true)
	sharedArc := it.archiveIn(902, "tf", "shared.zip", good)
	it.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (902, 'tf', 'user', ?, 'read')`, it.alex.ID)
	// A team space where alex may do everything.
	it.exec(`INSERT INTO spaces (id, name, type) VALUES (901, 'Team', 'managed')`)
	it.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (901, NULL, 'user', ?, 'full')`, it.alex.ID)
	teamArc := it.archiveIn(901, "", "team.zip", good)
	alex, _ := it.srv.q.GetUserByID(t.Context(), it.alex.ID)
	for name, id := range map[string]string{"shared folder": sharedArc, "team space": teamArc} {
		na, err := accessNode(t.Context(), it.srv.q, alex, id)
		if err != nil || na.Level < access.Read {
			t.Fatalf("%s: alex cannot read it (%v): the test proves nothing", name, err)
		}
		before := it.snapshot()
		if _, code, body := it.startImport(it.alexC, id, importMerge); code != http.StatusNotFound {
			t.Errorf("%s: %d %v", name, code, body)
		}
		if it.snapshot() != before || it.count(`SELECT count(*) FROM tasks`) != 0 {
			t.Errorf("%s: something was written", name)
		}
	}
}

// A name Orrby refuses is left out and listed with invalid_name, whatever
// the way in: nothing is written for that entry.
func TestAccountImportInvalidNameOverHTTP(t *testing.T) {
	it := newImportTest(t)
	data := buildZip(t, []zipItem{manifestItem(), {name: "files/ lead.txt", body: "lead", method: zip.Deflate},
		{name: "files/ok.txt", body: "ok", method: zip.Deflate}})
	arc := it.archiveIn(it.alexSpace, "", "a.zip", data)
	rep := it.mustImport(it.alexC, arc, importMerge)
	if rep.Files.State != "done" || rep.Files.Added != 1 || len(rep.Files.Skipped) != 1 ||
		rep.Files.Skipped[0].Name != "files/ lead.txt" || rep.Files.Skipped[0].Reason != "invalid_name" {
		t.Errorf("summary: %+v", rep.Files)
	}
	if got := it.tree(it.alexSpace); len(got) != 1 || got["ok.txt"] != "ok" {
		t.Errorf("tree = %v", got)
	}
}

// A folder where the archive has a file, and the other way round, are not
// written over: the entry is listed with name_taken, with what it holds.
func TestAccountImportNameTaken(t *testing.T) {
	it := newImportTest(t)
	it.addNode("dirclash", it.alexSpace, "", "clash", true)
	it.addFile("fileclash", it.alexSpace, "", "dir", "i am a file")
	data := buildZip(t, []zipItem{manifestItem(),
		{name: "files/clash", body: "a file in the archive", method: zip.Deflate},
		{name: "files/dir/inner.txt", body: "inner", method: zip.Deflate},
		{name: "files/fine.txt", body: "fine", method: zip.Deflate}})
	arc := it.archiveIn(it.alexSpace, "", "a.zip", data)
	rep := it.mustImport(it.alexC, arc, importMerge)
	reasons := map[string]string{}
	for _, s := range rep.Files.Skipped {
		reasons[s.Name] = s.Reason
	}
	if reasons["files/clash"] != "name_taken" || reasons["files/dir/"] != "name_taken" || len(reasons) != 2 {
		t.Errorf("skipped: %v", reasons)
	}
	if rep.Files.State != "done" || rep.Files.Added != 1 {
		t.Errorf("files part: %+v", rep.Files)
	}
	got := it.tree(it.alexSpace)
	if got["dir"] != "i am a file" || got["clash/"] != "" || got["fine.txt"] != "fine" || len(got) != 3 {
		t.Errorf("tree = %v", got)
	}
}

// A replace whose trash fails writes nothing and still lists each addon as
// not done, with the reason, in the summary.
func TestAccountImportTrashFailureListsTheAddons(t *testing.T) {
	it := newImportTest(t)
	it.seedAlex()
	data := buildZip(t, []zipItem{manifestItem(), {name: "files/a.txt", body: "a", method: zip.Deflate},
		{name: "notes/Inbox.md", body: "inbox", method: zip.Deflate}})
	arc := it.archiveIn(it.alexSpace, "", "a.zip", data)
	it.exec(`CREATE TRIGGER import_no_trash BEFORE UPDATE OF deleted_at ON nodes BEGIN SELECT RAISE(ABORT, 'no trash'); END`)
	id, code, body := it.startImport(it.alexC, arc, importReplace)
	if code != http.StatusAccepted {
		t.Fatalf("%d %v", code, body)
	}
	task, rep := it.waitTask(id)
	if task.State != "failed" || task.ErrorCode.String != "failed" {
		t.Fatalf("task %s %v", task.State, task.ErrorCode)
	}
	if rep.Files.State != "not_done" || rep.Files.Reason != "failed" || rep.Files.Trashed != 0 || rep.Cancelled || rep.Interrupted {
		t.Errorf("files part: %+v", rep)
	}
	if len(rep.Addons) != len(exportParts) {
		t.Fatalf("addons: %+v", rep.Addons)
	}
	for _, a := range rep.Addons {
		if a.State != "not_done" || a.Reason != "failed" {
			t.Errorf("addon %s: %+v", a.ID, a)
		}
	}
	if it.count(`SELECT count(*) FROM nodes WHERE deleted_at IS NOT NULL`) != 0 || it.tree(it.alexSpace)["a.txt"] != "" {
		t.Error("the failed replace changed the tree")
	}
}

// The task opens an encrypted archive with agecrypt's context-aware lock:
// a task cancelled while it waits for another key to be derived hands back,
// and leaves nothing running.
func TestAccountImportCancelledWhileWaitingForTheKeyLock(t *testing.T) {
	defer agecrypt.SetWorkFactorForTests(10)()
	addons := newImportAddons(t)
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	it := &importTest{filesTest: f, addons: addons}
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
	arc := it.archiveIn(it.alexSpace, "", "a.zip.age", enc.Bytes())
	// The request derives the key once (the lock is free), the task is queued.
	rec := it.do(http.MethodPost, "/api/v1/account/import", map[string]any{"node": arc, "mode": "merge", "passphrase": "correct horse battery"}, withCookie(it.alexC))
	wantStatus(t, rec, http.StatusAccepted)
	id := decodeAs[importStartedJSON](t, rec).Task
	// Another key is being derived: the task waits for the lock.
	release := agecrypt.HoldKeyLockForTests()
	defer release()
	importWorker(t, it)
	deadline := time.Now().Add(10 * time.Second)
	for {
		task, _ := it.srv.q.GetTask(t.Context(), id)
		if task.State == "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the task never started: %s", task.State)
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // it reaches the lock
	wantStatus(t, it.do(http.MethodPost, fmt.Sprintf("/api/v1/tasks/%d/cancel", id), nil, withCookie(it.alexC)), http.StatusNoContent)
	deadline = time.Now().Add(5 * time.Second)
	for {
		task, _ := it.srv.q.GetTask(t.Context(), id)
		if task.State == "cancelled" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a cancelled task still waits for the key lock: %s", task.State)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := it.tree(it.alexSpace); len(got) != 0 {
		t.Errorf("the cancelled task wrote %v", got)
	}
	left, _ := filepath.Glob(filepath.Join(it.srv.uploadDir, spoolDirName, "*"))
	for _, l := range left {
		if strings.HasPrefix(filepath.Base(l), "import-") {
			if _, err := os.Stat(l); err == nil {
				t.Errorf("spool file left: %s", l)
			}
		}
	}
}
