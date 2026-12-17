package filecryptmove

import (
	"context"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// cleanup: the promotions cut by a stop, then every temporary.
func (e *Engine) cleanup(ctx context.Context, raw storage.RawObjects, row store.FilesCrypt) error {
	return nil
}

// finish ends the pass under the freeze.
func (e *Engine) finish(ctx context.Context, raw storage.RawObjects, row store.FilesCrypt) time.Duration {
	return 0
}

// finished writes the end of a pass from the state from: the journal line
// and, towards off, the files key removed from the vault.
func (e *Engine) finished(ctx context.Context, from filecrypt.State, row store.FilesCrypt, problems int64) {
	details := map[string]any{"objects": row.ObjectsDone, "bytes": row.BytesDone, "problems": problems, "seconds": seconds(row, e.now())}
	if from == filecrypt.StateDecrypting {
		if row.KeyID != "" {
			if err := e.h.Vault().Delete(ctx, "files.key."+row.KeyID); err != nil {
				e.log().Warn("files encryption: remove the files key", "err", err)
			}
		}
		e.mu.Lock()
		details["approved"] = e.approved[row.PassID]
		delete(e.approved, row.PassID)
		e.mu.Unlock()
		details["reason"] = ""
		e.audit(ctx, audit.StorageFilesDecryptionFinished, details)
		return
	}
	details["versionsRemoved"] = row.VersionsRemoved
	details["versionsKept"] = row.VersionsKept
	e.audit(ctx, audit.StorageFilesEncryptionFinished, details)
}

func seconds(row store.FilesCrypt, now int64) int64 {
	if !row.StartedAt.Valid {
		return 0
	}
	return max(now-row.StartedAt.Int64, 0)
}
