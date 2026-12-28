package api

// Administration > Backup (issue #23): the state of the backup of the
// server, its download, the automatic backup's settings, "Run now", and the
// files of the backup folder. Administrators only (the /admin router); the
// writes and the download of a file of the folder ask a recent
// confirmation.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/serverzone"
)

const (
	// backupArchivesMax bounds the files GET /admin/backup lists.
	backupArchivesMax = 100
	// backupWriteWait bounds each write of a download: a client that stops
	// reading lets the backup go after it.
	backupWriteWait = 5 * time.Minute
	// backupLoopTick is how often the automatic backup looks at the clock.
	backupLoopTick = 30 * time.Second
	// backupMoveDelay is how long the automatic backup waits when a
	// storage move keeps it from starting.
	backupMoveDelay = time.Hour
)

func (s *Server) adminBackupRoutes(r chi.Router) {
	r.Get("/backup", s.adminBackupState)
	r.Post("/backup", s.adminBackupDownload)
	r.Put("/backup/schedule", s.adminBackupSchedule)
	r.Post("/backup/run", s.adminBackupRun)
	r.Get("/backup/archives/{name}", s.adminBackupArchive)
	r.Put("/backup/offsite", s.adminOffsiteSave)
	r.Post("/backup/offsite/run", s.adminOffsiteRun)
}

// backupRunningJSON is the backup being made.
type backupRunningJSON struct {
	Kind      string    `json:"kind"`
	StartedAt time.Time `json:"started_at"`
	serverbackup.Progress
}

// backupScheduleJSON is the schedule as GET shows it.
type backupScheduleJSON struct {
	backupSchedule
	// TimeZone is the server's zone the time is read in, as the screens
	// show it (backupZoneLabel).
	TimeZone string `json:"time_zone"`
	// NextAt is the next automatic backup, in UTC; null when there is
	// none (backupPlannedAt).
	NextAt        *time.Time `json:"next_at"`
	PassphraseSet bool       `json:"passphrase_set"`
}

// backupFolderJSON is the backup folder.
type backupFolderJSON struct {
	Path           string `json:"path"`
	SameDiskAsData bool   `json:"same_disk_as_data"`
	FreeBytes      int64  `json:"free_bytes"`
	Problem        string `json:"problem"`
}

// backupArchiveJSON is a file of the folder.
type backupArchiveJSON struct {
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
	// Protection is read from the file's age header (R9): "passphrase",
	// "none", or "unknown" when the header cannot be read.
	Protection string `json:"protection"`
}

// backupStateJSON is GET /admin/backup.
type backupStateJSON struct {
	Estimate serverbackup.Estimate `json:"estimate"`
	Running  *backupRunningJSON    `json:"running"`
	Schedule backupScheduleJSON    `json:"schedule"`
	Folder   backupFolderJSON      `json:"folder"`
	Last     *backupLastJSON       `json:"last"`
	Archives []backupArchiveJSON   `json:"archives"`
	// Offsite is the off-site copy (issue #54).
	Offsite offsiteStateJSON `json:"offsite"`
}

// backupScheduleRequest is PUT /admin/backup/schedule's body.
type backupScheduleRequest struct {
	Enabled    bool    `json:"enabled"`
	Frequency  string  `json:"frequency"`
	Weekday    int     `json:"weekday"`
	Time       string  `json:"time"`
	Keep       int     `json:"keep"`
	Passphrase *string `json:"passphrase,omitempty"`
	// NoPassphrase: the automatic backup without a passphrase (R6).
	NoPassphrase bool `json:"no_passphrase"`
}

// backupState reads everything GET /admin/backup shows, in the server's
// time zone in effect.
func (s *Server) backupState(ctx context.Context) (backupStateJSON, error) {
	return s.backupStateIn(ctx, serverzone.Current())
}

// backupZoneLabel is the zone loc as the screens show it at now. The
// machine's own zone, which Go calls "Local" (time.Local, or the zone read
// from /etc/localtime), shows the machine's label: its name when known,
// else "CET (UTC+01:00)".
func backupZoneLabel(loc *time.Location, now time.Time) string {
	return backupZoneLabelOn(loc, now, serverzone.ThisMachine(now))
}

