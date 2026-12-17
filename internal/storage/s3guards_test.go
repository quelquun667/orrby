package storage

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// TestBucketGuards: a service that refuses to say gives "unknown" (fake);
// on MinIO a bucket without versioning, with versioning, suspended, and
// with Object Lock. No probe object is left behind.
func TestBucketGuards(t *testing.T) {
	denied := &fakeS3{get: fakeAnswer{http.StatusForbidden, "AccessDenied"}, put: fakeAnswer{http.StatusForbidden, "AccessDenied"}}
	ts := httptest.NewServer(denied)
	t.Cleanup(ts.Close)
	s, err := NewS3(fakeConfig(ts.URL))
	if err != nil {
		t.Fatal(err)
	}
	unknown := BucketGuards{Versioning: filecrypt.VersioningUnknown, ObjectLock: filecrypt.SettingUnknown, Replication: filecrypt.SettingUnknown}
	if g := s.BucketGuards(t.Context()); g != unknown {
		t.Fatalf("AccessDenied: %+v, want unknown everywhere", g)
	}

	cfg := minioConfig(t)
	admin := adminClient(t, cfg)
	t.Cleanup(func() { removeVersions(admin, cfg.Bucket) })
	locked := cfg
	locked.Bucket += "-lock"
	if err := admin.MakeBucket(t.Context(), locked.Bucket, minio.MakeBucketOptions{ObjectLocking: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeVersions(admin, locked.Bucket) })
	guards := func(cfg S3Config) BucketGuards {
		s, err := NewS3(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return s.BucketGuards(t.Context())
	}
	if g := guards(cfg); g != (BucketGuards{Versioning: filecrypt.VersioningOff, ObjectLock: filecrypt.SettingOff, Replication: filecrypt.SettingOff}) {
		t.Fatalf("no versioning: %+v", g)
	}
	for _, status := range []string{"Enabled", "Suspended"} {
		if err := admin.SetBucketVersioning(t.Context(), cfg.Bucket, minio.BucketVersioningConfiguration{Status: status}); err != nil {
			t.Fatal(err)
		}
		want := BucketGuards{Versioning: filecrypt.Versioning(strings.ToLower(status)), ObjectLock: filecrypt.SettingOff,
			Replication: filecrypt.SettingOff, CanDeleteVersions: true}
		if g := guards(cfg); g != want {
			t.Fatalf("%s: %+v, want %+v", status, g, want)
		}
	}
	want := BucketGuards{Versioning: filecrypt.VersioningEnabled, ObjectLock: filecrypt.SettingOn,
		Replication: filecrypt.SettingOff, CanDeleteVersions: true}
	if g := guards(locked); g != want {
		t.Fatalf("Object Lock: %+v, want %+v", g, want)
	}
	for _, b := range []string{cfg.Bucket, locked.Bucket} {
		for obj := range admin.ListObjects(t.Context(), b, minio.ListObjectsOptions{Recursive: true, WithVersions: true}) {
			t.Errorf("left in %s: %s@%s", b, obj.Key, obj.VersionID)
		}
	}
}

// TestGuardsTimeout: the probe of the bucket's guards (a few requests, a
// probe object written twice) is bounded by 30 seconds, checked against
// the figure, not against the constant itself.
func TestGuardsTimeout(t *testing.T) {
	if guardsTimeout != 30*time.Second {
		t.Fatalf("guardsTimeout = %v, want 30s", guardsTimeout)
	}
}
