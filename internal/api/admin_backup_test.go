package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// The backup of the server from Administration (issue #23), with a fake
// archive: the core (internal/serverbackup) is tested on its own.

const backupPass = "a quiet river at dawn" //nolint:gosec // a test passphrase

const fakeBackupLayout = "20060102T150405Z"

type httptestRecorder = httptest.ResponseRecorder

// fakeBackup is a backupCore that writes "FAKE" and the database copy's
// name; during runs inside its Write, and fail (when set) ends it after
// some bytes.
type fakeBackup struct {
	during func()
	fail   error
	panics bool
	writes int
}

func (f *fakeBackup) core() backupCore {
	return backupCore{
		estimate: func(context.Context, *sql.DB) (serverbackup.Estimate, error) {
			return serverbackup.Estimate{DatabaseBytes: 100, Objects: 2, ObjectBytes: 50}, nil
		},
		snapshot: func(_ context.Context, _ *sql.DB, dir string) (string, error) {
			p := filepath.Join(dir, fmt.Sprintf("copy-%d.db", time.Now().UnixNano()))
			return p, os.WriteFile(p, []byte("db"), 0o600)
		},
		write: func(_ context.Context, dst io.Writer, pass string, src serverbackup.Source, progress func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
			f.writes++
			if len(pass) < serverbackup.MinPassphrase {
				return serverbackup.Manifest{}, serverbackup.End{}, serverbackup.ErrPassphraseTooShort
			}
			if _, err := io.WriteString(dst, "FAKE "+filepath.Base(src.DatabaseCopy)); err != nil {
				return serverbackup.Manifest{}, serverbackup.End{}, err
			}
			progress(serverbackup.Progress{Step: serverbackup.StepObjects, ObjectsDone: 1, ObjectsTotal: 2})
			if f.during != nil {
				f.during()
			}
			if f.panics {
				panic("the core failed")
			}
			if f.fail != nil {
				return serverbackup.Manifest{}, serverbackup.End{}, f.fail
			}
			return serverbackup.Manifest{Format: 1, Schema: 1}, serverbackup.End{Objects: 2, ObjectBytes: 50}, nil
		},
		fileName: func(t time.Time) string { return "orrby-backup-" + t.UTC().Format(fakeBackupLayout) + ".orrby" },
		parseName: func(name string) (time.Time, bool) {
			s, ok := strings.CutPrefix(name, "orrby-backup-")
			if !ok {
				return time.Time{}, false
			}
			s, ok = strings.CutSuffix(s, ".orrby")
			if !ok {
				return time.Time{}, false
			}
			t, err := time.Parse(fakeBackupLayout, s)
			return t, err == nil
		},
		toRemove: func(names []string, keep int, protect string) []string {
			var ours []string
			for _, n := range names {
				if _, ok := (&fakeBackup{}).core().parseName(n); ok && n != protect {
					ours = append(ours, n)
				}
			}
			slices.Sort(ours)
			if n := len(ours) - (keep - 1); n > 0 {
				return ours[:n]
			}
			return nil
		},
	}
}

type backupEnv struct {
	*testEnv
	fake  *fakeBackup
	dir   string
	admin *http.Cookie
	logs  *bytes.Buffer
}

func newBackupEnv(t *testing.T) *backupEnv {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "server-backups")
	logs := &bytes.Buffer{}
	e := newEnv(t, func(o *Options) {
		v, err := secrets.Open(t.Context(), o.DB, slog.New(slog.DiscardHandler), filepath.Join(t.TempDir(), "secret.key"))
		if err != nil {
			t.Fatal(err)
		}
		o.Secrets = v
		o.BackupDir = dir
		o.Logger = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	f := &fakeBackup{}
	e.srv.backups.core = f.core()
	e.srv.backups.freeOf = func(string) (uint64, error) { return 1 << 40, nil }
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("server log:\n%s", logs.String())
		}
	})
	return &backupEnv{testEnv: e, fake: f, dir: dir, admin: e.setupAdmin(), logs: logs}
}

