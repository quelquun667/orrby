package api

// The backup of the whole server (issue #23): one at a time, however it is
// started (a download, the folder, the command), with the deletes of the
// storage held from before the copy of the database until the archive is
// written (backup_hold.go). The archive itself is internal/serverbackup's.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverbackup"
)

// The kinds of a backup (running.kind).
const (
	backupKindDownload = "download"
	backupKindFolder   = "folder"
	backupKindCommand  = "command"
)

// The settings and the vault's name of the backup.
const (
	backupScheduleKey = "backup.schedule"
	backupLastKey     = "backup.last"
	backupLastOKKey   = "backup.last_ok_at"
	backupAlertKey    = "backup.alert"
	//nolint:gosec // G101: the name of a secret in the vault, not a credential
	backupPassphraseName = "backup.passphrase" // the contract said backup/passphrase: the vault refuses a slash
)

var (
	errBackupRunning = &apiError{status: http.StatusConflict, code: "backup_running",
		message: "A backup of the server is already being made. Try again once it is done."}
	errBackupNoSpace = &apiError{status: http.StatusInsufficientStorage, code: "backup_no_space",
		message: "There is not enough free space to make the backup."}
	errBackupStorage = &apiError{status: http.StatusServiceUnavailable, code: "storage_unavailable",
		message: "The storage of the files does not answer: the backup cannot read them."}
	errBackupPassphraseRequired = &apiError{status: http.StatusBadRequest, code: "passphrase_required",
		message: "Choose a passphrase to turn on the automatic backup."}
	errBackupPassphraseNotSet = &apiError{status: http.StatusConflict, code: "passphrase_not_set",
		message: "No passphrase is saved for the automatic backup: save one in its settings first."}
	errBackupFolderUnusable = &apiError{status: http.StatusConflict, code: "backup_folder_unusable",
		message: "The backup folder cannot be used: it is missing or Orrby cannot write to it."}
	errBackupVaultLocked = &apiError{status: http.StatusServiceUnavailable, code: "vault_locked",
		message: "The secret store is locked: the passphrase cannot be read or saved."}
	errBackupFailed = &apiError{status: http.StatusInternalServerError, code: "backup_failed",
		message: "The backup failed: the server log says why."}
	// errBackupPath: the command's file (orrby backup --out) is not an
	// absolute path of a file that does not exist yet, in a folder that
	// does.
	errBackupPath = &apiError{status: http.StatusBadRequest, code: "backup_path",
		message: "Give the absolute path of a new file, in a folder that exists."}
)

// The errors of BackupToFile, for the control socket.
var (
	ErrBackupRunning = error(errBackupRunning)
	ErrBackupNoSpace = error(errBackupNoSpace)
	ErrBackupStorage = error(errBackupStorage)
	ErrBackupPath    = error(errBackupPath)
	// ErrBackupPassphrase: the passphrase may not protect a backup (too
	// short, or not plain text).
	ErrBackupPassphrase = errors.New("api: the passphrase may not protect a backup")
)

// BackupTmpLeftError is BackupToFile's refusal when <out>.tmp is there: a
// command stopped on the way left it. It is also ErrBackupPath.
type BackupTmpLeftError struct {
	// Tmp is the file left; Out the file asked.
	Tmp, Out string
}

func (e *BackupTmpLeftError) Error() string {
	return "api: " + e.Tmp + " is left by a backup that was stopped"
}

// Is makes it ErrBackupPath.
func (e *BackupTmpLeftError) Is(target error) bool { return target == ErrBackupPath }

// backupCore is the archive's code (internal/serverbackup); tests replace
// a part of it. A nil field is serverbackup's.
type backupCore struct {
	estimate  func(ctx context.Context, db *sql.DB) (serverbackup.Estimate, error)
	snapshot  func(ctx context.Context, db *sql.DB, dir string) (string, error)
	write     func(ctx context.Context, dst io.Writer, passphrase string, src serverbackup.Source, progress func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error)
	writeOpen func(ctx context.Context, dst io.Writer, src serverbackup.Source, progress func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error)
	fileName  func(time.Time) string
	parseName func(string) (time.Time, bool)
	toRemove  func(names []string, keep int, protect string) []string
}

