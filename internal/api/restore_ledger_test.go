package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

const (
	ledgerKeyX     = "1a2b3c4d-1111-4222-8333-444455556666" // archive X only
	ledgerKeyBoth  = "0b9e5a52-7c5e-4d5b-9f0e-3c1a2b3c4d5e" // X and Y name it
	ledgerKeyAlien = "7d1f0c2e-5a4b-4c3d-8e9f-0a1b2c3d4e5f" // never in the ledger
)

// localFiles is the new installation's local storage.
func (re *restoreEnv) localFiles() storage.Storage {
	re.t.Helper()
	st, err := storage.NewLocal(filepath.Join(re.data, "files"))
	if err != nil {
		re.t.Fatal(err)
	}
	return st
}

// leaveEarlierTry writes keys to the local storage through the ledger, as a
// restore that failed leaves them.
func (re *restoreEnv) leaveEarlierTry(keys ...string) {
	re.t.Helper()
	st := ledgerStorage{Storage: re.localFiles(), path: re.srv.restoreLedgerPath()}
	for _, k := range keys {
		if _, err := st.Put(re.t.Context(), k, strings.NewReader("of an earlier try")); err != nil {
			re.t.Fatal(err)
		}
	}
}

func (re *restoreEnv) ledger() []string {
	re.t.Helper()
	keys, err := readRestoreLedger(re.srv.restoreLedgerPath())
	if err != nil {
		re.t.Fatal(err)
	}
	return keys
}

func (re *restoreEnv) objectThere(key string) bool {
	re.t.Helper()
	_, err := re.localFiles().Stat(re.t.Context(), key)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		re.t.Fatal(err)
	}
	return err == nil
}

func (re *restoreEnv) ledgerGone() bool {
	re.t.Helper()
	_, err := os.Lstat(re.srv.restoreLedgerPath())
	return errors.Is(err, os.ErrNotExist)
}

// keyBeforeObject checks that the ledger holds key when the object is put.
type keyBeforeObject struct {
	storage.Storage
	t      *testing.T
	ledger string
}

func (k keyBeforeObject) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	keys, err := readRestoreLedger(k.ledger)
	if err != nil || !slices.Contains(keys, key) {
		k.t.Errorf("object %s put before its key is in the ledger: %v, %v", key, keys, err)
	}
	return k.Storage.Put(ctx, key, r)
}

