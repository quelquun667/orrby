package api

import (
	"fmt"
	"testing"
	"time"
)

// A file of a mounted space is as old as its date on the disk (mtime), not as
// the day the index saw it: v.mkv was indexed just now, but written 3 years ago.
func TestStorageReportOldFilesUseTheDateOnTheDisk(t *testing.T) {
	f := newStorageFixture(t)
	threeYears := f.now.Add(-3 * 366 * 24 * time.Hour).Unix()
	f.exec(`UPDATE nodes SET mtime = ? WHERE id = 'mkv'`, threeYears)
	o := f.report(f.alexC, "?olderThan=2y&space=100").Old
	if got := fmt.Sprintf("%d %d %s", o.Files, o.Bytes, storagePlaced(o.Biggest)); got != "1 600 v.mkv" {
		t.Errorf("old files of the mounted space: %s", got)
	}
	if got := o.Biggest[0].ModifiedAt; got != time.Unix(threeYears, 0).UTC().Format(time.RFC3339) {
		t.Errorf("modifiedAt %s, want the date on the disk", got)
	}
}
