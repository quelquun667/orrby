package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
	"github.com/quelquun667/orrby/internal/storagemove"
)

// fakeMover stands for storagemove.Engine until the branches are merged:
// it moves the row as the engine would, and counts the calls.
type fakeMover struct {
	s  *Server
	mu sync.Mutex
	// calls are the actions asked, in order; err answers the next one.
	calls []string
	err   error
	// overlap: Start ran while a backup held the runner (R7).
	overlap bool
}

func (f *fakeMover) Run(ctx context.Context) { <-ctx.Done() }

func (f *fakeMover) take(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
	err := f.err
	f.err = nil
	return err
}

func (f *fakeMover) count(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == name {
			n++
		}
	}
	return n
}

func (f *fakeMover) Start(ctx context.Context, by int64, t storagemove.Target, cfg *storage.S3Config) (store.StorageMove, error) {
	if err := f.take("start"); err != nil {
		return store.StorageMove{}, err
	}
	if f.s.backups.running() != nil {
		f.mu.Lock()
		f.overlap = true
		f.mu.Unlock()
	}
	doc := "{}"
	if cfg != nil {
		b, _ := json.Marshal(moveSideDoc{Endpoint: cfg.Endpoint, Region: cfg.Region, Bucket: cfg.Bucket, Prefix: cfg.Prefix, PathStyle: cfg.PathStyle})
		doc = string(b)
	}
	now := f.s.now().Unix()
	if _, err := f.s.q.InsertStorageMove(ctx, store.InsertStorageMoveParams{SourceKind: storage.KindLocal, SourceJson: "{}",
		TargetKind: t.Kind, TargetJson: doc, StartedBy: sql.NullInt64{Int64: by, Valid: by > 0}, StartedAt: now, UpdatedAt: now}); err != nil {
		return store.StorageMove{}, err
	}
	return f.s.q.GetLastStorageMove(ctx)
}

func (f *fakeMover) to(ctx context.Context, name, state string) (store.StorageMove, error) {
	if err := f.take(name); err != nil {
		return store.StorageMove{}, err
	}
	if _, err := f.s.db.ExecContext(ctx, `UPDATE storage_move SET state = ? WHERE id = (SELECT max(id) FROM storage_move)`, state); err != nil {
		return store.StorageMove{}, err
	}
	return f.s.q.GetLastStorageMove(ctx)
}

func (f *fakeMover) Pause(ctx context.Context, _ int64) (store.StorageMove, error) {
	return f.to(ctx, "pause", "paused")
}
func (f *fakeMover) Resume(ctx context.Context, _ int64) (store.StorageMove, error) {
	return f.to(ctx, "resume", "copying")
}
func (f *fakeMover) Cancel(ctx context.Context, _ int64, actor string) (store.StorageMove, error) {
	return f.to(ctx, "cancel:"+actor, "cancelling")
}
func (f *fakeMover) Retry(ctx context.Context, _ int64) (store.StorageMove, error) {
	return f.to(ctx, "retry", "copying")
}
func (f *fakeMover) Approve(ctx context.Context, _ int64, _ int64) (store.StorageMove, error) {
	return f.to(ctx, "approve", "catching_up")
}
func (f *fakeMover) EraseOld(ctx context.Context, _ int64) (store.StorageMove, error) {
	return f.to(ctx, "erase", "old_deleting")
}
func (f *fakeMover) ForgetOld(ctx context.Context, _ int64) (store.StorageMove, error) {
	return f.to(ctx, "forget", "old_forgotten")
}
func (f *fakeMover) Status(ctx context.Context) (storagemove.Status, error) {
	m, err := f.s.q.GetLastStorageMove(ctx)
	return storagemove.Status{Move: m, HasMove: err == nil, BytesPerSec: 1e6, SecondsLeft: int64(18 * time.Minute / time.Second)}, err
}
func (f *fakeMover) Running() bool { return false }

const (
	moveEndpoint = "http://192.168.1.20:9000"
	moveAccess   = "AKIAMOVEEXAMPLE"
	moveSecret   = "move-secret-example-key"
)