func (b *backupEnv) download(pass string, opts ...reqOpt) *httptestRecorder {
	form := url.Values{"passphrase": {pass}}.Encode()
	return b.do(http.MethodPost, "/api/v1/admin/backup", form,
		append([]reqOpt{withCookie(b.admin), withHeader("Content-Type", "application/x-www-form-urlencoded")}, opts...)...)
}

func (b *backupEnv) schedule(body map[string]any) *httptestRecorder {
	return b.do(http.MethodPut, "/api/v1/admin/backup/schedule", body, withCookie(b.admin))
}

func (b *backupEnv) state() backupStateJSON {
	b.t.Helper()
	rec := b.do(http.MethodGet, "/api/v1/admin/backup", nil, withCookie(b.admin))
	wantStatus(b.t, rec, http.StatusOK)
	return decodeJSONBody[backupStateJSON](b.t, rec)
}

// runNow starts "Run now" and waits for it.
func (b *backupEnv) runNow() *httptestRecorder {
	rec := b.do(http.MethodPost, "/api/v1/admin/backup/run", nil, withCookie(b.admin))
	settle(b.srv)
	return rec
}

func (b *backupEnv) files() []string {
	b.t.Helper()
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		b.t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func wantBackupCode(t *testing.T, rec *httptestRecorder, status int, code string) {
	t.Helper()
	wantStatus(t, rec, status)
	if !strings.Contains(rec.Body.String(), `"code":"`+code+`"`) {
		t.Errorf("body = %s, want code %s", rec.Body.String(), code)
	}
}

func onSchedule() map[string]any {
	return map[string]any{"enabled": true, "frequency": "daily", "weekday": 0, "time": "03:00", "keep": 2, "passphrase": backupPass}
}

func TestAdminBackupDownload(t *testing.T) {
	b := newBackupEnv(t)
	rec := b.download(backupPass)
	wantStatus(t, rec, http.StatusOK)
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `"orrby-backup-`) || !strings.Contains(cd, `.orrby"`) {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if rec.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(rec.Body.String(), "FAKE copy-") {
		t.Errorf("answer = %v %q", rec.Header(), rec.Body.String())
	}
	if n := b.count(`SELECT count(*) FROM audit_log WHERE action = 'backup.download' AND json_extract(details, '$.mode') = 'browser' AND json_extract(details, '$.reason') IS NULL`); n != 1 {
		t.Errorf("audit lines = %d", n)
	}
	// The copy of the database is gone.
	if left, _ := filepath.Glob(filepath.Join(b.srv.backupWorkDir(), "copy-*")); len(left) != 0 {
		t.Errorf("copies left: %v", left)
	}
	if b.srv.deleteHold.holding() || b.srv.backups.running() != nil {
		t.Error("the hold or the job outlived the download")
	}
}

func TestAdminBackupErrors(t *testing.T) {
	b := newBackupEnv(t)
	wantBackupCode(t, b.download("short"), http.StatusBadRequest, "passphrase_too_short")
	rec := b.do(http.MethodPost, "/api/v1/admin/backup?passphrase="+url.QueryEscape(backupPass), "", withCookie(b.admin))
	wantBackupCode(t, rec, http.StatusBadRequest, "bad_request")

	// One at a time: a download while another backup runs.
	job, _ := b.srv.backups.start(backupKindFolder, b.clock)
	wantBackupCode(t, b.download(backupPass), http.StatusConflict, "backup_running")
	wantBackupCode(t, b.do(http.MethodPost, "/api/v1/admin/backup/run", nil, withCookie(b.admin)), http.StatusConflict, "backup_running")
	if _, _, err := b.srv.BackupToFile(t.Context(), filepath.Join(t.TempDir(), "x.orrby"), backupPass, nil); !errors.Is(err, ErrBackupRunning) {
		t.Errorf("the command during a backup: %v", err)
	}
	if st := b.state(); st.Running == nil || st.Running.Kind != backupKindFolder {
		t.Errorf("running = %+v", st.Running)
	}
	b.srv.backups.finish(job)

	// No space for the copy of the database: 507, before any byte.
	core := b.fake.core()
	core.snapshot = func(context.Context, *sql.DB, string) (string, error) { return "", serverbackup.ErrNoSpace }
	b.srv.backups.core = core
	wantBackupCode(t, b.download(backupPass), http.StatusInsufficientStorage, "backup_no_space")
	b.srv.backups.core = b.fake.core()

	// The disk of the copy too full for it, measured before anything is
	// held or copied: 507; one byte more and the download goes.
	need := backupDownloadSpaceNeeded(serverbackup.Estimate{DatabaseBytes: 100})
	var measured []string
	b.srv.backups.freeOf = func(dir string) (uint64, error) { measured = append(measured, dir); return need - 1, nil }
	wantBackupCode(t, b.download(backupPass), http.StatusInsufficientStorage, "backup_no_space")
	if b.fake.writes != 0 || !slices.Equal(measured, []string{b.srv.backupWorkDir()}) {
		t.Errorf("writes %d, free space measured in %v", b.fake.writes, measured)
	}
	b.srv.backups.freeOf = func(string) (uint64, error) { return need, nil }
	wantStatus(t, b.download(backupPass), http.StatusOK)
	b.fake.writes = 0

	// The storage out of service: 503.
	b.srv.storage = storage.NewHolder(storage.Unavailable{State: storage.StateVaultLocked},
		storage.Status{Kind: storage.KindS3, State: storage.StateVaultLocked})
	wantBackupCode(t, b.download(backupPass), http.StatusServiceUnavailable, "storage_unavailable")
	if b.fake.writes != 0 {
		t.Errorf("the core wrote %d times", b.fake.writes)
	}
}

func TestAdminBackupNotAdmin(t *testing.T) {
	b := newBackupEnv(t)
	b.createUser(b.admin, "alex", false)
	alex := sessionCookieOf(t, b.login("alex", userPassword, false))
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/backup"}, {http.MethodPost, "/api/v1/admin/backup"},
		{http.MethodPut, "/api/v1/admin/backup/schedule"}, {http.MethodPost, "/api/v1/admin/backup/run"},
		{http.MethodGet, "/api/v1/admin/backup/archives/orrby-backup-20261205T030000Z.orrby"},
	} {
		rec := b.do(r.method, r.path, map[string]any{"passphrase": backupPass}, withCookie(alex))
		wantStatus(t, rec, http.StatusForbidden)
	}
	if b.fake.writes != 0 {
		t.Error("a person who is not an administrator made a backup")
	}
}

