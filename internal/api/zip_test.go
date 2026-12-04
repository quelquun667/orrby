package api

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// zipAsk sends POST /zip for ids, as c (no session when c is nil).
func (e *testEnv) zipAsk(c *http.Cookie, ids ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	var opts []reqOpt
	if c != nil {
		opts = append(opts, withCookie(c))
	}
	return e.do(http.MethodPost, "/api/v1/zip", map[string]any{"ids": ids}, opts...)
}

// zipToken plans the zip of ids as c and returns its token.
func (e *testEnv) zipToken(c *http.Cookie, ids ...string) string {
	e.t.Helper()
	rec := e.zipAsk(c, ids...)
	wantStatus(e.t, rec, http.StatusOK)
	return decodeAs[zipPlanJSON](e.t, rec).Token
}

// zipFetch plans the zip of ids as c, then follows its link: the answer of
// the GET, or the refusal of the POST.
func (e *testEnv) zipFetch(c *http.Cookie, ids ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	rec := e.zipAsk(c, ids...)
	if rec.Code != http.StatusOK {
		return rec
	}
	return e.do(http.MethodGet, "/api/v1/zip/"+decodeAs[zipPlanJSON](e.t, rec).Token, nil, withCookie(c))
}

// zipCheckOf reads what POST /zip said, its token checked then blanked.
func zipCheckOf(t *testing.T, rec *httptest.ResponseRecorder) zipPlanJSON {
	t.Helper()
	wantStatus(t, rec, http.StatusOK)
	c := decodeAs[zipPlanJSON](t, rec)
	if len(c.Token) < 26 {
		t.Errorf("token %q: under 128 bits", c.Token)
	}
	c.Token = ""
	return c
}

// readZip opens a zip answer and returns its entries' names and contents
// (a folder's content is "").
func readZip(t *testing.T, rec *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	wantStatus(t, rec, http.StatusOK)
	if ct := rec.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("Content-Type = %q", ct)
	}
	body := rec.Body.Bytes()
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(b)
	}
	return out
}

func zipNames(m map[string]string) string {
	var names []string
	for n := range m {
		names = append(names, n)
	}
	slices.Sort(names)
	return strings.Join(names, ",")
}

