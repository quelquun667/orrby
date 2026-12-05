package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/storage"
)

// webShapesDir holds real answers of the backup and restore routes, read by
// web/src/lib/serverbackup/shapes.test.ts against the web's mock.
const webShapesDir = "../../web/src/lib/serverbackup/testdata"

// webJSONShape is v with each value replaced by its JSON kind; an array keeps
// the shape of its first element.
func webJSONShape(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = webJSONShape(e)
		}
		return out
	case []any:
		if len(x) == 0 {
			return []any{}
		}
		return []any{webJSONShape(x[0])}
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	case nil:
		return "null"
	}
	return fmt.Sprintf("%T", v)
}

// scrubPaths replaces a folder of the test machine with the server's
// usual one: the files are public.
func scrubPaths(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = scrubPaths(e)
		}
	case []any:
		for i, e := range x {
			x[i] = scrubPaths(e)
		}
	case string:
		if strings.HasPrefix(x, "/") {
			return "/data/server-backups"
		}
	}
	return v
}

// webShape checks rec's status, then writes its body to name.json under
// -update, or fails when its shape is not the one of name.json.
func webShape(t *testing.T, name string, rec *httptestRecorder, status int) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("%s: status %d, want %d: %s", name, rec.Code, status, rec.Body.String())
	}
	var got any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	got = scrubPaths(got)
	path := filepath.Join(webShapesDir, name+".json")
	if *updateAPIV1 {
		b, err := json.MarshalIndent(got, "", "\t")
		if err == nil {
			err = os.WriteFile(path, append(b, '\n'), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(path) //nolint:gosec // G304: the repository's test data
	if err != nil {
		t.Fatalf("%s: %v (run go test -run TestWebShapes -update)", name, err)
	}
	var want any
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if g, w := webJSONShape(got), webJSONShape(want); !reflect.DeepEqual(g, w) {
		gb, _ := json.Marshal(g)
		wb, _ := json.Marshal(w)
		t.Errorf("%s changed shape (run go test -run TestWebShapes -update, then the web tests):\n got %s\nwant %s", name, gb, wb)
	}
}

// TestWebShapes: the answers the web reads, in each state its types and
// its mock describe. The web test holds the files against the mock.
func TestWebShapes(t *testing.T) {
	t.Run("backup", func(t *testing.T) {
		o := newOffsiteEnv(t)
		o.archive(0, 10)
		get := func() *httptestRecorder {
			return o.do(http.MethodGet, "/api/v1/admin/backup", nil, withCookie(o.admin))
		}
		webShape(t, "backup-offsite-off", get(), http.StatusOK)
		webShape(t, "offsite-put-422", o.put(offsiteBody(true, 2, "")), http.StatusUnprocessableEntity)
		if rec := o.put(offsiteBody(true, 2, "orrby-backups/")); rec.Code != http.StatusOK {
			t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
		}
		webShape(t, "backup-offsite-on", get(), http.StatusOK)

		entered, release := make(chan struct{}, 1), make(chan struct{})
		o.bucket.duringPut = func(context.Context, string) error {
			entered <- struct{}{}
			<-release
			return nil
		}
		o.archive(1, 11)
		webShape(t, "offsite-run-202", o.do(http.MethodPost, "/api/v1/admin/backup/offsite/run", nil, withCookie(o.admin)), http.StatusAccepted)
		<-entered
		webShape(t, "backup-offsite-running", get(), http.StatusOK)
		close(release)
		settle(o.srv)
		o.bucket.duringPut = nil

		o.bucket.listErr = &storage.S3Error{Op: "list", Reason: storage.S3ReasonRefused, Detail: "connection refused"}
		o.copyNow()
		webShape(t, "backup-offsite-failed", get(), http.StatusOK)
		o.bucket.listErr = nil

		if _, err := PauseOffsiteAfterRestore(t.Context(), o.srv.db, o.srv.logger, ""); err != nil {
			t.Fatal(err)
		}
		webShape(t, "backup-offsite-paused", get(), http.StatusOK)
	})
	t.Run("restore", func(t *testing.T) {
		re, f := s3Env(t)
		f.put(goodBackup, "good", "etag-1")
		get := func() *httptestRecorder { return re.do(http.MethodGet, "/api/v1/setup/restore", nil) }
		webShape(t, "restore-s3-list", re.do(http.MethodPost, "/api/v1/setup/restore/s3/list",
			map[string]any{"s3": fakeS3Input()}), http.StatusOK)
		f.stall, f.stallAfter = true, 1
		webShape(t, "restore-s3-download", re.download(goodBackup), http.StatusAccepted)
		<-f.stalled
		webShape(t, "restore-download-running", get(), http.StatusOK)
		re.srv.stopDownload("")
		webShape(t, "restore-download-stopped", get(), http.StatusOK)
		f.openErr = &storage.S3Error{Op: "get", Reason: storage.S3ReasonRefused, Detail: "connection refused"}
		wantStatus(t, re.download(goodBackup), http.StatusAccepted)
		re.waitS3("the download failed", failedWith("restore_s3_unreachable"))
		webShape(t, "restore-download-failed", get(), http.StatusOK)
	})
}
