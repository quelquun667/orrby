package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// A setup that starts and ends while a restore request's body is still
// arriving: the restore is refused afterwards, nothing is read or queued, and
// the new installation stays.
func TestRestoreRefusedWhenSetupEndsDuringItsBody(t *testing.T) {
	re := newRestoreEnv(t)
	re.archive(goodBackup, "good")
	var runs atomic.Int32
	re.restore = func(context.Context, io.Reader, string, serverbackup.Target, func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
		runs.Add(1)
		return serverbackup.Manifest{}, serverbackup.End{}, nil
	}
	body, err := json.Marshal(folderSource(goodBackup))
	if err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/setup/restore", pr)
	r.Header.Set("Origin", testOrigin)
	r.Header.Set(setupCodeHeader, re.srv.SetupCode())
	rec := httptest.NewRecorder()
	served := make(chan struct{})
	go func() {
		defer close(served)
		re.h.ServeHTTP(rec, r)
	}()
	// The handler reads the first bytes: it passed refuseRestore.
	if _, err := pw.Write(body[:5]); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup", setupBody("admin")), http.StatusCreated)
	if _, err := pw.Write(body[5:]); err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	<-served
	wantError(t, rec, http.StatusConflict, "setup_done")
	settle(re.srv)
	re.srv.restore.mu.Lock()
	job, starting := re.srv.restore.job, re.srv.restore.starting
	re.srv.restore.mu.Unlock()
	if job != nil || starting || runs.Load() != 0 || re.dones.Load() != 0 {
		t.Errorf("job %+v, starting %v, %d restores, %d restarts", job, starting, runs.Load(), re.dones.Load())
	}
	if n := re.count(`SELECT count(*) FROM users`); n != 1 {
		t.Errorf("%d accounts", n)
	}
}

// A restore stopped by a full disk halfway resumes with only the room the
// objects still missing need: those it wrote are kept, so not needed again.
func TestRestoreResumesWithTheRoomStillMissing(t *testing.T) {
	re := newRestoreEnv(t)
	re.archive(goodBackup, "good")
	m, err := fakeManifest(re.srv.restore.known)(t.Context(), strings.NewReader("good"), restorePass)
	if err != nil {
		t.Fatal(err)
	}
	const written = 3000 // of the 5000 bytes of objects
	re.restore = func(context.Context, io.Reader, string, serverbackup.Target, func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
		for i, size := range []int{2000, 1000} {
			dir := filepath.Join(re.data, "files", []string{"objects", "thumbs"}[i], "ab")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return serverbackup.Manifest{}, serverbackup.End{}, err
			}
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("ab%d", i)), make([]byte, size), 0o600); err != nil {
				return serverbackup.Manifest{}, serverbackup.End{}, err
			}
		}
		return serverbackup.Manifest{}, serverbackup.End{}, fmt.Errorf("%w: %w", serverbackup.ErrNoSpace, syscall.ENOSPC)
	}
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)), http.StatusAccepted)
	if j := re.waitJob(); j.State != restoreFailed || j.Error == nil || j.Error.Code != "backup_no_space" {
		t.Fatalf("job = %+v", j)
	}
	need := restoreRoomNeededWith(m, written)
	if need >= restoreRoomNeeded(m) || need != restoreRoomNeededWith(serverbackup.Manifest{DatabaseBytes: m.DatabaseBytes,
		ObjectBytes: m.ObjectBytes - written, Storage: m.Storage}, 0) {
		t.Fatalf("need %d after %d bytes written, %d before", need, written, restoreRoomNeeded(m))
	}
	re.free.Store(need - 1)
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)), http.StatusInsufficientStorage, "backup_no_space")
	re.restore = func(context.Context, io.Reader, string, serverbackup.Target, func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
		return serverbackup.Manifest{}, serverbackup.End{}, nil
	}
	re.free.Store(need)
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)), http.StatusAccepted)
	if j := re.waitJob(); j.State != restoreDone {
		t.Errorf("job = %+v", j)
	}
	// Never below what the database needs, nor for a bucket.
	if restoreRoomNeededWith(m, 1<<40) != restoreRoomNeeded(serverbackup.Manifest{DatabaseBytes: m.DatabaseBytes, Storage: m.Storage}) {
		t.Error("more bytes present than the objects hold lowered the need further")
	}
	s3 := m
	s3.Storage.Kind = storage.KindS3
	if restoreRoomNeededWith(s3, written) != restoreRoomNeeded(s3) {
		t.Error("a bucket's restore counts the local files")
	}
}

// An archive sent to restore is removed once a normal setup is done; a
// setup that fails keeps it.
func TestSetupRemovesTheArchiveSentToRestore(t *testing.T) {
	re := newRestoreEnv(t)
	id := re.createUpload(4)
	wantStatus(t, re.patch(id, 0, "good"), http.StatusNoContent)
	bad := setupBody("admin")
	bad["admin"] = map[string]any{"username": "admin", "password": "short"}
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup", bad), http.StatusUnprocessableEntity)
	if ids := re.srv.restoreUploadIDs(); len(ids) != 1 {
		t.Fatalf("a failed setup removed the upload: %v", ids)
	}
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup", setupBody("admin")), http.StatusCreated)
	if _, err := os.Lstat(re.srv.restoreUploadDir()); !os.IsNotExist(err) {
		t.Errorf("the upload folder stays after setup: %v", err)
	}
}

