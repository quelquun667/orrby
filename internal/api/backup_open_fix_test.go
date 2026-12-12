package api

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"filippo.io/age"

	"github.com/quelquun667/orrby/internal/agecrypt"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverbackup"
)

// The checks asked by #94's data review: the bytes a bucket gets, the
// copy's and the schedule's journal, the bucket's list, a locked vault
// that never had a passphrase, and a schedule saved while a backup reads
// its own.

// ageArchive writes the folder's archive of day d: an age file without a
// passphrase (open) or with one (a low work factor: the header is what
// counts here).
func (o *offsiteEnv) ageArchive(d int, open bool) string {
	o.t.Helper()
	name := serverbackup.FileName(o.clock.AddDate(0, 0, d-30))
	f, err := os.OpenFile(filepath.Join(o.dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: a name made here, in the test's own folder
	if err != nil {
		o.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var w io.WriteCloser
	if open {
		w, err = agecrypt.EncryptOpen(f)
	} else {
		var r *age.ScryptRecipient
		if r, err = age.NewScryptRecipient(backupPass); err == nil {
			r.SetWorkFactor(10)
			w, err = age.Encrypt(f, r)
		}
	}
	if err != nil {
		o.t.Fatal(err)
	}
	// More than the 4 KiB the protection is read from, so that a copy
	// that starts after it differs.
	body := make([]byte, 3*4096+d)
	for i := range body {
		body[i] = byte(i * (d + 7)) //nolint:gosec // G115: test filler, the wrap is wanted
	}
	if _, err := w.Write(body); err != nil {
		o.t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		o.t.Fatal(err)
	}
	return name
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // G304: the test's own file
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// The bucket gets each archive byte for byte, though its protection is
// read first (R9); the copy's line counts the open one; the bucket's list
// says each one's protection, and "unknown" for a list saved by an older
// version.
func TestOffsiteCopySendsTheArchivesWhole(t *testing.T) {
	o := newOffsiteEnv(t)
	open := o.ageArchive(1, true)
	locked := o.ageArchive(2, false)
	wantStatus(t, o.put(offsiteBody(true, 3, "p/")), http.StatusOK)
	if last := o.last(); !last.OK || len(last.Sent) != 2 {
		t.Fatalf("last copy = %+v", last)
	}
	o.bucket.mu.Lock()
	sums := map[string]string{}
	for n, s := range o.bucket.sums {
		sums[n] = s
	}
	o.bucket.mu.Unlock()
	for _, n := range []string{open, locked} {
		if want := sha256File(t, filepath.Join(o.dir, n)); sums[n] != want {
			t.Errorf("%s: the bucket got %q, the file is %q", n, sums[n], want)
		}
	}
	if n := o.count(`SELECT json_extract(details, '$.unprotected') FROM audit_log WHERE action = ? ORDER BY id DESC LIMIT 1`,
		string(audit.BackupOffsiteCopy)); n != 1 {
		t.Errorf("unprotected = %d, want 1", n)
	}
	prot := func() map[string]string {
		t.Helper()
		st := o.state()
		if st.Offsite.Bucket == nil {
			t.Fatal("no bucket list")
		}
		out := map[string]string{}
		for _, a := range st.Offsite.Bucket.Archives {
			out[a.Name] = a.Protection
		}
		return out
	}
	if got := prot(); got[open] != serverbackup.ProtectionNone || got[locked] != serverbackup.ProtectionPassphrase {
		t.Errorf("bucket list = %v", got)
	}
	// The list as a version before 1.8.0 saved it: no protection.
	if _, err := o.db.ExecContext(t.Context(), `UPDATE settings SET value = json_remove(value, '$.archives[0].protection', '$.archives[1].protection') WHERE key = ?`,
		offsiteBucketKey); err != nil {
		t.Fatal(err)
	}
	if got := prot(); got[open] != backupProtectionUnknown || got[locked] != backupProtectionUnknown {
		t.Errorf("an older list = %v, want unknown", got)
	}
}

func lastScheduleRemoved(b *backupEnv) int {
	b.t.Helper()
	return b.count(`SELECT json_extract(details, '$.passphrase_removed') FROM audit_log WHERE action = ? ORDER BY id DESC LIMIT 1`,
		string(audit.BackupSchedule))
}

// passphrase_removed says whether one was there to remove.
func TestBackupScheduleSaysWhatWasRemoved(t *testing.T) {
	o := newOpenBackupEnv(t)
	wantStatus(t, o.schedule(openSchedule(true)), http.StatusOK)
	if n := lastScheduleRemoved(o.backupEnv); n != 0 {
		t.Errorf("none saved: passphrase_removed = %d", n)
	}
	wantStatus(t, o.schedule(onSchedule()), http.StatusOK)
	wantStatus(t, o.schedule(openSchedule(true)), http.StatusOK)
	if n := lastScheduleRemoved(o.backupEnv); n != 1 || o.passSaved() {
		t.Errorf("one saved: passphrase_removed = %d, still saved %v", n, o.passSaved())
	}
}

// The vault locked: a server that never had a passphrase goes to "none"
// (its row is not there, nothing is opened); one that has a passphrase
// gets 503 vault_locked, and nothing changes (R6).
func TestBackupScheduleNoneWithTheVaultLocked(t *testing.T) {
	o := newOpenBackupEnv(t)
	vault := o.srv.secrets
	// Another secret, so that the vault without its key is locked.
	if err := vault.Put(t.Context(), "test.other", secrets.NewValue("x")); err != nil {
		t.Fatal(err)
	}
	locked, err := secrets.Open(t.Context(), o.db, slog.New(slog.DiscardHandler), filepath.Join(t.TempDir(), "missing.key"))
	if err != nil {
		t.Fatal(err)
	}
	if !locked.Locked() {
		t.Fatal("the vault is not locked")
	}
	o.srv.secrets = locked
	wantStatus(t, o.schedule(openSchedule(true)), http.StatusOK)
	if st := o.state().Schedule; !st.NoPassphrase || !st.Enabled {
		t.Fatalf("schedule = %+v", st)
	}
	if n := lastScheduleRemoved(o.backupEnv); n != 0 {
		t.Errorf("passphrase_removed = %d", n)
	}
	// A passphrase saved, then the vault locked again.
	o.srv.secrets = vault
	wantStatus(t, o.schedule(onSchedule()), http.StatusOK)
	o.srv.secrets = locked
	wantBackupCode(t, o.schedule(openSchedule(true)), http.StatusServiceUnavailable, "vault_locked")
	o.srv.secrets = vault
	if !o.passSaved() || o.state().Schedule.NoPassphrase {
		t.Error("a locked vault let a saved passphrase go")
	}
}

// A schedule that goes to "none" between the backup's read of the schedule
// and of the passphrase: the backup does not fail for the passphrase gone,
// it goes without one, as the schedule now says.
func TestBackupToFolderScheduleSavedBetweenItsReads(t *testing.T) {
	o := newOpenBackupEnv(t)
	wantStatus(t, o.schedule(onSchedule()), http.StatusOK)
	code := 0
	o.srv.testHookBackupModeRead = func() {
		o.srv.testHookBackupModeRead = nil
		code = o.schedule(openSchedule(true)).Code
	}
	writes := o.fake.writes
	wantStatus(t, o.runNow(), http.StatusAccepted)
	if code != http.StatusOK {
		t.Fatalf("the PUT in between = %d", code)
	}
	st := o.state()
	if st.Last == nil || !st.Last.OK {
		t.Fatalf("last = %+v", st.Last)
	}
	if o.opens != 1 || o.fake.writes != writes {
		t.Errorf("opens %d, passphrase writes %d (was %d)", o.opens, o.fake.writes, writes)
	}
	if n := o.count(`SELECT count(*) FROM audit_log WHERE action = 'backup.folder' AND json_extract(details, '$.protection') = 'none'`); n != 1 {
		t.Errorf("backup.folder lines with protection none = %d", n)
	}
}

// ORRBY_BASE_URL set, the restore's state and its preview say so: the
// wizard then asks nothing about the address (#95's review).
func TestRestoreSaysTheAddressComesFromEnv(t *testing.T) {
	re := newRestoreEnv(t)
	re.archive(goodBackup, "good")
	type fromEnv struct {
		FromEnv *bool `json:"base_url_from_env"`
	}
	read := func() (state, preview *bool) {
		t.Helper()
		rec := re.do(http.MethodGet, "/api/v1/setup/restore", nil)
		wantStatus(t, rec, http.StatusOK)
		state = decodeInto[fromEnv](t, rec).FromEnv
		rec = re.do(http.MethodPost, "/api/v1/setup/restore/manifest", folderSource(goodBackup))
		wantStatus(t, rec, http.StatusOK)
		return state, decodeInto[fromEnv](t, rec).FromEnv
	}
	if s, p := read(); s == nil || p == nil || *s || *p {
		t.Errorf("without ORRBY_BASE_URL: state %v, preview %v", s, p)
	}
	re.useBaseURL("https://files.example.com")
	if s, p := read(); s == nil || p == nil || !*s || !*p {
		t.Errorf("with ORRBY_BASE_URL: state %v, preview %v", s, p)
	}
}
