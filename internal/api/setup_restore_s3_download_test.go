package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tusd "github.com/tus/tusd/v2/pkg/handler"

	"github.com/quelquun667/orrby/internal/storage"
)

const fakeSecretKey = "a-secret-key-never-on-disk-7Q2" //nolint:gosec // G101: a fake key, looked for on the disk

func fakeS3Input() map[string]any {
	return map[string]any{"endpoint": "https://s3.example.test", "region": "us-east-1", "bucket": "backups",
		"prefix": "orrby-backups/", "pathStyle": true, "accessKey": "AKIAFAKEACCESS", "secretKey": fakeSecretKey}
}

type fakeObj struct {
	data []byte
	etag string
	mod  time.Time
}

type fakeOpen struct {
	offset int64
	etag   string
}

// fakeBucket is a bucket of the restore from a bucket, in memory.
type fakeBucket struct {
	mu      sync.Mutex
	objs    map[string]fakeObj
	listErr error
	statErr error
	openErr error
	// cuts: that many next opens send cutLen bytes, then fail.
	cuts, cutLen int
	// stall: the next open sends stallAfter bytes, then waits for its
	// context (an idle service, or a download stopped).
	stall      bool
	stallAfter int
	stalled    chan struct{}
	opens      []fakeOpen
}

func newFakeBucket() *fakeBucket {
	return &fakeBucket{objs: map[string]fakeObj{}, stalled: make(chan struct{}, 8)}
}

func (f *fakeBucket) put(name, data, etag string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objs[name] = fakeObj{data: []byte(data), etag: etag, mod: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func (f *fakeBucket) List(context.Context, int) ([]storage.ArchiveObject, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, false, f.listErr
	}
	var out []storage.ArchiveObject
	for n, o := range f.objs {
		out = append(out, storage.ArchiveObject{Name: n, Size: int64(len(o.data)), ModTime: o.mod, ETag: o.etag})
	}
	return out, false, nil
}

func (f *fakeBucket) Stat(_ context.Context, name string) (storage.ArchiveObject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statErr != nil {
		return storage.ArchiveObject{}, f.statErr
	}
	o, ok := f.objs[name]
	if !ok {
		return storage.ArchiveObject{}, storage.ErrNotFound
	}
	return storage.ArchiveObject{Name: name, Size: int64(len(o.data)), ModTime: o.mod, ETag: o.etag}, nil
}

func (f *fakeBucket) OpenAt(ctx context.Context, name string, offset int64, etag string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opens = append(f.opens, fakeOpen{offset, etag})
	if f.openErr != nil {
		return nil, f.openErr
	}
	o, ok := f.objs[name]
	if !ok {
		return nil, storage.ErrNotFound
	}
	if etag != o.etag {
		return nil, storage.ErrArchiveChanged
	}
	data := o.data[offset:]
	switch {
	case f.stall:
		f.stall = false
		return io.NopCloser(io.MultiReader(bytes.NewReader(data[:min(f.stallAfter, len(data))]),
			&stallReader{ctx: ctx, stalled: f.stalled})), nil
	case f.cuts > 0:
		f.cuts--
		return io.NopCloser(io.MultiReader(bytes.NewReader(data[:min(f.cutLen, len(data))]),
			errReader{io.ErrUnexpectedEOF})), nil
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (f *fakeBucket) openings() []fakeOpen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.opens)
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

type stallReader struct {
	ctx     context.Context
	stalled chan struct{}
	once    bool
}

func (s *stallReader) Read([]byte) (int, error) {
	if !s.once {
		s.once = true
		s.stalled <- struct{}{}
	}
	<-s.ctx.Done()
	return 0, s.ctx.Err()
}

// s3Env is a new installation whose bucket is f.
func s3Env(t *testing.T) (*restoreEnv, *fakeBucket) {
	t.Helper()
	re := newRestoreEnv(t)
	f := newFakeBucket()
	re.srv.restore.openBucket = func(storage.S3Config) (restoreBucket, error) { return f, nil }
	re.srv.restore.downloadRetryWait = time.Millisecond
	// No DNS in the tests: a name that does not resolve is allowed.
	re.srv.lookupIP = func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("no DNS in tests") }
	return re, f
}

type restoreS3StatusJSON struct {
	Upload   *restoreUpload       `json:"upload"`
	Download *restoreDownloadView `json:"download"`
}

func (re *restoreEnv) s3Status() restoreS3StatusJSON {
	re.t.Helper()
	rec := re.do(http.MethodGet, "/api/v1/setup/restore", nil)
	wantStatus(re.t, rec, http.StatusOK)
	return decodeInto[restoreS3StatusJSON](re.t, rec)
}

func (re *restoreEnv) download(name string) *httptest.ResponseRecorder {
	re.t.Helper()
	return re.do(http.MethodPost, "/api/v1/setup/restore/s3/download", map[string]any{"s3": fakeS3Input(), "name": name})
}

// waitS3 waits until ok holds for the status.
func (re *restoreEnv) waitS3(what string, ok func(restoreS3StatusJSON) bool) restoreS3StatusJSON {
	re.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if st := re.s3Status(); ok(st) {
			return st
		}
		time.Sleep(2 * time.Millisecond)
	}
	re.t.Fatalf("timed out waiting for %s: %+v", what, re.s3Status())
	return restoreS3StatusJSON{}
}

