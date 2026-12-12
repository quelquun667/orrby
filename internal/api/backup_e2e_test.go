package api

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/preview"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// The server backup end to end, with the real archive (internal/serverbackup):
// a backup by the administration's routes, then the restore at setup on a new
// server, then that server opened.

const e2ePass = "a long enough passphrase"

// e2eServer is server A: two accounts, files, an old version kept by the
// history, a thumbnail, and the SHA-256 of every object it stores.
type e2eServer struct {
	*testEnv
	admin  *http.Cookie
	dir    string
	sums   map[string]string // object key -> SHA-256
	thumb  []byte
	nodeID string
}

func newE2EServer(t *testing.T) *e2eServer {
	t.Helper()
	keyPath := filepath.Join(t.TempDir(), "secret.key")
	dir := filepath.Join(t.TempDir(), "server-backups")
	e := newEnv(t, func(o *Options) {
		v, err := secrets.Open(t.Context(), o.DB, slog.New(slog.DiscardHandler), keyPath)
		if err != nil {
			t.Fatal(err)
		}
		o.Secrets, o.SecretKeyPath, o.BackupDir = v, keyPath, dir
	})
	a := &e2eServer{testEnv: e, admin: e.setupAdmin(), dir: dir, sums: map[string]string{}}
	e.createUser(a.admin, "alex", false)
	var space int64
	if err := e.db.QueryRowContext(t.Context(), `SELECT id FROM spaces ORDER BY id LIMIT 1`).Scan(&space); err != nil {
		t.Fatal(err)
	}
	// The history records this space: a replaced version is kept.
	e.exec(`INSERT OR REPLACE INTO history_spaces (space_id, recording, floor_at) VALUES (?, 1, 0)`, space)
	put := func(key string, content []byte) {
		if _, err := e.srv.storage.Put(t.Context(), key, bytes.NewReader(content)); err != nil {
			t.Fatal(err)
		}
		s := sha256.Sum256(content)
		a.sums[key] = hex.EncodeToString(s[:])
	}
	for i, size := range []int{300 << 10, 1 << 20} {
		content := e2eBytes(t, size)
		id := e.putFile(space, "file-"+strconv.Itoa(i)+".bin", content)
		put(keyOf("file-"+strconv.Itoa(i)+".bin"), content)
		a.nodeID = id
	}
	// A second version: the first one stays for the history.
	second := e2eBytes(t, 200<<10)
	secondKey := uuid.NewString()
	put(secondKey, second)
	e.exec(`UPDATE nodes SET object_key = ?, size = ? WHERE id = ?`, secondKey, len(second), a.nodeID)
	if n := e.count(`SELECT count(*) FROM history_blobs`); n != 1 {
		t.Fatalf("history blobs = %d", n)
	}
	// A thumbnail of that file.
	a.thumb = e2eBytes(t, 4<<10)
	thumbKey := storage.ThumbPrefix + uuid.NewString()
	put(thumbKey, a.thumb)
	e.exec(`INSERT INTO thumbnails (node_id, size, object_key) VALUES (?, 256, ?)`, a.nodeID, thumbKey)
	e.exec(`UPDATE nodes SET thumb_state = ? WHERE id = ?`, preview.StateReady, a.nodeID)
	return a
}

func e2eBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

// download makes a backup by POST /admin/backup, as the browser's form does.
func (a *e2eServer) download() []byte {
	a.t.Helper()
	rec := a.do(http.MethodPost, "/api/v1/admin/backup", url.Values{"passphrase": {e2ePass}}.Encode(),
		withCookie(a.admin), withHeader("Content-Type", "application/x-www-form-urlencoded"))
	wantStatus(a.t, rec, http.StatusOK)
	return rec.Body.Bytes()
}

func TestServerBackupEndToEndAdministration(t *testing.T) {
	a := newE2EServer(t)
	archive := a.download()
	m, end, err := serverbackup.Check(t.Context(), bytes.NewReader(archive), e2ePass, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.Accounts != 2 || m.Objects != int64(len(a.sums)) || end.Objects != int64(len(a.sums)) || end.MissingCount != 0 {
		t.Errorf("manifest %+v, end %+v, want %d objects", m, end, len(a.sums))
	}

	// keep = 2, three backups in the folder: two stay, the new one among them.
	wantStatus(t, a.do(http.MethodPut, "/api/v1/admin/backup/schedule",
		map[string]any{"enabled": true, "frequency": "daily", "weekday": 0, "time": "03:00", "keep": 2, "passphrase": e2ePass},
		withCookie(a.admin)), http.StatusOK)
	for range 3 {
		a.clock = a.clock.Add(time.Hour)
		a.exec(`UPDATE sessions SET confirmed_at = ?`, a.clock.Unix())
		wantStatus(t, a.do(http.MethodPost, "/api/v1/admin/backup/run", nil, withCookie(a.admin)), http.StatusAccepted)
		settle(a.srv)
	}
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		t.Fatal(err)
	}
	newest := serverbackup.FileName(a.clock)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 2 || !slicesContains(names, newest) {
		t.Fatalf("folder = %v, want 2 with %s", names, newest)
	}
	f, err := os.Open(filepath.Join(a.dir, newest)) //nolint:gosec // G304: the test's folder
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, end, err := serverbackup.Check(t.Context(), f, e2ePass, nil); err != nil || end.Objects != int64(len(a.sums)) {
		t.Errorf("the folder's backup: %+v, %v", end, err)
	}
}

