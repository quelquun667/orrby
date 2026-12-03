package checkup

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

func TestDiskFindings(t *testing.T) {
	const tib = 1024 * GiB
	for _, tc := range []struct {
		name        string
		total, free int64
		local       bool
		want        Status
		reason      string
		size        Status // "" when disk.size must be absent
	}{
		{"plenty", 100 * GiB, 60 * GiB, true, OK, "", OK},
		{"under 10 % is low", 100 * GiB, 9 * GiB, true, Warning, "low", OK},
		{"under 5 % is very low", 100 * GiB, 4 * GiB, true, Problem, "very_low", OK},
		{"just at the warning limit is fine", 100 * GiB, 10 * GiB, true, OK, "", OK},
		{"floor of 2 GiB on a small disk", 16 * GiB, GiB, true, Problem, "very_low", Warning},
		{"floor of 10 GiB on a small disk", 16 * GiB, 9 * GiB, true, Warning, "low", Warning},
		{"small partition with room left", 16 * GiB, 15 * GiB, true, OK, "", Warning},
		{"big disk: 30 GiB free is low, not very low", 20 * tib, 30 * GiB, true, Warning, "low", OK},
		{"big disk: caps at 50 GiB", 20 * tib, 51 * GiB, true, OK, "", OK},
		{"big disk: caps at 20 GiB", 20 * tib, 19 * GiB, true, Problem, "very_low", OK},
		{"S3: no disk.size", 16 * GiB, 15 * GiB, false, OK, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := DiskFindings(DiskUsage{Total: tc.total, Free: tc.free}, "/data", tc.local)
			if got[0].ID != "disk.free" || got[0].Status != tc.want || got[0].Reason != tc.reason {
				t.Errorf("disk.free = %s %q, want %s %q", got[0].Status, got[0].Reason, tc.want, tc.reason)
			}
			if tc.size == "" {
				if len(got) != 1 {
					t.Errorf("got %d findings, want disk.free only", len(got))
				}
				return
			}
			if len(got) != 2 || got[1].ID != "disk.size" || got[1].Status != tc.size {
				t.Errorf("disk.size = %+v, want status %s", got[1:], tc.size)
			}
		})
	}
}

func TestDiskFindingsParams(t *testing.T) {
	f := DiskFindings(DiskUsage{Total: 300 * GiB, Free: 20 * GiB}, "/data", true)[0]
	if f.Params["freeBytes"] != 20*GiB || f.Params["totalBytes"] != 300*GiB ||
		f.Params["freePercent"] != 6.7 || f.Params["path"] != "/data" {
		t.Errorf("params = %v", f.Params)
	}
}

func TestRunMeasuresTheDataDir(t *testing.T) {
	var measured string
	c := Checker{
		Disk: func(path string) (DiskUsage, error) {
			measured = path
			return DiskUsage{Total: 100 * GiB, Free: 4 * GiB}, nil
		},
		Now: func() time.Time { return time.Date(2026, 11, 15, 20, 0, 0, 0, time.UTC) },
	}
	rep := c.Run(context.Background(), Input{DataDir: "/srv/orrby", Storage: storage.Status{Kind: storage.KindLocal, State: storage.StateReady}})
	if measured != "/srv/orrby" {
		t.Errorf("measured %q, want the data dir", measured)
	}
	ids := []string{"disk.free", "disk.size", "data.writable", "data.owner", "secrets.key", "https.certificate", "proxy.trusted"}
	if len(rep.Findings) != len(ids) {
		t.Fatalf("got %d findings, want %d: %+v", len(rep.Findings), len(ids), rep.Findings)
	}
	for i, id := range ids {
		if rep.Findings[i].ID != id {
			t.Errorf("finding %d is %s, want %s", i, rep.Findings[i].ID, id)
		}
	}
	if rep.Findings[0].Status != Problem || !rep.CheckedAt.Equal(c.Now()) {
		t.Errorf("first finding %+v at %v", rep.Findings[0], rep.CheckedAt)
	}
}

func TestRunDiskMeasureFails(t *testing.T) {
	c := Checker{Disk: func(string) (DiskUsage, error) { return DiskUsage{}, errors.New("no statfs") }}
	rep := c.Run(context.Background(), Input{DataDir: "/data", Storage: storage.Status{Kind: storage.KindS3, State: storage.StateKeysMissing}})
	if f := rep.Findings[0]; f.ID != "disk.free" || f.Status != Unchecked || f.Reason != "measure_failed" {
		t.Errorf("disk.free = %+v", f)
	}
	// With S3: no disk.size; keys that cannot be read are one s3.keys problem.
	if f := rep.Findings[1]; f.ID != "data.writable" {
		t.Errorf("second finding = %s, want data.writable", f.ID)
	}
	found := false
	for _, f := range rep.Findings {
		if f.ID == "s3.keys" {
			found = f.Status == Problem && f.Reason == "keys_missing"
		}
	}
	if !found {
		t.Errorf("no s3.keys problem in %+v", rep.Findings)
	}
}

func TestS3Findings(t *testing.T) {
	step := func(s storage.S3Step, o storage.S3Outcome, reason string) storage.S3StepResult {
		return storage.S3StepResult{Step: s, Outcome: o, Reason: reason}
	}
	for _, tc := range []struct {
		name   string
		skew   time.Duration
		status Status
	}{
		{"in sync", 20 * time.Second, OK},
		{"a minute behind", -time.Minute, Warning},
		{"ten minutes ahead", 10 * time.Minute, Problem},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := S3Findings(storage.S3TestReport{
				Steps: []storage.S3StepResult{
					step(storage.S3StepReach, storage.S3OK, ""),
					step(storage.S3StepClock, storage.S3OK, ""),
					step(storage.S3StepCredentials, storage.S3Failed, storage.S3ReasonSignature),
					step(storage.S3StepBucket, storage.S3Skipped, ""),
				},
				ClockSkew: tc.skew, ClockKnown: true,
			})
			if got[1].ID != "s3.clock" || got[1].Status != tc.status ||
				got[1].Params["skewSeconds"] != int64(tc.skew/time.Second) {
				t.Errorf("s3.clock = %+v", got[1])
			}
			if got[2].Status != Problem || got[2].Reason != "signature" || got[3].Reason != "skipped" {
				t.Errorf("credentials, bucket = %+v, %+v", got[2], got[3])
			}
		})
	}
}
