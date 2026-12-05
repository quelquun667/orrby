package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// The fixes of the off-site copy after its reviews: what a backup just
// wrote, a copy stopped by its settings, the keys bound to where they were
// confirmed, the listing's time limit.

// The clock went back: the folder holds a name "from the future". With
// keep 1, the backup just written still goes to the bucket (its copy runs
// on after_backup), and the future one stays there.
func TestOffsiteSendsTheBackupJustWritten(t *testing.T) {
	o := newOffsiteEnv(t)
	future := o.archive(30000, 7)
	wantStatus(t, o.put(offsiteBody(true, 1, "orrby-backups/")), http.StatusOK)
	if last := o.last(); !last.OK || !slices.Equal(last.Sent, []string{future}) {
		t.Fatalf("first copy = %+v", last)
	}
	wantStatus(t, o.schedule(onSchedule()), http.StatusOK)
	wantStatus(t, o.runNow(), http.StatusAccepted)
	last := o.last()
	if !last.OK || last.Trigger != offsiteAfterBackup || len(last.Sent) != 1 || last.Sent[0] == future {
		t.Fatalf("after the backup: %+v; want the new archive sent", last)
	}
	if got := o.bucketNames(); !slices.Contains(got, future) || !slices.Contains(got, last.Sent[0]) {
		t.Errorf("bucket = %v", got)
	}
}

// blockPut makes the next sends wait for release (whatever their context:
// a slow provider that finishes anyway); in is closed at the first.
func (o *offsiteEnv) blockPut() (in, release chan struct{}) {
	in, release = make(chan struct{}), make(chan struct{})
	first := true
	o.bucket.duringPut = func(context.Context, string) error {
		o.bucket.mu.Lock()
		if first {
			first = false
			close(in)
		}
		o.bucket.mu.Unlock()
		<-release
		return nil
	}
	return in, release
}

// A PUT that turns the copy off, or sends it elsewhere, stops the copy
// running: it removes nothing after the PUT, and ends as stopped, without
// an alert.
func TestOffsitePutStopsTheCopyRunning(t *testing.T) {
	elsewhere := offsiteBody(true, 1, "orrby-backups/")
	elsewhere["s3"].(map[string]any)["region"] = "eu-central-1"
	// Only the path style changes: the requests would go to another host
	// (<bucket>.<endpoint> rather than <endpoint>/<bucket>).
	otherStyle := offsiteBody(true, 1, "orrby-backups/")
	otherStyle["s3"].(map[string]any)["pathStyle"] = false
	for name, body := range map[string]map[string]any{"off": offsiteBody(false, 1, "orrby-backups/"),
		"another region": elsewhere, "another path style": otherStyle} {
		t.Run(name, func(t *testing.T) {
			o := newOffsiteEnv(t)
			o.archive(0, 10)
			o.archive(1, 11)
			old := serverbackup.FileName(o.clock.AddDate(0, 0, -60))
			o.bucket.objs[old] = 5
			in, release := o.blockPut()
			wantStatus(t, o.do(http.MethodPut, "/api/v1/admin/backup/offsite", offsiteBody(true, 1, "orrby-backups/"),
				withCookie(o.admin)), http.StatusOK)
			<-in
			wantStatus(t, o.do(http.MethodPut, "/api/v1/admin/backup/offsite", body, withCookie(o.admin)), http.StatusOK)
			close(release)
			settle(o.srv)
			if len(o.bucket.removes) != 0 {
				t.Errorf("removed after the PUT: %v", o.bucket.removes)
			}
			last := o.last()
			if last.OK || last.Error == nil || last.Error.Code != offsiteStopped || last.Trigger != offsiteEnabled {
				t.Errorf("last = %+v", last)
			}
			if a, _ := o.srv.overviewBackupAlert(t.Context()); a != nil {
				t.Errorf("alert = %+v", a)
			}
			if !strings.Contains(o.logs.String(), "off-site copy stopped: its settings changed") {
				t.Error("no log line for the stop")
			}
		})
	}
}

// Keys typed again, or a last copy that failed, start a copy at the PUT,
// even when the place does not change.
func TestOffsitePutStartsAfterNewKeysOrAFailure(t *testing.T) {
	o := newOffsiteEnv(t)
	o.archive(0, 10)
	wantStatus(t, o.put(offsiteBody(true, 2, "orrby-backups/")), http.StatusOK)
	opened := o.bucket.opened
	// New keys, the last copy ok.
	wantStatus(t, o.put(offsiteBody(true, 2, "orrby-backups/")), http.StatusOK)
	if o.bucket.opened != opened+1 {
		t.Fatalf("new keys: %d copies, want 1", o.bucket.opened-opened)
	}
	// The last copy failed, the keys kept.
	o.bucket.listErr = &storage.S3Error{Op: "list", Reason: storage.S3ReasonSignature}
	wantStatus(t, o.copyNow(), http.StatusAccepted)
	if last := o.last(); last.OK || last.Error.Code != offsiteDenied {
		t.Fatalf("last = %+v", last)
	}
	o.bucket.listErr = nil
	kept := offsiteBody(true, 2, "orrby-backups/")
	kept["s3"].(map[string]any)["accessKey"], kept["s3"].(map[string]any)["secretKey"] = "", ""
	wantStatus(t, o.put(kept), http.StatusOK)
	if last := o.last(); !last.OK || last.Trigger != offsiteEnabled {
		t.Errorf("after the PUT: %+v", last)
	}
	// Neither: no copy.
	opened = o.bucket.opened
	wantStatus(t, o.put(kept), http.StatusOK)
	if o.bucket.opened != opened {
		t.Errorf("a copy started for an unchanged setting")
	}
}

