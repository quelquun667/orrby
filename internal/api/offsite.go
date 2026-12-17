package api

// The off-site copy of the server's backups (issue #54): the archives of
// the backup folder go to an S3 bucket, which keeps the newest (keep).
// One copy at a time (offsiteRunner, its own lock); never started while a
// backup runs, but a backup may start while a copy runs: the copy opens
// each file just before sending it, and skips one the rotation removed.
//
// What a copy may remove is narrow: only names of the bucket that
// serverbackup.ParseName takes, that the listing of this copy saw directly
// under the prefix, outside the plan's target, and only once the newest
// archive of the folder is in the bucket.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// The settings and the vault's names of the off-site copy.
const (
	offsiteKey       = "backup.offsite"
	offsiteLastKey   = "backup.offsite.last"
	offsiteAlertKey  = "backup.offsite.alert"
	offsiteBucketKey = "backup.offsite.bucket"
	//nolint:gosec // G101: the names of secrets in the vault, not credentials
	offsiteAccessKeyName = "backup.offsite.access_key"
	//nolint:gosec // G101: same
	offsiteSecretKeyName = "backup.offsite.secret_key"
	// offsiteKeysForName is where the keys were confirmed (offsiteKeysFor).
	offsiteKeysForName = "backup.offsite.keys_for"
	// offsiteVaultPrefix holds the three names above.
	offsiteVaultPrefix = "backup.offsite."
	// offsiteBucketMax bounds the archives of the bucket GET shows.
	offsiteBucketMax = 400
)

// offsiteListTimeout bounds each listing of the bucket by a copy; tests
// shorten it.
var offsiteListTimeout = 5 * time.Minute

// listOffsite lists the bucket within offsiteListTimeout.
func listOffsite(ctx context.Context, bucket offsiteBucket) ([]storage.ArchiveObject, error) {
	ctx, cancel := context.WithTimeout(ctx, offsiteListTimeout)
	defer cancel()
	objs, _, err := bucket.List(ctx, 0)
	return objs, err
}

// offsiteBucket is the bucket of the copies (storage.S3Archives); tests
// hand their own.
type offsiteBucket interface {
	List(ctx context.Context, limit int) ([]storage.ArchiveObject, bool, error)
	Put(ctx context.Context, name string, f *os.File, size int64, sent func(n int64)) error
	Remove(ctx context.Context, name string) error
	AbortUploads(ctx context.Context, name string) error
}

// offsiteRunner runs one copy at a time.
type offsiteRunner struct {
	// open makes the bucket of a config; nil is storage.NewS3Archives.
	open func(cfg storage.S3Config) (offsiteBucket, error)

	// putMu holds a whole PUT /admin/backup/offsite: two PUTs never mix
	// one's place with the other's keys.
	putMu sync.Mutex

	mu  sync.Mutex
	job *offsiteJob
	// pending is the trigger of a copy asked while a backup or a copy ran.
	pending string
	// written is the archive the last backup to the folder wrote, kept in
	// the target of the next copy (serverbackup.PlanOffsiteWith).
	written string
	// catchUpAt is when a copy that the last run of Orrby left failed or
	// stopped starts again (zero: none, or done).
	catchUpAt time.Time
}

// offsiteJob is the copy running.
type offsiteJob struct {
	startedAt time.Time
	trigger   string
	// written is the runner's written when the copy started.
	written string
	// set is the setting the copy runs with.
	set offsiteSettings
	// cancel stops the copy; bySettings says a PUT did it (stop).
	cancel     context.CancelFunc
	bySettings bool

	mu                    sync.Mutex
	name                  string
	bytesDone, bytesTotal int64
	sent, removed         int
}

// stop stops the copy because its settings changed (turned off, or
// pointing elsewhere): it ends as offsite_stopped, without an alert.
func (j *offsiteJob) stop() {
	j.mu.Lock()
	j.bySettings = true
	j.mu.Unlock()
	j.cancel()
}

func (j *offsiteJob) update(f func(j *offsiteJob)) {
	j.mu.Lock()
	defer j.mu.Unlock()
	f(j)
}

