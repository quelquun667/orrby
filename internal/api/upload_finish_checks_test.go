package api

// Security review #329: what an upload's finish checks again (the token's
// scope, the file type rules), and what a public zip already begun reads
// again at each entry (the link, the hidden folders).

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// leftover leaves alex's upload of name complete but unfinished (the
// storage fails once at the finish) and returns its path.
func (u *uploadEnv) leftover(name string) string {
	u.t.Helper()
	u.srv.storage = &flakyStorage{Storage: u.srv.storage, fails: 1}
	loc := u.mustCreate(u.alexC, 5, u.alexMeta(name))
	wantError(u.t, u.patch(u.alexC, loc, 0, "left!"), http.StatusInternalServerError, "internal")
	if len(filesIn(u.t, u.srv.uploadDir)) == 0 {
		u.t.Fatal("the failed finish did not keep the upload")
	}
	return loc
}

// #329: a HEAD made with a token that may only read answers where the
// upload is and never finishes it (the finish writes, and "Replace" trashes
// the old file); a token that may write, or the browser session, finishes it.
func TestUploadLeftoverNotFinishedByReadToken(t *testing.T) {
	u := newUploadEnv(t)
	loc := u.leftover("left.txt")
	read := u.newToken(u.alexC, tokenScopeRead)
	rec := u.do(http.MethodHead, loc, nil, tusOpts(nil, bearer(read.Secret))...)
	wantStatus(t, rec, http.StatusOK)
	if got := rec.Header().Get("Upload-Offset"); got != "5" {
		t.Errorf("Upload-Offset = %q, want 5", got)
	}
	if got := rec.Header().Get(headerNodeID); got != "" {
		t.Errorf("the read token's HEAD finished the upload: node %q", got)
	}
	if n := u.nodeCount(); n != 0 {
		t.Errorf("%d file nodes after the read token's HEAD, want 0", n)
	}
	if len(filesIn(t, u.srv.uploadDir)) == 0 {
		t.Error("the read token's HEAD dropped the upload")
	}
	// Its PATCH was refused already (the method, before tus).
	wantError(t, u.patch(nil, loc, 5, "", bearer(read.Secret)), http.StatusForbidden, "token_read_only")

	write := u.newToken(u.alexC, tokenScopeReadWrite)
	rec = u.do(http.MethodHead, loc, nil, tusOpts(nil, bearer(write.Secret))...)
	wantStatus(t, rec, http.StatusOK)
	if rec.Header().Get(headerNodeID) == "" {
		t.Error("the read_write token's HEAD did not finish the upload")
	}
	if n := u.nodeCount(); n != 1 {
		t.Errorf("%d file nodes after the finish, want 1", n)
	}
}

