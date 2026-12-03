package api

import (
	"testing"
	"time"
)

// The transfer to the storage may keep moving for 7 days before it is
// capped: a finish blocked by a slow or intermittent S3 must not be cut
// earlier, and the stale-part abort is aligned on it (storage.StaleUploadAge).
func TestUploadFinishCapIsSevenDays(t *testing.T) {
	if want := 168 * time.Hour; uploadFinishCap != want {
		t.Fatalf("uploadFinishCap = %v, want %v", uploadFinishCap, want)
	}
	if want := 168 * time.Hour; finishedUploadRetention != want {
		t.Fatalf("finishedUploadRetention = %v, want %v", finishedUploadRetention, want)
	}
}
