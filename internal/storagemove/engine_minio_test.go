package storagemove

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// The moves through S3 against the test MinIO (ORRBY_TEST_S3_*), skipped
// without it. Each test makes its buckets, named moteur1100-…, and removes
// them.

type minioSide struct {
	endpoint, access, secret string
	admin                    *minio.Client
}

func minioFor(t *testing.T) minioSide {
	t.Helper()
	ep := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if ep == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	m := minioSide{endpoint: ep, access: os.Getenv("ORRBY_TEST_S3_ACCESS_KEY"), secret: os.Getenv("ORRBY_TEST_S3_SECRET_KEY")}
	u, err := url.Parse(ep)
	if err != nil {
		t.Fatal(err)
	}
	m.admin, err = minio.New(u.Host, &minio.Options{Creds: credentials.NewStaticV4(m.access, m.secret, ""), Secure: u.Scheme == "https"})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (m minioSide) bucket(t *testing.T) string {
	t.Helper()
	return m.bucketNamed(t, "moteur1100-")
}

// bucketNamed makes a bucket named prefix + 8 characters, removed with its
// objects at the test's end.
func (m minioSide) bucketNamed(t *testing.T, prefix string) string {
	t.Helper()
	b := prefix + uuid.NewString()[:8]
	if err := m.admin.MakeBucket(t.Context(), b, minio.MakeBucketOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		for o := range m.admin.ListObjects(ctx, b, minio.ListObjectsOptions{Recursive: true}) {
			_ = m.admin.RemoveObject(ctx, b, o.Key, minio.RemoveObjectOptions{})
		}
		for up := range m.admin.ListIncompleteUploads(ctx, b, "", true) {
			_ = m.admin.RemoveIncompleteUpload(ctx, b, up.Key)
		}
		_ = m.admin.RemoveBucket(ctx, b)
	})
	return b
}

func (m minioSide) loc(bucket, prefix string) Location {
	return Location{Kind: storage.KindS3, Endpoint: m.endpoint, Bucket: bucket, Prefix: prefix, PathStyle: true}
}

