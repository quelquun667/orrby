package api

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestMoveS3ToS3Encrypted (MinIO): in state on, a move from one bucket to
// another writes the target encrypted (the factory's S3), the files read
// the same all along, the old bucket shows as encrypted and is erased
// through S3Plain. There is no object of 1.11.1 to meet: a move does not
// start during a pass, and an object in the clear is refused in state on.
func TestMoveS3ToS3Encrypted(t *testing.T) {
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	bucketCfg := func(name string) storage.S3Config {
		cfg := storage.S3Config{Endpoint: endpoint, Region: "us-east-1", Bucket: fmt.Sprint(name, time.Now().UnixNano()),
			Prefix: "orrby/", PathStyle: true,
			AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")), SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY"))}
		if err := makeBucket(t, cfg); err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	from, to := bucketCfg("crois-from-"), bucketCfg("crois-to-")
	factory := storage.NewFactory(storage.NewCrypt())
	crypt := factory.Crypt()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	keyID := filecrypt.KeyID(key)
	ring, err := filecrypt.NewKeyring(map[string][]byte{keyID: key})
	if err != nil {
		t.Fatal(err)
	}
	crypt.SetRing(ring)
	crypt.SetState(filecrypt.StateOn)
	keyPath := filepath.Join(t.TempDir(), "secret.key")
	e := newEnv(t, func(o *Options) {
		v, err := secrets.Open(t.Context(), o.DB, slog.New(slog.DiscardHandler), keyPath)
		if err != nil {
			t.Fatal(err)
		}
		cur, err := factory.S3(from)
		if err != nil {
			t.Fatal(err)
		}
		o.Secrets, o.DataDir, o.StorageFactory = v, t.TempDir(), factory
		o.Storage = storage.NewHolder(cur, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	})
	admin := e.setupAdmin()
	c := withCookie(admin)
	ctx := t.Context()
	// The managed storage as setup and the files encryption leave it.
	for k, v := range map[string]string{
		storage.SettingKind: storage.KindS3, storage.SettingS3Endpoint: from.Endpoint, storage.SettingS3Region: from.Region,
		storage.SettingS3Bucket: from.Bucket, storage.SettingS3Prefix: from.Prefix, storage.SettingS3PathStyle: "true",
	} {
		if err := e.srv.q.SetSetting(ctx, store.SetSettingParams{Key: k, Value: v}); err != nil {
			t.Fatal(err)
		}
	}
	for n, v := range map[string]secrets.Value{storage.SecretS3AccessKey: from.AccessKey, storage.SecretS3SecretKey: from.SecretKey} {
		if err := e.srv.secrets.Put(ctx, n, v); err != nil {
			t.Fatal(err)
		}
	}
	e.exec(`UPDATE files_crypt SET key_id = ?, state = 'encrypting'`, keyID)
	e.exec(`UPDATE files_crypt SET state = 'on'`)
	e.srv.now = time.Now
	e.srv.checker = checkup.Checker{TestS3: storage.TestS3}
	e.srv.mover = newEngineMover(e.srv)
	e.srv.moveThroughput = storage.ProbeThroughput

	var spaceID int64
	if err := e.db.QueryRowContext(ctx, `SELECT id FROM spaces ORDER BY id LIMIT 1`).Scan(&spaceID); err != nil {
		t.Fatal(err)
	}
	content := randomBytes(t, 2*65536+3)
	id := e.putFile(spaceID, "moved.bin", content)
	wantSealed(t, "source bucket", rawStored(t, e.srv, keyOf("moved.bin")), content)
	read := func(when string) {
		t.Helper()
		rec := e.do(http.MethodGet, "/api/v1/nodes/"+id+"/download", nil, c)
		if rec.Code != http.StatusOK || rec.Body.String() != string(content) {
			t.Fatalf("%s: download = %d, %d bytes", when, rec.Code, rec.Body.Len())
		}
	}
	read("before")
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); e.srv.StorageMoveLoop(loopCtx) }()
	t.Cleanup(func() { cancel(); <-done })

	body := map[string]any{"target": map[string]any{"backend": "s3", "s3": map[string]any{
		"endpoint": endpoint, "region": to.Region, "bucket": to.Bucket, "prefix": to.Prefix, "pathStyle": true,
		"accessKey": to.AccessKey.Reveal(), "secretKey": to.SecretKey.Reveal()}}, "acceptHistoryCap": true}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/move", body, c), http.StatusAccepted)
	got := waitMoveState(t, e, c, "switched")
	if got.Old == nil || got.Old.Objects < 1 || !got.Old.Encrypted {
		t.Fatalf("switched: old storage %+v, want encrypted, with the object", got.Old)
	}
	read("on the second bucket")
	cur, _ := e.srv.blobs.Current()
	if s3, ok := cur.(*storage.S3); !ok || !s3.Encrypted() {
		t.Fatalf("the managed storage is %T, want an encrypted S3", cur)
	}
	wantSealed(t, "target bucket", rawStored(t, e.srv, keyOf("moved.bin")), content)

	// The old bucket, read by S3Plain, is erased whole.
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/old/erase", map[string]any{"confirm": true}, c), http.StatusAccepted)
	waitMoveState(t, e, c, "old_deleted")
	read("after the erase")
	plainFrom, err := factory.S3Plain(from)
	if err != nil {
		t.Fatal(err)
	}
	left := 0
	if err := plainFrom.List(ctx, func(storage.Listed) error { left++; return nil }); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("the old bucket holds %d objects after the erase", left)
	}
}
