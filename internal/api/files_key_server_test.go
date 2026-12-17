package api

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// lockVault puts a store without its secret.key in place of the server's
// (the key file lost): it is locked as long as it holds a secret.
func (e *testEnv) lockVault() *secrets.Store {
	e.t.Helper()
	if err := e.srv.secrets.Put(e.t.Context(), "test.other", secrets.NewValue("x")); err != nil {
		e.t.Fatal(err)
	}
	locked, err := secrets.Open(e.t.Context(), e.srv.db, slog.New(slog.DiscardHandler), filepath.Join(e.t.TempDir(), "lost.key"))
	if err != nil {
		e.t.Fatal(err)
	}
	if !locked.Locked() {
		e.t.Fatal("the vault is not locked")
	}
	e.srv.secrets, e.srv.resetVault, e.srv.putSecretTx = locked, locked.Reset, locked.PutTx
	return locked
}

// TestSecretsResetLockedVaultGivesTheRing (C2 and X1 of the 1.12.0
// review): secret.key lost, files encrypted. The ring is locked since the
// start (Crypt.Load on a locked vault); `orrby secrets reset
// --recovery-key` keeps the files key and hands its ring to the storage
// (SetRing): encrypted files read again without a restart. Crypt.Load is
// not called: it would also set the state from the database, which is
// the engine's (R3).
func TestSecretsResetLockedVaultGivesTheRing(t *testing.T) {
	e, admin := newCryptEnv(t, storage.KindS3, nil)
	ctx := t.Context()
	f := e.cryptOn(admin)
	e.lockVault()
	crypt := e.srv.factory.Crypt()
	if err := crypt.Load(ctx, e.srv.q, e.srv.secrets); err != nil {
		t.Fatal(err)
	}
	if id, ok := crypt.Ring().Current(); ok {
		t.Fatalf("the ring is not locked before the reset: %q", id)
	}
	if _, err := e.srv.ImportFilesKey(ctx, "test", nil); !errors.Is(err, ErrRecoveryKeyMismatch) {
		t.Fatalf("import into a locked vault, no key: %v", err)
	}
	if _, err := e.srv.ResetSecretsKeeping(ctx, "test", f.Text); err != nil {
		t.Fatal(err)
	}
	if e.srv.secrets.Locked() {
		t.Fatal("the vault is still locked after the reset")
	}
	if id, ok := crypt.Ring().Current(); !ok || id != f.KeyID {
		t.Fatalf("ring after the reset: %q %v, want %q", id, ok, f.KeyID)
	}
	if st := crypt.State(); st != filecrypt.StateOn {
		t.Fatalf("state after the reset: %s", st)
	}
	if _, err := e.srv.readFilesKey(ctx, f.KeyID); err != nil {
		t.Errorf("the files key after the reset: %v", err)
	}
}

// TestImportFilesKeyServer (C3 of the 1.12.0 review, B11 on the real
// server rather than filesKeyFake): another key and a key of 31 bytes are
// refused, the right one gives its id and the ring; a locked vault says
// so. No form of the server's values shows the key.
func TestImportFilesKeyServer(t *testing.T) {
	e, admin := newCryptEnv(t, storage.KindS3, nil)
	ctx := t.Context()
	f := e.cryptOn(admin)
	key, err := filecrypt.DecodeRecovery(f.Text)
	if err != nil {
		t.Fatal(err)
	}
	other := make([]byte, 32)
	other[3] = 9
	for name, k := range map[string][]byte{"another key": other, "31 bytes": key[:31], "33 bytes": append(append([]byte{}, key...), 0)} {
		if _, err := e.srv.ImportFilesKey(ctx, "test", k); !errors.Is(err, ErrRecoveryKeyMismatch) {
			t.Errorf("%s: %v, want ErrRecoveryKeyMismatch", name, err)
		}
	}
	crypt := e.srv.factory.Crypt()
	crypt.SetRing(nil)
	id, err := e.srv.ImportFilesKey(ctx, "test", key)
	if err != nil || id != f.KeyID {
		t.Fatalf("import = %q, %v; want %q", id, err, f.KeyID)
	}
	if cur, ok := crypt.Ring().Current(); !ok || cur != f.KeyID {
		t.Fatalf("ring after the import: %q %v", cur, ok)
	}
	recovery := filecrypt.EncodeRecovery(key)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%q"} {
		for name, v := range map[string]any{"Crypt": crypt, "RecoveryKeyFile": f, "ring": crypt.Ring()} {
			s := fmt.Sprintf(verb, v)
			if strings.Contains(s, recovery) || strings.Contains(s, f.Text) || strings.Contains(s, fmt.Sprintf("%x", key)) || strings.Contains(s, string(key)) {
				t.Errorf("%s with %s shows the key", name, verb)
			}
		}
	}
	e.lockVault()
	if _, err := e.srv.ImportFilesKey(ctx, "test", key); !errors.Is(err, ErrFilesKeyLocked) {
		t.Errorf("import into a locked vault: %v, want ErrFilesKeyLocked", err)
	}
}
