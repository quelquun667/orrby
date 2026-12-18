package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// removeVersions deletes every version and delete marker of the bucket,
// then the bucket (removeBucket leaves a versioned bucket full).
func removeVersions(c *minio.Client, bucket string) {
	ctx := context.Background()
	for obj := range c.ListObjects(ctx, bucket, minio.ListObjectsOptions{Recursive: true, WithVersions: true}) {
		_ = c.RemoveObject(ctx, bucket, obj.Key, minio.RemoveObjectOptions{VersionID: obj.VersionID, GovernanceBypass: true})
	}
	_ = c.RemoveBucket(ctx, bucket)
}

func readClose(t *testing.T, rc io.ReadCloser) []byte {
	t.Helper()
	defer rc.Close() //nolint:errcheck // test
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestS3RawTempPromote: a temporary is written, read, promoted onto its
// key by a copy inside the service, and deleted; List never sees it. A
// copy that does not give the temporary's size fails (the fake service).
func TestS3RawTempPromote(t *testing.T) {
	e := newCryptEnv(t, filecrypt.StateEncrypting)
	key := uuid.NewString()
	e.fake.set(e.cfg.Prefix+key, []byte("the original"))
	raw := e.s.RawObjects()
	if _, err := raw.PutTemp(t.Context(), key, strings.NewReader("the new form"), 12); err != nil {
		t.Fatal(err)
	}
	_, _, tag, err := raw.OpenTemp(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	e.fake.copyShort = true
	if _, err := raw.PromoteTemp(t.Context(), key, tag); err == nil {
		t.Fatal("a promotion that stored another size succeeded")
	}

	cfg := minioConfig(t)
	s, err := NewFactory(testCrypt(t, filecrypt.StateEncrypting)).S3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw = s.RawObjects()
	plain, _ := NewS3(cfg)
	if _, err := plain.Put(t.Context(), key, strings.NewReader("the original")); err != nil {
		t.Fatal(err)
	}
	o, err := raw.GetRaw(t.Context(), key)
	if err != nil || string(readClose(t, o.Body)) != "the original" || o.ETag == "" || o.Size != 12 {
		t.Fatalf("GetRaw = %+v, %v", o, err)
	}
	if _, err := raw.PutTemp(t.Context(), key, strings.NewReader("the new form, longer"), 20); err != nil {
		t.Fatal(err)
	}
	if err := plain.List(t.Context(), func(l Listed) error {
		if l.Key != key {
			t.Errorf("List sees %s", l.Key)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	body, size, tag, err := raw.OpenTemp(t.Context(), key)
	if err != nil || size != 20 || tag == "" || string(readClose(t, body)) != "the new form, longer" {
		t.Fatalf("OpenTemp = %d, %v", size, err)
	}
	if _, err := raw.PromoteTemp(t.Context(), key, "not-the-etag"); !errors.Is(err, ErrObjectChanged) {
		t.Fatalf("PromoteTemp on another ETag = %v, want ErrObjectChanged", err)
	}
	if n, err := raw.PromoteTemp(t.Context(), key, tag); err != nil || n != 20 {
		t.Fatalf("PromoteTemp = %d, %v", n, err)
	}
	o, err = raw.GetRaw(t.Context(), key)
	if err != nil || string(readClose(t, o.Body)) != "the new form, longer" {
		t.Fatalf("the key after the promotion: %v", err)
	}
	if err := raw.DeleteTemp(t.Context(), key, ""); err != nil {
		t.Fatal(err)
	}
	if temps, err := raw.ListTemps(t.Context()); err != nil || len(temps) != 0 {
		t.Fatalf("ListTemps after DeleteTemp = %v, %v", temps, err)
	}
	if err := raw.Probe(t.Context()); err != nil {
		t.Fatalf("Probe = %v", err)
	}
	if _, err := raw.GetRaw(t.Context(), uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRaw of a missing key = %v", err)
	}
}

// TestS3RawTemps: a temporary written and a multipart upload of a
// temporary cut half way are found by ListTemps and AbortTemps (B-B3); an
// upload of a key is left to AbortStale.
func TestS3RawTemps(t *testing.T) {
	cfg := minioConfig(t)
	s, err := NewFactory(testCrypt(t, filecrypt.StateEncrypting)).S3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw := s.RawObjects()
	key, cut, other := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := raw.PutTemp(t.Context(), key, bytes.NewReader([]byte("temp")), 4); err != nil {
		t.Fatal(err)
	}
	core := minio.Core{Client: s.client}
	for _, name := range []string{cfg.Prefix + tempMark + cut, cfg.Prefix + other} {
		id, err := core.NewMultipartUpload(t.Context(), cfg.Bucket, name, minio.PutObjectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := core.PutObjectPart(t.Context(), cfg.Bucket, name, id, 1, strings.NewReader("part"), 4, minio.PutObjectPartOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	temps, err := raw.ListTemps(t.Context())
	if err != nil || len(temps) != 1 || temps[0].Key != key {
		t.Fatalf("ListTemps = %+v, %v", temps, err)
	}
	if err := raw.AbortTemps(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, uploads := leftovers(t, adminClient(t, cfg), cfg.Bucket)
	if len(uploads) != 1 || uploads[0] != cfg.Prefix+other {
		t.Fatalf("uploads after AbortTemps: %v, want only the key's", uploads)
	}
}

// TestS3DeleteVersion: on a versioned bucket the version a promotion
// replaced is deleted for good; the current version and "" are refused.
func TestS3DeleteVersion(t *testing.T) {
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
	key := uuid.NewString()
	plain, _ := NewS3(cfg)
	if _, err := plain.Put(t.Context(), key, strings.NewReader("plain, before")); err != nil {
		t.Fatal(err)
	}
	old, err := raw.GetRaw(t.Context(), key)
	if err != nil || old.VersionID == "" {
		t.Fatalf("GetRaw = %+v, %v", old, err)
	}
	_ = old.Body.Close()
	tv, err := raw.PutTemp(t.Context(), key, strings.NewReader("sealed, after"), 13)
	if err != nil || tv == "" {
		t.Fatalf("PutTemp = %q, %v", tv, err)
	}
	_, _, tag, err := raw.OpenTemp(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.PromoteTemp(t.Context(), key, tag); err != nil {
		t.Fatal(err)
	}
	cur, err := raw.GetRaw(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	_ = cur.Body.Close()
	if err := raw.DeleteVersion(t.Context(), key, cur.VersionID); err == nil {
		t.Fatal("DeleteVersion of the current version succeeded")
	}
	if err := raw.DeleteVersion(t.Context(), key, ""); err == nil {
		t.Fatal("DeleteVersion without a version succeeded")
	}
	if err := raw.DeleteVersion(t.Context(), key, old.VersionID); err != nil {
		t.Fatal(err)
	}
	if err := raw.DeleteTemp(t.Context(), key, tv); err != nil {
		t.Fatal(err)
	}
	var versions []string
	for obj := range admin.ListObjects(t.Context(), cfg.Bucket, minio.ListObjectsOptions{Recursive: true, WithVersions: true}) {
		versions = append(versions, obj.Key+"@"+obj.VersionID)
	}
	if len(versions) != 1 || versions[0] != cfg.Prefix+key+"@"+cur.VersionID {
		t.Fatalf("versions left: %v, want the current one only", versions)
	}
}

// TestS3RawPromotePinned (MinIO): the promotion is pinned on the ETag the
// check read. A temporary rewritten between its read and its promotion is
// refused, and so is a promotion with no ETag; the original stays.
func TestS3RawPromotePinned(t *testing.T) {
	cfg := minioConfig(t)
	s, err := NewFactory(testCrypt(t, filecrypt.StateEncrypting)).S3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw := s.RawObjects()
	plain, _ := NewS3(cfg)
	key := uuid.NewString()
	if _, err := plain.Put(t.Context(), key, strings.NewReader("the original")); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.PutTemp(t.Context(), key, strings.NewReader("the form checked"), 16); err != nil {
		t.Fatal(err)
	}
	body, _, tag, err := raw.OpenTemp(t.Context(), key)
	if err != nil || tag == "" || string(readClose(t, body)) != "the form checked" {
		t.Fatalf("OpenTemp: ETag %q, %v", tag, err)
	}
	// Rewritten after the check, same size: only the ETag tells.
	if _, err := raw.PutTemp(t.Context(), key, strings.NewReader("THE FORM CHANGED"), 16); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.PromoteTemp(t.Context(), key, tag); !errors.Is(err, ErrObjectChanged) {
		t.Fatalf("PromoteTemp of a rewritten temporary = %v, want ErrObjectChanged", err)
	}
	if _, err := raw.PromoteTemp(t.Context(), key, ""); !errors.Is(err, errNoIfMatch) {
		t.Fatalf("PromoteTemp with no ETag = %v, want errNoIfMatch", err)
	}
	o, err := raw.GetRaw(t.Context(), key)
	if err != nil || string(readClose(t, o.Body)) != "the original" {
		t.Fatalf("the original after the refused promotions: %v", err)
	}
	if err := raw.DeleteTemp(t.Context(), key, ""); err != nil {
		t.Fatal(err)
	}
}

// damagedReader gives n bytes, then filecrypt.ErrDamaged: a block of the
// original found damaged while the temporary is sent.
type damagedReader struct{ n int }

func (d *damagedReader) Read(p []byte) (int, error) {
	if d.n == 0 {
		return 0, filecrypt.ErrDamaged
	}
	k := min(len(p), d.n)
	clear(p[:k])
	d.n -= k
	return k, nil
}

// TestS3RawPutTempReaderErr: PutTemp's reader fails half way with
// ErrDamaged; the error says ErrDamaged, not a failure of the service.
func TestS3RawPutTempReaderErr(t *testing.T) {
	e := newCryptEnv(t, filecrypt.StateEncrypting)
	raw := e.s.RawObjects()
	_, err := raw.PutTemp(t.Context(), uuid.NewString(), &damagedReader{n: 100_000}, 200_000)
	if !errors.Is(err, filecrypt.ErrDamaged) || errors.Is(err, ErrUnavailable) {
		t.Fatalf("PutTemp with a damaged reader = %v, want ErrDamaged and not ErrUnavailable", err)
	}
}
