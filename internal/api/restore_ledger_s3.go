package api

// The S3 ledger of a restore at setup: <DataDir>/restore-written-s3, the keys
// a restore to a bucket wrote there, so that a restore that fails or is left
// does not leave its objects in the bucket for good.
//
// Its first line is "# s3 " and the identity of the bucket in JSON (endpoint,
// bucket, prefix: never a key), then one key per line. A file without that
// line, or that is not a regular file, is never used to remove anything: a
// WARN, and it stays.
//
// What can never be removed by it:
//   - an object the database that cleans up names: every removal goes
//     through namedBy of that database (when a restore starts, the restored
//     database decides, before it is the running one);
//   - an object that was there before the try: only a key whose Stat said
//     "not found" just before its Put is written (ledgerS3Storage). The
//     cleanup thus puts the bucket back as it was before the try;
//   - an object of another bucket: only a ledger of the same identity as the
//     storage at hand removes anything. Any other one becomes a list left
//     (restore-left-in-bucket-<time>.txt) and a WARN, never removed by Orrby.
//
// The ledger's life:
//   - written by ledgerS3Storage, which wraps the storage of a restore to a
//     bucket: the key is written and synced before the object;
//   - when a restore to a bucket starts (openRestoredStorage): a ledger of
//     the same identity loses the keys the restored database does not name
//     (their objects are removed); a ledger of another identity is left;
//     so there is never more than one S3 ledger. A restore to the local disk
//     does not touch it;
//   - removed once a restore to its bucket succeeds;
//   - after a POST /setup to a bucket of the same identity, and at a start
//     once setup is done with a storage of the same identity: the objects
//     the running database does not name are removed, then the ledger (the
//     keys whose object could not be removed stay, for the next start). Any
//     other storage: the ledger is left.
//
// A crash between two steps: a key written without its object is harmless
// (removing a missing object is not an error; namedBy keeps it if a database
// names it); a ledger replaced by a temporary file renamed into place is the
// old one or the new one.

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

const (
	// restoreLedgerS3Name is the S3 ledger's name in the data folder.
	restoreLedgerS3Name = "restore-written-s3"
	// ledgerS3HeaderTag starts the first line of the S3 ledger.
	ledgerS3HeaderTag = "# s3 "
	// restoreLeftPrefix names a ledger left for a bucket this server does
	// not use: restore-left-in-bucket-<AAAAMMJJTHHMMSSZ>.txt.
	restoreLeftPrefix = "restore-left-in-bucket-"
)

// errLedgerS3NoHeader marks an S3 ledger that is not one: never used to remove.
var errLedgerS3NoHeader = errors.New("restore: the S3 ledger has no identity line")

// restoreLedgerS3Path is the S3 ledger of this data folder ("" without one).
func (s *Server) restoreLedgerS3Path() string {
	if s.dataDir == "" {
		return ""
	}
	return filepath.Join(s.dataDir, restoreLedgerS3Name)
}

// ledgerS3Header is the first line of an S3 ledger for id, without its
// newline. Pure.
func ledgerS3Header(id storage.S3Identity) string {
	b, _ := json.Marshal(id) //nolint:errchkjson // three strings
	return ledgerS3HeaderTag + string(b)
}

// parseLedgerS3Header reads the first line of an S3 ledger. Pure.
func parseLedgerS3Header(line string) (storage.S3Identity, bool) {
	rest, ok := strings.CutPrefix(line, ledgerS3HeaderTag)
	if !ok {
		return storage.S3Identity{}, false
	}
	var id storage.S3Identity
	dec := json.NewDecoder(strings.NewReader(rest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&id); err != nil || dec.More() || id.Endpoint == "" || id.Bucket == "" {
		return storage.S3Identity{}, false
	}
	return id, true
}

// readRestoreLedgerS3 returns the identity and the keys (each once, in
// their order; a line that is not a key is skipped) of the S3 ledger at
// path. No ledger: found is false. A file that is not regular, or without
// the identity line, is an error (errLedgerS3NoHeader for the latter).
func readRestoreLedgerS3(path string) (id storage.S3Identity, keys []string, found bool, err error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) //nolint:gosec // G304: a fixed name in the data folder
	if errors.Is(err, fs.ErrNotExist) {
		return id, nil, false, nil
	}
	if err != nil {
		return id, nil, true, err
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return id, nil, true, fmt.Errorf("restore: the S3 ledger %s is not a regular file", path)
	}
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		if sc.Err() != nil {
			return id, nil, true, sc.Err()
		}
		return id, nil, true, errLedgerS3NoHeader
	}
	id, ok := parseLedgerS3Header(sc.Text())
	if !ok {
		return id, nil, true, errLedgerS3NoHeader
	}
	seen := map[string]bool{}
	for sc.Scan() {
		k := sc.Text()
		if storage.ValidKey(k) && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	return id, keys, true, sc.Err()
}

