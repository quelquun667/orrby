package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/storage"
)

// The files' encryption of a restore (V5). The archive holds the files'
// plain bytes, the database (files_crypt) and secret.key: the objects are
// written by Put of a storage built by a factory whose Crypt is loaded from
// the restored database, never from the running server's.

// loadRestoredCrypt is a new Crypt loaded from the restored database. A key
// that cannot be read leaves the ring locked (an encrypted object then
// fails to be written, never plain bytes in its place); a state that
// cannot be read is the error.
func loadRestoredCrypt(ctx context.Context, q *store.Queries, vault storage.SecretsReader) (*storage.Crypt, error) {
	row, err := q.GetFilesCrypt(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the encryption of the restored files: %w", err)
	}
	c := storage.NewCrypt()
	if err := c.Load(ctx, q, vault); err != nil && string(c.State()) != row.State {
		return nil, err
	}
	return c, nil
}

// restoredToLocal turns the files' encryption of a restored database off
// when its storage is the local disk (B-B11): FinishFilesCryptPass (from on,
// StartFilesCryptPass on → decrypting first), which also lifts a pause,
// the files key deleted from the vault, one journal line; all in one
// transaction. A database already off is left as it is.
func restoredToLocal(ctx context.Context, conn *sql.DB, now time.Time) error {
	q := store.New(conn)
	row, err := q.GetFilesCrypt(ctx)
	if err != nil {
		return fmt.Errorf("read the encryption of the restored files: %w", err)
	}
	if row.State == string(filecrypt.StateOff) {
		return nil
	}
	// The restore at setup writes the database it is about to put in place,
	// before any account exists: no session can have ended. Asked all the
	// same, as every write transaction of the server does (#352).
	if cause := inflight.Cause(ctx); cause != nil {
		return cause
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	qt := q.WithTx(tx)
	from, pass := row.State, row.PassID
	if from == string(filecrypt.StateOn) {
		n, err := qt.StartFilesCryptPass(ctx, store.StartFilesCryptPassParams{
			To: string(filecrypt.StateDecrypting), Now: now.Unix(), From: from})
		if err != nil || n != 1 {
			return errors.Join(errors.New("restore: the files encryption did not turn off"), err)
		}
		from, pass = string(filecrypt.StateDecrypting), pass+1
	}
	n, err := qt.FinishFilesCryptPass(ctx, store.FinishFilesCryptPassParams{
		To: string(filecrypt.StateOff), Now: now.Unix(), From: from, PassID: pass})
	if err != nil || n != 1 {
		return errors.Join(errors.New("restore: the files encryption did not turn off"), err)
	}
	if row.KeyID != "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM secrets WHERE name = ?`, filesKeySecret(row.KeyID)); err != nil {
			return err
		}
	}
	if err := audit.Record(ctx, qt, audit.Event{At: now, Action: audit.StorageFilesDecryptionFinished,
		Details: map[string]any{"reason": "restored_to_local"}}); err != nil {
		return err
	}
	return tx.Commit()
}

// cryptKeeper is the restored bucket seen by the restore: an object found
// with the archive's plain size is kept only when it is sealed under the
// restored keyring (A-B1); any other one (plain, another key, a locked
// ring, damaged) is written again from the archive. In off, the size alone
// decides (an encrypted object has another raw size).
type cryptKeeper struct {
	storage.Storage
	raw   storage.RawObjects
	crypt *storage.Crypt
}

// KeepObject reads the header of the object (filecrypt.Classify).
func (k cryptKeeper) KeepObject(ctx context.Context, key string) (bool, error) {
	if k.crypt.State() == filecrypt.StateOff {
		return true, nil
	}
	obj, err := k.raw.GetRaw(ctx, key)
	switch {
	case errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrObjectChanged):
		return false, nil
	case err != nil:
		return false, err
	}
	defer func() { _ = obj.Body.Close() }()
	head, err := io.ReadAll(io.LimitReader(obj.Body, filecrypt.PayloadStart))
	if err != nil {
		return false, err
	}
	return filecrypt.Classify(head, obj.Size, k.crypt.Ring()).Class == filecrypt.Ours, nil
}

// keepOurs wraps the restore's bucket st (whose raw view is raw) in a
// cryptKeeper; a storage without a raw view is returned as it is.
func keepOurs(st, raw storage.Storage, c *storage.Crypt) storage.Storage {
	if p, ok := raw.(storage.RawProvider); ok {
		return cryptKeeper{Storage: st, raw: p.RawObjects(), crypt: c}
	}
	return st
}
