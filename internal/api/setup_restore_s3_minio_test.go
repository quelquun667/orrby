package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// cutFirstOpen cuts the first read of a real bucket after `after` bytes.
type cutFirstOpen struct {
	restoreBucket
	after int64

	mu    sync.Mutex
	opens []int64
}

func (c *cutFirstOpen) OpenAt(ctx context.Context, name string, offset int64, etag string) (io.ReadCloser, error) {
	rc, err := c.restoreBucket.OpenAt(ctx, name, offset, etag)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.opens = append(c.opens, offset)
	if err != nil || len(c.opens) > 1 {
		return rc, err
	}
	return struct {
		io.Reader
		io.Closer
	}{io.MultiReader(io.LimitReader(rc, c.after), errReader{io.ErrUnexpectedEOF}), rc}, nil
}

// TestRestoreFromABucketEndToEnd, on the test MinIO: an archive in a
// bucket, listed, downloaded with a cut then resumed (Range and If-Match of
// the real service), its manifest read, restored, and the restored account
// signs in with its password.
func TestRestoreFromABucketEndToEnd(t *testing.T) {
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	ctx := t.Context()
	access, secret := os.Getenv("ORRBY_TEST_S3_ACCESS_KEY"), os.Getenv("ORRBY_TEST_S3_SECRET_KEY")
	cfg := storage.S3Config{
		Endpoint: endpoint, Bucket: "orrby-setup-dl-" + fmt.Sprint(time.Now().UnixNano()), Prefix: "orrby-backups/",
		PathStyle: true, Region: "us-east-1", AccessKey: secrets.NewValue(access), SecretKey: secrets.NewValue(secret),
	}
	if err := makeBucket(t, cfg); err != nil {
		t.Fatal(err)
	}

	// The backed up server: local storage, an account, a 300 KiB object.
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
	if _, err := secrets.Open(ctx, conn, slog.New(slog.DiscardHandler), keyPath); err != nil {
		t.Fatal(err)
	}
	const password = "the password of alex, long enough"
	hash, err := auth.HashPassword(ctx, password, auth.Params{Memory: 64, Time: 1, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	q := store.New(conn)
	if _, err := q.CreateUser(ctx, store.CreateUserParams{Username: "alex", PasswordHash: sql.NullString{String: hash, Valid: true},
		IsAdmin: true, Source: "local"}); err != nil {
		t.Fatal(err)
	}
	if err := q.SetSetting(ctx, store.SetSettingParams{Key: settingSetupDone, Value: "true"}); err != nil {
		t.Fatal(err)
	}
	from, err := storage.NewLocal(filepath.Join(src, "files"))
	if err != nil {
		t.Fatal(err)
	}
	blob := make([]byte, 300<<10)
	_, _ = rand.Read(blob)
	key := uuid.NewString()
	if _, err := from.Put(ctx, key, bytes.NewReader(blob)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at)
		VALUES (?, 'n', 1, ?, 0)`, key, len(blob)); err != nil {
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
	const pass = "a passphrase long enough"
	name := "orrby-backup-20261205T030000Z.orrby"
	archive := filepath.Join(t.TempDir(), name)
	af, err := os.Create(archive) //nolint:gosec // G304: the test's folder
	if err != nil {
		t.Fatal(err)
	}
	if _, end, err := serverbackup.Write(ctx, af, pass, serverbackup.Source{
		DatabaseCopy: snap, SecretKey: secretKey, Storage: from, OrrbyVersion: "test",
	}, nil); err != nil || len(end.Missing) != 0 {
		t.Fatalf("backup: %v, missing %v", err, end.Missing)
	}
	info, err := af.Stat()
	if err != nil {
		t.Fatal(err)
	}
	bucket, err := storage.NewS3Archives(cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Put reads a small file from its offset, not its start: rewind it.
	if _, err := af.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if err := bucket.Put(ctx, name, af, info.Size(), nil); err != nil {
		t.Fatal(err)
	}
	_ = af.Close()

	// The new installation, with the real core.
	re := newRestoreEnv(t)
	rs := &re.srv.restore
	rs.readManifest, rs.restore, rs.parseName = serverbackup.ReadManifest, serverbackup.Restore, serverbackup.ParseName
	rs.downloadRetryWait = 10 * time.Millisecond
	var cut *cutFirstOpen
	rs.openBucket = func(c storage.S3Config) (restoreBucket, error) {
		b, err := openRestoreBucket(c)
		if err != nil {
			return nil, err
		}
		cut = &cutFirstOpen{restoreBucket: b, after: 100 << 10}
		return cut, nil
	}
	in := map[string]any{"endpoint": endpoint, "region": "us-east-1", "bucket": cfg.Bucket, "prefix": "orrby-backups/",
		"pathStyle": true, "accessKey": access, "secretKey": secret}

	rec := re.do(http.MethodPost, "/api/v1/setup/restore/s3/list", map[string]any{"s3": in})
	wantStatus(t, rec, http.StatusOK)
	list := decodeInto[struct {
		Archives []restoreArchive `json:"archives"`
	}](t, rec)
	if len(list.Archives) != 1 || list.Archives[0].Name != name || list.Archives[0].Size != info.Size() {
		t.Fatalf("list = %+v", list)
	}
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore/s3/download", map[string]any{"s3": in, "name": name}), http.StatusAccepted)
	st := re.waitS3("the end of the download", finished)
	cut.mu.Lock()
	opens := cut.opens
	cut.mu.Unlock()
	if len(opens) != 2 || opens[0] != 0 || opens[1] != 100<<10 {
		t.Errorf("opens at %v; want [0 %d]", opens, 100<<10)
	}
	if sumFile(t, filepath.Join(re.srv.restoreUploadDir(), st.Upload.ID)) != sumFile(t, archive) {
		t.Fatal("the downloaded archive differs from the bucket's")
	}
	noSecretUnder(t, re.data, re.srv.uploadDir)
	for _, dir := range []string{re.data, re.srv.uploadDir} {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(secret)) { //nolint:gosec // G304: the test's folders
					t.Errorf("the secret key of the bucket is in %s", p)
				}
			}
			return nil
		})
	}

	body := uploadSource(st.Upload.ID)
	body["passphrase"] = pass
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore/manifest", body), http.StatusOK)
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore", body), http.StatusAccepted)
	if j := re.waitJob(); j.State != restoreDone {
		t.Fatalf("job = %+v %+v", j, j.Error)
	}
	// The restart puts the restored database in place; its account signs in.
	if ok, err := serverbackup.Recover(re.data, slog.New(slog.DiscardHandler)); err != nil || !ok {
		t.Fatalf("recover: %v, %v", ok, err)
	}
	restored, err := db.Open(filepath.Join(re.data, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restored.Close() }()
	u, err := store.New(restored).GetUserByUsername(ctx, "alex")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := auth.VerifyPassword(ctx, password, u.PasswordHash.String); err != nil || !ok {
		t.Errorf("the restored account does not sign in: %v, %v", ok, err)
	}
}

func sumFile(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // G304: the test's folders
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}
