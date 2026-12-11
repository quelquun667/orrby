package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/agecrypt"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverbackup"
)

// A backup of the server without a passphrase (1.8.0): the download, the
// schedule (R6, R7), the folder's list, the audit, the restore's address.

// openBackupEnv is a backupEnv whose WriteOpen writes a real orrby-open
// header (serverbackup.Protection reads "none"), then "FAKE OPEN".
type openBackupEnv struct {
	*backupEnv
	opens  int
	during func()
}

func newOpenBackupEnv(t *testing.T) *openBackupEnv {
	t.Helper()
	o := &openBackupEnv{backupEnv: newBackupEnv(t)}
	o.srv.backups.core.writeOpen = func(_ context.Context, dst io.Writer, _ serverbackup.Source, progress func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
		o.opens++
		w, err := agecrypt.EncryptOpen(dst)
		if err != nil {
			return serverbackup.Manifest{}, serverbackup.End{}, err
		}
		if _, err := io.WriteString(w, "FAKE OPEN"); err != nil {
			return serverbackup.Manifest{}, serverbackup.End{}, err
		}
		if err := w.Close(); err != nil {
			return serverbackup.Manifest{}, serverbackup.End{}, err
		}
		progress(serverbackup.Progress{Step: serverbackup.StepObjects})
		if o.during != nil {
			o.during()
		}
		return serverbackup.Manifest{Format: 1, Schema: 1, Protection: serverbackup.ProtectionNone}, serverbackup.End{Objects: 2}, nil
	}
	return o
}

func (o *openBackupEnv) downloadOpen(form url.Values) *httptestRecorder {
	return o.do(http.MethodPost, "/api/v1/admin/backup", form.Encode(),
		withCookie(o.admin), withHeader("Content-Type", "application/x-www-form-urlencoded"))
}

func (o *openBackupEnv) passSaved() bool {
	o.t.Helper()
	_, err := o.srv.secrets.Get(o.t.Context(), backupPassphraseName)
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		o.t.Fatal(err)
	}
	return err == nil
}

func openSchedule(enabled bool) map[string]any {
	return map[string]any{"enabled": enabled, "frequency": "daily", "weekday": 0, "time": "03:00", "keep": 2, "no_passphrase": true}
}

func TestBackupSchedulePlan(t *testing.T) {
	pass := backupPass
	empty := ""
	withPass, without := backupSchedule{}, backupSchedule{NoPassphrase: true}
	for name, tc := range map[string]struct {
		old     backupSchedule
		req     backupScheduleRequest
		passSet bool
		remove  bool
		err     *apiError
	}{
		"to none, a passphrase saved: removed":       {withPass, backupScheduleRequest{Enabled: true, NoPassphrase: true}, true, true, nil},
		"to none, nothing read (locked): removed":    {withPass, backupScheduleRequest{NoPassphrase: true}, false, true, nil},
		"none again, nothing saved: nothing to do":   {without, backupScheduleRequest{Enabled: true, NoPassphrase: true}, false, false, nil},
		"none and a passphrase: 400 first":           {withPass, backupScheduleRequest{Enabled: true, NoPassphrase: true, Passphrase: &pass}, false, false, errBackupPassphraseAndNone},
		"none and an empty passphrase: none":         {without, backupScheduleRequest{NoPassphrase: true, Passphrase: &empty}, false, false, nil},
		"back to a passphrase, none sent: required":  {without, backupScheduleRequest{Enabled: true}, false, false, errBackupPassphraseRequired},
		"back to a passphrase, one sent":             {without, backupScheduleRequest{Enabled: true, Passphrase: &pass}, false, false, nil},
		"back to a passphrase, off: nothing needed":  {without, backupScheduleRequest{}, false, false, nil},
		"with a passphrase saved: kept":              {withPass, backupScheduleRequest{Enabled: true}, true, false, nil},
		"an older client (no field): with, required": {without, backupScheduleRequest{Enabled: true}, false, false, errBackupPassphraseRequired},
	} {
		remove, err := backupSchedulePlan(tc.old, tc.req, tc.passSet)
		if remove != tc.remove || err != tc.err {
			t.Errorf("%s: plan = %v, %v; want %v, %v", name, remove, err, tc.remove, tc.err)
		}
	}
}