func slicesContains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// newServerB is a new installation with a data folder: no account, setup
// not done. Each restart a restore asks for is counted in restarts and sent
// on restarted (Done runs in the restore's goroutine, after it left the
// server's wait group: settle does not wait for it).
func newServerB(t *testing.T, dataDir string, restarts *atomic.Int32, restarted chan<- struct{}, extra ...func(*Options)) *testEnv {
	t.Helper()
	return newEnv(t, append([]func(*Options){func(o *Options) {
		o.DataDir = dataDir
		o.UploadDir = filepath.Join(dataDir, "uploads")
		o.BackupDir = filepath.Join(dataDir, "server-backups")
		o.Restore = RestoreOptions{BackupDir: o.BackupDir, Done: func() {
			restarts.Add(1)
			select {
			case restarted <- struct{}{}:
			default:
			}
		}}
	}}, extra...)...)
}

// sendByTus sends archive to B by tus, in two pieces, and returns the
// upload's id: the last segment of the Location the server gave, as the
// screens take it.
func sendByTus(t *testing.T, b *testEnv, archive []byte) string {
	t.Helper()
	tusH := withHeader("Tus-Resumable", "1.0.0")
	rec := b.do(http.MethodPost, restoreUploadBase, nil, tusH, withHeader("Upload-Length", strconv.Itoa(len(archive))))
	wantStatus(t, rec, http.StatusCreated)
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || loc.Path == "" {
		t.Fatalf("Location = %q", rec.Header().Get("Location"))
	}
	half := len(archive) / 2
	for _, part := range []struct{ from, to int }{{0, half}, {half, len(archive)}} {
		rec := b.do(http.MethodPatch, loc.Path, string(archive[part.from:part.to]), tusH,
			withHeader("Upload-Offset", strconv.Itoa(part.from)), withHeader("Content-Type", "application/offset+octet-stream"))
		wantStatus(t, rec, http.StatusNoContent)
	}
	return path.Base(loc.Path)
}

func TestServerBackupEndToEndRestore(t *testing.T) {
	a := newE2EServer(t)
	archive := a.download()
	for _, source := range []string{"upload", "folder"} {
		t.Run(source, func(t *testing.T) {
			dataDir := t.TempDir()
			var restarts atomic.Int32
			restarted := make(chan struct{}, 1)
			b := newServerB(t, dataDir, &restarts, restarted)
			var src map[string]any
			if source == "upload" {
				src = map[string]any{"upload": sendByTus(t, b, archive)}
			} else {
				name := serverbackup.FileName(time.Now())
				if err := os.MkdirAll(filepath.Join(dataDir, "server-backups"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dataDir, "server-backups", name), archive, 0o600); err != nil {
					t.Fatal(err)
				}
				src = map[string]any{"folder": name}
			}
			body := map[string]any{"source": src, "passphrase": e2ePass}
			rec := b.do(http.MethodPost, "/api/v1/setup/restore/manifest", body)
			wantStatus(t, rec, http.StatusOK)
			if got := decodeJSONBody[struct {
				Manifest serverbackup.Manifest `json:"manifest"`
			}](t, rec); got.Manifest.Accounts != 2 {
				t.Errorf("manifest = %+v", got.Manifest)
			}
			wantStatus(t, b.do(http.MethodPost, "/api/v1/setup/restore", body), http.StatusAccepted)
			select {
			case <-restarted:
			case <-time.After(30 * time.Second):
				t.Fatal("the restore did not ask for a restart")
			}
			settle(b.srv)
			st := decodeJSONBody[struct {
				Job *restoreJobView `json:"job"`
			}](t, b.do(http.MethodGet, "/api/v1/setup/restore", nil))
			if st.Job == nil || st.Job.State != restoreDone || restarts.Load() != 1 {
				t.Fatalf("job = %+v, restarts = %d", st.Job, restarts.Load())
			}

			// The restart: the restore put in place, then the database opened.
			b.srv.Close()
			restored, err := serverbackup.Recover(dataDir, slog.New(slog.DiscardHandler))
			if err != nil || !restored {
				t.Fatalf("Recover = %v, %v", restored, err)
			}
			conn, err := db.Open(filepath.Join(dataDir, "orrby.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			files, err := storage.NewLocal(filepath.Join(dataDir, "files"))
			if err != nil {
				t.Fatal(err)
			}
			c := newEnv(t, func(o *Options) {
				o.DB, o.Storage, o.DataDir = conn, files, dataDir
				o.SecretKeyPath = filepath.Join(dataDir, "secret.key")
			})
			wantStatus(t, c.login("alex", userPassword, false), http.StatusOK)
			rec = c.login("admin", adminPassword, false)
			wantStatus(t, rec, http.StatusOK)
			admin := sessionCookieOf(t, rec)
			for key, want := range a.sums {
				obj, err := files.Open(t.Context(), key)
				if err != nil {
					t.Fatalf("%s: %v", key, err)
				}
				data, err := io.ReadAll(obj)
				_ = obj.Close()
				s := sha256.Sum256(data)
				if err != nil || hex.EncodeToString(s[:]) != want {
					t.Errorf("%s: another content (%v)", key, err)
				}
			}
			rec = c.do(http.MethodGet, "/api/v1/nodes/"+a.nodeID+"/thumbnail", nil, withCookie(admin))
			wantStatus(t, rec, http.StatusOK)
			if !bytes.Equal(rec.Body.Bytes(), a.thumb) {
				t.Error("the thumbnail is not the one of server A")
			}
		})
	}
}