func (c backupCore) filled() backupCore {
	if c.estimate == nil {
		c.estimate = serverbackup.EstimateOf
	}
	if c.snapshot == nil {
		c.snapshot = serverbackup.Snapshot
	}
	if c.write == nil {
		c.write = serverbackup.Write
	}
	if c.writeOpen == nil {
		c.writeOpen = serverbackup.WriteOpen
	}
	if c.fileName == nil {
		c.fileName = serverbackup.FileName
	}
	if c.parseName == nil {
		c.parseName = serverbackup.ParseName
	}
	if c.toRemove == nil {
		c.toRemove = serverbackup.ToRemove
	}
	return c
}

// backupRunner runs one backup at a time.
type backupRunner struct {
	core backupCore
	// freeOf measures the free bytes of a folder; nil is statfs (tests
	// hand their own).
	freeOf func(path string) (uint64, error)
	// loopTick is how often the automatic backup looks at the clock; 0 is
	// backupLoopTick.
	loopTick time.Duration

	mu  sync.Mutex
	job *backupJob
	// moveStarting: a storage move is being started (beginMove); no
	// backup starts meanwhile.
	moveStarting bool

	// offsite runs the off-site copies (offsite.go), apart from the
	// backup's own lock.
	offsite offsiteRunner

	// plan is a copy of the automatic backup's timer as its loop left it
	// at its last look at the clock, for GET's next_at (#168); nil before
	// the loop starts.
	plan atomic.Pointer[backupTimer]
}

// backupJob is the backup being made.
type backupJob struct {
	kind      string
	startedAt time.Time
	// notify, when set, gets each progress (the command's lines).
	notify func(serverbackup.Progress)

	mu sync.Mutex
	p  serverbackup.Progress
	m  serverbackup.Manifest
}

func (j *backupJob) setManifest(m serverbackup.Manifest) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.m = m
}

func (j *backupJob) manifest() serverbackup.Manifest {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.m
}

func (j *backupJob) set(p serverbackup.Progress) {
	j.mu.Lock()
	j.p = p
	j.mu.Unlock()
	if j.notify != nil {
		j.notify(p)
	}
}

func (j *backupJob) progress() serverbackup.Progress {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.p
}

// start takes the server's single backup: errBackupRunning while another
// runs, errStorageMoveRunning while a storage move starts (moveStarting) or
// blocked says one is open before its switch (R7). blocked runs under b.mu,
// the lock the start of a move takes too (beginMove): never a backup and a
// move at once. Every caller of the server passes s.moveBlocksBackup; only
// tests of the runner alone leave it out.
func (b *backupRunner) start(kind string, now time.Time, blocked ...func() bool) (*backupJob, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.job != nil {
		return nil, errBackupRunning
	}
	if b.moveStarting {
		return nil, errStorageMoveRunning
	}
	for _, f := range blocked {
		if f() {
			return nil, errStorageMoveRunning
		}
	}
	b.job = &backupJob{kind: kind, startedAt: now}
	return b.job, nil
}

// beginMove marks a storage move as starting, under b.mu: false while a
// backup runs. endMove clears the mark once the move's row is written (or
// its start failed); from then on, the row keeps the backups out.
func (b *backupRunner) beginMove() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.job != nil {
		return false
	}
	b.moveStarting = true
	return true
}

func (b *backupRunner) endMove() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.moveStarting = false
}

// finish gives the backup back, once: a later call for an older job does
// nothing.
func (b *backupRunner) finish(j *backupJob) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.job == j {
		b.job = nil
	}
}

// running is the backup being made, nil when none.
func (b *backupRunner) running() *backupJob {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.job
}

func (s *Server) backupCoreOf() backupCore { return s.backups.core.filled() }

// backupWorkDir is where the copy of the database is taken: the folder of
// the copies Orrby takes itself, which a backup leaves out.
func (s *Server) backupWorkDir() string {
	if s.dataDir != "" {
		return filepath.Join(s.dataDir, "backups")
	}
	return s.uploadDir
}

// backupProtect is how a backup is protected: with passphrase, or open
// (serverbackup.WriteOpen, the file key in the clear). Only a request that
// says so sets open; an empty passphrase without it stays a passphrase,
// which Write refuses (ErrPassphraseTooShort), never an open archive.
type backupProtect struct {
	open       bool
	passphrase string
}

// protection is the manifest's word for p (the audit's protection).
func (p backupProtect) protection() string {
	if p.open {
		return serverbackup.ProtectionNone
	}
	return serverbackup.ProtectionPassphrase
}

