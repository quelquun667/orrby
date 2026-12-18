package storagemove

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// fakeHost is the API's side for the tests: a real SQLite database migrated
// to the schema of 1.10.0, a real vault, a real Holder.
type fakeHost struct {
	db      *sql.DB
	q       *store.Queries
	holder  *storage.Holder
	vault   atomic.Pointer[secrets.Store]
	dataDir string
	slots   chan struct{}
	free    atomic.Int64
	holds   atomic.Int64 // heavy slots taken
	logger  *slog.Logger // nil: nothing logged
	mu      sync.Mutex
	events  []audit.Event
	factory *storage.Factory // nil: a factory in state off
}

func (h *fakeHost) DB() *sql.DB             { return h.db }
func (h *fakeHost) Queries() *store.Queries { return h.q }
func (h *fakeHost) Holder() *storage.Holder { return h.holder }
func (h *fakeHost) Vault() *secrets.Store   { return h.vault.Load() }
func (h *fakeHost) Logger() *slog.Logger {
	if h.logger != nil {
		return h.logger
	}
	return slog.New(slog.DiscardHandler)
}
func (h *fakeHost) Now() time.Time       { return time.Now() }
func (h *fakeHost) BackupRunning() bool  { return false }
func (h *fakeHost) ReservedBytes() int64 { return 0 }
func (h *fakeHost) DataDir() string      { return h.dataDir }
func (h *fakeHost) Factory() *storage.Factory {
	if h.factory == nil {
		return storage.NewFactory(storage.NewCrypt())
	}
	return h.factory
}
func (h *fakeHost) DiskFree(string) (uint64, error) { return uint64(h.free.Load()), nil } //nolint:gosec // positive
func (h *fakeHost) LockStorage() (unlock func())    { return func() {} }
func (h *fakeHost) Audit(_ context.Context, ev audit.Event) {
	h.mu.Lock()
	h.events = append(h.events, ev)
	h.mu.Unlock()
}

func (h *fakeHost) HeavySlot(ctx context.Context) (func(), error) {
	select {
	case h.slots <- struct{}{}:
		h.holds.Add(1)
		var once sync.Once
		return func() { once.Do(func() { <-h.slots }) }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (h *fakeHost) SweepToken(ctx context.Context) (string, error) {
	v, err := h.q.GetSetting(ctx, "sweep.token")
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (h *fakeHost) WriteSweepMarker(ctx context.Context, st storage.Storage, token string) error {
	_, err := st.Put(ctx, MarkerKey, strings.NewReader(token))
	return err
}

// QueueDeletes is queueBlobDeletes and deleteQueuedBlobsWithin, short:
// the key is queued, then deleted from the current storage unless a row
// names it again.
func (h *fakeHost) QueueDeletes(ctx context.Context, keys []string) error {
	for _, k := range keys {
		if _, err := h.db.ExecContext(ctx, `INSERT OR IGNORE INTO pending_blob_deletes (object_key, since) VALUES (?, 0)`, k); err != nil {
			return err
		}
	}
	for _, k := range keys {
		refs, err := h.q.BlobKeyRefs(ctx, sql.NullString{String: k, Valid: true})
		if err != nil {
			return err
		}
		if refs.InUse > 0 {
			continue
		}
		if err := h.holder.Delete(ctx, k); err != nil {
			return err
		}
		if _, err := h.db.ExecContext(ctx, `DELETE FROM pending_blob_deletes WHERE object_key = ?`, k); err != nil {
			return err
		}
	}
	return nil
}

// forgotten is the details of the last storage.old_forgotten line.
func (h *fakeHost) forgotten() map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := len(h.events) - 1; i >= 0; i-- {
		if h.events[i].Action == audit.StorageOldForgotten {
			return h.events[i].Details
		}
	}
	return nil
}

func (h *fakeHost) actions() []audit.Action {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]audit.Action, len(h.events))
	for i, ev := range h.events {
		out[i] = ev.Action
	}
	return out
}

// env is one engine on its own database and folders.
type env struct {
	t   *testing.T
	dir string
	h   *fakeHost
	e   *Engine
	src *storage.Local // the source folder (local tests)
	ctx context.Context
}

