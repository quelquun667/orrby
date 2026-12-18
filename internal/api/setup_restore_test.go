package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	tusd "github.com/tus/tusd/v2/pkg/handler"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

const restorePass = "a right passphrase"

var fakeBackupName = regexp.MustCompile(`^orrby-backup-(\d{8}T\d{6}Z)\.orrby$`)

// fakeParseName stands for serverbackup.ParseName while the core is a
// skeleton: the same names.
func fakeParseName(name string) (time.Time, bool) {
	m := fakeBackupName.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}, false
	}
	t, err := time.Parse("20060102T150405Z", m[1])
	return t, err == nil
}

// fakeManifest reads a fake archive: its content says what it is.
//
//	good  a backup of schema KnownSchema
//	old   a backup of an older schema
//	new   a backup of a newer schema
//	other anything else: not a backup
func fakeManifest(known int64) func(ctx context.Context, r io.Reader, passphrase string) (serverbackup.Manifest, error) {
	return func(_ context.Context, r io.Reader, passphrase string) (serverbackup.Manifest, error) {
		b, err := io.ReadAll(r)
		if err != nil {
			return serverbackup.Manifest{}, err
		}
		m := serverbackup.Manifest{Format: 1, Schema: known, DatabaseBytes: 1000, ObjectBytes: 5000,
			Storage: serverbackup.StorageInfo{Kind: storage.KindLocal}}
		switch string(b) {
		case "good":
		case "old":
			m.Schema = known - 1
		case "new":
			m.Schema = known + 1
		default:
			return serverbackup.Manifest{}, serverbackup.ErrNotBackup
		}
		if passphrase != restorePass {
			return serverbackup.Manifest{}, serverbackup.ErrPassphrase
		}
		return m, nil
	}
}

// restoreEnv is a new installation with a data folder, a backup folder and
// a fake core.
type restoreEnv struct {
	*testEnv
	data, backups string
	free          atomic.Uint64
	dones         atomic.Int32
	// restore runs as the core's Restore.
	restore func(ctx context.Context, r io.Reader, passphrase string, t serverbackup.Target, progress func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error)
}

func newRestoreEnv(t *testing.T) *restoreEnv {
	t.Helper()
	re := &restoreEnv{data: t.TempDir(), backups: t.TempDir()}
	re.free.Store(1 << 40)
	re.testEnv = newEnv(t, func(o *Options) {
		o.DataDir = re.data
		o.Restore = RestoreOptions{BackupDir: re.backups, Done: func() { re.dones.Add(1) }}
	})
	rs := &re.srv.restore
	rs.parseName = fakeParseName
	rs.readManifest = fakeManifest(rs.known)
	rs.freeSpace = func(string) (uint64, error) { return re.free.Load(), nil }
	re.restore = func(context.Context, io.Reader, string, serverbackup.Target, func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
		return serverbackup.Manifest{}, serverbackup.End{}, nil
	}
	rs.restore = func(ctx context.Context, r io.Reader, p string, tg serverbackup.Target, pr func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
		return re.restore(ctx, r, p, tg, pr)
	}
	return re
}

const goodBackup = "orrby-backup-20261205T030000Z.orrby"

func (re *restoreEnv) archive(name, content string) {
	re.t.Helper()
	if err := os.WriteFile(filepath.Join(re.backups, name), []byte(content), 0o600); err != nil {
		re.t.Fatal(err)
	}
}

func folderSource(name string) map[string]any {
	return map[string]any{"source": map[string]any{"folder": name}, "passphrase": restorePass}
}

func uploadSource(id string) map[string]any {
	return map[string]any{"source": map[string]any{"upload": id}, "passphrase": restorePass}
}

type restoreStatusJSON struct {
	Folder struct {
		Path     string           `json:"path"`
		Archives []restoreArchive `json:"archives"`
	} `json:"folder"`
	Upload *restoreUpload  `json:"upload"`
	Job    *restoreJobView `json:"job"`
}

func (re *restoreEnv) status() restoreStatusJSON {
	re.t.Helper()
	rec := re.do(http.MethodGet, "/api/v1/setup/restore", nil)
	wantStatus(re.t, rec, http.StatusOK)
	return decodeInto[restoreStatusJSON](re.t, rec)
}

