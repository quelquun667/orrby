package app

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
)

// TestLoadCryptAtBoot: the state and the key of the files are loaded
// before the storage is built; a key that cannot be read leaves the ring
// locked without stopping the boot; a state that cannot be read stops it.
func TestLoadCryptAtBoot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "orrby.db")+"?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := db.Migrate(ctx, conn, filepath.Join(dir, "backups"), nil); err != nil {
		t.Fatal(err)
	}
	vault, err := secrets.Open(ctx, conn, nil, filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	c, err := loadCrypt(ctx, conn, vault, logger)
	if err != nil || c.State() != filecrypt.StateOff || c.Ring() == nil {
		t.Fatalf("fresh database: %v, %v", c, err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	id := filecrypt.KeyID(key)
	if err := vault.Put(ctx, "files.key."+id, secrets.NewValue(base64.StdEncoding.EncodeToString(key))); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE files_crypt SET key_id = ?, state = 'encrypting'`, id); err != nil {
		t.Fatal(err)
	}
	c, err = loadCrypt(ctx, conn, vault, logger)
	if err != nil || c.State() != filecrypt.StateEncrypting {
		t.Fatalf("encrypting: %v, %v", c, err)
	}
	if cur, ok := c.Ring().Current(); !ok || cur != id {
		t.Fatalf("the ring's current key is %q, %v", cur, ok)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE files_crypt SET key_id = '0123456789abcdef'`); err != nil {
		t.Fatal(err)
	}
	c, err = loadCrypt(ctx, conn, vault, logger)
	if err != nil || c.State() != filecrypt.StateEncrypting || c.Ring() != nil {
		t.Fatalf("key missing from the vault: %v, %v; want the state, a locked ring, no error", c, err)
	}
	for _, q := range []string{`DROP TRIGGER files_crypt_keep_row`, `DROP TABLE files_crypt`} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := loadCrypt(ctx, conn, vault, logger); err == nil {
		t.Fatal("a state that cannot be read did not stop the boot")
	}
}