// runBackup writes a backup of the server to dst, protected as prot says:
// the deletes held, the database copied, then the archive. The hold is
// released whatever ends it (an error, a cancel, a panic), and the queue of
// deletes drained behind it. Every backup goes through here, and only here
// chooses Write or WriteOpen.
func (s *Server) runBackup(ctx context.Context, job *backupJob, dst io.Writer, prot backupProtect) (serverbackup.Manifest, serverbackup.End, error) {
	core := s.backupCoreOf()
	if err := s.storageServes(); err != nil {
		return serverbackup.Manifest{}, serverbackup.End{}, errBackupStorage
	}
	release, err := s.deleteHold.hold(ctx)
	if err != nil {
		return serverbackup.Manifest{}, serverbackup.End{}, err
	}
	defer func() {
		release()
		s.drainAfterBackup()
	}()
	job.set(serverbackup.Progress{Step: serverbackup.StepDatabase})
	dir := s.backupWorkDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return serverbackup.Manifest{}, serverbackup.End{}, fmt.Errorf("backup: the folder of the copy: %w", err)
	}
	copyPath, err := core.snapshot(ctx, s.db, dir)
	if errors.Is(err, serverbackup.ErrNoSpace) {
		return serverbackup.Manifest{}, serverbackup.End{}, errBackupNoSpace
	}
	if err != nil {
		return serverbackup.Manifest{}, serverbackup.End{}, fmt.Errorf("backup: copy the database: %w", err)
	}
	defer func() {
		if err := os.Remove(copyPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.logger.Warn("backup: remove the copy of the database", "path", copyPath, "error", err.Error())
		}
	}()
	var key []byte
	if s.secretKeyPath != "" {
		if key, err = os.ReadFile(s.secretKeyPath); err != nil {
			return serverbackup.Manifest{}, serverbackup.End{}, fmt.Errorf("backup: read the secret key: %w", err)
		}
	}
	src := serverbackup.Source{DatabaseCopy: copyPath, SecretKey: key, Storage: s.currentStorage(),
		OrrbyVersion: s.version, Now: s.now}
	var (
		m   serverbackup.Manifest
		end serverbackup.End
	)
	if prot.open {
		m, end, err = core.writeOpen(ctx, dst, src, job.set)
	} else {
		m, end, err = core.write(ctx, dst, prot.passphrase, src, job.set)
	}
	job.setManifest(m)
	if errors.Is(err, serverbackup.ErrPassphraseTooShort) {
		err = errPassphraseTooShort
	} else if errors.Is(err, serverbackup.ErrNoSpace) {
		err = errBackupNoSpace
	}
	return m, end, err
}

// drainAfterBackup sends the deletes held by a backup on their way, in the
// background (the hourly cleanup would take them otherwise).
func (s *Server) drainAfterBackup() {
	ctx, leave, ok := s.life.enter()
	if !ok {
		return
	}
	go func() {
		defer leave()
		s.drainBlobDeletes(ctx)
	}()
}

// backupErrorJSON is an error of the backup as the API shows it.
type backupErrorJSON struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// backupErrorOf is err as last.error and backup_alert show it: a refusal's
// code and message, or backup_failed. Never the error's text, which the log
// has.
func backupErrorOf(err error) backupErrorJSON {
	var ae *apiError
	if errors.As(err, &ae) {
		return backupErrorJSON{Code: ae.code, Message: ae.message}
	}
	return backupErrorJSON{Code: errBackupFailed.code, Message: errBackupFailed.message}
}

// backupLastJSON is the last backup written to the folder.
type backupLastJSON struct {
	Kind       string           `json:"kind"`
	At         time.Time        `json:"at"`
	OK         bool             `json:"ok"`
	Name       string           `json:"name"`
	Size       int64            `json:"size"`
	DurationMS int64            `json:"duration_ms"`
	Missing    int64            `json:"missing"`
	Error      *backupErrorJSON `json:"error"`
}

// backupAlertJSON is GET /admin/overview's backup_alert.
type backupAlertJSON struct {
	At    time.Time       `json:"at"`
	Error backupErrorJSON `json:"error"`
}

// backupAlert is the failure of the last automatic backup, nil when none.
func (s *Server) backupAlert(ctx context.Context) (*backupAlertJSON, error) {
	var a backupAlertJSON
	ok, err := s.backupSettingJSON(ctx, backupAlertKey, &a)
	if err != nil || !ok {
		return nil, err
	}
	return &a, nil
}