// waitJob waits for the job to leave "running". Under -race on a loaded
// machine a whole restore took more than 10 s; 60 s still ends the test on
// a restore that never ends.
func (re *restoreEnv) waitJob() *restoreJobView {
	re.t.Helper()
	wait := 10 * time.Second
	if raceEnabled {
		wait = 60 * time.Second
	}
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if j := re.status().Job; j != nil && j.State != restoreRunning {
			return j
		}
		time.Sleep(5 * time.Millisecond)
	}
	re.t.Fatal("the restore did not end")
	return nil
}

// ---- Pure decisions ----

func TestRestoreAllowedOnlyOnANewInstallation(t *testing.T) {
	for _, c := range []struct{ done, accounts, want bool }{
		{false, false, true}, {true, false, false}, {false, true, false}, {true, true, false},
	} {
		if got := restoreAllowed(c.done, c.accounts); got != c.want {
			t.Errorf("restoreAllowed(%v, %v) = %v", c.done, c.accounts, got)
		}
	}
}

func TestRestoreRoomNeeded(t *testing.T) {
	local := serverbackup.Manifest{DatabaseBytes: 1 << 30, ObjectBytes: 10 << 30, Storage: serverbackup.StorageInfo{Kind: storage.KindLocal}}
	s3 := local
	s3.Storage.Kind = storage.KindS3
	needLocal, needS3 := restoreRoomNeeded(local), restoreRoomNeeded(s3)
	if want := uint64(11<<30+1<<10) * 105 / 100; needLocal < want+restoreRoomMargin-1 {
		t.Errorf("local: need %d, want at least %d", needLocal, want+restoreRoomMargin)
	}
	// The objects of a bucket stay in the bucket.
	if needS3 >= 2<<30 || needS3 < 1<<30+restoreRoomMargin {
		t.Errorf("s3: need %d", needS3)
	}
	if !restoreUploadFits(restoreRoomMargin+100, 100) || restoreUploadFits(restoreRoomMargin+99, 100) ||
		restoreUploadFits(restoreRoomMargin-1, 0) || restoreUploadFits(1<<40, -1) {
		t.Error("restoreUploadFits keeps the margin")
	}
}

func TestRestoreErrorOf(t *testing.T) {
	for err, code := range map[error]string{
		serverbackup.ErrPassphrase:                       "backup_passphrase_wrong",
		fmt.Errorf("x: %w", serverbackup.ErrNotBackup):   "backup_invalid",
		serverbackup.ErrIncomplete:                       "backup_invalid",
		serverbackup.ErrTooNew:                           "backup_too_new",
		serverbackup.ErrNoSpace:                          "backup_no_space",
		&os.PathError{Op: "write", Err: syscall.ENOSPC}:  "backup_no_space",
		fmt.Errorf("%w: s3 down", errStorageUnreachable): "restore_storage_unreachable",
		// What the core gives for a storage that refuses a write on the
		// way, and for a full local disk while objects are written.
		fmt.Errorf("%w: 503", serverbackup.ErrStorage):                                                 "restore_storage_unreachable",
		fmt.Errorf("%w: %w", serverbackup.ErrNoSpace, &os.PathError{Op: "write", Err: syscall.ENOSPC}): "backup_no_space",
		errors.New("something else"):                                                                   "",
	} {
		got := ""
		if ae := restoreErrorOf(err); ae != nil {
			got = ae.code
		}
		if got != code {
			t.Errorf("restoreErrorOf(%v) = %q, want %q", err, got, code)
		}
	}
}

// ---- The guard ----