// newMoveEnv is newEnv with a vault, a data folder, an S3 that is a local
// folder (s3dir), the fake engine and the administrator's session.
func newMoveEnv(t *testing.T) (*testEnv, *http.Cookie, *fakeMover, string) {
	t.Helper()
	keyPath := filepath.Join(t.TempDir(), "secret.key")
	dataDir := t.TempDir()
	e := newEnv(t, func(o *Options) {
		v, err := secrets.Open(t.Context(), o.DB, slog.New(slog.DiscardHandler), keyPath)
		if err != nil {
			t.Fatal(err)
		}
		// The files in DataDir/files, as app.go and the engine (localRoot)
		// have them: the old local storage the engine erases is that folder.
		files, err := storage.NewLocal(filepath.Join(dataDir, "files"))
		if err != nil {
			t.Fatal(err)
		}
		o.Secrets, o.DataDir, o.Storage = v, dataDir, files
	})
	s3dir := t.TempDir()
	e.srv.checker.TestS3 = func(context.Context, storage.S3Config) storage.S3TestReport { return storage.S3TestReport{} }
	e.srv.newS3 = func(storage.S3Config) (storage.Storage, error) { return storage.NewLocal(s3dir) }
	// No rate probe: the fake endpoint does not answer (the server's own
	// is storage.ProbeThroughput since the engine is plugged in).
	e.srv.moveThroughput = nil
	fm := &fakeMover{s: e.srv}
	e.srv.mover = fm
	return e, e.setupAdmin(), fm, s3dir
}

func s3MoveBody(prefix string, accept bool) map[string]any {
	return map[string]any{"target": map[string]any{"backend": "s3", "s3": map[string]any{
		"endpoint": moveEndpoint, "region": "us-east-1", "bucket": "orrby-files", "prefix": prefix,
		"pathStyle": true, "accessKey": moveAccess, "secretKey": moveSecret}}, "acceptHistoryCap": accept}
}

func (e *testEnv) openMove(state, targetKind, targetJSON string) {
	e.t.Helper()
	e.exec(`INSERT INTO storage_move (state, source_kind, source_json, target_kind, target_json, started_at, updated_at, switched_at)
		VALUES (?, 'local', '{}', ?, ?, 1, 1, CASE WHEN ? IN ('switched', 'old_deleting') THEN 1 END)`, state, targetKind, targetJSON, state)
}

func (e *testEnv) setMove(set string, args ...any) {
	e.t.Helper()
	e.exec(`UPDATE storage_move SET `+set+` WHERE id = (SELECT max(id) FROM storage_move)`, args...)
}