// json is the running copy as GET /admin/backup shows it.
func (j *offsiteJob) json() *offsiteRunningJSON {
	j.mu.Lock()
	defer j.mu.Unlock()
	return &offsiteRunningJSON{StartedAt: j.startedAt.UTC(), Trigger: j.trigger, Name: j.name,
		BytesDone: j.bytesDone, BytesTotal: j.bytesTotal, Sent: j.sent, Removed: j.removed}
}

// running is the copy running, nil when none.
func (r *offsiteRunner) running() *offsiteJob {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.job
}

func (r *offsiteRunner) finish(j *offsiteJob) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.job == j {
		r.job = nil
	}
}

// offsiteRunningJSON is running of GET /admin/backup's offsite.
type offsiteRunningJSON struct {
	StartedAt  time.Time `json:"started_at"`
	Trigger    string    `json:"trigger"`
	Name       string    `json:"name"`
	BytesDone  int64     `json:"bytes_done"`
	BytesTotal int64     `json:"bytes_total"`
	Sent       int       `json:"sent"`
	Removed    int       `json:"removed"`
}

// offsiteWarningJSON is an old archive the provider refused to remove.
type offsiteWarningJSON struct {
	Name string `json:"name"`
	Code string `json:"code"`
}

// offsiteLastJSON is the last copy that ended.
type offsiteLastJSON struct {
	At         time.Time            `json:"at"`
	Trigger    string               `json:"trigger"`
	OK         bool                 `json:"ok"`
	DurationMS int64                `json:"duration_ms"`
	Sent       []string             `json:"sent"`
	Removed    []string             `json:"removed"`
	Warnings   []offsiteWarningJSON `json:"warnings"`
	Error      *backupErrorJSON     `json:"error"`
}

// end is when the copy ended.
func (l offsiteLastJSON) end() time.Time {
	return l.At.Add(time.Duration(l.DurationMS) * time.Millisecond)
}

// offsiteBucketJSON is the bucket as the last copy that listed it saw it.
type offsiteBucketJSON struct {
	SeenAt   time.Time           `json:"seen_at"`
	Archives []backupArchiveJSON `json:"archives"`
}

// offsiteSettingsOf is the saved setting, or the default one.
func (s *Server) offsiteSettingsOf(ctx context.Context) (offsiteSettings, bool, error) {
	set := defaultOffsiteSettings
	ok, err := s.backupSettingJSON(ctx, offsiteKey, &set)
	if err != nil {
		return defaultOffsiteSettings, false, err
	}
	return set, ok, nil
}

// offsiteKeysOf reads the copy's keys from the vault: ok false when the
// vault is locked or either key is missing.
func (s *Server) offsiteKeysOf(ctx context.Context) (access, secret secrets.Value, err error) {
	if s.secrets == nil {
		return access, secret, errBackupVaultLocked
	}
	if access, err = s.secrets.Get(ctx, offsiteAccessKeyName); err == nil {
		secret, err = s.secrets.Get(ctx, offsiteSecretKeyName)
	}
	switch {
	case errors.Is(err, secrets.ErrLocked):
		return access, secret, errBackupVaultLocked
	case err != nil:
		return access, secret, err
	case access.IsZero() || secret.IsZero():
		return access, secret, secrets.ErrNotFound
	}
	return access, secret, nil
}

// offsiteKeysBound reads where the keys were confirmed: ok false when the
// vault holds no such record, or one it cannot read.
func (s *Server) offsiteKeysBound(ctx context.Context) (offsiteKeysFor, bool, error) {
	var b offsiteKeysFor
	if s.secrets == nil {
		return b, false, errBackupVaultLocked
	}
	v, err := s.secrets.Get(ctx, offsiteKeysForName)
	switch {
	case errors.Is(err, secrets.ErrNotFound):
		return b, false, nil
	case errors.Is(err, secrets.ErrLocked):
		return b, false, errBackupVaultLocked
	case err != nil:
		return b, false, err
	}
	if json.Unmarshal([]byte(v.Reveal()), &b) != nil {
		return offsiteKeysFor{}, false, nil
	}
	return b, true, nil
}

