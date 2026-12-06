package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// A bucket whose listing pages past the bound: 502 restore_s3_unreachable,
// reason "other", and the WARN says why.
func TestRestoreS3ListTooLong(t *testing.T) {
	re, f := s3Env(t)
	logs := re.captureLogs()
	f.listErr = fmt.Errorf("%w: over 50000 entries", storage.ErrListTooLong)
	rec := re.do(http.MethodPost, "/api/v1/setup/restore/s3/list", map[string]any{"s3": fakeS3Input()})
	if !strings.Contains(rec.Body.String(), `"reason":"other"`) {
		t.Errorf("502 body = %s", rec.Body.String())
	}
	wantError(t, rec, http.StatusBadGateway, "restore_s3_unreachable")
	if !strings.Contains(logs.String(), "bucket listing too long") {
		t.Errorf("logs = %s", logs.String())
	}
}

// slowStat holds the Stat of a download until release is closed.
type slowStat struct {
	*fakeBucket
	entered, release chan struct{}
}

func (s *slowStat) Stat(ctx context.Context, name string) (storage.ArchiveObject, error) {
	close(s.entered)
	<-s.release
	return s.fakeBucket.Stat(ctx, name)
}

// POST /setup while a download waits for its Stat: the download does not
// start once setup is done, and leaves no upload behind.
func TestSetupDuringADownloadStat(t *testing.T) {
	re, f := s3Env(t)
	f.put(goodBackup, "good", "etag-1")
	slow := &slowStat{fakeBucket: f, entered: make(chan struct{}), release: make(chan struct{})}
	re.srv.restore.openBucket = func(storage.S3Config) (restoreBucket, error) { return slow, nil }
	answer := make(chan *httptest.ResponseRecorder, 1)
	go func() { answer <- re.download(goodBackup) }()
	<-slow.entered
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup", setupBody("admin")), http.StatusCreated)
	close(slow.release)
	wantError(t, <-answer, http.StatusConflict, "setup_done")
	if re.srv.downloading() != "" || len(f.openings()) != 0 {
		t.Errorf("a download started after the setup (%d opens)", len(f.openings()))
	}
	if ids := re.srv.restoreUploadIDs(); len(ids) != 0 {
		t.Errorf("uploads left after the setup: %v", ids)
	}
}

// A ledger without its identity line, left when a restore to a bucket
// starts: the WARN counts the keys in the file, not 0.
func TestLeftLedgerS3WithoutHeaderCountsItsKeys(t *testing.T) {
	re := newRestoreEnv(t)
	logs := re.captureLogs()
	st := re.bucketA()
	if _, err := st.Put(t.Context(), ledgerKeyX, strings.NewReader("restored")); err != nil {
		t.Fatal(err)
	}
	path := re.srv.restoreLedgerS3Path()
	if err := os.WriteFile(path, []byte(ledgerKeyX+"\n"+ledgerKeyBoth+"\nnot a key\n"+ledgerKeyX+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(restoredNaming(t, ledgerKeyBoth))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	re.srv.startRestoreLedgerS3(t.Context(), st, ledgerBucketA, store.New(conn))
	if len(leftLists(t, re.data)) != 1 {
		t.Fatal("the ledger without its identity line was not left")
	}
	if !strings.Contains(logs.String(), "stay in a bucket this server does not use") || !strings.Contains(logs.String(), "objects=2") {
		t.Errorf("logs = %s", logs.String())
	}
	if !there(t, st, ledgerKeyX) {
		t.Error("a ledger without its identity line removed an object")
	}
}