func decodeMoveResp(t *testing.T, body []byte) storageMoveResponse {
	t.Helper()
	var out storageMoveResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestStorageMoveRoutes(t *testing.T) {
	e, admin, fm, _ := newMoveEnv(t)
	c := withCookie(admin)
	rec := e.do(http.MethodGet, "/api/v1/admin/storage/move", nil, c)
	wantStatus(t, rec, http.StatusOK)
	if got := rec.Body.String(); !strings.Contains(got, `"move":null`) || !strings.Contains(got, `"old":null`) {
		t.Errorf("no move = %s", got)
	}
	if got := e.do(http.MethodGet, "/api/v1/admin/storage", nil, c).Body.String(); !strings.Contains(got, `"move":null`) {
		t.Errorf("GET /admin/storage = %s", got)
	}
	// Every action without a move: move_bad_state.
	for _, p := range []string{"pause", "resume", "retry"} {
		wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/move/"+p, map[string]any{}, c), http.StatusConflict, "move_bad_state")
	}
	wantError(t, e.do(http.MethodGet, "/api/v1/admin/storage/move/problems", nil, c), http.StatusNotFound, "not_found")

	rec = e.do(http.MethodPost, "/api/v1/admin/storage/move/check", s3MoveBody("orrby/", false), c)
	wantStatus(t, rec, http.StatusOK)
	var chk storageMoveCheckJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &chk); err != nil || chk.Refusal != "" {
		t.Fatalf("check = %s", rec.Body.String())
	}
	if fm.count("start") != 0 {
		t.Fatal("the check started a move")
	}
	// The cap of the old versions changes from the disk's to S3's
	// (historyCapFor, filled since): the start accepts it.
	rec = e.do(http.MethodPost, "/api/v1/admin/storage/move", s3MoveBody("orrby/", true), c)
	wantStatus(t, rec, http.StatusAccepted)
	if body := rec.Body.String(); strings.Contains(body, moveSecret) || strings.Contains(body, moveAccess) {
		t.Errorf("a key in the answer: %s", body)
	}
	got := decodeMoveResp(t, e.do(http.MethodGet, "/api/v1/admin/storage/move", nil, c).Body.Bytes())
	if got.Move == nil || got.Move.State != "copying" || got.Move.Target.S3 == nil || got.Move.Target.S3.Bucket != "orrby-files" ||
		got.Move.SecondsLeft == nil || *got.Move.SecondsLeft != 18*60 || got.Old != nil {
		t.Fatalf("move = %+v", got)
	}
	// A second start: the open move refuses it.
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/move", s3MoveBody("other/", false), c), http.StatusConflict, "storage_move_running")
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/move/pause", map[string]any{}, c), http.StatusOK)
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/move/pause", map[string]any{}, c), http.StatusConflict, "move_bad_state")
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/move/resume", map[string]any{}, c), http.StatusOK)
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/move/retry", map[string]any{}, c), http.StatusConflict, "move_bad_state")
	fm.err = errMoveVaultLocked
	e.setMove(`state = 'paused'`)
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/move/resume", map[string]any{}, c), http.StatusServiceUnavailable, "vault_locked")

	// Approval: the number seen.
	e.setMove(`state = 'awaiting_approval', problems_count = 150`)
	for i := range 150 {
		e.exec(`INSERT INTO storage_move_problems (move_id, object_key, kind, found_at) VALUES ((SELECT max(id) FROM storage_move), ?, 'source_missing', 1)`,
			"00000000-0000-4000-8000-"+strings.Repeat("0", 9)+string(rune('a'+i/100))+string(rune('a'+(i/10)%10))+string(rune('a'+i%10)))
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/move/approve", map[string]any{}, c), http.StatusBadRequest)
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/move/approve", map[string]any{"problems": 149}, c), http.StatusConflict, "move_problems_changed")
	rec = e.do(http.MethodGet, "/api/v1/admin/storage/move/problems", nil, c)
	var page struct {
		Problems []moveProblemJSON `json:"problems"`
		Next     string            `json:"next"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || len(page.Problems) != 100 || page.Next == "" || page.Problems[0].What != "unknown" {
		t.Fatalf("page 1 = %d %s", rec.Code, rec.Body.String())
	}
	rec = e.do(http.MethodGet, "/api/v1/admin/storage/move/problems?cursor="+page.Next, nil, c)
	page.Next = ""
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || len(page.Problems) != 50 || page.Next != "" {
		t.Fatalf("page 2 = %d %s", rec.Code, rec.Body.String())
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/admin/storage/move/problems?cursor=xyz", nil, c), http.StatusBadRequest)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/move/approve", map[string]any{"problems": 150}, c), http.StatusOK)

	// Cancel: confirm asked.
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/move/cancel", map[string]any{}, c), http.StatusBadRequest, "invalid_request")
	if fm.count("approve") != 1 {
		t.Errorf("approvals = %d", fm.count("approve"))
	}
	// The password is asked again for the start, the cancel, the approval.
	e.staleBy()
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/admin/storage/move", s3MoveBody("orrby/", false), c), "password", false)
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/admin/storage/move/cancel", map[string]any{"confirm": true}, c), "password", false)
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/admin/storage/move/approve", map[string]any{"problems": 150}, c), "password", false)
	if fm.count("cancel:admin") != 0 {
		t.Fatal("cancelled without a confirmation")
	}
	fresh := sessionCookieOf(t, e.login("admin", adminPassword, false))
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/move/cancel", map[string]any{"confirm": true}, withCookie(fresh)), http.StatusAccepted)
	if fm.count("cancel:admin") != 1 || fm.count("start") != 1 {
		t.Errorf("calls = %v", fm.calls)
	}
}

// A9: the start judges again under storageMu; what changed since the
// judgement without a lock (here, a move opened meanwhile) refuses it.
func TestStorageMoveStartJudgesAgain(t *testing.T) {
	e, admin, fm, _ := newMoveEnv(t)
	e.srv.testHookMoveJudged = func() { e.openMove("copying", "s3", "{}") }
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/move", s3MoveBody("orrby/", false), withCookie(admin)),
		http.StatusConflict, "storage_move_running")
	if fm.count("start") != 0 {
		t.Fatal("the engine started a second move")
	}
}

func TestStorageMoveCheck(t *testing.T) {
	e, admin, fm, s3dir := newMoveEnv(t)
	c := withCookie(admin)
	// Local to local: the same storage, with the room.
	rec := e.do(http.MethodPost, "/api/v1/admin/storage/move/check", map[string]any{"target": map[string]any{"backend": "local"}}, c)
	var chk storageMoveCheckJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &chk); err != nil || chk.Refusal != "same_storage" ||
		chk.Estimate.FreeBytes == nil || chk.Estimate.NeedBytes == nil || *chk.Estimate.NeedBytes != 1<<30 {
		t.Fatalf("local = %d %s", rec.Code, rec.Body.String())
	}
	// The cap of the old versions changes: said, then confirmed.
	e.srv.testHookHistoryCap = func(kind string) int64 {
		if kind == storage.KindS3 {
			return 50e9
		}
		return 7e9
	}
	rec = e.do(http.MethodPost, "/api/v1/admin/storage/move/check", s3MoveBody("orrby/", false), c)
	chk = storageMoveCheckJSON{}
	if err := json.Unmarshal(rec.Body.Bytes(), &chk); err != nil || chk.HistoryCap == nil || chk.HistoryCap.From != 7e9 || chk.HistoryCap.To != 50e9 {
		t.Fatalf("cap = %s", rec.Body.String())
	}
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/move", s3MoveBody("orrby/", false), c), http.StatusConflict, "move_history_cap")
	if fm.count("start") != 0 {
		t.Fatal("started without the cap confirmed")
	}
	// A bucket that holds an object: target_not_empty, with details.refusal.
	l, err := storage.NewLocal(s3dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Put(t.Context(), "11111111-1111-4111-8111-111111111111", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	rec = e.do(http.MethodPost, "/api/v1/admin/storage/move/check", s3MoveBody("orrby/", true), c)
	if !strings.Contains(rec.Body.String(), `"refusal":"target_not_empty"`) {
		t.Errorf("not empty = %s", rec.Body.String())
	}
	rec = e.do(http.MethodPost, "/api/v1/admin/storage/move", s3MoveBody("orrby/", true), c)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"code":"move_refused"`) ||
		!strings.Contains(rec.Body.String(), `"details":{"refusal":"target_not_empty"}`) {
		t.Errorf("start = %d %s", rec.Code, rec.Body.String())
	}
	_ = l.Delete(t.Context(), "11111111-1111-4111-8111-111111111111")
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/move", s3MoveBody("orrby/", true), c), http.StatusAccepted)
}

// B7: an S3 target without a prefix is a validation error, at the check as
// at the start.
func TestMovePrefixValidation(t *testing.T) {
	e, admin, fm, _ := newMoveEnv(t)
	for _, p := range []string{"", "/", "  "} {
		for _, route := range []string{"/api/v1/admin/storage/move/check", "/api/v1/admin/storage/move"} {
			d := wantError(t, e.do(http.MethodPost, route, s3MoveBody(p, true), withCookie(admin)), http.StatusUnprocessableEntity, "validation")
			if d.Fields["target.s3.prefix"] != "required" {
				t.Errorf("%s %q: fields = %v", route, p, d.Fields)
			}
		}
	}
	if fm.count("start") != 0 {
		t.Fatal("started without a prefix")
	}
}

func TestVaultResetDuringMove(t *testing.T) {
	e, admin, _, _ := newMoveEnv(t)
	// A reset needs a locked store (secret.key lost) that holds a secret.
	if err := e.srv.secrets.Put(t.Context(), storage.SecretS3AccessKey, secrets.NewValue(moveAccess)); err != nil {
		t.Fatal(err)
	}
	locked, err := secrets.Open(t.Context(), e.db, slog.New(slog.DiscardHandler), filepath.Join(t.TempDir(), "missing.key"))
	if err != nil || !locked.Locked() {
		t.Fatalf("a store without its key: %v", err)
	}
	e.srv.secrets = locked
	var st adminStorageResponse
	if err := json.Unmarshal(e.do(http.MethodGet, "/api/v1/admin/storage", nil, withCookie(admin)).Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	reset := func() {
		t.Helper()
		wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/vault/reset",
			map[string]any{"confirm": true, "fingerprint": st.Vault.Fingerprint}, withCookie(admin)), http.StatusConflict, "storage_move_running")
		if _, err := e.srv.ResetSecrets(t.Context(), "test"); !errors.Is(err, ErrStorageMoveRunning) {
			t.Errorf("ResetSecrets = %v", err)
		}
	}
	e.openMove("copying", "s3", "{}")
	reset()
	// Switched, with an old S3 storage whose keys the vault keeps.
	e.setMove(`state = 'switched', switched_at = 1`)
	e.exec(`INSERT INTO settings (key, value) VALUES (?, 's3')`, storage.SettingOldKind)
	reset()
}

