package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
)

// The protocol's fixes of the security review of #289 (P-H1, P-M1 to P-M4,
// the LOCK of an unmapped address).

// zeros is an endless body of zeros that counts what was read, calls at
// once when n bytes were read, and fails with fail past failAt (0: never).
type zeros struct {
	limit, failAt int64
	at            int64
	once          func()
	read          atomic.Int64
}

func (z *zeros) Read(p []byte) (int, error) {
	got := z.read.Load()
	if z.limit > 0 && got >= z.limit {
		return 0, io.EOF
	}
	if z.failAt > 0 && got >= z.failAt {
		return 0, errors.New("the client is gone")
	}
	if z.limit > 0 && int64(len(p)) > z.limit-got {
		p = p[:z.limit-got]
	}
	clear(p)
	if z.once != nil && got+int64(len(p)) >= z.at {
		f := z.once
		z.once = nil
		f()
	}
	z.read.Add(int64(len(p)))
	return len(p), nil
}

// chunked sends body without a length, as Finder and davfs2 send in chunks.
func chunked(body io.Reader) reqOpt {
	return func(r *http.Request) {
		r.Body = io.NopCloser(body)
		r.ContentLength = -1
		r.TransferEncoding = []string{"chunked"}
	}
}

// withBody sends body with a Content-Length of size.
func withBody(body io.Reader, size int64) reqOpt {
	return func(r *http.Request) {
		r.Body = io.NopCloser(body)
		r.ContentLength = size
	}
}

// teamSpace creates a team space where alex writes, of quota bytes.
func (d *davEnv) teamSpace(name string, quota int64) {
	d.t.Helper()
	wantStatus(d.t, d.do(http.MethodPost, "/api/v1/admin/spaces", map[string]any{
		"name":   name,
		"access": []any{map[string]any{"principal": map[string]any{"kind": "user", "id": d.alexID}, "level": "write"}},
		"quota":  map[string]any{"bytes": quota, "unlimited": false, "alertPercent": nil, "fullMode": "block"},
	}, withCookie(d.admin)), http.StatusCreated)
}

func (d *davEnv) davGet(p string) (int, string) {
	d.t.Helper()
	w := d.dav(http.MethodGet, p, "", davAuth("alex", d.rw))
	return w.Code, w.Body.String()
}

// The files the process holds open whose path is under dir.
func openUnder(t *testing.T, dir string) []string {
	t.Helper()
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skipf("no /proc/self/fd: %v", err)
	}
	var out []string
	for _, fd := range fds {
		l, err := os.Readlink(filepath.Join("/proc/self/fd", fd.Name()))
		if err == nil && strings.HasPrefix(l, dir+string(os.PathSeparator)) {
			out = append(out, l)
		}
	}
	return out
}

// P-H1: a PUT in chunks of 300 MB into a space of 1 MB stops before 2 MB.
func TestDAVChunkedPutStopsAtTheRoom(t *testing.T) {
	d := newDAVEnv(t)
	d.teamSpace("Team", 1_000_000)
	body := &zeros{limit: 300_000_000}
	w := d.dav(http.MethodPut, "/Team/chunk.dat", "", davAuth("alex", d.rw), chunked(body))
	if w.Code != http.StatusInsufficientStorage {
		t.Fatalf("PUT = %d %q, want 507", w.Code, w.Body.String())
	}
	if got := body.read.Load(); got >= 2_000_000 {
		t.Errorf("%d bytes read before the refusal, want under 2 MB", got)
	}
	if code, _ := d.davGet("/Team/chunk.dat"); code != http.StatusNotFound {
		t.Errorf("chunk.dat = %d after the refusal", code)
	}
	if left, _ := os.ReadDir(filepath.Join(d.srv.uploadDir, spoolDirName)); len(left) != 0 {
		t.Errorf("spool folder not empty: %v", left)
	}
	// Under the room, a PUT in chunks is saved whole.
	small := &zeros{limit: 300_000}
	wantStatus(t, d.dav(http.MethodPut, "/Team/small.dat", "", davAuth("alex", d.rw), chunked(small)), http.StatusCreated)
	if code, got := d.davGet("/Team/small.dat"); code != http.StatusOK || len(got) != 300_000 {
		t.Errorf("small.dat = %d, %d bytes", code, len(got))
	}
}