// backupSettingJSON reads the setting key into v: false when unset.
func (s *Server) backupSettingJSON(ctx context.Context, key string, v any) (bool, error) {
	raw, err := s.q.GetSetting(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal([]byte(raw), v); err != nil {
		return false, fmt.Errorf("setting %s: %w", key, err)
	}
	return true, nil
}

// backupScheduleOf is the saved schedule, or the default one.
func (s *Server) backupScheduleOf(ctx context.Context) (backupSchedule, error) {
	sched := defaultBackupSchedule
	if _, err := s.backupSettingJSON(ctx, backupScheduleKey, &sched); err != nil {
		return defaultBackupSchedule, err
	}
	return sched, nil
}

// backupLastOK is when the last backup to the folder succeeded (zero:
// never).
func (s *Server) backupLastOK(ctx context.Context) (time.Time, error) {
	raw, err := s.q.GetSetting(ctx, backupLastOKKey)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return time.Time{}, nil //nolint:nilerr // an unreadable date is no date: the catch-up runs
	}
	return time.Unix(n, 0), nil
}

// backupModeOf reads what a backup to the folder writes: the schedule, then
// the passphrase when it asks for one (R7). A PUT that goes to "none" in
// between saves the schedule and removes the passphrase in one
// transaction: the passphrase missing, the schedule read again says
// "none", and this backup goes without one, as that schedule says, rather
// than fail with passphrase_not_set. A passphrase still saved is used, the
// schedule saved meanwhile counting for the next backup.
func (s *Server) backupModeOf(ctx context.Context) (backupSchedule, backupProtect, error) {
	sched, err := s.backupScheduleOf(ctx)
	if err != nil {
		return sched, backupProtect{}, err
	}
	if sched.NoPassphrase {
		return sched, backupProtect{open: true}, nil
	}
	if s.testHookBackupModeRead != nil {
		s.testHookBackupModeRead()
	}
	pass, err := s.backupPassphrase(ctx)
	if errors.Is(err, errBackupPassphraseNotSet) {
		again, aerr := s.backupScheduleOf(ctx)
		if aerr != nil {
			return sched, backupProtect{}, aerr
		}
		if again.NoPassphrase {
			return again, backupProtect{open: true}, nil
		}
	}
	if err != nil {
		return sched, backupProtect{}, err
	}
	return sched, backupProtect{passphrase: pass.Reveal()}, nil
}

