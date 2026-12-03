package checkup

import (
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// With S3 the disk keeps uploads in progress only: flat thresholds, no
// percentage (decision of 15/11/2026).
func TestDiskFindingsWithS3(t *testing.T) {
	const tib = 1024 * GiB
	for _, tc := range []struct {
		name        string
		total, free int64
		want        Status
		reason      string
	}{
		{"big disk, 60 GiB free: not low with S3", 1 * tib, 60 * GiB, OK, ""},
		{"big disk, 7 GiB free", 1 * tib, 7 * GiB, Warning, "low"},
		{"small VM root, 8 GiB free", 20 * GiB, S3LowFree, OK, ""},
		{"small VM root, under 8 GiB", 20 * GiB, S3LowFree - 1, Warning, "low"},
		{"under 2 GiB: an upload cannot land", 20 * GiB, S3VeryLowFree - 1, Problem, "very_low"},
		{"big disk, 19 GiB free: not very low with S3", 20 * tib, 19 * GiB, OK, ""},
	} {
		f := DiskFindings(DiskUsage{Total: tc.total, Free: tc.free}, "/data", false)[0]
		if f.Status != tc.want || f.Reason != tc.reason {
			t.Errorf("%s: %s %q, want %s %q", tc.name, f.Status, f.Reason, tc.want, tc.reason)
		}
		if f.Params["backend"] != storage.KindS3 || f.Params["lowBytes"] != S3LowFree || f.Params["veryLowBytes"] != S3VeryLowFree {
			t.Errorf("%s: params %v", tc.name, f.Params)
		}
	}
	f := DiskFindings(DiskUsage{Total: 100 * GiB, Free: 60 * GiB}, "/data", true)[0]
	if f.Params["backend"] != storage.KindLocal || f.Params["lowBytes"] != 10*GiB || f.Params["veryLowBytes"] != 5*GiB {
		t.Errorf("local params %v", f.Params)
	}
}

// The wizard's checkup with S3 runs before the keys are stored: it reminds
// to back secret.key up all the same.
func TestSecretKeyFindingRemindsWithS3(t *testing.T) {
	f := SecretKeyFinding(Input{SecretKeyPath: "/data/secret.key", Storage: storage.Status{Kind: storage.KindS3, State: storage.StateReady}})
	if f.Status != OK || f.Params["remind"] != "backup" || f.Params["count"] != 0 {
		t.Errorf("S3, nothing stored yet: %+v", f)
	}
	f = SecretKeyFinding(Input{SecretKeyPath: "/data/secret.key", Storage: storage.Status{Kind: storage.KindLocal}})
	if f.Params["remind"] != nil {
		t.Errorf("local, nothing stored: %+v", f)
	}
}

func TestProxyFindingParams(t *testing.T) {
	seen := time.Date(2026, 11, 15, 20, 1, 2, 0, time.FixedZone("CET", 3600))
	f := ProxyFinding(nil, ProxyPeer{Addr: "172.19.0.2", Requests: 42, LastSeen: seen})
	if f.Params["peer"] != "172.19.0.2" || f.Params["requests"] != 42 || f.Params["lastSeen"] != "2026-11-15T19:01:02Z" {
		t.Errorf("params = %v", f.Params)
	}
}