func TestS3KeysDuringMove(t *testing.T) {
	e, admin, _, _ := newMoveEnv(t)
	e.exec(`INSERT OR REPLACE INTO settings (key, value) VALUES ('storage_backend', 's3')`)
	e.openMove("catching_up", "local", "{}")
	wantError(t, e.do(http.MethodPut, "/api/v1/admin/storage/s3/keys",
		map[string]any{"accessKey": moveAccess, "secretKey": moveSecret}, withCookie(admin)), http.StatusConflict, "storage_move_running")
	if err := e.srv.saveS3Keys(t.Context(), storage.S3Config{}, fixedKeys{}); !errors.Is(err, errStorageMoveRunning) {
		t.Errorf("saveS3Keys = %v", err)
	}
}

func TestBackupDuringMove(t *testing.T) {
	e, _, _, _ := newMoveEnv(t)
	e.openMove("freezing", "s3", "{}")
	if err := e.srv.startFolderBackup(false); !errors.Is(err, errStorageMoveRunning) {
		t.Errorf("folder backup = %v", err)
	}
	out := filepath.Join(t.TempDir(), "a.orrby")
	if _, _, err := e.srv.BackupToFile(t.Context(), out, "a long enough passphrase", nil); !errors.Is(err, ErrStorageMoveRunning) {
		t.Errorf("orrby backup = %v", err)
	}
	if e.srv.backups.running() != nil {
		t.Fatal("a backup holds the runner")
	}
	// Switched: the backups read the new storage.
	e.setMove(`state = 'switched', switched_at = 1`)
	if _, _, err := e.srv.BackupToFile(t.Context(), out, "a long enough passphrase", nil); errors.Is(err, ErrStorageMoveRunning) {
		t.Errorf("after the switch = %v", err)
	}
}