// P-H1: a PUT in chunks waits in the upload folder, never in os.TempDir.
func TestDAVChunkedPutNothingInTempDir(t *testing.T) {
	d := newDAVEnv(t)
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp) // os.TempDir from now on
	spool, err := filepath.EvalSymlinks(d.srv.uploadDir)
	if err != nil {
		t.Fatal(err)
	}
	var inTmp, inSpool []string
	body := &zeros{limit: 3 << 20, at: 2 << 20}
	body.once = func() {
		inTmp, inSpool = openUnder(t, tmp), openUnder(t, filepath.Join(spool, spoolDirName))
	}
	sp := "/" + d.space
	wantStatus(t, d.dav(http.MethodPut, sp+"/big.dat", "", davAuth("alex", d.rw), chunked(body)), http.StatusCreated)
	if len(inTmp) != 0 {
		t.Errorf("files open in os.TempDir during the PUT: %v", inTmp)
	}
	if len(inSpool) == 0 {
		t.Error("no spool file open in the upload folder during the PUT")
	}
	if entries, _ := os.ReadDir(tmp); len(entries) != 0 {
		t.Errorf("os.TempDir is not empty: %v", entries)
	}
	if code, got := d.davGet(sp + "/big.dat"); code != http.StatusOK || len(got) != 3<<20 {
		t.Errorf("big.dat = %d, %d bytes", code, len(got))
	}
}

// P-M1: a PUT that replaces a file and is cut leaves the old one in place,
// whether it has a length or comes in chunks.
func TestDAVReplaceCutKeepsTheOld(t *testing.T) {
	d := newDAVEnv(t)
	rw := davAuth("alex", d.rw)
	p := "/" + d.space + "/precious.txt"
	wantStatus(t, d.dav(http.MethodPut, p, "precious v1\n", rw), http.StatusCreated)
	for name, opt := range map[string]reqOpt{
		"with a length": withBody(&zeros{failAt: 300_000}, 2_000_000),
		"in chunks":     chunked(&zeros{failAt: 300_000}),
	} {
		if w := d.dav(http.MethodPut, p, "", rw, opt); w.Code < 400 {
			t.Errorf("%s: a cut PUT answered %d", name, w.Code)
		}
		if code, got := d.davGet(p); code != http.StatusOK || got != "precious v1\n" {
			t.Errorf("%s: precious.txt = %d %q after a cut PUT", name, code, got)
		}
	}
	if trash := d.do(http.MethodGet, "/api/v1/trash", nil, withCookie(d.alex)).Body.String(); strings.Contains(trash, "precious") {
		t.Errorf("precious.txt went to the trash: %s", trash)
	}
	// A whole PUT replaces it.
	wantStatus(t, d.dav(http.MethodPut, p, "precious v2\n", rw), http.StatusCreated)
	if _, got := d.davGet(p); got != "precious v2\n" {
		t.Errorf("after a whole PUT: %q", got)
	}
}