func TestRestoreBaseURLOf(t *testing.T) {
	s := func(v string) *string { return &v }
	for name, tc := range map[string]struct {
		req      *string
		env, out string
		bad      bool
	}{
		"absent: the backup's":    {nil, "", "", false},
		"set: normalized":         {s("https://files.example.com:443/"), "", "https://files.example.com", false},
		"http with a port":        {s("http://192.0.2.7:8080"), "", "http://192.0.2.7:8080", false},
		"env set: ignored":        {s("https://other.example.com"), "https://env.example.com", "", false},
		"env set, even a bad one": {s("ftp://x"), "https://env.example.com", "", false},
		"a path":                  {s("https://files.example.com/orrby"), "", "", true},
		"a query":                 {s("https://files.example.com/?a=1"), "", "", true},
		"no scheme":               {s("files.example.com"), "", "", true},
		"empty":                   {s(""), "", "", true},
		"a user":                  {s("https://alex@files.example.com"), "", "", true},
		"another scheme":          {s("javascript:alert(1)"), "", "", true},
	} {
		out, ae := restoreBaseURLOf(tc.req, tc.env)
		if out != tc.out || (ae != nil) != tc.bad {
			t.Errorf("%s: %q, %v", name, out, ae)
		}
		if ae != nil && (ae.status != http.StatusBadRequest || ae.code != "validation" || ae.fields["baseUrl"] != "invalid") {
			t.Errorf("%s: error %+v", name, ae)
		}
	}
}

func TestAdminBackupDownloadOpen(t *testing.T) {
	o := newOpenBackupEnv(t)
	// The box ticked: an open archive, its header says so, the audit too.
	rec := o.downloadOpen(url.Values{"no_passphrase": {"1"}})
	wantStatus(t, rec, http.StatusOK)
	if p, err := serverbackup.Protection(strings.NewReader(rec.Body.String())); err != nil || p != serverbackup.ProtectionNone {
		t.Errorf("protection of the download = %q, %v", p, err)
	}
	if n := o.count(`SELECT count(*) FROM audit_log WHERE action = 'backup.download' AND json_extract(details, '$.protection') = 'none'`); n != 1 {
		t.Errorf("backup.download lines with protection none = %d", n)
	}
	// JSON too.
	rec = o.do(http.MethodPost, "/api/v1/admin/backup", map[string]any{"no_passphrase": true}, withCookie(o.admin))
	wantStatus(t, rec, http.StatusOK)
	if o.opens != 2 {
		t.Errorf("open writes = %d, want 2", o.opens)
	}
	// An empty passphrase without the box: refused as before, never open.
	writes := o.fake.writes
	wantBackupCode(t, o.downloadOpen(url.Values{"passphrase": {""}}), http.StatusBadRequest, "passphrase_too_short")
	wantBackupCode(t, o.do(http.MethodPost, "/api/v1/admin/backup", map[string]any{"passphrase": ""}, withCookie(o.admin)),
		http.StatusBadRequest, "passphrase_too_short")
	// Both: 400; and a box that says something else.
	wantBackupCode(t, o.downloadOpen(url.Values{"no_passphrase": {"1"}, "passphrase": {backupPass}}), http.StatusBadRequest, "bad_request")
	wantBackupCode(t, o.do(http.MethodPost, "/api/v1/admin/backup", map[string]any{"no_passphrase": true, "passphrase": backupPass}, withCookie(o.admin)),
		http.StatusBadRequest, "bad_request")
	wantBackupCode(t, o.downloadOpen(url.Values{"no_passphrase": {"yes"}}), http.StatusBadRequest, "bad_request")
	if o.opens != 2 || o.fake.writes != writes {
		t.Errorf("a refused request wrote: opens %d, writes %d (was %d)", o.opens, o.fake.writes, writes)
	}
	// With a passphrase, unchanged; its audit line says passphrase.
	wantStatus(t, o.download(backupPass), http.StatusOK)
	if n := o.count(`SELECT count(*) FROM audit_log WHERE action = 'backup.download' AND json_extract(details, '$.protection') = 'passphrase'`); n != 1 {
		t.Errorf("backup.download lines with protection passphrase = %d", n)
	}
}

// The personal export never takes no_passphrase (readExportPassphrase).
func TestBackupFlagNotForPersonalExport(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/account/export", strings.NewReader(`{"no_passphrase":true}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	if _, ok := readExportPassphrase(w, r); ok || w.Code != http.StatusBadRequest {
		t.Errorf("JSON no_passphrase: ok %v, %d %s", ok, w.Code, w.Body.String())
	}
	r = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/account/export", strings.NewReader("no_passphrase=1"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	if p, ok := readExportPassphrase(w, r); !ok || p != "" || exportPassphraseError(p) == nil {
		t.Errorf("form no_passphrase: %q, %v: the empty passphrase must be refused", p, ok)
	}
}