func TestMoveDuringBackup(t *testing.T) {
	e, admin, fm, _ := newMoveEnv(t)
	job, err := e.srv.backups.start(backupKindFolder, e.clock, e.srv.moveBlocksBackup)
	if err != nil {
		t.Fatal(err)
	}
	rec := e.do(http.MethodPost, "/api/v1/admin/storage/move/check", s3MoveBody("orrby/", true), withCookie(admin))
	if !strings.Contains(rec.Body.String(), `"refusal":"backup_running"`) {
		t.Errorf("check = %s", rec.Body.String())
	}
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/move", s3MoveBody("orrby/", true), withCookie(admin)), http.StatusConflict, "backup_running")
	e.srv.backups.finish(job)
	if fm.count("start") != 0 {
		t.Fatal("a move started during a backup")
	}
}

// R7, B3: a hundred backups and moves started together: never both.
func TestMoveAndBackupRace(t *testing.T) {
	e, _, fm, _ := newMoveEnv(t)
	ctx := t.Context()
	// An open move keeps a backup out, whatever the order.
	e.openMove("copying", "s3", "{}")
	if _, err := e.srv.backups.start(backupKindFolder, e.clock, e.srv.moveBlocksBackup); !errors.Is(err, errStorageMoveRunning) {
		t.Fatalf("backup during a move = %v", err)
	}
	e.setMove(`state = 'cancelled'`)
	mt := moveTarget{t: storagemove.Target{Kind: storage.KindS3, Endpoint: moveEndpoint, Bucket: "orrby-files", Prefix: "orrby/"},
		cfg: &storage.S3Config{Endpoint: moveEndpoint, Bucket: "orrby-files", Prefix: "orrby/"}}
	backups, moves := 0, 0
	for range 100 {
		var wg sync.WaitGroup
		var backupSawMove bool
		wg.Go(func() {
			job, err := e.srv.backups.start(backupKindFolder, e.clock, e.srv.moveBlocksBackup)
			if err != nil {
				return
			}
			backups++
			if _, ok, _ := e.srv.moveBeforeSwitch(ctx); ok {
				backupSawMove = true
			}
			e.srv.backups.finish(job)
		})
		wg.Go(func() {
			if _, _, err := e.srv.launchMove(ctx, 1, mt, moveProbe{reached: true, empty: true}, true); err == nil {
				moves++
			}
		})
		wg.Wait()
		if backupSawMove {
			t.Fatal("a backup ran while a move was open")
		}
		e.setMove(`state = 'cancelled'`)
	}
	if fm.overlap {
		t.Fatal("a move started while a backup ran")
	}
	t.Logf("%d backups, %d moves", backups, moves)
}

func TestOffsiteAgainstMoveTarget(t *testing.T) {
	e, _, _, _ := newMoveEnv(t)
	ctx := t.Context()
	id := func(prefix string) storage.S3Identity {
		return storage.S3Config{Endpoint: moveEndpoint, Bucket: "orrby-files", Prefix: prefix}.Identity()
	}
	e.openMove("copying", "s3", `{"endpoint":"`+moveEndpoint+`","bucket":"orrby-files","prefix":"orrby/"}`)
	for prefix, want := range map[string]bool{"orrby/copies/": true, "": true, "copies/": false} {
		if got, err := e.srv.offsiteOverlapsMoveTarget(ctx, id(prefix)); err != nil || got != want {
			t.Errorf("%q = %v %v, want %v", prefix, got, err, want)
		}
	}
	e.setMove(`state = 'switched', switched_at = 1`)
	if got, _ := e.srv.offsiteOverlapsMoveTarget(ctx, id("orrby/")); got {
		t.Error("after the switch, the storage's own rule judges")
	}
}