func TestZipDownload(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	f.addFile("a", f.alexSpace, "docs", "a.txt", "alpha")
	f.addNode("sub", f.alexSpace, "docs", "Sub", true)
	f.addFile("b", f.alexSpace, "sub", "b.jpg", "beta")
	f.addFile("top", f.alexSpace, "", "a.txt", "top")

	rec := f.zipFetch(f.alexC, "docs")
	got := readZip(t, rec)
	if zipNames(got) != "Docs/,Docs/Sub/,Docs/Sub/b.jpg,Docs/a.txt" || got["Docs/a.txt"] != "alpha" || got["Docs/Sub/b.jpg"] != "beta" {
		t.Errorf("zip of Docs = %v", got)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `"Docs.zip"`) {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("headers = %v", rec.Header())
	}

	// Two "a.txt": the second is numbered; the name is the date's.
	rec = f.zipFetch(f.alexC, "top", "a", "nope")
	if got := readZip(t, rec); zipNames(got) != "a (2).txt,a.txt" || got["a.txt"] != "top" || got["a (2).txt"] != "alpha" {
		t.Errorf("zip of two a.txt = %v", got)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `"Orrby-`) {
		t.Errorf("Content-Disposition = %q", cd)
	}

	// The plan says the same, without the zip.
	rec = f.zipAsk(f.alexC, "docs")
	if c := zipCheckOf(t, rec); c != (zipPlanJSON{Name: "Docs.zip", Files: 2, Folders: 2, Bytes: 9}) {
		t.Errorf("check = %+v", c)
	}

	// Somebody else's items, the admin included, are not found; nor is a
	// trashed one.
	for _, ask := range []func(*http.Cookie, ...string) *httptest.ResponseRecorder{f.zipFetch, f.zipAsk} {
		wantError(t, ask(f.adminC, "docs", "top"), http.StatusNotFound, "not_found")
	}
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'top'`)
	wantError(t, f.zipFetch(f.alexC, "top"), http.StatusNotFound, "not_found")

	// No id, too many ids.
	wantError(t, f.zipAsk(f.alexC), http.StatusUnprocessableEntity, "validation")
	many := make([]string, maxZipIDs+1)
	for i := range many {
		many[i] = "a"
	}
	wantError(t, f.zipAsk(f.alexC, many...), http.StatusUnprocessableEntity, "validation")
	// Without a session.
	wantStatus(t, f.zipAsk(nil, "docs"), http.StatusUnauthorized)
}

// The full-width "／", "＼", "．" and "：" leave POST /zip, and the account's
// archive, as "_": a Windows unzip tool would read them as "/", "\", "."
// and ":".
func TestZipFullWidthNames(t *testing.T) {
	f := newFilesTest(t, func(o *Options) { o.Addons = newExportAddons(t, http.StatusOK) })
	f.addNode("dir", f.alexSpace, "", "．．", true)
	f.addFile("a", f.alexSpace, "dir", "a／b＼c.txt", "alpha")
	f.addFile("c", f.alexSpace, "", "Ｃ：x.txt", "drive")
	want := "__/,__/a_b_c.txt,Ｃ_x.txt"
	if got := readZip(t, f.zipFetch(f.alexC, "dir", "c")); zipNames(got) != want || got["__/a_b_c.txt"] != "alpha" {
		t.Errorf("POST /zip = %s\nwant %s", zipNames(got), want)
	}
	got, _ := exportOf(t, f, f.alexC)
	for _, n := range []string{"files/__/", "files/__/a_b_c.txt", "files/Ｃ_x.txt"} {
		if _, ok := got[n]; !ok {
			t.Errorf("%s not in the export: %s", n, zipNames(got))
		}
	}
}

func TestZipAccessAndSpaces(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.alex.ID)
	f.addNode("pub", 200, "", "Public", true)
	f.addFile("p1", 200, "pub", "plan.txt", "plan")
	f.addNode("hr", 200, "pub", "HR-secret", true)
	f.addFile("pay", 200, "hr", "payroll.csv", "1")
	f.addNode("box", 200, "pub", "Dropbox-folder", true)
	f.addFile("boxf", 200, "box", "dropped.txt", "d")
	f.exec(`UPDATE nodes SET hidden_without_access = 1, inherit_acl = 0 WHERE id = 'hr'`)
	f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = 'box'`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'box', 'user', ?, 'drop')`, f.alex.ID)
	f.addFile("mine", f.alexSpace, "", "mine.txt", "me")

	// A selection across two spaces; the hidden folder and the drop box are
	// left out and never named, even when their ids are sent.
	rec := f.zipFetch(f.alexC, "pub", "mine", "hr", "pay", "box")
	if got := zipNames(readZip(t, rec)); got != "Public/,Public/plan.txt,mine.txt" {
		t.Errorf("alex's zip = %s", got)
	}
	for _, never := range []string{"HR-secret", "payroll", "Dropbox-folder", "dropped"} {
		if bytes.Contains(rec.Body.Bytes(), []byte(never)) {
			t.Errorf("%q is in the zip's bytes", never)
		}
	}
	// The admin sees all of Team.
	rec = f.zipFetch(f.adminC, "pub")
	if got := zipNames(readZip(t, rec)); got != "Public/,Public/Dropbox-folder/,Public/Dropbox-folder/dropped.txt,Public/HR-secret/,Public/HR-secret/payroll.csv,Public/plan.txt" {
		t.Errorf("admin's zip = %s", got)
	}

	// Over the limits: refused before the first byte, with its own code.
	old := defaultZipLimits
	defaultZipLimits = zipLimits{Entries: 1, Bytes: 1 << 20}
	t.Cleanup(func() { defaultZipLimits = old })
	for _, ask := range []func(*http.Cookie, ...string) *httptest.ResponseRecorder{f.zipFetch, f.zipAsk} {
		wantError(t, ask(f.alexC, "pub"), http.StatusUnprocessableEntity, "zip_too_large")
	}
	defaultZipLimits = old

	// A file trashed, deleted or moved after the zip started is left out
	// when its turn comes; one still there is opened.
	root := zipRoot{}
	node, err := f.srv.q.GetNode(t.Context(), "p1")
	if err != nil {
		t.Fatal(err)
	}
	rc, err := f.srv.openZipEntry(t.Context(), root, node)
	if err != nil {
		t.Fatal(err)
	}
	_ = rc.Close()
	f.exec(`UPDATE nodes SET parent_id = NULL WHERE id = 'p1'`)
	if _, err := f.srv.openZipEntry(t.Context(), root, node); !errors.Is(err, errZipSkip) {
		t.Errorf("moved: %v", err)
	}
	f.exec(`UPDATE nodes SET parent_id = 'pub', deleted_at = 1 WHERE id = 'p1'`)
	if _, err := f.srv.openZipEntry(t.Context(), root, node); !errors.Is(err, errZipSkip) {
		t.Errorf("trashed: %v", err)
	}
	f.exec(`DELETE FROM nodes WHERE id = 'p1'`)
	if _, err := f.srv.openZipEntry(t.Context(), root, node); !errors.Is(err, errZipSkip) {
		t.Errorf("deleted: %v", err)
	}

	// A mounted space that is offline gives nothing.
	f.addNode("film", f.mountedSpace, "", "Film", true)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, NULL, 'user', ?, 'read')`, f.mountedSpace, f.alex.ID)
	wantError(t, f.zipFetch(f.alexC, "film"), http.StatusNotFound, "not_found")
}