func TestRestoreRoutesNeedTheSetupCode(t *testing.T) {
	re := newRestoreEnv(t)
	re.archive(goodBackup, "good")
	routes := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/setup/restore", nil},
		{http.MethodPost, "/api/v1/setup/restore/manifest", folderSource(goodBackup)},
		{http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)},
		{http.MethodPost, "/api/v1/setup/restore/upload/", ""},
		{http.MethodHead, "/api/v1/setup/restore/upload/" + strings.Repeat("a", 32), nil},
	}
	for i, rt := range routes {
		for j, code := range []string{"", "AAAA-BBBB-CCCC"} {
			rec := re.do(rt.method, rt.path, rt.body, withHeader(setupCodeHeader, code),
				withRemote(fmt.Sprintf("192.0.2.%d:4000", 10*i+j+1)),
				withHeader("Upload-Length", "4"), withHeader("Tus-Resumable", "1.0.0"))
			if rt.method == http.MethodHead {
				wantStatus(t, rec, http.StatusForbidden)
				continue
			}
			wantError(t, rec, http.StatusForbidden, "setup_code_invalid")
		}
	}
	if re.status().Job != nil || re.dones.Load() != 0 {
		t.Error("a refused request started a restore")
	}

	// An account without setup_done (a setup cut short) is not a new
	// installation either.
	re.exec(`INSERT INTO users (username, password_hash, is_admin, source) VALUES ('alex', 'x', 1, 'local')`)
	for _, rt := range routes[:4] {
		wantError(t, re.do(rt.method, rt.path, rt.body, withHeader("Upload-Length", "4"), withHeader("Tus-Resumable", "1.0.0")),
			http.StatusConflict, "setup_done")
	}
}

func TestRestoreRoutesRefusedOnceSetupIsDone(t *testing.T) {
	re := newRestoreEnv(t)
	re.archive(goodBackup, "good")
	code := re.srv.SetupCode()
	re.setupAdmin()
	for _, rt := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/setup/restore", nil},
		{http.MethodPost, "/api/v1/setup/restore/manifest", folderSource(goodBackup)},
		{http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)},
		{http.MethodPost, "/api/v1/setup/restore/upload/", ""},
	} {
		wantError(t, re.do(rt.method, rt.path, rt.body, withHeader(setupCodeHeader, code),
			withHeader("Upload-Length", "4"), withHeader("Tus-Resumable", "1.0.0")), http.StatusConflict, "setup_done")
	}
}

// ---- GET /setup/restore ----

// An archive named by hand (orrby backup --out /data/server-backups/
// manuelle.orrby) is offered, dated by its modification time, and can be
// read; a link or a folder under such a name is not.
func TestRestoreStatusListsAnArchiveNamedByHand(t *testing.T) {
	re := newRestoreEnv(t)
	re.archive(goodBackup, "good")
	re.archive("manuelle.orrby", "good")
	mod := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(re.backups, "manuelle.orrby"), mod, mod); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(re.backups, goodBackup), filepath.Join(re.backups, "lien.orrby")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(re.backups, "dossier.orrby"), 0o700); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range re.status().Folder.Archives {
		names = append(names, a.Name+"@"+a.CreatedAt.Format(time.RFC3339))
	}
	if want := []string{"manuelle.orrby@2026-12-06T10:00:00Z", goodBackup + "@2026-12-05T03:00:00Z"}; strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("archives = %v, want %v", names, want)
	}
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore/manifest", folderSource("manuelle.orrby")), http.StatusOK)
	for _, bad := range []string{"lien.orrby", "dossier.orrby", "absente.orrby", ".orrby", "../manuelle.orrby"} {
		wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore/manifest", folderSource(bad)),
			http.StatusNotFound, "backup_not_found")
	}
}

func TestRestoreStatusListsTheBackupsOfTheFolder(t *testing.T) {
	re := newRestoreEnv(t)
	re.archive("orrby-backup-20261201T030000Z.orrby", "good")
	re.archive(goodBackup, "good")
	re.archive("notes.txt", "x")
	re.archive("orrby-backup-20261205T030000Z.orrby.tmp", "x")
	// A link and a folder under a backup's name are not listed.
	if err := os.Symlink(filepath.Join(re.backups, goodBackup), filepath.Join(re.backups, "orrby-backup-20261206T030000Z.orrby")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(re.backups, "orrby-backup-20261207T030000Z.orrby"), 0o700); err != nil {
		t.Fatal(err)
	}
	st := re.status()
	if st.Folder.Path != re.backups || st.Upload != nil || st.Job != nil {
		t.Errorf("status = %+v", st)
	}
	var names []string
	for _, a := range st.Folder.Archives {
		names = append(names, a.Name)
	}
	if want := []string{goodBackup, "orrby-backup-20261201T030000Z.orrby"}; strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("archives = %v, want %v", names, want)
	}
	if a := st.Folder.Archives[0]; a.Size != 4 || !a.CreatedAt.Equal(time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC)) {
		t.Errorf("archive = %+v", a)
	}

	// The default folder, and a folder that does not exist: none listed.
	if err := os.RemoveAll(re.backups); err != nil {
		t.Fatal(err)
	}
	if st := re.status(); len(st.Folder.Archives) != 0 || st.Folder.Archives == nil {
		t.Errorf("archives of a missing folder = %#v", st.Folder.Archives)
	}
	re.srv.restore.opts.BackupDir = ""
	if got := re.status().Folder.Path; got != filepath.Join(re.data, "server-backups") {
		t.Errorf("default folder = %q", got)
	}
	re.srv.restore.opts.BackupDir = "relative/dir"
	if got := re.status().Folder.Path; got != "" {
		t.Errorf("a relative folder is shown as %q", got)
	}
}

