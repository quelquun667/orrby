package filecryptmove

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // a fake ETag
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// fakeS3 is an S3 bucket in memory: a storage.Storage that writes in the
// form of the shared Crypt's WriteMode, and its RawObjects. Versioned, it
// keeps the versions a write replaces.
type fakeS3 struct {
	mu        sync.Mutex
	crypt     *storage.Crypt
	versioned bool
	seq       int
	objs      map[string]fobj
	old       map[string][]fobj // versions replaced (versioned only)
	temps     map[string]fobj

	// Faults, set by the tests (under mu or before the pass).
	getErr      func(key string, n int) error // GetRaw's n-th call for key (from 1)
	getHook     func(key string)              // after a GetRaw
	putTempHook func(ctx context.Context, key string)
	corruptTemp map[string]bool
	promoteErr  func(key string, n int) error
	promoteHook func(key string)
	probeErr    error
	denyVersion bool
	// tempVersionDenied counts the DeleteTemp with a version denyVersion
	// refused (under mu).
	tempVersionDenied int
	guards            *storage.BucketGuards // nil: enabled and deletable when versioned, else off
	guardsReads       atomic.Int64

	gets, promotes map[string]int
	probes         atomic.Int64
	putTempNow     map[string]int
	doublePut      atomic.Bool
	abortTemps     atomic.Int64
	staleAborts    atomic.Int64
	multipart      map[string]bool // unfinished multipart uploads of temporaries
}

type fobj struct {
	data []byte
	ver  string
}

func newFakeS3(c *storage.Crypt) *fakeS3 {
	return &fakeS3{crypt: c, objs: map[string]fobj{}, old: map[string][]fobj{}, temps: map[string]fobj{},
		corruptTemp: map[string]bool{}, gets: map[string]int{}, promotes: map[string]int{},
		putTempNow: map[string]int{}, multipart: map[string]bool{}}
}

func etag(b []byte) string { s := md5.Sum(b); return hex.EncodeToString(s[:]) } //nolint:gosec // a fake ETag

func (f *fakeS3) version() string {
	if !f.versioned {
		return ""
	}
	f.seq++
	return fmt.Sprintf("v%d", f.seq)
}

// set writes data as key's current version (under mu).
func (f *fakeS3) set(key string, data []byte) {
	if cur, ok := f.objs[key]; ok && f.versioned {
		f.old[key] = append(f.old[key], cur)
	}
	f.objs[key] = fobj{data: append([]byte(nil), data...), ver: f.version()}
}

