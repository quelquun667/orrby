package api

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestSweepWithMinio runs the sweep on a real S3 service: files sent by
// tus, one of them in the trash, an upload half sent, more than one page of
// objects (1000 a page), orphans put by hand under keys of Orrby, and
// objects that are not Orrby's (another name under the prefix, a key
// outside it). S3 dates cannot be set, so the server's clock is moved two
// days forward: everything looks old, and only the references keep the
// objects.
func TestSweepWithMinio(t *testing.T) {
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := storage.S3Config{
		Endpoint: endpoint, Bucket: "orrby-sweep-" + fmt.Sprint(time.Now().UnixNano()), Prefix: "orrby/", PathStyle: true,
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
	outside := cfg
	outside.Prefix = "other-app/"
	other, err := storage.NewS3(outside)
	if err != nil {
		t.Fatal(err)
	}

	u := newUploadEnv(t)
	u.srv.storage = storage.NewHolder(s3, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	send := func(name, content string) string {
		loc := u.mustCreate(u.alexC, len(content), u.alexMeta(name))
		rec := u.patch(u.alexC, loc, 0, content)
		wantStatus(t, rec, http.StatusNoContent)
		n, err := u.srv.q.GetNode(t.Context(), rec.Header().Get(headerNodeID))
		if err != nil {
			t.Fatal(err)
		}
		return n.ObjectKey.String
	}
	live := send("live.txt", "live file")
	trashed := send("trashed.txt", "trashed file")
	u.exec(`UPDATE nodes SET deleted_at = ?, trash_batch = 'b1' WHERE object_key = ?`, u.clock.Unix(), trashed)
	half := u.mustCreate(u.alexC, 10, u.alexMeta("half.txt"))
	wantStatus(t, u.patch(u.alexC, half, 0, "12345"), http.StatusNoContent)

	// 1050 more files the database knows: the listing spans two pages.
	const filler = 1050
	for i := range filler {
		k := uuid.NewString()
		if _, err := s3.Put(t.Context(), k, strings.NewReader("f")); err != nil {
			t.Fatal(err)
		}
		u.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key)
			SELECT ?, space_id, ?, 0, 1, ? FROM nodes WHERE object_key = ?`, fmt.Sprint("f", i), fmt.Sprint("f", i, ".txt"), k, live)
	}
	orphans := []string{uuid.NewString(), storage.ThumbPrefix + uuid.NewString()}
	for _, k := range orphans {
		if _, err := s3.Put(t.Context(), k, strings.NewReader("orphan")); err != nil {
			t.Fatal(err)
		}
	}
	foreignKey := uuid.NewString()
	if _, err := other.Put(t.Context(), foreignKey, strings.NewReader("not ours")); err != nil {
		t.Fatal(err)
	}

	u.clock = u.clock.Add(48 * time.Hour)
	st := u.srv.sweepOrphans(t.Context())
	t.Logf("sweep: %+v", st)
	if st.Held != "" || st.Deleted != 2 || st.Seen != filler+4 || st.InUse != filler+2 {
		t.Fatalf("sweep = %+v, want %d seen, %d in use, 2 deleted", st, filler+4, filler+2)
	}
	for _, k := range orphans {
		if _, err := s3.Stat(t.Context(), k); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("orphan %s: %v, want deleted", k, err)
		}
	}
	for _, k := range []string{live, trashed} {
		if _, err := s3.Stat(t.Context(), k); err != nil {
			t.Errorf("file %s: %v, want kept", k, err)
		}
	}
	if _, err := other.Stat(t.Context(), foreignKey); err != nil {
		t.Errorf("another application's object: %v, want kept", err)
	}
	// The half-sent upload goes on (the clock back, or the session expired).
	u.clock = u.clock.Add(-48 * time.Hour)
	wantStatus(t, u.patch(u.alexC, half, 5, "67890"), http.StatusNoContent)
}
