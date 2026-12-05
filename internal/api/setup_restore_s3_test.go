package api

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// The key that checks a restored bucket answers is one the storage takes:
// any other is refused before the bucket is asked, and every restore to a
// bucket failed with restore_storage_unreachable.
func TestRestoreProbeKeyIsAValidS3Key(t *testing.T) {
	if !storage.ValidKey(restoreProbeKey) {
		t.Fatalf("restoreProbeKey %q is not a key the storage accepts", restoreProbeKey)
	}
	// Never the key of a file: those are random (version 4) UUIDs.
	if u, err := uuid.Parse(restoreProbeKey); err != nil || u.Version() == 4 {
		t.Errorf("restoreProbeKey %q could be the key of a file", restoreProbeKey)
	}
}

// TestRestoreIntoS3Bucket restores a real backup of a server that stores
// in a bucket, on the test MinIO: openRestoredStorage opens the bucket the
// restored database names, and the objects of the backup are put there.
func TestRestoreIntoS3Bucket(t *testing.T) {
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	ctx := t.Context()
	cfg := storage.S3Config{
		Endpoint: endpoint, Bucket: "orrby-restore-" + fmt.Sprint(time.Now().UnixNano()), Prefix: "orrby/", PathStyle: true,
		Region:    "us-east-1",
		AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")),
		SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY")),
	}
	if err := makeBucket(t, cfg); err != nil {
		t.Fatal(err)
	}

	// The backed up server: its database names the bucket, its vault holds
	// the bucket's keys, and two objects are named by its history.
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
	for k, v := range map[string]string{
		storage.SettingKind: storage.KindS3, storage.SettingS3Endpoint: cfg.Endpoint,
		storage.SettingS3Bucket: cfg.Bucket, storage.SettingS3Region: cfg.Region,
		storage.SettingS3Prefix: cfg.Prefix, storage.SettingS3PathStyle: strconv.FormatBool(cfg.PathStyle),
	} {
		if _, err := conn.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)`, k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := vault.Put(ctx, storage.SecretS3AccessKey, cfg.AccessKey); err != nil {
		t.Fatal(err)
	}
	if err := vault.Put(ctx, storage.SecretS3SecretKey, cfg.SecretKey); err != nil {
		t.Fatal(err)
	}
	from, err := storage.NewLocal(filepath.Join(src, "files"))
	if err != nil {
		t.Fatal(err)
	}
	objects := map[string]string{uuid.NewString(): "first object", uuid.NewString(): "second object"}
	for k, v := range objects {
		if _, err := from.Put(ctx, k, bytes.NewReader([]byte(v))); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, `INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at)
			VALUES (?, 'n', 1, ?, 0)`, k, len(v)); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := serverbackup.Snapshot(ctx, conn, src)
	if err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(keyPath) //nolint:gosec // G304: the test's own key
	if err != nil {
		t.Fatal(err)
	}
	const pass = "a passphrase long enough"
	var archive bytes.Buffer
	if _, end, err := serverbackup.Write(ctx, &archive, pass, serverbackup.Source{
		DatabaseCopy: snap, SecretKey: key, Storage: from, OrrbyVersion: "test",
	}, nil); err != nil || len(end.Missing) != 0 {
		t.Fatalf("backup: %v, missing %v", err, end.Missing)
	}

	// The new installation restores it: the bucket answers the probe, and
	// the objects are put in it.
	re := newRestoreEnv(t)
	// An earlier try of a local archive left an object: of no use to a
	// server that stores in a bucket, it goes, and the bucket gets no ledger.
	re.leaveEarlierTry(ledgerKeyX)
	m, end, err := serverbackup.Restore(ctx, &archive, pass, serverbackup.Target{
		DataDir: re.data, KnownSchema: re.srv.restore.known, Storage: re.srv.openRestoredStorage,
	}, nil)
	if err != nil {
		t.Fatalf("restore to the bucket: %v", err)
	}
	if re.objectThere(ledgerKeyX) || !re.ledgerGone() {
		t.Errorf("after a restore to a bucket: local object there %v, ledger %v", re.objectThere(ledgerKeyX), re.ledger())
	}
	if m.Storage.Kind != storage.KindS3 || len(end.Missing) != 0 {
		t.Errorf("manifest storage %+v, missing %v", m.Storage, end.Missing)
	}
	bucket, err := storage.NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range objects {
		o, err := bucket.Open(context.Background(), k)
		if err != nil {
			t.Fatalf("object %s is not in the bucket: %v", k, err)
		}
		b, err := io.ReadAll(o)
		_ = o.Close()
		if err != nil || string(b) != v {
			t.Errorf("object %s = %q, %v; want %q", k, b, err, v)
		}
	}
	// What the restore created is in the S3 ledger of that bucket (a
	// success through runRestore removes it); the marker is not.
	id, keys, found, err := readRestoreLedgerS3(re.srv.restoreLedgerS3Path())
	if err != nil || !found || id != cfg.Identity() || len(keys) != len(objects) {
		t.Errorf("S3 ledger = %+v %v %v %v", id, keys, found, err)
	}
	for _, k := range keys {
		if _, ok := objects[k]; !ok {
			t.Errorf("the S3 ledger notes %s", k)
		}
	}
	re.srv.finishRestoreLedgerS3(cfg.Identity())
	if _, _, found, _ := readRestoreLedgerS3(re.srv.restoreLedgerS3Path()); found {
		t.Error("the S3 ledger stays after a success")
	}
}
