package storage

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// TestS3MinioListCurrentTemps (MinIO): in a versioned bucket, temporaries
// written and rewritten are listed by ListTemps with every version, and by
// ListCurrentTemps once each, with no version; a temporary deleted with no
// version (a delete marker on top) is not listed as current (R3).
func TestS3MinioListCurrentTemps(t *testing.T) {
	cfg := minioConfig(t)
	admin := adminClient(t, cfg)
	t.Cleanup(func() { removeVersions(admin, cfg.Bucket) })
	if err := admin.SetBucketVersioning(t.Context(), cfg.Bucket, minio.BucketVersioningConfiguration{Status: "Enabled"}); err != nil {
		t.Fatal(err)
	}
	s, err := NewFactory(testCrypt(t, filecrypt.StateEncrypting)).S3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw := s.RawObjects()
	cur, ok := raw.(interface {
		ListCurrentTemps(ctx context.Context) ([]TempObject, error)
	})
	if !ok {
		t.Fatal("the raw view of an S3 bucket has no ListCurrentTemps")
	}
	rewritten, once, deleted := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, w := range []struct {
		key, body string
	}{{rewritten, "first"}, {rewritten, "second, longer"}, {once, "only"}, {deleted, "gone"}} {
		if _, err := raw.PutTemp(t.Context(), w.key, bytes.NewReader([]byte(w.body)), int64(len(w.body))); err != nil {
			t.Fatal(err)
		}
	}
	if err := raw.DeleteTemp(t.Context(), deleted, ""); err != nil { // a delete marker on top
		t.Fatal(err)
	}

	got, err := cur.ListCurrentTemps(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, o := range got {
		if o.VersionID != "" {
			t.Fatalf("ListCurrentTemps gave a version: %+v", o)
		}
		keys = append(keys, o.Key)
	}
	slices.Sort(keys)
	want := []string{rewritten, once}
	slices.Sort(want)
	if !slices.Equal(keys, want) {
		t.Fatalf("ListCurrentTemps = %v, want %v (each once, the deleted one not)", keys, want)
	}

	all, err := raw.ListTemps(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	versions := map[string]int{}
	for _, o := range all {
		if o.VersionID == "" {
			t.Fatalf("ListTemps of a versioned bucket gave no version: %+v", o)
		}
		versions[o.Key]++
	}
	if versions[rewritten] != 2 || versions[once] != 1 || versions[deleted] != 1 {
		t.Fatalf("ListTemps versions %v, want 2, 1 and 1 (the version under the marker)", versions)
	}
}
