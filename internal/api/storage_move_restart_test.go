package api

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// A restart between the switch and the erase (C1 of the second real test,
// 2026-12-13), through the real roll of the sweep token: the local disk is
// marked at a start (as 1.9.0 and 1.10.0 mark the storage in use), the
// files move to MinIO, then markStorageAtStart runs again as at the next
// start. The database's token and the marker of the new storage change;
// the marker of the old disk keeps the token of the switch, which its fence
// names. « Erase the old storage » still erases it all: old_deleted, the
// marker and the fence gone, the file read the same.
func TestStorageMoveEraseAfterRestartMinIO(t *testing.T) {
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := storage.S3Config{Endpoint: endpoint, Region: "us-east-1", Bucket: "corf1100-api-" + fmt.Sprint(time.Now().UnixNano()),
		Prefix: "orrby/", PathStyle: true,
		AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")), SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY"))}
	if err := makeBucket(t, cfg); err != nil {
		t.Fatal(err)
	}
	e, admin, _, _ := newMoveEnv(t)
	c := withCookie(admin)
	e.srv.now = time.Now
	e.srv.checker = checkup.Checker{TestS3: storage.TestS3}
	e.srv.newS3 = func(c storage.S3Config) (storage.Storage, error) { return storage.NewS3(c) }
	e.srv.mover = newEngineMover(e.srv)
	e.srv.moveThroughput = storage.ProbeThroughput
	var spaceID int64
	if err := e.db.QueryRowContext(t.Context(), `SELECT id FROM spaces ORDER BY id LIMIT 1`).Scan(&spaceID); err != nil {
		t.Fatal(err)
	}
	content := "the content that outlives a restart"
	id := e.putFile(spaceID, "kept.txt", []byte(content))
	read := func(when string) {
		t.Helper()
		rec := e.do(http.MethodGet, "/api/v1/nodes/"+id+"/download", nil, c)
		if rec.Code != http.StatusOK || rec.Body.String() != content {
			t.Fatalf("%s: download = %d %q", when, rec.Code, rec.Body.String())
		}
	}
	oldFiles, err := storage.NewLocal(filepath.Join(e.srv.dataDir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	token := func() string {
		t.Helper()
		v, err := e.srv.sweepSetting(t.Context(), sweepTokenSetting)
		if err != nil || v == "" {
			t.Fatalf("sweep token %q, %v", v, err)
		}
		return v
	}
	marker := func(st storage.Storage) string {
		t.Helper()
		v, err := readSweepMarker(t.Context(), st)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	e.srv.markStorageAtStart(t.Context())
	atSwitch := token()
	if got := marker(oldFiles); got != atSwitch {
		t.Fatalf("the local marker holds %q, want the token %q", got, atSwitch)
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); e.srv.StorageMoveLoop(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	body := map[string]any{"target": map[string]any{"backend": "s3", "s3": map[string]any{
		"endpoint": endpoint, "region": cfg.Region, "bucket": cfg.Bucket, "prefix": cfg.Prefix, "pathStyle": true,
		"accessKey": cfg.AccessKey.Reveal(), "secretKey": cfg.SecretKey.Reveal()}}, "acceptHistoryCap": true}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/move", body, c), http.StatusAccepted)
	waitMoveState(t, e, c, "switched")
	read("on S3")

	// The next start: the token and the marker of the current storage
	// roll; the old disk is not touched.
	e.srv.markStorageAtStart(t.Context())
	now := token()
	if now == atSwitch {
		t.Fatal("the start did not renew the sweep token")
	}
	if got := marker(e.srv.currentStorage()); got != now {
		t.Fatalf("the marker of the current storage holds %q, want %q", got, now)
	}
	if got := marker(oldFiles); got != atSwitch {
		t.Fatalf("the marker of the old disk holds %q, want the token of the switch %q", got, atSwitch)
	}

	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/old/erase", map[string]any{"confirm": true}, c), http.StatusAccepted)
	// Until the erase ends or stops (back to switched with a reason): a
	// refusal fails at once.
	var got storageMoveResponse
	for deadline := time.Now().Add(moveWait()); ; time.Sleep(50 * time.Millisecond) {
		got = decodeMoveResp(t, e.do(http.MethodGet, "/api/v1/admin/storage/move", nil, c).Body.Bytes())
		if got.Move != nil && (got.Move.State == "old_deleted" || got.Move.State == "switched" && got.Move.Reason != "") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the erase did not end: %+v", got.Move)
		}
	}
	if got.Move.State != "old_deleted" || got.Move.Reason != "" {
		t.Fatalf("state %q, reason %q after the erase, want old_deleted", got.Move.State, got.Move.Reason)
	}
	read("after the erase")
	left := 0
	if err := oldFiles.List(t.Context(), func(storage.Listed) error { left++; return nil }); err != nil {
		t.Fatal(err)
	}
	if fences, _ := filepath.Glob(filepath.Join(e.srv.dataDir, "files", "orrby-move-fence-*")); left != 0 || len(fences) != 0 {
		t.Fatalf("the old folder holds %d objects and the fences %v", left, fences)
	}
}