// R5: the journal names the kinds and the bucket, never the endpoint, the
// prefix nor a key.
func TestAuditStorageMoveNoSecret(t *testing.T) {
	e, admin, _, _ := newMoveEnv(t)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/move", s3MoveBody("orrby/secret-prefix/", true), withCookie(admin)), http.StatusAccepted)
	var details string
	if err := e.db.QueryRowContext(t.Context(), `SELECT details FROM audit_log WHERE action = 'storage.move_started'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"from":"local"`, `"to":"s3"`, `"toBucket":"orrby-files"`, `"objects":`, `"bytes":`} {
		if !strings.Contains(details, want) {
			t.Errorf("details %s lack %s", details, want)
		}
	}
	for _, never := range []string{"192.168.1.20", "secret-prefix", moveAccess, moveSecret} {
		if strings.Contains(details, never) {
			t.Errorf("details %s hold %s", details, never)
		}
	}
}

// A7: forgetting the old storage asks the password, in switched only.
func TestOldForgetRoute(t *testing.T) {
	e, admin, fm, _ := newMoveEnv(t)
	c := withCookie(admin)
	e.openMove("copying", "s3", "{}")
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/old/forget", map[string]any{"confirm": true}, c), http.StatusConflict, "move_bad_state")
	e.setMove(`state = 'switched', switched_at = 1`)
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/old/forget", map[string]any{}, c), http.StatusBadRequest, "invalid_request")
	if got := decodeMoveResp(t, e.do(http.MethodGet, "/api/v1/admin/storage/move", nil, c).Body.Bytes()); got.Old == nil || got.Old.KeptSince == "" {
		t.Fatalf("old = %+v", got.Old)
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/old/remind-later", map[string]any{}, c), http.StatusOK)
	e.staleBy()
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/admin/storage/old/forget", map[string]any{"confirm": true}, c), "password", false)
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/admin/storage/old/erase", map[string]any{"confirm": true}, c), "password", false)
	if fm.count("forget") != 0 {
		t.Fatal("forgotten without a confirmation")
	}
	fresh := withCookie(sessionCookieOf(t, e.login("admin", adminPassword, false)))
	rec := e.do(http.MethodPost, "/api/v1/admin/storage/old/forget", map[string]any{"confirm": true}, fresh)
	wantStatus(t, rec, http.StatusOK)
	if got := decodeMoveResp(t, rec.Body.Bytes()); got.Old != nil || got.Move == nil || got.Move.State != "old_forgotten" {
		t.Errorf("forget = %s", rec.Body.String())
	}
}

// A1, A7: the erase's refusals before the engine.
func TestEraseOldRefusals(t *testing.T) {
	e, admin, fm, _ := newMoveEnv(t)
	c := withCookie(admin)
	erase := func() *httptest.ResponseRecorder {
		return e.do(http.MethodPost, "/api/v1/admin/storage/old/erase", map[string]any{"confirm": true}, c)
	}
	e.openMove("copying", "s3", "{}")
	wantError(t, erase(), http.StatusConflict, "move_bad_state")
	// The old storage is local, and so is the current one.
	e.setMove(`state = 'switched', switched_at = 1`)
	wantError(t, erase(), http.StatusConflict, "old_is_current")
	e.setMove(`source_kind = 's3', source_json = '{"endpoint":"http://old.example","bucket":"b","prefix":"p/"}'`)
	cur, status := e.srv.blobs.Current()
	e.srv.blobs.Set(storage.Unavailable{State: storage.StateKeysMissing}, storage.Status{Kind: storage.KindLocal, State: storage.StateKeysMissing})
	wantError(t, erase(), http.StatusConflict, "storage_unavailable")
	e.srv.blobs.Set(cur, status)
	job, err := e.srv.backups.start(backupKindFolder, e.clock)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, erase(), http.StatusConflict, "backup_running")
	e.srv.backups.finish(job)
	fm.err = errOldUnreachable
	wantError(t, erase(), http.StatusConflict, "old_unreachable")
	if fm.count("erase") != 1 {
		t.Fatalf("the engine was asked %d times", fm.count("erase"))
	}
	wantStatus(t, erase(), http.StatusAccepted)
}