func finished(st restoreS3StatusJSON) bool {
	return st.Upload != nil && st.Upload.Received == st.Upload.Size && st.Download == nil
}

func failedWith(code string) func(restoreS3StatusJSON) bool {
	return func(st restoreS3StatusJSON) bool {
		return st.Download != nil && st.Download.State == downloadFailed && st.Download.Error != nil && st.Download.Error.Code == code
	}
}

// noSecretUnder fails when the secret key is in a file under dir.
func noSecretUnder(t *testing.T, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return nil //nolint:nilerr // what cannot be read holds nothing
			}
			b, _ := os.ReadFile(p) //nolint:gosec // G304: the test's folders
			if bytes.Contains(b, []byte(fakeSecretKey)) || bytes.Contains(b, []byte("AKIAFAKEACCESS")) {
				t.Errorf("a key of the bucket is in %s", p)
			}
			return nil
		})
	}
}

func TestRestoreS3ResumeRule(t *testing.T) {
	cfg := storage.S3Config{Endpoint: "https://S3.example.test/", Region: "r", Bucket: "b", Prefix: "p"}
	obj := storage.ArchiveObject{Name: goodBackup, Size: 10, ETag: "e1"}
	m := downloadMeta(cfg, obj)
	id := cfg.Identity()
	if !restoreS3Resume(m, 10, 4, id, obj) {
		t.Fatal("the same object does not resume")
	}
	other := func(change func(*storage.S3Identity, *storage.ArchiveObject, tusd.MetaData) (int64, int64)) bool {
		id2, obj2, m2 := id, obj, tusd.MetaData{}
		for k, v := range m {
			m2[k] = v
		}
		size, off := change(&id2, &obj2, m2)
		return restoreS3Resume(m2, size, off, id2, obj2)
	}
	for name, change := range map[string]func(*storage.S3Identity, *storage.ArchiveObject, tusd.MetaData) (int64, int64){
		"another bucket": func(i *storage.S3Identity, _ *storage.ArchiveObject, _ tusd.MetaData) (int64, int64) {
			i.Bucket = "c"
			return 10, 4
		},
		"another endpoint": func(i *storage.S3Identity, _ *storage.ArchiveObject, _ tusd.MetaData) (int64, int64) {
			i.Endpoint = "https://x"
			return 10, 4
		},
		"another prefix": func(i *storage.S3Identity, _ *storage.ArchiveObject, _ tusd.MetaData) (int64, int64) {
			i.Prefix = "q/"
			return 10, 4
		},
		"another name": func(_ *storage.S3Identity, o *storage.ArchiveObject, _ tusd.MetaData) (int64, int64) {
			o.Name = "other.orrby"
			return 10, 4
		},
		"another size": func(_ *storage.S3Identity, o *storage.ArchiveObject, _ tusd.MetaData) (int64, int64) {
			o.Size = 11
			return 10, 4
		},
		"another ETag": func(_ *storage.S3Identity, o *storage.ArchiveObject, _ tusd.MetaData) (int64, int64) {
			o.ETag = "e2"
			return 10, 4
		},
		"no ETag": func(_ *storage.S3Identity, o *storage.ArchiveObject, m tusd.MetaData) (int64, int64) {
			o.ETag, m[metaETag] = "", ""
			return 10, 4
		},
		"a file upload": func(_ *storage.S3Identity, _ *storage.ArchiveObject, m tusd.MetaData) (int64, int64) {
			m[metaSource] = ""
			return 10, 4
		},
		"past its size": func(*storage.S3Identity, *storage.ArchiveObject, tusd.MetaData) (int64, int64) { return 10, 11 },
	} {
		if other(change) {
			t.Errorf("%s resumes", name)
		}
	}
	for k := range m {
		if strings.Contains(strings.ToLower(k), "key") || strings.Contains(m[k], "secret") {
			t.Errorf("metadata %s = %q", k, m[k])
		}
	}
}