// storageS3Identity is where the server's own files are, when they are on
// S3 (isS3 false otherwise): the saved settings, whatever the state of the
// storage.
func (s *Server) storageS3Identity(ctx context.Context) (id storage.S3Identity, isS3 bool, err error) {
	kind, err := s.setting(ctx, storage.SettingKind, storage.KindLocal)
	if err != nil || kind != storage.KindS3 {
		return id, false, err
	}
	var cfg storage.S3Config
	for key, dst := range map[string]*string{storage.SettingS3Endpoint: &cfg.Endpoint,
		storage.SettingS3Bucket: &cfg.Bucket, storage.SettingS3Prefix: &cfg.Prefix} {
		if *dst, err = s.setting(ctx, key, ""); err != nil {
			return id, false, err
		}
	}
	return cfg.Identity(), true, nil
}

// askOffsite asks a copy (trigger; "" only looks whether one is due, the
// loop's tick) and starts it when offsiteDue says so: true when one
// started. An ask that cannot start now waits (pending) for the tick
// where nothing runs; with the setting off it is dropped.
func (s *Server) askOffsite(ctx context.Context, trigger string) bool {
	r := &s.backups.offsite
	r.mu.Lock()
	defer r.mu.Unlock()
	// Read under the lock: a copy that ends meanwhile has recorded its
	// outcome before giving the runner back.
	set, _, err := s.offsiteSettingsOf(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "off-site copy: read its settings", slog.String("error", err.Error()))
		return false
	}
	if !set.Enabled {
		r.pending = ""
		return false
	}
	if trigger != "" && r.pending == "" {
		r.pending = trigger
	}
	if trigger == offsiteAfterBackup {
		// The archive that backup wrote: its outcome is recorded before it
		// asks the copy.
		var done backupLastJSON
		if ok, err := s.backupSettingJSON(ctx, backupLastKey, &done); err == nil && ok && done.OK &&
			done.Kind == backupKindFolder && done.Name != "" {
			r.written = done.Name
		}
	}
	var last offsiteLastJSON
	hasLast, err := s.backupSettingJSON(ctx, offsiteLastKey, &last)
	if err != nil {
		s.logger.ErrorContext(ctx, "off-site copy: read the last one", slog.String("error", err.Error()))
		return false
	}
	due, ok := offsiteDue(offsiteDueInput{Enabled: true, BackupRunning: s.backups.running() != nil,
		CopyRunning: r.job != nil, Pending: r.pending, LastFailed: hasLast && !last.OK, LastEnd: last.end(),
		CatchUpAt: r.catchUpAt, Now: s.now()})
	if !ok {
		return false
	}
	lctx, leave, ok := s.life.enter()
	if !ok {
		return false
	}
	jctx, cancel := context.WithCancel(lctx)
	job := &offsiteJob{startedAt: s.now(), trigger: due, written: r.written, set: set, cancel: cancel}
	r.job, r.pending, r.catchUpAt, r.written = job, "", time.Time{}, ""
	go func() {
		defer leave()
		defer r.finish(job)
		defer cancel()
		s.runOffsite(jctx, job, set)
	}()
	return true
}

// offsiteCatchUp sets, at the start of the loop, the catch-up of a copy
// that the last run of Orrby left failed or stopped.
func (s *Server) offsiteCatchUp(ctx context.Context, start time.Time) {
	var last offsiteLastJSON
	ok, err := s.backupSettingJSON(ctx, offsiteLastKey, &last)
	if err != nil || !ok || last.OK {
		return
	}
	r := &s.backups.offsite
	r.mu.Lock()
	r.catchUpAt = start.Add(backupCatchUpDelay)
	r.mu.Unlock()
}

// offsiteOutcome is what one copy did.
type offsiteOutcome struct {
	sent, removed []string
	warnings      []offsiteWarningJSON
	bytes         int64
	// unprotected counts the archives sent without a passphrase (their
	// header says so: serverbackup.Protection).
	unprotected int
	// bucket is the listing after the copy, nil when it could not list.
	bucket *offsiteBucketJSON
	// err is the first failure, code its code.
	err  error
	code string
}

