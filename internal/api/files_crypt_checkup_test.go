package api

import (
	"testing"

	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// checkupInput gives the checkup the files_crypt row with S3 in effect, and
// never in the wizard's unsaved S3 choice over the local disk.
func TestCheckupInputFilesCrypt(t *testing.T) {
	s3 := storage.Status{Kind: storage.KindS3, State: storage.StateReady}

	local, _ := newCryptEnv(t, storage.KindLocal, nil)
	in, err := local.srv.checkupInput(t.Context(), s3, &storage.S3Config{Bucket: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if in.FilesCrypt != nil || in.Guards != nil {
		t.Errorf("the local disk in effect: FilesCrypt %+v, Guards %+v", in.FilesCrypt, in.Guards)
	}

	e, _ := newCryptEnv(t, storage.KindS3, nil)
	in, err = e.srv.checkupInput(t.Context(), s3, &storage.S3Config{})
	if err != nil {
		t.Fatal(err)
	}
	if in.FilesCrypt == nil || in.FilesCrypt.State != filecrypt.StateOff || in.FilesCrypt.KeyPrepared {
		t.Fatalf("a new server: FilesCrypt %+v", in.FilesCrypt)
	}

	// Prepared, not started (A-M3): the checkup says so.
	e.exec(`UPDATE files_crypt SET key_id = '0123456789abcdef'`)
	in, err = e.srv.checkupInput(t.Context(), s3, &storage.S3Config{})
	if err != nil {
		t.Fatal(err)
	}
	if in.FilesCrypt == nil || !in.FilesCrypt.KeyPrepared || in.FilesCrypt.RecoveryShown {
		t.Fatalf("prepared: FilesCrypt %+v", in.FilesCrypt)
	}
	if f := checkup.FilesCryptFindings(*in.FilesCrypt, in.Guards); f[0].Status != checkup.Warning || f[0].Reason != "pending" {
		t.Errorf("prepared: %+v", f)
	}

	// On, paused for 2 problems, the key shown: every field is the row's.
	e.exec(`UPDATE files_crypt SET state = 'encrypting', recovery_shown_at = 5, problems_count = 2`)
	e.exec(`UPDATE files_crypt SET paused = 1, pause_reason = 'problems'`)
	in, err = e.srv.checkupInput(t.Context(), s3, &storage.S3Config{})
	if err != nil {
		t.Fatal(err)
	}
	want := checkup.FilesCrypt{State: filecrypt.StateEncrypting, KeyPrepared: true, Paused: true,
		PauseReason: filecrypt.PauseProblems, Problems: 2, RecoveryShown: true}
	if in.FilesCrypt == nil || *in.FilesCrypt != want {
		t.Errorf("encrypting: FilesCrypt %+v, want %+v", in.FilesCrypt, want)
	}
	// The overview passes an empty config: no guards, so no network.
	if in.Guards != nil {
		t.Errorf("guards read with an empty config: %+v", in.Guards)
	}
}

// With the saved config and the files not off, the guards of the bucket in
// effect are read (MinIO: an unversioned bucket, nothing kept).
func TestCheckupInputGuardsMinIO(t *testing.T) {
	e, _ := newCryptEnv(t, storage.KindS3, minioCryptBackend(t))
	s3 := storage.Status{Kind: storage.KindS3, State: storage.StateReady}
	cfg := &storage.S3Config{Bucket: "saved"}
	in, err := e.srv.checkupInput(t.Context(), s3, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if in.Guards != nil {
		t.Errorf("guards read while off: %+v", in.Guards)
	}
	e.exec(`UPDATE files_crypt SET key_id = '0123456789abcdef', state = 'encrypting'`)
	e.exec(`UPDATE files_crypt SET state = 'on'`)
	in, err = e.srv.checkupInput(t.Context(), s3, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if in.Guards == nil || in.Guards.Versioning != filecrypt.VersioningOff {
		t.Fatalf("guards = %+v, want an unversioned bucket", in.Guards)
	}
	if f := checkup.FilesCryptFindings(*in.FilesCrypt, in.Guards); len(f) != 2 || f[1].Status != checkup.OK {
		t.Errorf("findings = %+v", f)
	}
}
