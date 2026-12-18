package storagemove

import (
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestOldStorageBuiltPlain: the old S3 of a move is built by
// Factory().S3Plain, never by Factory().S3 (A-M4): it never encrypts, nor
// reads through the encryption, whatever the state of the managed storage.
// The target of a move is built by Factory().S3.
func TestOldStorageBuiltPlain(t *testing.T) {
	t.Parallel()
	v := newEnv(t, nil, storage.Status{})
	c := storage.NewCrypt()
	c.SetState(filecrypt.StateOn)
	v.h.factory = storage.NewFactory(c)
	v.setting(storage.SettingOldKind, storage.KindS3)
	for n, val := range map[string]string{
		storage.SettingOldS3Endpoint: "http://127.0.0.1:9", storage.SettingOldS3Bucket: "old-bucket",
		storage.SettingOldS3Prefix: "files/", storage.SettingOldS3PathStyle: "true",
	} {
		v.setting(n, val)
	}
	for _, n := range []string{storage.SecretS3OldAccessKey, storage.SecretS3OldSecretKey} {
		if err := v.h.Vault().Put(v.ctx, n, secrets.NewValue("old-key-value")); err != nil {
			t.Fatal(err)
		}
	}
	old, err := v.e.oldStorage(v.ctx)
	if err != nil {
		t.Fatal(err)
	}
	s3, ok := old.(*storage.S3)
	if !ok {
		t.Fatalf("old storage is %T, want *storage.S3", old)
	}
	if s3.Encrypted() {
		t.Fatal("the old S3 follows the encryption of the managed storage: build it by Factory().S3Plain")
	}
	loc, err := v.e.oldLocation(v.ctx)
	if err != nil {
		t.Fatal(err)
	}
	target, err := v.e.buildS3(v.ctx, loc, storage.SecretS3OldAccessKey, storage.SecretS3OldSecretKey, v.h.Factory().S3)
	if err != nil {
		t.Fatal(err)
	}
	if !target.Encrypted() {
		t.Fatal("an S3 built by Factory().S3 does not follow the encryption")
	}
}