// ledgerS3KeysAnyway are the keys of the S3 ledger at path read without its
// identity line (a ledger readRestoreLedgerS3 refuses): only to count them
// in the WARN of a list left, never to remove anything. Nil for a file
// that is not regular.
func ledgerS3KeysAnyway(path string) []string {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) //nolint:gosec // G304: a fixed name in the data folder
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	var keys []string
	seen := map[string]bool{}
	for sc := bufio.NewScanner(f); sc.Scan(); {
		if k := sc.Text(); storage.ValidKey(k) && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	return keys
}

// writeRestoreLedgerS3 replaces the S3 ledger at path with id and keys, by a
// temporary file renamed into place; no key removes it.
func writeRestoreLedgerS3(path string, id storage.S3Identity, keys []string) error {
	if len(keys) == 0 {
		return writeRestoreLedger(path, nil)
	}
	tmp := path + ".tmp"
	f, err := openLedgerFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	_, err = f.WriteString(ledgerS3Header(id) + "\n" + strings.Join(keys, "\n") + "\n")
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

// appendRestoreLedgerS3 adds key to the S3 ledger at path, created with the
// identity line of id when it is not there, and syncs it. A ledger that is
// there with another identity (or none) is refused: the key would be read as
// one of another bucket.
func appendRestoreLedgerS3(path string, id storage.S3Identity, key string) error {
	if !storage.ValidKey(key) {
		return storage.ErrInvalidKey
	}
	f, err := openLedgerFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE)
	if err != nil {
		return fmt.Errorf("restore: write the S3 ledger: %w", err)
	}
	err = func() error {
		info, err := f.Stat()
		if err != nil {
			return err
		}
		line := key + "\n"
		if info.Size() == 0 {
			line = ledgerS3Header(id) + "\n" + line
		} else {
			first, err := bufio.NewReader(io.NewSectionReader(f, 0, info.Size())).ReadString('\n')
			if err != nil && !errors.Is(err, io.EOF) {
				return err
			}
			if got, ok := parseLedgerS3Header(strings.TrimSuffix(first, "\n")); !ok || got != id {
				return errors.New("the S3 ledger is of another bucket")
			}
		}
		if _, err := f.WriteString(line); err != nil {
			return err
		}
		return f.Sync()
	}()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("restore: write the S3 ledger: %w", err)
	}
	return nil
}

// ledgerS3Storage wraps the storage of a restore to a bucket: a key whose
// Stat said "not found" is written to the S3 ledger before its object is
// put. A key Stat found (an object there with another size) is written over
// but never noted: it was there before the try, and the cleanup must not
// remove it. The sweep marker's key is never noted.
type ledgerS3Storage struct {
	storage.Storage
	path string
	id   storage.S3Identity

	mu     *sync.Mutex
	absent map[string]bool
}

func newLedgerS3Storage(st storage.Storage, path string, id storage.S3Identity) ledgerS3Storage {
	return ledgerS3Storage{Storage: st, path: path, id: id, mu: &sync.Mutex{}, absent: map[string]bool{}}
}

func (l ledgerS3Storage) Stat(ctx context.Context, key string) (storage.Info, error) {
	info, err := l.Storage.Stat(ctx, key)
	l.mu.Lock()
	if errors.Is(err, storage.ErrNotFound) && key != sweepMarkerKey {
		l.absent[key] = true
	} else {
		delete(l.absent, key)
	}
	l.mu.Unlock()
	return info, err
}

func (l ledgerS3Storage) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	l.mu.Lock()
	noted := l.absent[key]
	l.mu.Unlock()
	if noted {
		if err := appendRestoreLedgerS3(l.path, l.id, key); err != nil {
			return 0, err
		}
	}
	return l.Storage.Put(ctx, key, r)
}

// s3IdentityOf is the identity of the bucket the settings name, ok false
// when they name the local storage. It reads no key.
func s3IdentityOf(ctx context.Context, settings storage.SettingsReader) (id storage.S3Identity, ok bool, err error) {
	kind, err := settings.GetSetting(ctx, storage.SettingKind)
	if err != nil || kind != storage.KindS3 {
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return id, false, err
	}
	var cfg storage.S3Config
	for key, dst := range map[string]*string{
		storage.SettingS3Endpoint: &cfg.Endpoint, storage.SettingS3Bucket: &cfg.Bucket, storage.SettingS3Prefix: &cfg.Prefix,
	} {
		v, err := settings.GetSetting(ctx, key)
		if err != nil {
			return id, false, err
		}
		*dst = v
	}
	return cfg.Identity(), true, nil
}