func TestAdminBackupConfirm(t *testing.T) {
	b := newBackupEnv(t)
	wantStatus(t, b.schedule(onSchedule()), http.StatusOK)
	wantStatus(t, b.runNow(), http.StatusAccepted)
	name := b.state().Archives[0].Name
	b.clock = b.clock.Add(confirmWindow + time.Minute)
	b.clock = b.clock.Add(time.Second) // a new name for a backup that would run
	for _, rec := range []*httptestRecorder{
		b.download(backupPass),
		b.schedule(onSchedule()),
		b.do(http.MethodPost, "/api/v1/admin/backup/run", nil, withCookie(b.admin)),
		b.do(http.MethodGet, "/api/v1/admin/backup/archives/"+name, nil, withCookie(b.admin)),
	} {
		wantBackupCode(t, rec, http.StatusForbidden, "confirm_required")
	}
	settle(b.srv)
	if got := len(b.files()); got != 1 {
		t.Errorf("files = %v", b.files())
	}
	// The state is a read: no confirmation.
	b.state()
}

func TestAdminBackupSchedule(t *testing.T) {
	b := newBackupEnv(t)
	st := b.state()
	if st.Schedule.Enabled || st.Schedule.Keep != 7 || st.Schedule.Time != "03:00" || st.Schedule.PassphraseSet ||
		st.Folder.Path != b.dir || st.Folder.Problem != "" || st.Last != nil || len(st.Archives) != 0 {
		t.Errorf("first state = %+v", st)
	}
	cases := []struct {
		change map[string]any
		status int
		code   string
	}{
		{map[string]any{"keep": 0}, 400, "invalid_keep"},
		{map[string]any{"keep": 91}, 400, "invalid_keep"},
		{map[string]any{"time": "3:00"}, 400, "invalid_schedule"},
		{map[string]any{"time": "24:00"}, 400, "invalid_schedule"},
		{map[string]any{"frequency": "hourly"}, 400, "invalid_schedule"},
		{map[string]any{"weekday": 7}, 400, "invalid_schedule"},
		{map[string]any{"passphrase": "too short"}, 400, "passphrase_too_short"},
		{map[string]any{"passphrase": nil}, 400, "passphrase_required"},
	}
	for _, c := range cases {
		body := onSchedule()
		for k, v := range c.change {
			if v == nil {
				delete(body, k)
			} else {
				body[k] = v
			}
		}
		wantBackupCode(t, b.schedule(body), c.status, c.code)
	}
	if n := b.count(`SELECT count(*) FROM audit_log WHERE action = 'backup.schedule'`); n != 0 {
		t.Errorf("refusals wrote %d lines", n)
	}
	rec := b.schedule(onSchedule())
	wantStatus(t, rec, http.StatusOK)
	got := decodeJSONBody[backupStateJSON](t, rec)
	if !got.Schedule.Enabled || !got.Schedule.PassphraseSet || got.Schedule.Keep != 2 {
		t.Errorf("schedule = %+v", got.Schedule)
	}
	// Saved: turned off then on again without a passphrase.
	off := onSchedule()
	delete(off, "passphrase")
	off["enabled"] = false
	wantStatus(t, b.schedule(off), http.StatusOK)
	off["enabled"] = true
	wantStatus(t, b.schedule(off), http.StatusOK)
	if n := b.count(`SELECT count(*) FROM audit_log WHERE action = 'backup.schedule' AND json_extract(details, '$.passphrase_changed') = 1`); n != 1 {
		t.Errorf("lines with passphrase_changed = %d", n)
	}

	// A folder that cannot be made.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b.srv.backupDir = filepath.Join(blocker, "sub")
	wantBackupCode(t, b.schedule(off), http.StatusConflict, "backup_folder_unusable")
	wantBackupCode(t, b.do(http.MethodPost, "/api/v1/admin/backup/run", nil, withCookie(b.admin)), http.StatusConflict, "backup_folder_unusable")
	if st := b.state(); st.Folder.Problem != backupFolderMissing {
		t.Errorf("problem = %q", st.Folder.Problem)
	}

	// The vault locked.
	b.srv.backupDir = b.dir
	locked, err := secrets.Open(t.Context(), b.db, slog.New(slog.DiscardHandler), filepath.Join(t.TempDir(), "missing.key"))
	if err != nil {
		t.Fatal(err)
	}
	b.srv.secrets = locked
	wantBackupCode(t, b.schedule(onSchedule()), http.StatusServiceUnavailable, "vault_locked")
}

