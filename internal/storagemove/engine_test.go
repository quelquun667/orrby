package storagemove

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestMoveLocalToLocalDirs: every kind of key goes, once, with its bytes;
// mthumbs/ stays; the settings name the new storage and the old one.
func TestMoveLocalToLocalDirs(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.e.t.lotObjects = 100
	want := map[string][]byte{}
	add := func(key string, data []byte) {
		v.put(v.h.holder, key, data)
		want[key] = data
	}
	for i := range 600 {
		data := randBytes(16 + i%50)
		k := v.node(data, i%2 == 0)
		want[k] = data
		if i < 50 {
			v.exec(`INSERT INTO node_events (node_id, space_id, type, object_key, size) VALUES ('n', 1, 'update', ?, ?)`, k, len(data))
		}
	}
	for range 100 {
		k := "thumbs/" + uuid.NewString()
		add(k, randBytes(40))
		v.exec(`INSERT INTO thumbnails (node_id, size, object_key) VALUES (?, 256, ?)`, uuid.NewString(), k)
	}
	v.exec(`INSERT INTO thumbnails (node_id, size, object_key) VALUES ('m', 256, ?)`, "mthumbs/"+uuid.NewString())
	for range 50 {
		k := uuid.NewString()
		data := randBytes(30)
		add(k, data)
		v.exec(`INSERT INTO node_events (node_id, space_id, type, object_key, size) VALUES ('n', 1, 'update', ?, NULL)`, k)
	}
	for range 100 {
		k := uuid.NewString()
		data := randBytes(33)
		add(k, data)
		v.exec(`INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at) VALUES (?, 'n', 1, ?, 0)`, k, len(data))
	}
	for range 100 {
		k := uuid.NewString()
		data := randBytes(21)
		add(k, data)
		v.exec(`INSERT INTO addon_blobs (addon_id, key, owner_id, object_key, size, sha256, created_at) VALUES ('notes', ?, 1, ?, ?, ?, 0)`,
			uuid.NewString(), k, len(data), sum(data))
	}
	for range 50 {
		k := uuid.NewString()
		add(k, randBytes(12))
		v.exec(`INSERT INTO pending_blob_deletes (object_key, since) VALUES (?, 0)`, k)
	}
	if len(want) != 1000 {
		t.Fatalf("%d objects, want 1000", len(want))
	}
	m := v.start()
	v.run(in(Switched))
	dst := v.target()
	for k, data := range want {
		if got := v.read(dst, k); !bytes.Equal(got, data) {
			t.Fatalf("%s: %d bytes on the target, want %d", k, len(got), len(data))
		}
	}
	if n := v.moveKeys(m.ID); n != 1000 {
		t.Fatalf("storage_move_keys holds %d keys, want 1000", n)
	}
	if got := v.listKeys(dst); len(got) != 1000 {
		t.Fatalf("the target holds %d objects, want 1000", len(got))
	}
	if cur, st := v.h.holder.Current(); st.Kind != storage.KindLocal || cur == storage.Storage(v.src) {
		t.Fatalf("the Holder still serves the source")
	}
	if k, _ := v.get(storage.SettingOldKind); k != storage.KindLocal {
		t.Fatalf("storage.old.kind = %q", k)
	}
	if got := v.listKeys(v.src); len(got) != 1000 {
		t.Fatalf("the old storage lost objects: %d", len(got))
	}
	if p := v.move().ProblemsCount; p != 0 {
		t.Fatalf("%d problems", p)
	}
}

// TestMoveCatchUp: objects added during the copy are copied by the catch-up.
func TestMoveCatchUp(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.e.t.lotObjects = 20
	var keys []string
	for range 100 {
		keys = append(keys, v.node(randBytes(20), true))
	}
	var once sync.Once
	added := make(chan []string, 1)
	v.e.hooks.betweenLots = func() {
		once.Do(func() {
			var more []string
			for range 50 {
				more = append(more, v.node(randBytes(20), true))
			}
			added <- more
		})
	}
	v.start()
	v.run(in(Switched))
	keys = append(keys, <-added...)
	dst := v.target()
	for _, k := range keys {
		if v.read(dst, k) == nil {
			t.Fatalf("%s is not on the target", k)
		}
	}
}

// TestMoveFreezeWritesWait: a write that begins during the freeze waits,
// then goes to the target.
func TestMoveFreezeWritesWait(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.node(randBytes(10), true)
	key := uuid.NewString()
	var once sync.Once
	done := make(chan string, 1)
	// Announced before the freeze, as beginStoring does before the write.
	v.e.hooks.beforeFreeze = func() {
		v.exec(`INSERT OR IGNORE INTO upload_intents (object_key, upload_id, since) VALUES (?, 'u', 0)`, key)
	}
	v.e.hooks.lastPassQuery = func(string) error {
		once.Do(func() {
			go func() {
				st, release, err := v.h.holder.BeginWrite(context.Background())
				if err != nil {
					done <- err.Error()
					return
				}
				state := v.move().State
				_, err = st.Put(context.Background(), key, bytes.NewReader([]byte("written")))
				release()
				if err != nil {
					done <- err.Error()
					return
				}
				done <- state
			}()
		})
		return nil
	}
	v.start()
	v.run(in(Switched))
	if state := <-done; state != string(Switched) {
		t.Fatalf("the write began in state %q, want after the switch", state)
	}
	if v.read(v.target(), key) == nil || v.read(v.src, key) != nil {
		t.Fatal("the write that waited did not go to the target")
	}
}

