package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestBlobCleanupWithMinio (decision 3, real S3; see TestUploadToMinio for
// the variables): S3 unreachable while the trash is emptied, the answer
// comes at once and the object stays queued; an object stored by a finish
// that never made its node (Orrby stopped) has an intent. Once S3 is back,
// one cleanup deletes both from the bucket.
func TestBlobCleanupWithMinio(t *testing.T) {
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := storage.S3Config{
		Endpoint: endpoint, Bucket: "orrby-clean-" + fmt.Sprint(time.Now().UnixNano()), Prefix: "orrby/", PathStyle: true,
		AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")),
		SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY")),
	}
	s3, err := storage.NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := makeBucket(t, cfg); err != nil {
		t.Fatal(err)
	}
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	downCfg := cfg
	downCfg.Endpoint = "http://" + ln.Addr().String()
	_ = ln.Close()
	unreachable, err := storage.NewS3(downCfg)
	if err != nil {
		t.Fatal(err)
	}

	u := newUploadEnv(t)
	holder := storage.NewHolder(s3, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	u.srv.storage = holder
	content := strings.Repeat("abc", 1000)
	loc := u.mustCreate(u.alexC, len(content), u.alexMeta("gone.txt"))
	rec := u.patch(u.alexC, loc, 0, content)
	wantStatus(t, rec, http.StatusNoContent)
	n, err := u.srv.q.GetNode(t.Context(), rec.Header().Get(headerNodeID))
	if err != nil {
		t.Fatal(err)
	}
	trashed := n.ObjectKey.String
	orphan := uuid.NewString()
	if _, err := s3.Put(t.Context(), orphan, strings.NewReader("orphan")); err != nil {
		t.Fatal(err)
	}
	u.exec(`INSERT INTO upload_intents (object_key, upload_id, since) VALUES (?, 'gone', ?)`, orphan, u.clock.Unix())
	u.exec(`UPDATE nodes SET deleted_at = ?, trash_batch = 'b1' WHERE id = ?`, u.clock.Unix(), n.ID)

	holder.Set(unreachable, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	start := time.Now()
	wantStatus(t, u.do(http.MethodDelete, "/api/v1/trash", nil, withCookie(u.alexC)), http.StatusNoContent)
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("emptying the trash with S3 unreachable took %v", d)
	}
	if _, err := s3.Stat(t.Context(), trashed); err != nil {
		t.Fatalf("Stat of the trashed object while S3 was unreachable = %v, want it still there", err)
	}

	holder.Set(s3, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	u.cleanOnce()
	for _, key := range []string{trashed, orphan} {
		if _, err := s3.Stat(t.Context(), key); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Stat(%s) after the cleanup = %v, want ErrNotFound", key, err)
		}
	}
	if q := u.count(`SELECT count(*) FROM pending_blob_deletes`) + u.count(`SELECT count(*) FROM upload_intents`); q != 0 {
		t.Errorf("%d rows left in the queues", q)
	}
}