// backupZoneLabelOn is backupZoneLabel on the machine m.
func backupZoneLabelOn(loc *time.Location, now time.Time, m serverzone.Machine) string {
	if loc == time.Local || loc == m.Loc {
		return m.Label
	}
	return serverzone.LabelOf(loc.String(), now.In(loc))
}

// backupStateIn is backupState with the schedule's time zone and next
// start read in the zone loc.
func (s *Server) backupStateIn(ctx context.Context, loc *time.Location) (backupStateJSON, error) {
	core := s.backupCoreOf()
	var out backupStateJSON
	est, err := core.estimate(ctx, s.db)
	if err != nil {
		return out, err
	}
	out.Estimate = est
	if j := s.backups.running(); j != nil {
		out.Running = &backupRunningJSON{Kind: j.kind, StartedAt: j.startedAt.UTC(), Progress: j.progress()}
	}
	sched, err := s.backupScheduleOf(ctx)
	if err != nil {
		return out, err
	}
	now := s.now()
	out.Schedule = backupScheduleJSON{backupSchedule: sched, TimeZone: backupZoneLabel(loc, now),
		NextAt: backupPlannedAt(sched, s.backups.plan.Load(), now, loc)}
	if _, err := s.backupPassphrase(ctx); err == nil {
		out.Schedule.PassphraseSet = true
	} else if !errors.Is(err, errBackupPassphraseNotSet) && !errors.Is(err, errBackupVaultLocked) {
		return out, err
	}
	out.Folder = backupFolderJSON{Path: s.backupDir, Problem: s.backupFolderProblem(),
		SameDiskAsData: backupSameDisk(s.backupDir, s.dataDir)}
	if out.Folder.Problem != backupFolderMissing {
		if free, err := s.backupFree(s.backupDir); err == nil {
			out.Folder.FreeBytes = clampInt64(free)
		}
	}
	var last backupLastJSON
	if ok, err := s.backupSettingJSON(ctx, backupLastKey, &last); err != nil {
		return out, err
	} else if ok {
		out.Last = &last
	}
	out.Archives = s.backupArchives(core)
	if out.Offsite, err = s.offsiteState(ctx); err != nil {
		return out, err
	}
	return out, nil
}

// backupArchives lists the folder's archives (folderArchiveTime: the
// backups the automatic backup made, and any other name in .orrby),
// newest first.
func (s *Server) backupArchives(core backupCore) []backupArchiveJSON {
	out := []backupArchiveJSON{}
	entries, err := s.backupNames()
	if err != nil {
		return out
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		at, ok := folderArchiveTime(e.Name(), info.ModTime(), core.parseName)
		if !ok {
			continue
		}
		out = append(out, backupArchiveJSON{Name: e.Name(), Size: info.Size(), CreatedAt: at.UTC()})
	}
	slices.SortFunc(out, func(a, b backupArchiveJSON) int { return b.CreatedAt.Compare(a.CreatedAt) })
	if len(out) > backupArchivesMax {
		out = out[:backupArchivesMax]
	}
	for i := range out {
		out[i].Protection = archiveProtection(filepath.Join(s.backupDir, out[i].Name))
	}
	return out
}

// backupProtectionUnknown is the protection of a file whose header cannot
// be read.
const backupProtectionUnknown = "unknown"

// archiveProtection reads the protection of the archive at path from its
// age header (serverbackup.Protection: at most 4 KiB, no key derived).
func archiveProtection(path string) string {
	f, _, err := openArchiveFile(path)
	if err != nil {
		return backupProtectionUnknown
	}
	defer func() { _ = f.Close() }()
	p, err := serverbackup.Protection(f)
	if err != nil {
		return backupProtectionUnknown
	}
	return p
}