// TestMoveAnnouncedKey: a key announced and written before the freeze,
// named after the switch, is on the target; the first freeze switches.
func TestMoveAnnouncedKey(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.node(randBytes(10), true)
	key := uuid.NewString()
	var once sync.Once
	v.e.hooks.beforeFreeze = func() {
		once.Do(func() {
			v.exec(`INSERT INTO upload_intents (object_key, upload_id, since) VALUES (?, 'u', 0)`, key)
			st, release, err := v.h.holder.BeginWrite(context.Background())
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = st.Put(context.Background(), key, bytes.NewReader([]byte("announced")))
			release()
		})
	}
	v.start()
	m := v.run(in(Switched))
	v.exec(`DELETE FROM upload_intents WHERE object_key = ?`, key)
	v.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key) VALUES (?, 1, 'late', 0, 9, ?)`, uuid.NewString(), key)
	if string(v.read(v.target(), key)) != "announced" {
		t.Fatal("the announced key is not on the target")
	}
	if n := v.e.freezes.Load(); n != 1 || m.FreezeTries != 0 {
		t.Fatalf("%d freezes, %d given up: want the first to switch", n, m.FreezeTries)
	}
}

// TestMoveFreezeTimeout: a write that never ends makes each freeze give up;
// at 10, paused freeze_timeout.
func TestMoveFreezeTimeout(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.e.t.freezeWait = 10 * time.Millisecond
	v.node(randBytes(10), true)
	_, release, err := v.h.holder.BeginWrite(v.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	v.start()
	m := v.run(in(Paused))
	if m.Reason != "freeze_timeout" || m.FreezeTries != 10 {
		t.Fatalf("paused %q after %d freezes, want freeze_timeout after 10", m.Reason, m.FreezeTries)
	}
	if cur, _ := v.h.holder.Current(); cur != storage.Storage(v.src) {
		t.Fatal("the source is no longer in use")
	}
}

// freezingRow opens a move between the two kinds and puts it in freezing,
// as the switch finds it.
func freezingRow(t *testing.T, v *env, src, dst Location) store.StorageMove {
	t.Helper()
	id, err := v.h.q.InsertStorageMove(v.ctx, store.InsertStorageMoveParams{
		SourceKind: src.Kind, SourceJson: src.JSON(), TargetKind: dst.Kind, TargetJson: dst.JSON(), StartedAt: 1, UpdatedAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	v.exec(`UPDATE storage_move SET state = 'freezing' WHERE id = ?`, id)
	return v.move()
}

// TestMoveSwitchTx: the settings and secrets of the three ways, and an
// error before the commit that leaves everything as it was.
func TestMoveSwitchTx(t *testing.T) {
	srcS3 := Location{Kind: storage.KindS3, Endpoint: "http://127.0.0.1:9", Region: "r1", Bucket: "moteur1100-src", Prefix: "a/", PathStyle: true}
	dstS3 := Location{Kind: storage.KindS3, Endpoint: "http://127.0.0.1:9", Region: "r2", Bucket: "moteur1100-dst", Prefix: "b/"}
	local := Location{Kind: storage.KindLocal}
	setS3 := func(v *env, l Location) {
		v.setting(storage.SettingKind, storage.KindS3)
		for i, val := range []string{l.Endpoint, l.Region, l.Bucket, l.Prefix, "true"} {
			v.setting(currentS3Settings[i], val)
		}
		v.putSecret(storage.SecretS3AccessKey, "old-access")
		v.putSecret(storage.SecretS3SecretKey, "old-secret")
	}
	for _, tc := range []struct {
		name     string
		src, dst Location
		fail     bool
	}{
		{"local to s3", local, dstS3, false},
		{"s3 to local", srcS3, local, false},
		{"s3 to s3", srcS3, dstS3, false},
		{"error before commit", srcS3, dstS3, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newEnv(t, nil, storage.Status{})
			if tc.src.Kind == storage.KindS3 {
				setS3(v, tc.src)
			} else {
				v.setting(storage.SettingKind, storage.KindLocal)
			}
			if tc.dst.Kind == storage.KindS3 {
				v.putSecret(storage.SecretS3TargetAccessKey, "new-access")
				v.putSecret(storage.SecretS3TargetSecretKey, "new-secret")
			}
			m := freezingRow(t, v, tc.src, tc.dst)
			if tc.fail {
				v.e.hooks.beforeCommit = func(*sql.Tx) error { return errors.New("injected") }
			}
			r := &run{move: m.ID, target: v.target(), absent: map[string]bool{}, verifyBad: map[string]int{}}
			before, _ := v.h.holder.Current()
			out := v.e.switchTx(v.ctx, r, m, func() {}, fenceName(m.ID))
			if tc.fail {
				after, _ := v.h.holder.Current()
				if out != switchFailed || after != before || v.move().State != string(Freezing) {
					t.Fatalf("outcome %d, state %q: the error before the commit changed something", out, v.move().State)
				}
				if b, _ := v.get(storage.SettingS3Bucket); b != tc.src.Bucket {
					t.Fatalf("bucket %q after a rollback", b)
				}
				if _, ok := v.get(storage.SettingOldKind); ok {
					t.Fatal("storage.old.kind written by a rollback")
				}
				if s, _ := v.secret(storage.SecretS3AccessKey); s != "old-access" {
					t.Fatal("the current keys changed by a rollback")
				}
				if _, ok := v.secret(storage.SecretS3TargetAccessKey); !ok {
					t.Fatal("the target's keys gone by a rollback")
				}
				return
			}
			if out != switchDone || v.move().State != string(Switched) {
				t.Fatalf("outcome %d, state %q", out, v.move().State)
			}
			if k, _ := v.get(storage.SettingKind); k != tc.dst.Kind {
				t.Fatalf("storage_backend = %q, want %q", k, tc.dst.Kind)
			}
			if k, _ := v.get(storage.SettingOldKind); k != tc.src.Kind {
				t.Fatalf("storage.old.kind = %q, want %q", k, tc.src.Kind)
			}
			if _, st := v.h.holder.Current(); st.Kind != tc.dst.Kind {
				t.Fatalf("the Holder serves %q", st.Kind)
			}
			if _, ok := v.secret(storage.SecretS3TargetAccessKey); ok {
				t.Fatal("s3.target.access_key kept after the switch")
			}
			if _, ok := v.secret(storage.SecretS3TargetSecretKey); ok {
				t.Fatal("s3.target.secret_key kept after the switch")
			}
			cur := [5]string{}
			for i, n := range currentS3Settings {
				cur[i], _ = v.get(n)
			}
			if tc.dst.Kind == storage.KindS3 {
				if cur != [5]string{dstS3.Endpoint, dstS3.Region, dstS3.Bucket, dstS3.Prefix, "false"} {
					t.Fatalf("storage.s3.* = %v", cur)
				}
				if s, _ := v.secret(storage.SecretS3AccessKey); s != "new-access" {
					t.Fatalf("s3.default.access_key = %q", s)
				}
			} else {
				for i, n := range currentS3Settings {
					if _, ok := v.get(n); ok {
						t.Fatalf("%s kept after a move to the local disk (%q)", n, cur[i])
					}
				}
				if _, ok := v.secret(storage.SecretS3AccessKey); ok {
					t.Fatal("s3.default.* kept after a move to the local disk")
				}
			}
			if tc.src.Kind == storage.KindS3 {
				old := [5]string{}
				for i, n := range oldS3Settings {
					old[i], _ = v.get(n)
				}
				if old != [5]string{srcS3.Endpoint, srcS3.Region, srcS3.Bucket, srcS3.Prefix, "true"} {
					t.Fatalf("storage.old.s3.* = %v", old)
				}
				if s, _ := v.secret(storage.SecretS3OldAccessKey); s != "old-access" {
					t.Fatalf("s3.old.access_key = %q", s)
				}
			} else if _, ok := v.get(storage.SettingOldS3Bucket); ok {
				t.Fatal("storage.old.s3.* written for a local source")
			}
		})
	}
}

// TestMoveRestartFreezing: a stop during the freeze: at start, catching_up,
// and the source is still the storage in use.
func TestMoveRestartFreezing(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.node(randBytes(10), true)
	m := v.start()
	v.exec(`UPDATE storage_move SET state = 'freezing' WHERE id = ?`, m.ID)
	v.e.restart(v.ctx)
	if s := v.move().State; s != string(CatchingUp) {
		t.Fatalf("state %q after a restart in freezing, want catching_up", s)
	}
	if k, ok := v.get(storage.SettingOldKind); ok {
		t.Fatalf("storage.old.kind = %q: the restart switched", k)
	}
	if cur, _ := v.h.holder.Current(); cur != storage.Storage(v.src) {
		t.Fatal("the source is no longer in use")
	}
}

// TestMoveCancel: the target keeps only what the move did not copy.
func TestMoveCancel(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.e.t.lotObjects = 10
	for range 60 {
		v.node(randBytes(20), true)
	}
	foreign := uuid.NewString()
	v.put(v.target(), foreign, []byte("put by hand"))
	v.putSecret(storage.SecretS3TargetAccessKey, "k")
	var once sync.Once
	v.e.hooks.betweenLots = func() {
		once.Do(func() {
			if _, err := v.e.Cancel(context.Background(), 1, "admin"); err != nil {
				t.Error(err)
			}
		})
	}
	m := v.start()
	v.run(in(Cancelled))
	if got := v.listKeys(v.target()); !slices.Equal(got, []string{foreign}) {
		t.Fatalf("the target holds %v, want only the object put by hand", got)
	}
	if _, ok := v.secret(storage.SecretS3TargetAccessKey); ok {
		t.Fatal("s3.target.* kept after the cancel")
	}
	if n := v.moveKeys(m.ID); n != 0 {
		t.Fatalf("%d rows left in storage_move_keys", n)
	}
	if got := v.listKeys(v.src); len(got) != 60 {
		t.Fatalf("the source holds %d objects, want 60", len(got))
	}
	if !slices.Contains(v.h.actions(), audit.StorageMoveCancelled) {
		t.Fatal("no storage.move_cancelled in the journal")
	}
}

// TestMoveCleanup: a key copied, then deleted during the copy, is gone from
// both storages after the switch.
func TestMoveCleanup(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.e.t.lotObjects = 5
	for range 20 {
		v.node(randBytes(20), true)
	}
	var gone atomic.Value
	var once sync.Once
	v.e.hooks.betweenLots = func() {
		once.Do(func() {
			var key string
			if err := v.h.db.QueryRowContext(context.Background(), `SELECT object_key FROM storage_move_keys LIMIT 1`).Scan(&key); err != nil {
				t.Error(err)
				return
			}
			v.exec(`DELETE FROM nodes WHERE object_key = ?`, key)
			if err := v.h.QueueDeletes(context.Background(), []string{key}); err != nil {
				t.Error(err)
			}
			gone.Store(key)
		})
	}
	v.start()
	v.run(in(Switched))
	key, _ := gone.Load().(string)
	if key == "" {
		t.Fatal("the hook did not run")
	}
	if v.read(v.target(), key) != nil {
		t.Fatal("the key deleted during the copy is still on the target")
	}
	if v.read(v.src, key) != nil {
		t.Fatal("the key deleted during the copy is still on the source")
	}
}

// TestMoveProblems: a missing object and a different sum are listed; the
// move waits for the approval, then switches; the object is copied as is.
func TestMoveProblems(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	for i := range 10 {
		v.node(randBytes(20), i%2 == 0) // half without a sum: never a problem
	}
	missing := v.node(nil, false)
	v.exec(`UPDATE nodes SET size = 20 WHERE object_key = ?`, missing)
	odd := v.node(randBytes(20), true)
	v.exec(`UPDATE nodes SET sha256 = ? WHERE object_key = ?`, sum([]byte("other")), odd)
	v.start()
	m := v.run(in(AwaitingApproval))
	if m.ProblemsCount != 2 {
		t.Fatalf("%d problems, want 2", m.ProblemsCount)
	}
	rows, err := v.h.q.ListStorageMoveProblems(v.ctx, store.ListStorageMoveProblemsParams{MoveID: m.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, r := range rows {
		kinds[r.ObjectKey] = r.Kind
	}
	if kinds[missing] != "source_missing" || kinds[odd] != "source_mismatch" {
		t.Fatalf("problems %v", kinds)
	}
	if _, err := v.e.Approve(v.ctx, 1, 1); !errors.Is(err, ErrProblemsChanged) {
		t.Fatalf("approve of a stale count: %v", err)
	}
	if _, err := v.e.Approve(v.ctx, 1, 2); err != nil {
		t.Fatal(err)
	}
	m = v.run(in(Switched))
	if m.ProblemsAccepted != 2 || m.ProblemsCount != 2 {
		t.Fatalf("problems %d, accepted %d after the switch", m.ProblemsCount, m.ProblemsAccepted)
	}
	if v.read(v.target(), odd) == nil {
		t.Fatal("the object with a different sum was not copied as it is")
	}
}

// TestMoveTargetShort: a target that keeps a byte too few, three times:
// failed, naming the key.
func TestMoveTargetShort(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	key := v.node(randBytes(20), true)
	dst := v.target()
	v.e.hooks.target = wrapped{Storage: dst, put: func(ctx context.Context, k string, r io.Reader) (int64, error) {
		n, err := dst.Put(ctx, k, r)
		return n - 1, err
	}}
	v.start()
	m := v.run(in(Failed))
	if m.Reason != "target_mismatch" || m.ReasonKey != key {
		t.Fatalf("failed %q on %q, want target_mismatch on %s", m.Reason, m.ReasonKey, key)
	}
	if !slices.Contains(v.h.actions(), audit.StorageMoveFailed) {
		t.Fatal("no storage.move_failed in the journal")
	}
}

// TestMoveDiskFull: the free space falls under NeedSpace: paused no_space.
func TestMoveDiskFull(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.e.t.lotObjects = 5
	for range 20 {
		v.node(randBytes(20), true)
	}
	v.e.hooks.betweenLots = func() { v.h.free.Store(1 << 20) }
	v.start()
	m := v.run(in(Paused))
	if m.Reason != "no_space" {
		t.Fatalf("paused %q, want no_space", m.Reason)
	}
}

// switchedEnv is a local move done, its old storage the source folder.
func switchedEnv(t *testing.T, n int) (*env, store.StorageMove, []string) {
	t.Helper()
	v := newEnv(t, nil, storage.Status{})
	var keys []string
	for range n {
		keys = append(keys, v.node(randBytes(20), true))
	}
	v.start()
	m := v.run(in(Switched))
	v.e.hooks.old, v.e.hooks.oldRoot = v.src, filepath.Join(v.dir, "src")
	return v, m, keys
}

// eraseNow runs the erase as the loop does, in old_deleting.
func eraseNow(v *env, m store.StorageMove) store.StorageMove {
	v.exec(`UPDATE storage_move SET state = 'old_deleting' WHERE id = ?`, m.ID)
	v.e.eraseOld(v.ctx, v.move())
	return v.move()
}

// TestMoveEraseOld: the keys copied and the marker go, a foreign object and
// its folder stay; the same storage on both sides is refused.
func TestMoveEraseOld(t *testing.T) {
	v, m, keys := switchedEnv(t, 30)
	if _, err := v.e.EraseOld(v.ctx, 1); !errors.As(err, new(*RefusedError)) || err.(*RefusedError).Refusal != RefuseOldIsCurrent { //nolint:errorlint // checked by As
		t.Fatalf("erase of the storage in use: %v, want old_is_current", err)
	}
	// The foreign object was there before the switch (older than the
	// fence), and the marker is ours (D-1, D-7).
	foreign := keys[0][:2] + uuid.NewString()[2:]
	v.put(v.src, foreign, []byte("not ours"))
	touch(t, v, foreign, time.Now().Add(-time.Hour))
	v.setting("sweep.token", "token")
	v.put(v.src, MarkerKey, []byte("token"))
	m = eraseNow(v, m)
	if m.State != string(OldDeleted) || m.OldErasedKeys != 30 {
		t.Fatalf("state %q, %d erased", m.State, m.OldErasedKeys)
	}
	if got := v.listKeys(v.src); !slices.Equal(got, []string{foreign}) {
		t.Fatalf("the old storage holds %v, want only the foreign object", got)
	}
	if v.read(v.src, MarkerKey) != nil {
		t.Fatal("the old marker stayed")
	}
	subs, _ := os.ReadDir(filepath.Join(v.dir, "src", "objects"))
	if len(subs) != 1 || subs[0].Name() != foreign[:2] {
		t.Fatalf("folders left: %v", subs)
	}
	if _, ok := v.get(storage.SettingOldKind); ok {
		t.Fatal("storage.old.kind kept after the erase")
	}
	if got := v.listKeys(v.target()); len(got) != 30 {
		t.Fatalf("the current storage holds %d objects", len(got))
	}
}

// TestMoveMarker: the target gets the current token, the database keeps
// it; with no token, no marker.
func TestMoveMarker(t *testing.T) {
	for _, token := range []string{"tok-1", ""} {
		v := newEnv(t, nil, storage.Status{})
		v.node(randBytes(10), true)
		if token != "" {
			v.setting("sweep.token", token)
		}
		v.start()
		v.run(in(Switched))
		got := v.read(v.target(), MarkerKey)
		if string(got) != token || token == "" && got != nil {
			t.Fatalf("marker %q, want %q", got, token)
		}
		if db, _ := v.get("sweep.token"); db != token {
			t.Fatalf("sweep.token %q after the switch, want %q", db, token)
		}
	}
}

// TestMoveKeyChangesTableDuringLastPass: a key named between two queries of
// the last pass: the check in the transaction finds it, a pass more, then
// the switch with the key on the target (B1).
func TestMoveKeyChangesTableDuringLastPass(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.node(randBytes(10), true)
	key := uuid.NewString()
	var once sync.Once
	v.e.hooks.lastPassQuery = func(list string) error {
		if list == "nodes" {
			once.Do(func() {
				v.put(v.src, key, []byte("late"))
				v.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key) VALUES (?, 1, 'late', 0, 4, ?)`, uuid.NewString(), key)
			})
		}
		return nil
	}
	v.start()
	m := v.run(in(Switched))
	if string(v.read(v.target(), key)) != "late" {
		t.Fatal("the key named during the last pass is not on the target")
	}
	if n := v.e.freezes.Load(); n != 2 || m.FreezeTries != 0 {
		t.Fatalf("%d freezes, %d counted: want 2, the first miss not counted", n, m.FreezeTries)
	}
}