func TestZipMounted(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "read"})
	m.write("music/album/song.flac", "la la")
	m.write("music/album/.cover.txt", "dot")
	album := m.index(id, "", "album", true)
	m.index(id, album, "song.flac", false)
	m.index(id, album, ".cover.txt", false)

	rec := m.zipFetch(m.alexC, album)
	got := readZip(t, rec)
	if zipNames(got) != "album/,album/song.flac" || got["album/song.flac"] != "la la" {
		t.Errorf("mounted zip = %v", got)
	}
}

// addFiles inserts n file nodes named f<i>.txt in parent, sharing one fake
// blob key (enough for a plan, not for a download).
func addFiles(f *filesTest, space int64, parent string, n int) {
	f.t.Helper()
	f.exec(`WITH RECURSIVE k(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM k WHERE i + 1 < ?)
		INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key)
		SELECT ? || '-' || i, ?, ?, 'f' || i || '.txt', 0, 1, 'k' FROM k`, n, parent, space, parent)
}

// One item sent 1,000 times, or inside another selected folder, has its
// tree read once: the trees share one budget of rows, so a repeated id
// cannot make one request read the same folder 1,000 times.
func TestZipSelectionReadOnce(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("big", f.alexSpace, "", "Big", true)
	addFiles(f, f.alexSpace, "big", 2000)
	check := func(ids ...string) func() {
		return func() {
			rec := f.zipAsk(f.alexC, ids...)
			wantStatus(t, rec, http.StatusOK)
		}
	}
	thousand := slices.Repeat([]string{"big"}, maxZipIDs)
	one, many := testing.AllocsPerRun(2, check("big")), testing.AllocsPerRun(2, check(thousand...))
	if many > 2*one {
		t.Errorf("1,000 times one id: %.0f allocations, once: %.0f", many, one)
	}

	// The budget is Entries+1 rows for the whole request: inner's 6 files
	// fit once, not twice.
	f.addNode("outer", f.alexSpace, "", "Outer", true)
	f.addNode("inner", f.alexSpace, "outer", "Inner", true)
	addFiles(f, f.alexSpace, "inner", 6)
	old := defaultZipLimits
	defaultZipLimits = zipLimits{Entries: 10, Bytes: 1 << 20}
	t.Cleanup(func() { defaultZipLimits = old })
	for _, ids := range [][]string{{"outer", "inner"}, {"inner", "outer"}, {"inner", "inner"}} {
		rec := f.zipAsk(f.alexC, ids...)
		c := zipCheckOf(t, rec)
		if c.Files != 6 {
			t.Errorf("%v: %+v", ids, c)
		}
	}
}