// coreCan answers Host.Can through the core's own access rules.
func (d *davEnv) coreCan() func(context.Context, addon.UserID, string, access.Action) (bool, error) {
	return func(ctx context.Context, viewer addon.UserID, nodeID string, a access.Action) (bool, error) {
		u, err := d.srv.q.GetUserByID(ctx, int64(viewer))
		if err != nil {
			return false, err
		}
		na, err := accessNode(ctx, d.srv.q, u, nodeID)
		if errors.Is(err, errNodeNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return access.Allows(na.Level, a), nil
	}
}

func (d *davEnv) nodeID(spaceID int64, folderID, name string) string {
	d.t.Helper()
	p := entriesPathFor(spaceID, folderID) + "?name=" + name
	var out entriesResponse
	if err := json.Unmarshal(d.do(http.MethodGet, p, nil, withCookie(d.alex)).Body.Bytes(), &out); err != nil || len(out.Children) != 1 {
		d.t.Fatalf("no %q in %q: %v", name, folderID, err)
	}
	return out.Children[0].ID
}

func entriesPathFor(spaceID int64, folderID string) string {
	if folderID == "" {
		return fmt.Sprintf("/api/v1/spaces/%d/entries", spaceID)
	}
	return "/api/v1/nodes/" + folderID + "/entries"
}

// P-M2: MOVE and COPY with Overwrite: T never lose the destination.
func TestDAVOverwriteKeepsTheDestination(t *testing.T) {
	d := newDAVEnv(t)
	rw := davAuth("alex", d.rw)
	sp := "/" + d.space
	over := withHeader("Overwrite", "T")
	to := func(p string) reqOpt { return withHeader("Destination", davAddonPath+p) }
	wantStatus(t, d.dav(http.MethodPut, sp+"/target.txt", "target v1\n", rw), http.StatusCreated)
	wantStatus(t, d.dav(http.MethodPut, sp+"/r.txt", "ro file\n", rw), http.StatusCreated)
	rID := d.nodeID(d.spaceID, "", "r.txt")
	alex := addon.UserID(d.alexID)

	// 1. A MOVE of a file the person may only read: refused before the
	// destination is touched.
	can := d.coreCan()
	d.host.CanFunc = func(ctx context.Context, v addon.UserID, id string, a access.Action) (bool, error) {
		if v == alex && id == rID && a == access.Modify {
			return false, nil // as bob on ROnly/r.txt in the review
		}
		return can(ctx, v, id, a)
	}
	wantStatus(t, d.dav("MOVE", sp+"/r.txt", "", rw, over, to(sp+"/target.txt")), http.StatusForbidden)
	if code, got := d.davGet(sp + "/target.txt"); code != http.StatusOK || got != "target v1\n" {
		t.Errorf("target.txt = %d %q after a refused MOVE", code, got)
	}
	d.host.CanFunc = can

	// 2. A MOVE the API refuses once the destination is in the trash (a
	// folder into itself): the destination comes back.
	wantStatus(t, d.dav("MKCOL", sp+"/A", "", rw), http.StatusCreated)
	wantStatus(t, d.dav("MKCOL", sp+"/A/B", "", rw), http.StatusCreated)
	wantStatus(t, d.dav(http.MethodPut, sp+"/A/B/X", "x v1\n", rw), http.StatusCreated)
	if w := d.dav("MOVE", sp+"/A", "", rw, over, to(sp+"/A/B/X")); w.Code < 400 {
		t.Fatalf("MOVE of a folder into itself = %d", w.Code)
	}
	if code, got := d.davGet(sp + "/A/B/X"); code != http.StatusOK || got != "x v1\n" {
		t.Errorf("A/B/X = %d %q after a failed MOVE: not restored", code, got)
	}

	// 3. A COPY over a file of a full space: 507, the old file whole.
	d.teamSpace("Team", 500_000)
	wantStatus(t, d.dav(http.MethodPut, "/Team/keep.txt", "keep v1\n", rw), http.StatusCreated)
	wantStatus(t, d.dav(http.MethodPut, sp+"/f1.dat", strings.Repeat("a", 400_000), rw), http.StatusCreated)
	wantStatus(t, d.dav(http.MethodPut, "/Team/fill.dat", strings.Repeat("b", 400_000), rw), http.StatusCreated)
	wantStatus(t, d.dav("COPY", sp+"/f1.dat", "", rw, over, to("/Team/keep.txt")), http.StatusInsufficientStorage)
	if code, got := d.davGet("/Team/keep.txt"); code != http.StatusOK || got != "keep v1\n" {
		t.Errorf("keep.txt = %d %q after a refused COPY", code, got)
	}
	if trash := d.do(http.MethodGet, "/api/v1/trash", nil, withCookie(d.alex)).Body.String(); strings.Contains(trash, "keep.txt") || strings.Contains(trash, `"X"`) {
		t.Errorf("a destination stayed in the trash: %s", trash)
	}

	// 4. A COPY of a folder refused for room leaves no empty file.
	wantStatus(t, d.dav("MKCOL", sp+"/Q", "", rw), http.StatusCreated)
	wantStatus(t, d.dav(http.MethodPut, sp+"/Q/f1.dat", strings.Repeat("c", 400_000), rw), http.StatusCreated)
	wantStatus(t, d.dav("COPY", sp+"/Q", "", rw, to("/Team/Q")), http.StatusInsufficientStorage)
	if code, _ := d.davGet("/Team/Q/f1.dat"); code != http.StatusNotFound {
		t.Errorf("Team/Q/f1.dat = %d after a refused COPY, want 404 (no empty file)", code)
	}
}

// F2: a LOCK of an unmapped address makes the file, or tells it could not.
func TestDAVLockCreatesOrRefuses(t *testing.T) {
	d := newDAVEnv(t)
	sp := "/" + d.space
	lock := `<?xml version="1.0"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype><D:owner>alex</D:owner></D:lockinfo>`
	wantStatus(t, d.dav("LOCK", sp+"/new.txt", lock, davAuth("alex", d.rw)), http.StatusCreated)
	if code, got := d.davGet(sp + "/new.txt"); code != http.StatusOK || got != "" {
		t.Errorf("new.txt = %d %q after its LOCK", code, got)
	}
	if w := d.dav("LOCK", sp+"/ro.txt", lock, davAuth("alex", d.ro)); w.Code != http.StatusForbidden {
		t.Errorf("LOCK with a read token = %d, want 403", w.Code)
	}
	if code, _ := d.davGet(sp + "/ro.txt"); code != http.StatusNotFound {
		t.Errorf("ro.txt = %d after a refused LOCK", code)
	}
}

// P-M4: a PUT longer than the server's ReadTimeout is not cut while its
// bytes come.
func TestDAVSlowPut(t *testing.T) {
	d := newDAVEnv(t)
	srv := httptest.NewUnstartedServer(d.h)
	srv.Config.ReadTimeout = 300 * time.Millisecond
	srv.Config.WriteTimeout = 300 * time.Millisecond
	srv.Start()
	defer srv.Close()
	pr, pw := io.Pipe()
	go func() {
		for range 10 {
			time.Sleep(100 * time.Millisecond)
			if _, err := pw.Write(bytes.Repeat([]byte("z"), 1000)); err != nil {
				return
			}
		}
		_ = pw.Close()
	}()
	p := "/" + d.space + "/slow.txt"
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, srv.URL+davAddonPath+p, pr)
	if err != nil {
		t.Fatal(err)
	}
	davAuth("alex", d.rw)(req)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("slow PUT: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("slow PUT = %d", resp.StatusCode)
	}
	if code, got := d.davGet(p); code != http.StatusOK || len(got) != 10_000 {
		t.Errorf("slow.txt = %d, %d bytes", code, len(got))
	}
}

