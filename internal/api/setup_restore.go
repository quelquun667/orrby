package api

// The restore of a server backup from the setup wizard (issue #23): on a new
// installation (setup not done, no account), the wizard lists the backups of
// ORRBY_BACKUP_DIR or takes one sent by tus, shows what it holds, and
// restores it in the background (serverbackup.Restore). Once it is done,
// RestoreOptions.Done restarts Orrby in the same process, and
// serverbackup.Recover puts the restored database and key in place before
// the database is opened again.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/tus/tusd/v2/pkg/filestore"
	tusd "github.com/tus/tusd/v2/pkg/handler"
	"github.com/tus/tusd/v2/pkg/memorylocker"

	expslog "golang.org/x/exp/slog"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

const (
	// restoreUploadBase is where the tus upload of an archive lives.
	restoreUploadBase = "/api/v1/setup/restore/upload/"
	// restoreUploadTTL is how long an upload that receives nothing is kept.
	restoreUploadTTL = 24 * time.Hour
	// restoreRoomMargin is kept free on the data disk, over what the
	// restore or the upload writes (as for a backup written to its folder).
	restoreRoomMargin = 64 << 20
	// maxRestoreArchives bounds the archives GET /setup/restore lists.
	maxRestoreArchives = 100
	// restoreProbeTimeout bounds the call that checks a bucket answers.
	restoreProbeTimeout = 30 * time.Second
	// restoreProbeKey is the key Stat asks for to check that a bucket
	// answers. It must be a key the storage accepts (storage.ValidKey: any
	// other is refused with ErrInvalidKey before the bucket is asked, and
	// every restore to a bucket failed) and never the key of a file. The
	// sweep marker's key is both: the nil UUID, which no random (version 4)
	// key of a file can be, and an object Orrby already reads in its bucket.
	// Stat only reads: "not found" (no marker yet) and an answer (the
	// marker of the backed up server) both mean the bucket answers.
	restoreProbeKey = sweepMarkerKey

	// The states of a restore job.
	restoreRunning = "running"
	restoreFailed  = "failed"
	restoreDone    = "done"
)

// RestoreOptions are what the restore at setup needs from internal/app.
type RestoreOptions struct {
	// BackupDir is ORRBY_BACKUP_DIR, an absolute path; "" is
	// <DataDir>/server-backups.
	BackupDir string
	// Done is called once a restore is done (state "done"): the caller
	// restarts Orrby in the same process, which puts the restore in place.
	// nil: nothing restarts (tests).
	Done func()
}

// errStorageUnreachable marks a storage the restored database names that
// does not answer (or cannot be built): restore_storage_unreachable.
var errStorageUnreachable = errors.New("restore: the storage of the backup does not answer")

// restoreJobView is the job of GET /setup/restore.
type restoreJobView struct {
	State        string       `json:"state"`
	Step         string       `json:"step"`
	ObjectsDone  int64        `json:"objects_done"`
	ObjectsTotal int64        `json:"objects_total"`
	BytesDone    int64        `json:"bytes_done"`
	BytesTotal   int64        `json:"bytes_total"`
	Error        *errorDetail `json:"error"`
}

// restoreState is what the restore routes share in one process.
type restoreState struct {
	opts  RestoreOptions
	known int64 // db.KnownSchema (0 if unknown: every backup is too new)

	// The calls to the core, replaced by the tests.
	readManifest func(ctx context.Context, r io.Reader, passphrase string) (serverbackup.Manifest, error)
	restore      func(ctx context.Context, r io.Reader, passphrase string, t serverbackup.Target, progress func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error)
	parseName    func(name string) (time.Time, bool)
	freeSpace    func(dir string) (uint64, error)
	// openStorage opens the storage the restored database names
	// (Server.openRestoredStorage).
	openStorage func(ctx context.Context, dbPath string, key []byte) (storage.Storage, error)

	// createMu makes one upload creation at a time.
	createMu sync.Mutex
	// patchMu is read-held by each PATCH of an upload for as long as tusd
	// writes its bytes, and held by a creation, which removes the uploads
	// before: a creation is refused while a PATCH runs (409 upload_busy),
	// so no upload it removes is still being written.
	patchMu sync.RWMutex

	mu sync.Mutex
	// job is the last restore of this process (nil: none).
	job *restoreJobView
	// starting is set while a POST /setup/restore checks its archive, so
	// that a second restore or a setup cannot start meanwhile.
	starting bool
	// setups counts the POST /setup under way.
	setups int
	// setupDone is set once a POST /setup committed (markSetupDone): a
	// download being set up then never starts.
	setupDone bool
	// using is the upload a restore reads (never swept).
	using string
	// toBucket is the identity of the bucket the running restore writes to
	// (nil: none, or the local storage); its S3 ledger goes once it succeeds.
	toBucket *storage.S3Identity
	// download is the download from a bucket of this process (nil: none);
	// setup_restore_s3.go.
	download *s3Download
	// openBucket opens the bucket of a restore from a bucket
	// (storage.NewS3Archives); tests replace it.
	openBucket func(cfg storage.S3Config) (restoreBucket, error)
	// downloadRetryWait is the pause before a new try of a download, and
	// downloadIdle how long it waits for a byte (tests shorten them).
	downloadRetryWait, downloadIdle time.Duration
}

// initRestore sets the restore's defaults and removes what an earlier run
// left: every upload once setup is done, the old ones otherwise.
func (s *Server) initRestore(o RestoreOptions, setupDone bool) {
	rs := &s.restore
	rs.opts = o
	known, err := db.KnownSchema()
	if err != nil {
		s.logger.Error("restore: read the newest schema known", "error", err.Error())
	}
	rs.known = known
	rs.readManifest = serverbackup.ReadManifest
	rs.restore = serverbackup.Restore
	rs.parseName = serverbackup.ParseName
	rs.freeSpace = diskFree
	rs.openStorage = s.openRestoredStorage
	rs.openBucket = openRestoreBucket
	rs.downloadRetryWait, rs.downloadIdle = s3DownloadRetryWait, s3DownloadIdle
	dir := s.restoreUploadDir()
	if dir == "" {
		return
	}
	if setupDone {
		if err := os.RemoveAll(dir); err != nil {
			s.logger.Warn("restore: remove the uploads left", "error", err.Error())
		}
		// A restore that succeeded, or a setup, then a crash before the
		// ledger went: the objects the database does not name go.
		s.settleRestoreLedger(context.Background(), namedBy(s.q))
		// The same for a restore to a bucket, when it is the bucket this
		// server runs on; any other bucket's ledger is left.
		cur, ok, err := s3IdentityOf(context.Background(), s.q)
		if err != nil {
			s.logger.Warn("restore: read the storage settings to settle the S3 ledger", "error", err.Error())
		} else {
			s.settleRestoreLedgerS3(context.Background(), s.currentStorage(), cur, ok, namedBy(s.q))
		}
		return
	}
	s.sweepRestoreUploads(time.Now())
}

