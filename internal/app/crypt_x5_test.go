package app

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestLoadCryptSecondReadFails (X5): the first read of files_crypt says a
// state other than off and the second one (Crypt.Load) fails before it
// sets the state: the boot stops, instead of a Crypt left off that would
// serve encrypted bytes as plain ones. In off, the same failure only
// leaves the ring locked.
func TestLoadCryptSecondReadFails(t *testing.T) {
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
	logger := slog.New(slog.DiscardHandler)
	broken := errors.New("database is locked")
	failing := func(*storage.Crypt, context.Context, *store.Queries, storage.SecretsReader) error { return broken }

	c, err := loadCryptWith(ctx, conn, nil, logger, failing)
	if err != nil || c.State() != filecrypt.StateOff {
		t.Fatalf("off: %v, %v; want off and no error", c, err)
	}
	for _, st := range []string{"encrypting", "on"} {
		if _, err := conn.ExecContext(ctx, `UPDATE files_crypt SET key_id = '0123456789abcdef', state = ?`, st); err != nil {
			t.Fatal(err)
		}
		c, err := loadCryptWith(ctx, conn, nil, logger, failing)
		if !errors.Is(err, broken) || c != nil {
			t.Fatalf("%s: %v, %v; want the boot stopped", st, c, err)
		}
	}
}