// ---- POST /setup/restore/manifest ----

func TestRestoreManifestAnswers(t *testing.T) {
	re := newRestoreEnv(t)
	re.archive(goodBackup, "good")
	re.archive("orrby-backup-20261101T030000Z.orrby", "old")
	re.archive("orrby-backup-20261102T030000Z.orrby", "new")
	re.archive("orrby-backup-20261103T030000Z.orrby", "not an archive")
	present := filepath.Join(re.mounts, "music")
	missing := filepath.Join(re.mounts, "gone")
	re.srv.restore.readManifest = func(ctx context.Context, r io.Reader, p string) (serverbackup.Manifest, error) {
		m, err := fakeManifest(re.srv.restore.known)(ctx, r, p)
		m.Mounts = []serverbackup.Mount{{Name: "music", Path: present}, {Name: "gone", Path: missing}}
		return m, err
	}

	type manifestJSON struct {
		Manifest    serverbackup.Manifest `json:"manifest"`
		Mounts      []restoreMount        `json:"mounts"`
		WillMigrate bool                  `json:"will_migrate"`
	}
	rec := re.do(http.MethodPost, "/api/v1/setup/restore/manifest", folderSource(goodBackup))
	wantStatus(t, rec, http.StatusOK)
	got := decodeInto[manifestJSON](t, rec)
	if got.Manifest.Schema != re.srv.restore.known || got.WillMigrate ||
		len(got.Mounts) != 2 || !got.Mounts[0].Present || got.Mounts[1].Present || got.Mounts[1].Path != missing {
		t.Errorf("manifest = %+v", got)
	}
	rec = re.do(http.MethodPost, "/api/v1/setup/restore/manifest", folderSource("orrby-backup-20261101T030000Z.orrby"))
	wantStatus(t, rec, http.StatusOK)
	if !decodeInto[manifestJSON](t, rec).WillMigrate {
		t.Error("an older schema is not migrated")
	}

	wrong := folderSource(goodBackup)
	wrong["passphrase"] = "another passphrase"
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore/manifest", wrong), http.StatusBadRequest, "backup_passphrase_wrong")
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore/manifest", folderSource("orrby-backup-20261102T030000Z.orrby")),
		http.StatusConflict, "backup_too_new")
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore/manifest", folderSource("orrby-backup-20261103T030000Z.orrby")),
		http.StatusBadRequest, "backup_invalid")
	// Both sources, or none.
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore/manifest", map[string]any{
		"source": map[string]any{"folder": goodBackup, "upload": strings.Repeat("a", 32)}, "passphrase": restorePass}),
		http.StatusBadRequest, "bad_request")
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore/manifest", map[string]any{"passphrase": restorePass}),
		http.StatusBadRequest, "bad_request")
}

