package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
	"github.com/quelquun667/orrby/internal/storagemove"
)

// Every error of the engine, and every refusal of a start, has one answer.
func TestMoveEngineError(t *testing.T) {
	other := errors.New("disk on fire")
	cases := []struct {
		name    string
		err     error
		status  int
		code    string
		refusal string
	}{
		{"no move", storagemove.ErrNoMove, http.StatusConflict, "move_bad_state", ""},
		{"bad state", fmt.Errorf("wrapped: %w", storagemove.ErrBadState), http.StatusConflict, "move_bad_state", ""},
		{"problems changed", storagemove.ErrProblemsChanged, http.StatusConflict, "move_problems_changed", ""},
		{"vault", fmt.Errorf("%w: %w", storagemove.ErrVaultLocked, other), http.StatusServiceUnavailable, "vault_locked", ""},
		{"old unreachable", storagemove.ErrOldUnreachable, http.StatusConflict, "old_unreachable", ""},
		{"erase: old is current", &storagemove.RefusedError{Refusal: storagemove.RefuseOldIsCurrent}, http.StatusConflict, "old_is_current", ""},
		{"erase: backup", &storagemove.RefusedError{Refusal: storagemove.RefuseBackupRunning}, http.StatusConflict, "backup_running", ""},
		{"erase: unavailable", &storagemove.RefusedError{Refusal: storagemove.RefuseUnavailable}, http.StatusConflict, "storage_unavailable", ""},
		{"start: move running", &moveRefusedError{refusal: storagemove.RefuseMoveRunning}, http.StatusConflict, "storage_move_running", ""},
		{"start: backup running", &moveRefusedError{refusal: storagemove.RefuseBackupRunning}, http.StatusConflict, "backup_running", ""},
		{"start: vault", &moveRefusedError{refusal: storagemove.RefuseVaultLocked}, http.StatusServiceUnavailable, "vault_locked", ""},
		{"start: same storage", &moveRefusedError{refusal: storagemove.RefuseSameStorage}, http.StatusUnprocessableEntity, "move_refused", "same_storage"},
		{"start: too large", &moveRefusedError{refusal: storagemove.RefuseTooLarge, name: "film.mkv"}, http.StatusUnprocessableEntity, "move_refused", "object_too_large"},
	}
	for _, tc := range cases {
		var ae *apiError
		if !errors.As(moveEngineError(tc.err), &ae) {
			t.Errorf("%s: %v is not an apiError", tc.name, moveEngineError(tc.err))
			continue
		}
		if ae.status != tc.status || ae.code != tc.code {
			t.Errorf("%s: %d %s, want %d %s", tc.name, ae.status, ae.code, tc.status, tc.code)
		}
		d, _ := ae.details.(moveRefusedDetails)
		if d.Refusal != tc.refusal {
			t.Errorf("%s: details = %+v, want refusal %q", tc.name, ae.details, tc.refusal)
		}
	}
	if got := moveEngineError(nil); got != nil {
		t.Errorf("nil = %v", got)
	}
	if got := moveEngineError(other); got != other { //nolint:errorlint // the same error, untouched
		t.Errorf("other = %v, want it as it is", got)
	}
	ae := moveEngineError(&moveRefusedError{refusal: storagemove.RefuseTooLarge, name: "film.mkv"}).(*apiError) //nolint:errorlint // pure function
	if d := ae.details.(moveRefusedDetails); d.Name != "film.mkv" {
		t.Errorf("name = %q", d.Name)
	}
	// The routes give the largest file with every refusal: the others
	// do not name it (prefix_overlap named a file unrelated to the folder).
	for _, r := range []storagemove.Refusal{storagemove.RefusePrefixOverlap, storagemove.RefuseSameStorage} {
		ae := moveEngineError(&moveRefusedError{refusal: r, name: "film.mkv"}).(*apiError) //nolint:errorlint // pure function
		if d := ae.details.(moveRefusedDetails); d.Name != "" {
			t.Errorf("%s names %q", r, d.Name)
		}
	}
}

