package history

import (
	"errors"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
)

// The trial on a real storage, the deletions for good and the sweep are in
// internal/api (history_keep_test.go): they need the server's cleanup.

func TestDefaultUnquotedMax(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		s3   bool
		disk uint64
		want int64
	}{
		{true, 4_000_000_000_000, 50_000_000_000},         // S3: its size is unknown
		{false, 0, 50_000_000_000},                        // a disk that cannot be measured
		{false, 4_000_000_000_000, 400_000_000_000},       // 10% of 4 TB
		{false, 2_000_000_000, addon.MinUnquotedMaxBytes}, // never below 1 GB
		{false, 1 << 63, addon.MaxUnquotedMaxBytes},       // never above 1 PB
	} {
		if got := DefaultUnquotedMax(c.s3, c.disk); got != c.want {
			t.Errorf("DefaultUnquotedMax(%v, %d) = %d, want %d", c.s3, c.disk, got, c.want)
		}
	}
}

func TestQuotaCap(t *testing.T) {
	t.Parallel()
	for quota, want := range map[int64]int64{0: 0, 1: 0, 10: 5, 199: 99, 1_000_000_000: 500_000_000,
		9_000_000_000_000_000_000: 4_500_000_000_000_000_000} {
		if got := quotaCap(quota); got != want {
			t.Errorf("quotaCap(%d) = %d, want %d", quota, got, want)
		}
	}
}

func TestLargestSpace(t *testing.T) {
	t.Parallel()
	rows := []store.HistoryUnquotedSpacesBySizeRow{{SpaceID: 3, Bytes: 5}, {SpaceID: 1, Bytes: 9}, {SpaceID: 2, Bytes: 9}, {SpaceID: 4, Bytes: 0}}
	if got := largestSpace(rows); rows[got].SpaceID != 1 {
		t.Errorf("largestSpace = space %d, want 1 (the most, then the lowest id)", rows[got].SpaceID)
	}
	if got := largestSpace([]store.HistoryUnquotedSpacesBySizeRow{{SpaceID: 1}}); got != -1 {
		t.Errorf("largestSpace of empty spaces = %d, want -1", got)
	}
}

func TestCheckSettings(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	for _, c := range []struct {
		s  addon.HistorySettings
		ok bool
	}{
		{addon.HistorySettings{Retention: 30 * day}, true},
		{addon.HistorySettings{Retention: day}, true},
		{addon.HistorySettings{Retention: 365 * day, UnquotedMaxBytes: addon.MaxUnquotedMaxBytes}, true},
		{addon.HistorySettings{Retention: day - time.Second}, false},
		{addon.HistorySettings{Retention: 366 * day}, false},
		{addon.HistorySettings{Retention: day, UnquotedMaxBytes: 1}, false},
		{addon.HistorySettings{Retention: day, UnquotedMaxBytes: -1}, false},
	} {
		_, _, err := checkSettings(c.s)
		if (err == nil) != c.ok || (err != nil && !errors.Is(err, addon.ErrInvalidRequest)) {
			t.Errorf("checkSettings(%+v) error = %v, want ok %v", c.s, err, c.ok)
		}
	}
}
