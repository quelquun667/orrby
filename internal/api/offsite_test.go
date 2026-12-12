package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/netguard"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// The off-site copy (issue #54): its pure rules, then the copy against a
// fake bucket, then its routes.

const (
	offsiteAccess = "AKOFFSITEACCESS0042"            //nolint:gosec // a test key
	offsiteSecret = "offsite-secret-key-do-not-leak" //nolint:gosec // a test key
)

func TestOffsiteRules(t *testing.T) {
	id := func(ep, b, p string) storage.S3Identity {
		return storage.S3Identity{Endpoint: ep, Bucket: b, Prefix: p}
	}
	a := id("https://s3.example.com", "b", "orrby-backups/")

	t.Run("keep", func(t *testing.T) {
		for keep, bad := range map[int]bool{0: true, 1: false, 14: false, 365: false, 366: true, -3: true} {
			if got := offsiteKeepError(keep) != nil; got != bad {
				t.Errorf("keep %d refused = %v", keep, got)
			}
		}
	})
	// Where the keys go: the prefix aside.
	kf := func(ep, b string) offsiteKeysFor { return offsiteKeysFor{Endpoint: ep, Bucket: b} }
	t.Run("keys required", func(t *testing.T) {
		a := kf(a.Endpoint, a.Bucket)
		if !offsiteKeysRequired(a, false, a) {
			t.Error("nothing saved: keys not required")
		}
		if offsiteKeysRequired(a, true, offsiteKeysFor{Endpoint: a.Endpoint, Bucket: a.Bucket, Region: "elsewhere-1"}) {
			t.Error("another region asks the keys again")
		}
		// The path style decides the host the keys go to.
		for _, next := range []offsiteKeysFor{kf("https://other.example.com", "b"), kf(a.Endpoint, "c"),
			{Endpoint: a.Endpoint, Bucket: a.Bucket, PathStyle: true}} {
			if !offsiteKeysRequired(a, true, next) {
				t.Errorf("saved keys allowed toward %+v", next)
			}
		}
	})
	t.Run("validate", func(t *testing.T) {
		a := kf(a.Endpoint, a.Bucket)
		other := kf("https://evil.example.com", "b")
		for _, c := range []struct {
			name   string
			in     offsiteKeysInput
			keys   offsiteKeys
			fields []string
		}{
			{"new keys", offsiteKeysInput{Enabled: true, Prefix: "p/", AccessKey: "a", SecretKey: "s", Next: a}, offsiteKeysNew, nil},
			{"kept", offsiteKeysInput{Enabled: true, Prefix: "p/", Saved: a, HasSaved: true, Next: a, Stored: true}, offsiteKeysKeep, nil},
			{"kept, none stored", offsiteKeysInput{Enabled: true, Prefix: "p/", Saved: a, HasSaved: true, Next: a}, 0, []string{"s3.accessKey", "s3.secretKey"}},
			{"elsewhere", offsiteKeysInput{Enabled: true, Prefix: "p/", Saved: a, HasSaved: true, Next: other, Stored: true}, 0, []string{"s3.accessKey", "s3.secretKey"}},
			{"elsewhere, off", offsiteKeysInput{Prefix: "p/", Saved: a, HasSaved: true, Next: other, Stored: true}, offsiteKeysDrop, nil},
			{"off, same", offsiteKeysInput{Prefix: "p/", Saved: a, HasSaved: true, Next: a, Stored: true}, offsiteKeysKeep, nil},
			{"access only", offsiteKeysInput{Enabled: true, Prefix: "p/", AccessKey: "a", Next: a}, 0, []string{"s3.secretKey"}},
			{"secret only", offsiteKeysInput{Prefix: "p/", SecretKey: "s", Next: a}, 0, []string{"s3.accessKey"}},
			{"no prefix", offsiteKeysInput{Enabled: true, AccessKey: "a", SecretKey: "s", Next: a}, offsiteKeysNew, []string{"s3.prefix"}},
		} {
			keys, fields := validateOffsiteSettings(c.in)
			var names []string
			for k, v := range fields {
				if v != auth.FieldRequired {
					t.Errorf("%s: %s = %s", c.name, k, v)
				}
				names = append(names, k)
			}
			slices.Sort(names)
			if !slices.Equal(names, c.fields) || (len(c.fields) == 0 && keys != c.keys) {
				t.Errorf("%s: keys %v fields %v, want %v %v", c.name, keys, names, c.keys, c.fields)
			}
		}
	})
	t.Run("overlap", func(t *testing.T) {
		st := id(a.Endpoint, "b", "orrby/")
		for _, c := range []struct {
			isS3          bool
			copies        storage.S3Identity
			overlap, same bool
		}{
			{true, id(a.Endpoint, "b", "orrby/"), true, true},
			{true, id(a.Endpoint, "b", "orrby/backups/"), true, true},
			{true, id(a.Endpoint, "b", ""), true, true},
			{true, id(a.Endpoint, "b", "orrby-backups/"), false, true},
			{true, id(a.Endpoint, "c", "orrby/"), false, false},
			{true, id("https://other.example.com", "b", "orrby/"), false, false},
			{false, id(a.Endpoint, "b", "orrby/"), false, false},
		} {
			o, s := offsiteOverlap(c.isS3, st, c.copies)
			if o != c.overlap || s != c.same {
				t.Errorf("%+v (s3 %v): overlap %v same %v", c.copies, c.isS3, o, s)
			}
		}
	})
	t.Run("due", func(t *testing.T) {
		now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
		for _, c := range []struct {
			name string
			in   offsiteDueInput
			want string
		}{
			{"off", offsiteDueInput{Pending: offsiteNow, Now: now}, ""},
			{"pending", offsiteDueInput{Enabled: true, Pending: offsiteNow, Now: now}, offsiteNow},
			{"backup running", offsiteDueInput{Enabled: true, BackupRunning: true, Pending: offsiteNow, Now: now}, ""},
			{"copy running", offsiteDueInput{Enabled: true, CopyRunning: true, Pending: offsiteNow, Now: now}, ""},
			{"ok", offsiteDueInput{Enabled: true, LastEnd: now.Add(-48 * time.Hour), Now: now}, ""},
			{"failed 59 min ago", offsiteDueInput{Enabled: true, LastFailed: true, LastEnd: now.Add(-59 * time.Minute), Now: now}, ""},
			{"failed an hour ago", offsiteDueInput{Enabled: true, LastFailed: true, LastEnd: now.Add(-time.Hour), Now: now}, offsiteRetry},
			{"catch-up not yet", offsiteDueInput{Enabled: true, LastFailed: true, LastEnd: now, CatchUpAt: now.Add(time.Second), Now: now}, ""},
			{"catch-up", offsiteDueInput{Enabled: true, LastFailed: true, LastEnd: now, CatchUpAt: now, Now: now}, offsiteRetry},
		} {
			got, ok := offsiteDue(c.in)
			if got != c.want || ok != (c.want != "") {
				t.Errorf("%s: %q %v, want %q", c.name, got, ok, c.want)
			}
		}
	})
	t.Run("alert", func(t *testing.T) {
		if offsiteAlertAfter(true, false, false) != backupAlertClear || offsiteAlertAfter(false, false, true) != backupAlertSet ||
			offsiteAlertAfter(false, true, true) != backupAlertKeep || offsiteAlertAfter(false, false, false) != backupAlertKeep {
			t.Error("offsiteAlertAfter")
		}
	})
	t.Run("codes", func(t *testing.T) {
		for err, want := range map[error]string{
			&storage.S3Error{Reason: storage.S3ReasonRefused}:                                                 offsiteUnreachable,
			&storage.S3Error{Reason: storage.S3ReasonNotS3}:                                                   offsiteUnreachable,
			&storage.S3Error{Reason: storage.S3ReasonSignature}:                                               offsiteDenied,
			&storage.S3Error{Reason: storage.S3ReasonWrongRegion}:                                             offsiteNoBucket,
			fmt.Errorf("x: %w", storage.ErrArchiveSize):                                                       offsiteSizeMismatch,
			&storage.S3Error{Reason: storage.S3ReasonOther, Err: fmt.Errorf("dial: %w", netguard.ErrBlocked)}: offsiteUnreachable,
			// Only the text of netguard, from a service: not a refusal of ours.
			&storage.S3Error{Reason: storage.S3ReasonOther, Detail: netguard.ErrBlocked.Error() + ": 169.254.169.254"}: offsiteFailed,
			fmt.Errorf("list: %w", storage.ErrListTooLong):                                                             offsiteFailed,
			errors.New("disk on fire"): offsiteFailed,
		} {
			if got := offsiteCodeOf(err); got != want {
				t.Errorf("%v: %s, want %s", err, got, want)
			}
		}
	})
}