func TestBucketArchivesNewestFirst(t *testing.T) {
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	objs := []storage.ArchiveObject{
		{Name: "orrby-backup-20261201T030000Z.orrby", Size: 5, ModTime: old},
		{Name: "by-hand.orrby", Size: 5, ModTime: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)},
		{Name: "orrby-backup-20261202T030000Z.orrby", Size: 5, ModTime: old},
		{Name: "empty.orrby", Size: 0, ModTime: old},
		{Name: "notes.txt", Size: 5, ModTime: old},
	}
	got, truncated := bucketArchives(objs, fakeParseName, 100)
	var names []string
	for _, a := range got {
		names = append(names, a.Name)
	}
	want := []string{"by-hand.orrby", "orrby-backup-20261202T030000Z.orrby", "orrby-backup-20261201T030000Z.orrby"}
	if !slices.Equal(names, want) || truncated {
		t.Errorf("archives = %v (%v); want %v", names, truncated, want)
	}
	if got, truncated := bucketArchives(objs, fakeParseName, 2); len(got) != 2 || !truncated || got[0].Name != want[0] {
		t.Errorf("limit 2 = %v, %v", got, truncated)
	}
}

func TestRestoreS3List(t *testing.T) {
	re, f := s3Env(t)
	f.put(goodBackup, "good", "e1")
	f.put("by-hand.orrby", "good", "e2")
	rec := re.do(http.MethodPost, "/api/v1/setup/restore/s3/list", map[string]any{"s3": fakeS3Input()})
	wantStatus(t, rec, http.StatusOK)
	body := decodeInto[struct {
		Archives  []restoreArchive `json:"archives"`
		Truncated bool             `json:"truncated"`
	}](t, rec)
	if len(body.Archives) != 2 || body.Archives[0].Name != goodBackup || body.Truncated {
		t.Errorf("list = %+v", body)
	}
	if strings.Contains(rec.Body.String(), fakeSecretKey) {
		t.Error("the answer carries the key")
	}
	bad := fakeS3Input()
	bad["bucket"] = ""
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore/s3/list", map[string]any{"s3": bad}), http.StatusUnprocessableEntity, "validation")
	// An empty prefix reads the root: taken.
	root := fakeS3Input()
	root["prefix"] = ""
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore/s3/list", map[string]any{"s3": root}), http.StatusOK)
	f.listErr = &storage.S3Error{Op: "list", Reason: storage.S3ReasonNoBucket, Detail: "NoSuchBucket " + fakeSecretKey}
	rec = re.do(http.MethodPost, "/api/v1/setup/restore/s3/list", map[string]any{"s3": fakeS3Input()})
	if body := rec.Body.String(); !strings.Contains(body, `"reason":"no_bucket"`) || strings.Contains(body, fakeSecretKey) {
		t.Errorf("502 body = %s", body)
	}
	wantError(t, rec, http.StatusBadGateway, "restore_s3_unreachable")
	wantError(t, re.do(http.MethodPost, "/api/v1/setup/restore/s3/list", map[string]any{"s3": fakeS3Input()},
		withHeader(setupCodeHeader, "")), http.StatusForbidden, "setup_code_invalid")
}

// A download cut twice resumes each time from the offset written, with the
// object's ETag; the finished upload is an upload like any other, and no
// key of the bucket is on the disk.
func TestRestoreS3DownloadCutThenResumed(t *testing.T) {
	re, f := s3Env(t)
	f.put(goodBackup, "good", "etag-1")
	f.cuts, f.cutLen = 2, 1
	rec := re.download(goodBackup)
	wantStatus(t, rec, http.StatusAccepted)
	st := re.waitS3("the end of the download", finished)
	if st.Upload.Source != restoreSourceS3 || st.Upload.S3 == nil || st.Upload.S3.Bucket != "backups" ||
		st.Upload.S3.Prefix != "orrby-backups/" || !st.Upload.S3.PathStyle || st.Upload.Name != goodBackup {
		t.Errorf("upload = %+v %+v", st.Upload, st.Upload.S3)
	}
	want := []fakeOpen{{0, "etag-1"}, {1, "etag-1"}, {2, "etag-1"}}
	if got := f.openings(); !slices.Equal(got, want) {
		t.Errorf("opens = %v; want %v", got, want)
	}
	if b, err := os.ReadFile(filepath.Join(re.srv.restoreUploadDir(), st.Upload.ID)); err != nil || string(b) != "good" { //nolint:gosec // G304: the test's folder
		t.Errorf("upload file = %q, %v", b, err)
	}
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore/manifest", uploadSource(st.Upload.ID)), http.StatusOK)
	noSecretUnder(t, re.data, re.srv.uploadDir)
	// A new start for the same finished object resumes it: nothing to send.
	wantStatus(t, re.download(goodBackup), http.StatusAccepted)
	if again := re.waitS3("the end", finished); again.Upload.ID != st.Upload.ID {
		t.Errorf("a finished download was made again: %s", again.Upload.ID)
	}
}