// A name that is not a backup's, a path, a link or a folder: 404, and
// nothing is read.
func TestRestoreSourceTrapsAreNotFound(t *testing.T) {
	re := newRestoreEnv(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, goodBackup), []byte("good"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A link under a backup's name, to a good backup elsewhere.
	if err := os.Symlink(filepath.Join(outside, goodBackup), filepath.Join(re.backups, goodBackup)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(re.backups, "orrby-backup-20261207T030000Z.orrby"), 0o700); err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	re.srv.restore.readManifest = func(ctx context.Context, r io.Reader, p string) (serverbackup.Manifest, error) {
		reads.Add(1)
		return fakeManifest(re.srv.restore.known)(ctx, r, p)
	}
	// The real name rule would let these through if it took paths: the
	// handler also refuses any name that is not a base name.
	re.srv.restore.parseName = func(name string) (time.Time, bool) {
		return fakeParseName(filepath.Base(name))
	}
	rel, err := filepath.Rel(re.backups, filepath.Join(outside, goodBackup))
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range []map[string]any{
		folderSource(goodBackup),                            // the link
		folderSource("orrby-backup-20261207T030000Z.orrby"), // a folder
		folderSource("orrby-backup-20261208T030000Z.orrby"), // none
		folderSource(rel),                                   // ../…
		folderSource(filepath.Join(outside, goodBackup)),    // absolute
		folderSource("notes.txt"),
		folderSource(""),
		uploadSource("../" + strings.Repeat("a", 32)),
		uploadSource(strings.Repeat("a", 32)),
	} {
		for _, path := range []string{"/api/v1/setup/restore/manifest", "/api/v1/setup/restore"} {
			wantError(t, re.do(http.MethodPost, path, src), http.StatusNotFound, "backup_not_found")
		}
	}
	if reads.Load() != 0 || re.status().Job != nil {
		t.Errorf("%d archives read, job %v", reads.Load(), re.status().Job)
	}
}

// ---- The upload ----

func (re *restoreEnv) tus(method, target string, body string, headers ...string) *httptest.ResponseRecorder {
	re.t.Helper()
	opts := []reqOpt{withHeader("Tus-Resumable", "1.0.0")}
	for i := 0; i+1 < len(headers); i += 2 {
		opts = append(opts, withHeader(headers[i], headers[i+1]))
	}
	var b any
	if body != "" || method == http.MethodPost {
		b = body
	}
	return re.do(method, target, b, opts...)
}

// createUpload starts an upload of size bytes and returns its id.
func (re *restoreEnv) createUpload(size int) string {
	re.t.Helper()
	rec := re.tus(http.MethodPost, "/api/v1/setup/restore/upload/", "", "Upload-Length", strconv.Itoa(size))
	wantStatus(re.t, rec, http.StatusCreated)
	loc := rec.Header().Get("Location")
	id, ok := strings.CutPrefix(loc, restoreUploadBase)
	if !ok || !uploadIDPattern.MatchString(id) {
		re.t.Fatalf("Location = %q", loc)
	}
	return id
}

func (re *restoreEnv) patch(id string, offset int, data string) *httptest.ResponseRecorder {
	re.t.Helper()
	return re.tus(http.MethodPatch, restoreUploadBase+id, data,
		"Upload-Offset", strconv.Itoa(offset), "Content-Type", "application/offset+octet-stream")
}

func TestRestoreUploadCutThenResumed(t *testing.T) {
	re := newRestoreEnv(t)
	id := re.createUpload(4)
	if up := re.status().Upload; up == nil || up.ID != id || up.Size != 4 || up.Received != 0 {
		t.Fatalf("upload = %+v", up)
	}
	// The setup code goes with every request, PATCH and HEAD too.
	wantError(t, re.tus(http.MethodPatch, restoreUploadBase+id, "go", "Upload-Offset", "0",
		"Content-Type", "application/offset+octet-stream", setupCodeHeader, ""), http.StatusForbidden, "setup_code_invalid")
	wantStatus(t, re.patch(id, 0, "go"), http.StatusNoContent)
	// Cut: the client asks where it is, then sends the rest.
	rec := re.tus(http.MethodHead, restoreUploadBase+id, "")
	wantStatus(t, rec, http.StatusOK)
	if got := rec.Header().Get("Upload-Offset"); got != "2" {
		t.Fatalf("Upload-Offset = %q", got)
	}
	if up := re.status().Upload; up == nil || up.Received != 2 {
		t.Fatalf("upload = %+v", up)
	}
	// Not finished: not a backup yet.
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore/manifest", uploadSource(id)), http.StatusNotFound, "backup_not_found")
	wantStatus(t, re.patch(id, 2, "od"), http.StatusNoContent)
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore/manifest", uploadSource(id)), http.StatusOK)
	// The bytes are on the disk, under the upload folder.
	if b, err := os.ReadFile(filepath.Join(re.srv.uploadDir, "restore", id)); /* #nosec G304 -- the test's folder */ err != nil || string(b) != "good" {
		t.Errorf("upload file = %q, %v", b, err)
	}

	// One upload at a time: a new one replaces it.
	other := re.createUpload(4)
	wantStatus(t, re.tus(http.MethodHead, restoreUploadBase+id, ""), http.StatusNotFound)
	if up := re.status().Upload; up == nil || up.ID != other {
		t.Errorf("upload = %+v", up)
	}
	if ids := re.srv.restoreUploadIDs(); len(ids) != 1 {
		t.Errorf("uploads = %v", ids)
	}
	// No download nor PUT (DELETE: TestRestoreUploadDeleted); no bytes with
	// the creation.
	wantError(t, re.tus(http.MethodPut, restoreUploadBase+other, ""), http.StatusMethodNotAllowed, "method_not_allowed")
	wantError(t, re.tus(http.MethodGet, restoreUploadBase+other, ""), http.StatusMethodNotAllowed, "method_not_allowed")
	wantError(t, re.tus(http.MethodPost, "/api/v1/setup/restore/upload/", "good", "Upload-Length", "4",
		"Content-Type", "application/offset+octet-stream"), http.StatusBadRequest, "bad_request")
	wantError(t, re.tus(http.MethodPost, "/api/v1/setup/restore/upload/", ""), http.StatusBadRequest, "bad_request")
}

func TestRestoreUploadRoomAndAge(t *testing.T) {
	re := newRestoreEnv(t)
	re.free.Store(restoreRoomMargin + 10)
	wantError(t, re.tus(http.MethodPost, "/api/v1/setup/restore/upload/", "", "Upload-Length", "11"),
		http.StatusInsufficientStorage, "backup_no_space")
	if ids := re.srv.restoreUploadIDs(); len(ids) != 0 {
		t.Errorf("a refused upload left %v", ids)
	}
	id := re.createUpload(10)
	wantStatus(t, re.patch(id, 0, "0123"), http.StatusNoContent)
	// After 24 h without a byte, it is removed.
	old := time.Now().Add(-restoreUploadTTL - time.Minute)
	for _, name := range []string{id, id + ".info"} {
		if err := os.Chtimes(filepath.Join(re.srv.uploadDir, "restore", name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	re.clock = time.Now()
	if up := re.status().Upload; up != nil {
		t.Errorf("an upload 24 h old is kept: %+v", up)
	}
	if ids := re.srv.restoreUploadIDs(); len(ids) != 0 {
		t.Errorf("uploads = %v", ids)
	}
}

// A full disk while bytes arrive: 507, and the bytes written stay.
func TestRestoreUploadDiskFull(t *testing.T) {
	var te tusd.Error
	if err := restoreDiskError(&os.PathError{Op: "write", Err: syscall.ENOSPC}); !errors.As(err, &te) ||
		te.HTTPResponse.StatusCode != http.StatusInsufficientStorage || !strings.Contains(te.HTTPResponse.Body, "backup_no_space") {
		t.Errorf("restoreDiskError(ENOSPC) = %#v", err)
	}
	if err := restoreDiskError(io.ErrUnexpectedEOF); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("restoreDiskError(other) = %v", err)
	}
}

// ---- POST /setup/restore ----

func TestRestoreRunsOnceAndHoldsSetup(t *testing.T) {
	re := newRestoreEnv(t)
	id := re.createUpload(4)
	wantStatus(t, re.patch(id, 0, "good"), http.StatusNoContent)
	release := make(chan struct{})
	// Whatever way the test ends, the fake restore returns (the server's
	// Close waits for it).
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	entered := make(chan serverbackup.Target, 1)
	re.restore = func(ctx context.Context, r io.Reader, p string, tg serverbackup.Target, progress func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
		b, err := io.ReadAll(r)
		if err != nil || string(b) != "good" || p != restorePass {
			return serverbackup.Manifest{}, serverbackup.End{}, fmt.Errorf("read %q: %w", b, err)
		}
		progress(serverbackup.Progress{Step: serverbackup.StepObjects, ObjectsDone: 3, ObjectsTotal: 7, BytesDone: 30, BytesTotal: 70})
		entered <- tg
		<-release
		return serverbackup.Manifest{}, serverbackup.End{}, nil
	}
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore", uploadSource(id)), http.StatusAccepted)
	tg := <-entered
	if tg.DataDir != re.data || tg.KnownSchema != re.srv.restore.known || tg.Storage == nil {
		t.Errorf("target = %+v", tg)
	}
	if j := re.status().Job; j == nil || j.State != restoreRunning || j.Step != serverbackup.StepObjects ||
		j.ObjectsDone != 3 || j.ObjectsTotal != 7 || j.BytesDone != 30 || j.BytesTotal != 70 || j.Error != nil {
		t.Errorf("job = %+v", j)
	}
	// Nothing else starts meanwhile.
	re.archive(goodBackup, "good")
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)), http.StatusConflict, "restore_running")
	wantError(t, re.do(http.MethodPost, "/api/v1/setup", setupBody("admin")), http.StatusConflict, "restore_running")
	wantError(t, re.tus(http.MethodPost, "/api/v1/setup/restore/upload/", "", "Upload-Length", "4"), http.StatusConflict, "restore_running")
	wantError(t, re.patch(id, 4, "more"), http.StatusConflict, "restore_running")
	if re.dones.Load() != 0 {
		t.Fatal("restarted before the end")
	}
	free()
	if j := re.waitJob(); j.State != restoreDone || j.Error != nil {
		t.Errorf("job = %+v", j)
	}
	for range 100 {
		if re.dones.Load() > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if n := re.dones.Load(); n != 1 {
		t.Errorf("Done called %d times", n)
	}
	// The upload is removed; the setup stays closed until the restart.
	if ids := re.srv.restoreUploadIDs(); len(ids) != 0 {
		t.Errorf("uploads after the restore = %v", ids)
	}
	wantError(t, re.do(http.MethodPost, "/api/v1/setup", setupBody("admin")), http.StatusConflict, "restore_running")
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)), http.StatusConflict, "restore_running")
	if n := re.count(`SELECT count(*) FROM users`); n != 0 {
		t.Errorf("%d accounts", n)
	}
}