// #329: the session of a read token carries its scope; a read_write token
// and a browser session do not, and a drop link's visitor (no session) may
// finish. Pure.
func TestLeftoverFinishAllowed(t *testing.T) {
	for _, c := range []struct {
		name   string
		sess   *session
		method string
		want   bool
	}{
		{"read token HEAD", &session{apiToken: true, readOnly: true}, http.MethodHead, false},
		{"read token PATCH", &session{apiToken: true, readOnly: true}, http.MethodPatch, false},
		{"read_write token HEAD", &session{apiToken: true}, http.MethodHead, true},
		{"browser HEAD", &session{}, http.MethodHead, true},
		{"browser PATCH", &session{}, http.MethodPatch, true},
		{"drop visitor HEAD", nil, http.MethodHead, true},
		{"browser DELETE", &session{}, http.MethodDelete, false},
	} {
		if got := leftoverFinishAllowed(c.sess, c.method); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// denyExe refuses .exe files on the whole server.
func denyExe(exec func(string, ...any)) {
	exec(`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', 'exe', 'deny', 1)`)
}

// wantNothingLeft checks a refused finish left no node, no upload, no
// object and no reservation.
func (u *uploadEnv) wantNothingLeft() {
	u.t.Helper()
	if n := u.nodeCount(); n != 0 {
		u.t.Errorf("%d file nodes, want 0", n)
	}
	if left := filesIn(u.t, u.srv.uploadDir); len(left) != 0 {
		u.t.Errorf("upload kept: %v", left)
	}
	if left := filesIn(u.t, u.blobDir); len(left) != 0 {
		u.t.Errorf("storage holds %v", left)
	}
	if _, owned := u.indexSnapshot(); owned != 0 {
		u.t.Errorf("%d reservations of alex left", owned)
	}
}

// #329: a file type rule set while the bytes arrive refuses the file at the
// finish, as at the creation (415 file_type_blocked), and the refusal is
// logged as the others are.
func TestUploadFinishRefusesABlockedType(t *testing.T) {
	u := newUploadEnv(t)
	loc := u.mustCreate(u.alexC, 5, u.alexMeta("tool.exe"))
	denyExe(u.exec)
	wantError(t, u.patch(u.alexC, loc, 0, "tool!"), http.StatusUnsupportedMediaType, "file_type_blocked")
	u.wantNothingLeft()
	if _, n, err := u.srv.refusedUploads30d(t.Context()); err != nil || n != 1 {
		t.Errorf("%d refusals of a file type logged (%v), want 1", n, err)
	}
}

// ruleOnPut adds the refusal while the file moves to the storage: after the
// early checks, before the node's transaction.
type ruleOnPut struct {
	storage.Storage
	hook func()
}

func (r *ruleOnPut) Put(ctx context.Context, key string, rd io.Reader) (int64, error) {
	r.hook()
	return r.Storage.Put(ctx, key, rd)
}

// #329: the node's transaction checks the rules again: a rule set while
// the file moves to the storage still refuses it, and the object goes.
func TestUploadFinishRefusesATypeBlockedDuringTheTransfer(t *testing.T) {
	u := newUploadEnv(t)
	u.srv.storage = &ruleOnPut{Storage: u.srv.storage, hook: func() { denyExe(u.exec) }}
	loc := u.mustCreate(u.alexC, 5, u.alexMeta("tool.exe"))
	wantError(t, u.patch(u.alexC, loc, 0, "tool!"), http.StatusUnsupportedMediaType, "file_type_blocked")
	u.wantNothingLeft()
}

// #329: the same two checks in a mounted space: before the file reaches the
// disk, and where it is indexed (a rule set while it is written); the
// written file goes again.
func TestMountedUploadFinishRefusesABlockedType(t *testing.T) {
	for _, when := range []string{"before", "while written"} {
		t.Run(when, func(t *testing.T) {
			m := newMountEnv(t)
			id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
			rec := m.tusCreate(m.alexC, id, "", "tool.exe", 5)
			wantStatus(t, rec, http.StatusCreated)
			if when == "before" {
				denyExe(m.exec)
			} else {
				m.fm.spaces[id].onWrite = func() { denyExe(m.exec) }
			}
			rec = m.do(http.MethodPatch, rec.Header().Get("Location"), "tool!", tusOpts(m.alexC,
				withHeader("Content-Type", "application/offset+octet-stream"), withHeader("Upload-Offset", "0"))...)
			wantError(t, rec, http.StatusUnsupportedMediaType, "file_type_blocked")
			if entries, _ := os.ReadDir(filepath.Join(m.mounts, "music")); len(entries) != 0 {
				t.Errorf("files left on the disk: %v", entries)
			}
			if n := m.count(`SELECT count(*) FROM nodes WHERE space_id = ? AND NOT is_dir`, id); n != 0 {
				t.Errorf("%d file nodes, want 0", n)
			}
		})
	}
}

// writeHook runs hook at the first write of the response, once the zip
// has begun (the first entry's header and bytes past the 4 KiB buffer).
type writeHook struct {
	*httptest.ResponseRecorder
	hook  func()
	fired bool
}

func (h *writeHook) Write(b []byte) (int, error) {
	n, err := h.ResponseRecorder.Write(b)
	if !h.fired {
		h.fired = true
		h.hook()
	}
	return n, err
}

// #329: a public zip already begun reads the link again at each entry (a
// link disabled, expired, deleted, or whose folder went to the trash cuts
// it) and the hidden folders (one hidden since is left out, its name too).
// A creator who lost the right breaks the link, which cuts the zip too.
func TestPublicZipReadsTheLinkAndHiddenFoldersAtEachEntry(t *testing.T) {
	for _, c := range []struct {
		name, sql string
		cut       bool
	}{
		{"hidden", `UPDATE nodes SET hidden_without_access = 1 WHERE id = 'zsub'`, false},
		{"disabled", `UPDATE share_links SET disabled_at = 1`, true},
		{"expired", `UPDATE share_links SET expires_at = 1`, true},
		{"deleted", `DELETE FROM share_links`, true},
		{"trashed", `UPDATE nodes SET deleted_at = 1, trash_batch = 'b' WHERE id = 'docs'`, true},
		// The link no longer serves either (a new zip is 404): cut.
		{"creator loses the right", `DELETE FROM acl_entries WHERE space_id = 200`, true},
		{"nothing", `SELECT 1`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFilesTest(t, withVault(t))
			f.newTeamSpace()
			f.addNode("docs", 200, "", "Docs", true)
			big := make([]byte, 600<<10)
			_, _ = rand.Read(big)
			f.addFile("a", 200, "docs", "a.txt", string(big))
			f.addNode("zsub", 200, "docs", "zz", true)
			f.addFile("s", 200, "zsub", "secret.txt", "top secret")
			l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "docs"})
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/public/"+l.token+"/zip", nil)
			// What the zip read holds a second (#359): the change, then a
			// second later.
			later := zipClock(f.srv)
			w := &writeHook{ResponseRecorder: httptest.NewRecorder(), hook: func() { f.exec(c.sql); later(time.Second) }}
			cut := func() (cut bool) {
				defer func() {
					if p := recover(); p != nil {
						if err, ok := p.(error); !ok || !errors.Is(err, http.ErrAbortHandler) {
							panic(p)
						}
						cut = true
					}
				}()
				f.h.ServeHTTP(w, r)
				return false
			}()
			if cut != c.cut {
				t.Errorf("zip cut = %v, want %v", cut, c.cut)
			}
			body := w.Body.Bytes()
			if c.name != "nothing" && (bytes.Contains(body, []byte("secret.txt")) || bytes.Contains(body, []byte("top secret"))) {
				t.Errorf("secret.txt sent after the change")
			}
			if c.name == "hidden" && bytes.Contains(body, []byte("Docs/zz/")) {
				t.Errorf("the hidden folder's name sent after the change")
			}
			if c.cut {
				return
			}
			zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
			if err != nil {
				t.Fatalf("read the zip: %v", err)
			}
			var got []string
			for _, e := range zr.File {
				got = append(got, e.Name)
			}
			if !strings.Contains(strings.Join(got, ","), "Docs/a.txt") {
				t.Errorf("entries %v, want Docs/a.txt", got)
			}
			if c.name == "nothing" && len(got) != 4 {
				t.Errorf("entries %v, want the 4 of them without a change", got)
			}
		})
	}
}