// 2 min without a byte cuts a try (shortened here); a cut with no byte
// written counts, and past s3DownloadRetries new tries the download fails.
func TestRestoreS3DownloadIdleAndRetries(t *testing.T) {
	re, f := s3Env(t)
	re.srv.restore.downloadIdle = 30 * time.Millisecond
	f.put(goodBackup, "good", "etag-1")
	f.stall, f.stallAfter = true, 2
	wantStatus(t, re.download(goodBackup), http.StatusAccepted)
	re.waitS3("the end", finished)
	if got := f.openings(); len(got) != 2 || got[1].offset != 2 {
		t.Errorf("opens = %v", got)
	}

	re2, f2 := s3Env(t)
	f2.put(goodBackup, "good", "etag-1")
	f2.openErr = &storage.S3Error{Op: "get", Reason: storage.S3ReasonNotS3, Detail: "the Range was ignored"}
	wantStatus(t, re2.download(goodBackup), http.StatusAccepted)
	st := re2.waitS3("the failure", failedWith("restore_s3_unreachable"))
	if n := len(f2.openings()); n != 1+s3DownloadRetries {
		t.Errorf("%d tries; want %d", n, 1+s3DownloadRetries)
	}
	if st.Upload == nil || st.Upload.Received != 0 {
		t.Errorf("upload = %+v", st.Upload)
	}
}

// The object changed (If-Match refused): failed, restore_s3_changed; the
// next start begins again from zero in a new upload.
func TestRestoreS3DownloadObjectChanged(t *testing.T) {
	re, f := s3Env(t)
	f.put(goodBackup, "good", "etag-1")
	f.stall, f.stallAfter = true, 2
	wantStatus(t, re.download(goodBackup), http.StatusAccepted)
	<-f.stalled
	f.put(goodBackup, "good", "etag-2")
	re.srv.stopDownload("") // as a restart
	st := re.s3Status()
	if st.Download == nil || st.Download.State != downloadStopped || st.Upload.Received != 2 {
		t.Fatalf("after the stop: %+v %+v", st.Upload, st.Download)
	}
	first := st.Upload.ID
	// The download resumes only the same object: here a new ETag, so a new
	// upload from zero.
	wantStatus(t, re.download(goodBackup), http.StatusAccepted)
	st = re.waitS3("the end", finished)
	if st.Upload.ID == first || slices.Contains(re.srv.restoreUploadIDs(), first) {
		t.Errorf("the old upload %s was resumed or kept (%s)", first, st.Upload.ID)
	}
	if got := f.openings(); got[len(got)-1] != (fakeOpen{0, "etag-2"}) {
		t.Errorf("opens = %v", got)
	}

	// Changed while a download runs: it fails.
	re2, f2 := s3Env(t)
	f2.put(goodBackup, "good", "etag-1")
	f2.cuts, f2.cutLen = 1, 1
	f2.objs[goodBackup] = fakeObj{data: []byte("good"), etag: "etag-1"}
	re2.srv.restore.downloadRetryWait = 200 * time.Millisecond
	wantStatus(t, re2.download(goodBackup), http.StatusAccepted)
	f2.put(goodBackup, "good", "etag-2")
	re2.waitS3("the failure", failedWith("restore_s3_changed"))
}

// Stopped (Orrby restarts: the keys are gone), then started again with the
// keys: it resumes at the offset written.
func TestRestoreS3DownloadResumesAfterARestart(t *testing.T) {
	re, f := s3Env(t)
	f.put(goodBackup, "good", "etag-1")
	f.stall, f.stallAfter = true, 3
	wantStatus(t, re.download(goodBackup), http.StatusAccepted)
	<-f.stalled
	st := re.s3Status()
	if st.Download == nil || st.Download.State != downloadRunning || st.Download.UploadID != st.Upload.ID {
		t.Fatalf("running: %+v", st.Download)
	}
	re.srv.stopDownload("")
	if st = re.s3Status(); st.Download == nil || st.Download.State != downloadStopped || st.Upload.Received != 3 {
		t.Fatalf("stopped: %+v %+v", st.Upload, st.Download)
	}
	wantStatus(t, re.download(goodBackup), http.StatusAccepted)
	st = re.waitS3("the end", finished)
	if got := f.openings(); len(got) != 2 || got[1] != (fakeOpen{3, "etag-1"}) {
		t.Errorf("opens = %v", got)
	}
}

