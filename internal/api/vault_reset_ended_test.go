package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/quelquun667/orrby/internal/inflight"
)

// #329 (limit B of #352): a vault reset held while its administrator is
// demoted answers 403, takes no copy and erases nothing. The reset runs on
// a context detached from the client once begun: the decision to begin is
// the request's.
func TestVaultResetOfADemotedAdministratorErasesNothing(t *testing.T) {
	se := newStorageEnv(t, "")
	admin := se.setupS3(t)
	fp := se.vaultFingerprint(t, admin)
	if n := se.count(userSecrets); n != 2 {
		t.Fatalf("%d secrets before, want 2", n)
	}
	id := int64(se.count(`SELECT id FROM users WHERE is_admin = 1`))
	send := holdRequest(t, se.testEnv, http.MethodPost, "/api/v1/admin/storage/vault/reset",
		map[string]any{"confirm": true, "fingerprint": fp}, admin)
	// The demotion of updateUser: the role goes, its requests in flight end.
	g := se.srv.gate
	if err := g.RunTx(t.Context(), se.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `UPDATE users SET is_admin = 0 WHERE id = ?`, id); err != nil {
			return err
		}
		return g.AccountChanged(t.Context(), tx, inflight.Scope{UserID: id, AdminOnly: true})
	}); err != nil {
		t.Fatal(err)
	}
	wantError(t, send(), http.StatusForbidden, "forbidden")
	if n := se.count(userSecrets); n != 2 {
		t.Errorf("%d secrets left, want 2: the reset erased", n)
	}
	if copies, _ := filepath.Glob(filepath.Join(se.dataDir, "backups", "orrby-before-vault-reset-*.db")); len(copies) != 0 {
		t.Errorf("a copy was taken for a refused reset: %v", copies)
	}
}

// oldVaultCopies puts keepVaultResetCopies old copies in the backups
// directory, as earlier resets would have left them, and returns them.
func oldVaultCopies(t *testing.T, se *storageEnv) []string {
	t.Helper()
	dir := filepath.Join(se.dataDir, "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for i := range keepVaultResetCopies {
		p := filepath.Join(dir, fmt.Sprintf("orrby-before-vault-reset-2020010%dT000000Z.db", i+1))
		if err := os.WriteFile(p, []byte("an old copy"), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	return paths
}

func wantCopiesKept(t *testing.T, paths []string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("an older copy went for a reset that did not happen: %v", err)
		}
	}
}

// #329, integration review of #363: the administrator demoted once the
// reset is judged on the vault's state, before the route asks whether its
// request ended. The route's question refuses: no copy is taken, and the
// older copies stay.
func TestVaultResetDemotedOnceJudgedTakesNoCopy(t *testing.T) {
	se := newStorageEnv(t, "")
	admin := se.setupS3(t)
	fp := se.vaultFingerprint(t, admin)
	old := oldVaultCopies(t, se)
	id := int64(se.count(`SELECT id FROM users WHERE is_admin = 1`))
	ran := false
	se.srv.testHookVaultResetJudged = func() {
		se.srv.testHookVaultResetJudged = nil
		ran = true
		g := se.srv.gate
		if err := g.RunTx(context.Background(), se.db, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(context.Background(), `UPDATE users SET is_admin = 0 WHERE id = ?`, id); err != nil {
				return err
			}
			return g.AccountChanged(context.Background(), tx, inflight.Scope{UserID: id, AdminOnly: true})
		}); err != nil {
			t.Error(err)
		}
	}
	wantError(t, se.do(http.MethodPost, "/api/v1/admin/storage/vault/reset",
		map[string]any{"confirm": true, "fingerprint": fp}, withCookie(admin)), http.StatusForbidden, "forbidden")
	if !ran {
		t.Fatal("the hook did not run")
	}
	if n := se.count(userSecrets); n != 2 {
		t.Errorf("%d secrets left, want 2: the reset erased", n)
	}
	copies, _ := filepath.Glob(filepath.Join(se.dataDir, "backups", "orrby-before-vault-reset-*.db"))
	if len(copies) != len(old) {
		t.Errorf("%d copies, want the %d older ones only: a copy was taken for a refused reset", len(copies), len(old))
	}
	wantCopiesKept(t, old)
}

// #329, integration review of #363: a reset refused or failed after its
// copy (secrets.Reset refuses here) keeps every older copy; they go only
// once a reset succeeded.
func TestVaultResetFailedKeepsOlderCopies(t *testing.T) {
	se := newStorageEnv(t, "")
	admin := se.setupS3(t)
	fp := se.vaultFingerprint(t, admin)
	old := oldVaultCopies(t, se)
	se.srv.resetVault = func(context.Context) error { return errors.New("refused") }
	wantError(t, se.do(http.MethodPost, "/api/v1/admin/storage/vault/reset",
		map[string]any{"confirm": true, "fingerprint": fp}, withCookie(admin)), http.StatusInternalServerError, "internal")
	wantCopiesKept(t, old)
}

// #329, integration review of #363: the command-line reset follows the same
// rule as the route. A reset that failed keeps every older copy; one that
// succeeded prunes them, the copy just taken staying.
func TestResetSecretsFromTheCommandLinePrunesOnlyAfterSuccess(t *testing.T) {
	se := newStorageEnv(t, "")
	se.setupS3(t)
	old := oldVaultCopies(t, se)
	se.srv.resetVault = func(context.Context) error { return errors.New("refused") }
	backup, err := se.srv.ResetSecrets(t.Context(), "alex")
	if err == nil {
		t.Fatal("the failed reset answered no error")
	}
	if backup == "" {
		t.Error("no copy reported for a failed reset")
	}
	wantCopiesKept(t, old)

	se.srv.resetVault = func(context.Context) error { return nil }
	backup, err = se.srv.ResetSecrets(t.Context(), "alex")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(backup); err != nil {
		t.Errorf("the copy just taken is gone: %v", err)
	}
	copies, _ := filepath.Glob(filepath.Join(se.dataDir, "backups", "orrby-before-vault-reset-*.db"))
	if len(copies) > keepVaultResetCopies {
		t.Errorf("%d copies after a successful reset, want at most %d: the older ones were not pruned", len(copies), keepVaultResetCopies)
	}
}