// newEnv: the source is a Local in dir/src, unless source is given; the
// local target is dir/data/files.
func newEnv(t *testing.T, source storage.Storage, status storage.Status) *env {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "orrby.db")
	// Foreign keys off: the rows that name keys need no space nor account.
	// The migrations turn them on in their connections: the database is
	// opened again after them.
	dsn := "file:" + path + "?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(0)"
	mig, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Migrate(ctx, mig, filepath.Join(dir, "backups"), slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	_ = mig.Close()
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	vault, err := secrets.Open(ctx, sqlDB, nil, filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	v := &env{t: t, dir: dir, ctx: ctx}
	if source == nil {
		v.src, err = storage.NewLocal(filepath.Join(dir, "src"))
		if err != nil {
			t.Fatal(err)
		}
		source, status = v.src, storage.Status{Kind: storage.KindLocal, State: storage.StateReady}
	}
	h := &fakeHost{db: sqlDB, q: store.New(sqlDB), holder: storage.NewHolder(source, status),
		dataDir: filepath.Join(dir, "data"), slots: make(chan struct{}, 1)}
	h.vault.Store(vault)
	h.free.Store(1 << 50)
	v.h = h
	v.e = New(h)
	v.e.t.backoff = []time.Duration{time.Millisecond, 2 * time.Millisecond, 4 * time.Millisecond}
	v.e.t.idleCatchUp = 5 * time.Millisecond
	v.e.t.loopIdle = 20 * time.Millisecond
	v.e.t.progressEvery = 0
	v.e.t.cancelRetry = 20 * time.Millisecond
	v.e.t.freezeWait = 5 * time.Second
	v.e.t.lastPass = 10 * time.Second
	v.e.t.fenceGap = 20 * time.Millisecond
	return v
}

func (v *env) target() *storage.Local {
	v.t.Helper()
	l, err := storage.NewLocal(filepath.Join(v.h.dataDir, "files"))
	if err != nil {
		v.t.Fatal(err)
	}
	return l
}

func (v *env) exec(query string, args ...any) {
	v.t.Helper()
	if _, err := v.h.db.ExecContext(v.ctx, query, args...); err != nil {
		v.t.Fatalf("%s: %v", query, err)
	}
}

func (v *env) setting(k, val string) {
	v.t.Helper()
	if err := v.h.q.SetSetting(v.ctx, store.SetSettingParams{Key: k, Value: val}); err != nil {
		v.t.Fatal(err)
	}
}

// get reads a setting; ok false when it is missing.
func (v *env) get(k string) (string, bool) {
	val, err := v.h.q.GetSetting(v.ctx, k)
	return val, err == nil
}

func (v *env) secret(name string) (string, bool) {
	val, err := v.h.Vault().Get(v.ctx, name)
	if err != nil {
		return "", false
	}
	return val.Reveal(), true
}

func (v *env) putSecret(name, val string) {
	v.t.Helper()
	if err := v.h.Vault().Put(v.ctx, name, secrets.NewValue(val)); err != nil {
		v.t.Fatal(err)
	}
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func (v *env) put(st storage.Storage, key string, data []byte) {
	v.t.Helper()
	if _, err := st.Put(v.ctx, key, strings.NewReader(string(data))); err != nil {
		v.t.Fatalf("put %s: %v", key, err)
	}
}

// node writes an object to the current storage and a file row naming it;
// withSum gives the row the object's sum.
func (v *env) node(data []byte, withSum bool) string {
	v.t.Helper()
	key := uuid.NewString()
	if data != nil {
		v.put(v.h.holder, key, data)
	}
	var sha any
	if withSum {
		sha = sum(data)
	}
	v.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key, sha256) VALUES (?, 1, ?, 0, ?, ?, ?)`,
		uuid.NewString(), uuid.NewString(), len(data), key, sha)
	return key
}

// read returns the bytes of key on st, nil when absent.
func (v *env) read(st storage.Storage, key string) []byte {
	v.t.Helper()
	obj, err := st.Open(v.ctx, key)
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	if err != nil {
		v.t.Fatalf("open %s: %v", key, err)
	}
	defer func() { _ = obj.Close() }()
	b, err := io.ReadAll(obj)
	if err != nil {
		v.t.Fatal(err)
	}
	return b
}

// listKeys lists st's keys, sorted.
func (v *env) listKeys(st storage.Lister) []string {
	v.t.Helper()
	var keys []string
	if err := st.List(v.ctx, func(o storage.Listed) error { keys = append(keys, o.Key); return nil }); err != nil {
		v.t.Fatal(err)
	}
	sort.Strings(keys)
	return keys
}

func (v *env) start() store.StorageMove {
	v.t.Helper()
	m, err := v.e.Start(v.ctx, 1, Target{Kind: storage.KindLocal}, nil)
	if err != nil {
		v.t.Fatal(err)
	}
	return m
}

func (v *env) move() store.StorageMove {
	v.t.Helper()
	m, err := v.h.q.GetLastStorageMove(v.ctx)
	if err != nil {
		v.t.Fatal(err)
	}
	return m
}

func (v *env) moveKeys(id int64) int64 {
	v.t.Helper()
	c, err := v.h.q.CountStorageMoveKeys(v.ctx, id)
	if err != nil {
		v.t.Fatal(err)
	}
	return c.Objects
}

// run runs the loop until until says so, and stops it.
func (v *env) run(until func(m store.StorageMove) bool) store.StorageMove {
	v.t.Helper()
	ctx, cancel := context.WithCancel(v.ctx)
	done := make(chan struct{})
	go func() { v.e.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	wait := 60 * time.Second
	if raceEnabled {
		wait *= 4
	}
	deadline := time.Now().Add(wait)
	for {
		m, err := v.h.q.GetLastStorageMove(context.Background())
		if err == nil && until(m) && (State(m.State) != Switched || v.e.isCleaned(m.ID)) {
			return m
		}
		if time.Now().After(deadline) {
			v.t.Fatalf("timed out: state %q, reason %q, tries %d", m.State, m.Reason, m.FreezeTries)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// isCleaned: the cleanup after the switch is over.
func (e *Engine) isCleaned(id int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cleaned[id]
}

func in(states ...State) func(store.StorageMove) bool {
	return func(m store.StorageMove) bool { return contains(states, State(m.State)) }
}

// memStorage keeps sizes only and serves zeros: for objects too big to
// write (the lot of 2 GiB). onPut sees each Put.
type memStorage struct {
	mu     sync.Mutex
	sizes  map[string]int64
	fences map[string]storage.Info
	onPut  func(key string)
}

func newMem() *memStorage { return &memStorage{sizes: map[string]int64{}} }

func (s *memStorage) Put(_ context.Context, key string, r io.Reader) (int64, error) {
	if s.onPut != nil {
		s.onPut(key)
	}
	n, err := io.Copy(io.Discard, r)
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	s.sizes[key] = n
	s.mu.Unlock()
	return n, nil
}

func (s *memStorage) Open(_ context.Context, key string) (storage.Object, error) {
	s.mu.Lock()
	n, ok := s.sizes[key]
	s.mu.Unlock()
	if !ok {
		return nil, storage.ErrNotFound
	}
	return &zeroObject{size: n}, nil
}

func (s *memStorage) Stat(_ context.Context, key string) (storage.Info, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.sizes[key]
	if !ok {
		return storage.Info{}, storage.ErrNotFound
	}
	return storage.Info{Size: n}, nil
}

func (s *memStorage) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	delete(s.sizes, key)
	s.mu.Unlock()
	return nil
}

// The fence of a memStorage is a name beside its keys, dated now.
func (s *memStorage) PutFence(_ context.Context, name string, body []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fences == nil {
		s.fences = map[string]storage.Info{}
	}
	s.fences[name] = storage.Info{Size: int64(len(body)), ModTime: time.Now()}
	return nil
}

func (s *memStorage) StatFence(_ context.Context, name string) (storage.Info, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	info, ok := s.fences[name]
	if !ok {
		return storage.Info{}, storage.ErrNotFound
	}
	return info, nil
}

func (s *memStorage) DeleteFence(_ context.Context, name string) error {
	s.mu.Lock()
	delete(s.fences, name)
	s.mu.Unlock()
	return nil
}

func (s *memStorage) List(_ context.Context, fn func(storage.Listed) error) error {
	s.mu.Lock()
	all := make([]storage.Listed, 0, len(s.sizes))
	for k, n := range s.sizes {
		all = append(all, storage.Listed{Key: k, Info: storage.Info{Size: n}})
	}
	s.mu.Unlock()
	for _, o := range all {
		if err := fn(o); err != nil {
			return err
		}
	}
	return nil
}

type zeroObject struct{ size, off int64 }

func (o *zeroObject) Info() storage.Info { return storage.Info{Size: o.size} }
func (o *zeroObject) Close() error       { return nil }
func (o *zeroObject) Read(p []byte) (int, error) {
	if o.off >= o.size {
		return 0, io.EOF
	}
	n := int(min(int64(len(p)), o.size-o.off))
	clear(p[:n])
	o.off += int64(n)
	return n, nil
}

func (o *zeroObject) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		off += o.off
	case io.SeekEnd:
		off += o.size
	}
	o.off = off
	return off, nil
}

// wrapped is a storage whose Put the test changes.
type wrapped struct {
	storage.Storage
	put func(ctx context.Context, key string, r io.Reader) (int64, error)
}

func (w wrapped) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	return w.put(ctx, key, r)
}

func (w wrapped) List(ctx context.Context, fn func(storage.Listed) error) error {
	return w.Storage.(storage.Lister).List(ctx, fn) //nolint:forcetypeassert // a Local
}