// fakeOffsite is a bucket in memory.
type fakeOffsite struct {
	mu        sync.Mutex
	objs      map[string]int64
	putErr    map[string]error
	removeErr map[string]error
	listErr   error
	duringPut func(ctx context.Context, name string) error
	// duringList runs before each listing (no lock held).
	duringList func(ctx context.Context) error
	puts       []string
	removes    []string
	aborts     []string
	cfg        storage.S3Config
	opened     int
	// sums is the SHA-256 (hex) of the size bytes each Put read from
	// where the file stood, as a real upload would.
	sums map[string]string
}

func newFakeOffsite() *fakeOffsite {
	return &fakeOffsite{objs: map[string]int64{}, putErr: map[string]error{}, removeErr: map[string]error{},
		sums: map[string]string{}}
}

func (f *fakeOffsite) List(ctx context.Context, _ int) ([]storage.ArchiveObject, bool, error) {
	if f.duringList != nil {
		if err := f.duringList(ctx); err != nil {
			return nil, false, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, false, f.listErr
	}
	var out []storage.ArchiveObject
	for n, size := range f.objs {
		out = append(out, storage.ArchiveObject{Name: n, Size: size})
	}
	slices.SortFunc(out, func(a, b storage.ArchiveObject) int { return strings.Compare(a.Name, b.Name) })
	return out, false, nil
}

func (f *fakeOffsite) Put(ctx context.Context, name string, file *os.File, size int64, sent func(int64)) error {
	if f.duringPut != nil {
		if err := f.duringPut(ctx, name); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.puts = append(f.puts, name)
	if err := f.putErr[name]; err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil || info.Size() != size {
		return fmt.Errorf("fake put: size %d, file %v: %w", size, info, err)
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(file, size)); err != nil {
		return fmt.Errorf("fake put: read: %w", err)
	}
	f.sums[name] = hex.EncodeToString(h.Sum(nil))
	sent(size)
	f.objs[name] = size
	return nil
}

func (f *fakeOffsite) Remove(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removes = append(f.removes, name)
	if err := f.removeErr[name]; err != nil {
		return err
	}
	delete(f.objs, name)
	return nil
}

func (f *fakeOffsite) AbortUploads(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.aborts = append(f.aborts, name)
	return nil
}

type offsiteEnv struct {
	*backupEnv
	bucket *fakeOffsite
}

// newOffsiteEnv is a backup env whose off-site copies go to a fake bucket,
// with a storage test that passes.
func newOffsiteEnv(t *testing.T) *offsiteEnv {
	t.Helper()
	b := newBackupEnv(t)
	f := newFakeOffsite()
	b.srv.backups.offsite.open = func(cfg storage.S3Config) (offsiteBucket, error) {
		f.mu.Lock()
		f.cfg, f.opened = cfg, f.opened+1
		f.mu.Unlock()
		return f, nil
	}
	b.srv.lookupIP = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("203.0.113.10")}, nil
	}
	b.srv.checker.TestS3 = func(context.Context, storage.S3Config) storage.S3TestReport { return storage.S3TestReport{} }
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return &offsiteEnv{backupEnv: b, bucket: f}
}

