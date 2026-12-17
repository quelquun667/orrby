package api

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/storage"
)

// TestOpenRestoredStorageToLocalTurnsOff (V5, B-B11): an archive taken with
// the files encrypted, restored through openRestoredStorage to the local
// disk, comes out off, its key gone, and its files are written there.
func TestOpenRestoredStorageToLocalTurnsOff(t *testing.T) {
	re := newRestoreEnv(t)
	path := restoredDB(t, map[string]string{storage.SettingKind: storage.KindLocal})
	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE files_crypt SET key_id = '0123456789abcdef', state = 'encrypting'`,
		`UPDATE files_crypt SET state = 'on'`,
	} {
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	_ = conn.Close()

	st, err := re.srv.openRestoredStorage(t.Context(), path, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Put(t.Context(), "0b9e5a52-7c5e-4d5b-9f0e-3c1a2b3c4d5e", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}

	conn, err = sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	var state, keyID string
	if err := conn.QueryRowContext(t.Context(), `SELECT state, key_id FROM files_crypt`).Scan(&state, &keyID); err != nil {
		t.Fatal(err)
	}
	if state != "off" || keyID != "" {
		t.Errorf("restored to the local disk: state %q, key %q; want off and no key", state, keyID)
	}
}