func TestAdminBackupRunNeedsPassphrase(t *testing.T) {
	b := newBackupEnv(t)
	wantBackupCode(t, b.do(http.MethodPost, "/api/v1/admin/backup/run", nil, withCookie(b.admin)), http.StatusConflict, "passphrase_not_set")
}

// The automatic backup turned on stays on through "Run now", a successful
// one or a failed one: only PUT /admin/backup/schedule writes the schedule.
func TestAdminBackupRunKeepsTheSchedule(t *testing.T) {
	b := newBackupEnv(t)
	wantStatus(t, b.schedule(onSchedule()), http.StatusOK)
	want := backupSchedule{Enabled: true, Frequency: "daily", Weekday: 0, Time: "03:00", Keep: 2}
	for _, fail := range []error{nil, errors.New("the core broke"), nil} {
		b.fake.fail = fail
		b.clock = b.clock.Add(time.Minute)
		wantStatus(t, b.runNow(), http.StatusAccepted)
		st := b.state()
		if st.Schedule.backupSchedule != want || !st.Schedule.PassphraseSet {
			t.Fatalf("after Run now (fail %v): schedule = %+v", fail, st.Schedule)
		}
	}
	if n := b.count(`SELECT count(*) FROM audit_log WHERE action = 'backup.schedule'`); n != 1 {
		t.Errorf("schedule lines = %d, want only the save", n)
	}
}