// The check's rate for an S3 target is storage.ProbeThroughput, and the
// server's mover is the real engine.
func TestMoveThroughputWired(t *testing.T) {
	e := newEnv(t)
	if e.srv.moveThroughput == nil || reflect.ValueOf(e.srv.moveThroughput).Pointer() != reflect.ValueOf(storage.ProbeThroughput).Pointer() {
		t.Fatal("moveThroughput is not storage.ProbeThroughput: no estimate for an S3 target")
	}
	if _, ok := e.srv.mover.(engineMover); !ok {
		t.Fatalf("mover = %T, want the engine", e.srv.mover)
	}
}

// The engine aborts the stale multipart uploads of the old and the target
// S3 at StaleUploadAge(0) (internal/storagemove/freeze.go), as it cannot
// read uploadFinishCap: the same age as the API's own, as long as the
// longest finish stays within 7 days. A longer cap would let the engine
// abort an upload still being finished: this test fails first.
func TestMoveAbortStaleAgeMatchesUploads(t *testing.T) {
	if got, want := storage.StaleUploadAge(0), storage.StaleUploadAge(uploadFinishCap); got != want {
		t.Fatalf("the engine aborts at %v, the uploads at %v: give the engine uploadFinishCap", got, want)
	}
}

// The body of a start refused by object_too_large, byte for byte as the web
// reads it (web/src/lib/api/move-api.test.ts holds the same body).
func TestMoveRefusedBodyShape(t *testing.T) {
	e := newEnv(t)
	rec := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/admin/storage/move", nil)
	e.srv.writeMoveError(rec, r, &moveRefusedError{refusal: storagemove.RefuseTooLarge, name: "film.mkv"})
	want := `{"error":{"code":"move_refused","message":"The storage cannot be moved there: object_too_large.","details":{"refusal":"object_too_large","name":"film.mkv"}}}`
	if rec.Code != http.StatusUnprocessableEntity || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("%d %s, want 422 %s", rec.Code, rec.Body.String(), want)
	}
}

// The engine finds storageMu through moveHost: the switch's transaction
// runs under the lock of the S3 keys and of the vault's reset.
func TestMoveHostLocksStorage(t *testing.T) {
	e := newEnv(t)
	var h storagemove.Host = moveHost{s: e.srv}
	locker, ok := h.(storagemove.StorageLocker)
	if !ok {
		t.Fatal("moveHost does not give LockStorage: the switch would run unlocked")
	}
	unlock := locker.LockStorage()
	if e.srv.storageMu.TryLock() {
		e.srv.storageMu.Unlock()
		t.Fatal("LockStorage did not take storageMu")
	}
	unlock()
	if !e.srv.storageMu.TryLock() {
		t.Fatal("the unlock did not give storageMu back")
	}
	e.srv.storageMu.Unlock()
}

