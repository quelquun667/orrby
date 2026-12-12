package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/agecrypt"
	"github.com/quelquun667/orrby/internal/db/store"
)

func contextWithCancel(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithCancel(context.Background())
}

func addonTask(owner int64, params []byte, attempt int) addon.Task {
	return addon.Task{ID: 1, Owner: addon.UserID(owner), Kind: importKindName, Params: params, Attempt: attempt}
}

func taskErrorCode(err error) string {
	if err == nil {
		return ""
	}
	return addon.TaskErrorCode(err)
}

// ---- Pure rules ----

type zipItem struct {
	name, body string
	method     uint16
}

func buildZip(t *testing.T, items []zipItem) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, it := range items {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: it.name, Method: it.method})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(it.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// forgedBomb is an archive with a deflated entry of a few bytes whose
// headers declare 1 TiB.
func forgedBomb(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("orrby-export.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(`{"format": 1}`))
	raw, err := zw.CreateRaw(&zip.FileHeader{Name: "files/bomb.bin", Method: zip.Deflate,
		CompressedSize64: 2 << 20, UncompressedSize64: 1 << 40})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = raw.Write(make([]byte, 2<<20))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func manifestItem() zipItem {
	return zipItem{name: "orrby-export.json", body: `{"format": 1, "username": "alex"}`, method: zip.Deflate}
}

func planOf(t *testing.T, data []byte, lim importLimits) (importPlan, error) {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return planImport(zr, lim)
}

func TestPlanImportNames(t *testing.T) {
	nfd := "files/Café.txt" // the same name as the NFC one below
	data := buildZip(t, []zipItem{
		manifestItem(),
		{name: "files/", method: zip.Store},
		{name: "files/Docs/", method: zip.Store},
		{name: "files/Docs/a.txt", body: "a", method: zip.Deflate},
		{name: "files/Empty/", method: zip.Store},
		{name: "files/Deep/x/y.txt", body: "y", method: zip.Store},
		{name: "files/../evil.txt", body: "evil"},
		{name: "files//etc/passwd", body: "root"},
		{name: "files/a\\b.txt", body: "b"},
		{name: "files/ lead.txt", body: "l"},
		{name: "files/bad\u202etxt.exe", body: "x"},
		{name: "files/Café.txt", body: "1"},
		{name: nfd, body: "2"},
		{name: "files/" + strings.Repeat("d/", 65) + "f.txt", body: "deep"},
		{name: "notes/Inbox.md", body: "inbox"},
		{name: "calendar.ics", body: "BEGIN:VCALENDAR"},
		{name: "README.txt", body: "readme"},
	})
	plan, err := planOf(t, data, defaultImportLimits)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range plan.Files {
		paths = append(paths, f.Path)
	}
	if want := []string{"Docs/a.txt", "Deep/x/y.txt", "Café.txt"}; !slices.Equal(paths, want) {
		t.Errorf("files = %q, want %q", paths, want)
	}
	if want := []string{"Deep", "Docs", "Empty", "Deep/x"}; !slices.Equal(plan.Folders, want) {
		t.Errorf("folders = %q, want %q", plan.Folders, want)
	}
	reasons := map[string]string{}
	for _, s := range plan.Skipped {
		reasons[s.Name] = s.Reason
	}
	for name, want := range map[string]string{
		"files/../evil.txt":      importReasonUnsafe,
		"files//etc/passwd":      importReasonUnsafe,
		"files/a\\b.txt":         importReasonUnsafe,
		"files/ lead.txt":        importReasonName,
		"files/bad\u202etxt.exe": importReasonName,
		nfd:                      importReasonDuplicate,
		shortName("files/" + strings.Repeat("d/", 65) + "f.txt"): importReasonDeep,
	} {
		if reasons[name] != want {
			t.Errorf("skipped %q: reason %q, want %q", name, reasons[name], want)
		}
	}
	if len(plan.Notes) != 1 || plan.Calendar == nil || plan.Reminders != nil || plan.Bytes != 3 {
		t.Errorf("notes %d, calendar %v, reminders %v, bytes %d", len(plan.Notes), plan.Calendar, plan.Reminders, plan.Bytes)
	}
}

func TestPlanImportRefused(t *testing.T) {
	small := defaultImportLimits
	small.Entries = 3
	for _, c := range []struct {
		name   string
		items  []zipItem
		lim    importLimits
		reason string
	}{
		{"no manifest", []zipItem{{name: "files/a.txt", body: "a"}}, defaultImportLimits, "no_manifest"},
		{"unknown format", []zipItem{{name: "orrby-export.json", body: `{"format": 3}`}}, defaultImportLimits, "format"},
		{"bad manifest", []zipItem{{name: "orrby-export.json", body: `{`}}, defaultImportLimits, "manifest"},
		{"too many entries", []zipItem{manifestItem(), {name: "files/a"}, {name: "files/b"}, {name: "files/c"}}, small, "too_many_entries"},
		// 4 MiB of zeros deflate to about 4 KiB: over 1,000 to 1.
		{"too large", []zipItem{manifestItem(), {name: "files/a", body: "abcdef"}}, importLimits{Entries: 10, Bytes: 5, Ratio: 1100, RatioFrom: 1 << 20, Manifest: 1 << 20}, "too_large"},
	} {
		_, err := planOf(t, buildZip(t, c.items), c.lim)
		var inv *importInvalid
		ok := errors.As(err, &inv)
		if !ok || inv.Reason != c.reason {
			t.Errorf("%s: err = %v, want reason %q", c.name, err, c.reason)
		}
	}
	// A deflated entry declaring 1 TiB for a few bytes (a zip bomb whose
	// headers lie): refused on the central directory, nothing read.
	var inv *importInvalid
	if _, err := planOf(t, forgedBomb(t), defaultImportLimits); !errors.As(err, &inv) || inv.Reason != "compression" {
		t.Errorf("forged bomb: %v", err)
	}
	// A stored entry that declares another size than it has is a lie too.
	f := &zip.File{FileHeader: zip.FileHeader{Method: zip.Store, CompressedSize64: 10, UncompressedSize64: 1 << 30}}
	if entrySizesHonest(f, defaultImportLimits) {
		t.Error("a stored entry of 10 bytes declaring 1 GiB passed")
	}
}

func TestImportPureRules(t *testing.T) {
	if !importNeedsConfirm(importReplace) || importNeedsConfirm(importMerge) || !importNeedsConfirm("other") {
		t.Error("importNeedsConfirm: only merge goes without a confirmation")
	}
	n := func(id, parent string) store.Node {
		return store.Node{ID: id, ParentID: nullID(parent)}
	}
	idx := map[string]store.Node{
		"Imports": n("imp", ""), "Imports/orrby.zip": n("zip", "imp"), "Imports/old.txt": n("old", "imp"),
		"Docs": n("docs", ""), "Docs/a.txt": n("a", "docs"),
	}
	all, top := importTrashed(idx, map[string]bool{"zip": true, "imp": true})
	slices.Sort(all)
	var tops []string
	for _, x := range top {
		tops = append(tops, x.ID)
	}
	slices.Sort(tops)
	if !slices.Equal(all, []string{"a", "docs", "old"}) || !slices.Equal(tops, []string{"docs", "old"}) {
		t.Errorf("importTrashed = %q, top %q", all, tops)
	}
	plan := importPlan{Files: []importFile{
		{Path: "a.txt", File: &zip.File{FileHeader: zip.FileHeader{UncompressedSize64: 100}}},
		{Path: "b.txt", File: &zip.File{FileHeader: zip.FileHeader{UncompressedSize64: 50}}},
	}}
	have := map[string]store.Node{"a.txt": {Size: 80}}
	if got := importNeed(importMerge, plan, have, true); got != 70 {
		t.Errorf("merge need = %d, want 70", got)
	}
	if got := importNeed(importReplace, plan, have, true); got != 150 {
		t.Errorf("replace need = %d, want 150", got)
	}
	// Without the history, the old file goes to the trash, which counts:
	// the new one counts whole, unless it has the old one's size.
	if got := importNeed(importMerge, plan, have, false); got != 150 {
		t.Errorf("merge need without the history = %d, want 150", got)
	}
	if got := importNeed(importMerge, plan, map[string]store.Node{"a.txt": {Size: 100}}, false); got != 50 {
		t.Errorf("merge need of a file of the same size without the history = %d, want 50", got)
	}
}

// ---- HTTP ----

// importAddons are fake addons that take imports: what each received.
type importAddons struct {
	fakeAddons
	mu       sync.Mutex
	received map[string][]byte
	calls    []string
	block    chan struct{} // when set, the notes import waits for it
}

func newImportAddons(t *testing.T) *importAddons {
	t.Helper()
	a := &importAddons{received: map[string][]byte{}}
	handler := func(id string, status int, answer string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			u, _ := RequestUser(r.Context())
			body, _ := io.ReadAll(r.Body)
			a.mu.Lock()
			a.calls = append(a.calls, u.Username+" "+id+" "+r.Method+" "+r.URL.Path)
			a.received[u.Username+" "+id] = body
			block := a.block
			a.mu.Unlock()
			if id == "calendar" && r.URL.Path == "/calendars" {
				oneCalendar(w)
				return
			}
			if r.URL.Path == "/export" || (id == "calendar" && r.URL.Path == "/calendars/1/export") {
				if id == "notes" {
					w.Header().Set("Content-Type", "application/zip")
					_, _ = w.Write(buildZip(t, []zipItem{{name: "Work/", method: zip.Store}, {name: "Work/Plan.md", body: "# Plan", method: zip.Deflate}}))
					return
				}
				w.Header().Set("Content-Type", "text/calendar")
				_, _ = w.Write([]byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:1@orrby\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"))
				return
			}
			if block != nil && id == "notes" {
				select {
				case <-block:
				case <-r.Context().Done():
					return
				}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(answer))
		})
	}
	a.fakeAddons = fakeAddons{
		states: map[string]AddonState{"notes": AddonRunning, "calendar": AddonRunning, "reminders": AddonInError},
		handlers: map[string]http.Handler{
			"notes": handler("notes", http.StatusOK, `{"added": 1, "updated": 0, "unchanged": 0, "skipped": [], "simplified": [{"name": "Plan", "lost": ["nested_folder"]}], "more": 0}`),
			"calendar": handler("calendar", http.StatusUnprocessableEntity,
				`{"error": {"code": "import_over_limit", "message": "too many", "unit": "events", "existing": 19999, "adding": 1, "limit": 20000}}`),
		},
	}
	return a
}

type importTest struct {
	*filesTest
	addons *importAddons
}

func newImportTest(t *testing.T) *importTest {
	t.Helper()
	addons := newImportAddons(t)
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	ctx, cancel := contextWithCancel(t)
	done := make(chan struct{})
	go func() { f.srv.TaskWorker(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return &importTest{filesTest: f, addons: addons}
}

// archiveIn stores data as the file name in space under parent, and
// returns its id.
func (it *importTest) archiveIn(space int64, parent, name string, data []byte) string {
	it.t.Helper()
	id := "arc-" + name + fmt.Sprint(space)
	it.addFile(id, space, parent, name, string(data))
	return id
}

func (it *importTest) startImport(c *http.Cookie, node, mode string) (int64, int, map[string]any) {
	it.t.Helper()
	rec := it.do(http.MethodPost, "/api/v1/account/import", map[string]any{"node": node, "mode": mode}, withCookie(c))
	if rec.Code != http.StatusAccepted {
		return 0, rec.Code, decodeMap(it.t, rec.Body)
	}
	return decodeAs[importStartedJSON](it.t, rec).Task, rec.Code, nil
}

// waitTask waits for the task's end and returns it with its summary.
func (it *importTest) waitTask(id int64) (store.Task, importReportJSON) {
	it.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		task, err := it.srv.q.GetTask(it.t.Context(), id)
		if err != nil {
			it.t.Fatal(err)
		}
		if task.State != "queued" && task.State != "running" {
			var rep importReportJSON
			if task.Result.Valid {
				if err := json.Unmarshal([]byte(task.Result.String), &rep); err != nil {
					it.t.Fatal(err)
				}
			}
			return task, rep
		}
		if time.Now().After(deadline) {
			it.t.Fatalf("task %d still %s", id, task.State)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (it *importTest) mustImport(c *http.Cookie, node, mode string) importReportJSON {
	it.t.Helper()
	id, code, body := it.startImport(c, node, mode)
	if code != http.StatusAccepted {
		it.t.Fatalf("import: %d %v", code, body)
	}
	task, rep := it.waitTask(id)
	if task.State != "done" {
		it.t.Fatalf("task %s (%v): %+v", task.State, task.ErrorCode, rep)
	}
	return rep
}

// tree is every live node of a space but the archives: path, and content
// for a file.
func (it *importTest) tree(space int64) map[string]string {
	it.t.Helper()
	idx, err := it.srv.spaceIndex(it.t.Context(), it.srv.q, space)
	if err != nil {
		it.t.Fatal(err)
	}
	out := map[string]string{}
	for p, n := range idx {
		if strings.HasPrefix(n.ID, "arc-") {
			continue
		}
		if n.IsDir {
			out[p+"/"] = ""
			continue
		}
		rc, err := it.srv.openBlob(it.t.Context(), n)
		if err != nil {
			it.t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		out[p] = string(b)
	}
	return out
}

func (it *importTest) seedAlex() {
	it.exec(`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('docs', ?, 'Docs', 1), ('pics', ?, 'Pictures', 1), ('empty', ?, 'Empty', 1)`,
		it.alexSpace, it.alexSpace, it.alexSpace)
	it.addFile("plan", it.alexSpace, "docs", "plan.txt", "the plan")
	it.addFile("cat", it.alexSpace, "pics", "cat.jpg", "meow")
	it.addFile("top", it.alexSpace, "", "notes.txt", "top")
}

// An export brought back in the same account doubles nothing; in another
// account, it gives the same tree, the same contents and the same notes.
func TestAccountImportRoundTrip(t *testing.T) {
	it := newImportTest(t)
	it.seedAlex()
	before := it.tree(it.alexSpace)
	export := it.do(http.MethodGet, "/api/v1/account/export", nil, withCookie(it.alexC))
	wantStatus(t, export, http.StatusOK)
	data := export.Body.Bytes()

	arc := it.archiveIn(it.alexSpace, "", "orrby-alex.zip", data)
	rep := it.mustImport(it.alexC, arc, importMerge)
	if rep.Files.State != "done" || rep.Files.Added != 0 || rep.Files.Updated != 0 || rep.Files.Unchanged != 3 || rep.Files.Folders != 0 {
		t.Errorf("merge into the same account: %+v", rep.Files)
	}
	if after := it.tree(it.alexSpace); !mapsEqual(before, after) {
		t.Errorf("tree changed:\n%v\n%v", before, after)
	}

	samID := it.createUser(it.adminC, "sam", false)
	samC := sessionCookieOf(t, it.login("sam", userPassword, false))
	var samSpace int64
	if err := it.db.QueryRowContext(t.Context(), `SELECT id FROM spaces WHERE owner_id = ?`, samID).Scan(&samSpace); err != nil {
		t.Fatal(err)
	}
	arc = it.archiveIn(samSpace, "", "orrby-alex.zip", data)
	rep = it.mustImport(samC, arc, importMerge)
	if rep.Files.Added != 3 || rep.Files.Folders != 3 || len(rep.Files.Skipped) != 0 {
		t.Errorf("import into sam: %+v", rep.Files)
	}
	if got := it.tree(samSpace); !mapsEqual(before, got) {
		t.Errorf("sam's tree:\n%v\nwant\n%v", got, before)
	}
	// The notes sam's import gave the addon are alex's export, as sam.
	it.addons.mu.Lock()
	notes := it.addons.received["sam notes"]
	calls := slices.Clone(it.addons.calls)
	it.addons.mu.Unlock()
	zr, err := zip.NewReader(bytes.NewReader(notes), int64(len(notes)))
	if err != nil {
		t.Fatalf("notes given to the addon: %v", err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if !slices.Equal(names, []string{"Work/", "Work/Plan.md"}) {
		t.Errorf("notes zip = %q", names)
	}
	if !slices.Contains(calls, "sam notes POST /import/merge") || slices.Contains(calls, "sam reminders POST /import/merge") {
		t.Errorf("calls = %q", calls)
	}
	// Each part told: notes imported, calendar's 422 as it was, reminders in error.
	got := map[string]importAddonJSON{}
	for _, a := range rep.Addons {
		got[a.ID] = a
	}
	if got["notes"].State != "imported" || got["notes"].Added != 1 || len(got["notes"].Simplified) != 1 {
		t.Errorf("notes part: %+v", got["notes"])
	}
	if c := got["calendar"]; c.State != "error" || c.Reason != "import_over_limit" || !strings.Contains(string(c.Error), `"limit":20000`) {
		t.Errorf("calendar part: %+v %s", c, c.Error)
	}
	if got["reminders"].State != "not_in_archive" {
		t.Errorf("reminders part: %+v", got["reminders"])
	}
	if n := it.count(`SELECT count(*) FROM audit_log WHERE action = 'account.import'`); n != 2 {
		t.Errorf("%d audit lines, want 2", n)
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// A file changed since the export gets a new version: the same node, the
// old content kept by the history.
func TestAccountImportMergeNewVersion(t *testing.T) {
	it := newImportTest(t)
	it.exec(`INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (?, 1, 0)`, it.alexSpace)
	oldKey := it.addFile("plan", it.alexSpace, "", "plan.txt", "old plan")
	data := buildZip(t, []zipItem{manifestItem(), {name: "files/plan.txt", body: "new plan", method: zip.Deflate},
		{name: "files/new.txt", body: "new", method: zip.Deflate}})
	arc := it.archiveIn(it.alexSpace, "", "a.zip", data)
	rep := it.mustImport(it.alexC, arc, importMerge)
	if rep.Files.Updated != 1 || rep.Files.Added != 1 {
		t.Fatalf("%+v", rep.Files)
	}
	if got := it.tree(it.alexSpace); got["plan.txt"] != "new plan" || got["new.txt"] != "new" {
		t.Errorf("tree = %v", got)
	}
	if n := it.count(`SELECT count(*) FROM history_blobs WHERE node_id = 'plan' AND object_key = ?`, oldKey); n != 1 {
		t.Errorf("the old content is not in the history (%d)", n)
	}
}

// Replace puts the whole space in the trash in one batch, the archive and
// its folder excepted, and asks a recent confirmation first.
func TestAccountImportReplace(t *testing.T) {
	it := newImportTest(t)
	it.seedAlex()
	it.exec(`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('imports', ?, 'Imports', 1)`, it.alexSpace)
	it.addFile("keepme", it.alexSpace, "imports", "older.txt", "older")
	data := buildZip(t, []zipItem{manifestItem(), {name: "files/fresh.txt", body: "fresh", method: zip.Deflate}})
	arc := it.archiveIn(it.alexSpace, "imports", "a.zip", data)

	before := it.snapshot()
	it.staleBy()
	_, code, body := it.startImport(it.alexC, arc, importReplace)
	if code != http.StatusForbidden || body["error"].(map[string]any)["code"] != "confirm_required" {
		t.Fatalf("unconfirmed replace: %d %v", code, body)
	}
	if it.snapshot() != before {
		t.Error("a refused replace changed the space")
	}
	alexC := sessionCookieOf(t, it.login("alex", userPassword, false))
	rep := it.mustImport(alexC, arc, importReplace)
	if rep.Files.Added != 1 || rep.Files.Trashed != 7 {
		t.Errorf("%+v", rep.Files)
	}
	if got := it.tree(it.alexSpace); !mapsEqual(got, map[string]string{"Imports/": "", "fresh.txt": "fresh"}) {
		t.Errorf("tree after replace = %v", got)
	}
	if n := it.count(`SELECT count(DISTINCT trash_batch) FROM nodes WHERE deleted_at IS NOT NULL AND space_id = ?`, it.alexSpace); n != 1 {
		t.Errorf("%d trash batches, want 1", n)
	}
	if n := it.count(`SELECT count(*) FROM nodes WHERE id IN ('imports', ?) AND deleted_at IS NULL`, arc); n != 2 {
		t.Error("the archive or its folder went to the trash")
	}
	rec := it.do(http.MethodPost, "/api/v1/nodes/docs/restore", nil, withCookie(alexC))
	wantStatus(t, rec, http.StatusOK)
	if got := it.tree(it.alexSpace); got["Docs/plan.txt"] != "the plan" {
		t.Errorf("restored tree = %v", got)
	}
}

// The archive must be the caller's own, in their personal space; a broken
// archive, an unknown manifest or a quota too small are refused before the
// queue, and nothing is written.
func TestAccountImportRefusals(t *testing.T) {
	it := newImportTest(t)
	good := buildZip(t, []zipItem{manifestItem(), {name: "files/big.bin", body: strings.Repeat("x", 5000), method: zip.Store}})
	adminArc := it.archiveIn(it.adminSpace, "", "admin.zip", good)
	it.exec(`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('folder', ?, 'F', 1)`, it.alexSpace)
	for _, node := range []string{adminArc, "folder", "nope", ""} {
		if _, code, body := it.startImport(it.alexC, node, importMerge); code != http.StatusNotFound {
			t.Errorf("node %q: %d %v", node, code, body)
		}
	}
	// A file of a team space, even one alex can write in.
	it.exec(`INSERT INTO spaces (id, name, type) VALUES (900, 'Team', 'managed')`)
	teamArc := it.archiveIn(900, "", "team.zip", good)
	if _, code, _ := it.startImport(it.alexC, teamArc, importMerge); code != http.StatusNotFound {
		t.Errorf("team archive: %d", code)
	}
	var before string
	for name, c := range map[string]struct {
		data   []byte
		reason string
	}{
		"notzip":   {[]byte("hello"), "not_zip"},
		"manifest": {buildZip(t, []zipItem{{name: "orrby-export.json", body: `{"format": 9}`}}), "format"},
		"bomb":     {forgedBomb(t), "compression"},
	} {
		arc := it.archiveIn(it.alexSpace, "", name+".zip", c.data)
		before = it.snapshot()
		_, code, body := it.startImport(it.alexC, arc, importMerge)
		e, _ := body["error"].(map[string]any)
		if code != http.StatusUnprocessableEntity || e["code"] != "import_invalid" || e["reason"] != c.reason {
			t.Errorf("%s: %d %v", name, code, body)
		}
		if it.snapshot() != before {
			t.Errorf("%s: something was written", name)
		}
	}
	arc := it.archiveIn(it.alexSpace, "", "good.zip", good)
	it.exec(`UPDATE users SET quota_bytes = 6000 WHERE id = ?`, it.alex.ID)
	before = it.snapshot()
	_, code, body := it.startImport(it.alexC, arc, importMerge)
	e, _ := body["error"].(map[string]any)
	if code != http.StatusUnprocessableEntity || e["code"] != "import_over_quota" || e["need"] != float64(5000) {
		t.Errorf("over quota: %d %v", code, body)
	}
	if it.snapshot() != before || it.count(`SELECT count(*) FROM tasks`) != 0 {
		t.Error("an import over the quota wrote something")
	}
	// Exports turned off do not stop an import.
	it.exec(`UPDATE users SET quota_bytes = NULL WHERE id = ?`, it.alex.ID)
	it.exec(`INSERT INTO settings (key, value) VALUES (?, 'false') ON CONFLICT (key) DO UPDATE SET value = 'false'`, settingPersonalExport)
	if rep := it.mustImport(it.alexC, arc, importMerge); rep.Files.Added != 1 {
		t.Errorf("with exports off: %+v", rep.Files)
	}
}

// One import at a time per person; a cancel keeps what was imported and
// says it in the summary.
func TestAccountImportOneAtATimeAndCancel(t *testing.T) {
	it := newImportTest(t)
	it.addons.block = make(chan struct{})
	data := buildZip(t, []zipItem{manifestItem(), {name: "files/a.txt", body: "a", method: zip.Deflate},
		{name: "notes/Inbox.md", body: "inbox", method: zip.Deflate}})
	arc := it.archiveIn(it.alexSpace, "", "a.zip", data)
	id, code, body := it.startImport(it.alexC, arc, importMerge)
	if code != http.StatusAccepted {
		t.Fatalf("%d %v", code, body)
	}
	if _, code, body := it.startImport(it.alexC, arc, importMerge); code != http.StatusConflict || body["error"].(map[string]any)["code"] != "import_running" {
		t.Errorf("second import: %d %v", code, body)
	}
	// Wait for the run to reach the notes addon, then cancel it there.
	deadline := time.Now().Add(10 * time.Second)
	for {
		it.addons.mu.Lock()
		_, reached := it.addons.received["alex notes"]
		it.addons.mu.Unlock()
		if reached {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the import never reached the notes")
		}
		time.Sleep(5 * time.Millisecond)
	}
	wantStatus(t, it.do(http.MethodPost, fmt.Sprintf("/api/v1/tasks/%d/cancel", id), nil, withCookie(it.alexC)), http.StatusNoContent)
	task, rep := it.waitTask(id)
	if task.State != "cancelled" || !rep.Cancelled || rep.Files.Added != 1 {
		t.Errorf("task %s, summary %+v", task.State, rep)
	}
	if got := it.tree(it.alexSpace); got["a.txt"] != "a" {
		t.Errorf("what was imported before the cancel is gone: %v", got)
	}
	// The task ended: another import may start.
	it.addons.mu.Lock()
	it.addons.block = nil
	it.addons.mu.Unlock()
	if rep := it.mustImport(it.alexC, arc, importMerge); rep.Files.Unchanged != 1 {
		t.Errorf("%+v", rep.Files)
	}
}

// A retry, or a start after a restart, never imports again.
func TestAccountImportNoSecondStart(t *testing.T) {
	it := newImportTest(t)
	k := importKind{s: it.srv}
	params, _ := json.Marshal(importParams{Mode: importReplace})
	_, err := k.Run(t.Context(), addonTask(it.alex.ID, params, 2), func(float64) {})
	if code := taskErrorCode(err); code != "import_interrupted" {
		t.Errorf("second start: %v", err)
	}
	params, _ = json.Marshal(importParams{Mode: importMerge, Encrypted: true, Key: "gone"})
	_, err = k.Run(t.Context(), addonTask(it.alex.ID, params, 1), func(float64) {})
	if code := taskErrorCode(err); code != "passphrase_needed" {
		t.Errorf("passphrase forgotten: %v", err)
	}
}

// An archive encrypted with a passphrase: refused without it or with a
// wrong one, at once; imported with it. The passphrase is written nowhere.
func TestAccountImportEncrypted(t *testing.T) {
	defer agecrypt.SetWorkFactorForTests(10)()
	it := newImportTest(t)
	plain := buildZip(t, []zipItem{manifestItem(), {name: "files/secret.txt", body: "hidden", method: zip.Deflate}})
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
	for pass, want := range map[string]string{"": "passphrase_required", "wrong one": "passphrase_wrong"} {
		rec := it.do(http.MethodPost, "/api/v1/account/import", map[string]any{"node": arc, "mode": "merge", "passphrase": pass}, withCookie(it.alexC))
		if body := decodeMap(t, rec.Body); rec.Code != http.StatusUnprocessableEntity || body["error"].(map[string]any)["code"] != want {
			t.Errorf("passphrase %q: %d %v", pass, rec.Code, body)
		}
	}
	rec := it.do(http.MethodPost, "/api/v1/account/import", map[string]any{"node": arc, "mode": "merge", "passphrase": "correct horse battery"}, withCookie(it.alexC))
	wantStatus(t, rec, http.StatusAccepted)
	task, rep := it.waitTask(decodeAs[importStartedJSON](t, rec).Task)
	if task.State != "done" || rep.Files.Added != 1 || it.tree(it.alexSpace)["secret.txt"] != "hidden" {
		t.Errorf("task %s: %+v", task.State, rep.Files)
	}
	if strings.Contains(task.Params, "horse") || it.count(`SELECT count(*) FROM audit_log WHERE details LIKE '%horse%'`) != 0 {
		t.Errorf("the passphrase was written: %s", task.Params)
	}
}