// leaveRestoreLedgerS3 renames the S3 ledger to a list left in the data
// folder (never removed by Orrby) and says so in a WARN: the objects it
// names are in a bucket this server does not use, whose keys it has not.
func (s *Server) leaveRestoreLedgerS3(ctx context.Context, id storage.S3Identity, keys []string) {
	path := s.restoreLedgerS3Path()
	left := filepath.Join(s.dataDir, restoreLeftPrefix+s.now().UTC().Format("20060102T150405Z")+".txt")
	if _, err := os.Lstat(left); err == nil {
		left = strings.TrimSuffix(left, ".txt") + "-" + fmt.Sprint(s.now().UnixNano()) + ".txt"
	}
	if err := os.Rename(path, left); err != nil {
		s.logger.WarnContext(ctx, "restore: keep the list of the objects an earlier restore wrote to a bucket", "error", err.Error())
		return
	}
	_ = os.Chmod(left, 0o600)
	syncDir(s.dataDir)
	s.logger.WarnContext(ctx, "restore: objects an earlier restore wrote stay in a bucket this server does not use",
		"objects", len(keys), "endpoint", id.Endpoint, "bucket", id.Bucket, "prefix", id.Prefix, "list", left)
}

// settleRestoreLedgerS3 settles the S3 ledger against the storage st whose
// identity is cur (ok false: st is not a bucket). Same identity: the objects
// keep (the running database's namedBy) does not keep are removed from st,
// and the ledger keeps only the keys whose object could not be removed or
// whose fate could not be read. Any other storage: the ledger is left. A
// ledger that cannot be read is never used: a WARN, and it stays.
func (s *Server) settleRestoreLedgerS3(ctx context.Context, st storage.Storage, cur storage.S3Identity, ok bool,
	keep func(ctx context.Context, key string) (bool, error)) {
	path := s.restoreLedgerS3Path()
	if path == "" {
		return
	}
	id, keys, found, err := readRestoreLedgerS3(path)
	switch {
	case !found:
		return
	case err != nil:
		s.logger.WarnContext(ctx, "restore: the S3 ledger cannot be read: it stays, and nothing is removed", "error", err.Error())
		return
	case !ok || id != cur || st == nil:
		s.leaveRestoreLedgerS3(ctx, id, keys)
		return
	}
	_, failed := s.pruneKeys(ctx, st, keys, keep)
	if err := writeRestoreLedgerS3(path, id, failed); err != nil {
		s.logger.WarnContext(ctx, "restore: write the S3 ledger", "error", err.Error())
	}
}

// startRestoreLedgerS3, when a restore to the bucket cur opens its storage
// st: a ledger of the same identity loses the objects the restored database
// (q) does not name, and keeps the others and those that could not be
// removed; a ledger of another identity is left. It returns the storage the
// restore writes through, which notes in the ledger what it creates.
func (s *Server) startRestoreLedgerS3(ctx context.Context, st storage.Storage, cur storage.S3Identity, q *store.Queries) storage.Storage {
	path := s.restoreLedgerS3Path()
	if path == "" {
		return st
	}
	id, keys, found, err := readRestoreLedgerS3(path)
	switch {
	case !found:
	case err != nil:
		// Not ours to read: it stays where it is, and this restore cannot
		// note what it writes next to it. Moved aside as a list left, so the
		// new ledger can start.
		s.logger.WarnContext(ctx, "restore: the S3 ledger cannot be read: nothing is removed", "error", err.Error())
		s.leaveRestoreLedgerS3(ctx, storage.S3Identity{}, ledgerS3KeysAnyway(path))
	case id != cur:
		s.leaveRestoreLedgerS3(ctx, id, keys)
	default:
		kept, failed := s.pruneKeys(ctx, st, keys, namedBy(q))
		if err := writeRestoreLedgerS3(path, id, append(kept, failed...)); err != nil {
			s.logger.WarnContext(ctx, "restore: write the S3 ledger", "error", err.Error())
		}
	}
	return newLedgerS3Storage(st, path, cur)
}

// pruneKeys removes from st the objects of keys that keep (nil: none) does
// not keep. It returns the keys kept, and those whose object could not be
// removed or whose fate could not be read.
func (s *Server) pruneKeys(ctx context.Context, st storage.Storage, keys []string,
	keep func(ctx context.Context, key string) (bool, error)) (kept, failed []string) {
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
		if err := st.Delete(ctx, k); err != nil && !errors.Is(err, storage.ErrNotFound) {
			s.logger.Warn("restore: remove an object of an earlier restore", "key", k, "error", err.Error())
			failed = append(failed, k)
		}
	}
	return kept, failed
}

// finishRestoreLedgerS3 removes the S3 ledger once a restore to the bucket
// cur succeeded: the restored database names all it lists.
func (s *Server) finishRestoreLedgerS3(cur storage.S3Identity) {
	path := s.restoreLedgerS3Path()
	if path == "" {
		return
	}
	id, _, found, err := readRestoreLedgerS3(path)
	if !found || err != nil || id != cur {
		return
	}
	if err := writeRestoreLedger(path, nil); err != nil {
		s.logger.Warn("restore: remove the S3 ledger", "error", err.Error())
	}
}