// The key reaches the ledger, synced, before the object is written; each
// key once, whatever the number of writes.
func TestRestoreLedgerWritesTheKeyFirst(t *testing.T) {
	re := newRestoreEnv(t)
	path := re.srv.restoreLedgerPath()
	st := ledgerStorage{Storage: keyBeforeObject{Storage: re.localFiles(), t: t, ledger: path}, path: path}
	for _, k := range []string{ledgerKeyX, ledgerKeyBoth, ledgerKeyX} {
		if _, err := st.Put(t.Context(), k, strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
	}
	if got := re.ledger(); !slices.Equal(got, []string{ledgerKeyX, ledgerKeyBoth}) {
		t.Errorf("ledger = %v", got)
	}
	// A key the storage would refuse is never written to the ledger.
	if _, err := st.Put(t.Context(), "../escape", strings.NewReader("x")); !errors.Is(err, storage.ErrInvalidKey) {
		t.Errorf("bad key: %v", err)
	}
}

// restoredNaming is a restored local database that names keys and carries
// tokens that are not this installation's.
func restoredNaming(t *testing.T, keys ...string) string {
	t.Helper()
	const old = "token-of-the-backed-up-server"
	dbPath := restoredDB(t, map[string]string{storage.SettingKind: storage.KindLocal,
		sweepTokenSetting: old, sweepNextTokenSetting: old})
	conn, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	for _, k := range keys {
		if _, err := conn.ExecContext(t.Context(), `INSERT INTO pending_blob_deletes (object_key, since) VALUES (?, 0)`, k); err != nil {
			t.Fatal(err)
		}
	}
	return dbPath
}

// A try of archive X failed; archive Y, of another server, is restored
// next: the objects of X that Y does not name are removed, those Y names
// are kept for the resume, and the restored server sweeps its storage (the
// marker of this installation is handed over). Before the ledger, X's
// object stayed for good and held the restored server's sweep.
func TestRestoreRemovesWhatAnEarlierTryOfAnotherArchiveLeft(t *testing.T) {
	re := newRestoreEnv(t)
	files := re.localFiles()
	if held, err := re.srv.rollSweepMarker(t.Context(), files); err != nil || held != "" {
		t.Fatalf("the new installation's marker: %q, %v", held, err)
	}
	re.leaveEarlierTry(ledgerKeyX, ledgerKeyBoth)
	dbPath := restoredNaming(t, ledgerKeyBoth)
	st, err := re.srv.openRestoredStorage(t.Context(), dbPath, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if re.objectThere(ledgerKeyX) {
		t.Error("the object of archive X stays")
	}
	if !re.objectThere(ledgerKeyBoth) {
		t.Error("the object archive Y names was removed: the resume writes it again")
	}
	if got := re.ledger(); !slices.Equal(got, []string{ledgerKeyBoth}) {
		t.Errorf("ledger = %v, want the key kept", got)
	}
	// What this restore writes goes to the ledger too.
	const fresh = "2c3d4e5f-2222-4333-8444-555566667777"
	if _, err := st.Put(t.Context(), fresh, strings.NewReader("y")); err != nil {
		t.Fatal(err)
	}
	if got := re.ledger(); !slices.Equal(got, []string{ledgerKeyBoth, fresh}) {
		t.Errorf("ledger = %v after a write", got)
	}
	conn, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	b := newEnv(t, func(o *Options) { o.DB = conn; o.Storage = files })
	if held, err := b.srv.rollSweepMarker(t.Context(), files); err != nil || held != "" {
		t.Errorf("the restored server's sweep held: %q, %v", held, err)
	}
}

// An object of the ledger is this installation's: even one the restored
// database does not name (its removal failed) does not hold the restored
// server's sweep, which removes it as an orphan; an object outside the
// ledger still does.
func TestOwnSweepMarkerAloneCountsTheLedgerAsOurs(t *testing.T) {
	re := newRestoreEnv(t)
	files := re.localFiles()
	if held, err := re.srv.rollSweepMarker(t.Context(), files); err != nil || held != "" {
		t.Fatalf("marker: %q, %v", held, err)
	}
	if _, err := files.Put(t.Context(), ledgerKeyX, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(restoredNaming(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := newEnv(t, func(o *Options) { o.DB = conn }).srv.q
	for _, c := range []struct {
		mine map[string]bool
		own  bool
	}{{map[string]bool{ledgerKeyX: true}, true}, {nil, false}, {map[string]bool{ledgerKeyAlien: true}, false}} {
		mark, err := re.srv.ownSweepMarkerAlone(t.Context(), q, files, c.mine)
		if err != nil || (mark != "") != c.own {
			t.Errorf("mine %v: mark %q, %v, want own %v", c.mine, mark, err, c.own)
		}
	}
}

// A normal setup after a restore that failed removes every object of the
// ledger, then the ledger; a setup that fails keeps them. Before the
// ledger, they stayed and the new server's sweep refused to run
// (orphanTooMany).
func TestSetupRemovesWhatARestoreLeft(t *testing.T) {
	re := newRestoreEnv(t)
	re.leaveEarlierTry(ledgerKeyX, ledgerKeyBoth)
	if _, err := re.localFiles().Put(t.Context(), ledgerKeyAlien, strings.NewReader("not the restore's")); err != nil {
		t.Fatal(err)
	}
	bad := setupBody("admin")
	bad["admin"] = map[string]any{"username": "admin", "password": "short"}
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup", bad), http.StatusUnprocessableEntity)
	if !re.objectThere(ledgerKeyX) || len(re.ledger()) != 2 {
		t.Fatalf("a failed setup removed what the restore left: ledger %v", re.ledger())
	}
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup", setupBody("admin")), http.StatusCreated)
	if re.objectThere(ledgerKeyX) || re.objectThere(ledgerKeyBoth) {
		t.Error("an object of the restore stays after the setup")
	}
	if !re.ledgerGone() {
		t.Errorf("the ledger stays: %v", re.ledger())
	}
	if !re.objectThere(ledgerKeyAlien) {
		t.Error("the setup removed an object outside the ledger")
	}
}

// A restore that succeeds removes the ledger; one that fails keeps it.
func TestRestoreLedgerGoesWithASuccess(t *testing.T) {
	for _, fail := range []bool{true, false} {
		re := newRestoreEnv(t)
		re.restore = func(context.Context, io.Reader, string, serverbackup.Target, func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
			re.leaveEarlierTry(ledgerKeyX)
			if fail {
				return serverbackup.Manifest{}, serverbackup.End{}, errors.New("the archive ends early")
			}
			return serverbackup.Manifest{}, serverbackup.End{}, nil
		}
		re.archive(goodBackup, "good")
		wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)), http.StatusAccepted)
		if j := re.waitJob(); (j.State == restoreDone) == fail {
			t.Fatalf("fail %v: job = %+v", fail, j)
		}
		if re.ledgerGone() == fail {
			t.Errorf("fail %v: ledger gone = %v", fail, re.ledgerGone())
		}
		if !re.objectThere(ledgerKeyX) {
			t.Errorf("fail %v: the restore's object was removed", fail)
		}
	}
}

// A start once setup is done (a crash after a restore succeeded, or after a
// setup, before the ledger went) removes the objects of the ledger the
// database does not name, keeps those it names, then removes the ledger.
func TestStartSettlesTheLedgerOnceSetupIsDone(t *testing.T) {
	re := newRestoreEnv(t)
	re.leaveEarlierTry(ledgerKeyX, ledgerKeyBoth)
	if _, err := re.srv.db.ExecContext(t.Context(), `INSERT INTO pending_blob_deletes (object_key, since) VALUES (?, 0)`, ledgerKeyBoth); err != nil {
		t.Fatal(err)
	}
	// Not done: the ledger is kept for the resume.
	re.srv.initRestore(re.srv.restore.opts, false)
	if len(re.ledger()) != 2 || !re.objectThere(ledgerKeyX) {
		t.Fatalf("a start before setup changed the ledger: %v", re.ledger())
	}
	re.srv.initRestore(re.srv.restore.opts, true)
	if re.objectThere(ledgerKeyX) {
		t.Error("the object the database does not name stays")
	}
	if !re.objectThere(ledgerKeyBoth) {
		t.Error("the object the database names was removed")
	}
	if !re.ledgerGone() {
		t.Errorf("the ledger stays: %v", re.ledger())
	}
}

// The ledger is replaced whole: a line that is not a key is dropped, and an
// empty ledger is removed.
func TestWriteAndReadRestoreLedger(t *testing.T) {
	path := filepath.Join(t.TempDir(), restoreLedgerName)
	if err := os.WriteFile(path, []byte(ledgerKeyX+"\n../../etc/passwd\n\n"+ledgerKeyX+"\n"+ledgerKeyBoth), 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := readRestoreLedger(path)
	if err != nil || !slices.Equal(keys, []string{ledgerKeyX, ledgerKeyBoth}) {
		t.Fatalf("read = %v, %v", keys, err)
	}
	if err := writeRestoreLedger(path, []string{ledgerKeyBoth}); err != nil {
		t.Fatal(err)
	}
	if keys, err := readRestoreLedger(path); err != nil || !slices.Equal(keys, []string{ledgerKeyBoth}) {
		t.Fatalf("after a replace: %v, %v", keys, err)
	}
	if err := writeRestoreLedger(path, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an empty ledger stays: %v", err)
	}
	if keys, err := readRestoreLedger(path); err != nil || keys != nil {
		t.Errorf("no ledger: %v, %v", keys, err)
	}
}

// A ledger that is not a regular file (a FIFO left in the data folder) is
// refused at once: the restore must not wait on it for good.
func TestRestoreLedgerRefusesAFIFOAtOnce(t *testing.T) {
	for _, name := range []string{"restore-written", "restore-written.tmp"} {
		dir := t.TempDir()
		path := filepath.Join(dir, "restore-written")
		if err := syscall.Mkfifo(filepath.Join(dir, name), 0o600); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			if name == "restore-written" {
				done <- appendRestoreLedger(path, ledgerKeyX)
			} else {
				done <- writeRestoreLedger(path, []string{ledgerKeyX})
			}
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s: a FIFO taken as the ledger", name)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the ledger waits on a FIFO", name)
		}
	}
}