// A5: a target that is the old storage an earlier move erased may hold our
// own orphans; a foreign marker, or an object written after that move,
// still refuses it.
func TestTargetEmptyOwnOrphans(t *testing.T) {
	e, admin, _, s3dir := newMoveEnv(t)
	c := withCookie(admin)
	// The parent prefixes are other objects than the target's, as on a real
	// S3: the foreign marker below is the target's own, which parentMarked
	// does not read (TestMoveTargetInsideAnotherInstallation covers it).
	parents := t.TempDir()
	e.srv.newS3 = func(cfg storage.S3Config) (storage.Storage, error) {
		if strings.Trim(cfg.Prefix, "/") == "" {
			return storage.NewLocal(parents)
		}
		return storage.NewLocal(s3dir)
	}
	l, err := storage.NewLocal(s3dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := l.Put(ctx, "22222222-2222-4222-8222-222222222222", strings.NewReader("orphan")); err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO settings (key, value) VALUES (?, 'our-token')`, sweepTokenSetting)
	if err := writeSweepMarker(ctx, l, "our-token"); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour).Unix()
	e.exec(`INSERT INTO storage_move (state, source_kind, source_json, target_kind, started_at, updated_at, ended_at)
		VALUES ('old_deleted', 's3', ?, 'local', 1, 1, ?)`, `{"endpoint":"`+moveEndpoint+`/","bucket":"orrby-files","prefix":"/orrby"}`, later)
	check := func() storageMoveCheckJSON {
		t.Helper()
		var chk storageMoveCheckJSON
		if err := json.Unmarshal(e.do(http.MethodPost, "/api/v1/admin/storage/move/check", s3MoveBody("orrby/", true), c).Body.Bytes(), &chk); err != nil {
			t.Fatal(err)
		}
		return chk
	}
	if chk := check(); chk.Refusal != "" || chk.Orphans == nil || *chk.Orphans != 1 {
		t.Fatalf("own orphans = %+v", chk)
	}
	// Another database's marker.
	if err := writeSweepMarker(ctx, l, "their-token"); err != nil {
		t.Fatal(err)
	}
	if chk := check(); chk.Refusal != "target_not_empty" || chk.Orphans != nil {
		t.Errorf("foreign marker = %+v", chk)
	}
	if err := writeSweepMarker(ctx, l, "our-token"); err != nil {
		t.Fatal(err)
	}
	// An object written after the move ended.
	e.exec(`UPDATE storage_move SET ended_at = 1 WHERE state = 'old_deleted'`)
	if chk := check(); chk.Refusal != "target_not_empty" {
		t.Errorf("written after = %+v", chk)
	}
	// A target that is no erased old storage of ours: any object makes it
	// not empty, even one no row names, dated before anything (a service
	// whose clock is far behind). Called directly: the date alone would
	// not tell (REVSECU1100 F-3, mutation S10).
	e.exec(`DELETE FROM storage_move`)
	e.srv.newS3 = func(storage.S3Config) (storage.Storage, error) { return undatedLister{l}, nil }
	if err := l.Delete(ctx, sweepMarkerKey); err != nil {
		t.Fatal(err)
	}
	mt, fields := e.srv.validMoveTarget(ctx, moveTargetInput{Backend: storage.KindS3, S3: &s3Input{
		Endpoint: moveEndpoint, Region: "us-east-1", Bucket: "orrby-files", Prefix: "orrby/", PathStyle: true,
		AccessKey: moveAccess, SecretKey: moveSecret}})
	if len(fields) > 0 {
		t.Fatal(fields)
	}
	if p, err := e.srv.probeMoveTarget(ctx, mt); err != nil || !p.reached || p.empty || p.ownOld || p.orphans != 0 {
		t.Errorf("not our old storage = %+v, %v; want reached, not empty, no orphan", p, err)
	}
}

// undatedLister lists its objects with no date (the zero time): older than
// any move's end.
type undatedLister struct{ *storage.Local }

func (u undatedLister) List(ctx context.Context, fn func(storage.Listed) error) error {
	return u.Local.List(ctx, func(o storage.Listed) error {
		o.Info.ModTime = time.Time{}
		return fn(o)
	})
}

func TestRestoreFallbackLocal(t *testing.T) {
	re := newRestoreEnv(t)
	path := restoredDB(t, map[string]string{
		storage.SettingKind: storage.KindS3, storage.SettingS3Endpoint: "http://127.0.0.1:1", storage.SettingS3Bucket: "b",
		storage.SettingS3Region: "us-east-1", storage.SettingS3Prefix: "p/", storage.SettingS3PathStyle: "true"})
	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO secrets (name, value) VALUES ('s3.default.access_key', x'00')`); err != nil {
		t.Fatal(err)
	}
	if err := markRestoredDB(t.Context(), path, restorePrep{localFallback: true}); err != nil {
		t.Fatal(err)
	}
	var kind string
	var s3Settings, s3Secrets int
	if err := conn.QueryRowContext(t.Context(), `SELECT value FROM settings WHERE key = 'storage_backend'`).Scan(&kind); err != nil || kind != storage.KindLocal {
		t.Errorf("storage_backend = %q %v", kind, err)
	}
	_ = conn.QueryRowContext(t.Context(), `SELECT count(*) FROM settings WHERE key LIKE 'storage.s3.%'`).Scan(&s3Settings)
	_ = conn.QueryRowContext(t.Context(), `SELECT count(*) FROM secrets WHERE name LIKE 's3.default.%'`).Scan(&s3Secrets)
	if s3Settings != 0 || s3Secrets != 0 {
		t.Errorf("S3 left: %d settings, %d secrets", s3Settings, s3Secrets)
	}
	st, err := re.srv.openRestoredStorage(t.Context(), path, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.(ledgerStorage); !ok {
		t.Errorf("storage = %T, want the local one", st)
	}
}

func TestRestoreForgetsMove(t *testing.T) {
	path := restoredDB(t, map[string]string{storage.SettingOldKind: storage.KindLocal, storage.SettingOldS3Bucket: "b"})
	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	for _, q := range []string{
		// Ended moves of the backed-up server go too (C6 of the second real
		// test, 2026-12-13): a cancelled one kept its source's address.
		`INSERT INTO storage_move (state, source_kind, source_json, target_kind, started_at, updated_at, ended_at) VALUES ('cancelled', 's3', '{"endpoint":"http://192.0.2.1:9000","bucket":"theirs"}', 'local', 1, 1, 1)`,
		`INSERT INTO storage_move (state, source_kind, target_kind, started_at, updated_at, switched_at, ended_at) VALUES ('old_deleted', 'local', 's3', 1, 1, 1, 1)`,
		`INSERT INTO storage_move (state, source_kind, target_kind, started_at, updated_at, switched_at) VALUES ('switched', 'local', 's3', 1, 1, 1)`,
		`INSERT INTO storage_move_keys (move_id, object_key, size) VALUES (3, '33333333-3333-4333-8333-333333333333', 1)`,
		`INSERT INTO storage_move_problems (move_id, object_key, kind, found_at) VALUES (3, '33333333-3333-4333-8333-333333333334', 'source_missing', 1)`,
		// The keys of the old S3 and of the target (REVSECU1100 M-1): the
		// move is forgotten, so are they. The current S3's keys stay.
		`INSERT INTO secrets (name, value) VALUES ('s3.old.access_key', x'00'), ('s3.old.secret_key', x'00'), ('s3.target.access_key', x'00'), ('s3.target.secret_key', x'00'), ('s3.default.access_key', x'00')`,
	} {
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	if err := markRestoredDB(t.Context(), path, restorePrep{}); err != nil {
		t.Fatal(err)
	}
	var moves, keys, problems, old int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM storage_move`).Scan(&moves); err != nil || moves != 0 {
		t.Errorf("%d storage moves left, %v; want none", moves, err)
	}
	_ = conn.QueryRowContext(t.Context(), `SELECT count(*) FROM storage_move_keys`).Scan(&keys)
	_ = conn.QueryRowContext(t.Context(), `SELECT count(*) FROM storage_move_problems`).Scan(&problems)
	_ = conn.QueryRowContext(t.Context(), `SELECT count(*) FROM settings WHERE key LIKE 'storage.old.%'`).Scan(&old)
	if keys != 0 || problems != 0 || old != 0 {
		t.Errorf("left: %d keys, %d problems, %d settings", keys, problems, old)
	}
	var left []string
	rows, err := conn.QueryContext(t.Context(), `SELECT name FROM secrets WHERE name LIKE 's3.%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		left = append(left, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(left, ",") != "s3.default.access_key" {
		t.Errorf("S3 secrets left = %v, want only s3.default.access_key", left)
	}
}

// A2: an archive of 1.4.0 to 1.9.0 has no storage_move table: it restores,
// with and without the fallback.
func TestRestoreOldArchiveNoMoveTable(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		path := restoredDB(t, map[string]string{storage.SettingKind: storage.KindS3})
		conn, err := sql.Open("sqlite", "file:"+path)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{`DROP TABLE storage_move_problems`, `DROP TABLE storage_move_keys`,
			`DROP TRIGGER storage_move_closed_final`, `DROP TRIGGER storage_move_one_open`, `DROP TABLE storage_move`} {
			if _, err := conn.ExecContext(t.Context(), q); err != nil {
				t.Fatal(err)
			}
		}
		_ = conn.Close()
		if err := markRestoredDB(t.Context(), path, restorePrep{localFallback: fallback}); err != nil {
			t.Errorf("fallback %v: %v", fallback, err)
		}
	}
}