// P-M3: a folder of 20,000 entries is read in pages, whole, in under 10 s;
// a path is resolved by name; hidden entries stay out of both.
func TestDAVLargeFolder(t *testing.T) {
	d := newDAVEnv(t)
	rw := davAuth("alex", d.rw)
	sp := "/" + d.space
	wantStatus(t, d.dav("MKCOL", sp+"/Big", "", rw), http.StatusCreated)
	big := d.nodeID(d.spaceID, "", "Big")
	const n = 20000
	if _, err := d.db.ExecContext(t.Context(), `WITH RECURSIVE k(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM k WHERE i < ?)
		INSERT INTO nodes (id, space_id, parent_id, name, is_dir) SELECT printf('big-%06d', i), ?, ?, printf('dossier-%06d', i), 1 FROM k`,
		n, d.spaceID, big); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	w := d.dav("PROPFIND", sp+"/Big/", "", rw, withHeader("Depth", "1"))
	took := time.Since(start)
	wantStatus(t, w, http.StatusMultiStatus)
	body := w.Body.String()
	if got := strings.Count(body, "<D:response>"); got != n+1 {
		t.Errorf("%d responses, want %d", got, n+1)
	}
	if !strings.HasSuffix(strings.TrimSpace(body), "</D:multistatus>") {
		t.Error("the 207 is cut")
	}
	if limit := 10 * time.Second; took > limit && !raceEnabled {
		t.Errorf("PROPFIND of %d entries took %v, want under %v", n, took, limit)
	}
	t.Logf("PROPFIND Depth 1 of %d entries: %v", n, took)
	start = time.Now()
	wantStatus(t, d.dav("PROPFIND", sp+"/Big/dossier-019999", "", rw, withHeader("Depth", "0")), http.StatusMultiStatus)
	if took := time.Since(start); took > time.Second && !raceEnabled {
		t.Errorf("PROPFIND Depth 0 of one entry took %v", took)
	}
	// The lean route: pages, a name, and the rules of .../children.
	var page entriesResponse
	_ = json.Unmarshal(d.do(http.MethodGet, entriesPathFor(d.spaceID, big)+"?limit=5&after=dossier-000010", nil, bearer(d.ro)).Body.Bytes(), &page)
	if len(page.Children) != 5 || page.Children[0].Name != "dossier-000011" || page.Next != "dossier-000015" || page.Children[0].ChildCount != nil {
		t.Errorf("a page: %+v", page)
	}
	wantStatus(t, d.do(http.MethodGet, entriesPathFor(d.spaceID, big)+"?limit=0", nil, bearer(d.ro)), http.StatusBadRequest)
	d.createUser(d.admin, "bob", false)
	bob := sessionCookieOf(t, d.login("bob", userPassword, false))
	for _, p := range []string{entriesPathFor(d.spaceID, big) + "?name=dossier-000001", entriesPathFor(d.spaceID, "") + "?name=Big", entriesPathFor(d.spaceID, big)} {
		if w := d.do(http.MethodGet, p, nil, withCookie(bob)); w.Code < 400 || strings.Contains(w.Body.String(), "dossier-") {
			t.Errorf("bob reads %s: %d %s", p, w.Code, w.Body.String())
		}
	}
}