func offsiteBody(enabled bool, keep int, prefix string) map[string]any {
	return map[string]any{"enabled": enabled, "keep": keep, "s3": map[string]any{
		"endpoint": "https://s3.example.com", "region": "eu-west-1", "bucket": "copies", "prefix": prefix,
		"pathStyle": true, "accessKey": offsiteAccess, "secretKey": offsiteSecret}}
}

func (o *offsiteEnv) put(body map[string]any) *httptestRecorder {
	rec := o.do(http.MethodPut, "/api/v1/admin/backup/offsite", body, withCookie(o.admin))
	settle(o.srv)
	return rec
}

func (o *offsiteEnv) copyNow() *httptestRecorder {
	rec := o.do(http.MethodPost, "/api/v1/admin/backup/offsite/run", nil, withCookie(o.admin))
	settle(o.srv)
	return rec
}

// archive writes the folder's archive of day d (size bytes).
func (o *offsiteEnv) archive(d, size int) string {
	o.t.Helper()
	name := serverbackup.FileName(o.clock.AddDate(0, 0, d-30))
	if err := os.WriteFile(filepath.Join(o.dir, name), make([]byte, size), 0o600); err != nil {
		o.t.Fatal(err)
	}
	return name
}

func (o *offsiteEnv) last() offsiteLastJSON {
	o.t.Helper()
	st := o.state()
	if st.Offsite.Last == nil {
		o.t.Fatal("no last copy")
	}
	return *st.Offsite.Last
}

