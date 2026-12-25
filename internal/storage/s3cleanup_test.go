package storage

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
)

// versionedFake is fakeS3 for a bucket with versioning on: each PUT answers
// a new version id, and a DELETE by version id answers AccessDenied when
// denyVersions is set, as AWS does without s3:DeleteObjectVersion. It logs
// the writes and deletes, and any listing of versions.
type versionedFake struct {
	base         fakeS3
	denyVersions bool
	mu           sync.Mutex
	n            int
	log          []string
}

func (f *versionedFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	key := strings.TrimPrefix(r.URL.Path, "/orrby-bucket/")
	if r.Header.Get("Authorization") == "" || key == r.URL.Path {
		f.base.ServeHTTP(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("X-Amz-Request-Id", "FAKE")
	switch {
	case r.Method == http.MethodGet && q.Has("versioning"):
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Status>Enabled</Status></VersioningConfiguration>`)
	case r.Method == http.MethodGet && q.Has("versions"):
		f.log = append(f.log, "LIST-VERSIONS")
		f.base.ServeHTTP(w, r)
	case r.Method == http.MethodPut && key != "" && len(q) == 0:
		_, _ = io.Copy(io.Discard, r.Body)
		f.n++
		f.log = append(f.log, "PUT "+key)
		w.Header().Set("ETag", `"0123456789abcdef0123456789abcdef"`)
		w.Header().Set("X-Amz-Version-Id", fmt.Sprintf("v%d", f.n))
	case r.Method == http.MethodDelete && key != "" && q.Has("versionId"):
		f.log = append(f.log, "DELETE "+key+"@"+q.Get("versionId"))
		if f.denyVersions {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>fake</Message><RequestId>FAKE</RequestId></Error>`)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodDelete && key != "":
		f.log = append(f.log, "DELETE "+key)
		w.Header().Set("X-Amz-Delete-Marker", "true")
		w.WriteHeader(http.StatusNoContent)
	default:
		f.base.ServeHTTP(w, r)
	}
}

// deletes returns the logged deletes and listings, with the object name
// written by the test replaced by "<obj>".
func (f *versionedFake) deletes(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, l := range f.log {
		if strings.HasPrefix(l, "PUT ") {
			continue
		}
		out = append(out, strings.ReplaceAll(l, name, "<obj>"))
	}
	return strings.Join(out, " ")
}

func (f *versionedFake) written(prefix string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range f.log {
		if k, ok := strings.CutPrefix(l, "PUT "); ok && strings.HasPrefix(k, prefix) {
			return k
		}
	}
	return ""
}

// The test of the connection and the probe of the guards delete what they
// wrote by its version ids, in a versioned bucket: no listing, no delete
// marker. Without s3:DeleteObjectVersion (AccessDenied), the object is
// hidden by a plain delete, the test still passes and reports it kept.
func TestS3TestObjectDeletedByVersion(t *testing.T) {
	for _, deny := range []bool{false, true} {
		f := &versionedFake{denyVersions: deny}
		ts := httptest.NewServer(f)
		rep := TestS3(t.Context(), fakeConfig(ts.URL))
		name := f.written(S3TestPrefix)
		if name == "" {
			t.Fatalf("deny=%v: no test object written: %s", deny, stepsOf(rep))
		}
		if !strings.Contains(stepsOf(rep), "delete:ok:") {
			t.Errorf("deny=%v: steps %s, want delete:ok", deny, stepsOf(rep))
		}
		want := "DELETE <obj>@v1"
		if deny {
			want = "DELETE <obj>@v1 DELETE <obj>"
		}
		if got := f.deletes(name); got != want {
			t.Errorf("deny=%v: deletes %q, want %q", deny, got, want)
		}
		if rep.TestObjectKept != deny {
			t.Errorf("deny=%v: TestObjectKept = %v", deny, rep.TestObjectKept)
		}

		g := &versionedFake{denyVersions: deny}
		gs := httptest.NewServer(g)
		s, err := NewS3(fakeConfig(gs.URL))
		if err != nil {
			t.Fatal(err)
		}
		guards := s.BucketGuards(t.Context())
		if guards.Versioning != filecrypt.VersioningEnabled || guards.CanDeleteVersions == deny {
			t.Errorf("deny=%v: guards %+v", deny, guards)
		}
		probe := g.written(".orrby-probe-")
		want = "DELETE <obj>@v1 DELETE <obj>@v2"
		if deny {
			want = "DELETE <obj>@v1 DELETE <obj>@v1 DELETE <obj>"
		}
		if got := g.deletes(probe); got != want {
			t.Errorf("deny=%v: probe deletes %q, want %q", deny, got, want)
		}
		ts.Close()
		gs.Close()
	}
}

// corservBucket is minioConfig with versioning on, in a bucket of its own.
func corservBucket(t *testing.T) (S3Config, *minio.Client) {
	t.Helper()
	if os.Getenv("ORRBY_TEST_S3_ENDPOINT") == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := S3Config{
		Endpoint: os.Getenv("ORRBY_TEST_S3_ENDPOINT"), Bucket: "corserv-" + uuid.NewString()[:8], Prefix: "files/", PathStyle: true,
		AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")),
		SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY")),
	}
	admin := adminClient(t, cfg)
	if err := admin.MakeBucket(t.Context(), cfg.Bucket, minio.MakeBucketOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeBucket(admin, cfg.Bucket) })
	if err := admin.SetBucketVersioning(t.Context(), cfg.Bucket, minio.BucketVersioningConfiguration{Status: "Enabled"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeVersions(admin, cfg.Bucket) })
	return cfg, admin
}

// TestS3MinioVersionedLeavesNothing (MinIO, root key): after the test of
// the connection, the probe of the guards and the probe of the rate, a
// versioned bucket holds no version nor marker of what they wrote, while
// another object under .orrby-test/ (written before) and a file keep all
// their versions: only the exact key just written is deleted.
func TestS3MinioVersionedLeavesNothing(t *testing.T) {
	cfg, admin := corservBucket(t)
	other := cfg.Prefix + S3TestPrefix + uuid.NewString()
	file := cfg.Prefix + "ab/" + uuid.NewString()
	for _, k := range []string{other, file} {
		for i := range 2 {
			body := fmt.Sprintf("v%d", i)
			if _, err := admin.PutObject(t.Context(), cfg.Bucket, k, bytes.NewReader([]byte(body)), int64(len(body)), minio.PutObjectOptions{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := stepsOf(TestS3(t.Context(), cfg)); !strings.Contains(got, "delete:ok:") {
		t.Fatalf("steps %s", got)
	}
	s, err := NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if g := s.BucketGuards(t.Context()); !g.CanDeleteVersions {
		t.Fatalf("guards %+v, want CanDeleteVersions with the root key", g)
	}
	if _, err := ProbeThroughput(t.Context(), cfg, 1<<10); err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for obj := range admin.ListObjects(t.Context(), cfg.Bucket, minio.ListObjectsOptions{Recursive: true, WithVersions: true}) {
		if obj.Err != nil {
			t.Fatal(obj.Err)
		}
		count[obj.Key]++
	}
	if count[other] != 2 || count[file] != 2 || len(count) != 2 {
		t.Errorf("versions left %v, want 2 of %s and 2 of %s only", count, other, file)
	}
}