func TestAdminBackupScheduleOpen(t *testing.T) {
	o := newOpenBackupEnv(t)
	wantStatus(t, o.schedule(onSchedule()), http.StatusOK)
	if !o.passSaved() {
		t.Fatal("the passphrase was not saved")
	}
	// A passphrase with no_passphrase: 400, nothing changes.
	both := openSchedule(true)
	both["passphrase"] = backupPass
	wantBackupCode(t, o.schedule(both), http.StatusBadRequest, "bad_request")
	if !o.passSaved() || o.state().Schedule.NoPassphrase {
		t.Fatal("a refused request changed the schedule")
	}
	// The vault locked: 503, nothing changes (the passphrase cannot be
	// known gone).
	vault := o.srv.secrets
	locked, err := secrets.Open(t.Context(), o.db, slog.New(slog.DiscardHandler), filepath.Join(t.TempDir(), "missing.key"))
	if err != nil {
		t.Fatal(err)
	}
	o.srv.secrets = locked
	wantBackupCode(t, o.schedule(openSchedule(true)), http.StatusServiceUnavailable, "vault_locked")
	o.srv.secrets = vault
	if !o.passSaved() || o.state().Schedule.NoPassphrase {
		t.Fatal("a locked vault let the schedule change")
	}
	// To none: the passphrase goes, in the same request.
	rec := o.schedule(openSchedule(true))
	wantStatus(t, rec, http.StatusOK)
	st := decodeJSONBody[backupStateJSON](t, rec)
	if !st.Schedule.NoPassphrase || st.Schedule.PassphraseSet || o.passSaved() {
		t.Errorf("after none: no_passphrase %v, passphrase_set %v, saved %v", st.Schedule.NoPassphrase, st.Schedule.PassphraseSet, o.passSaved())
	}
	if n := o.count(`SELECT count(*) FROM audit_log WHERE action = 'backup.schedule' AND json_extract(details, '$.no_passphrase') = 1 AND json_extract(details, '$.passphrase_removed') = 1`); n != 1 {
		t.Errorf("backup.schedule lines with the passphrase removed = %d", n)
	}
	// Saved again as none, with the vault locked: it works (nothing to read).
	o.srv.secrets = locked
	wantStatus(t, o.schedule(openSchedule(true)), http.StatusOK)
	o.srv.secrets = vault
	// Back to a passphrase without one: passphrase_required; with one: ok.
	back := openSchedule(true)
	delete(back, "no_passphrase")
	wantBackupCode(t, o.schedule(back), http.StatusBadRequest, "passphrase_required")
	wantStatus(t, o.schedule(onSchedule()), http.StatusOK)
	if !o.passSaved() || o.state().Schedule.NoPassphrase {
		t.Error("back to a passphrase: not saved")
	}
}

// The folder without a passphrase: the schedule is read first (R7), the
// vault never (it may be locked), the list and the audit say "none".
func TestAdminBackupFolderOpen(t *testing.T) {
	o := newOpenBackupEnv(t)
	wantStatus(t, o.schedule(openSchedule(true)), http.StatusOK)
	locked, err := secrets.Open(t.Context(), o.db, slog.New(slog.DiscardHandler), filepath.Join(t.TempDir(), "missing.key"))
	if err != nil {
		t.Fatal(err)
	}
	vault := o.srv.secrets
	o.srv.secrets = locked
	wantStatus(t, o.runNow(), http.StatusAccepted)
	o.srv.secrets = vault
	st := o.state()
	if st.Last == nil || !st.Last.OK {
		t.Fatalf("last = %+v", st.Last)
	}
	if len(st.Archives) != 1 || st.Archives[0].Protection != serverbackup.ProtectionNone {
		t.Fatalf("archives = %+v", st.Archives)
	}
	if n := o.count(`SELECT count(*) FROM audit_log WHERE action = 'backup.folder' AND json_extract(details, '$.protection') = 'none'`); n != 1 {
		t.Errorf("backup.folder lines with protection none = %d", n)
	}

	// While it runs, the schedule goes back to a passphrase: the PUT does
	// not wait, the running backup stays open, the next one has the
	// passphrase.
	o.srv.now = func() time.Time { return time.Now().Add(2 * time.Second) }
	o.during = func() {
		wantStatus(t, o.schedule(onSchedule()), http.StatusOK)
	}
	wantStatus(t, o.runNow(), http.StatusAccepted)
	o.during = nil
	if n := o.count(`SELECT count(*) FROM audit_log WHERE action = 'backup.folder' AND json_extract(details, '$.protection') = 'none'`); n != 2 {
		t.Errorf("the running backup did not stay open: %d lines none", n)
	}
	o.srv.now = func() time.Time { return time.Now().Add(4 * time.Second) }
	writes := o.fake.writes
	wantStatus(t, o.runNow(), http.StatusAccepted)
	if o.fake.writes != writes+1 || o.opens != 2 {
		t.Errorf("the next backup: writes %d (was %d), opens %d", o.fake.writes, writes, o.opens)
	}
	if n := o.count(`SELECT count(*) FROM audit_log WHERE action = 'backup.folder' AND json_extract(details, '$.protection') = 'passphrase'`); n != 1 {
		t.Errorf("backup.folder lines with protection passphrase = %d", n)
	}
	// The list: the old ones keep their label; the fake passphrase archive
	// has no age header: unknown.
	got := map[string]int{}
	for _, a := range o.state().Archives {
		got[a.Protection]++
	}
	if got[serverbackup.ProtectionNone] != 1 || got[backupProtectionUnknown] != 1 {
		t.Errorf("protections = %v (keep 2)", got)
	}
}