// A restore cannot start while a setup is under way.
func TestRestoreWaitsForARunningSetup(t *testing.T) {
	re := newRestoreEnv(t)
	re.archive(goodBackup, "good")
	release, ok := re.srv.beginSetup(httptest.NewRecorder())
	if !ok {
		t.Fatal("beginSetup refused")
	}
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)), http.StatusConflict, "setup_done")
	release()
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)), http.StatusAccepted)
	re.waitJob()
}

func TestRestoreStartErrors(t *testing.T) {
	re := newRestoreEnv(t)
	re.archive(goodBackup, "good")
	re.archive("orrby-backup-20261102T030000Z.orrby", "new")
	re.archive("orrby-backup-20261103T030000Z.orrby", "junk")
	wrong := folderSource(goodBackup)
	wrong["passphrase"] = "another passphrase"
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore", wrong), http.StatusBadRequest, "backup_passphrase_wrong")
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource("orrby-backup-20261102T030000Z.orrby")),
		http.StatusConflict, "backup_too_new")
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource("orrby-backup-20261103T030000Z.orrby")),
		http.StatusBadRequest, "backup_invalid")
	// The room before it starts: the database, and the objects of a local
	// storage (1000 + 5000 bytes in the fake manifest).
	m := serverbackup.Manifest{DatabaseBytes: 1000, ObjectBytes: 5000, Storage: serverbackup.StorageInfo{Kind: storage.KindLocal}}
	re.free.Store(restoreRoomNeeded(m) - 1)
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)), http.StatusInsufficientStorage, "backup_no_space")
	if re.status().Job != nil {
		t.Error("a refused restore left a job")
	}
	re.free.Store(restoreRoomNeeded(m))
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)), http.StatusAccepted)
	re.waitJob()
}