func (o *offsiteOutcome) fail(code string, err error) {
	if o.err == nil {
		o.err, o.code = err, code
	}
}

// runOffsite runs one copy with the settings set, then records its
// outcome (last, bucket, the alert, the audit line, the log), even when
// Orrby stops meanwhile.
func (s *Server) runOffsite(ctx context.Context, job *offsiteJob, set offsiteSettings) {
	start := s.now()
	out := s.copyOffsite(ctx, job, set)
	// Stopped (Orrby stops, or a PUT changed the settings): whatever it
	// did, it did not finish.
	stopped := ctx.Err() != nil
	if stopped {
		out.fail(offsiteStopped, ctx.Err())
		out.code = offsiteStopped
	}
	last := offsiteLastJSON{At: start.UTC(), Trigger: job.trigger, OK: out.err == nil,
		DurationMS: s.now().Sub(start).Milliseconds(), Sent: nonNil(out.sent), Removed: nonNil(out.removed),
		Warnings: out.warnings}
	if last.Warnings == nil {
		last.Warnings = []offsiteWarningJSON{}
	}
	details := map[string]any{"trigger": job.trigger, "ok": last.OK, "sent": len(out.sent),
		"removed": len(out.removed), "warnings": len(out.warnings), "unprotected": out.unprotected}
	rctx := context.WithoutCancel(ctx)
	switch {
	case out.err == nil:
		s.logger.InfoContext(rctx, "off-site copy done", slog.Int("sent", len(out.sent)),
			slog.Int("removed", len(out.removed)), slog.Int64("bytes", out.bytes))
	case stopped:
		last.Error = offsiteErrorJSON(offsiteStopped)
		details["reason"] = "stopped"
		job.mu.Lock()
		why := "Orrby is stopping"
		if job.bySettings {
			why = "its settings changed"
		}
		job.mu.Unlock()
		s.logger.InfoContext(rctx, "off-site copy stopped: "+why, slog.String("trigger", job.trigger))
	default:
		last.Error = offsiteErrorJSON(out.code)
		details["reason"] = last.Error.Code
		s.logger.WarnContext(rctx, "off-site copy failed", slog.String("trigger", job.trigger),
			slog.String("code", last.Error.Code), slog.String("error", out.err.Error()))
	}
	if err := s.recordOffsite(rctx, last, out.bucket, stopped, details); err != nil {
		s.logger.ErrorContext(rctx, "off-site copy: record its outcome", slog.String("error", err.Error()))
	}
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// recordOffsite saves last, the bucket's listing, the alert
// (offsiteAlertAfter) and the audit line, in one transaction.
func (s *Server) recordOffsite(ctx context.Context, last offsiteLastJSON, bucket *offsiteBucketJSON, stopped bool, details map[string]any) error {
	rawLast, err := jsonString(last)
	if err != nil {
		return err
	}
	return s.withTx(ctx, func(q *store.Queries) error {
		if err := q.SetSetting(ctx, store.SetSettingParams{Key: offsiteLastKey, Value: rawLast}); err != nil {
			return err
		}
		if bucket != nil {
			raw, err := jsonString(bucket)
			if err != nil {
				return err
			}
			if err := q.SetSetting(ctx, store.SetSettingParams{Key: offsiteBucketKey, Value: raw}); err != nil {
				return err
			}
		}
		// Read in the transaction: a setting turned off while this copy ran
		// (which cleared the alert) gets no new alert.
		enabled := false
		if raw, err := q.GetSetting(ctx, offsiteKey); err == nil {
			var set offsiteSettings
			enabled = json.Unmarshal([]byte(raw), &set) == nil && set.Enabled
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		switch offsiteAlertAfter(last.OK, stopped, enabled) {
		case backupAlertClear:
			if _, err := q.DeleteSetting(ctx, offsiteAlertKey); err != nil {
				return err
			}
		case backupAlertSet:
			raw, err := jsonString(backupAlertJSON{At: last.At, Error: *last.Error})
			if err != nil {
				return err
			}
			if err := q.SetSetting(ctx, store.SetSettingParams{Key: offsiteAlertKey, Value: raw}); err != nil {
				return err
			}
		}
		return audit.Record(ctx, q, audit.Event{At: s.now(), Action: audit.BackupOffsiteCopy, Details: details})
	})
}

// copyOffsite does one copy: the guard, the listing of the bucket, the
// plan, the sends (newest first), the removes, a new listing.
func (s *Server) copyOffsite(ctx context.Context, job *offsiteJob, set offsiteSettings) (out offsiteOutcome) {
	cfg := set.config()
	if id, isS3, err := s.storageS3Identity(ctx); err != nil {
		out.fail(offsiteFailed, err)
		return out
	} else if overlaps, _ := offsiteOverlap(isS3, id, cfg.Identity()); overlaps || cfg.Prefix == "" {
		out.fail(offsiteOverlaps, errors.New("off-site copy: the bucket and prefix overlap the server's files"))
		return out
	}
	var err error
	if cfg.AccessKey, cfg.SecretKey, err = s.offsiteKeysOf(ctx); err != nil {
		out.fail(offsiteKeysMissing, errors.New("off-site copy: the keys cannot be read from the vault"))
		return out
	}
	// The keys go only where they were confirmed.
	if bound, ok, err := s.offsiteKeysBound(ctx); err != nil || !ok || bound != set.keysFor() {
		out.fail(offsiteKeysMissing, errors.New("off-site copy: the keys were confirmed for another bucket"))
		return out
	}
	open := s.backups.offsite.open
	if open == nil {
		open = func(c storage.S3Config) (offsiteBucket, error) { return storage.NewS3Archives(c) }
	}
	bucket, err := open(cfg)
	if err != nil {
		out.fail(offsiteFailed, err)
		return out
	}
	if s.backupDir == "" {
		out.fail(offsiteFolderBad, errors.New("off-site copy: no backup folder"))
		return out
	}
	folder, sizes, newest, err := s.offsiteFolder()
	if err != nil {
		out.fail(offsiteFolderBad, err)
		return out
	}
	objs, err := listOffsite(ctx, bucket)
	if err != nil {
		out.fail(offsiteCodeOf(err), err)
		return out
	}
	listed := map[string]bool{}
	inBucket := make([]serverbackup.ArchiveEntry, 0, len(objs))
	for _, o := range objs {
		listed[o.Name] = true
		inBucket = append(inBucket, serverbackup.ArchiveEntry{Name: o.Name, Size: o.Size})
	}
	plan := serverbackup.PlanOffsiteWith(folder, inBucket, set.Keep, job.written)
	total := int64(0)
	for _, name := range plan.Send {
		total += sizes[name]
	}
	job.update(func(j *offsiteJob) { j.bytesTotal = total })

	// Nothing is removed unless the newest archive of the folder, and the
	// one a backup just wrote, are in the bucket: already there, or sent
	// now.
	removeOK := true
	for _, name := range plan.Send {
		protected := name == newest || name == job.written
		sent, open, err := s.offsiteSend(ctx, job, bucket, name)
		if sent && open {
			out.unprotected++
		}
		switch {
		case err != nil:
			out.fail(offsiteCodeOf(err), err)
			if protected || ctx.Err() != nil {
				return out
			}
		case !sent:
			// Removed meanwhile: the next copy plans again.
			removeOK = removeOK && !protected
		default:
			out.sent = append(out.sent, name)
			out.bytes += sizes[name]
		}
	}
	job.update(func(j *offsiteJob) { j.name = "" })
	for _, name := range plan.Remove {
		if !removeOK || ctx.Err() != nil {
			break
		}
		// The rule again, whatever the plan: a name of a backup, that this
		// copy's listing saw.
		if _, ok := serverbackup.ParseName(name); !ok || !listed[name] {
			continue
		}
		_ = bucket.AbortUploads(ctx, name)
		switch err := bucket.Remove(ctx, name); {
		case errors.Is(err, storage.ErrRemoveRefused):
			s.logger.WarnContext(ctx, "off-site copy: the provider refused to remove an old archive", slog.String("name", name))
			out.warnings = append(out.warnings, offsiteWarningJSON{Name: name, Code: offsiteRemoveRefusedW})
		case err != nil:
			out.fail(offsiteCodeOf(err), err)
		default:
			out.removed = append(out.removed, name)
			job.update(func(j *offsiteJob) { j.removed++ })
		}
	}
	if ctx.Err() == nil {
		out.bucket = s.offsiteListing(ctx, bucket)
	}
	return out
}

// offsiteFolder lists the archives of the backup folder (regular files),
// their sizes, and the newest name ParseName takes ("" when none).
func (s *Server) offsiteFolder() (entries []serverbackup.ArchiveEntry, sizes map[string]int64, newest string, err error) {
	list, err := s.backupNames()
	if err != nil {
		return nil, nil, "", err
	}
	sizes = map[string]int64{}
	var newestAt time.Time
	for _, e := range list {
		info, err := e.Info()
		if err != nil {
			continue
		}
		entries = append(entries, serverbackup.ArchiveEntry{Name: e.Name(), Size: info.Size()})
		sizes[e.Name()] = info.Size()
		if at, ok := serverbackup.ParseName(e.Name()); ok && (newest == "" || at.After(newestAt)) {
			newest, newestAt = e.Name(), at
		}
	}
	return entries, sizes, newest, nil
}

// offsiteSend sends one archive of the folder, opened just now, as it is:
// false without error when the rotation removed it meanwhile. open: its
// header says it has no passphrase.
// errOffsiteOpenEncrypted: an archive without a passphrase, refused while
// the files are encrypted.
var errOffsiteOpenEncrypted = errors.New("off-site copy: a backup without a passphrase is not sent while the files are encrypted")

func (s *Server) offsiteSend(ctx context.Context, job *offsiteJob, bucket offsiteBucket, name string) (sent, open bool, err error) {
	f, info, err := openArchiveFile(filepath.Join(s.backupDir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	defer func() { _ = f.Close() }()
	prot, perr := serverbackup.Protection(f)
	open = perr == nil && prot == serverbackup.ProtectionNone
	if open && s.factory.Crypt().State() != filecrypt.StateOff {
		// An archive without a passphrase holds the files in the clear: it
		// is not sent while they are encrypted in the bucket (A-F-e).
		return false, true, errOffsiteOpenEncrypted
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return false, false, err
	}
	job.update(func(j *offsiteJob) { j.name = name })
	_ = bucket.AbortUploads(ctx, name)
	if err := bucket.Put(ctx, name, f, info.Size(), func(n int64) {
		job.update(func(j *offsiteJob) { j.bytesDone += n })
	}); err != nil {
		return false, false, err
	}
	job.update(func(j *offsiteJob) { j.sent++ })
	return true, open, nil
}

// offsiteListing lists the bucket after a copy: the backups' names only,
// newest first, offsiteBucketMax at most; nil when it cannot list.
func (s *Server) offsiteListing(ctx context.Context, bucket offsiteBucket) *offsiteBucketJSON {
	objs, err := listOffsite(ctx, bucket)
	if err != nil {
		return nil
	}
	out := &offsiteBucketJSON{SeenAt: s.now().UTC(), Archives: []backupArchiveJSON{}}
	for _, o := range objs {
		if at, ok := serverbackup.ParseName(o.Name); ok {
			// The bucket is not read: the folder's file of that name, sent as
			// it is, says the protection; "unknown" when it is gone.
			out.Archives = append(out.Archives, backupArchiveJSON{Name: o.Name, Size: o.Size, CreatedAt: at.UTC(),
				Protection: archiveProtection(filepath.Join(s.backupDir, o.Name))})
		}
	}
	slices.SortFunc(out.Archives, func(a, b backupArchiveJSON) int { return b.CreatedAt.Compare(a.CreatedAt) })
	if len(out.Archives) > offsiteBucketMax {
		out.Archives = out.Archives[:offsiteBucketMax]
	}
	return out
}
