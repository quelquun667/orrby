package filecryptmove

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// minioEnv is an env on a versioned MinIO bucket instead of the fake one.
// It skips without ORRBY_TEST_S3_ENDPOINT, and until *storage.S3 has its
// raw view (STOCKAGE).
func minioEnv(t *testing.T) (*env, *minio.Client, string) {
	t.Helper()
	ep := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if ep == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	access, secret := os.Getenv("ORRBY_TEST_S3_ACCESS_KEY"), os.Getenv("ORRBY_TEST_S3_SECRET_KEY")
	u, err := url.Parse(ep)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := minio.New(u.Host, &minio.Options{Creds: credentials.NewStaticV4(access, secret, ""), Secure: u.Scheme == "https"})
	if err != nil {
		t.Fatal(err)
	}
	v := newEnv(t)
	s3, err := storage.NewFactory(v.h.crypt).S3(storage.S3Config{Endpoint: ep, Bucket: "unused", PathStyle: true,
		AccessKey: secrets.NewValue(access), SecretKey: secrets.NewValue(secret)})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := any(s3).(storage.RawProvider); !ok {
		t.Skip("*storage.S3 has no raw view yet (STOCKAGE)")
	}
	ctx := t.Context()
	b := "moteur1120-" + uuid.NewString()[:8]
	if err := admin.MakeBucket(ctx, b, minio.MakeBucketOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := admin.EnableVersioning(ctx, b); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		for o := range admin.ListObjects(ctx, b, minio.ListObjectsOptions{Recursive: true, WithVersions: true}) {
			_ = admin.RemoveObject(ctx, b, o.Key, minio.RemoveObjectOptions{VersionID: o.VersionID})
		}
		_ = admin.RemoveBucket(ctx, b)
	})
	s3, err = storage.NewFactory(v.h.crypt).S3(storage.S3Config{Endpoint: ep, Bucket: b, Prefix: "files/", PathStyle: true,
		AccessKey: secrets.NewValue(access), SecretKey: secrets.NewValue(secret)})
	if err != nil {
		t.Fatal(err)
	}
	v.h.holder = storage.NewHolder(s3, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	v.s3 = nil
	return v, admin, b
}

// minioFiles writes n files in the clear (state off) and names them. An
// S3 key is a UUID (storage.ValidKey): it returns them.
func minioFiles(v *env, n int) []string {
	keys := make([]string, n)
	for i := range n {
		keys[i] = uuid.NewString()
		b := randBytes(70_000 + i)
		if _, err := v.h.holder.Put(v.ctx, keys[i], bytes.NewReader(b)); err != nil {
			v.t.Fatal(err)
		}
		v.node(keys[i], b, nil, true)
	}
	return keys
}

// versionsLeft: per key, the versions the bucket keeps, and whether one
// of them is in the clear.
func versionsLeft(t *testing.T, admin *minio.Client, b string) (n int, plain bool) {
	t.Helper()
	for o := range admin.ListObjects(t.Context(), b, minio.ListObjectsOptions{Recursive: true, WithVersions: true}) {
		if o.Err != nil {
			t.Fatal(o.Err)
		}
		n++
		r, err := admin.GetObject(t.Context(), b, o.Key, minio.GetObjectOptions{VersionID: o.VersionID})
		if err != nil {
			t.Fatal(err)
		}
		head := make([]byte, 40)
		k, _ := r.Read(head)
		_ = r.Close()
		if !bytes.HasPrefix(head[:k], []byte("age-encryption.org/")) {
			plain = true
		}
	}
	return n, plain
}

// TestPassVersions (MinIO, versioned): each version the promotion replaces
// is removed; versions_removed = objects.
func TestPassVersions(t *testing.T) {
	v, admin, b := minioEnv(t)
	minioFiles(v, 3)
	v.start(filecrypt.StateEncrypting)
	r := v.run(in("on"))
	if r.VersionsRemoved != 3 || r.VersionsKept != 0 {
		t.Fatalf("versions removed %d, kept %d", r.VersionsRemoved, r.VersionsKept)
	}
	if n, plain := versionsLeft(t, admin, b); n != 3 || plain {
		t.Fatalf("%d versions left, one in the clear: %v", n, plain)
	}
}

// TestPassResumeVersions (B-B12, MinIO, versioned): a stop between the
// promotion and the removal of the version; after Boot, no version in the
// clear, versions_removed = objects.
func TestPassResumeVersions(t *testing.T) {
	v, admin, b := minioEnv(t)
	keys := minioFiles(v, 3)
	var hit atomic.Bool
	v.e.at = func(s, key string) bool { return s == "versions" && key == keys[1] && hit.CompareAndSwap(false, true) }
	v.start(filecrypt.StateEncrypting)
	ctx, cancel := context.WithCancel(v.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		v.e.Run(ctx)
	}()
	deadline := time.Now().Add(limit())
	for !hit.Load() {
		if time.Now().After(deadline) {
			t.Fatal("the cut did not happen")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	_ = v.e.waitObjects(v.ctx)
	v.e = New(v.h, testTuning())
	v.load()
	v.e.Boot(v.ctx)
	r := v.run(settled)
	if r.State != "on" || r.VersionsRemoved != 3 {
		t.Fatalf("row %+v", r)
	}
	if n, plain := versionsLeft(t, admin, b); n != 3 || plain {
		t.Fatalf("%d versions left, one in the clear: %v", n, plain)
	}
}