// TestMoveFreezeWithPreviewWaiting: one heavy slot, a preview holds it and
// writes during the freeze: the switch passes at the first freeze (B2).
func TestMoveFreezeWithPreviewWaiting(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.node(randBytes(10), true)
	key := "thumbs/" + uuid.NewString()
	var once sync.Once
	written := make(chan error, 1)
	v.e.hooks.beforeFreeze = func() {
		once.Do(func() {
			held := make(chan struct{})
			go func() {
				release, _ := v.h.HeavySlot(context.Background())
				close(held)
				time.Sleep(50 * time.Millisecond)
				v.exec(`INSERT INTO pending_blob_deletes (object_key, since) VALUES (?, 0)`, key)
				st, done, err := v.h.holder.BeginWrite(context.Background())
				if err == nil {
					_, err = st.Put(context.Background(), key, bytes.NewReader([]byte("thumb")))
					done()
				}
				v.exec(`INSERT INTO thumbnails (node_id, size, object_key) VALUES ('p', 256, ?)`, key)
				v.exec(`DELETE FROM pending_blob_deletes WHERE object_key = ?`, key)
				release()
				written <- err
			}()
			<-held
		})
	}
	// A key named during the last pass: the pass has a lot to copy while the
	// preview holds the slot and waits for the gate. A lot that asked for
	// the slot under the freeze would wait for the end of the last pass.
	late := uuid.NewString()
	var lateOnce sync.Once
	v.e.t.lastPass = 3 * time.Second
	v.e.hooks.lastPassQuery = func(list string) error {
		if list == "queued" {
			lateOnce.Do(func() {
				v.put(v.src, late, []byte("late"))
				v.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key) VALUES (?, 1, 'late', 0, 4, ?)`, uuid.NewString(), late)
			})
		}
		return nil
	}
	v.start()
	m := v.run(in(Switched))
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	if string(v.read(v.target(), late)) != "late" {
		t.Fatal("the key named during the last pass is not on the target")
	}
	if m.FreezeTries != 0 || v.e.freezes.Load() != 1 {
		t.Fatalf("%d freezes given up, %d tried: want the first to switch", m.FreezeTries, v.e.freezes.Load())
	}
	if v.read(v.target(), key) == nil {
		t.Fatal("the preview's thumbnail is not on the target")
	}
}

// TestMoveQueuedOutsideFreeze: 500 announced keys are copied by the passes
// before the freeze, which switches at once (A6).
func TestMoveQueuedOutsideFreeze(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	var keys []string
	for range 500 {
		k := uuid.NewString()
		v.put(v.src, k, randBytes(8))
		v.exec(`INSERT INTO pending_blob_deletes (object_key, since) VALUES (?, 0)`, k)
		keys = append(keys, k)
	}
	v.start()
	m := v.run(in(Switched))
	if n := v.e.frozenCopies.Load(); n != 0 {
		t.Fatalf("%d objects copied under the freeze, want 0", n)
	}
	if m.FreezeTries != 0 || v.e.freezes.Load() != 1 {
		t.Fatalf("%d freezes given up", m.FreezeTries)
	}
	for _, k := range keys {
		if v.read(v.target(), k) == nil {
			t.Fatalf("%s is not on the target", k)
		}
	}
}

// TestMoveManyProblems: 1200 objects missing at the source: one approval,
// the switch; no pass opens them again (A3).
func TestMoveManyProblems(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	for range 5 {
		v.node(randBytes(10), true)
	}
	tx, err := v.h.db.BeginTx(v.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 1200 {
		if _, err := tx.ExecContext(v.ctx, `INSERT INTO nodes (id, space_id, name, is_dir, size, object_key) VALUES (?, 1, ?, 0, 5, ?)`,
			uuid.NewString(), uuid.NewString(), uuid.NewString()); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	v.start()
	m := v.run(in(AwaitingApproval))
	if m.ProblemsCount != 1200 {
		t.Fatalf("%d problems, want 1200", m.ProblemsCount)
	}
	if _, err := v.e.Approve(v.ctx, 1, 1200); err != nil {
		t.Fatal(err)
	}
	m = v.run(in(Switched))
	if m.ProblemsCount != 1200 || m.ProblemsAccepted != 1200 {
		t.Fatalf("problems %d, accepted %d", m.ProblemsCount, m.ProblemsAccepted)
	}
}

// TestMoveDeletedDuringCopy: a key read by a Missing* query, then deleted
// from the database and the source before its copy: skipped, no problem.
func TestMoveDeletedDuringCopy(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.e.t.lotObjects = 1
	var keys []string
	for range 5 {
		keys = append(keys, v.node(randBytes(10), true))
	}
	sort.Strings(keys)
	var once sync.Once
	v.e.hooks.betweenLots = func() {
		once.Do(func() {
			v.exec(`DELETE FROM nodes WHERE object_key = ?`, keys[1])
			if err := v.src.Delete(context.Background(), keys[1]); err != nil {
				t.Error(err)
			}
		})
	}
	v.start()
	m := v.run(in(Switched, AwaitingApproval))
	if m.State != string(Switched) || m.ProblemsCount != 0 {
		t.Fatalf("state %q with %d problems, want switched with none", m.State, m.ProblemsCount)
	}
}

// gateOpen tells whether a write can begin now.
func gateOpen(v *env) bool {
	ctx, cancel := context.WithTimeout(v.ctx, 200*time.Millisecond)
	defer cancel()
	_, release, err := v.h.holder.BeginWrite(ctx)
	release()
	return err == nil
}

// TestMoveCancelWhileFrozen: a cancel during the freeze opens the gate,
// gives the heavy slot back, and the source stays (A11).
func TestMoveCancelWhileFrozen(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	for range 5 {
		v.node(randBytes(10), true)
	}
	var once sync.Once
	v.e.hooks.lastPassQuery = func(string) error {
		once.Do(func() {
			if _, err := v.e.Cancel(context.Background(), 1, "command"); err != nil {
				t.Error(err)
			}
		})
		return nil
	}
	v.start()
	v.run(in(Cancelled))
	if !gateOpen(v) {
		t.Fatal("the gate stayed frozen after the cancel")
	}
	release, err := v.h.HeavySlot(v.ctx)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if cur, _ := v.h.holder.Current(); cur != storage.Storage(v.src) {
		t.Fatal("the source is no longer in use")
	}
	if got := v.listKeys(v.target()); len(got) != 0 {
		t.Fatalf("the target holds %v after the cancel", got)
	}
}

// TestMoveCancelWaitsForCopies: a cancel during 4 slow copies: no object
// copied stays on the target (A10).
func TestMoveCancelWaitsForCopies(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	for range 12 {
		v.node(randBytes(10), true)
	}
	dst := v.target()
	started := make(chan struct{}, 16)
	v.e.hooks.target = wrapped{Storage: dst, put: func(ctx context.Context, k string, r io.Reader) (int64, error) {
		started <- struct{}{}
		time.Sleep(100 * time.Millisecond)
		return dst.Put(ctx, k, r)
	}}
	go func() {
		<-started
		_, _ = v.e.Cancel(context.Background(), 1, "admin")
	}()
	v.start()
	v.run(in(Cancelled))
	if got := v.listKeys(dst); len(got) != 0 {
		t.Fatalf("the target holds %d objects after the cancel", len(got))
	}
}

// TestMoveVaultLockedAtSwitch: the keys cannot be read at the switch:
// paused vault_locked, no freeze counted (A12).
func TestMoveVaultLockedAtSwitch(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.h.holder.Set(v.src, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	v.setting(storage.SettingKind, storage.KindS3)
	for i, val := range []string{"http://127.0.0.1:9", "", "moteur1100-src", "a/", "true"} {
		v.setting(currentS3Settings[i], val)
	}
	v.putSecret(storage.SecretS3AccessKey, "a")
	v.putSecret(storage.SecretS3SecretKey, "s")
	v.node(randBytes(10), true)
	locked, err := secrets.Open(v.ctx, v.h.db, nil, filepath.Join(v.dir, "other.key"))
	if err != nil || !locked.Locked() {
		t.Fatalf("a vault with another key is not locked: %v", err)
	}
	v.e.hooks.beforeFreeze = func() { v.h.vault.Store(locked) }
	v.start()
	m := v.run(in(Paused))
	if m.Reason != "vault_locked" || m.FreezeTries != 0 {
		t.Fatalf("paused %q after %d freezes, want vault_locked and none counted", m.Reason, m.FreezeTries)
	}
	if cur, _ := v.h.holder.Current(); cur != storage.Storage(v.src) || !gateOpen(v) {
		t.Fatal("the source is no longer in use, or the gate stayed frozen")
	}
}

// TestMoveLastPassDBError: a database error in the last pass gives the
// freeze up, never fails the move (B10).
func TestMoveLastPassDBError(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.node(randBytes(10), true)
	var once sync.Once
	v.e.hooks.lastPassQuery = func(string) error {
		var err error
		once.Do(func() { err = errors.New("SQLITE_BUSY: database is locked") })
		return err
	}
	v.start()
	m := v.run(in(Switched, Failed))
	if m.State != string(Switched) || m.FreezeTries != 1 {
		t.Fatalf("state %q after %d freezes given up, want switched after 1", m.State, m.FreezeTries)
	}
}

// TestMoveEraseOldCurrentMissing: a key named but missing from the current
// storage: back to switched, current_incomplete, nothing erased (A1).
func TestMoveEraseOldCurrentMissing(t *testing.T) {
	v, m, keys := switchedEnv(t, 10)
	if err := v.target().Delete(v.ctx, keys[3]); err != nil {
		t.Fatal(err)
	}
	m = eraseNow(v, m)
	if m.State != string(Switched) || m.Reason != "current_incomplete" || m.ReasonKey != keys[3] {
		t.Fatalf("state %q, reason %q on %q", m.State, m.Reason, m.ReasonKey)
	}
	if got := v.listKeys(v.src); len(got) != 10 {
		t.Fatalf("the old storage holds %d objects, want 10", len(got))
	}
}

// TestMoveEraseOldForeignWrite: an object of the old storage changed after
// the switch: old_in_use, nothing erased (A1).
func TestMoveEraseOldForeignWrite(t *testing.T) {
	v, m, keys := switchedEnv(t, 10)
	v.put(v.src, keys[2], []byte("written by another installation"))
	later := time.Now().Add(time.Hour)
	p := filepath.Join(v.dir, "src", "objects", keys[2][:2], keys[2])
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
	m = eraseNow(v, m)
	if m.State != string(Switched) || m.Reason != "old_in_use" {
		t.Fatalf("state %q, reason %q", m.State, m.Reason)
	}
	if got := v.listKeys(v.src); len(got) != 10 {
		t.Fatalf("the old storage holds %d objects, want 10", len(got))
	}
}

// TestMoveEraseOldUnreachable: an old S3 that does not answer: EraseOld
// refuses and the state stays; an erase cut: erase_failed; forget: the
// settings and keys go, nothing is erased (A7).
func TestMoveEraseOldUnreachable(t *testing.T) {
	v, m, keys := switchedEnv(t, 5)
	v.e.hooks.old = nil
	v.setting(storage.SettingOldKind, storage.KindS3)
	for i, val := range []string{"http://127.0.0.1:1", "", "moteur1100-gone", "p/", "true"} {
		v.setting(oldS3Settings[i], val)
	}
	v.putSecret(storage.SecretS3OldAccessKey, "a")
	v.putSecret(storage.SecretS3OldSecretKey, "s")
	if _, err := v.e.EraseOld(v.ctx, 1); !errors.Is(err, ErrOldUnreachable) {
		t.Fatalf("erase of an old storage that does not answer: %v", err)
	}
	if s := v.move().State; s != string(Switched) {
		t.Fatalf("state %q after the refusal", s)
	}
	m = eraseNow(v, m)
	if m.State != string(Switched) || m.Reason != "erase_failed" {
		t.Fatalf("state %q, reason %q after an erase cut", m.State, m.Reason)
	}
	if _, err := v.e.ForgetOld(v.ctx, 1); err != nil {
		t.Fatal(err)
	}
	if s := v.move().State; s != string(OldForgotten) {
		t.Fatalf("state %q after the forget", s)
	}
	for _, n := range append([]string{storage.SettingOldKind}, oldS3Settings[:]...) {
		if _, ok := v.get(n); ok {
			t.Fatalf("%s kept after the forget", n)
		}
	}
	if _, ok := v.secret(storage.SecretS3OldAccessKey); ok {
		t.Fatal("s3.old.* kept after the forget")
	}
	if got := v.listKeys(v.src); len(got) != len(keys) {
		t.Fatal("the forget erased something")
	}
	if !slices.Contains(v.h.actions(), audit.StorageOldForgotten) {
		t.Fatal("no storage.old_forgotten in the journal")
	}
	if got := v.h.forgotten(); got["reason"] != "erase_failed" {
		t.Fatalf("the journal line of the forget: %v; want the reason erase_failed (#125)", got)
	}
}

// TestMoveEraseCounterAfterRestart: an erase that starts again counts from
// 0: never more than the keys (A13).
func TestMoveEraseCounterAfterRestart(t *testing.T) {
	v, m, _ := switchedEnv(t, 12)
	if err := v.h.q.AddStorageMoveOldErased(v.ctx, store.AddStorageMoveOldErasedParams{OldErasedKeys: 7, UpdatedAt: 1, ID: m.ID}); err != nil {
		t.Fatal(err)
	}
	m = eraseNow(v, m)
	if m.State != string(OldDeleted) || m.OldErasedKeys != 12 {
		t.Fatalf("state %q, %d erased, want old_deleted and 12", m.State, m.OldErasedKeys)
	}
}

// TestMoveBigObjectLot: an object of 2 GiB is a lot by itself; the slot is
// given back after it (B11).
func TestMoveBigObjectLot(t *testing.T) {
	src := newMem()
	v := newEnv(t, src, storage.Status{Kind: storage.KindLocal, State: storage.StateReady})
	keys := []string{uuid.NewString(), uuid.NewString(), uuid.NewString()}
	sort.Strings(keys)
	sizes := []int64{100, 2 << 30, 100}
	for i, k := range keys {
		src.sizes[k] = sizes[i]
		v.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key) VALUES (?, 1, ?, 0, ?, ?)`, uuid.NewString(), k, sizes[i], k)
	}
	dst := newMem()
	var mu sync.Mutex
	byHold := map[int64][]string{}
	dst.onPut = func(k string) {
		mu.Lock()
		byHold[v.h.holds.Load()] = append(byHold[v.h.holds.Load()], k)
		mu.Unlock()
	}
	v.e.hooks.target = dst
	v.start()
	v.run(in(Switched))
	mu.Lock()
	defer mu.Unlock()
	for hold, ks := range byHold {
		if slices.Contains(ks, keys[1]) && len(ks) != 1 {
			t.Fatalf("slot %d copied %v: the 2 GiB object shares its lot", hold, ks)
		}
		if !slices.Contains(ks, keys[1]) && slices.Contains(ks, keys[0]) && slices.Contains(ks, keys[2]) {
			t.Fatalf("slot %d copied both small objects around the big one", hold)
		}
	}
	if dst.sizes[keys[1]] != 2<<30 {
		t.Fatalf("the big object has %d bytes on the target", dst.sizes[keys[1]])
	}
}