func (o *offsiteEnv) bucketNames() []string {
	o.bucket.mu.Lock()
	defer o.bucket.mu.Unlock()
	var out []string
	for n := range o.bucket.objs {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// The plan run: the keep newest go, the bucket's oldest go away, a second
// copy does nothing; only backup names are touched.
func TestOffsiteCopyRunsThePlan(t *testing.T) {
	o := newOffsiteEnv(t)
	var names []string
	for d := range 4 {
		names = append(names, o.archive(d, 10+d))
	}
	if err := os.WriteFile(filepath.Join(o.dir, "manual.orrby"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := serverbackup.FileName(o.clock.AddDate(0, 0, -60))
	o.bucket.objs[old] = 5
	o.bucket.objs["notes.orrby"] = 7 // not a backup's name: never removed
	wantStatus(t, o.put(offsiteBody(true, 2, "orrby-backups/")), http.StatusOK)
	last := o.last()
	if !last.OK || last.Trigger != offsiteEnabled || !slices.Equal(last.Sent, []string{names[3], names[2]}) ||
		!slices.Equal(last.Removed, []string{old}) {
		t.Fatalf("last = %+v", last)
	}
	if got, want := o.bucketNames(), []string{"notes.orrby", names[2], names[3]}; !slices.Equal(got, want) {
		t.Errorf("bucket = %v, want %v", got, want)
	}
	if o.bucket.cfg.AccessKey.Reveal() != offsiteAccess || o.bucket.cfg.Prefix != "orrby-backups/" {
		t.Errorf("the copy did not use the saved keys and prefix: %q", o.bucket.cfg.Prefix)
	}
	// Each name sent or removed had its multipart uploads aborted first.
	for _, n := range []string{names[3], names[2], old} {
		if !slices.Contains(o.bucket.aborts, n) {
			t.Errorf("no abort for %s", n)
		}
	}
	st := o.state()
	if st.Offsite.Bucket == nil || len(st.Offsite.Bucket.Archives) != 2 || st.Offsite.Bucket.Archives[0].Name != names[3] {
		t.Errorf("bucket seen = %+v", st.Offsite.Bucket)
	}
	puts := len(o.bucket.puts)
	wantStatus(t, o.copyNow(), http.StatusAccepted)
	if last := o.last(); !last.OK || last.Trigger != offsiteNow || len(last.Sent)+len(last.Removed) != 0 || len(o.bucket.puts) != puts {
		t.Errorf("second copy = %+v, puts %d", last, len(o.bucket.puts))
	}
}

// The newest archive's send fails: nothing is removed, the copy fails.
func TestOffsiteNewestFailsRemovesNothing(t *testing.T) {
	o := newOffsiteEnv(t)
	o.archive(0, 10)
	newest := o.archive(1, 11)
	old := serverbackup.FileName(o.clock.AddDate(0, 0, -60))
	o.bucket.objs[old] = 5
	o.bucket.putErr[newest] = &storage.S3Error{Op: "put", Reason: storage.S3ReasonRefused}
	wantStatus(t, o.put(offsiteBody(true, 1, "orrby-backups/")), http.StatusOK)
	last := o.last()
	if last.OK || last.Error == nil || last.Error.Code != offsiteUnreachable || len(o.bucket.removes) != 0 {
		t.Fatalf("last = %+v, removes %v", last, o.bucket.removes)
	}
	if !strings.Contains(o.logs.String(), `"msg":"off-site copy failed"`) {
		t.Error("no WARN line")
	}
	if st := o.state(); st.Offsite.NextRetryAt == nil || !st.Offsite.NextRetryAt.Equal(last.end().Add(time.Hour)) {
		t.Errorf("next_retry_at = %v", st.Offsite.NextRetryAt)
	}
}

// An older send fails: the others go on, the removes happen, the copy
// fails with that send's code.
func TestOffsiteOlderFailsStillRemoves(t *testing.T) {
	o := newOffsiteEnv(t)
	older := o.archive(0, 10)
	newest := o.archive(1, 11)
	old := serverbackup.FileName(o.clock.AddDate(0, 0, -60))
	o.bucket.objs[old] = 5
	o.bucket.putErr[older] = &storage.S3Error{Op: "put", Reason: storage.S3ReasonDenied}
	wantStatus(t, o.put(offsiteBody(true, 2, "orrby-backups/")), http.StatusOK)
	last := o.last()
	if last.OK || last.Error.Code != offsiteDenied || !slices.Equal(last.Sent, []string{newest}) || !slices.Equal(last.Removed, []string{old}) {
		t.Fatalf("last = %+v", last)
	}
}

// A removal the provider refuses is a warning, not a failure.
func TestOffsiteRemoveRefused(t *testing.T) {
	o := newOffsiteEnv(t)
	o.archive(0, 10)
	old := serverbackup.FileName(o.clock.AddDate(0, 0, -60))
	o.bucket.objs[old] = 5
	o.bucket.removeErr[old] = fmt.Errorf("delete: ObjectLocked: %w", storage.ErrRemoveRefused)
	wantStatus(t, o.put(offsiteBody(true, 1, "orrby-backups/")), http.StatusOK)
	last := o.last()
	if !last.OK || len(last.Warnings) != 1 || last.Warnings[0] != (offsiteWarningJSON{Name: old, Code: offsiteRemoveRefusedW}) {
		t.Fatalf("last = %+v", last)
	}
	if !strings.Contains(o.logs.String(), `"msg":"off-site copy: the provider refused to remove an old archive"`) {
		t.Error("no WARN line")
	}
}

// The rotation removes an archive of the plan during the copy: skipped,
// no error.
func TestOffsiteArchiveGoneDuringCopy(t *testing.T) {
	o := newOffsiteEnv(t)
	older := o.archive(0, 10)
	newest := o.archive(1, 11)
	o.bucket.duringPut = func(_ context.Context, name string) error {
		if name == newest {
			return os.Remove(filepath.Join(o.dir, older))
		}
		return nil
	}
	wantStatus(t, o.put(offsiteBody(true, 2, "orrby-backups/")), http.StatusOK)
	if last := o.last(); !last.OK || !slices.Equal(last.Sent, []string{newest}) {
		t.Fatalf("last = %+v", last)
	}
}

// setStorageS3 makes the server's own files live on S3 (the settings only).
func (o *offsiteEnv) setStorageS3(prefix string) {
	o.t.Helper()
	for k, v := range map[string]string{storage.SettingKind: storage.KindS3, storage.SettingS3Endpoint: "https://S3.example.com/",
		storage.SettingS3Bucket: "copies", storage.SettingS3Prefix: prefix} {
		if err := o.srv.q.SetSetting(o.t.Context(), store.SetSettingParams{Key: k, Value: v}); err != nil {
			o.t.Fatal(err)
		}
	}
}

// The copy never goes under the server's files: refused at PUT, and at the
// copy when the storage changed since.
func TestOffsiteOverlap(t *testing.T) {
	o := newOffsiteEnv(t)
	o.archive(0, 10)
	o.setStorageS3("orrby/")
	for _, p := range []string{"orrby/", "orrby/backups/"} {
		wantBackupCode(t, o.put(offsiteBody(true, 2, p)), http.StatusBadRequest, offsiteOverlaps)
	}
	wantBackupCode(t, o.put(offsiteBody(true, 2, "")), http.StatusUnprocessableEntity, "validation")
	wantStatus(t, o.put(offsiteBody(true, 2, "orrby-backups/")), http.StatusOK)
	if st := o.state(); !st.Offsite.SameBucketAsStorage || st.Offsite.Last == nil || !st.Offsite.Last.OK {
		t.Errorf("state = %+v", st.Offsite)
	}
	o.setStorageS3("")
	puts := len(o.bucket.puts)
	wantStatus(t, o.copyNow(), http.StatusAccepted)
	if last := o.last(); last.OK || last.Error.Code != offsiteOverlaps || len(o.bucket.puts) != puts {
		t.Errorf("last = %+v", last)
	}
}

// The alert: set by a failed copy while on, cleared by a success or by
// turning the copy off; the backup's own alert shows first.
func TestOffsiteAlert(t *testing.T) {
	o := newOffsiteEnv(t)
	o.archive(0, 10)
	o.bucket.listErr = &storage.S3Error{Op: "list", Reason: storage.S3ReasonNoBucket}
	wantStatus(t, o.put(offsiteBody(true, 2, "orrby-backups/")), http.StatusOK)
	alert := func() *overviewBackupAlertJSON {
		rec := o.do(http.MethodGet, "/api/v1/admin/overview", nil, withCookie(o.admin))
		wantStatus(t, rec, http.StatusOK)
		var ov struct {
			Alert *overviewBackupAlertJSON `json:"backup_alert"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
			t.Fatal(err)
		}
		return ov.Alert
	}
	if a := alert(); a == nil || a.Kind != backupAlertOffsite || a.Error.Code != offsiteNoBucket {
		t.Fatalf("alert = %+v", a)
	}
	// The backup's alert first.
	raw, _ := jsonString(backupAlertJSON{At: o.clock, Error: backupErrorJSON{Code: "backup_failed", Message: "x"}})
	if err := o.srv.q.SetSetting(t.Context(), store.SetSettingParams{Key: backupAlertKey, Value: raw}); err != nil {
		t.Fatal(err)
	}
	if a := alert(); a == nil || a.Kind != backupAlertBackup {
		t.Errorf("alert = %+v", a)
	}
	if _, err := o.srv.q.DeleteSetting(t.Context(), backupAlertKey); err != nil {
		t.Fatal(err)
	}
	o.bucket.listErr = nil
	wantStatus(t, o.copyNow(), http.StatusAccepted)
	if a := alert(); a != nil {
		t.Errorf("alert after a success = %+v", a)
	}
	o.bucket.listErr = &storage.S3Error{Op: "list", Reason: storage.S3ReasonSignature}
	wantStatus(t, o.copyNow(), http.StatusAccepted)
	if a := alert(); a == nil || a.Error.Code != offsiteDenied {
		t.Fatalf("alert = %+v", a)
	}
	wantStatus(t, o.put(offsiteBody(false, 2, "orrby-backups/")), http.StatusOK)
	if a := alert(); a != nil {
		t.Errorf("alert once off = %+v", a)
	}
}

// Never two copies, never one while a backup runs; an ask waits for the
// tick where nothing runs. A backup to the folder starts a copy after it.
func TestOffsiteExclusion(t *testing.T) {
	o := newOffsiteEnv(t)
	o.archive(0, 10)
	wantStatus(t, o.put(offsiteBody(true, 2, "orrby-backups/")), http.StatusOK)
	job, _ := o.srv.backups.start(backupKindDownload, o.clock)
	wantBackupCode(t, o.copyNow(), http.StatusConflict, "backup_running")
	if o.srv.askOffsite(t.Context(), offsiteAfterBackup) {
		t.Fatal("a copy started during a backup")
	}
	o.srv.backups.finish(job)
	if !o.srv.askOffsite(t.Context(), "") {
		t.Fatal("the pending ask did not start")
	}
	settle(o.srv)
	if last := o.last(); last.Trigger != offsiteAfterBackup {
		t.Errorf("trigger = %s", last.Trigger)
	}

	// A copy running: 409, and asks at the same time start one copy.
	release := make(chan struct{})
	o.bucket.duringPut = func(context.Context, string) error { <-release; return nil }
	o.archive(1, 11)
	started := 0
	var wg sync.WaitGroup
	var mu sync.Mutex
	for range 8 {
		wg.Go(func() {
			if o.srv.askOffsite(t.Context(), offsiteNow) {
				mu.Lock()
				started++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if started != 1 {
		t.Errorf("%d copies started at once", started)
	}
	wantBackupCode(t, o.do(http.MethodPost, "/api/v1/admin/backup/offsite/run", nil, withCookie(o.admin)), http.StatusConflict, "offsite_running")
	close(release)
	settle(o.srv)
	o.bucket.duringPut = nil
	// The asks made during that copy were kept: one more copy.
	if !o.srv.askOffsite(t.Context(), "") {
		t.Error("the ask kept during the copy did not start")
	}
	settle(o.srv)

	// After a backup to the folder ("Run now").
	wantStatus(t, o.schedule(onSchedule()), http.StatusOK)
	wantStatus(t, o.runNow(), http.StatusAccepted)
	if last := o.last(); last.Trigger != offsiteAfterBackup || len(last.Sent) != 1 {
		t.Errorf("after a backup: %+v", last)
	}
	wantStatus(t, o.put(offsiteBody(false, 2, "orrby-backups/")), http.StatusOK)
	wantBackupCode(t, o.copyNow(), http.StatusConflict, "offsite_off")
}

// The catch-up at start and the hourly retry after a failure.
func TestOffsiteRetry(t *testing.T) {
	o := newOffsiteEnv(t)
	o.archive(0, 10)
	o.bucket.listErr = &storage.S3Error{Op: "list", Reason: storage.S3ReasonTimeout}
	wantStatus(t, o.put(offsiteBody(true, 2, "orrby-backups/")), http.StatusOK)
	end := o.last().end()
	o.srv.offsiteCatchUp(t.Context(), end)
	o.clock = end.Add(backupCatchUpDelay - time.Second)
	if o.srv.askOffsite(t.Context(), "") {
		t.Fatal("caught up too soon")
	}
	o.clock = end.Add(backupCatchUpDelay)
	if !o.srv.askOffsite(t.Context(), "") {
		t.Fatal("no catch-up")
	}
	settle(o.srv)
	last := o.last()
	if last.Trigger != offsiteRetry || last.OK {
		t.Fatalf("last = %+v", last)
	}
	o.clock = last.end().Add(59 * time.Minute)
	if o.srv.askOffsite(t.Context(), "") {
		t.Fatal("retried before the hour")
	}
	o.clock = last.end().Add(time.Hour)
	o.bucket.listErr = nil
	if !o.srv.askOffsite(t.Context(), "") {
		t.Fatal("no hourly retry")
	}
	settle(o.srv)
	if last := o.last(); !last.OK || last.Trigger != offsiteRetry {
		t.Errorf("last = %+v", last)
	}
	if o.srv.askOffsite(t.Context(), "") {
		t.Error("a copy after a success")
	}
}

// Orrby stops during a copy: recorded as stopped, no alert, an audit line.
func TestOffsiteStoppedByShutdown(t *testing.T) {
	o := newOffsiteEnv(t)
	o.archive(0, 10)
	in := make(chan struct{})
	o.bucket.duringPut = func(ctx context.Context, _ string) error {
		close(in)
		<-ctx.Done()
		return ctx.Err()
	}
	rec := o.do(http.MethodPut, "/api/v1/admin/backup/offsite", offsiteBody(true, 2, "orrby-backups/"), withCookie(o.admin))
	wantStatus(t, rec, http.StatusOK)
	<-in
	o.srv.life.close()
	last := o.last()
	if last.OK || last.Error == nil || last.Error.Code != offsiteStopped {
		t.Fatalf("last = %+v", last)
	}
	if a, _ := o.srv.overviewBackupAlert(t.Context()); a != nil {
		t.Errorf("alert = %+v", a)
	}
	all, _ := o.auditPage(o.admin, "")
	events := slices.DeleteFunc(all, func(e auditEventJSON) bool { return e.Action != "backup.offsite_copy" })
	if len(events) != 1 || !strings.Contains(string(events[0].Details), `"reason":"stopped"`) {
		t.Errorf("audit = %+v", events)
	}
	if strings.Contains(o.logs.String(), `"msg":"off-site copy failed"`) {
		t.Error("a WARN for a stop")
	}
}

// The keys: kept for the same endpoint and bucket, asked again elsewhere,
// dropped when the copy is turned off pointing elsewhere; the vault locked.
func TestOffsitePutKeys(t *testing.T) {
	o := newOffsiteEnv(t)
	wantBackupCode(t, o.put(map[string]any{"enabled": true, "keep": 0, "s3": map[string]any{}}), http.StatusBadRequest, "invalid_keep")
	wantStatus(t, o.put(offsiteBody(true, 3, "orrby-backups/")), http.StatusOK)
	noKeys := func(enabled bool, endpoint, bucket, prefix string) map[string]any {
		body := offsiteBody(enabled, 3, prefix)
		s3 := body["s3"].(map[string]any)
		s3["endpoint"], s3["bucket"], s3["accessKey"], s3["secretKey"] = endpoint, bucket, "", ""
		return body
	}
	st := decodeJSONBody[backupStateJSON](t, o.put(noKeys(true, "https://s3.example.com", "copies", "elsewhere/")))
	if !st.Offsite.S3.AccessKeySet || st.Offsite.S3.Prefix != "elsewhere/" {
		t.Errorf("kept keys: %+v", st.Offsite.S3)
	}
	for _, body := range []map[string]any{noKeys(true, "https://evil.example.com", "copies", "p/"), noKeys(true, "https://s3.example.com", "other", "p/")} {
		rec := o.put(body)
		wantBackupCode(t, rec, http.StatusUnprocessableEntity, "validation")
		if !strings.Contains(rec.Body.String(), `"s3.accessKey":"required"`) || !strings.Contains(rec.Body.String(), `"s3.secretKey":"required"`) {
			t.Errorf("body = %s", rec.Body.String())
		}
	}
	one := offsiteBody(true, 3, "p/")
	one["s3"].(map[string]any)["secretKey"] = ""
	if rec := o.put(one); !strings.Contains(rec.Body.String(), `"s3.secretKey":"required"`) || strings.Contains(rec.Body.String(), "s3.accessKey") {
		t.Errorf("one key: %s", rec.Body.String())
	}
	st = decodeJSONBody[backupStateJSON](t, o.put(noKeys(false, "https://evil.example.com", "copies", "p/")))
	if st.Offsite.S3.AccessKeySet || st.Offsite.S3.SecretKeySet || st.Offsite.Enabled {
		t.Errorf("keys kept toward another endpoint: %+v", st.Offsite)
	}
	wantBackupCode(t, o.put(noKeys(true, "https://evil.example.com", "copies", "p/")), http.StatusUnprocessableEntity, "validation")
	// A failing probe saves nothing.
	o.srv.checker.TestS3 = func(context.Context, storage.S3Config) storage.S3TestReport {
		return storage.S3TestReport{Steps: []storage.S3StepResult{{Step: storage.S3StepCredentials, Outcome: storage.S3Failed, Reason: storage.S3ReasonAccessKey}}}
	}
	wantBackupCode(t, o.put(offsiteBody(true, 3, "q/")), http.StatusUnprocessableEntity, "storage_test_failed")
	if st := o.state(); st.Offsite.S3.Prefix != "p/" {
		t.Errorf("saved after a failed probe: %+v", st.Offsite.S3)
	}
	o.srv.secrets = nil
	wantBackupCode(t, o.put(offsiteBody(true, 3, "p/")), http.StatusServiceUnavailable, "vault_locked")
}

// Keys that may not list the bucket pass the storage test, but the copy
// lists its prefix every time: turning the copy on with them is refused, with
// a finding that says why, and nothing is saved. Turned off, nothing is
// tested.
func TestOffsiteListDeniedRefused(t *testing.T) {
	o := newOffsiteEnv(t)
	o.put(offsiteBody(true, 3, "p/"))
	var steps []storage.S3StepResult
	for _, st := range []storage.S3Step{storage.S3StepReach, storage.S3StepClock, storage.S3StepCredentials,
		storage.S3StepBucket, storage.S3StepWrite, storage.S3StepRead, storage.S3StepDelete} {
		steps = append(steps, storage.S3StepResult{Step: st, Outcome: storage.S3OK})
	}
	o.srv.checker.TestS3 = func(context.Context, storage.S3Config) storage.S3TestReport {
		return storage.S3TestReport{Steps: steps, ClockKnown: true, ListDenied: true}
	}
	rec := o.put(offsiteBody(true, 5, "q/"))
	wantBackupCode(t, rec, http.StatusUnprocessableEntity, "storage_test_failed")
	var body struct {
		Error struct {
			Findings []checkup.Finding `json:"findings"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, f := range body.Error.Findings {
		if f.ID == "s3.bucket" && f.Status == checkup.Problem && f.Reason == checkup.ReasonListDenied {
			found = true
		}
	}
	if !found {
		t.Errorf("no s3.bucket list_denied problem in %s", rec.Body.String())
	}
	if st := o.state(); st.Offsite.S3.Prefix != "p/" || st.Offsite.Keep != 3 || !st.Offsite.Enabled {
		t.Errorf("saved after a refused listing: %+v", st.Offsite)
	}
	// Off: nothing to list, the setting is saved.
	wantStatus(t, o.put(offsiteBody(false, 5, "q/")), http.StatusOK)
	// The storage test of the same keys stays ok.
	if f := o.srv.testS3(t.Context(), storage.S3Config{}); !noProblem(f) {
		t.Errorf("storage findings with a refused listing: %+v", f)
	}
}

// The keys are never in a response, the audit log or the server's log,
// even through a failed copy.
func TestOffsiteKeysNeverShown(t *testing.T) {
	o := newOffsiteEnv(t)
	o.archive(0, 10)
	o.bucket.listErr = &storage.S3Error{Op: "list", Reason: storage.S3ReasonSignature, Detail: "SignatureDoesNotMatch"}
	var bodies strings.Builder
	for _, rec := range []*httptestRecorder{o.put(offsiteBody(true, 2, "orrby-backups/")), o.copyNow(),
		o.do(http.MethodGet, "/api/v1/admin/backup", nil, withCookie(o.admin)),
		o.do(http.MethodGet, "/api/v1/admin/overview", nil, withCookie(o.admin)),
		o.do(http.MethodGet, "/api/v1/admin/audit", nil, withCookie(o.admin))} {
		bodies.WriteString(rec.Body.String())
	}
	if !strings.Contains(bodies.String(), "backup.offsite_settings") || !strings.Contains(bodies.String(), "backup.offsite_copy") {
		t.Fatal("no audit lines to look into")
	}
	for _, key := range []string{offsiteAccess, offsiteSecret} {
		if strings.Contains(bodies.String(), key) || strings.Contains(o.logs.String(), key) {
			t.Errorf("key %s shown", key)
		}
	}
}