// A restore that fails on the way: the error in the job, the new
// installation as it was, and setup works.
func TestRestoreFailureLeavesTheSetupUsable(t *testing.T) {
	for _, c := range []struct {
		err  error
		code string
	}{
		{&os.PathError{Op: "write", Err: syscall.ENOSPC}, "backup_no_space"},
		{fmt.Errorf("%w: the bucket", errStorageUnreachable), "restore_storage_unreachable"},
		{serverbackup.ErrIncomplete, "backup_invalid"},
		{errors.New("boom"), "internal"},
	} {
		t.Run(c.code, func(t *testing.T) {
			re := newRestoreEnv(t)
			re.archive(goodBackup, "good")
			re.restore = func(context.Context, io.Reader, string, serverbackup.Target, func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
				return serverbackup.Manifest{}, serverbackup.End{}, c.err
			}
			wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)), http.StatusAccepted)
			j := re.waitJob()
			if j.State != restoreFailed || j.Error == nil || j.Error.Code != c.code {
				t.Errorf("job = %+v", j)
			}
			if re.dones.Load() != 0 {
				t.Error("a failed restore restarts Orrby")
			}
			// The archive of the folder is kept, to try again.
			if _, err := os.Stat(filepath.Join(re.backups, goodBackup)); err != nil {
				t.Error(err)
			}
			wantStatus(t, re.do(http.MethodPost, "/api/v1/setup", setupBody("admin")), http.StatusCreated)
		})
	}
}