// backupPassphraseSaved reports whether a passphrase is saved for the
// automatic backup, from its row alone: it opens nothing, so it answers
// with the vault locked too.
func (s *Server) backupPassphraseSaved(ctx context.Context) (bool, error) {
	_, err := s.q.GetSecret(ctx, backupPassphraseName)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// backupPassphrase reads the automatic backup's passphrase:
// errBackupPassphraseNotSet, errBackupVaultLocked.
func (s *Server) backupPassphrase(ctx context.Context) (secrets.Value, error) {
	if s.secrets == nil {
		return secrets.Value{}, errBackupVaultLocked
	}
	v, err := s.secrets.Get(ctx, backupPassphraseName)
	switch {
	case errors.Is(err, secrets.ErrNotFound):
		return secrets.Value{}, errBackupPassphraseNotSet
	case errors.Is(err, secrets.ErrLocked):
		return secrets.Value{}, errBackupVaultLocked
	case err != nil:
		return secrets.Value{}, err
	}
	if v.IsZero() {
		return secrets.Value{}, errBackupPassphraseNotSet
	}
	return v, nil
}

// The problems of the backup folder (folder.problem).
const (
	backupFolderMissing     = "missing"
	backupFolderNotWritable = "not_writable"
)

// backupFolderProblem creates the folder (0700) if need be and tries a
// write in it: "" when it can be used.
func (s *Server) backupFolderProblem() string {
	if s.backupDir == "" {
		return backupFolderMissing
	}
	if err := os.MkdirAll(s.backupDir, 0o700); err != nil {
		return backupFolderMissing
	}
	if fi, err := os.Stat(s.backupDir); err != nil || !fi.IsDir() {
		return backupFolderMissing
	}
	f, err := os.CreateTemp(s.backupDir, ".orrby-write-check-*")
	if err != nil {
		return backupFolderNotWritable
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return ""
}

func (s *Server) backupFree(path string) (uint64, error) {
	if s.backups.freeOf != nil {
		return s.backups.freeOf(path)
	}
	_, free, err := statfsDisk(path)
	return free, err
}

// backupSameDisk reports whether the backup folder is on the disk of the
// data folder, by their devices (the nearest existing parent of a folder
// not yet made). False when either cannot be read.
func backupSameDisk(folder, dataDir string) bool {
	if folder == "" || dataDir == "" {
		return false
	}
	a, okA := deviceOf(folder)
	b, okB := deviceOf(dataDir)
	return okA && okB && a == b
}

func deviceOf(path string) (uint64, bool) {
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		var st syscall.Stat_t
		if err := syscall.Stat(p, &st); err == nil {
			return uint64(st.Dev), true //nolint:gosec,unconvert // a device number is not negative; its type varies by system
		}
		if p == filepath.Dir(p) {
			return 0, false
		}
	}
}

// backupNames lists the regular files of the folder.
func (s *Server) backupNames() ([]os.DirEntry, error) {
	entries, err := os.ReadDir(s.backupDir)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(entries, func(e os.DirEntry) bool { return !e.Type().IsRegular() }), nil
}

// backupToFolder writes a backup to the folder, as an automatic one (auto)
// or one started by "Run now", then removes the oldest beyond keep. The
// passphrase is the vault's. Its outcome is recorded (last, the alert of an
// automatic one, the audit log) whatever it is, and returned.
func (s *Server) backupToFolder(ctx context.Context, job *backupJob, auto bool) error {
	start := s.now()
	name, size, end, prot, err := s.writeToFolder(ctx, job)
	last := backupLastJSON{Kind: backupKindFolder, At: start.UTC(), OK: err == nil, Name: name, Size: size,
		DurationMS: s.now().Sub(start).Milliseconds(), Missing: end.MissingCount}
	mode := "now"
	if auto {
		mode = "auto"
	}
	details := map[string]any{"mode": mode, "objects": end.Objects, "bytes": size, "missing": end.MissingCount}
	if name != "" {
		details["name"] = name
	}
	if prot != "" {
		details["protection"] = prot
	}
	// Stopped because Orrby stops: not a failure to warn about.
	stopped := err != nil && (ctx.Err() != nil || errors.Is(err, context.Canceled))
	if err != nil {
		e := backupErrorOf(err)
		last.Error = &e
		details["reason"] = e.Code
		if stopped {
			s.logger.InfoContext(ctx, "backup of the server to its folder stopped: Orrby is stopping",
				slog.String("mode", mode))
		} else {
			s.logger.WarnContext(ctx, "backup of the server to its folder failed",
				slog.String("mode", mode), slog.String("code", e.Code), slog.String("error", err.Error()))
		}
	} else {
		s.logger.InfoContext(ctx, "backup of the server written to its folder", slog.String("name", name),
			slog.Int64("bytes", size), slog.Int64("objects", end.Objects), slog.Int64("missing", end.MissingCount))
		if end.MissingCount > 0 {
			s.logger.WarnContext(ctx, "backup of the server: objects the database names are missing from the storage",
				slog.Int64("missing", end.MissingCount))
		}
	}
	// Recorded even when the backup was stopped by a shutdown.
	rctx := context.WithoutCancel(ctx)
	if rerr := s.recordFolderBackup(rctx, last, auto, stopped, details); rerr != nil {
		s.logger.ErrorContext(rctx, "backup: record its outcome", slog.String("error", rerr.Error()))
	}
	return err
}

// recordFolderBackup saves last, the date of a success, the alert
// (backupAlertAfter) and the audit line, in one transaction.
func (s *Server) recordFolderBackup(ctx context.Context, last backupLastJSON, auto, stopped bool, details map[string]any) error {
	raw, err := json.Marshal(last)
	if err != nil {
		return err
	}
	return s.withTx(ctx, func(q *store.Queries) error {
		if err := q.SetSetting(ctx, store.SetSettingParams{Key: backupLastKey, Value: string(raw)}); err != nil {
			return err
		}
		if last.OK {
			if err := q.SetSetting(ctx, store.SetSettingParams{Key: backupLastOKKey, Value: strconv.FormatInt(last.At.Unix(), 10)}); err != nil {
				return err
			}
		}
		// Read in the transaction: a schedule turned off while this backup
		// ran (which cleared the alert) gets no new alert.
		enabled := false
		if raw, err := q.GetSetting(ctx, backupScheduleKey); err == nil {
			var sched backupSchedule
			enabled = json.Unmarshal([]byte(raw), &sched) == nil && sched.Enabled
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		switch backupAlertAfter(last.OK, auto, stopped, enabled) {
		case backupAlertClear:
			if _, err := q.DeleteSetting(ctx, backupAlertKey); err != nil {
				return err
			}
		case backupAlertSet:
			alert, err := json.Marshal(backupAlertJSON{At: last.At, Error: *last.Error})
			if err != nil {
				return err
			}
			if err := q.SetSetting(ctx, store.SetSettingParams{Key: backupAlertKey, Value: string(alert)}); err != nil {
				return err
			}
		}
		return audit.Record(ctx, q, audit.Event{At: s.now(), Action: audit.BackupFolder, Details: details})
	})
}

// writeToFolder checks the folder and its free space, writes the archive
// as <name>.tmp (0600), renames it, then rotates. Nothing is removed unless
// the new backup is in place. The schedule is read once, before the
// passphrase (R7): a schedule saved meanwhile counts for the next backup.
// prot is the protection written ("" when it failed before choosing one).
func (s *Server) writeToFolder(ctx context.Context, job *backupJob) (name string, size int64, end serverbackup.End, prot string, err error) {
	core := s.backupCoreOf()
	sched, p, err := s.backupModeOf(ctx)
	if err != nil {
		return "", 0, end, "", err
	}
	prot = p.protection()
	if s.backupFolderProblem() != "" {
		return "", 0, end, prot, errBackupFolderUnusable
	}
	s.removeBackupLeftovers(core)
	est, err := core.estimate(ctx, s.db)
	if err != nil {
		return "", 0, end, prot, fmt.Errorf("backup: estimate: %w", err)
	}
	free, err := s.backupFree(s.backupDir)
	if err != nil {
		return "", 0, end, prot, fmt.Errorf("backup: free space of the folder: %w", err)
	}
	// The copy of the database stays next to the archive until the end
	// when both are on one disk.
	if !backupSpaceOK(free, est, backupSameDisk(s.backupDir, s.backupWorkDir())) {
		return "", 0, end, prot, errBackupNoSpace
	}
	name = core.fileName(s.now())
	final := filepath.Join(s.backupDir, name)
	tmp := final + backupTmpSuffix
	size, end, err = s.writeBackupFile(ctx, job, tmp, p)
	if err != nil {
		return "", 0, end, prot, err
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return "", 0, end, prot, fmt.Errorf("backup: rename: %w", err)
	}
	syncDir(s.backupDir)
	s.rotateBackups(core, sched.Keep, name)
	return name, size, end, prot, nil
}

// writeBackupFile writes the backup to path, a new file (0600), and syncs
// it; on any error the file is removed.
func (s *Server) writeBackupFile(ctx context.Context, job *backupJob, path string, prot backupProtect) (size int64, end serverbackup.End, err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: the backup folder's own name, or the command's checked path
	if err != nil {
		return 0, end, fmt.Errorf("backup: create the file: %w", err)
	}
	done := false
	defer func() {
		if !done {
			_ = f.Close()
			_ = os.Remove(path)
		}
	}()
	cw := &backupCounter{w: f}
	_, end, err = s.runBackup(ctx, job, cw, prot)
	if err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = f.Close()
		done = true
		if err != nil {
			_ = os.Remove(path)
		}
	}
	if err != nil {
		if errors.Is(err, syscall.ENOSPC) {
			err = errBackupNoSpace
		}
		return 0, end, err
	}
	return cw.n, end, nil
}

// backupCounter counts what it writes.
type backupCounter struct {
	w io.Writer
	n int64
}

func (c *backupCounter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// removeBackupLeftovers removes the half-written backups of the folder
// (backupLeftover): only one runs at a time, so any is a past one's.
func (s *Server) removeBackupLeftovers(core backupCore) {
	entries, err := s.backupNames()
	if err != nil {
		return
	}
	for _, e := range entries {
		if backupLeftover(e.Name(), core.parseName) {
			if err := os.Remove(filepath.Join(s.backupDir, e.Name())); err != nil {
				s.logger.Warn("backup: remove a half-written backup", "name", e.Name(), "error", err.Error())
			}
		}
	}
}

// rotateBackups removes the oldest backups beyond keep, never name, and
// only names serverbackup.ParseName recognizes.
func (s *Server) rotateBackups(core backupCore, keep int, name string) {
	entries, err := s.backupNames()
	if err != nil {
		s.logger.Warn("backup: list the folder to remove the oldest", "error", err.Error())
		return
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	for _, old := range core.toRemove(names, keep, name) {
		// The rule again, whatever ToRemove answered.
		if old == name || !backupArchiveName(old, core.parseName) || !slices.Contains(names, old) {
			continue
		}
		if err := os.Remove(filepath.Join(s.backupDir, old)); err != nil {
			s.logger.Warn("backup: remove an old backup", "name", old, "error", err.Error())
			continue
		}
		s.logger.Info("backup: removed an old backup", "name", old)
	}
}

// syncDir makes a rename in dir durable; a failure only loses durability.
func syncDir(dir string) {
	d, err := os.Open(dir) //nolint:gosec // G304: the backup folder
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

// BackupToFile writes a backup of the server to path for `orrby backup
// --out` (the control socket): an absolute path of a file that does not
// exist yet, in a folder that does; written as path.tmp (0600), then put in
// place without replacing anything. progress gets each step. Errors:
// ErrBackupPath, ErrBackupRunning, ErrBackupNoSpace, ErrBackupStorage, and
// the passphrase's (too short).
func (s *Server) BackupToFile(ctx context.Context, path, passphrase string, progress func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
	if err := exportPassphraseError(passphrase); err != nil {
		return serverbackup.Manifest{}, serverbackup.End{}, ErrBackupPassphrase
	}
	return s.backupToFile(ctx, path, backupProtect{passphrase: passphrase}, progress)
}

// BackupToFileOpen is BackupToFile without a passphrase, for `orrby backup
// --out <file> --no-passphrase`: the archive's file key is in its header,
// and anyone who has the file reads it. A function of its own rather than
// a flag: an empty passphrase never becomes "without" by mistake.
func (s *Server) BackupToFileOpen(ctx context.Context, path string, progress func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
	return s.backupToFile(ctx, path, backupProtect{open: true}, progress)
}

// backupToFile is BackupToFile and BackupToFileOpen, once the protection is
// known.
func (s *Server) backupToFile(ctx context.Context, path string, prot backupProtect, progress func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return serverbackup.Manifest{}, serverbackup.End{}, errBackupPath
	}
	if fi, err := os.Stat(filepath.Dir(path)); err != nil || !fi.IsDir() {
		return serverbackup.Manifest{}, serverbackup.End{}, errBackupPath
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return serverbackup.Manifest{}, serverbackup.End{}, errBackupPath
	}
	// Never removed here: it is not known to be ours.
	if _, err := os.Lstat(path + backupTmpSuffix); !errors.Is(err, os.ErrNotExist) {
		return serverbackup.Manifest{}, serverbackup.End{}, &BackupTmpLeftError{Tmp: path + backupTmpSuffix, Out: path}
	}
	job, err := s.backups.start(backupKindCommand, s.now(), s.moveBlocksBackup)
	if err != nil {
		return serverbackup.Manifest{}, serverbackup.End{}, err
	}
	defer s.backups.finish(job)
	job.notify = progress
	tmp := path + backupTmpSuffix
	size, end, err := s.writeBackupFile(ctx, job, tmp, prot)
	m := job.manifest()
	if err == nil {
		// A link never replaces a file that appeared meanwhile.
		if err = os.Link(tmp, path); err != nil {
			if errors.Is(err, os.ErrExist) {
				err = errBackupPath
			} else if _, serr := os.Lstat(path); errors.Is(serr, os.ErrNotExist) {
				err = os.Rename(tmp, path)
			}
		}
		_ = os.Remove(tmp)
		if err == nil {
			syncDir(filepath.Dir(path))
		}
	}
	details := map[string]any{"mode": "command", "objects": end.Objects, "bytes": size, "missing": end.MissingCount,
		"protection": prot.protection()}
	if err != nil {
		details["reason"] = backupErrorOf(err).Code
	}
	actx := context.WithoutCancel(ctx)
	if aerr := s.withTx(actx, func(q *store.Queries) error {
		return audit.Record(actx, q, audit.Event{At: s.now(), Action: audit.BackupDownload, Details: details})
	}); aerr != nil {
		s.logger.Error("audit: write", "error", aerr.Error())
	}
	return m, end, err
}
