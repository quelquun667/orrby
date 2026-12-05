package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestOffsitePauseAfterRestoreRule: a copy that was on, or off with a
// bucket set (one click turns it on), is turned off and flagged; one that
// was never set up, or is already paused, is left as it is.
func TestOffsitePauseAfterRestoreRule(t *testing.T) {
	on := offsiteSettings{Enabled: true, Endpoint: "https://s3.example.org", Bucket: "b", Prefix: "orrby-backups/", Keep: 3}
	setUpOff := offsiteSettings{Endpoint: "https://s3.example.org", Bucket: "b", Prefix: "p/", Keep: 2}
	for name, set := range map[string]offsiteSettings{"on": on, "off with a bucket": setUpOff} {
		next, changed := offsitePauseAfterRestore(set)
		if !changed || next.Enabled || !next.PausedAfterRestore {
			t.Errorf("%s: %+v, changed %v; want off and flagged", name, next, changed)
		}
		if next.Bucket != set.Bucket || next.Prefix != set.Prefix || next.Keep != set.Keep || next.Endpoint != set.Endpoint {
			t.Errorf("%s: the pause changed where the copies go: %+v", name, next)
		}
	}
	paused := setUpOff
	paused.PausedAfterRestore = true
	for _, off := range []offsiteSettings{defaultOffsiteSettings, {Prefix: "p/", Keep: 2}, paused} {
		if next, changed := offsitePauseAfterRestore(off); changed || next != off {
			t.Errorf("off %+v became %+v (changed %v)", off, next, changed)
		}
	}
}