// orrby backup --no-passphrase (BackupToFileOpen): an open file; its audit
// says so.
func TestBackupToFileOpen(t *testing.T) {
	o := newOpenBackupEnv(t)
	out := filepath.Join(t.TempDir(), "open.orrby")
	if _, _, err := o.srv.BackupToFileOpen(t.Context(), out, nil); err != nil {
		t.Fatal(err)
	}
	if p := archiveProtection(out); p != serverbackup.ProtectionNone {
		t.Errorf("protection = %q", p)
	}
	if n := o.count(`SELECT count(*) FROM audit_log WHERE action = 'backup.download' AND json_extract(details, '$.mode') = 'command' AND json_extract(details, '$.protection') = 'none'`); n != 1 {
		t.Errorf("command lines with protection none = %d", n)
	}
	if _, _, err := o.srv.BackupToFile(t.Context(), filepath.Join(t.TempDir(), "x.orrby"), "", nil); !errors.Is(err, ErrBackupPassphrase) {
		t.Errorf("BackupToFile with \"\" = %v, want ErrBackupPassphrase", err)
	}
	if o.opens != 1 {
		t.Errorf("opens = %d", o.opens)
	}
}

func TestRestoreErrorOfPassphraseNeeded(t *testing.T) {
	ae := restoreErrorOf(fmt.Errorf("read: %w", serverbackup.ErrPassphraseNeeded))
	if ae == nil || ae.code != "backup_passphrase_needed" || ae.status != http.StatusBadRequest {
		t.Errorf("restoreErrorOf(ErrPassphraseNeeded) = %+v", ae)
	}
}

// markRestoredDB writes the address chosen and the protection in the
// restored database; the first start puts the protection on "restore
// done" and removes it.
func TestMarkRestoredDB(t *testing.T) {
	path := restoredDB(t, map[string]string{restoreBaseURLSetting: "https://old.example.com"})
	if err := markRestoredDB(t.Context(), path, restorePrep{protection: serverbackup.ProtectionNone, baseURL: "https://files.example.com"}); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	got := func(key string) string {
		var v string
		if err := conn.QueryRowContext(t.Context(), `SELECT value FROM settings WHERE key = ?`, key).Scan(&v); err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		return v
	}
	if got(restoreBaseURLSetting) != "https://files.example.com" || got(restoreProtectionKey) != "none" {
		t.Fatalf("base_url %q, protection %q", got(restoreBaseURLSetting), got(restoreProtectionKey))
	}
	// Keep the backup's address: "" leaves it.
	kept := restoredDB(t, map[string]string{restoreBaseURLSetting: "https://old.example.com"})
	if err := markRestoredDB(t.Context(), kept, restorePrep{protection: serverbackup.ProtectionPassphrase}); err != nil {
		t.Fatal(err)
	}
	kconn, err := db.Open(kept)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = kconn.Close() }()
	var v string
	if err := kconn.QueryRowContext(t.Context(), `SELECT value FROM settings WHERE key = ?`, restoreBaseURLSetting).Scan(&v); err != nil || v != "https://old.example.com" {
		t.Errorf("kept: base_url %q, %v", v, err)
	}
	if _, err := PauseOffsiteAfterRestore(t.Context(), conn, slog.New(slog.DiscardHandler), "", audit.Event{At: time.Now(), Action: audit.BackupRestore}); err != nil {
		t.Fatal(err)
	}
	if got(restoreProtectionKey) != "" {
		t.Error("the protection mark stayed")
	}
	var n int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'backup.restore' AND json_extract(details, '$.protection') = 'none'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("backup.restore lines with protection none = %d, %v", n, err)
	}
}