// A folder the caller may not list or see is not read: a hidden folder of
// many nodes inside a visible one takes nothing of the budget, so neither
// the answer nor its time tells its size.
func TestZipHiddenNotRead(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.alex.ID)
	f.addNode("pub", 200, "", "Public", true)
	f.addFile("p1", 200, "pub", "plan.txt", "plan")
	f.addNode("hr", 200, "pub", "HR", true)
	f.exec(`UPDATE nodes SET hidden_without_access = 1, inherit_acl = 0 WHERE id = 'hr'`)
	addFiles(f, 200, "hr", 30)
	f.addNode("box", 200, "pub", "Box", true)
	f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = 'box'`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'box', 'user', ?, 'drop')`, f.alex.ID)
	addFiles(f, 200, "box", 30)
	old := defaultZipLimits
	defaultZipLimits = zipLimits{Entries: 10, Bytes: 1 << 20}
	t.Cleanup(func() { defaultZipLimits = old })
	rec := f.zipAsk(f.alexC, "pub")
	if c := zipCheckOf(t, rec); c.Files != 1 || c.Folders != 1 {
		t.Errorf("check = %+v", c)
	}
}

// Two zips per account and four in all: past them, 503 busy after a short
// wait; the check takes a slot too. Every slot comes back when a zip ends.
func TestZipSlots(t *testing.T) {
	f := newFilesTest(t)
	old := zipSlotWait
	zipSlotWait = 50 * time.Millisecond
	t.Cleanup(func() { zipSlotWait = old })
	f.addFile("a", f.alexSpace, "", "a.txt", "alpha")
	f.addFile("b", f.adminSpace, "", "b.txt", "beta")
	s := f.srv
	// A link planned before the slots were taken.
	token := f.zipToken(f.alexC, "a")
	var held []func()
	// Two per account and four in all, written as numbers: a test that read
	// the constants would follow them wherever they were moved.
	for range 2 {
		release, err := takeSlot(t.Context(), &s.zipUsers, s.zipSlots, maxZipsPerUser, f.alex.ID)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, release)
	}
	for what, rec := range map[string]*httptest.ResponseRecorder{
		"plan": f.zipAsk(f.alexC, "a"),
		"zip":  f.do(http.MethodGet, "/api/v1/zip/"+token, nil, withCookie(f.alexC)),
	} {
		wantError(t, rec, http.StatusServiceUnavailable, "busy")
		if rec.Header().Get("Retry-After") == "" {
			t.Errorf("%s: no Retry-After", what)
		}
	}
	// A token that is none is 404 even when no slot is free, not a 503 that
	// would make a stranger's guess look like a real link.
	wantError(t, f.do(http.MethodGet, "/api/v1/zip/not-a-token", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	// Another account still gets one, until the server's are all taken.
	readZip(t, f.zipFetch(f.adminC, "b"))
	for range 2 {
		release, err := takeSlot(t.Context(), &s.zipUsers, s.zipSlots, maxZipsPerUser, 999)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, release)
	}
	wantError(t, f.zipAsk(f.adminC, "b"), http.StatusServiceUnavailable, "busy")
	for _, release := range held {
		release()
	}
	// A link refused for want of a slot may be followed again.
	readZip(t, f.do(http.MethodGet, "/api/v1/zip/"+token, nil, withCookie(f.alexC)))
	readZip(t, f.zipFetch(f.alexC, "a"))
	wantStatus(t, f.zipAsk(f.alexC, "a"), http.StatusOK)
	// Refused or not, every slot is back.
	wantError(t, f.zipFetch(f.alexC, "nope"), http.StatusNotFound, "not_found")
	if len(s.zipSlots) != 0 || len(s.zipUsers.slots) != 0 {
		t.Errorf("left behind: %d slots, %d accounts", len(s.zipSlots), len(s.zipUsers.slots))
	}
}