// oldServerArchive writes to path the backup of a server whose off-site
// copy is on (set), with its keys in its vault and an alert of the copy.
func oldServerArchive(t *testing.T, path string, set offsiteSettings, access, secret string) {
	t.Helper()
	ctx := t.Context()
	src := t.TempDir()
	conn, err := db.Open(filepath.Join(src, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := db.Migrate(ctx, conn, filepath.Join(src, "backups"), nil); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(src, "secret.key")
	vault, err := secrets.Open(ctx, conn, slog.New(slog.DiscardHandler), keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := vault.Put(ctx, offsiteAccessKeyName, secrets.NewValue(access)); err != nil {
		t.Fatal(err)
	}
	if err := vault.Put(ctx, offsiteSecretKeyName, secrets.NewValue(secret)); err != nil {
		t.Fatal(err)
	}
	// As a save of the old server writes it with its keys (saveOffsite).
	bound, err := jsonString(set.keysFor())
	if err != nil {
		t.Fatal(err)
	}
	if err := vault.Put(ctx, offsiteKeysForName, secrets.NewValue(bound)); err != nil {
		t.Fatal(err)
	}
	raw, err := jsonString(set)
	if err != nil {
		t.Fatal(err)
	}
	q := store.New(conn)
	for k, v := range map[string]string{settingSetupDone: "true", offsiteKey: raw,
		offsiteAlertKey: `{"at":"2026-12-05T03:00:00Z","error":{"code":"offsite_unreachable","message":"x"}}`,
		offsiteLastKey: `{"at":"2026-12-05T03:00:00Z","trigger":"retry","ok":false,"duration_ms":10,"sent":[],` +
			`"removed":[],"warnings":[],"error":{"code":"offsite_unreachable","message":"x"}}`,
		offsiteBucketKey: `{"seen_at":"2026-12-04T03:00:00Z","archives":[{"name":"orrby-backup-20261204T030000Z.orrby",` +
			`"size":3,"created_at":"2026-12-04T03:00:00Z"}]}`} {
		if err := q.SetSetting(ctx, store.SetSettingParams{Key: k, Value: v}); err != nil {
			t.Fatal(err)
		}
	}
	from, err := storage.NewLocal(filepath.Join(src, "files"))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := serverbackup.Snapshot(ctx, conn, src)
	if err != nil {
		t.Fatal(err)
	}
	secretKey, err := os.ReadFile(keyPath) //nolint:gosec // G304: the test's own key
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path) //nolint:gosec // G304: the test's folder
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, _, err := serverbackup.Write(ctx, f, restorePass, serverbackup.Source{
		DatabaseCopy: snap, SecretKey: secretKey, Storage: from, OrrbyVersion: "test",
	}, nil); err != nil {
		t.Fatal(err)
	}
}

// restoredServer restores body's source on re with the real core, then
// starts the restored server as app.Run does at its first start (Recover,
// then PauseOffsiteAfterRestore). Its copies would go to open; its backup
// folder holds an archive newer than any of the old server's.
func restoredServer(t *testing.T, re *restoreEnv, body map[string]any,
	open func(storage.S3Config) (offsiteBucket, error)) (*testEnv, *bytes.Buffer) {
	t.Helper()
	ctx := t.Context()
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore/manifest", body), http.StatusOK)
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore", body), http.StatusAccepted)
	if j := re.waitJob(); j.State != restoreDone {
		t.Fatalf("job = %+v %+v", j, j.Error)
	}
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	if ok, err := serverbackup.Recover(re.data, logger); err != nil || !ok {
		t.Fatalf("recover: %v, %v", ok, err)
	}
	conn, err := db.Open(filepath.Join(re.data, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := PauseOffsiteAfterRestore(ctx, conn, logger, ""); err != nil {
		t.Fatal(err)
	}
	vault, err := secrets.Open(ctx, conn, logger, filepath.Join(re.data, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "orrby-backup-20991231T000000Z.orrby"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(o *Options) { o.DB, o.Secrets, o.BackupDir, o.Logger = conn, vault, dir, logger })
	e.srv.backups.offsite.open = open
	return e, logs
}

// wantPaused checks the restored server: its copy off and flagged, its
// alert gone, the log line, and no copy leaves when one is asked.
func wantPaused(t *testing.T, e *testEnv, logs *bytes.Buffer, opened *atomic.Int32) {
	t.Helper()
	ctx := t.Context()
	st, err := e.srv.offsiteState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Enabled || !st.PausedAfterRestore {
		t.Errorf("restored copy: enabled %v, paused_after_restore %v; want off and paused", st.Enabled, st.PausedAfterRestore)
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"paused_after_restore":true`) {
		t.Errorf("GET /admin/backup offsite = %s", raw)
	}
	for _, key := range []string{offsiteAlertKey, offsiteLastKey, offsiteBucketKey} {
		if _, err := e.srv.q.GetSetting(ctx, key); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("the old server's %s stays: %v", key, err)
		}
	}
	if st.Last != nil || st.Bucket != nil || st.NextRetryAt != nil {
		t.Errorf("GET /admin/backup shows the old server's copies: last %v, bucket %v, next_retry_at %v",
			st.Last, st.Bucket, st.NextRetryAt)
	}
	if !strings.Contains(logs.String(), "off-site copy paused after a restore") {
		t.Errorf("no log line of the pause:\n%s", logs.String())
	}
	e.srv.askOffsite(ctx, offsiteNow)
	e.srv.offsiteCatchUp(ctx, time.Now().Add(-time.Hour))
	e.srv.askOffsite(ctx, "")
	settle(e.srv)
	if n := opened.Load(); n != 0 {
		t.Errorf("a copy of the restored server left (%d buckets opened)", n)
	}
}

// TestOffsitePausedAfterARestore: the copy on in the backup, restored on a
// new server, is off and flagged at its first start, and no copy leaves;
// the next save clears the flag.
func TestOffsitePausedAfterARestore(t *testing.T) {
	re := newRestoreEnv(t)
	rs := &re.srv.restore
	rs.readManifest, rs.restore, rs.parseName = serverbackup.ReadManifest, serverbackup.Restore, serverbackup.ParseName
	set := offsiteSettings{Enabled: true, Endpoint: "https://s3.example.org", Region: "us-east-1",
		Bucket: "alex-copies", Prefix: "orrby-backups/", Keep: 2}
	oldServerArchive(t, filepath.Join(re.backups, goodBackup), set, "AKIAOLDSERVER", "the old server's secret")
	var opened atomic.Int32
	e, logs := restoredServer(t, re, folderSource(goodBackup), func(storage.S3Config) (offsiteBucket, error) {
		opened.Add(1)
		return nil, errors.New("no bucket in this test")
	})
	wantPaused(t, e, logs, &opened)
}

// TestOffsiteSetUpButOffPausedAfterARestore: a copy off in the backup but
// set up (its bucket, prefix and keys) is flagged too on the restored
// server, and the old server's facts go the same way.
func TestOffsiteSetUpButOffPausedAfterARestore(t *testing.T) {
	re := newRestoreEnv(t)
	rs := &re.srv.restore
	rs.readManifest, rs.restore, rs.parseName = serverbackup.ReadManifest, serverbackup.Restore, serverbackup.ParseName
	set := offsiteSettings{Endpoint: "https://s3.example.org", Region: "us-east-1",
		Bucket: "alex-copies", Prefix: "orrby-backups/", Keep: 1}
	oldServerArchive(t, filepath.Join(re.backups, goodBackup), set, "AKIAOLDSERVER", "the old server's secret")
	var opened atomic.Int32
	e, logs := restoredServer(t, re, folderSource(goodBackup), func(storage.S3Config) (offsiteBucket, error) {
		opened.Add(1)
		return nil, errors.New("no bucket in this test")
	})
	wantPaused(t, e, logs, &opened)
}

// TestOffsiteSaveEndsThePause: PUT /admin/backup/offsite clears the flag a
// restore set, turned on or off.
func TestOffsiteSaveEndsThePause(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			o := newOffsiteEnv(t)
			paused := offsiteSettings{Endpoint: "https://s3.example.org", Bucket: "alex-copies", Prefix: "orrby-backups/",
				Keep: 2, PausedAfterRestore: true}
			raw, err := jsonString(paused)
			if err != nil {
				t.Fatal(err)
			}
			if err := o.srv.q.SetSetting(t.Context(), store.SetSettingParams{Key: offsiteKey, Value: raw}); err != nil {
				t.Fatal(err)
			}
			if !o.state().Offsite.PausedAfterRestore {
				t.Fatal("the flag is not shown")
			}
			wantStatus(t, o.put(map[string]any{"enabled": enabled, "keep": 2, "s3": map[string]any{
				"endpoint": "https://s3.example.org", "bucket": "alex-copies", "prefix": "other-server/",
				"accessKey": "AKIANEW", "secretKey": "a new secret"}}), http.StatusOK)
			if st := o.state().Offsite; st.PausedAfterRestore || st.Enabled != enabled {
				t.Errorf("after the save: enabled %v, paused_after_restore %v", st.Enabled, st.PausedAfterRestore)
			}
		})
	}
}
