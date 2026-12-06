package api

import (
	"testing"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// A restore gives the restored database a new sync generation: the ETags
// and sync tokens of the backed-up server no longer match (#68).
func TestRestoreDrawsANewSyncGeneration(t *testing.T) {
	re := newRestoreEnv(t)
	const old = "0123abcd"
	dbPath := restoredDB(t, map[string]string{storage.SettingKind: storage.KindLocal, SyncGenerationSetting: old})
	if _, err := re.srv.openRestoredStorage(t.Context(), dbPath, make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	var v string
	if err := conn.QueryRowContext(t.Context(), `SELECT value FROM settings WHERE key = ?`, SyncGenerationSetting).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v == old || !ValidSyncGeneration(v) {
		t.Errorf("sync generation after the restore = %q", v)
	}
}

func TestSyncGenerationForm(t *testing.T) {
	seen := map[string]bool{}
	for range 64 {
		g := NewSyncGeneration()
		if !ValidSyncGeneration(g) {
			t.Fatalf("NewSyncGeneration = %q", g)
		}
		seen[g] = true
	}
	if len(seen) < 60 {
		t.Errorf("only %d different generations in 64 draws", len(seen))
	}
	for _, s := range []string{"", "0123abc", "0123abcde", "0123ABCD", "0123abcg", " 123abcd"} {
		if ValidSyncGeneration(s) {
			t.Errorf("%q is taken for a generation", s)
		}
	}
}

// Only a request made with a read-only token of the account is read-only.
func TestRequestTokenReadOnly(t *testing.T) {
	u := store.User{ID: 7}
	if !RequestTokenReadOnly(ContextWithReadOnlyAPIToken(t.Context(), u), 7) {
		t.Error("a read-only token is not read-only")
	}
	if RequestTokenReadOnly(ContextWithReadOnlyAPIToken(t.Context(), u), 8) {
		t.Error("another account's token is read-only for this one")
	}
	if RequestTokenReadOnly(ContextWithAPIToken(t.Context(), u), 7) {
		t.Error("a read-write token is read-only")
	}
	if RequestTokenReadOnly(ContextWithUser(t.Context(), u), 7) || RequestTokenReadOnly(t.Context(), 7) {
		t.Error("a session, or no request, is read-only")
	}
}
