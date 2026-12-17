package api

import (
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// TestSetupEncryptLeavesOff: the setup with encrypt makes the files key
// (vault and row) and leaves the state off, the recovery key never given
// out: nothing is encrypted before the summary's button (R7, A-M3). With
// the local disk, encrypt is refused.
func TestSetupEncryptLeavesOff(t *testing.T) {
	se := newStorageEnv(t, "")
	b := s3SetupBody()
	b["storage"].(map[string]any)["encrypt"] = true
	wantStatus(t, se.do(http.MethodPost, "/api/v1/setup", b), http.StatusCreated)
	row := se.cryptRow()
	if row.State != "off" || row.KeyID == "" || row.RecoveryShownAt.Valid || row.PassID != 0 {
		t.Fatalf("after the setup: %+v", row)
	}
	if st := se.srv.factory.Crypt().State(); st != filecrypt.StateOff {
		t.Errorf("Crypt state %s", st)
	}
	if _, err := se.vault.Get(t.Context(), filesKeySecret(row.KeyID)); err != nil {
		t.Errorf("the vault has no files key: %v", err)
	}
	if r := se.srv.factory.Crypt().Ring(); r == nil {
		t.Error("the ring was not set")
	} else if _, ok := r.Current(); !ok {
		t.Error("the ring has no current key")
	}

	l := newStorageEnv(t, "")
	lb := setupBody("admin")
	lb["storage"].(map[string]any)["encrypt"] = true
	d := wantError(t, l.do(http.MethodPost, "/api/v1/setup", lb), http.StatusUnprocessableEntity, "validation")
	if d.Fields["storage.encrypt"] != "invalid" {
		t.Errorf("fields %v", d.Fields)
	}

	// Without encrypt: no key.
	n := newStorageEnv(t, "")
	wantStatus(t, n.do(http.MethodPost, "/api/v1/setup", s3SetupBody()), http.StatusCreated)
	if row := n.cryptRow(); row.KeyID != "" || row.State != "off" {
		t.Errorf("a setup without encrypt: %+v", row)
	}
}
