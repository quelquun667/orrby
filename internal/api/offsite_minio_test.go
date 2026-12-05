package api

import (
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestOffsiteMinio runs the off-site copy against a real S3 service, end to
// end: the setting (with the real probe), the copy, the rotation in the
// bucket, a second copy that does nothing; the keys never shown.
func TestOffsiteMinio(t *testing.T) {
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	access, secret := os.Getenv("ORRBY_TEST_S3_ACCESS_KEY"), os.Getenv("ORRBY_TEST_S3_SECRET_KEY")
	cfg := storage.S3Config{
		Endpoint: endpoint, Bucket: "orrby-offsite-" + fmt.Sprint(time.Now().UnixNano()), Prefix: "orrby-backups/", PathStyle: true,
		AccessKey: secrets.NewValue(access), SecretKey: secrets.NewValue(secret),
	}
	if err := makeBucket(t, cfg); err != nil {
		t.Fatal(err)
	}
	b := newBackupEnv(t)
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	o := &offsiteEnv{backupEnv: b}
	names := []string{o.archive(0, 1000), o.archive(1, 2000), o.archive(2, 3000)}
	body := map[string]any{"enabled": true, "keep": 2, "s3": map[string]any{"endpoint": endpoint, "bucket": cfg.Bucket,
		"prefix": cfg.Prefix, "pathStyle": true, "accessKey": access, "secretKey": secret}}
	var responses strings.Builder
	rec := o.put(body)
	responses.WriteString(rec.Body.String())
	wantStatus(t, rec, http.StatusOK)

	arch, err := storage.NewS3Archives(cfg)
	if err != nil {
		t.Fatal(err)
	}
	inBucket := func() map[string]int64 {
		t.Helper()
		objs, _, err := arch.List(t.Context(), 0)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]int64{}
		for _, obj := range objs {
			out[obj.Name] = obj.Size
		}
		return out
	}
	last := o.last()
	if !last.OK || last.Trigger != offsiteEnabled || !slices.Equal(last.Sent, []string{names[2], names[1]}) {
		t.Fatalf("first copy = %+v", last)
	}
	if got := inBucket(); len(got) != 2 || got[names[2]] != 3000 || got[names[1]] != 2000 {
		t.Fatalf("bucket = %v", got)
	}

	// A new backup: it goes, the oldest of the bucket goes away.
	names = append(names, o.archive(3, 4000))
	rec = o.copyNow()
	responses.WriteString(rec.Body.String())
	wantStatus(t, rec, http.StatusAccepted)
	last = o.last()
	if !last.OK || !slices.Equal(last.Sent, []string{names[3]}) || !slices.Equal(last.Removed, []string{names[1]}) {
		t.Fatalf("second copy = %+v", last)
	}
	if got := inBucket(); len(got) != 2 || got[names[3]] != 4000 || got[names[2]] != 3000 {
		t.Fatalf("bucket = %v", got)
	}

	// Nothing more to do.
	wantStatus(t, o.copyNow(), http.StatusAccepted)
	if last := o.last(); !last.OK || len(last.Sent)+len(last.Removed) != 0 {
		t.Errorf("third copy = %+v", last)
	}
	st := o.state()
	if st.Offsite.Bucket == nil || len(st.Offsite.Bucket.Archives) != 2 || st.Offsite.Bucket.Archives[0].Name != names[3] {
		t.Errorf("bucket seen = %+v", st.Offsite.Bucket)
	}
	for _, path := range []string{"/api/v1/admin/backup", "/api/v1/admin/audit", "/api/v1/admin/overview"} {
		responses.WriteString(o.do(http.MethodGet, path, nil, withCookie(o.admin)).Body.String())
	}
	if !strings.Contains(responses.String(), "backup.offsite_copy") {
		t.Fatal("no audit line to look into")
	}
	for _, key := range []string{access, secret} {
		if strings.Contains(responses.String(), key) || strings.Contains(o.logs.String(), key) {
			t.Error("a key is shown in a response or the log")
		}
	}
}