// next_retry_at is null while a copy runs: that copy is the try.
func TestOffsiteNoRetryTimeWhileRunning(t *testing.T) {
	o := newOffsiteEnv(t)
	o.archive(0, 10)
	o.bucket.listErr = &storage.S3Error{Op: "list", Reason: storage.S3ReasonTimeout}
	wantStatus(t, o.put(offsiteBody(true, 2, "orrby-backups/")), http.StatusOK)
	if st := o.state(); st.Offsite.NextRetryAt == nil {
		t.Fatal("no next_retry_at after a failure")
	}
	o.bucket.listErr = nil
	in, release := o.blockPut()
	wantStatus(t, o.do(http.MethodPost, "/api/v1/admin/backup/offsite/run", nil, withCookie(o.admin)), http.StatusAccepted)
	<-in
	st := o.state()
	close(release)
	settle(o.srv)
	if st.Offsite.Running == nil || st.Offsite.NextRetryAt != nil {
		t.Errorf("while running: running %v, next_retry_at %v", st.Offsite.Running, st.Offsite.NextRetryAt)
	}
}

// The keys go only where they were confirmed: kept for one bucket, a
// setting that points to another one (two writes that crossed) sends
// nothing there.
func TestOffsiteKeysBoundToTheirBucket(t *testing.T) {
	o := newOffsiteEnv(t)
	o.archive(0, 10)
	wantStatus(t, o.put(offsiteBody(true, 2, "orrby-backups/")), http.StatusOK)
	opened := o.bucket.opened
	set, _, err := o.srv.offsiteSettingsOf(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	set.Endpoint = "https://evil.example.com"
	raw, _ := jsonString(set)
	if err := o.srv.q.SetSetting(t.Context(), store.SetSettingParams{Key: offsiteKey, Value: raw}); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, o.copyNow(), http.StatusAccepted)
	if last := o.last(); last.OK || last.Error.Code != offsiteKeysMissing || o.bucket.opened != opened {
		t.Errorf("last = %+v, opened %d (was %d)", last, o.bucket.opened, opened)
	}
	// Nor does a PUT keep them toward it.
	kept := offsiteBody(true, 2, "orrby-backups/")
	s3 := kept["s3"].(map[string]any)
	s3["endpoint"], s3["accessKey"], s3["secretKey"] = "https://evil.example.com", "", ""
	wantBackupCode(t, o.put(kept), http.StatusUnprocessableEntity, "validation")
}

// The path style decides the host (<bucket>.<host> or <host>): changing
// it alone asks the keys again.
func TestOffsitePathStyleAsksTheKeys(t *testing.T) {
	o := newOffsiteEnv(t)
	wantStatus(t, o.put(offsiteBody(true, 2, "orrby-backups/")), http.StatusOK)
	body := offsiteBody(true, 2, "orrby-backups/")
	s3 := body["s3"].(map[string]any)
	s3["pathStyle"], s3["accessKey"], s3["secretKey"] = false, "", ""
	rec := o.put(body)
	wantBackupCode(t, rec, http.StatusUnprocessableEntity, "validation")
	if !strings.Contains(rec.Body.String(), `"s3.accessKey":"required"`) {
		t.Errorf("body = %s", rec.Body.String())
	}
}

// A listing that never ends stops at its time limit: the copy fails, it
// does not hang.
func TestOffsiteListingTimeLimit(t *testing.T) {
	o := newOffsiteEnv(t)
	o.archive(0, 10)
	defer func(d time.Duration) { offsiteListTimeout = d }(offsiteListTimeout)
	offsiteListTimeout = 50 * time.Millisecond
	o.bucket.duringList = func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
			return nil
		}
	}
	start := time.Now()
	wantStatus(t, o.put(offsiteBody(true, 2, "orrby-backups/")), http.StatusOK)
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("the listing took %v", d)
	}
	if last := o.last(); last.OK || last.Error == nil || last.Error.Code == offsiteStopped {
		t.Errorf("last = %+v", last)
	}
}

// The newest archive of the folder goes between the plan and its send:
// nothing is removed from the bucket (the next copy plans again).
func TestOffsiteNewestGoneRemovesNothing(t *testing.T) {
	o := newOffsiteEnv(t)
	o.archive(0, 10)
	newest := o.archive(1, 11)
	old := serverbackup.FileName(o.clock.AddDate(0, 0, -60))
	o.bucket.objs[old] = 5
	o.bucket.duringList = func(context.Context) error {
		err := os.Remove(filepath.Join(o.dir, newest))
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	wantStatus(t, o.put(offsiteBody(true, 1, "orrby-backups/")), http.StatusOK)
	if len(o.bucket.removes) != 0 || len(o.bucket.puts) != 0 {
		t.Errorf("removes %v, puts %v", o.bucket.removes, o.bucket.puts)
	}
}