// In a mounted space, a file gone from the disk is left out of the zip;
// any other error (here, a file the server may not read) cuts it, as for
// a managed blob, rather than give a short zip that looks whole.
func TestZipMountedOpenError(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "read"})
	m.write("music/locked.txt", "secret")
	m.write("music/gone.txt", "bye")
	locked := m.index(id, "", "locked.txt", false)
	gone := m.index(id, "", "gone.txt", false)
	if err := os.Remove(filepath.Join(m.mounts, "music/gone.txt")); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(m.mounts, "music/locked.txt")
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
	if f, err := os.Open(p); err == nil { //nolint:gosec // the test's own file
		_ = f.Close()
		t.Skip("running as root: a mode of 0 does not stop reading")
	}
	root := zipRoot{Judge: recentJudge{Mounted: true, Available: true}}
	for _, c := range []struct {
		id   string
		skip bool
	}{{gone, true}, {locked, false}} {
		n, err := m.srv.q.GetNode(t.Context(), c.id)
		if err != nil {
			t.Fatal(err)
		}
		_, err = m.srv.openZipEntry(t.Context(), root, n)
		if errors.Is(err, errZipSkip) != c.skip || err == nil {
			t.Errorf("%s: %v", n.Name, err)
		}
	}
}

// Access is read again while a zip is sent, once per folder every 30
// seconds: a folder hidden from the caller after the plan was made gives
// nothing more.
func TestZipRightsReadAgain(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.alex.ID)
	f.addNode("pub", 200, "", "Public", true)
	keyA := f.addFile("a", 200, "pub", "a.txt", "alpha")
	f.addNode("z", 200, "pub", "z", true)
	f.addFile("b", 200, "z", "b.txt", "beta")
	f.addFile("c", 200, "z", "c.txt", "gamma")
	spy := newSpyStorage(f.srv.storage)
	f.srv.storage = spy
	// The plan is made; as a.txt is sent, z is hidden from alex.
	spy.onOpen = func(key string) {
		if key == keyA {
			f.exec(`UPDATE nodes SET hidden_without_access = 1, inherit_acl = 0 WHERE id = 'z'`)
		}
	}
	got := readZip(t, f.zipFetch(f.alexC, "pub"))
	if zipNames(got) != "Public/,Public/a.txt,Public/z/" {
		t.Errorf("zip = %s", zipNames(got))
	}

	// One answer per folder holds 30 seconds.
	f.exec(`UPDATE nodes SET hidden_without_access = 0, inherit_acl = 1 WHERE id = 'z'`)
	b, err := f.srv.q.GetNode(t.Context(), "b")
	if err != nil {
		t.Fatal(err)
	}
	z := zipRights{s: f.srv, user: f.alex}
	for _, step := range []struct {
		hide  bool
		after time.Duration
		want  bool
	}{{false, 0, true}, {true, 29 * time.Second, true}, {true, 2 * time.Second, false}} {
		f.exec(`UPDATE nodes SET hidden_without_access = ?, inherit_acl = ? WHERE id = 'z'`, step.hide, !step.hide)
		f.clock = f.clock.Add(step.after)
		if ok, err := z.canList(t.Context(), b); err != nil || ok != step.want {
			t.Errorf("after %v: %v, %v", step.after, ok, err)
		}
	}
}