// A second restore after a failed one may start.
func TestRestoreAgainAfterAFailure(t *testing.T) {
	re := newRestoreEnv(t)
	re.archive(goodBackup, "good")
	fail := true
	re.restore = func(context.Context, io.Reader, string, serverbackup.Target, func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
		if fail {
			return serverbackup.Manifest{}, serverbackup.End{}, serverbackup.ErrNoSpace
		}
		return serverbackup.Manifest{}, serverbackup.End{}, nil
	}
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)), http.StatusAccepted)
	re.waitJob()
	fail = false
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)), http.StatusAccepted)
	if j := re.waitJob(); j.State != restoreDone {
		t.Errorf("job = %+v", j)
	}
}

// ---- The storage the restored database names ----

// restoredDB writes a migrated database with these settings, as Restore
// leaves it in its staging folder.
func restoredDB(t *testing.T, settings map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrby.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := db.Migrate(context.Background(), conn, filepath.Join(t.TempDir(), "backups"), nil); err != nil {
		t.Fatal(err)
	}
	for k, v := range settings {
		if _, err := conn.ExecContext(context.Background(), `INSERT INTO settings (key, value) VALUES (?, ?)`, k, v); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestOpenRestoredStorage(t *testing.T) {
	re := newRestoreEnv(t)
	key := make([]byte, 32)
	st, err := re.srv.openRestoredStorage(t.Context(), restoredDB(t, map[string]string{storage.SettingKind: storage.KindLocal}), key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Put(t.Context(), "0b9e5a52-7c5e-4d5b-9f0e-3c1a2b3c4d5e", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(re.data, "files")); err != nil {
		t.Errorf("the local storage is not under files/: %v", err)
	}
	// S3 whose keys are not in the restored store: unreachable.
	_, err = re.srv.openRestoredStorage(t.Context(), restoredDB(t, map[string]string{
		storage.SettingKind: storage.KindS3, storage.SettingS3Endpoint: "http://127.0.0.1:1",
		storage.SettingS3Bucket: "b", storage.SettingS3Region: "us-east-1",
	}), key)
	if !errors.Is(err, errStorageUnreachable) {
		t.Errorf("S3 without keys: %v", err)
	}
	// No key file is left behind.
	entries, err := os.ReadDir(re.data)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "restore-key-") {
			t.Errorf("left %s", e.Name())
		}
	}
	// A bucket that does not answer.
	if err := markUnreachable(errors.New("dial tcp: refused")); !errors.Is(err, errStorageUnreachable) {
		t.Errorf("markUnreachable = %v", err)
	}
	if err := markUnreachable(storage.ErrNotFound); errors.Is(err, errStorageUnreachable) {
		t.Error("not found is not unreachable")
	}
}