// restoreUploadDir is the folder of the uploaded archives ("" without an
// upload folder).
func (s *Server) restoreUploadDir() string {
	if s.uploadDir == "" {
		return ""
	}
	return filepath.Join(s.uploadDir, "restore")
}

// restoreBackupDir is ORRBY_BACKUP_DIR ("" when it is not absolute, or
// without a data folder).
func (s *Server) restoreBackupDir() string {
	dir := s.restore.opts.BackupDir
	if dir == "" && s.dataDir != "" {
		dir = filepath.Join(s.dataDir, "server-backups")
	}
	if !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Clean(dir)
}

func (s *Server) setupRestoreRoutes(r chi.Router) {
	r.Get("/setup/restore", s.setupRestoreStatus)
	r.Post("/setup/restore/manifest", s.setupRestoreManifest)
	r.Post("/setup/restore", s.setupRestoreStart)
	r.Post("/setup/restore/s3/list", s.setupRestoreS3List)
	r.Post("/setup/restore/s3/download", s.setupRestoreS3Download)
	h, err := s.newRestoreTus()
	if err != nil {
		s.logger.Error("restore: uploads are unavailable", "error", err.Error())
		h = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusServiceUnavailable, "unavailable", "Uploads are unavailable on this server.")
		})
	} else {
		h = http.StripPrefix(strings.TrimSuffix(restoreUploadBase, "/"), s.serveRestoreUpload(h))
	}
	// Creation, HEAD and PATCH (tus core), DELETE (termination) and OPTIONS
	// (what the server offers): chi answers the others 405.
	for _, p := range []string{"/setup/restore/upload", "/setup/restore/upload/*"} {
		for _, m := range []string{http.MethodPost, http.MethodHead, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
			r.Method(m, p, h)
		}
	}
}

// ---- Guards ----