// readBackupDownloadForm reads POST /admin/backup's body, a form or JSON:
// passphrase, and no_passphrase ("1" or "true" in a form, true in JSON).
// Both together: 400 bad_request. Only no_passphrase makes an open archive;
// an empty passphrase without it is a passphrase, refused later as too
// short. False once it answered. Never readExportPassphrase: the personal
// export does not take no_passphrase.
func readBackupDownloadForm(w http.ResponseWriter, r *http.Request) (backupProtect, bool) {
	var p backupProtect
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt == "application/x-www-form-urlencoded" {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		if err := r.ParseForm(); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "The request body is not a valid form.")
			return p, false
		}
		p.passphrase = r.PostForm.Get("passphrase")
		open := r.PostForm.Get("no_passphrase")
		r.PostForm, r.Form = nil, nil
		switch open {
		case "", "0", "false":
		case "1", "true":
			p.open = true
		default:
			writeError(w, http.StatusBadRequest, "bad_request", "no_passphrase is 1 or absent.")
			return backupProtect{}, false
		}
	} else {
		var req struct {
			Passphrase   json.RawMessage `json:"passphrase"`
			NoPassphrase bool            `json:"no_passphrase"`
		}
		if !decodeJSON(w, r, &req) {
			return p, false
		}
		p.open = req.NoPassphrase
		if len(req.Passphrase) > 0 {
			if !utf8.Valid(req.Passphrase) {
				// Passed on as sent, to be refused (exportPassphraseError).
				p.passphrase = string(req.Passphrase)
			} else {
				var v *string
				if err := json.Unmarshal(req.Passphrase, &v); err != nil {
					writeError(w, http.StatusBadRequest, "bad_request", "The request body is not valid JSON for this endpoint.")
					return backupProtect{}, false
				}
				if v != nil {
					p.passphrase = *v
				}
			}
		}
	}
	if p.open && p.passphrase != "" {
		writeError(w, http.StatusBadRequest, "bad_request", "Send a passphrase or no_passphrase, not both.")
		return backupProtect{}, false
	}
	return p, true
}

// GET /admin/backup. ?zone=, "machine" or a zone name as the setting
// takes it (serverzone.Resolve), shows time_zone and next_at as they would
// be were the server's zone set to it now, for the confirmation of a
// change of zone; nothing is saved, the loop's timer is not touched. Any
// other value, "" included, is 422 validation on fields.zone.
func (s *Server) adminBackupState(w http.ResponseWriter, r *http.Request) {
	loc := serverzone.Current()
	if q := r.URL.Query(); q.Has("zone") {
		var err error
		if loc, err = serverzone.Resolve(q.Get("zone"), serverzone.ThisMachine(s.now())); err != nil {
			writeValidation(w, "This time zone is not one Orrby accepts.", map[string]string{"zone": "invalid"})
			return
		}
	}
	out, err := s.backupStateIn(r.Context(), loc)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// firstByteWriter sets the download's headers at its first byte, and
// pushes each write's deadline: before it, an error is still answered in
// JSON.
type firstByteWriter struct {
	w       http.ResponseWriter
	rc      *http.ResponseController
	name    string
	started bool
	n       int64
}

func (f *firstByteWriter) Write(p []byte) (int, error) {
	if !f.started {
		f.started = true
		h := f.w.Header()
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", contentDisposition(f.name))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "sandbox")
		h.Set("Cache-Control", "no-store")
		f.w.WriteHeader(http.StatusOK)
	}
	_ = f.rc.SetWriteDeadline(time.Now().Add(backupWriteWait))
	n, err := f.w.Write(p)
	f.n += int64(n)
	return n, err
}

// POST /admin/backup: the archive, written while it is sent. The
// passphrase comes in the body (a form, or JSON), never in the address.
func (s *Server) adminBackupDownload(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("passphrase") {
		writeError(w, http.StatusBadRequest, "bad_request", "Send the passphrase in the body, never in the address.")
		return
	}
	prot, ok := readBackupDownloadForm(w, r)
	if !ok {
		return
	}
	if !prot.open {
		if err := exportPassphraseError(prot.passphrase); err != nil {
			s.writeTxError(w, r, err)
			return
		}
	}
	ctx := r.Context()
	job, err := s.backups.start(backupKindDownload, s.now(), s.moveBlocksBackup)
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	defer s.backups.finish(job)
	if err := s.downloadSpace(ctx); err != nil {
		s.writeTxError(w, r, err)
		return
	}
	fw := &firstByteWriter{w: w, rc: http.NewResponseController(w), name: s.backupCoreOf().fileName(s.now())}
	_, end, err := s.runBackup(ctx, job, fw, prot)
	if err == nil {
		s.auditBackupDownload(r, end, fw.n, prot, "")
		return
	}
	if !fw.started {
		if ctx.Err() != nil {
			return
		}
		var ae *apiError
		if errors.As(err, &ae) {
			s.writeTxError(w, r, err)
			return
		}
		s.internalError(w, r, err)
		return
	}
	reason := exportFailed
	if ctx.Err() != nil {
		reason = exportCancelled
		s.logger.InfoContext(ctx, "backup download stopped: the connection is gone")
	} else {
		s.logger.WarnContext(ctx, "backup download stopped", slog.String("error", err.Error()))
	}
	s.auditBackupDownload(r, end, fw.n, prot, reason)
	panic(http.ErrAbortHandler)
}

// downloadSpace is errBackupNoSpace when the disk of the copy of the
// database cannot hold it (backupDownloadSpaceNeeded): the archive itself
// goes to the browser.
func (s *Server) downloadSpace(ctx context.Context) error {
	est, err := s.backupCoreOf().estimate(ctx, s.db)
	if err != nil {
		return fmt.Errorf("backup: estimate: %w", err)
	}
	dir := s.backupWorkDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("backup: the folder of the copy: %w", err)
	}
	free, err := s.backupFree(dir)
	if err != nil {
		return fmt.Errorf("backup: free space of %s: %w", dir, err)
	}
	if free < backupDownloadSpaceNeeded(est) {
		return errBackupNoSpace
	}
	return nil
}

