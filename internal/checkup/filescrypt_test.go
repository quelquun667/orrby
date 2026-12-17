package checkup

import (
	"context"
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// The reasons are a contract with the interface (web/src/lib/storage/
// checkup.ts): written out here, not taken from the constants.
func TestCheckupFilesCrypt(t *testing.T) {
	plain := storage.BucketGuards{Versioning: filecrypt.VersioningOff, ObjectLock: filecrypt.SettingOff, Replication: filecrypt.SettingOff}
	cases := []struct {
		name               string
		fc                 FilesCrypt
		g                  *storage.BucketGuards
		status             Status
		reason             string
		versStatus         Status
		versReason         string
		noVersionsExpected bool
	}{
		{name: "off, nothing prepared", fc: FilesCrypt{State: filecrypt.StateOff}, g: &plain, status: OK, reason: "off", versStatus: OK},
		{name: "prepared, not started", fc: FilesCrypt{State: filecrypt.StateOff, KeyPrepared: true, RecoveryShown: true},
			g: &plain, status: Warning, reason: "pending", versStatus: OK},
		{name: "prepared, key never shown", fc: FilesCrypt{State: filecrypt.StateOff, KeyPrepared: true},
			g: &plain, status: Warning, reason: "pending", versStatus: OK},
		{name: "on", fc: FilesCrypt{State: filecrypt.StateOn, KeyPrepared: true, RecoveryShown: true}, g: &plain, status: OK, versStatus: OK},
		{name: "encrypting", fc: FilesCrypt{State: filecrypt.StateEncrypting, KeyPrepared: true, RecoveryShown: true}, g: &plain, status: OK, versStatus: OK},
		{name: "decrypting", fc: FilesCrypt{State: filecrypt.StateDecrypting, KeyPrepared: true, RecoveryShown: true}, g: &plain, status: OK, reason: "decrypting", versStatus: OK},
		{name: "decrypting, paused", fc: FilesCrypt{State: filecrypt.StateDecrypting, KeyPrepared: true, RecoveryShown: true,
			Paused: true, PauseReason: filecrypt.PauseServiceDown}, g: &plain, status: Warning, reason: "paused", versStatus: OK},
		{name: "key never shown wins over problems", fc: FilesCrypt{State: filecrypt.StateEncrypting, KeyPrepared: true,
			Paused: true, PauseReason: filecrypt.PauseProblems, Problems: 1}, g: &plain, status: Warning, reason: "key_not_downloaded", versStatus: OK},
		{name: "problems win over a pause by the admin", fc: FilesCrypt{State: filecrypt.StateOn, KeyPrepared: true, RecoveryShown: true,
			Paused: true, PauseReason: filecrypt.PauseAdmin, Problems: 4}, g: &plain, status: Warning, reason: "problems", versStatus: OK},
		{name: "versioned, versions can be deleted, on", fc: FilesCrypt{State: filecrypt.StateOn, KeyPrepared: true, RecoveryShown: true},
			g:      &storage.BucketGuards{Versioning: filecrypt.VersioningSuspended, CanDeleteVersions: true, ObjectLock: filecrypt.SettingOff, Replication: filecrypt.SettingOff},
			status: OK, versStatus: OK},
		{name: "versioning unknown, on", fc: FilesCrypt{State: filecrypt.StateOn, KeyPrepared: true, RecoveryShown: true},
			g:      &storage.BucketGuards{Versioning: filecrypt.VersioningUnknown, ObjectLock: filecrypt.SettingOff, Replication: filecrypt.SettingOff},
			status: OK, versStatus: Warning, versReason: "kept"},
		{name: "on, key never shown (a restore)", fc: FilesCrypt{State: filecrypt.StateOn, KeyPrepared: true},
			g: &plain, status: Warning, reason: "key_not_downloaded", versStatus: OK},
		{name: "paused by the admin", fc: FilesCrypt{State: filecrypt.StateEncrypting, KeyPrepared: true, RecoveryShown: true,
			Paused: true, PauseReason: filecrypt.PauseAdmin}, g: &plain, status: Warning, reason: "paused", versStatus: OK},
		{name: "paused for problems", fc: FilesCrypt{State: filecrypt.StateEncrypting, KeyPrepared: true, RecoveryShown: true,
			Paused: true, PauseReason: filecrypt.PauseProblems, Problems: 3}, g: &plain, status: Warning, reason: "problems", versStatus: OK},
		{name: "on with problems left", fc: FilesCrypt{State: filecrypt.StateOn, KeyPrepared: true, RecoveryShown: true, Problems: 1},
			g: &plain, status: Warning, reason: "problems", versStatus: OK},
		{name: "versioned bucket, off", fc: FilesCrypt{State: filecrypt.StateOff},
			g: &storage.BucketGuards{Versioning: filecrypt.VersioningEnabled, CanDeleteVersions: true}, status: OK, reason: "off", versStatus: OK},
		{name: "versioned bucket, versions cannot be deleted, on", fc: FilesCrypt{State: filecrypt.StateOn, KeyPrepared: true, RecoveryShown: true},
			g:      &storage.BucketGuards{Versioning: filecrypt.VersioningEnabled, CanDeleteVersions: false, ObjectLock: filecrypt.SettingOff, Replication: filecrypt.SettingOff},
			status: OK, versStatus: Warning, versReason: "kept"},
		{name: "object lock unknown, encrypting", fc: FilesCrypt{State: filecrypt.StateEncrypting, KeyPrepared: true, RecoveryShown: true},
			g:      &storage.BucketGuards{Versioning: filecrypt.VersioningOff, ObjectLock: filecrypt.SettingUnknown, Replication: filecrypt.SettingOff},
			status: OK, versStatus: Warning, versReason: "kept"},
		{name: "replication on", fc: FilesCrypt{State: filecrypt.StateOn, KeyPrepared: true, RecoveryShown: true},
			g:      &storage.BucketGuards{Versioning: filecrypt.VersioningOff, ObjectLock: filecrypt.SettingOff, Replication: filecrypt.SettingOn},
			status: OK, versStatus: Warning, versReason: "kept"},
		{name: "guards not read (overview)", fc: FilesCrypt{State: filecrypt.StateOn, KeyPrepared: true, RecoveryShown: true},
			status: OK, noVersionsExpected: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := FilesCryptFindings(c.fc, c.g)
			if got[0].ID != "s3.encryption" || got[0].Status != c.status || got[0].Reason != c.reason {
				t.Errorf("s3.encryption = %+v, want %s %q", got[0], c.status, c.reason)
			}
			if c.noVersionsExpected {
				if len(got) != 1 {
					t.Errorf("s3.versions emitted without guards: %+v", got)
				}
				return
			}
			if len(got) != 2 || got[1].ID != "s3.versions" || got[1].Status != c.versStatus || got[1].Reason != c.versReason {
				t.Errorf("findings = %+v, want s3.versions %s %q", got, c.versStatus, c.versReason)
			}
		})
	}
}

