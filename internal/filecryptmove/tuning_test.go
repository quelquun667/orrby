package filecryptmove

import (
	"reflect"
	"testing"
	"time"
)

// TestTuningDefaults: every value against a number written here, never
// against its own constant.
func TestTuningDefaults(t *testing.T) {
	d := DefaultTuning()
	if d.PassWorkers != 2 {
		t.Errorf("PassWorkers = %d, want 2", d.PassWorkers)
	}
	if d.PassLot != 64 {
		t.Errorf("PassLot = %d, want 64", d.PassLot)
	}
	if d.PassMaxBytesPerSecond != 52428800 {
		t.Errorf("PassMaxBytesPerSecond = %d, want 52428800 (50 MiB/s)", d.PassMaxBytesPerSecond)
	}
	if want := []time.Duration{1 * time.Second, 5 * time.Second, 30 * time.Second}; !reflect.DeepEqual(d.Backoff, want) {
		t.Errorf("Backoff = %v, want %v", d.Backoff, want)
	}
	if d.BackupPoll != 5*time.Second {
		t.Errorf("BackupPoll = %v, want 5s", d.BackupPoll)
	}
	if d.ProgressEvery != 2*time.Second {
		t.Errorf("ProgressEvery = %v, want 2s", d.ProgressEvery)
	}
	if d.FreezeWait != 60*time.Second {
		t.Errorf("FreezeWait = %v, want 60s", d.FreezeWait)
	}
	if d.StartFreezeWait != 20*time.Second {
		t.Errorf("StartFreezeWait = %v, want 20s", d.StartFreezeWait)
	}
	if d.FinishFreezeRetry != 30*time.Second {
		t.Errorf("FinishFreezeRetry = %v, want 30s", d.FinishFreezeRetry)
	}
	if d.LoopIdle != time.Minute {
		t.Errorf("LoopIdle = %v, want 1m", d.LoopIdle)
	}
}
