package api

import (
	"net/http"
	"slices"
	"testing"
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