// Run lists the encryption lines after the S3 test, only with S3 and only
// when the API gave the row.
func TestCheckupFilesCryptInRun(t *testing.T) {
	fake := Checker{
		Disk:   func(string) (DiskUsage, error) { return DiskUsage{Total: 500 * GiB, Free: 400 * GiB}, nil },
		TestS3: func(context.Context, storage.S3Config) storage.S3TestReport { return storage.S3TestReport{} },
	}
	fc := &FilesCrypt{State: filecrypt.StateOff, KeyPrepared: true}
	ids := func(in Input) map[string]Finding {
		m := map[string]Finding{}
		for _, f := range fake.Run(context.Background(), in).Findings {
			m[f.ID] = f
		}
		return m
	}
	s3 := storage.Status{Kind: storage.KindS3, State: storage.StateReady}
	got := ids(Input{DataDir: t.TempDir(), Storage: s3, S3: &storage.S3Config{}, FilesCrypt: fc})
	if f := got["s3.encryption"]; f.Status != Warning || f.Reason != "pending" {
		t.Errorf("S3 with a prepared key: s3.encryption = %+v", f)
	}
	if _, ok := got["s3.versions"]; ok {
		t.Error("s3.versions without guards")
	}
	got = ids(Input{DataDir: t.TempDir(), Storage: storage.Status{Kind: storage.KindLocal}, FilesCrypt: fc})
	if _, ok := got["s3.encryption"]; ok {
		t.Error("s3.encryption on the local disk")
	}
	got = ids(Input{DataDir: t.TempDir(), Storage: s3, S3: &storage.S3Config{}})
	if _, ok := got["s3.encryption"]; ok {
		t.Error("s3.encryption without the row (the wizard)")
	}
}