// s3Env is an env whose source is an S3, with the settings and keys that
// Select reads.
func (m minioSide) s3Env(t *testing.T, l Location) *env {
	t.Helper()
	src, err := storage.NewS3(l.s3Config(secrets.NewValue(m.access), secrets.NewValue(m.secret)))
	if err != nil {
		t.Fatal(err)
	}
	v := newEnv(t, src, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	v.setting(storage.SettingKind, storage.KindS3)
	for i, val := range []string{l.Endpoint, l.Region, l.Bucket, l.Prefix, "true"} {
		v.setting(currentS3Settings[i], val)
	}
	v.putSecret(storage.SecretS3AccessKey, m.access)
	v.putSecret(storage.SecretS3SecretKey, m.secret)
	return v
}

// seed writes n small files and, if big, one of 40 MiB (three parts).
func seed(v *env, n int, big bool) map[string][]byte {
	want := map[string][]byte{}
	for i := range n {
		data := randBytes(100 + i)
		want[v.node(data, true)] = data
	}
	if big {
		data := randBytes(40 << 20)
		want[v.node(data, true)] = data
	}
	return want
}

func (m minioSide) startS3(t *testing.T, v *env, l Location) {
	t.Helper()
	if _, err := v.e.Start(v.ctx, 1, l.Target(), &S3Keys{
		AccessKey: secrets.NewValue(m.access), SecretKey: secrets.NewValue(m.secret), PathStyle: true,
	}); err != nil {
		t.Fatal(err)
	}
}

func checkAll(t *testing.T, v *env, st storage.Storage, want map[string][]byte) {
	t.Helper()
	for k, data := range want {
		if got := v.read(st, k); !bytes.Equal(got, data) {
			t.Fatalf("%s: %d bytes, want %d", k, len(got), len(data))
		}
	}
}

// TestMoveLocalToS3: 200 objects, one of 40 MiB, to S3 with PutChecked.
func TestMoveLocalToS3(t *testing.T) {
	m := minioFor(t)
	v := newEnv(t, nil, storage.Status{})
	want := seed(v, 199, true)
	dst := m.loc(m.bucket(t), "orrby/")
	m.startS3(t, v, dst)
	v.run(in(Switched))
	cur, st := v.h.holder.Current()
	s3, ok := cur.(*storage.S3)
	if !ok || st.Kind != storage.KindS3 || st.State != storage.StateReady {
		t.Fatalf("the Holder serves %T in %v", cur, st)
	}
	var _ storage.CheckedPutter = s3
	checkAll(t, v, s3, want)
	if _, ok := v.secret(storage.SecretS3TargetAccessKey); ok {
		t.Fatal("s3.target.* kept")
	}
}

// TestMoveS3ToLocal: back from S3 to the local disk.
func TestMoveS3ToLocal(t *testing.T) {
	m := minioFor(t)
	v := m.s3Env(t, m.loc(m.bucket(t), "files/"))
	want := seed(v, 199, true)
	v.start()
	v.run(in(Switched))
	cur, st := v.h.holder.Current()
	if _, ok := cur.(*storage.Local); !ok || st.Kind != storage.KindLocal {
		t.Fatalf("the Holder serves %T", cur)
	}
	checkAll(t, v, v.target(), want)
	if k, _ := v.get(storage.SettingOldKind); k != storage.KindS3 {
		t.Fatalf("storage.old.kind = %q", k)
	}
	if s, _ := v.secret(storage.SecretS3OldAccessKey); s != m.access {
		t.Fatal("s3.old.* not kept for the erase")
	}
}

// TestMoveS3ToS3: two buckets.
func TestMoveS3ToS3(t *testing.T) {
	m := minioFor(t)
	v := m.s3Env(t, m.loc(m.bucket(t), "files/"))
	want := seed(v, 20, false)
	m.startS3(t, v, m.loc(m.bucket(t), "orrby/"))
	v.run(in(Switched))
	cur, _ := v.h.holder.Current()
	checkAll(t, v, cur, want)
}

// TestMoveS3SameBucket: one bucket, the prefixes a/ and b/.
func TestMoveS3SameBucket(t *testing.T) {
	m := minioFor(t)
	b := m.bucket(t)
	v := m.s3Env(t, m.loc(b, "a/"))
	want := seed(v, 20, false)
	m.startS3(t, v, m.loc(b, "b/"))
	v.run(in(Switched))
	cur, _ := v.h.holder.Current()
	checkAll(t, v, cur, want)
	n := 0
	for o := range m.admin.ListObjects(v.ctx, b, minio.ListObjectsOptions{Prefix: "a/", Recursive: true}) {
		if o.Err == nil && storage.ValidKey(o.Key[len("a/"):]) { // the fence is no key (D-1)
			n++
		}
	}
	if n != 20 {
		t.Fatalf("the old prefix holds %d objects, want 20", n)
	}
}

// TestMoveEraseOldS3NoPrefix: an old S3 without a prefix does not list: a
// key changed after the switch is skipped and kept, old_in_use (A1).
func TestMoveEraseOldS3NoPrefix(t *testing.T) {
	m := minioFor(t)
	b := m.bucket(t)
	v := m.s3Env(t, m.loc(b, ""))
	want := seed(v, 10, false)
	v.start()
	v.run(in(Switched))
	var changed string
	for k := range want {
		changed = k
		break
	}
	time.Sleep(1500 * time.Millisecond) // a later second than switched_at
	if _, err := m.admin.PutObject(v.ctx, b, changed, strings.NewReader("another installation"), -1, minio.PutObjectOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := v.e.EraseOld(v.ctx, 1); err != nil {
		t.Fatal(err)
	}
	mv := v.run(func(x store.StorageMove) bool {
		return x.State == string(OldDeleted) || x.State == string(Switched) && x.Reason != ""
	})
	if mv.State != string(Switched) || mv.Reason != "old_in_use" {
		t.Fatalf("state %q, reason %q", mv.State, mv.Reason)
	}
	// The bucket lists whole for the check now (D-1): the change is seen
	// before the first Delete, and every key stays.
	left := 0
	for o := range m.admin.ListObjects(v.ctx, b, minio.ListObjectsOptions{Recursive: true}) {
		if o.Err == nil && storage.ValidKey(o.Key) {
			left++
		}
	}
	if left != 10 || v.moveKeys(mv.ID) != 10 {
		t.Fatalf("%d objects left, %d keys kept", left, v.moveKeys(mv.ID))
	}
}

// TestMoveCancelAfterStopLeavesS3TargetEmpty: the cases of
// TestMoveCancelAfterStopLeavesTargetEmpty with a MinIO target, whose
// Delete heeds its context (a Local's does not): the copy a stop cut after
// it landed is removed with a context the stop did not end, and the bucket
// is empty after the cancel, listed in full.
func TestMoveCancelAfterStopLeavesS3TargetEmpty(t *testing.T) {
	m := minioFor(t)
	for _, mode := range []string{"noted", "cut"} {
		t.Run(mode, func(t *testing.T) {
			b := m.bucketNamed(t, "fine1100-")
			dst := m.loc(b, "orrby/")
			tgt, err := storage.NewS3(dst.s3Config(secrets.NewValue(m.access), secrets.NewValue(m.secret)))
			if err != nil {
				t.Fatal(err)
			}
			v := newEnv(t, nil, storage.Status{})
			cancelAfterStop(t, v, mode, tgt, func() { m.startS3(t, v, dst) }, func() []string {
				var keys []string
				for o := range m.admin.ListObjects(context.Background(), b, minio.ListObjectsOptions{Recursive: true}) {
					if o.Err != nil {
						t.Fatal(o.Err)
					}
					keys = append(keys, o.Key)
				}
				return keys
			})
		})
	}
}