// #329: the zip of a folder below the shared one judges the hidden folders
// from that folder down, as its plan did.
func TestPublicZipOfASubfolderReadsHiddenFoldersAgain(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.newTeamSpace()
	f.addNode("docs", 200, "", "Docs", true)
	f.addNode("sub", 200, "docs", "Sub", true)
	big := make([]byte, 600<<10)
	_, _ = rand.Read(big)
	f.addFile("a", 200, "sub", "a.txt", string(big))
	f.addNode("zsub", 200, "sub", "zz", true)
	f.addFile("s", 200, "zsub", "secret.txt", "top secret")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "docs"})
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/public/"+l.token+"/zip?folder=sub", nil)
	w := &writeHook{ResponseRecorder: httptest.NewRecorder(), hook: func() {
		f.exec(`UPDATE nodes SET hidden_without_access = 1 WHERE id = 'zsub'`)
	}}
	f.h.ServeHTTP(w, r)
	wantStatus(t, w.ResponseRecorder, http.StatusOK)
	if body := w.Body.String(); strings.Contains(body, "secret.txt") || !strings.Contains(body, "a.txt") {
		t.Errorf("zip of the subfolder: secret.txt %v, a.txt %v (want false, true)",
			strings.Contains(body, "secret.txt"), strings.Contains(body, "a.txt"))
	}
}

// zipClock fixes srv's clock and returns what moves it on: what a public
// zip read again holds linkZipFresh (#359).
func zipClock(srv *Server) func(time.Duration) {
	start := time.Now()
	var by atomic.Int64
	srv.now = func() time.Time { return start.Add(time.Duration(by.Load())) }
	return func(d time.Duration) { by.Add(int64(d)) }
}

// sendZip serves r into w and reports whether the zip was cut.
func sendZip(f *filesTest, w http.ResponseWriter, r *http.Request) (cut bool) {
	defer func() {
		if p := recover(); p != nil {
			if err, ok := p.(error); !ok || !errors.Is(err, http.ErrAbortHandler) {
				panic(p)
			}
			cut = true
		}
	}()
	f.h.ServeHTTP(w, r)
	return false
}

