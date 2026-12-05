package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// A PUT that turns the copy off while it lists the bucket stops it there:
// it ends as stopped, without an alert, and neither sends nor removes.
func TestOffsitePutStopsTheCopyDuringItsListing(t *testing.T) {
	o := newOffsiteEnv(t)
	// Without the stop, the listing ends by its time limit: short, so that
	// the test fails in seconds, not in the limit's 5 minutes.
	defer func(d time.Duration) { offsiteListTimeout = d }(offsiteListTimeout)
	offsiteListTimeout = 2 * time.Second
	o.archive(0, 10)
	o.archive(1, 11)
	o.bucket.objs[serverbackup.FileName(o.clock.AddDate(0, 0, -60))] = 5
	in := make(chan struct{})
	first := true
	o.bucket.duringList = func(ctx context.Context) error {
		o.bucket.mu.Lock()
		was := first
		first = false
		o.bucket.mu.Unlock()
		if was {
			close(in)
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	wantStatus(t, o.do(http.MethodPut, "/api/v1/admin/backup/offsite", offsiteBody(true, 1, "orrby-backups/"),
		withCookie(o.admin)), http.StatusOK)
	<-in
	wantStatus(t, o.put(offsiteBody(false, 1, "orrby-backups/")), http.StatusOK)
	if len(o.bucket.removes) != 0 || len(o.bucket.puts) != 0 {
		t.Errorf("removes %v, puts %v", o.bucket.removes, o.bucket.puts)
	}
	if last := o.last(); last.OK || last.Error == nil || last.Error.Code != offsiteStopped {
		t.Errorf("last = %+v", last)
	}
	if a, _ := o.srv.overviewBackupAlert(t.Context()); a != nil {
		t.Errorf("alert = %+v", a)
	}
}

// wantKeysBoundToPlace fails unless the vault of e binds the keys of the
// copy to the place its setting names: on a restored server, the bond the
// old server wrote with its keys comes back with them, and the pause, which
// changes no place, keeps it right.
func wantKeysBoundToPlace(t *testing.T, e *testEnv) {
	t.Helper()
	set, _, err := e.srv.offsiteSettingsOf(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	bound, ok, err := e.srv.offsiteKeysBound(t.Context())
	if err != nil || !ok || bound != set.keysFor() {
		t.Errorf("keys bound to %+v (%v, %v); the setting sends them to %+v", bound, ok, err, set.keysFor())
	}
}

// Two PUTs that cross, the first one held in its storage test: the second
// waits for it (putMu). Without the lock, the first one, which keeps the
// keys it read for its place, would write its place over the second one's
// keys, and the copy would send the second bucket's keys to the first. The
// two come from two administrators' sessions: the guard of one session
// already queues its own requests, and would hide the lock.
func TestOffsitePutsThatCrossKeepThePlaceWithItsKeys(t *testing.T) {
	o := newOffsiteEnv(t)
	o.createUser(o.admin, "boss", true)
	rec := o.login("boss", userPassword, false)
	wantStatus(t, rec, http.StatusOK)
	boss := sessionCookieOf(t, rec)
	o.archive(0, 10)
	wantStatus(t, o.put(offsiteBody(false, 2, "orrby-backups/")), http.StatusOK)

	in, release := make(chan struct{}), make(chan struct{})
	held := true
	o.srv.checker.TestS3 = func(context.Context, storage.S3Config) storage.S3TestReport {
		o.bucket.mu.Lock()
		hold := held
		held = false
		o.bucket.mu.Unlock()
		if hold {
			close(in)
			<-release
		}
		return storage.S3TestReport{}
	}
	// A: the same place, turned on, the keys kept.
	kept := offsiteBody(true, 2, "orrby-backups/")
	kept["s3"].(map[string]any)["accessKey"], kept["s3"].(map[string]any)["secretKey"] = "", ""
	doneA := make(chan *httptestRecorder, 1)
	go func() {
		doneA <- o.do(http.MethodPut, "/api/v1/admin/backup/offsite", kept, withCookie(o.admin))
	}()
	<-in
	// B: another bucket with its own keys, while A is held.
	other := offsiteBody(false, 2, "orrby-backups/")
	other["s3"].(map[string]any)["bucket"] = "other-copies"
	other["s3"].(map[string]any)["accessKey"] = "AKOTHERBUCKET0099"
	doneB := make(chan *httptestRecorder, 1)
	go func() {
		doneB <- o.do(http.MethodPut, "/api/v1/admin/backup/offsite", other, withCookie(boss))
	}()
	var recB *httptestRecorder
	select {
	case recB = <-doneB:
		t.Error("the second PUT ended while the first one was held")
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	wantStatus(t, <-doneA, http.StatusOK)
	if recB == nil {
		recB = <-doneB
	}
	wantStatus(t, recB, http.StatusOK)
	settle(o.srv)

	set, _, err := o.srv.offsiteSettingsOf(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	access, _, err := o.srv.offsiteKeysOf(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	bound, ok, err := o.srv.offsiteKeysBound(t.Context())
	if err != nil || !ok {
		t.Fatalf("keys bound: %v, %v", ok, err)
	}
	if set.Bucket != "other-copies" || access.Reveal() != "AKOTHERBUCKET0099" || bound != set.keysFor() {
		t.Errorf("bucket %q with the keys %q bound to %+v; want the second PUT's bucket with its keys",
			set.Bucket, access.Reveal(), bound)
	}
}