// hasAccounts reports whether any account exists.
func hasAccounts(ctx context.Context, conn *sql.DB) (bool, error) {
	var n int64
	err := conn.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT 1 FROM users LIMIT 1)`).Scan(&n)
	return n > 0, err
}

// restoreAllowed is the rule of the restore at setup: only on a new
// installation, setup not done and no account. Pure.
func restoreAllowed(setupDone, accounts bool) bool { return !setupDone && !accounts }

// refuseRestore answers and returns true when a restore route must not run:
// setup is done or an account exists (409 setup_done), or the setup code is
// missing or wrong (403, 429).
func (s *Server) refuseRestore(w http.ResponseWriter, r *http.Request) bool {
	done, err := isSetupDone(r.Context(), s.q)
	if err != nil {
		s.internalError(w, r, err)
		return true
	}
	accounts, err := hasAccounts(r.Context(), s.db)
	if err != nil {
		s.internalError(w, r, err)
		return true
	}
	if !restoreAllowed(done, accounts) {
		writeError(w, http.StatusConflict, "setup_done", "Setup has already been done.")
		return true
	}
	return !s.requireSetupCode(w, r)
}

// setupDoneSince answers 409 setup_done and returns true when setup was done,
// an account was made, or the setup code was cleared since refuseRestore
// ran. Without the code check: the request already proved it.
func (s *Server) setupDoneSince(w http.ResponseWriter, r *http.Request) bool {
	done, err := isSetupDone(r.Context(), s.q)
	if err != nil {
		s.internalError(w, r, err)
		return true
	}
	accounts, err := hasAccounts(r.Context(), s.db)
	if err != nil {
		s.internalError(w, r, err)
		return true
	}
	if !restoreAllowed(done, accounts) || s.SetupCode() == "" {
		writeError(w, http.StatusConflict, "setup_done", "Setup has already been done.")
		return true
	}
	return false
}

// busyLocked reports whether a restore runs, is starting, or is done (Orrby
// is about to restart): nothing else may start then. rs.mu is held.
func (rs *restoreState) busyLocked() bool {
	return rs.starting || (rs.job != nil && rs.job.State != restoreFailed)
}

func writeRestoreRunning(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "restore_running", "A backup is being restored.")
}

// beginSetup lets a POST /setup run unless a restore runs (409
// restore_running); release ends it.
func (s *Server) beginSetup(w http.ResponseWriter) (release func(), ok bool) {
	rs := &s.restore
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rs.busyLocked() {
		writeRestoreRunning(w)
		return nil, false
	}
	rs.setups++
	return func() {
		rs.mu.Lock()
		rs.setups--
		rs.mu.Unlock()
	}, true
}

// ---- GET /setup/restore ----

type restoreArchive struct {
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}

type restoreUpload struct {
	ID       string `json:"id"`
	Size     int64  `json:"size"`
	Received int64  `json:"received"`
	// Source is "file" (sent by tus) or "s3" (downloaded from a bucket);
	// S3 is the bucket it came from (no key), nil for a file.
	Source string           `json:"source"`
	S3     *restoreUploadS3 `json:"s3"`
	// Name is the tus metadata "filename" sent with the creation, cleaned
	// (restoreUploadName); "" without one. The wizard resumes an upload only
	// for a file of that name and size.
	Name string `json:"name"`
}

// maxRestoreUploadName bounds the name an upload keeps, in bytes.
const maxRestoreUploadName = 255

// restoreUploadName cleans the name a client gives an upload: valid UTF-8,
// no control character, maxRestoreUploadName bytes at most (cut between two
// characters). Pure.
func restoreUploadName(name string) string {
	name = strings.ToValidUTF8(name, "")
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	if len(name) > maxRestoreUploadName {
		cut := maxRestoreUploadName
		for cut > 0 && !utf8.RuneStart(name[cut]) {
			cut--
		}
		name = name[:cut]
	}
	return name
}

func (s *Server) setupRestoreStatus(w http.ResponseWriter, r *http.Request) {
	if s.refuseRestore(w, r) {
		return
	}
	s.sweepRestoreUploads(s.now())
	dir := s.restoreBackupDir()
	up, err := s.currentRestoreUpload(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.restore.mu.Lock()
	var job *restoreJobView
	if s.restore.job != nil {
		j := *s.restore.job
		job = &j
	}
	s.restore.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"folder":   map[string]any{"path": dir, "archives": listRestoreArchives(dir, s.restore.parseName)},
		"upload":   up,
		"download": s.downloadView(up),
		"job":      job,
		// ORRBY_BASE_URL set: it wins over the backup's address and the
		// page's, so the wizard asks nothing about the address (#95).
		"base_url_from_env": s.envBaseURL != "",
	})
}

// listRestoreArchives lists the archives of dir: regular files whose name
// folderArchiveTime takes (a backup parseName takes, or any other name in
// .orrby), newest first, maxRestoreArchives at most. A folder that cannot be
// read lists none.
func listRestoreArchives(dir string, parseName func(string) (time.Time, bool)) []restoreArchive {
	out := []restoreArchive{}
	if dir == "" {
		return out
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		at, ok := folderArchiveTime(e.Name(), info.ModTime(), parseName)
		if !ok {
			continue
		}
		out = append(out, restoreArchive{Name: e.Name(), Size: info.Size(), CreatedAt: at.UTC()})
	}
	slices.SortFunc(out, func(a, b restoreArchive) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(b.Name, a.Name)
	})
	if len(out) > maxRestoreArchives {
		out = out[:maxRestoreArchives]
	}
	return out
}

// ---- The source of a restore ----

type restoreRequest struct {
	Source struct {
		Folder *string `json:"folder"`
		Upload *string `json:"upload"`
	} `json:"source"`
	Passphrase string `json:"passphrase"`
	// BaseURL is the address the restored server keeps (owner's decision,
	// 2026-12-11): absent, the backup's own; set, this one, written in the
	// restored database before it is put in place. Ignored when
	// ORRBY_BASE_URL is set.
	BaseURL *string `json:"baseUrl"`
	// StorageFallback "local" restores the files of an S3 archive to the
	// local storage instead of its bucket (1.10.0: "Restore to the local
	// disk instead", when the bucket does not answer). Absent: the
	// archive's own storage.
	StorageFallback *string `json:"storageFallback"`
}

// The settings markRestoredDB writes in the restored database.
const (
	// restoreProtectionKey is the protection of the archive restored, for
	// the "restore done" audit line at the first start
	// (PauseOffsiteAfterRestore), which removes it.
	restoreProtectionKey = "backup.restored_protection"
)

// restorePrep is what the restore writes in the restored database, besides
// what the archive holds.
type restorePrep struct {
	protection string
	// baseURL replaces the backup's address; "" keeps it.
	baseURL string
	// localFallback puts the files on the local storage: the S3 settings
	// and keys of the restored database go.
	localFallback bool
}

// restoreForgetsMoves applies écart 10 to the restored database (any
// restore): every storage move goes, open or ended, with its keys and
// problems (only when it has the table: an archive of 1.4.0 to 1.9.0 has
// none, A2); its old storage and the target's and old storage's keys go.
// Without this, an archive moved from local to S3 and restored to the local
// disk would erase its own files with "Erase the old storage". The moves
// were the backed-up server's, on its storages and with its sweep tokens
// (renewed here, renewSweepTokens): an ended one kept would still show its
// source's address and bucket (C6 of the second real test, 2026-12-13).
// Without the rows, erasedOldOf finds no erased old storage of this
// database: a target that was one is judged as any other, and refused
// unless it is empty (the safe side: nothing there is taken for ours).
func restoreForgetsMoves(ctx context.Context, tx *sql.Tx, q *store.Queries) error {
	var n int
	if err := tx.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'storage_move'`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		if err := q.ClearStorageMoveKeys(ctx); err != nil {
			return err
		}
		if err := q.ClearStorageMoveProblems(ctx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM storage_move`); err != nil {
			return err
		}
	}
	for _, k := range []string{storage.SettingOldKind, storage.SettingOldS3Endpoint, storage.SettingOldS3Region,
		storage.SettingOldS3Bucket, storage.SettingOldS3Prefix, storage.SettingOldS3PathStyle} {
		if _, err := q.DeleteSetting(ctx, k); err != nil {
			return err
		}
	}
	for _, p := range []string{"s3.old.", "s3.target."} {
		if _, err := q.DeleteSecretsByPrefix(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// restoreToLocal makes the restored database use the local storage: the
// S3 settings and keys go (the fallback of an S3 archive whose bucket does
// not answer).
func restoreToLocal(ctx context.Context, q *store.Queries) error {
	if err := q.SetSetting(ctx, store.SetSettingParams{Key: storage.SettingKind, Value: storage.KindLocal}); err != nil {
		return err
	}
	for _, k := range []string{storage.SettingS3Endpoint, storage.SettingS3Region, storage.SettingS3Bucket,
		storage.SettingS3Prefix, storage.SettingS3PathStyle} {
		if _, err := q.DeleteSetting(ctx, k); err != nil {
			return err
		}
	}
	_, err := q.DeleteSecretsByPrefix(ctx, "s3.default.")
	return err
}

// restoreBaseURLOf is the address a restore request asks to keep: "" for
// the backup's own (absent, or ORRBY_BASE_URL set: env), else the
// normalized address; a refused one is a validation error. Pure.
func restoreBaseURLOf(req *string, env string) (string, *apiError) {
	if req == nil || env != "" {
		return "", nil
	}
	v, err := config.ParseBaseURL(*req)
	if err != nil {
		return "", &apiError{status: http.StatusBadRequest, code: "validation",
			message: "The address must look like https://files.example.com.",
			fields:  map[string]string{"baseUrl": auth.FieldInvalid}}
	}
	return v, nil
}

// markRestoredDB writes prep in the restored database at dbPath, in one
// transaction, before anything else is restored: the restore puts the
// database in place only once it is done, so the address chosen and the
// database go together.
func markRestoredDB(ctx context.Context, dbPath string, prep restorePrep) error {
	conn, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	conn.SetMaxOpenConns(1)
	defer func() { _ = conn.Close() }()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := store.New(tx)
	if prep.protection != "" {
		if err := q.SetSetting(ctx, store.SetSettingParams{Key: restoreProtectionKey, Value: prep.protection}); err != nil {
			return err
		}
	}
	if prep.baseURL != "" {
		if err := q.SetSetting(ctx, store.SetSettingParams{Key: baseURLSetting, Value: prep.baseURL}); err != nil {
			return err
		}
	}
	if prep.localFallback {
		if err := restoreToLocal(ctx, q); err != nil {
			return err
		}
	}
	if err := restoreForgetsMoves(ctx, tx, q); err != nil {
		return err
	}
	return tx.Commit()
}

var errBackupNotFound = &apiError{status: http.StatusNotFound, code: "backup_not_found", message: "No such backup."}

// restoreSourcePath is the file a request names: a backup of the folder
// (a name folderArchiveName takes, never a path) or a finished upload. 404
// backup_not_found for anything else.
func (s *Server) restoreSourcePath(ctx context.Context, req restoreRequest) (path, upload string, ae *apiError) {
	src := req.Source
	switch {
	case src.Folder != nil && src.Upload == nil:
		name, dir := *src.Folder, s.restoreBackupDir()
		// folderArchiveName takes a single name only, never a path.
		if !folderArchiveName(name, s.restore.parseName) || dir == "" {
			return "", "", errBackupNotFound
		}
		path = filepath.Join(dir, name)
	case src.Upload != nil && src.Folder == nil:
		id, dir := *src.Upload, s.restoreUploadDir()
		if !uploadIDPattern.MatchString(id) || dir == "" {
			return "", "", errBackupNotFound
		}
		info, err := restoreUploadStore(dir).GetUpload(ctx, id)
		if err != nil {
			return "", "", errBackupNotFound
		}
		fi, err := info.GetInfo(ctx)
		if err != nil || fi.SizeIsDeferred || fi.Offset != fi.Size {
			return "", "", errBackupNotFound
		}
		path, upload = filepath.Join(dir, id), id
	default:
		return "", "", &apiError{status: http.StatusBadRequest, code: "bad_request",
			message: "Name a backup of the folder or an upload, not both."}
	}
	// A regular file, never a link to elsewhere.
	if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() {
		return "", "", errBackupNotFound
	}
	return path, upload, nil
}

// openRestoreSource opens the archive at path (openArchiveFile).
func openRestoreSource(path string) (*os.File, error) {
	f, _, err := openArchiveFile(path)
	return f, err
}

// errNotArchiveFile: what openArchiveFile opened is not a regular file.
var errNotArchiveFile = errors.New("not a regular file")

// openArchiveFile opens an archive of the backup folder, or an upload, for
// reading, and returns what it is. A link is never followed (O_NOFOLLOW),
// and the open never waits (O_NONBLOCK): a named pipe called x.orrby would
// block a plain open until something writes to it, holding the request for
// good. The type is checked on the opened file, not on the name, so a file
// swapped after a check of its name is caught too: anything but a regular
// file is errNotArchiveFile. O_NONBLOCK changes nothing to the reads of a
// regular file.
func openArchiveFile(path string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) //nolint:gosec // G304: a checked name in a known folder
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s: %w", path, errNotArchiveFile)
	}
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

// restoreErrorOf maps an error of the core to the error of the contract;
// nil for an unexpected error. Pure.
func restoreErrorOf(err error) *apiError {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, serverbackup.ErrPassphraseNeeded):
		return errBackupPassphraseNeeded
	case errors.Is(err, serverbackup.ErrPassphrase):
		return &apiError{status: http.StatusBadRequest, code: "backup_passphrase_wrong",
			message: "The passphrase does not open this backup."}
	case errors.Is(err, serverbackup.ErrTooNew):
		return errBackupTooNew
	case errors.Is(err, serverbackup.ErrNotBackup), errors.Is(err, serverbackup.ErrIncomplete):
		return &apiError{status: http.StatusBadRequest, code: "backup_invalid",
			message: "This file is not a complete Orrby server backup."}
	case errors.Is(err, serverbackup.ErrNoSpace), errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return errRestoreNoSpace
	case errors.Is(err, errStorageUnreachable), errors.Is(err, serverbackup.ErrStorage):
		return &apiError{status: http.StatusBadGateway, code: "restore_storage_unreachable",
			message: "The storage the backup names does not answer: nothing was put in place."}
	}
	return nil
}

var (
	// errBackupPassphraseNeeded: the archive has a passphrase and none was
	// sent; the assistant then asks for it.
	errBackupPassphraseNeeded = &apiError{status: http.StatusBadRequest, code: "backup_passphrase_needed",
		message: "This backup has a passphrase: type it to open the backup."}
	errBackupTooNew = &apiError{status: http.StatusConflict, code: "backup_too_new",
		message: "This backup comes from a newer version of Orrby: install that version first."}
	errRestoreNoSpace = &apiError{status: http.StatusInsufficientStorage, code: "backup_no_space",
		message: "The server does not have enough free space for this backup."}
)

// readRestoreManifest opens path and reads its manifest with passphrase.
func (s *Server) readRestoreManifest(ctx context.Context, path, passphrase string) (serverbackup.Manifest, *apiError, error) {
	f, err := openRestoreSource(path)
	if err != nil {
		return serverbackup.Manifest{}, errBackupNotFound, nil
	}
	defer func() { _ = f.Close() }()
	m, err := s.restore.readManifest(ctx, f, passphrase)
	if err != nil {
		if ae := restoreErrorOf(err); ae != nil {
			return m, ae, nil
		}
		return m, nil, err
	}
	if m.Schema > s.restore.known {
		return m, errBackupTooNew, nil
	}
	return m, nil, nil
}

// decodeRestoreRequest reads the body of the manifest and restore routes.
func decodeRestoreRequest(w http.ResponseWriter, r *http.Request) (restoreRequest, bool) {
	var req restoreRequest
	return req, decodeJSON(w, r, &req)
}

// ---- POST /setup/restore/manifest ----

type restoreMount struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Present bool   `json:"present"`
}

// restoreMounts says, for each mounted space of the backup, whether its
// folder exists on this machine.
func restoreMounts(ms []serverbackup.Mount) []restoreMount {
	out := make([]restoreMount, 0, len(ms))
	for _, m := range ms {
		st, err := os.Stat(m.Path)
		out = append(out, restoreMount{Name: m.Name, Path: m.Path, Present: err == nil && st.IsDir() && filepath.IsAbs(m.Path)})
	}
	return out
}

func (s *Server) setupRestoreManifest(w http.ResponseWriter, r *http.Request) {
	if s.refuseRestore(w, r) {
		return
	}
	req, ok := decodeRestoreRequest(w, r)
	if !ok {
		return
	}
	path, _, ae := s.restoreSourcePath(r.Context(), req)
	if ae != nil {
		writeError(w, ae.status, ae.code, ae.message)
		return
	}
	m, ae, err := s.readRestoreManifest(r.Context(), path, req.Passphrase)
	switch {
	case err != nil:
		s.internalError(w, r, err)
		return
	case ae != nil:
		writeError(w, ae.status, ae.code, ae.message)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"manifest":     m,
		"protection":   m.Protection,
		"mounts":       restoreMounts(m.Mounts),
		"will_migrate": m.Schema < s.restore.known,
		// The same as GET /setup/restore's: the address of the backup is
		// not the one the restored server will use.
		"base_url_from_env": s.envBaseURL != "",
	})
}

// ---- POST /setup/restore ----

// restoreRoomNeeded is the free space a restore of m needs on the data
// disk before it starts: the database and the key, the objects too when
// they go to the local storage, by 5 % more, plus restoreRoomMargin. Pure.
func restoreRoomNeeded(m serverbackup.Manifest) uint64 { return restoreRoomNeededWith(m, 0) }

// restoreRoomNeededWith is restoreRoomNeeded once present bytes of objects
// are already in the local storage: an earlier restore of the same archive
// that stopped on a full disk wrote them, and the core keeps an object that
// is there with its size. They are not needed again, up to ObjectBytes.
// Pure.
func restoreRoomNeededWith(m serverbackup.Manifest, present int64) uint64 {
	need := max(m.DatabaseBytes, 0) + 1<<10
	if m.Storage.Kind == storage.KindLocal {
		need += max(m.ObjectBytes-max(present, 0), 0)
	}
	return uint64(need) + uint64(need)/20 + restoreRoomMargin //nolint:gosec // G115: need is positive
}

// localObjectBytes is what the objects and thumbnails of the local storage
// under dataDir hold: regular files only, never through a link.
func localObjectBytes(dataDir string) int64 {
	var n int64
	for _, sub := range []string{"objects", "thumbs"} {
		_ = filepath.WalkDir(filepath.Join(dataDir, "files", sub), func(_ string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return nil //nolint:nilerr // what cannot be read is not counted
			}
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
			return nil
		})
	}
	return n
}

func (s *Server) setupRestoreStart(w http.ResponseWriter, r *http.Request) {
	if s.refuseRestore(w, r) {
		return
	}
	req, ok := decodeRestoreRequest(w, r)
	if !ok {
		return
	}
	baseURL, vae := restoreBaseURLOf(req.BaseURL, s.envBaseURL)
	if vae != nil {
		// 400, as the request is refused whole (the contract of the assistant).
		writeErrorBody(w, vae.status, errorDetail{Code: vae.code, Message: vae.message, Fields: vae.fields})
		return
	}
	rs := &s.restore
	// No upload is created (which removes the one before) while this
	// restore picks its archive.
	rs.createMu.Lock()
	defer rs.createMu.Unlock()
	rs.mu.Lock()
	switch {
	case rs.busyLocked():
		rs.mu.Unlock()
		writeRestoreRunning(w)
		return
	case rs.setups > 0:
		rs.mu.Unlock()
		writeError(w, http.StatusConflict, "setup_done", "Setup is being done.")
		return
	}
	rs.starting = true
	rs.mu.Unlock()
	started := false
	defer func() {
		if !started {
			rs.mu.Lock()
			rs.starting = false
			rs.mu.Unlock()
		}
	}()
	// refuseRestore ran before the body was read, which may take up to the
	// server's read timeout: a setup may have started and finished
	// meanwhile. Now that starting is set no setup can begin (beginSetup),
	// and none was under way (setups == 0 above), so this check is final.
	if s.setupDoneSince(w, r) {
		return
	}
	// A download from a bucket stops: the room checked below is the
	// restore's alone. The bytes it wrote stay, for a resume.
	s.stopDownload("")

	if s.dataDir == "" {
		s.internalError(w, r, errors.New("restore: no data folder"))
		return
	}
	path, upload, ae := s.restoreSourcePath(r.Context(), req)
	if ae != nil {
		writeError(w, ae.status, ae.code, ae.message)
		return
	}
	m, ae, err := s.readRestoreManifest(r.Context(), path, req.Passphrase)
	switch {
	case err != nil:
		s.internalError(w, r, err)
		return
	case ae != nil:
		writeError(w, ae.status, ae.code, ae.message)
		return
	}
	// The fallback to the local disk: only for an S3 archive. From here on
	// the archive's files go to the local storage, the room checked too.
	fallback := false
	if req.StorageFallback != nil {
		if *req.StorageFallback != storage.KindLocal || m.Storage.Kind != storage.KindS3 {
			writeError(w, http.StatusBadRequest, "invalid_request",
				"storageFallback is \"local\", for the archive of a server that used S3.")
			return
		}
		fallback = true
		m.Storage.Kind = storage.KindLocal
	}
	free, err := rs.freeSpace(s.dataDir)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// Objects an earlier attempt wrote are kept (same size): only what is
	// missing is needed. After this check, the restore writes at most the
	// database, the key and ObjectBytes less what is already there; an
	// object replaced because its size differs is written to a temporary
	// file then renamed, so one object at a time more, under the margin.
	present := int64(0)
	if m.Storage.Kind == storage.KindLocal {
		present = localObjectBytes(s.dataDir)
	}
	if free < restoreRoomNeededWith(m, present) {
		writeError(w, errRestoreNoSpace.status, errRestoreNoSpace.code, errRestoreNoSpace.message)
		return
	}
	ctx, leave, ok := s.life.enter()
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Orrby is stopping.")
		return
	}
	rs.mu.Lock()
	rs.starting = false
	rs.using = upload
	rs.toBucket = nil
	rs.job = &restoreJobView{State: restoreRunning, Step: serverbackup.StepDatabase}
	rs.mu.Unlock()
	started = true
	go s.runRestore(ctx, leave, path, upload, req.Passphrase, restorePrep{protection: m.Protection, baseURL: baseURL,
		localFallback: fallback})
	w.WriteHeader(http.StatusAccepted)
}

// runRestore restores the archive at path in the background, then, once it
// is done, asks for the restart.
func (s *Server) runRestore(ctx context.Context, leave func(), path, upload, passphrase string, prep restorePrep) {
	rs := &s.restore
	done := false
	defer func() {
		leave()
		if done && rs.opts.Done != nil {
			rs.opts.Done()
		}
	}()
	progress := func(p serverbackup.Progress) {
		rs.mu.Lock()
		defer rs.mu.Unlock()
		j := rs.job
		j.Step, j.ObjectsDone, j.ObjectsTotal, j.BytesDone, j.BytesTotal = p.Step, p.ObjectsDone, p.ObjectsTotal, p.BytesDone, p.BytesTotal
	}
	// This installation's sweep and deletes stop from the start of the
	// restore to the restart. A tour would see the objects the restore
	// keeps (an earlier try wrote them, maybe more than a day ago) as
	// orphans, since only the restored database names them; it would also
	// roll the marker that adoptOwnSweepMarker hands to the restored
	// database. A restore that fails lets them run again; one that succeeds
	// leaves them stopped until the restart, which builds a new server.
	s.orphans.run.Lock()
	release, err := s.deleteHold.hold(ctx)
	if err != nil {
		s.orphans.run.Unlock()
	} else {
		err = func() (err error) {
			defer func() {
				if p := recover(); p != nil {
					err = fmt.Errorf("restore: panic: %v", p)
				}
			}()
			f, err := openRestoreSource(path)
			if err != nil {
				return err
			}
			defer func() { _ = f.Close() }()
			// The database is written and checked when the storage is opened:
			// prep goes in it then, before any object and before it is ready.
			open := func(ctx context.Context, dbPath string, key []byte) (storage.Storage, error) {
				if err := markRestoredDB(ctx, dbPath, prep); err != nil {
					return nil, fmt.Errorf("restore: write the address and protection: %w", err)
				}
				return rs.openStorage(ctx, dbPath, key)
			}
			target := serverbackup.Target{DataDir: s.dataDir, KnownSchema: rs.known, Storage: open}
			_, _, err = rs.restore(ctx, f, passphrase, target, progress)
			return err
		}()
		if err != nil {
			release()
			s.orphans.run.Unlock()
		}
	}
	rs.mu.Lock()
	rs.using = ""
	if err != nil {
		ae := restoreErrorOf(err)
		if ae == nil {
			ae = &apiError{code: "internal", message: "Something went wrong on the server."}
		}
		rs.job.State, rs.job.Error = restoreFailed, &errorDetail{Code: ae.code, Message: ae.message}
		rs.mu.Unlock()
		s.logger.Warn("restore failed: the new installation stays as it was", "code", ae.code, "error", err.Error())
		return
	}
	rs.job.State, rs.job.Error = restoreDone, nil
	toBucket := rs.toBucket
	rs.mu.Unlock()
	if upload != "" {
		s.removeRestoreUpload(upload)
	}
	// The restored database names what the restore wrote: the ledger is of
	// no more use (a crash before this line: the next start removes it).
	if err := writeRestoreLedger(s.restoreLedgerPath(), nil); err != nil {
		s.logger.Warn("restore: remove the ledger", "error", err.Error())
	}
	if toBucket != nil {
		s.finishRestoreLedgerS3(*toBucket)
	}
	s.logger.Info("restore finished: Orrby restarts to open the restored server")
	done = true
}

// ---- The storage the restored database names ----

// openRestoredStorage opens the storage that the restored database at
// dbPath names, with its key: the secret store of that database (with
// key), then storage.Select, the local one under <DataDir>/files. A storage
// that cannot be built, or a bucket that does not answer, is
// errStorageUnreachable.
func (s *Server) openRestoredStorage(ctx context.Context, dbPath string, key []byte) (storage.Storage, error) {
	conn, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(1)
	defer func() { _ = conn.Close() }()
	if err := renewSweepTokens(ctx, conn); err != nil {
		return nil, err
	}
	if err := renewSyncGeneration(ctx, conn); err != nil {
		return nil, err
	}
	keyDir, err := os.MkdirTemp(s.dataDir, "restore-key-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(keyDir) }()
	keyPath := filepath.Join(keyDir, "secret.key")
	if err := os.WriteFile(keyPath, key, 0o600); err != nil {
		return nil, err
	}
	vault, err := secrets.Open(ctx, conn, s.logger, keyPath)
	if err != nil {
		return nil, err
	}
	// The files' encryption of the restored database, not this server's
	// (V5, files_crypt_restore.go).
	crypt, err := loadRestoredCrypt(ctx, store.New(conn), vault)
	if err != nil {
		return nil, err
	}
	st, status, err := storage.NewFactory(crypt).Select(ctx, store.New(conn), vault, filepath.Join(s.dataDir, "files"))
	if err != nil {
		return nil, err
	}
	if status.State != storage.StateReady {
		return nil, fmt.Errorf("%w: %s", errStorageUnreachable, status.State)
	}
	q := store.New(conn)
	if status.Kind != storage.KindS3 {
		if err := restoredToLocal(ctx, conn, time.Now()); err != nil {
			return nil, err
		}
		// The objects an earlier try left that this archive does not name go
		// (restore_ledger.go); the others are kept for the resume.
		mine := s.startRestoreLedger(ctx, st, q, false)
		s.adoptOwnSweepMarker(ctx, conn, st, mine)
		return ledgerStorage{Storage: st, path: s.restoreLedgerPath()}, nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, restoreProbeTimeout)
	defer cancel()
	if _, err := st.Stat(probeCtx, restoreProbeKey); err != nil && !errors.Is(err, storage.ErrNotFound) {
		return nil, fmt.Errorf("%w: %w", errStorageUnreachable, err)
	}
	// The restored server stores in its bucket: what an earlier try left in
	// the local storage is of no use.
	if local, err := s.localRestoreStorage(); err != nil {
		s.logger.Warn("restore: open the local storage to remove what an earlier restore left", "error", err.Error())
	} else {
		s.startRestoreLedger(ctx, local, q, true)
	}
	// The bucket's own ledger (restore_ledger_s3.go): an earlier try to this
	// bucket loses what the restored database does not name; one to another
	// bucket is left; what this restore creates is noted.
	id, _, err := s3IdentityOf(ctx, q)
	if err != nil {
		return nil, err
	}
	s.restore.mu.Lock()
	s.restore.toBucket = &id
	s.restore.mu.Unlock()
	return keepOurs(s.startRestoreLedgerS3(ctx, unreachableOnError{st}, id, q), st, crypt), nil
}

// adoptOwnSweepMarker lets the restored server sweep the local storage that
// the restore fills, when nothing else is in it. This new installation marks
// its storage at its first start, before its setup; the restored database
// gets new tokens (renewSweepTokens), so that marker no longer matched and
// the restored server's sweep held for good. When the marker carries this
// installation's token and the restored database names every other object
// of the storage (there are none, or an earlier try of this restore wrote
// them), the restored database takes that token as its next one: its first
// start rolls the marker, as after a crash between two steps of
// rollSweepMarker. The storage is not written, so a restore that fails
// leaves this installation's sweep as it was, and a new try decides again.
// The objects of the ledger (mine) are this installation's: an earlier try
// of a restore wrote them, and they are not counted as another server's.
// Anything else (another database's marker, an object the restored database
// does not name, an error) changes nothing: the restored server's sweep
// holds until an administrator removes the marker. A bucket is not
// concerned: a new installation stores in its local folder until its setup
// ends, so its marker is never in one.
func (s *Server) adoptOwnSweepMarker(ctx context.Context, conn *sql.DB, st storage.Storage, mine map[string]bool) {
	mark, err := s.ownSweepMarkerAlone(ctx, store.New(conn), st, mine)
	if err == nil && mark != "" {
		_, err = conn.ExecContext(ctx, `UPDATE settings SET value = ? WHERE key = ?`, mark, sweepNextTokenSetting)
	}
	if err != nil {
		s.logger.Warn("restore: the sweep marker of this installation is not handed over; "+
			"the restored server's sweep will hold", "error", err.Error())
	}
}

// errForeignObject stops the listing of ownSweepMarkerAlone.
var errForeignObject = errors.New("an object the restored database does not name")

// ownSweepMarkerAlone returns the token of st's marker when this
// installation left it and every other object of st is named by the
// restored database (q: in use or queued, as the sweep reads it) or is in
// mine, the restore ledger; "" otherwise.
func (s *Server) ownSweepMarkerAlone(ctx context.Context, q *store.Queries, st storage.Storage, mine map[string]bool) (string, error) {
	l, ok := st.(storage.Lister)
	if !ok {
		return "", nil
	}
	mark, err := readSweepMarker(ctx, st)
	if err != nil {
		return "", err
	}
	cur, err := s.sweepSetting(ctx, sweepTokenSetting)
	if err != nil {
		return "", err
	}
	next, err := s.sweepSetting(ctx, sweepNextTokenSetting)
	if err != nil {
		return "", err
	}
	if !ownSweepMarker(mark, cur, next) {
		return "", nil
	}
	err = l.List(ctx, func(o storage.Listed) error {
		if o.Key == sweepMarkerKey || mine[o.Key] {
			return nil
		}
		refs, err := q.BlobKeyRefs(ctx, sql.NullString{String: o.Key, Valid: true})
		if err != nil {
			return fmt.Errorf("read the restored database: %w", err)
		}
		if refs.InUse == 0 && refs.Queued == 0 {
			return fmt.Errorf("%w: %s", errForeignObject, o.Key)
		}
		return nil
	})
	if errors.Is(err, errForeignObject) {
		s.logger.Info("restore: the storage holds objects the restored database does not name; "+
			"the restored server's sweep will hold", "reason", err.Error())
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return mark, nil
}

// ownSweepMarker says whether the marker mark was left by the database whose
// sweep tokens are cur and next: no marker is nobody's.
func ownSweepMarker(mark, cur, next string) bool {
	return mark != "" && (mark == cur || mark == next)
}

// renewSweepTokens gives the restored database new tokens of the orphan
// sweep (orphans.go), the current and the next one. The backed-up server
// may still run on the same bucket and add objects the restored database
// does not name: with the tokens it had, the restored server would match
// the marker it left and delete them as orphans. With new ones, a marker
// already there holds the sweep of the restored server until an
// administrator removes it, except the marker this new installation left
// itself (adoptOwnSweepMarker); a storage without a marker gets one at the
// first start. The tokens are created here, before the
// objects are restored, replaced at each start (markStorageAtStart), and
// never removed.
func renewSweepTokens(ctx context.Context, conn *sql.DB) error {
	for _, k := range []string{sweepTokenSetting, sweepNextTokenSetting} {
		if _, err := conn.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, k, rand.Text()); err != nil {
			return fmt.Errorf("restore: renew the sweep tokens: %w", err)
		}
	}
	return nil
}

// unreachableOnError marks the errors of a bucket as errStorageUnreachable,
// a full disk aside (there is none on the server's side).
type unreachableOnError struct{ storage.Storage }

func markUnreachable(err error) error {
	if err == nil || errors.Is(err, storage.ErrNotFound) || errors.Is(err, context.Canceled) {
		return err
	}
	return fmt.Errorf("%w: %w", errStorageUnreachable, err)
}

func (u unreachableOnError) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	n, err := u.Storage.Put(ctx, key, r)
	return n, markUnreachable(err)
}

func (u unreachableOnError) Stat(ctx context.Context, key string) (storage.Info, error) {
	info, err := u.Storage.Stat(ctx, key)
	return info, markUnreachable(err)
}

// ---- The upload of an archive (tus) ----

func restoreUploadStore(dir string) filestore.FileStore {
	fsStore := filestore.New(dir)
	fsStore.DirModePerm = 0o700
	fsStore.FileModePerm = 0o600
	return fsStore
}

// restoreStore answers a full disk 507 backup_no_space; the bytes written
// stay, so the upload resumes once there is room.
type restoreStore struct{ filestore.FileStore }

func (d restoreStore) NewUpload(ctx context.Context, info tusd.FileInfo) (tusd.Upload, error) {
	u, err := d.FileStore.NewUpload(ctx, info)
	if err != nil {
		return nil, restoreDiskError(err)
	}
	return restoreUploadFile{u}, nil
}

func (d restoreStore) GetUpload(ctx context.Context, id string) (tusd.Upload, error) {
	u, err := d.FileStore.GetUpload(ctx, id)
	if err != nil {
		return nil, err
	}
	return restoreUploadFile{u}, nil
}

// AsTerminatableUpload lets tusd remove an upload (DELETE): the files of
// the upload under the wrapper.
func (d restoreStore) AsTerminatableUpload(u tusd.Upload) tusd.TerminatableUpload {
	if f, ok := u.(restoreUploadFile); ok {
		u = f.Upload
	}
	return d.FileStore.AsTerminatableUpload(u)
}

type restoreUploadFile struct{ tusd.Upload }

func (u restoreUploadFile) WriteChunk(ctx context.Context, offset int64, src io.Reader) (int64, error) {
	n, err := u.Upload.WriteChunk(ctx, offset, src)
	return n, restoreDiskError(err)
}

func restoreDiskError(err error) error {
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return tusError(errRestoreNoSpace)
	}
	return err
}

func (s *Server) newRestoreTus() (http.Handler, error) {
	dir := s.restoreUploadDir()
	if dir == "" {
		return nil, errors.New("no upload folder configured")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create the restore upload folder: %w", err)
	}
	composer := tusd.NewStoreComposer()
	up := restoreStore{restoreUploadStore(dir)}
	composer.UseCore(up)
	composer.UseTerminater(up)
	memorylocker.New().UseIn(composer)
	return tusd.NewHandler(tusd.Config{
		StoreComposer:           composer,
		BasePath:                restoreUploadBase,
		DisableDownload:         true,
		DisableConcatenation:    true,
		Cors:                    &tusd.CorsConfig{Disable: true},
		NetworkTimeout:          s.uploads.net(),
		Logger:                  expslog.New(tusdLogHandler{s.logger.Handler()}),
		PreUploadCreateCallback: s.beforeRestoreUpload,
	})
}

// restoreUploadFits reports whether an archive of size bytes fits on a disk
// with free bytes, keeping restoreRoomMargin free. Pure.
func restoreUploadFits(free uint64, size int64) bool {
	return size >= 0 && free >= restoreRoomMargin && uint64(size) <= free-restoreRoomMargin
}

// beforeRestoreUpload checks a new upload's size against the free space,
// keeps of the client's metadata only its cleaned "filename"
// (restoreUploadName), and removes the upload made before: one at a
// time. serveRestoreUpload holds createMu and patchMu: no PATCH writes to the
// uploads removed here, so their bytes are free once they are removed, and
// after this check only the new upload's declared size can be written.
func (s *Server) beforeRestoreUpload(ev tusd.HookEvent) (tusd.HTTPResponse, tusd.FileInfoChanges, error) {
	none := tusd.HTTPResponse{}
	if ev.Upload.SizeIsDeferred {
		return none, tusd.FileInfoChanges{}, tusError(&apiError{status: http.StatusBadRequest,
			code: "bad_request", message: "Upload-Length is required."})
	}
	dir := s.restoreUploadDir()
	free, err := s.restore.freeSpace(dir)
	if err != nil {
		return none, tusd.FileInfoChanges{}, err
	}
	if !restoreUploadFits(free+s.restoreUploadsBytes(), ev.Upload.Size) {
		return none, tusd.FileInfoChanges{}, tusError(errRestoreNoSpace)
	}
	for _, id := range s.restoreUploadIDs() {
		s.removeRestoreUpload(id)
	}
	return none, tusd.FileInfoChanges{MetaData: tusd.MetaData{
		"filename": restoreUploadName(ev.Upload.MetaData["filename"]),
	}}, nil
}

// serveRestoreUpload checks a tus request of the restore before tusd runs:
// the setup guard and code on every request, creation (POST, without
// bytes), HEAD, PATCH, DELETE and OPTIONS only, and no new bytes while a
// restore runs. A DELETE (tus termination) has the creation's guards: not
// while a restore runs (409 restore_running) nor while a PATCH writes (409
// upload_busy), and not while a restore picks its archive (createMu).
func (s *Server) serveRestoreUpload(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m := r.Header.Get("X-HTTP-Method-Override"); r.Method == http.MethodPost && m != "" {
			r.Method = strings.ToUpper(m)
			r.Header.Del("X-HTTP-Method-Override")
		}
		if s.refuseRestore(w, r) {
			return
		}
		id := strings.Trim(r.URL.Path, "/")
		switch {
		case id == "" && r.Method == http.MethodPost:
			if r.Header.Get("Upload-Length") == "" {
				writeError(w, http.StatusBadRequest, "bad_request", "Upload-Length is required.")
				return
			}
			if r.ContentLength != 0 {
				writeError(w, http.StatusBadRequest, "bad_request", "Send the bytes with PATCH.")
				return
			}
			s.restore.createMu.Lock()
			defer s.restore.createMu.Unlock()
			if s.restoreBusy() {
				writeRestoreRunning(w)
				return
			}
			// A download from a bucket writes an upload, also between two
			// tries: it is abandoned (DELETE) before another starts.
			if s.downloading() != "" || !s.restore.patchMu.TryLock() {
				writeError(w, http.StatusConflict, "upload_busy",
					"Another upload is being received: wait for it to end, then try again.")
				return
			}
			defer s.restore.patchMu.Unlock()
		case id != "" && r.Method == http.MethodDelete:
			s.restore.createMu.Lock()
			defer s.restore.createMu.Unlock()
			if s.restoreBusy() {
				writeRestoreRunning(w)
				return
			}
			// "Abandon": the download that writes this upload stops first.
			s.stopDownload(id)
			if !s.restore.patchMu.TryLock() {
				writeError(w, http.StatusConflict, "upload_busy",
					"The upload is being received: wait for it to end, then try again.")
				return
			}
			defer s.restore.patchMu.Unlock()
			if !uploadIDPattern.MatchString(id) || !slices.Contains(s.restoreUploadIDs(), id) {
				writeError(w, http.StatusNotFound, "not_found", "No such upload.")
				return
			}
		case r.Method == http.MethodOptions:
			// What the server offers (Tus-Extension), and nothing else.
		case id != "" && (r.Method == http.MethodHead || r.Method == http.MethodPatch):
			if r.Method == http.MethodPatch {
				// Held until tusd has written the bytes; the id is looked up
				// under it, so a PATCH never writes to an upload a creation
				// removed.
				s.restore.patchMu.RLock()
				defer s.restore.patchMu.RUnlock()
			}
			if !uploadIDPattern.MatchString(id) || !slices.Contains(s.restoreUploadIDs(), id) {
				writeError(w, http.StatusNotFound, "not_found", "No such upload.")
				return
			}
			if r.Method == http.MethodPatch && s.restoreBusy() {
				writeRestoreRunning(w)
				return
			}
			// The bytes of an upload a download writes come from the bucket.
			if r.Method == http.MethodPatch && s.downloading() == id {
				writeError(w, http.StatusConflict, "upload_busy",
					"The upload is being received: wait for it to end, then try again.")
				return
			}
		default:
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed on this endpoint.")
			return
		}
		rc := http.NewResponseController(w)
		if err := rc.SetReadDeadline(time.Now().Add(s.uploads.net())); err != nil && !errors.Is(err, http.ErrNotSupported) {
			s.logger.Warn("restore upload: cannot extend the read deadline", "error", err.Error())
		}
		if err := rc.SetWriteDeadline(time.Now().Add(2 * s.uploads.net())); err != nil && !errors.Is(err, http.ErrNotSupported) {
			s.logger.Warn("restore upload: cannot extend the write deadline", "error", err.Error())
		}
		next.ServeHTTP(relativeLocation{ResponseWriter: w}, r)
	})
}

func (s *Server) restoreBusy() bool {
	s.restore.mu.Lock()
	defer s.restore.mu.Unlock()
	return s.restore.busyLocked()
}

// restoreUploadIDs lists the uploads of the restore folder.
func (s *Server) restoreUploadIDs() []string {
	dir := s.restoreUploadDir()
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var ids []string
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".info"); ok && uploadIDPattern.MatchString(id) && e.Type().IsRegular() {
			ids = append(ids, id)
		}
	}
	return ids
}

// restoreUploadsBytes is what the uploads of the restore folder hold: a
// new upload replaces them, so their bytes count as free.
func (s *Server) restoreUploadsBytes() uint64 {
	var n uint64
	for _, id := range s.restoreUploadIDs() {
		if st, err := os.Lstat(filepath.Join(s.restoreUploadDir(), id)); err == nil && st.Mode().IsRegular() {
			n += uint64(st.Size()) //nolint:gosec // G115: a size is positive
		}
	}
	return n
}

// currentRestoreUpload is the upload of the restore folder, nil if none.
func (s *Server) currentRestoreUpload(ctx context.Context) (*restoreUpload, error) {
	for _, id := range s.restoreUploadIDs() {
		up, err := restoreUploadStore(s.restoreUploadDir()).GetUpload(ctx, id)
		if err != nil {
			continue
		}
		info, err := up.GetInfo(ctx)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, tusd.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return restoreUploadOf(id, info), nil
	}
	return nil, nil
}

// removeRestoreUpload removes an upload's files.
func (s *Server) removeRestoreUpload(id string) {
	dir := s.restoreUploadDir()
	if dir == "" || !uploadIDPattern.MatchString(id) {
		return
	}
	for _, name := range []string{id, id + ".info"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.logger.Warn("restore: remove an upload", "upload", id, "error", err.Error())
		}
	}
}

// sweepRestoreUploads removes the uploads that received nothing for
// restoreUploadTTL, but the one a restore reads and the one a download from
// a bucket writes.
func (s *Server) sweepRestoreUploads(now time.Time) {
	s.restore.mu.Lock()
	using := s.restore.using
	s.restore.mu.Unlock()
	writing := s.downloading()
	dir := s.restoreUploadDir()
	for _, id := range s.restoreUploadIDs() {
		if id == using || id == writing {
			continue
		}
		infoSt, err := os.Lstat(filepath.Join(dir, id+".info"))
		if err != nil {
			continue
		}
		if now.Sub(uploadLastWrite(infoSt, statOrNil(filepath.Join(dir, id)))) > restoreUploadTTL {
			s.removeRestoreUpload(id)
		}
	}
}