// The rotation removes only the oldest recognized names, never the new
// one; a failed backup removes nothing; the disk full leaves no .tmp.
func TestAdminBackupFolderAndRotation(t *testing.T) {
	b := newBackupEnv(t)
	wantStatus(t, b.schedule(onSchedule()), http.StatusOK) // keep 2
	for _, other := range []string{"notes.txt", "orrby-backup-19990101T000000Z.orrby.bak", "orrby-backup-bad.orrby"} {
		if err := os.WriteFile(filepath.Join(b.dir, other), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// An archive named by hand is listed, dated by its modification time
	// (older than the others here), but never counted nor removed.
	old := time.Date(1999, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(b.dir, "orrby-backup-bad.orrby"), old, old); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		b.clock = b.clock.Add(time.Hour)
		_ = i
		// The session's confirmation runs out after 10 minutes.
		b.exec(`UPDATE sessions SET confirmed_at = ?`, b.clock.Unix())
		wantStatus(t, b.runNow(), http.StatusAccepted)
	}
	st := b.state()
	if len(st.Archives) != 3 || st.Archives[0].Name != b.fake.core().fileName(b.clock) ||
		st.Archives[2].Name != "orrby-backup-bad.orrby" || !st.Archives[2].CreatedAt.Equal(old) {
		t.Fatalf("archives = %+v", st.Archives)
	}
	if fi, err := os.Stat(filepath.Join(b.dir, st.Archives[0].Name)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the new backup: %v %v", fi, err)
	}
	for _, other := range []string{"notes.txt", "orrby-backup-19990101T000000Z.orrby.bak", "orrby-backup-bad.orrby"} {
		if _, err := os.Stat(filepath.Join(b.dir, other)); err != nil {
			t.Errorf("%s was removed: %v", other, err)
		}
	}
	if st.Last == nil || !st.Last.OK || st.Last.Kind != backupKindFolder || st.Last.Name != st.Archives[0].Name {
		t.Errorf("last = %+v", st.Last)
	}
	if n := b.count(`SELECT count(*) FROM audit_log WHERE action = 'backup.folder' AND json_extract(details, '$.mode') = 'now'`); n != 3 {
		t.Errorf("audit lines = %d", n)
	}

	// The disk full during the write: the .tmp goes, nothing else changes.
	before := b.files()
	b.fake.fail = fmt.Errorf("write: %w", syscall.ENOSPC)
	b.clock = b.clock.Add(time.Minute)
	wantStatus(t, b.runNow(), http.StatusAccepted)
	if after := b.files(); !slices.Equal(before, after) {
		t.Errorf("files %v, then %v", before, after)
	}
	st = b.state()
	if st.Last == nil || st.Last.OK || st.Last.Error == nil || st.Last.Error.Code != "backup_no_space" {
		t.Errorf("last = %+v", st.Last)
	}
	// "Run now" is not the automatic backup: no alert.
	if a, _ := b.srv.backupAlert(t.Context()); a != nil {
		t.Errorf("alert = %+v", a)
	}

	// Not enough space before writing: nothing written. The folder and the
	// copy of the database are on one disk here, so the copy counts: room
	// for the archive alone is not enough.
	if !backupSameDisk(b.dir, b.srv.backupWorkDir()) {
		t.Fatal("the test's folders are on two disks")
	}
	b.fake.fail = nil
	fakeEst := serverbackup.Estimate{DatabaseBytes: 100, Objects: 2, ObjectBytes: 50}
	b.srv.backups.freeOf = func(string) (uint64, error) {
		return backupSpaceNeeded(fakeEst, true) - 1, nil
	}
	if backupSpaceNeeded(fakeEst, true)-1 < backupSpaceNeeded(fakeEst, false) {
		t.Fatal("the room left does not hold the archive alone")
	}
	writes := b.fake.writes
	b.clock = b.clock.Add(time.Minute)
	wantStatus(t, b.runNow(), http.StatusAccepted)
	if b.fake.writes != writes || !slices.Equal(before, b.files()) {
		t.Errorf("a backup without the space wrote (%d) or changed %v", b.fake.writes-writes, b.files())
	}

	// A file of the folder, downloaded.
	name := st.Archives[0].Name
	rec := b.do(http.MethodGet, "/api/v1/admin/backup/archives/"+name, nil, withCookie(b.admin))
	wantStatus(t, rec, http.StatusOK)
	if !strings.HasPrefix(rec.Body.String(), "FAKE") {
		t.Errorf("body = %q", rec.Body.String())
	}
	// Started by a link on another site: refused before anything is read
	// or written to the journal; from Orrby's own page it goes.
	lines := b.count(`SELECT count(*) FROM audit_log WHERE action = 'backup.archive_download'`)
	rec = b.do(http.MethodGet, "/api/v1/admin/backup/archives/"+name, nil, withCookie(b.admin), withHeader("Sec-Fetch-Site", "cross-site"))
	wantBackupCode(t, rec, http.StatusForbidden, "cross_site")
	if n := b.count(`SELECT count(*) FROM audit_log WHERE action = 'backup.archive_download'`); n != lines {
		t.Errorf("a cross-site request wrote %d journal lines", n-lines)
	}
	rec = b.do(http.MethodGet, "/api/v1/admin/backup/archives/"+name, nil, withCookie(b.admin), withHeader("Sec-Fetch-Site", "same-origin"))
	wantStatus(t, rec, http.StatusOK)
	wantStatus(t, b.do(http.MethodGet, "/api/v1/admin/backup/archives/orrby-backup-bad.orrby", nil, withCookie(b.admin)), http.StatusOK)
	for _, bad := range []string{"notes.txt", "..%2Fsecret.key", ".orrby", url.PathEscape(name + ".tmp")} {
		wantStatus(t, b.do(http.MethodGet, "/api/v1/admin/backup/archives/"+bad, nil, withCookie(b.admin)), http.StatusNotFound)
	}
}

// A failed automatic backup sets backup_alert; a later success clears it.
func TestAdminBackupAlert(t *testing.T) {
	b := newBackupEnv(t)
	wantStatus(t, b.schedule(onSchedule()), http.StatusOK)
	b.fake.fail = errors.New("the core broke")
	job, _ := b.srv.backups.start(backupKindFolder, b.clock)
	if err := b.srv.backupToFolder(t.Context(), job, true); err == nil {
		t.Fatal("no error")
	}
	b.srv.backups.finish(job)
	rec := b.do(http.MethodGet, "/api/v1/admin/overview", nil, withCookie(b.admin))
	wantStatus(t, rec, http.StatusOK)
	var ov struct {
		Alert *backupAlertJSON `json:"backup_alert"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil || ov.Alert == nil || ov.Alert.Error.Code != "backup_failed" {
		t.Fatalf("backup_alert = %+v (%v) in %s", ov.Alert, err, rec.Body.String())
	}
	if !strings.Contains(b.logs.String(), `"level":"WARN","msg":"backup of the server to its folder failed"`) {
		t.Error("no WARN line")
	}
	b.fake.fail = nil
	wantStatus(t, b.runNow(), http.StatusAccepted)
	if a, _ := b.srv.backupAlert(t.Context()); a != nil {
		t.Errorf("alert after a success = %+v", a)
	}
}

// backup_alert's life: set by a failed automatic backup, cleared by
// turning the automatic backup off; never set by a backup stopped because
// Orrby stops, nor by one that fails once the automatic backup is off.
func TestAdminBackupAlertLife(t *testing.T) {
	b := newBackupEnv(t)
	auto := func(ctx context.Context) {
		t.Helper()
		job, _ := b.srv.backups.start(backupKindFolder, b.clock)
		defer b.srv.backups.finish(job)
		if err := b.srv.backupToFolder(ctx, job, true); err == nil {
			t.Fatal("no error")
		}
	}
	alert := func() *backupAlertJSON {
		t.Helper()
		a, err := b.srv.backupAlert(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	wantStatus(t, b.schedule(onSchedule()), http.StatusOK)
	b.fake.fail = errors.New("the core broke")
	auto(t.Context())
	if alert() == nil {
		t.Fatal("no alert after a failed automatic backup")
	}
	// Turned off: the alert goes.
	off := onSchedule()
	delete(off, "passphrase")
	off["enabled"] = false
	wantStatus(t, b.schedule(off), http.StatusOK)
	if a := alert(); a != nil {
		t.Fatalf("alert after turning it off = %+v", a)
	}
	// A failure once it is off (a backup started before): no alert.
	auto(t.Context())
	if a := alert(); a != nil {
		t.Errorf("alert from a backup that failed once off = %+v", a)
	}
	// On again; Orrby stops during an automatic backup: no alert, no WARN.
	off["enabled"] = true
	wantStatus(t, b.schedule(off), http.StatusOK)
	b.logs.Reset()
	ctx, cancel := context.WithCancel(t.Context())
	b.fake.during = cancel
	b.fake.fail = context.Canceled
	auto(ctx)
	if a := alert(); a != nil {
		t.Errorf("alert from a backup stopped by a shutdown = %+v", a)
	}
	if strings.Contains(b.logs.String(), `"level":"WARN"`) || !strings.Contains(b.logs.String(), "Orrby is stopping") {
		t.Errorf("logs of a stopped backup:\n%s", b.logs.String())
	}
	if st := b.state(); st.Last == nil || st.Last.OK {
		t.Errorf("last = %+v, want the stopped backup recorded", st.Last)
	}
}

// The deletes of objects wait while a backup is written, and leave the
// queue whole; they go once it ends, whatever ends it.
func TestAdminBackupHoldsDeletes(t *testing.T) {
	b := newBackupEnv(t)
	ctx := t.Context()
	const key = "0f0e0d0c-0b0a-4908-8706-050403020100"
	if _, err := b.srv.storage.Put(ctx, key, strings.NewReader("old content")); err != nil {
		t.Fatal(err)
	}
	b.exec(`INSERT INTO pending_blob_deletes (object_key, since) VALUES (?, 1)`, key)
	checked := false
	b.fake.during = func() {
		checked = true
		b.srv.deleteQueuedBlobs(ctx, []string{key})
		b.srv.drainBlobDeletes(ctx)
		if err := b.srv.deleteOrphan(ctx, b.srv.storage, orphan{key: key, dbKey: key}, &orphanStats{}); !errors.Is(err, errDeletesHeld) {
			t.Errorf("an orphan's delete during a backup: %v", err)
		}
		if _, err := b.srv.storage.Stat(ctx, key); err != nil {
			t.Errorf("the object was deleted during the backup: %v", err)
		}
		if n := b.count(`SELECT count(*) FROM pending_blob_deletes WHERE object_key = ?`, key); n != 1 {
			t.Errorf("the queue lost the row during the backup (%d)", n)
		}
	}
	wantStatus(t, b.download(backupPass), http.StatusOK)
	if !checked {
		t.Fatal("the fake did not run")
	}
	settle(b.srv)
	if _, err := b.srv.storage.Stat(ctx, key); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("the held delete did not go after the backup: %v", err)
	}
	if n := b.count(`SELECT count(*) FROM pending_blob_deletes`); n != 0 {
		t.Errorf("queue = %d", n)
	}
}

// A backup that fails, is cancelled or panics releases the hold.
func TestAdminBackupHoldReleased(t *testing.T) {
	b := newBackupEnv(t)
	for _, end := range []string{"error", "cancel", "panic"} {
		b.fake.fail, b.fake.panics = nil, false
		ctx, cancel := context.WithCancel(t.Context())
		switch end {
		case "error":
			b.fake.fail = errors.New("broken")
		case "cancel":
			b.fake.during = cancel
			b.fake.fail = context.Canceled
		case "panic":
			b.fake.panics = true
		}
		job, _ := b.srv.backups.start(backupKindCommand, b.clock)
		func() {
			defer func() { _ = recover() }()
			_, _, _ = b.srv.runBackup(ctx, job, io.Discard, backupProtect{passphrase: backupPass})
		}()
		b.srv.backups.finish(job)
		cancel()
		b.fake.during = nil
		if b.srv.deleteHold.holding() {
			t.Errorf("%s: the deletes are still held", end)
		}
		if endDelete, ok := b.srv.deleteHold.begin(); !ok {
			t.Errorf("%s: a delete is refused after the backup", end)
		} else {
			endDelete()
		}
	}
	b.fake.panics = false
}

// The passphrase is never in an answer, a log line, the audit log or the
// settings.
func TestAdminBackupPassphraseNeverShown(t *testing.T) {
	b := newBackupEnv(t)
	var bodies strings.Builder
	keep := func(rec *httptestRecorder) { bodies.WriteString(rec.Body.String()) }
	keep(b.schedule(onSchedule()))
	keep(b.runNow())
	keep(b.download(backupPass))
	keep(b.do(http.MethodPost, "/api/v1/admin/backup", map[string]any{"passphrase": backupPass}, withCookie(b.admin)))
	keep(b.download("short"))
	b.fake.fail = errors.New("broken")
	b.clock = b.clock.Add(time.Minute)
	keep(b.runNow())
	keep(b.do(http.MethodGet, "/api/v1/admin/backup", nil, withCookie(b.admin)))
	keep(b.do(http.MethodGet, "/api/v1/admin/overview", nil, withCookie(b.admin)))
	if _, _, err := b.srv.BackupToFile(t.Context(), filepath.Join(t.TempDir(), "x.orrby"), backupPass, nil); err == nil {
		t.Error("the broken core succeeded")
	} else {
		bodies.WriteString(err.Error())
	}
	settle(b.srv)
	if b.logs.Len() == 0 || bodies.Len() == 0 {
		t.Fatal("nothing captured")
	}
	for what, text := range map[string]string{"answers": bodies.String(), "logs": b.logs.String()} {
		if strings.Contains(text, backupPass) || strings.Contains(text, "quiet river") {
			t.Errorf("the passphrase is in the %s", what)
		}
	}
	if n := b.count(`SELECT count(*) FROM audit_log WHERE details LIKE ?`, "%quiet river%"); n != 0 {
		t.Errorf("the passphrase is in %d audit lines", n)
	}
	if n := b.count(`SELECT count(*) FROM settings WHERE value LIKE ?`, "%quiet river%"); n != 0 {
		t.Errorf("the passphrase is in %d settings", n)
	}
}

func TestBackupToFile(t *testing.T) {
	b := newBackupEnv(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "server.orrby")
	var steps []serverbackup.Progress
	if _, _, err := b.srv.BackupToFile(t.Context(), out, backupPass, func(p serverbackup.Progress) { steps = append(steps, p) }); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(out)
	if err != nil || fi.Mode().Perm() != 0o600 || len(steps) == 0 {
		t.Fatalf("file %v %v, steps %v", fi, err, steps)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(left) != 0 {
		t.Errorf("left: %v", left)
	}
	for _, bad := range []string{out, "relative.orrby", filepath.Join(dir, "missing", "x.orrby"), dir + "/../x.orrby"} {
		if _, _, err := b.srv.BackupToFile(t.Context(), bad, backupPass, nil); !errors.Is(err, ErrBackupPath) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	// A .tmp left by a command stopped on the way: refused, named, kept.
	left := filepath.Join(dir, "left.orrby")
	if err := os.WriteFile(left+backupTmpSuffix, []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	writes := b.fake.writes
	_, _, err = b.srv.BackupToFile(t.Context(), left, backupPass, nil)
	var tmpErr *BackupTmpLeftError
	if !errors.Is(err, ErrBackupPath) || !errors.As(err, &tmpErr) || tmpErr.Tmp != left+backupTmpSuffix || tmpErr.Out != left {
		t.Errorf("a .tmp left: %v", err)
	}
	if got, _ := os.ReadFile(left + backupTmpSuffix); string(got) != "half" || b.fake.writes != writes || b.state().Running != nil { //nolint:gosec // the test's own file
		t.Errorf("the .tmp %q, writes %d", got, b.fake.writes-writes)
	}
	if _, _, err := b.srv.BackupToFile(t.Context(), filepath.Join(dir, "short.orrby"), "short", nil); !errors.Is(err, ErrBackupPassphrase) {
		t.Errorf("short: %v", err)
	}
	b.fake.fail = fmt.Errorf("write: %w", syscall.ENOSPC)
	if _, _, err := b.srv.BackupToFile(t.Context(), filepath.Join(dir, "full.orrby"), backupPass, nil); !errors.Is(err, ErrBackupNoSpace) {
		t.Errorf("full: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "full*")); len(left) != 0 {
		t.Errorf("left after a full disk: %v", left)
	}
}
