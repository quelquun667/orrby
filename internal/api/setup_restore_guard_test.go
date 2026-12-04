package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/quelquun667/orrby/internal/serverbackup"
)

// A setup that starts and ends while a restore request's body is still
// arriving: the restore is refused afterwards, nothing is read or queued, and
// the new installation stays.
func TestRestoreRefusedWhenSetupEndsDuringItsBody(t *testing.T) {
	re := newRestoreEnv(t)
	re.archive(goodBackup, "good")
	var runs atomic.Int32
	re.restore = func(context.Context, io.Reader, string, serverbackup.Target, func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
		runs.Add(1)
		return serverbackup.Manifest{}, serverbackup.End{}, nil
	}
	body, err := json.Marshal(folderSource(goodBackup))
	if err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/setup/restore", pr)
	r.Header.Set("Origin", testOrigin)
	r.Header.Set(setupCodeHeader, re.srv.SetupCode())
	rec := httptest.NewRecorder()
	served := make(chan struct{})
	go func() {
		defer close(served)
		re.h.ServeHTTP(rec, r)
	}()
	// The handler reads the first bytes: it passed refuseRestore.
	if _, err := pw.Write(body[:5]); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup", setupBody("admin")), http.StatusCreated)
	if _, err := pw.Write(body[5:]); err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	<-served
	wantError(t, rec, http.StatusConflict, "setup_done")
	settle(re.srv)
	re.srv.restore.mu.Lock()
	job, starting := re.srv.restore.job, re.srv.restore.starting
	re.srv.restore.mu.Unlock()
	if job != nil || starting || runs.Load() != 0 || re.dones.Load() != 0 {
		t.Errorf("job %+v, starting %v, %d restores, %d restarts", job, starting, runs.Load(), re.dones.Load())
	}
	if n := re.count(`SELECT count(*) FROM users`); n != 1 {
		t.Errorf("%d accounts", n)
	}
}