// The sweep's marker is written on the target the engine hands over, under
// a freeze it holds itself: never through beginWrite, which would wait for
// the end of that same freeze.
func TestSweepMarkerUnderFreeze(t *testing.T) {
	e := newEnv(t)
	thaw, err := e.srv.blobs.Freeze(t.Context(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer thaw()
	target, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Under the freeze, a write through the gate waits until this deadline.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := (moveHost{s: e.srv}).WriteSweepMarker(ctx, target, "token-of-this-database"); err != nil {
		t.Fatalf("marker under the freeze: %v", err)
	}
	obj, err := target.Open(t.Context(), sweepMarkerKey)
	if err != nil {
		t.Fatalf("the marker is not on the target: %v", err)
	}
	defer func() { _ = obj.Close() }()
	if b, _ := io.ReadAll(obj); string(b) != "token-of-this-database" {
		t.Fatalf("marker = %q", b)
	}
}

// The routes against the real engine on a real database, its loop stopped:
// each answers the shape the web reads, and a start writes exactly one
// storage.move_started, without the endpoint, the prefix nor a key (R5).
func TestStorageMoveRealEngineRoutes(t *testing.T) {
	e, admin, _, _ := newMoveEnv(t)
	e.srv.mover = newEngineMover(e.srv)
	c := withCookie(admin)
	rec := e.do(http.MethodPost, "/api/v1/admin/storage/move", s3MoveBody("orrby/", true), c)
	wantStatus(t, rec, http.StatusAccepted)
	if got := decodeMoveResp(t, rec.Body.Bytes()); got.Move == nil || got.Move.State != "copying" || got.Move.Target.S3 == nil ||
		got.Move.Target.S3.Region != "us-east-1" || !got.Move.Target.S3.PathStyle {
		t.Fatalf("start = %s", rec.Body.String())
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'storage.move_started'`); n != 1 {
		t.Fatalf("%d storage.move_started lines, want 1", n)
	}
	var details string
	if err := e.db.QueryRowContext(t.Context(), `SELECT details FROM audit_log WHERE action = 'storage.move_started'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{moveEndpoint, "192.168", "orrby/", moveAccess, moveSecret} {
		if strings.Contains(details, secret) {
			t.Errorf("the journal holds %q: %s", secret, details)
		}
	}
	// The region and the path style reach the engine (S3Keys): its row has them.
	var kind, doc string
	if err := e.db.QueryRowContext(t.Context(), `SELECT target_kind, target_json FROM storage_move`).Scan(&kind, &doc); err != nil {
		t.Fatal(err)
	}
	if loc, err := storagemove.ParseLocation(kind, doc); err != nil || loc.Region != "us-east-1" || !loc.PathStyle ||
		loc.Bucket != "orrby-files" || loc.Prefix != "orrby/" || loc.Endpoint != moveEndpoint {
		t.Fatalf("target = %+v, %v", loc, err)
	}
	state := func(rec *httptest.ResponseRecorder, want string) {
		t.Helper()
		if got := decodeMoveResp(t, rec.Body.Bytes()); got.Move == nil || got.Move.State != want {
			t.Fatalf("state = %s, want %s", rec.Body.String(), want)
		}
	}
	rec = e.do(http.MethodPost, "/api/v1/admin/storage/move/pause", map[string]any{}, c)
	wantStatus(t, rec, http.StatusOK)
	state(rec, "paused")
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/move/pause", map[string]any{}, c), http.StatusConflict, "move_bad_state")
	rec = e.do(http.MethodPost, "/api/v1/admin/storage/move/resume", map[string]any{}, c)
	wantStatus(t, rec, http.StatusOK)
	state(rec, "copying")

	e.setMove(`state = 'awaiting_approval', problems_count = 2`)
	for _, k := range []string{"00000000-0000-4000-8000-00000000000a", "00000000-0000-4000-8000-00000000000b"} {
		e.exec(`INSERT INTO storage_move_problems (move_id, object_key, kind, found_at) VALUES ((SELECT max(id) FROM storage_move), ?, 'source_missing', 1)`, k)
	}
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/move/approve", map[string]any{"problems": 1}, c), http.StatusConflict, "move_problems_changed")
	rec = e.do(http.MethodPost, "/api/v1/admin/storage/move/approve", map[string]any{"problems": 2}, c)
	wantStatus(t, rec, http.StatusOK)
	if got := decodeMoveResp(t, rec.Body.Bytes()); got.Move == nil || got.Move.ProblemsAccepted != 2 {
		t.Fatalf("approve = %s", rec.Body.String())
	}
	rec = e.do(http.MethodPost, "/api/v1/admin/storage/move/cancel", map[string]any{"confirm": true}, c)
	wantStatus(t, rec, http.StatusAccepted)
	state(rec, "cancelling")
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'storage.move_cancelled'`); n != 1 {
		t.Errorf("%d storage.move_cancelled lines, want 1 (the engine's)", n)
	}

	// A switched move whose old storage is the one in use: the erase is
	// refused before the engine; the forgetting goes through it.
	e.setMove(`state = 'cancelled', ended_at = 1`)
	e.openMove("switched", "s3", `{"bucket":"orrby-files","prefix":"orrby/"}`)
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/old/erase", map[string]any{"confirm": true}, c), http.StatusConflict, "old_is_current")
	rec = e.do(http.MethodPost, "/api/v1/admin/storage/old/forget", map[string]any{"confirm": true}, c)
	wantStatus(t, rec, http.StatusOK)
	state(rec, "old_forgotten")
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/old/forget", map[string]any{"confirm": true}, c), http.StatusConflict, "move_bad_state")
}

// moveWait is how long a test waits for the engine's loop (longer under
// -race).
func moveWait() time.Duration {
	if raceEnabled {
		return 3 * time.Minute
	}
	return time.Minute
}

// waitMoveState polls GET /admin/storage/move until the last move is in
// want.
func waitMoveState(t *testing.T, e *testEnv, c reqOpt, want string) storageMoveResponse {
	t.Helper()
	deadline := time.Now().Add(moveWait())
	for {
		got := decodeMoveResp(t, e.do(http.MethodGet, "/api/v1/admin/storage/move", nil, c).Body.Bytes())
		if got.Move != nil && got.Move.State == want {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("the move is %+v, want %s", got.Move, want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// The whole move against the real engine and its loop: local to MinIO (the
// check estimates the rate by storage.ProbeThroughput), then the old local
// storage erased; then MinIO back to a second local folder (DataDir/files),
// and the old S3 storage forgotten. The file reads the same all along.
// Local to local is refused by CanStart (same_storage): the second folder is
// reached from S3.
func TestStorageMoveEngineMinIO(t *testing.T) {
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := storage.S3Config{Endpoint: endpoint, Region: "us-east-1", Bucket: "int1100-api-" + fmt.Sprint(time.Now().UnixNano()),
		Prefix: "orrby/", PathStyle: true,
		AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")), SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY"))}
	if err := makeBucket(t, cfg); err != nil {
		t.Fatal(err)
	}
	e, admin, _, _ := newMoveEnv(t)
	c := withCookie(admin)
	e.srv.now = time.Now
	e.srv.checker = checkup.Checker{TestS3: storage.TestS3}
	e.srv.newS3 = func(c storage.S3Config) (storage.Storage, error) { return storage.NewS3(c) }
	e.srv.mover = newEngineMover(e.srv)
	e.srv.moveThroughput = storage.ProbeThroughput // as NewServer sets it
	var spaceID int64
	if err := e.db.QueryRowContext(t.Context(), `SELECT id FROM spaces ORDER BY id LIMIT 1`).Scan(&spaceID); err != nil {
		t.Fatal(err)
	}
	content := "the content that moves twice"
	id := e.putFile(spaceID, "kept.txt", []byte(content))
	read := func(when string) {
		t.Helper()
		rec := e.do(http.MethodGet, "/api/v1/nodes/"+id+"/download", nil, c)
		if rec.Code != http.StatusOK || rec.Body.String() != content {
			t.Fatalf("%s: download = %d %q", when, rec.Code, rec.Body.String())
		}
	}
	read("before")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); e.srv.StorageMoveLoop(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	body := map[string]any{"target": map[string]any{"backend": "s3", "s3": map[string]any{
		"endpoint": endpoint, "region": cfg.Region, "bucket": cfg.Bucket, "prefix": cfg.Prefix, "pathStyle": true,
		"accessKey": cfg.AccessKey.Reveal(), "secretKey": cfg.SecretKey.Reveal()}}, "acceptHistoryCap": true}
	rec := e.do(http.MethodPost, "/api/v1/admin/storage/move/check", body, c)
	wantStatus(t, rec, http.StatusOK)
	var chk storageMoveCheckJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &chk); err != nil || chk.Refusal != "" || chk.Estimate.BytesPerSec == nil || *chk.Estimate.BytesPerSec <= 0 {
		t.Fatalf("check = %s", rec.Body.String())
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/move", body, c), http.StatusAccepted)
	got := waitMoveState(t, e, c, "switched")
	if got.Old == nil || got.Old.Objects < 1 || got.Move.Target.S3 == nil || got.Move.Target.S3.Region != cfg.Region {
		t.Fatalf("switched = %+v %+v", got.Move, got.Old)
	}
	read("on S3")
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/old/erase", map[string]any{"confirm": true}, c), http.StatusAccepted)
	waitMoveState(t, e, c, "old_deleted")
	read("after the erase")
	// The erase emptied the folder the files were read from, fence included.
	oldFiles, err := storage.NewLocal(filepath.Join(e.srv.dataDir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	left := 0
	if err := oldFiles.List(t.Context(), func(storage.Listed) error { left++; return nil }); err != nil {
		t.Fatal(err)
	}
	if fences, _ := filepath.Glob(filepath.Join(e.srv.dataDir, "files", "orrby-move-fence-*")); left != 0 || len(fences) != 0 {
		t.Fatalf("the old folder holds %d objects and the fences %v", left, fences)
	}

	local := map[string]any{"target": map[string]any{"backend": "local"}, "acceptHistoryCap": true}
	rec = e.do(http.MethodPost, "/api/v1/admin/storage/move", local, c)
	wantStatus(t, rec, http.StatusAccepted)
	waitMoveState(t, e, c, "switched")
	read("on the second folder")
	if _, err := os.Stat(filepath.Join(e.srv.dataDir, "files")); err != nil {
		t.Fatalf("the second folder: %v", err)
	}
	rec = e.do(http.MethodPost, "/api/v1/admin/storage/old/forget", map[string]any{"confirm": true}, c)
	wantStatus(t, rec, http.StatusOK)
	if got := decodeMoveResp(t, rec.Body.Bytes()); got.Move == nil || got.Move.State != "old_forgotten" {
		t.Fatalf("forget = %s", rec.Body.String())
	}
	read("after the forgetting")
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'storage.move_started'`); n != 2 {
		t.Errorf("%d storage.move_started lines for two moves, want 2", n)
	}
}

// A server that never moves works as 1.9.0 did, with the engine's loop
// running: an upload, a read and a backup, and no storage_move row.
func TestStorageNeverMovedLikeBefore(t *testing.T) {
	u := newUploadEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); u.srv.StorageMoveLoop(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	content := strings.Repeat("never moved ", 1000)
	loc := u.mustCreate(u.alexC, len(content), u.alexMeta("same.txt"))
	rec := u.patch(u.alexC, loc, 0, content)
	wantStatus(t, rec, http.StatusNoContent)
	id := rec.Header().Get(headerNodeID)
	rec = u.do(http.MethodGet, "/api/v1/nodes/"+id+"/download", nil, withCookie(u.alexC))
	if rec.Code != http.StatusOK || rec.Body.String() != content {
		t.Fatalf("download = %d", rec.Code)
	}
	u.srv.secretKeyPath = filepath.Join(t.TempDir(), "secret.key")
	if err := os.WriteFile(u.srv.secretKeyPath, []byte(strings.Repeat("k", 32)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := u.srv.BackupToFileOpen(t.Context(), filepath.Join(t.TempDir(), "server.orrby"), nil); err != nil {
		t.Fatalf("backup: %v", err)
	}
	if n := u.count(`SELECT count(*) FROM storage_move`); n != 0 {
		t.Fatalf("%d storage_move rows on a server that never moved", n)
	}
	if u.srv.mover.Running() {
		t.Fatal("the engine says a move runs")
	}
}
