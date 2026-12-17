package api

import (
	"bytes"
	"crypto/rand"
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// cryptOn makes a files key through the route, as a finished encryption
// leaves it (state on), and returns its recovery key file.
func (e *testEnv) cryptOn(admin *http.Cookie) RecoveryKeyFile {
	e.t.Helper()
	f := e.cryptKey(admin)
	e.exec(`UPDATE files_crypt SET state = 'encrypting', recovery_shown_at = 1`)
	e.exec(`UPDATE files_crypt SET state = 'on'`)
	return f
}

// vaultFingerprintOf is the vault fingerprint the Storage page shows.
func (e *testEnv) vaultFingerprintOf(admin *http.Cookie) string {
	e.t.Helper()
	rec := e.do(http.MethodGet, "/api/v1/admin/storage", nil, withCookie(admin))
	wantStatus(e.t, rec, http.StatusOK)
	return decodeInto[adminStorageResponse](e.t, rec).Vault.Fingerprint
}

func (e *testEnv) auditCount(action, reason string) int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRowContext(e.t.Context(), `SELECT COUNT(*) FROM audit_log WHERE action = ? AND details LIKE ?`,
		action, "%"+reason+"%").Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// otherRecovery is the recovery key of a random key: well formed, not ours.
func otherRecovery(t *testing.T) string {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	return filecrypt.EncodeRecovery(key)
}

// mistyped changes one character of the key part of a recovery key.
func mistyped(text string) string {
	i := strings.LastIndex(text, "ORRBY-FILES-KEY-1-") + len("ORRBY-FILES-KEY-1-") + 2
	c := byte('A')
	if text[i] == 'A' {
		c = 'B'
	}
	return text[:i] + string(c) + text[i+1:]
}

// TestVaultResetRefusedWhenEncrypted: while files are encrypted the vault
// reset is refused without the recovery key (409 files_encrypted), and a
// mistyped or other recovery key is refused (422); nothing is erased, and
// the refusal is in the journal. A key made for an activation not begun
// (state off) does not stop the reset: its key_id is forgotten.
func TestVaultResetRefusedWhenEncrypted(t *testing.T) {
	e, admin := newCryptEnv(t, storage.KindS3, nil)
	f := e.cryptOn(admin)
	fp := e.vaultFingerprintOf(admin)
	reset := func(recovery string) map[string]any {
		return map[string]any{"confirm": true, "fingerprint": fp, "recoveryKey": recovery}
	}
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/vault/reset", reset(""), withCookie(admin)),
		http.StatusConflict, "files_encrypted")
	for recovery, field := range map[string]string{
		"not a key":           "invalid",
		mistyped(f.Text):      "invalid",
		otherRecovery(t):      "other_key",
		"ORRBY-FILES-KEY-1-A": "invalid",
	} {
		rec := e.do(http.MethodPost, "/api/v1/admin/storage/vault/reset", reset(recovery), withCookie(admin))
		body := rec.Body.String()
		wantError(t, rec, http.StatusUnprocessableEntity, "validation")
		if !strings.Contains(body, `"recoveryKey":"`+field+`"`) {
			t.Errorf("fields of a wrong recovery key: %s, want recoveryKey %s", body, field)
		}
	}
	if _, err := e.srv.readFilesKey(t.Context(), f.KeyID); err != nil {
		t.Fatalf("the files key after refused resets: %v", err)
	}
	if fp2 := e.vaultFingerprintOf(admin); fp2 != fp {
		t.Error("a refused reset changed the vault")
	}
	for reason, want := range map[string]int{"files_encrypted": 1, "recovery_key_invalid": 3, "recovery_key_mismatch": 1} {
		if n := e.auditCount("storage.files_key_refused", reason); n != want {
			t.Errorf("journal lines %s = %d, want %d", reason, n, want)
		}
	}

	// State off, a key made for an activation not begun: the reset goes.
	e2, admin2 := newCryptEnv(t, storage.KindS3, nil)
	e2.cryptKey(admin2)
	fp2 := e2.vaultFingerprintOf(admin2)
	wantStatus(t, e2.do(http.MethodPost, "/api/v1/admin/storage/vault/reset",
		map[string]any{"confirm": true, "fingerprint": fp2}, withCookie(admin2)), http.StatusOK)
	if row := e2.cryptRow(); row.KeyID != "" || row.State != "off" {
		t.Errorf("after the reset in state off: key_id %q, state %q", row.KeyID, row.State)
	}
}

// TestVaultResetKeepsFilesKey (MinIO): with the recovery key, the vault
// reset keeps the files key: an encrypted object still reads, through the
// ring the reset gave and through the ring read back from the vault (as at
// the next start).
func TestVaultResetKeepsFilesKey(t *testing.T) {
	e, admin := newCryptEnv(t, storage.KindS3, minioCryptBackend(t))
	c := withCookie(admin)
	f := e.cryptOn(admin)
	crypt := e.srv.factory.Crypt()
	key, err := filecrypt.DecodeRecovery(f.Text)
	if err != nil {
		t.Fatal(err)
	}
	ring, err := filecrypt.NewKeyring(map[string][]byte{f.KeyID: key})
	if err != nil {
		t.Fatal(err)
	}
	crypt.SetRing(ring)
	crypt.SetState(filecrypt.StateOn)
	var spaceID int64
	if err := e.db.QueryRowContext(t.Context(), `SELECT id FROM spaces ORDER BY id LIMIT 1`).Scan(&spaceID); err != nil {
		t.Fatal(err)
	}
	content := make([]byte, 70000)
	if _, err := rand.Read(content); err != nil {
		t.Fatal(err)
	}
	id := e.putFile(spaceID, "kept.bin", content)
	read := func(when string) {
		t.Helper()
		rec := e.do(http.MethodGet, "/api/v1/nodes/"+id+"/download", nil, c)
		if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), content) {
			t.Fatalf("%s: download %d, %d bytes", when, rec.Code, rec.Body.Len())
		}
	}
	read("before the reset")

	rec := e.do(http.MethodPost, "/api/v1/admin/storage/vault/reset",
		map[string]any{"confirm": true, "fingerprint": e.vaultFingerprintOf(admin), "recoveryKey": f.Text}, c)
	wantStatus(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), f.Text) {
		t.Error("the answer shows the recovery key")
	}
	read("after the reset")
	crypt.SetRing(nil)
	if err := crypt.Load(t.Context(), e.srv.q, e.srv.secrets); err != nil {
		t.Fatal(err)
	}
	read("with the ring read back from the vault")
	if row := e.cryptRow(); row.KeyID != f.KeyID || row.State != "on" {
		t.Errorf("after the reset: key_id %q, state %q", row.KeyID, row.State)
	}
}
