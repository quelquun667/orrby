package history

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestRestoreVersionOnS3: on the test MinIO (ORRBY_TEST_S3_ENDPOINT), an
// old version becomes the content again without any object written, and
// an object missing from the bucket is ErrVersionGone.
func TestRestoreVersionOnS3(t *testing.T) {
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := storage.S3Config{
		Endpoint: endpoint, Bucket: "orrby-restore-" + fmt.Sprint(time.Now().UnixNano()), Prefix: "orrby/", PathStyle: true,
		AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")),
		SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY")),
	}
	c, err := minio.New(strings.TrimPrefix(endpoint, "http://"), &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey.Reveal(), cfg.SecretKey.Reveal(), ""),
		Region: "us-east-1", BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.MakeBucket(t.Context(), cfg.Bucket, minio.MakeBucketOptions{}); err != nil {
		t.Fatal(err)
	}
	objects := func() int {
		n := 0
		for o := range c.ListObjects(context.Background(), cfg.Bucket, minio.ListObjectsOptions{Recursive: true}) {
			if o.Err == nil {
				n++
			}
		}
		return n
	}
	t.Cleanup(func() {
		ctx := context.Background()
		for o := range c.ListObjects(ctx, cfg.Bucket, minio.ListObjectsOptions{Recursive: true}) {
			_ = c.RemoveObject(ctx, cfg.Bucket, o.Key, minio.RemoveObjectOptions{})
		}
		_ = c.RemoveBucket(ctx, cfg.Bucket)
	})
	s3, err := storage.NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	f.st = shortKeys{s3}
	f.r = f.reader(testKey)
	for _, k := range []string{"k1", "k2"} {
		if _, err := s3.Put(t.Context(), storeKey(k), strings.NewReader(k)); err != nil {
			t.Fatal(err)
		}
	}
	vl, err := f.r.Versions(t.Context(), admID, idF1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.RestoreVersion(t.Context(), admID, idF1, vl.Versions[1].ID); err != nil {
		t.Fatal(err)
	}
	if n := objects(); n != 2 {
		t.Errorf("%d objects, want 2: a version restored copies nothing", n)
	}
	vl, _ = f.r.Versions(t.Context(), admID, idF1)
	if err := s3.Delete(t.Context(), storeKey("k2")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.RestoreVersion(t.Context(), admID, idF1, vl.Versions[1].ID); !errors.Is(err, addon.ErrVersionGone) {
		t.Errorf("object missing: %v", err)
	}
}