// auditBackupDownload writes the line of a backup sent (reason "" when
// whole), even when the session ended meanwhile.
func (s *Server) auditBackupDownload(r *http.Request, end serverbackup.End, size int64, prot backupProtect, reason string) {
	details := map[string]any{"mode": "browser", "objects": end.Objects, "bytes": size, "missing": end.MissingCount,
		"protection": prot.protection()}
	if reason != "" {
		details["reason"] = reason
	}
	s.auditAloneAll(r, []audit.Event{{Action: audit.BackupDownload, Details: details}})
}

// PUT /admin/backup/schedule
func (s *Server) adminBackupSchedule(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req backupScheduleRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	sched := backupSchedule{Enabled: req.Enabled, Frequency: req.Frequency, Weekday: req.Weekday, Time: req.Time, Keep: req.Keep,
		NoPassphrase: req.NoPassphrase}
	if err := validateBackupSchedule(sched); err != nil {
		s.writeTxError(w, r, err)
		return
	}
	newPass := req.Passphrase != nil && *req.Passphrase != ""
	if req.NoPassphrase && newPass {
		s.writeTxError(w, r, errBackupPassphraseAndNone)
		return
	}
	if newPass {
		if err := exportPassphraseError(*req.Passphrase); err != nil {
			s.writeTxError(w, r, err)
			return
		}
	}
	old, err := s.backupScheduleOf(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	passSet, locked := false, false
	switch _, err := s.backupPassphrase(ctx); {
	case err == nil:
		passSet = true
	case errors.Is(err, errBackupPassphraseNotSet):
	case errors.Is(err, errBackupVaultLocked):
		locked = true
	default:
		s.internalError(w, r, err)
		return
	}
	// The vault locked, whether a passphrase is saved is still known without
	// opening it: the row is there or not. With none, going to "none"
	// removes nothing, and works (the contract's gap 3).
	saved := passSet
	if locked {
		if saved, err = s.backupPassphraseSaved(ctx); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	removePass, perr := backupSchedulePlan(old, req, passSet)
	switch {
	case locked && (newPass || (removePass && saved) || (sched.Enabled && !req.NoPassphrase)):
		// Nothing can be read, saved or removed: nothing changes.
		s.writeTxError(w, r, errBackupVaultLocked)
		return
	case perr != nil:
		s.writeTxError(w, r, perr)
		return
	}
	if sched.Enabled && s.backupFolderProblem() != "" {
		s.writeTxError(w, r, errBackupFolderUnusable)
		return
	}
	if newPass {
		if err := s.secrets.Put(ctx, backupPassphraseName, secrets.NewValue(*req.Passphrase)); err != nil {
			if errors.Is(err, secrets.ErrLocked) {
				s.writeTxError(w, r, errBackupVaultLocked)
				return
			}
			s.internalError(w, r, err)
			return
		}
	}
	if err := s.saveBackupSchedule(r, sched, newPass, removePass); err != nil {
		s.internalError(w, r, err)
		return
	}
	out, err := s.backupState(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// saveBackupSchedule writes the schedule and its audit line in one
// transaction; removePass removes the saved passphrase in it too (R6).
func (s *Server) saveBackupSchedule(r *http.Request, sched backupSchedule, passChanged, removePass bool) error {
	raw, err := jsonString(sched)
	if err != nil {
		return err
	}
	details := map[string]any{
		"enabled": sched.Enabled, "frequency": sched.Frequency, "weekday": sched.Weekday,
		"time": sched.Time, "keep": sched.Keep, "passphrase_changed": passChanged,
		"no_passphrase": sched.NoPassphrase, "passphrase_removed": false,
	}
	ctx := r.Context()
	return s.withTx(ctx, func(q *store.Queries) error {
		if err := q.SetSetting(ctx, store.SetSettingParams{Key: backupScheduleKey, Value: raw}); err != nil {
			return err
		}
		if removePass {
			n, err := q.DeleteSecret(ctx, backupPassphraseName)
			if err != nil {
				return err
			}
			details["passphrase_removed"] = n > 0
		}
		// Turned off: the failure of an automatic backup no longer calls
		// for anything (backupAlertAfter).
		if !sched.Enabled {
			if _, err := q.DeleteSetting(ctx, backupAlertKey); err != nil {
				return err
			}
		}
		return s.audit(ctx, q, r, audit.Event{Action: audit.BackupSchedule, Details: details})
	})
}

// POST /admin/backup/run: a backup to the folder now, in the background;
// 202 with the state.
func (s *Server) adminBackupRun(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.backups.running() != nil {
		s.writeTxError(w, r, errBackupRunning)
		return
	}
	sched, err := s.backupScheduleOf(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// Without a passphrase, the vault is not read (it may be locked).
	if !sched.NoPassphrase {
		if _, err := s.backupPassphrase(ctx); err != nil {
			if errors.Is(err, errBackupVaultLocked) {
				err = errBackupPassphraseNotSet
			}
			s.writeTxError(w, r, err)
			return
		}
	}
	if s.backupFolderProblem() != "" {
		s.writeTxError(w, r, errBackupFolderUnusable)
		return
	}
	if err := s.startFolderBackup(false); err != nil {
		s.writeTxError(w, r, err)
		return
	}
	out, err := s.backupState(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, out)
}

// errServerClosing: the server is stopping, nothing new starts.
var errServerClosing = &apiError{status: http.StatusServiceUnavailable, code: "unavailable", message: "Orrby is stopping."}

// startFolderBackup starts a backup to the folder in the background:
// errBackupRunning when one is already running, errStorageMoveRunning
// during a storage move before its switch, errServerClosing when the
// server is closing.
func (s *Server) startFolderBackup(auto bool) error {
	job, err := s.backups.start(backupKindFolder, s.now(), s.moveBlocksBackup)
	if err != nil {
		return err
	}
	ctx, leave, ok := s.life.enter()
	if !ok {
		s.backups.finish(job)
		return errServerClosing
	}
	go func() {
		defer leave()
		defer s.backups.finish(job) // also on a panic; finish is once
		err := s.backupToFolder(ctx, job, auto)
		s.backups.finish(job)
		// Once the backup gave its place back: an off-site copy never
		// starts while one runs.
		if err == nil {
			s.askOffsite(ctx, offsiteAfterBackup)
		}
	}()
	return nil
}

// GET /admin/backup/archives/{name}: a file of the backup folder.
func (s *Server) adminBackupArchive(w http.ResponseWriter, r *http.Request) {
	// A GET carries the session's cookie even from a link on another site
	// (SameSite=Lax): such a link never starts reading an archive.
	if !backupArchiveFetchAllowed(r.Header.Get("Sec-Fetch-Site")) {
		writeError(w, http.StatusForbidden, "cross_site",
			"A backup is only downloaded from Orrby's own pages, not from a link on another site.")
		return
	}
	sess := currentSession(r)
	if sess == nil || !s.recentlyConfirmed(w, r, sess) {
		return
	}
	core := s.backupCoreOf()
	name := chi.URLParam(r, "name")
	if !folderArchiveName(name, core.parseName) || s.backupDir == "" {
		writeError(w, http.StatusNotFound, "not_found", "No such backup.")
		return
	}
	path := filepath.Join(s.backupDir, name)
	// Never blocks on a named pipe; a regular file only (openArchiveFile).
	f, info, err := openArchiveFile(path)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "No such backup.")
		return
	}
	defer func() { _ = f.Close() }()
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", contentDisposition(name))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "no-store")
	s.auditAloneAll(r, []audit.Event{{Action: audit.BackupArchiveDownload,
		Details: map[string]any{"name": name, "bytes": info.Size()}}})
	http.ServeContent(w, r, "", info.ModTime(), f)
}

// ServerBackupLoop runs the automatic backup until ctx ends (the
// scheduler): at its time, and soon after the start when the last
// successful one is older than a period (backupCatchUp).
func (s *Server) ServerBackupLoop(ctx context.Context) {
	tick := s.backups.loopTick
	if tick <= 0 {
		tick = backupLoopTick
	}
	start := s.now()
	timer := s.backupLoopStart(ctx, start)
	// A copy the last run left failed or stopped starts again soon.
	s.offsiteCatchUp(ctx, start)
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.backupLoopStep(ctx, &timer)
	}
}

// backupLoopStart is the automatic backup's timer at the loop's start, in
// the server's time zone (serverzone.Current, never time.Local).
func (s *Server) backupLoopStart(ctx context.Context, start time.Time) backupTimer {
	sched, err := s.backupScheduleOf(ctx)
	if err != nil && ctx.Err() == nil {
		s.logger.ErrorContext(ctx, "automatic backup: read its settings", slog.String("error", err.Error()))
	}
	lastOK, err := s.backupLastOK(ctx)
	if err != nil && ctx.Err() == nil {
		s.logger.ErrorContext(ctx, "automatic backup: read the last one", slog.String("error", err.Error()))
	}
	t := newBackupTimer(sched, lastOK, start, serverzone.Current())
	s.publishBackupPlan(t)
	return t
}

// publishBackupPlan keeps a copy of the loop's timer t for GET's next_at.
func (s *Server) publishBackupPlan(t backupTimer) {
	s.backups.plan.Store(&t)
}

// backupLoopStep is one look at the clock of the automatic backup's loop:
// the schedule and the server's zone read again (a change of either moves
// the next start, backupTimer.due), and the backup started when due.
func (s *Server) backupLoopStep(ctx context.Context, timer *backupTimer) {
	defer func() { s.publishBackupPlan(*timer) }()
	// The off-site copy: an ask kept while something ran, the catch-up,
	// the hourly retry after a failure (offsiteDue).
	s.askOffsite(ctx, "")
	cur, err := s.backupScheduleOf(ctx)
	if err != nil {
		return
	}
	now, loc := s.now(), serverzone.Current()
	if !timer.due(cur, now, loc) {
		return
	}
	// Another backup running: tried again at the next tick. A storage
	// move before its switch: an hour later (R7).
	switch err := s.startFolderBackup(true); {
	case err == nil:
		timer.started(now, loc)
	case errors.Is(err, errStorageMoveRunning):
		timer.next = now.Add(backupMoveDelay)
		s.logger.WarnContext(ctx, "automatic backup: a storage move is running, tried again in an hour",
			slog.Time("next", timer.next.In(loc)))
	}
}

// jsonString is v as JSON text.
func jsonString(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

var _ io.Writer = (*firstByteWriter)(nil)