// The restored database gets new sweep tokens: on a storage the backed-up
// server still marks, the restored server's sweep holds instead of deleting
// what that server added after the backup.
func TestRestoredDatabaseDoesNotMatchTheOldSweepMarker(t *testing.T) {
	re := newRestoreEnv(t)
	const old = "token-of-the-backed-up-server"
	dbPath := restoredDB(t, map[string]string{storage.SettingKind: storage.KindLocal,
		sweepTokenSetting: old, sweepNextTokenSetting: old})
	st, err := re.srv.openRestoredStorage(t.Context(), dbPath, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	// The backed-up server's marker, as it left it in the shared storage.
	if _, err := st.Put(t.Context(), sweepMarkerKey, strings.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	tokens := map[string]bool{}
	for _, k := range []string{sweepTokenSetting, sweepNextTokenSetting} {
		var v string
		if err := conn.QueryRowContext(t.Context(), `SELECT value FROM settings WHERE key = ?`, k).Scan(&v); err != nil {
			t.Fatal(err)
		}
		if v == "" || v == old {
			t.Errorf("%s = %q after the restore", k, v)
		}
		tokens[v] = true
	}
	if len(tokens) != 2 {
		t.Errorf("tokens = %v", tokens)
	}
	b := newEnv(t, func(o *Options) { o.DB = conn; o.Storage = st })
	held, err := b.srv.rollSweepMarker(t.Context(), st)
	if err != nil || held == "" {
		t.Errorf("rollSweepMarker = %q, %v: the restored server's sweep must hold", held, err)
	}
	if got, err := readSweepMarker(t.Context(), st); err != nil || got != old {
		t.Errorf("marker = %q, %v: it must stay as the backed-up server left it", got, err)
	}
}

// The marker this new installation left on its own local storage, before
// its setup, is taken over by the restored database when the restored
// database names everything else in the storage: the restored server sweeps
// the storage the restore filled. Another database's marker, or an object
// the restored database does not name, holds the restored server's sweep.
// The storage itself is never written: a restore that fails leaves this
// installation's sweep as it was.
func TestRestoreTakesOverOnlyItsOwnSweepMarker(t *testing.T) {
	const old = "token-of-the-backed-up-server"
	const named, foreign = "0b9e5a52-7c5e-4d5b-9f0e-3c1a2b3c4d5e", "7d1f0c2e-5a4b-4c3d-8e9f-0a1b2c3d4e5f"
	ownMarker := func(t *testing.T, re *restoreEnv, files storage.Storage) {
		if held, err := re.srv.rollSweepMarker(t.Context(), files); err != nil || held != "" {
			t.Fatalf("the new installation's marker: %q, %v", held, err)
		}
	}
	put := func(t *testing.T, files storage.Storage, key, content string) {
		if _, err := files.Put(t.Context(), key, strings.NewReader(content)); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		// before fills the local storage of the new installation.
		before   func(t *testing.T, re *restoreEnv, files storage.Storage)
		wantHeld bool
	}{
		{"own marker alone", ownMarker, false},
		{"own marker and an object of an earlier try", func(t *testing.T, re *restoreEnv, files storage.Storage) {
			ownMarker(t, re, files)
			put(t, files, named, "kept")
		}, false},
		{"own marker and an object of another server", func(t *testing.T, re *restoreEnv, files storage.Storage) {
			put(t, files, foreign, "not ours")
			ownMarker(t, re, files)
		}, true},
		{"another database's marker", func(t *testing.T, _ *restoreEnv, files storage.Storage) {
			put(t, files, sweepMarkerKey, old)
		}, true},
		{"no marker", func(*testing.T, *restoreEnv, storage.Storage) {}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			re := newRestoreEnv(t)
			files, err := storage.NewLocal(filepath.Join(re.data, "files"))
			if err != nil {
				t.Fatal(err)
			}
			tc.before(t, re, files)
			before, err := readSweepMarker(t.Context(), files)
			if err != nil {
				t.Fatal(err)
			}
			dbPath := restoredDB(t, map[string]string{storage.SettingKind: storage.KindLocal,
				sweepTokenSetting: old, sweepNextTokenSetting: old})
			// The restored database names the object an earlier try wrote.
			conn, err := db.Open(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			if _, err := conn.ExecContext(t.Context(), `INSERT INTO pending_blob_deletes (object_key, since) VALUES (?, 0)`, named); err != nil {
				t.Fatal(err)
			}
			st, err := re.srv.openRestoredStorage(t.Context(), dbPath, make([]byte, 32))
			if err != nil {
				t.Fatal(err)
			}
			if got, err := readSweepMarker(t.Context(), st); err != nil || got != before {
				t.Fatalf("marker = %q, %v right after opening the storage, want %q: the restore wrote it", got, err, before)
			}
			b := newEnv(t, func(o *Options) { o.DB = conn; o.Storage = st })
			held, err := b.srv.rollSweepMarker(t.Context(), st)
			if err != nil {
				t.Fatal(err)
			}
			if (held != "") != tc.wantHeld {
				t.Errorf("the restored server's sweep held = %q, want held %v", held, tc.wantHeld)
			}
			after, err := readSweepMarker(t.Context(), st)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantHeld && after != before {
				t.Errorf("marker = %q, want %q as it was before the restore", after, before)
			}
			if !tc.wantHeld && (after == "" || after == before) {
				t.Errorf("marker = %q (before %q): the restored server did not mark the storage", after, before)
			}
		})
	}
}

func TestOwnSweepMarker(t *testing.T) {
	for _, c := range []struct {
		mark, cur, next string
		want            bool
	}{
		{"a", "a", "b", true},
		{"b", "a", "b", true}, // a crash between two steps of rollSweepMarker
		{"c", "a", "b", false},
		{"", "", "", false},
		{"", "a", "", false},
	} {
		if got := ownSweepMarker(c.mark, c.cur, c.next); got != c.want {
			t.Errorf("ownSweepMarker(%q, %q, %q) = %v", c.mark, c.cur, c.next, got)
		}
	}
}

// The sweep and the deletes of the new installation stop while a restore
// runs, and after it until the restart; a restore that fails lets them run.
func TestRestoreHoldsTheDeletes(t *testing.T) {
	for _, fail := range []bool{false, true} {
		re := newRestoreEnv(t)
		var during atomic.Bool
		var tour atomic.Value
		re.restore = func(ctx context.Context, _ io.Reader, _ string, _ serverbackup.Target, _ func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
			during.Store(re.srv.deleteHold.holding())
			tour.Store(re.srv.sweepOrphans(ctx).Held)
			if fail {
				return serverbackup.Manifest{}, serverbackup.End{}, errors.New("the archive ends early")
			}
			return serverbackup.Manifest{}, serverbackup.End{}, nil
		}
		re.archive(goodBackup, "good")
		wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore", folderSource(goodBackup)), http.StatusAccepted)
		j := re.waitJob()
		if (j.State == restoreDone) == fail {
			t.Fatalf("fail %v: job = %+v", fail, j)
		}
		if !during.Load() {
			t.Errorf("fail %v: the deletes were not held during the restore", fail)
		}
		if got := tour.Load(); got != "a sweep is already running" {
			t.Errorf("fail %v: a tour during the restore: held %q", fail, got)
		}
		if got := re.srv.orphans.run.TryLock(); got != fail {
			t.Errorf("fail %v: the sweep could run after the restore = %v", fail, got)
		} else if got {
			re.srv.orphans.run.Unlock()
		}
		if got := re.srv.deleteHold.holding(); got == fail {
			t.Errorf("fail %v: deletes held after the restore = %v", fail, got)
		}
	}
}

// A new upload is refused while a PATCH of the one before still writes: the
// creation would remove its files, the PATCH would go on writing to a removed
// file, and the bytes it adds were counted as free.
func TestRestoreUploadNotReplacedWhileItIsWritten(t *testing.T) {
	re := newRestoreEnv(t)
	first := re.createUpload(4)
	pr, pw := io.Pipe()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPatch, restoreUploadBase+first, pr)
	r.Header.Set("Origin", testOrigin)
	r.Header.Set(setupCodeHeader, re.srv.SetupCode())
	r.Header.Set("Tus-Resumable", "1.0.0")
	r.Header.Set("Upload-Offset", "0")
	r.Header.Set("Content-Type", "application/offset+octet-stream")
	rec := httptest.NewRecorder()
	served := make(chan struct{})
	go func() {
		defer close(served)
		re.h.ServeHTTP(rec, r)
	}()
	// tusd reads the first bytes: the PATCH is under way.
	if _, err := pw.Write([]byte("go")); err != nil {
		t.Fatal(err)
	}
	wantError(t, re.tus(http.MethodPost, "/api/v1/setup/restore/upload/", "", "Upload-Length", "4"),
		http.StatusConflict, "upload_busy")
	if ids := re.srv.restoreUploadIDs(); len(ids) != 1 || ids[0] != first {
		t.Fatalf("uploads while the PATCH runs = %v", ids)
	}
	if _, err := pw.Write([]byte("od")); err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	<-served
	wantStatus(t, rec, http.StatusNoContent)
	if up := re.status().Upload; up == nil || up.ID != first || up.Received != 4 {
		t.Fatalf("upload = %+v", up)
	}
	// Once the PATCH ended, a new upload replaces it, and the old id is gone.
	second := re.createUpload(4)
	if ids := re.srv.restoreUploadIDs(); len(ids) != 1 || ids[0] != second {
		t.Errorf("uploads = %v", ids)
	}
	wantError(t, re.patch(first, 4, ""), http.StatusNotFound, "not_found")
}