func (f *fakeS3) Put(_ context.Context, key string, r io.Reader) (int64, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	plain := int64(len(data))
	if filecrypt.WriteMode(f.crypt.State()) == filecrypt.WriteEncrypt {
		s, err := filecrypt.NewSealer(f.crypt.Ring())
		if err != nil {
			return 0, err
		}
		if data, err = io.ReadAll(s.Reader(bytes.NewReader(data))); err != nil {
			return 0, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.set(key, data)
	return plain, nil
}

func (f *fakeS3) Open(_ context.Context, key string) (storage.Object, error) {
	return nil, errors.New("fake: Open is not used by the pass")
}

func (f *fakeS3) Stat(_ context.Context, key string) (storage.Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objs[key]
	if !ok {
		return storage.Info{}, storage.ErrNotFound
	}
	return storage.Info{Size: int64(len(o.data))}, nil
}

func (f *fakeS3) Delete(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if cur, ok := f.objs[key]; ok && f.versioned {
		f.old[key] = append(f.old[key], cur)
	}
	delete(f.objs, key)
	return nil
}

func (f *fakeS3) AbortStale(context.Context, time.Duration) (int, error) {
	f.staleAborts.Add(1)
	return 0, nil
}

func (f *fakeS3) RawObjects() storage.RawObjects { return f }

func (f *fakeS3) GetRaw(_ context.Context, key string) (storage.RawObject, error) {
	f.mu.Lock()
	f.gets[key]++
	n, get, hook := f.gets[key], f.getErr, f.getHook
	o, ok := f.objs[key]
	f.mu.Unlock()
	if get != nil {
		if err := get(key, n); err != nil {
			return storage.RawObject{}, err
		}
	}
	if hook != nil {
		hook(key)
	}
	if !ok {
		return storage.RawObject{}, storage.ErrNotFound
	}
	return storage.RawObject{Body: io.NopCloser(bytes.NewReader(o.data)), Size: int64(len(o.data)),
		ETag: etag(o.data), VersionID: o.ver}, nil
}

func (f *fakeS3) PutTemp(ctx context.Context, key string, r io.Reader, size int64) (string, error) {
	f.mu.Lock()
	f.putTempNow[key]++
	if f.putTempNow[key] > 1 {
		f.doublePut.Store(true)
	}
	hook := f.putTempHook
	f.multipart[key] = true
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.putTempNow[key]--
		f.mu.Unlock()
	}()
	if hook != nil {
		hook(ctx, key)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if int64(len(data)) != size {
		return "", fmt.Errorf("fake: %d bytes sent, %d announced", len(data), size)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.multipart, key)
	if f.corruptTemp[key] && len(data) > 0 {
		data[len(data)-1] ^= 1
	}
	t := fobj{data: data, ver: f.version()}
	f.temps[key] = t
	return t.ver, nil
}

func (f *fakeS3) OpenTemp(_ context.Context, key string) (io.ReadCloser, int64, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.temps[key]
	if !ok {
		return nil, 0, "", storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(t.data)), int64(len(t.data)), etag(t.data), nil
}

// PromoteTemp is pinned on ifMatch as S3's: "" is refused, another ETag
// than the temporary's now is ErrObjectChanged.
func (f *fakeS3) PromoteTemp(_ context.Context, key, ifMatch string) (int64, error) {
	if ifMatch == "" {
		return 0, errors.New("fake: a promotion without an ETag")
	}
	f.mu.Lock()
	f.promotes[key]++
	n, perr, hook := f.promotes[key], f.promoteErr, f.promoteHook
	f.mu.Unlock()
	if perr != nil {
		if err := perr(key, n); err != nil {
			return 0, err
		}
	}
	if hook != nil {
		hook(key)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.temps[key]
	if !ok || etag(t.data) != ifMatch {
		return 0, storage.ErrObjectChanged
	}
	f.set(key, t.data)
	return int64(len(t.data)), nil
}

// DeleteTemp refuses a version as AWS does without s3:DeleteObjectVersion
// (denyVersion).
func (f *fakeS3) DeleteTemp(_ context.Context, key, ver string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.denyVersion && ver != "" {
		f.tempVersionDenied++
		return errors.New("fake: AccessDenied (s3:DeleteObjectVersion)")
	}
	delete(f.temps, key)
	return nil
}

// ListCurrentTemps: the temporaries, with no version.
func (f *fakeS3) ListCurrentTemps(ctx context.Context) ([]storage.TempObject, error) {
	out, err := f.ListTemps(ctx)
	for i := range out {
		out[i].VersionID = ""
	}
	return out, err
}

func (f *fakeS3) BucketGuards(context.Context) storage.BucketGuards {
	f.guardsReads.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.guards != nil:
		return *f.guards
	case f.versioned:
		return storage.BucketGuards{Versioning: filecrypt.VersioningEnabled, ObjectLock: filecrypt.SettingOff,
			Replication: filecrypt.SettingOff, CanDeleteVersions: true}
	}
	return storage.BucketGuards{Versioning: filecrypt.VersioningOff, ObjectLock: filecrypt.SettingOff, Replication: filecrypt.SettingOff}
}

func (f *fakeS3) DeleteVersion(_ context.Context, key, ver string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.denyVersion {
		return errors.New("fake: AccessDenied")
	}
	if cur, ok := f.objs[key]; ok && cur.ver == ver {
		return errors.New("fake: the current version is never removed by the pass")
	}
	kept := f.old[key][:0]
	for _, o := range f.old[key] {
		if o.ver != ver {
			kept = append(kept, o)
		}
	}
	f.old[key] = kept
	return nil
}

func (f *fakeS3) ListTemps(context.Context) ([]storage.TempObject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.TempObject
	for k, t := range f.temps {
		out = append(out, storage.TempObject{Key: k, VersionID: t.ver})
	}
	return out, nil
}

func (f *fakeS3) AbortTemps(context.Context) error {
	f.abortTemps.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	clear(f.multipart)
	return nil
}

func (f *fakeS3) Probe(context.Context) error {
	f.probes.Add(1)
	return f.probeErr
}

// raw returns key's stored bytes, nil when absent.
func (f *fakeS3) raw(key string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objs[key]
	if !ok {
		return nil
	}
	return append([]byte(nil), o.data...)
}

// fakeHost is the server, on a real database and vault.
type fakeHost struct {
	sqlDB  *sql.DB
	q      *store.Queries
	holder *storage.Holder
	crypt  *storage.Crypt
	vault  *secrets.Store
	backup atomic.Bool
	clock  func() time.Time
	slots  chan struct{}

	mu     sync.Mutex
	events []audit.Event
	// lostAudits: the lines given an ended ctx (Audit).
	lostAudits []audit.Action
	// logw gets the engine's logs (nil: dropped).
	logw io.Writer
}

func (h *fakeHost) Queries() *store.Queries { return h.q }
func (h *fakeHost) InTx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := h.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(h.q.WithTx(tx)); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
func (h *fakeHost) Holder() *storage.Holder { return h.holder }
func (h *fakeHost) Crypt() *storage.Crypt   { return h.crypt }
func (h *fakeHost) BackupRunning() bool     { return h.backup.Load() }
func (h *fakeHost) Audit(ctx context.Context, ev audit.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, ev)
	if ctx.Err() != nil {
		// The server's Audit writes in its own transaction: on an ended
		// ctx, the line is lost.
		h.lostAudits = append(h.lostAudits, ev.Action)
	}
}
func (h *fakeHost) Logger() *slog.Logger {
	if h.logw != nil {
		return slog.New(slog.NewTextHandler(h.logw, nil))
	}
	return slog.New(slog.DiscardHandler)
}
func (h *fakeHost) Vault() *secrets.Store { return h.vault }
func (h *fakeHost) HeavySlot(ctx context.Context) (func(), error) {
	select {
	case h.slots <- struct{}{}:
		var once sync.Once
		return func() { once.Do(func() { <-h.slots }) }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (h *fakeHost) Now() time.Time {
	if h.clock != nil {
		return h.clock()
	}
	return time.Now()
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

// env is one engine on its own database, vault and fake bucket.
type env struct {
	t     *testing.T
	ctx   context.Context
	h     *fakeHost
	s3    *fakeS3
	e     *Engine
	keyID string
	sums  map[string]string // key -> the sum the database knows ("" none)
	plain map[string][]byte // key -> its bytes in the clear
}

func testTuning() Tuning {
	t := DefaultTuning()
	t.Backoff = nil
	for range DefaultTuning().Backoff {
		t.Backoff = append(t.Backoff, time.Millisecond)
	}
	t.BackupPoll = 2 * time.Millisecond
	t.ProgressEvery = 0
	t.FreezeWait = 2 * time.Second
	t.StartFreezeWait = 2 * time.Second
	t.FinishFreezeRetry = 5 * time.Millisecond
	t.LoopIdle = 20 * time.Millisecond
	t.PassMaxBytesPerSecond = 0
	return t
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	dsn := "file:" + filepath.Join(dir, "orrby.db") + "?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(0)"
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
	c := storage.NewCrypt()
	s3 := newFakeS3(c)
	h := &fakeHost{sqlDB: sqlDB, q: store.New(sqlDB), crypt: c, vault: vault, slots: make(chan struct{}, 1),
		holder: storage.NewHolder(s3, storage.Status{Kind: storage.KindS3, State: storage.StateReady})}
	v := &env{t: t, ctx: ctx, h: h, s3: s3, sums: map[string]string{}, plain: map[string][]byte{}}
	// A files key made and its recovery key given out, as the route does.
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	v.keyID = filecrypt.KeyID(key)
	if err := vault.Put(ctx, "files.key."+v.keyID, secrets.NewValue(base64.StdEncoding.EncodeToString(key))); err != nil {
		t.Fatal(err)
	}
	if _, err := h.q.SetFilesCryptKey(ctx, store.SetFilesCryptKeyParams{KeyID: v.keyID, Now: 1}); err != nil {
		t.Fatal(err)
	}
	if err := h.q.SetFilesCryptRecoveryShown(ctx, 1); err != nil {
		t.Fatal(err)
	}
	v.load()
	v.e = New(h, testTuning())
	return v
}

// load is Crypt.Load, as the server does at boot.
func (v *env) load() {
	v.t.Helper()
	if err := v.h.crypt.Load(v.ctx, v.h.q, v.h.vault); err != nil {
		v.t.Fatal(err)
	}
}

func (v *env) exec(query string, args ...any) {
	v.t.Helper()
	if _, err := v.h.sqlDB.ExecContext(v.ctx, query, args...); err != nil {
		v.t.Fatalf("%s: %v", query, err)
	}
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

var nodeSeq atomic.Int64

// node names key in nodes (with the sum of plain when withSum) and writes
// stored as its object (nil: no object).
func (v *env) node(key string, plain, stored []byte, withSum bool) {
	v.t.Helper()
	var sha any
	if withSum {
		sha = sum(plain)
		v.sums[key] = sum(plain)
	}
	v.plain[key] = plain
	n := nodeSeq.Add(1)
	v.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key, sha256) VALUES (?, 1, ?, 0, ?, ?, ?)`,
		fmt.Sprintf("node-%d", n), fmt.Sprintf("name-%d", n), len(plain), key, sha)
	if stored != nil {
		v.s3.mu.Lock()
		v.s3.set(key, stored)
		v.s3.mu.Unlock()
	}
}

// file adds a file in the clear, its sum known.
func (v *env) file(key string, size int) []byte {
	b := randBytes(size)
	v.node(key, b, b, true)
	return b
}

// sealed seals plain with the env's ring.
func (v *env) sealed(plain []byte) []byte {
	v.t.Helper()
	s, err := filecrypt.NewSealer(v.h.crypt.Ring())
	if err != nil {
		v.t.Fatal(err)
	}
	b, err := io.ReadAll(s.Reader(bytes.NewReader(plain)))
	if err != nil {
		v.t.Fatal(err)
	}
	return b
}

// row is files_crypt.
func (v *env) row() store.FilesCrypt {
	v.t.Helper()
	r, err := v.h.q.GetFilesCrypt(v.ctx)
	if err != nil {
		v.t.Fatal(err)
	}
	return r
}

func (v *env) count(query string, args ...any) int64 {
	v.t.Helper()
	var n int64
	if err := v.h.sqlDB.QueryRowContext(v.ctx, query, args...).Scan(&n); err != nil {
		v.t.Fatal(err)
	}
	return n
}

// problems: key -> kind, for the current pass.
func (v *env) problems() map[string]string {
	v.t.Helper()
	rows, err := v.h.sqlDB.QueryContext(v.ctx, `SELECT object_key, kind FROM files_crypt_problems WHERE pass_id = (SELECT pass_id FROM files_crypt)`)
	if err != nil {
		v.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var k, kind string
		if err := rows.Scan(&k, &kind); err != nil {
			v.t.Fatal(err)
		}
		out[k] = kind
	}
	return out
}

// limit is a test's longest wait, longer under the race detector.
func limit() time.Duration {
	if raceEnabled {
		return 60 * time.Second
	}
	return 20 * time.Second
}

// run runs the loop until done holds for the row, then stops it.
func (v *env) run(done func(r store.FilesCrypt) bool) store.FilesCrypt {
	v.t.Helper()
	ctx, cancel := context.WithCancel(v.ctx)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		v.e.Run(ctx)
	}()
	defer func() {
		cancel()
		<-finished
		_ = v.e.waitObjects(v.ctx)
	}()
	deadline := time.Now().Add(limit())
	for {
		r := v.row()
		if done(r) {
			return r
		}
		if time.Now().After(deadline) {
			v.t.Fatalf("the pass did not get there: %+v, problems %v", r, v.problems())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func settled(r store.FilesCrypt) bool {
	return r.Paused != 0 || r.State == "on" || r.State == "off"
}

func in(state string) func(store.FilesCrypt) bool {
	return func(r store.FilesCrypt) bool { return r.State == state && r.Paused == 0 }
}

func pausedFor(reason string) func(store.FilesCrypt) bool {
	return func(r store.FilesCrypt) bool { return r.Paused != 0 && r.PauseReason == reason }
}

// plainOf reads key's object as a person would in state on/mixed: an
// object of ours decrypted, else as it is.
func (v *env) plainOf(key string) []byte {
	v.t.Helper()
	b := v.s3.raw(key)
	if b == nil {
		return nil
	}
	k := filecrypt.Classify(b[:min(len(b), filecrypt.FirstWindow)], int64(len(b)), v.h.crypt.Ring())
	if k.Class != filecrypt.Ours {
		return b
	}
	first := b[:min(len(b), filecrypt.FirstWindow)]
	r, err := filecrypt.Open(v.ctx, first, int64(len(b)), func(_ context.Context, off int64) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(b[off:])), nil
	}, v.h.crypt.Ring())
	if err != nil {
		v.t.Fatalf("open %s: %v", key, err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		v.t.Fatalf("read %s: %v", key, err)
	}
	return out
}

// classOf is the class of key's stored object.
func (v *env) classOf(key string) filecrypt.Kind {
	b := v.s3.raw(key)
	return filecrypt.Classify(b[:min(len(b), filecrypt.FirstWindow)], int64(len(b)), v.h.crypt.Ring())
}

// checkAll: every object reads back as its plain, and is in form want.
func (v *env) checkAll(want filecrypt.Class) {
	v.t.Helper()
	keys := make([]string, 0, len(v.plain))
	for k := range v.plain {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v.s3.raw(k) == nil {
			continue
		}
		if got := v.plainOf(k); !bytes.Equal(got, v.plain[k]) {
			v.t.Errorf("%s: %d bytes read back, not its %d bytes", k, len(got), len(v.plain[k]))
		}
		if c := v.classOf(k).Class; c != want {
			v.t.Errorf("%s: class %v, want %v", k, c, want)
		}
	}
	if len(v.s3.temps) != 0 || len(v.s3.multipart) != 0 {
		v.t.Errorf("temporaries left: %d, uploads %d", len(v.s3.temps), len(v.s3.multipart))
	}
	if n := v.count(`SELECT COUNT(*) FROM files_crypt_inflight`); n != 0 {
		v.t.Errorf("%d promotions left in files_crypt_inflight", n)
	}
}