// held is a body that tells when it is first read, then waits for release.
type held struct {
	started chan<- struct{}
	release <-chan struct{}
	once    bool
}

func (h *held) Read([]byte) (int, error) {
	if !h.once {
		h.once = true
		h.started <- struct{}{}
	}
	<-h.release
	return 0, io.EOF
}

// A PUT past the bounds of PUTs at once is refused 503.
func TestDAVPutSlots(t *testing.T) {
	d := newDAVEnv(t)
	sp := "/" + d.space
	started, release := make(chan struct{}, 4), make(chan struct{})
	done := make(chan int, 4)
	for i := range 4 {
		go func() {
			w := d.dav(http.MethodPut, fmt.Sprintf("%s/p%d.txt", sp, i), "", davAuth("alex", d.rw), chunked(&held{started: started, release: release}))
			done <- w.Code
		}()
	}
	for range 4 {
		<-started
	}
	w := d.dav(http.MethodPut, sp+"/p5.txt", "x", davAuth("alex", d.rw))
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Errorf("a fifth PUT at once = %d, want 503 with Retry-After", w.Code)
	}
	close(release)
	for range 4 {
		if c := <-done; c != http.StatusCreated {
			t.Errorf("a PUT in progress ended %d", c)
		}
	}
	wantStatus(t, d.dav(http.MethodPut, sp+"/p5.txt", "x", davAuth("alex", d.rw)), http.StatusCreated)
}

// The room can go between the reservation and the spool file: a spool that
// answers addon.ErrDiskFull is a 507 and nothing is written, as a refused
// reservation is.
func TestDAVPutSpoolFullIs507(t *testing.T) {
	d := newDAVEnv(t)
	rw := davAuth("alex", d.rw)
	sp := "/" + d.space
	d.host.Spooler = func() (*os.File, error) { return nil, fmt.Errorf("spool: %w", addon.ErrDiskFull) }
	w := d.dav(http.MethodPut, sp+"/full.txt", "", rw, chunked(&zeros{limit: 100}))
	if w.Code != http.StatusInsufficientStorage {
		t.Fatalf("PUT = %d %q, want 507", w.Code, w.Body.String())
	}
	d.host.Spooler = nil
	if code, _ := d.davGet(sp + "/full.txt"); code != http.StatusNotFound {
		t.Errorf("full.txt = %d after the refusal, want 404", code)
	}
}