// While a download writes: no PATCH of its upload, no tus creation, no
// sweep of it; a second start for the same object changes nothing; the
// "Abandon" (DELETE) stops it, then removes the upload.
func TestRestoreS3DownloadGuards(t *testing.T) {
	re, f := s3Env(t)
	f.put(goodBackup, "good", "etag-1")
	f.stall, f.stallAfter = true, 1
	wantStatus(t, re.download(goodBackup), http.StatusAccepted)
	<-f.stalled
	id := re.s3Status().Upload.ID
	wantError(t, re.patch(id, 1, "o"), http.StatusConflict, "upload_busy")
	wantError(t, re.tus(http.MethodPost, "/api/v1/setup/restore/upload/", "", "Upload-Length", "4"), http.StatusConflict, "upload_busy")
	re.clock = re.clock.Add(48 * time.Hour)
	re.srv.sweepRestoreUploads(re.clock)
	if !slices.Contains(re.srv.restoreUploadIDs(), id) {
		t.Fatal("the sweep removed the upload a download writes")
	}
	wantStatus(t, re.download(goodBackup), http.StatusAccepted)
	if n := len(f.openings()); n != 1 {
		t.Errorf("a second start for the same object opened it again (%d)", n)
	}
	wantStatus(t, re.deleteUpload(id), http.StatusNoContent)
	if st := re.s3Status(); st.Upload != nil || st.Download != nil || re.srv.downloading() != "" {
		t.Errorf("after the abandon: %+v %+v", st.Upload, st.Download)
	}
	// A partial upload with no download is swept after 24 h, as an upload.
	f.stall, f.stallAfter = true, 1
	wantStatus(t, re.download(goodBackup), http.StatusAccepted)
	<-f.stalled
	re.srv.stopDownload("")
	re.clock = re.clock.Add(48 * time.Hour)
	re.srv.sweepRestoreUploads(re.clock)
	if ids := re.srv.restoreUploadIDs(); len(ids) != 0 {
		t.Errorf("uploads left = %v", ids)
	}
}

func TestRestoreS3DownloadChecks(t *testing.T) {
	re, f := s3Env(t)
	f.put(goodBackup, "good", "etag-1")
	wantError(t, re.download("../x.orrby"), http.StatusNotFound, "backup_not_found")
	wantError(t, re.download("nothing.orrby"), http.StatusNotFound, "backup_not_found")
	re.free.Store(restoreRoomMargin + 3)
	wantError(t, re.download(goodBackup), http.StatusInsufficientStorage, "backup_no_space")
	re.free.Store(1 << 40)
	f.statErr = &storage.S3Error{Op: "stat", Reason: storage.S3ReasonNoBucket}
	rec := re.download(goodBackup)
	wantError(t, rec, http.StatusBadGateway, "restore_s3_unreachable")
	f.statErr = nil
	// A tus PATCH under way: 409 upload_busy.
	re.srv.restore.patchMu.RLock()
	wantError(t, re.download(goodBackup), http.StatusConflict, "upload_busy")
	re.srv.restore.patchMu.RUnlock()
	// A restore under way: 409 restore_running.
	re.srv.restore.mu.Lock()
	re.srv.restore.starting = true
	re.srv.restore.mu.Unlock()
	wantError(t, re.download(goodBackup), http.StatusConflict, "restore_running")
	re.srv.restore.mu.Lock()
	re.srv.restore.starting = false
	re.srv.restore.mu.Unlock()
	if ids := re.srv.restoreUploadIDs(); len(ids) != 0 {
		t.Errorf("a refused start made an upload: %v", ids)
	}
}

// POST /setup during a download stops it and waits for it before the
// uploads go.
func TestSetupStopsADownload(t *testing.T) {
	re, f := s3Env(t)
	f.put(goodBackup, "good", "etag-1")
	f.stall, f.stallAfter = true, 1
	wantStatus(t, re.download(goodBackup), http.StatusAccepted)
	<-f.stalled
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup", setupBody("admin")), http.StatusCreated)
	if re.srv.downloading() != "" {
		t.Error("the download still runs after the setup")
	}
	if _, err := os.Stat(re.srv.restoreUploadDir()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the uploads stay: %v", err)
	}
}