// #359: the zip of a folder below the shared one reads its way up again
// to the link's item, not only to the zipped folder: an entry goes only
// while a new zip of the same folder would still send it. The zipped
// folder hidden (right below the item, or deeper), a folder hidden between
// the item and it, or the zipped folder moved out of the item: what is
// left is left out, and a new zip is 404. A password set since the zip
// began cuts it.
func TestPublicZipOfASubfolderReadsItsWayUpToTheLink(t *testing.T) {
	for _, c := range []struct {
		name, parent, sql string
		cut               bool
	}{
		{"zipped folder hidden", "mid", `UPDATE nodes SET hidden_without_access = 1 WHERE id = 'sub'`, false},
		{"zipped folder hidden, right below the item", "docs", `UPDATE nodes SET hidden_without_access = 1 WHERE id = 'sub'`, false},
		{"folder between hidden", "mid", `UPDATE nodes SET hidden_without_access = 1 WHERE id = 'mid'`, false},
		{"zipped folder moved out of the link", "mid", `UPDATE nodes SET parent_id = NULL WHERE id = 'mid'`, false},
		{"password set", "mid", `UPDATE share_links SET password_hash = 'changed'`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFilesTest(t, withVault(t))
			f.newTeamSpace()
			f.addNode("docs", 200, "", "Docs", true)
			f.addNode("mid", 200, "docs", "Mid", true)
			f.addNode("sub", 200, c.parent, "Sub", true)
			big := make([]byte, 600<<10)
			_, _ = rand.Read(big)
			f.addFile("a", 200, "sub", "a.txt", string(big))
			f.addNode("zsub", 200, "sub", "zz", true)
			f.addFile("s", 200, "zsub", "secret.txt", "top secret")
			l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "docs"})
			later := zipClock(f.srv)
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/public/"+l.token+"/zip?folder=sub", nil)
			w := &writeHook{ResponseRecorder: httptest.NewRecorder(), hook: func() { f.exec(c.sql); later(time.Second) }}
			if cut := sendZip(f, w, r); cut != c.cut {
				t.Errorf("zip cut = %v, want %v", cut, c.cut)
			}
			if body := w.Body.String(); strings.Contains(body, "secret.txt") || strings.Contains(body, "top secret") {
				t.Errorf("secret.txt sent after the change")
			}
			if c.cut {
				return
			}
			// What a new zip of it answers: the zip under way followed it.
			rec := f.do(http.MethodGet, "/api/v1/public/"+l.token+"/zip?folder=sub", nil)
			wantStatus(t, rec, http.StatusNotFound)
		})
	}
}

// #359: a change counts at most linkZipFresh late, and an entry costs then
// a node read by its key. The link disabled while a.txt is sent: b.txt,
// within the second, still goes; c.txt, a second later, cuts the zip.
func TestPublicZipChangeCountsWithinASecond(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.newTeamSpace()
	f.addNode("docs", 200, "", "Docs", true)
	for _, name := range []string{"a", "b"} {
		big := make([]byte, 600<<10)
		_, _ = rand.Read(big)
		f.addFile(name, 200, "docs", name+".txt", string(big))
	}
	f.addFile("c", 200, "docs", "c.txt", "the last one")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "docs"})
	later := zipClock(f.srv)
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/public/"+l.token+"/zip", nil)
	rec := httptest.NewRecorder()
	w := &writeHook{ResponseRecorder: rec, hook: func() { f.exec(`UPDATE share_links SET disabled_at = 1`) }}
	// Once b.txt is under way (past a.txt's 600 KiB), the clock moves on.
	sent, moved := 0, false
	cw := &countingWriter{writeHook: w, each: func(n int) {
		if sent += n; sent > 700<<10 && !moved {
			moved = true
			later(time.Second)
		}
	}}
	if !sendZip(f, cw, r) {
		t.Error("zip not cut a second after the link was disabled")
	}
	body := rec.Body.String()
	if !strings.Contains(body, "b.txt") {
		t.Error("b.txt, within the second, not sent")
	}
	if strings.Contains(body, "c.txt") {
		t.Error("c.txt sent a second after the link was disabled")
	}
}

// countingWriter tells the size of each of its writes.
type countingWriter struct {
	*writeHook
	each func(int)
}

func (c *countingWriter) Write(b []byte) (int, error) {
	n, err := c.writeHook.Write(b)
	c.each(n)
	return n, err
}

// #359: a file refused into a mounted space leaves nothing: no file on the
// disk, no tus upload, no reservation (the integrity review's probe).
func TestMountedRefusalLeavesNoUpload(t *testing.T) {
	for _, when := range []string{"before", "while written"} {
		t.Run(when, func(t *testing.T) {
			m := newMountEnv(t)
			id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
			rec := m.tusCreate(m.alexC, id, "", "tool.exe", 5)
			wantStatus(t, rec, http.StatusCreated)
			if when == "before" {
				denyExe(m.exec)
			} else {
				m.fm.spaces[id].onWrite = func() { denyExe(m.exec) }
			}
			rec = m.do(http.MethodPatch, rec.Header().Get("Location"), "tool!", tusOpts(m.alexC,
				withHeader("Content-Type", "application/offset+octet-stream"), withHeader("Upload-Offset", "0"))...)
			wantError(t, rec, http.StatusUnsupportedMediaType, "file_type_blocked")
			if entries, _ := os.ReadDir(filepath.Join(m.mounts, "music")); len(entries) != 0 {
				t.Errorf("files left on the disk: %v", entries)
			}
			if left := filesIn(t, m.srv.uploadDir); len(left) != 0 {
				t.Errorf("tus upload kept: %v", left)
			}
			m.srv.uploads.mu.Lock()
			p, err := m.srv.pendingLocked()
			m.srv.uploads.mu.Unlock()
			if err != nil || len(p) != 0 {
				t.Errorf("%d reservations left (%v)", len(p), err)
			}
		})
	}
}
