package api

// The ledger of a restore at setup: <DataDir>/restore-written, the keys a
// restore wrote to the local storage, one per line. A restore that fails or
// is left keeps its objects in <DataDir>/files, so that a new try of the same
// archive resumes; the ledger says which they are, so that they never stay
// when something else follows.
//
// The ledger's life:
//   - created by the first object a restore to the local storage writes
//     (ledgerStorage.Put), and grown by each one after: the key is written
//     and synced before the object, so no object of a restore is ever in the
//     storage without its key in the ledger;
//   - replaced when a restore starts (openRestoredStorage): the keys the
//     restored database does not name are removed from the storage, and the
//     ledger keeps the others (an earlier try of the same archive wrote
//     them: they are kept for the resume), plus any key whose object could
//     not be removed. A restore to a bucket removes them all from the local
//     storage, which the restored server does not use;
//   - removed once a restore succeeds (runRestore), once a normal setup
//     succeeds (POST /setup: every object it names is removed first), and at
//     a start once setup is done (initRestore: the objects the database does
//     not name are removed first, so a crash between a setup and the
//     removal is caught up).
//
// A crash between two steps: a key written without its object is harmless
// (removing a missing object is not an error); a ledger replaced or removed
// by writing a temporary file and renaming it is either the old one (its
// removals are made again) or the new one; a crash after a restore succeeds
// and before the ledger is removed leaves keys the restored database names,
// which the next start keeps, then removes the ledger.
//
// A restore to a bucket (S3) writes no ledger: what it leaves in the bucket
// is the bucket's, as the restored database names it.

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// restoreLedgerName is the ledger's name in the data folder.
const restoreLedgerName = "restore-written"

// restoreLedgerPath is the ledger of this data folder ("" without one).
func (s *Server) restoreLedgerPath() string {
	if s.dataDir == "" {
		return ""
	}
	return filepath.Join(s.dataDir, restoreLedgerName)
}

// ledgerStorage writes each key to the ledger before its object.
type ledgerStorage struct {
	storage.Storage
	path string
}

func (l ledgerStorage) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	if err := appendRestoreLedger(l.path, key); err != nil {
		return 0, err
	}
	return l.Storage.Put(ctx, key, r)
}

// appendRestoreLedger adds key to the ledger at path and syncs it.
func appendRestoreLedger(path, key string) error {
	if !storage.ValidKey(key) {
		return storage.ErrInvalidKey
	}
	f, err := openLedgerFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE)
	if err != nil {
		return fmt.Errorf("restore: write the ledger: %w", err)
	}
	_, err = f.WriteString(key + "\n")
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("restore: write the ledger: %w", err)
	}
	return nil
}

// openLedgerFile opens a file of the ledger for writing; anything but a
// regular file (a FIFO would block the restore for good, a link would write
// elsewhere) is refused without waiting.
func openLedgerFile(path string, flag int) (*os.File, error) {
	f, err := os.OpenFile(path, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600) //nolint:gosec // G304: a fixed name in the data folder
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("restore: the ledger %s is not a regular file", path)
	}
	return f, nil
}

// readRestoreLedger returns the keys of the ledger at path, each once, in
// their order; a line that is not a key is skipped. No ledger: none.
func readRestoreLedger(path string) ([]string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) //nolint:gosec // G304: a fixed name in the data folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("restore: the ledger %s is not a regular file", path)
	}
	var keys []string
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k := sc.Text()
		if storage.ValidKey(k) && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	return keys, sc.Err()
}

// writeRestoreLedger replaces the ledger at path with keys, by a temporary
// file renamed into place; no key removes it.
func writeRestoreLedger(path string, keys []string) error {
	if len(keys) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		syncDir(filepath.Dir(path))
		return nil
	}
	tmp := path + ".tmp"
	f, err := openLedgerFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	_, err = f.WriteString(strings.Join(keys, "\n") + "\n")
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	syncDir(filepath.Dir(path))
	return nil
}

// namedBy says whether the database q names key, as the orphan sweep reads
// it (in use or queued).
func namedBy(q *store.Queries) func(ctx context.Context, key string) (bool, error) {
	return func(ctx context.Context, key string) (bool, error) {
		refs, err := q.BlobKeyRefs(ctx, sql.NullString{String: key, Valid: true})
		return refs.InUse > 0 || refs.Queued > 0, err
	}
}

// pruneRestoreLedger removes from st the objects of the ledger that keep
// (nil: none) does not keep. It returns the keys kept, and those whose
// object could not be removed or whose fate could not be read (they stay in
// the ledger, to be tried again). The ledger is not written.
func (s *Server) pruneRestoreLedger(ctx context.Context, st storage.Storage,
	keep func(ctx context.Context, key string) (bool, error)) (kept, failed []string, err error) {
	keys, err := readRestoreLedger(s.restoreLedgerPath())
	if err != nil {
		return nil, nil, err
	}
	for _, k := range keys {
		if keep != nil {
			ok, err := keep(ctx, k)
			if err != nil {
				s.logger.Warn("restore: read whether an object of an earlier restore is named", "key", k, "error", err.Error())
				failed = append(failed, k)
				continue
			}
			if ok {
				kept = append(kept, k)
				continue
			}
		}
		if err := st.Delete(ctx, k); err != nil {
			s.logger.Warn("restore: remove an object of an earlier restore", "key", k, "error", err.Error())
			failed = append(failed, k)
		}
	}
	return kept, failed, nil
}

// localRestoreStorage is the local storage under <DataDir>/files, the one a
// restore to the local storage fills.
func (s *Server) localRestoreStorage() (storage.Storage, error) {
	return storage.NewLocal(filepath.Join(s.dataDir, "files"))
}

// settleRestoreLedger removes the objects of the ledger that keep (nil:
// none) does not keep, then the ledger; the keys whose object could not be
// removed stay in it, for the next start. Errors are logged: what stays is
// tried again at the next start.
func (s *Server) settleRestoreLedger(ctx context.Context, keep func(ctx context.Context, key string) (bool, error)) {
	path := s.restoreLedgerPath()
	if path == "" {
		return
	}
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return
	}
	err := func() error {
		local, err := s.localRestoreStorage()
		if err != nil {
			return err
		}
		_, failed, err := s.pruneRestoreLedger(ctx, local, keep)
		if err != nil {
			return err
		}
		return writeRestoreLedger(path, failed)
	}()
	if err != nil {
		s.logger.Warn("restore: remove the objects an earlier restore left", "error", err.Error())
	}
}

// startRestoreLedger, when a restore opens its storage: the objects of the
// ledger that the restored database (q) does not name are removed from the
// local storage (all of them when the restore goes to a bucket), and the
// ledger keeps the others. It returns the keys still in the ledger: objects
// this installation's restores wrote, never another server's. Errors are
// logged: the restore goes on, and what stays is tried again later.
func (s *Server) startRestoreLedger(ctx context.Context, local storage.Storage, q *store.Queries, toBucket bool) map[string]bool {
	path := s.restoreLedgerPath()
	keep := namedBy(q)
	if toBucket {
		keep = nil
	}
	kept, failed, err := s.pruneRestoreLedger(ctx, local, keep)
	stay := append(kept, failed...)
	if err == nil {
		err = writeRestoreLedger(path, stay)
	}
	if err != nil {
		s.logger.Warn("restore: remove the objects an earlier restore left", "error", err.Error())
	}
	mine := make(map[string]bool, len(stay))
	for _, k := range stay {
		mine[k] = true
	}
	return mine
}
