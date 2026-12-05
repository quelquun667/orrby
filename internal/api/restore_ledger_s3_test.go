package api

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

var (
	ledgerBucketA = storage.S3Identity{Endpoint: "https://s3.example.test", Bucket: "files", Prefix: "orrby/"}
	ledgerBucketB = storage.S3Identity{Endpoint: "https://s3.example.test", Bucket: "other", Prefix: "orrby/"}
)

// bucketA is a "bucket" of identity ledgerBucketA: a local storage of the
// test (the ledger only sees an identity and a storage.Storage).
func (re *restoreEnv) bucketA() storage.Storage {
	re.t.Helper()
	st, err := storage.NewLocal(filepath.Join(re.data, "bucket-a"))
	if err != nil {
		re.t.Fatal(err)
	}
	return st
}

func there(t *testing.T, st storage.Storage, key string) bool {
	t.Helper()
	_, err := st.Stat(t.Context(), key)
	return err == nil
}

// nameInRunningDB makes the running database name key (history), as the
// orphan sweep reads it.
func (re *restoreEnv) nameInRunningDB(key string) {
	re.t.Helper()
	if _, err := re.db.ExecContext(re.t.Context(), `INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at)
		VALUES (?, 'n', 1, 1, 0)`, key); err != nil {
		re.t.Fatal(err)
	}
}

// writeThroughS3Ledger puts keys as a restore to bucket A does: Stat, then
// Put when missing or of another size.
func (re *restoreEnv) writeThroughS3Ledger(st storage.Storage, keys ...string) {
	re.t.Helper()
	l := newLedgerS3Storage(st, re.srv.restoreLedgerS3Path(), ledgerBucketA)
	for _, k := range keys {
		info, err := l.Stat(re.t.Context(), k)
		if err == nil && info.Size == int64(len("restored")) {
			continue
		}
		if _, err := l.Put(re.t.Context(), k, strings.NewReader("restored")); err != nil {
			re.t.Fatal(err)
		}
	}
}

func (re *restoreEnv) ledgerS3() (storage.S3Identity, []string, bool) {
	re.t.Helper()
	id, keys, found, err := readRestoreLedgerS3(re.srv.restoreLedgerS3Path())
	if err != nil {
		re.t.Fatal(err)
	}
	return id, keys, found
}

func (re *restoreEnv) captureLogs() *bytes.Buffer {
	var buf bytes.Buffer
	re.srv.logger = slog.New(slog.NewTextHandler(&buf, nil))
	return &buf
}

func leftLists(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, restoreLeftPrefix+"*.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestLedgerS3HeaderRoundTrip(t *testing.T) {
	line := ledgerS3Header(ledgerBucketA)
	if !strings.HasPrefix(line, "# s3 {") || strings.Contains(line, "\n") {
		t.Fatalf("header = %q", line)
	}
	if id, ok := parseLedgerS3Header(line); !ok || id != ledgerBucketA {
		t.Errorf("parse = %+v, %v", id, ok)
	}
	for _, bad := range []string{"", ledgerKeyX, "# s3 ", "# s3 {}", `# s3 {"endpoint":"e"}`,
		`# s3 {"endpoint":"e","bucket":"b","prefix":"p","secret":"x"}`, line + " trailing", "#s3 " + line[5:]} {
		if _, ok := parseLedgerS3Header(bad); ok {
			t.Errorf("%q is taken as a header", bad)
		}
	}
}

// The S3 ledger notes a key before its object, and only a key whose Stat
// said "not found": an object there with another size is written over, not
// noted; the sweep marker never is.
func TestLedgerS3NotesOnlyWhatItCreates(t *testing.T) {
	re := newRestoreEnv(t)
	st := re.bucketA()
	ctx := t.Context()
	if _, err := st.Put(ctx, ledgerKeyAlien, strings.NewReader("there before, another size")); err != nil {
		t.Fatal(err)
	}
	path := re.srv.restoreLedgerS3Path()
	l := newLedgerS3Storage(keyBeforeObjectS3{Storage: st, t: t, path: path}, path, ledgerBucketA)
	for _, k := range []string{ledgerKeyX, ledgerKeyAlien, sweepMarkerKey} {
		if _, err := l.Stat(ctx, k); err != nil && k == ledgerKeyAlien {
			t.Fatal(err)
		}
		if _, err := l.Put(ctx, k, strings.NewReader("restored")); err != nil {
			t.Fatal(err)
		}
	}
	// Put without a Stat first: not noted either.
	if _, err := l.Put(ctx, ledgerKeyBoth, strings.NewReader("restored")); err != nil {
		t.Fatal(err)
	}
	id, keys, found := re.ledgerS3()
	if !found || id != ledgerBucketA || !slices.Equal(keys, []string{ledgerKeyX}) {
		t.Errorf("ledger = %+v %v %v; want only %s", id, keys, found, ledgerKeyX)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("ledger mode = %v, %v", info, err)
	}
}

// keyBeforeObjectS3 checks, at each Put, that a noted key is already in the
// S3 ledger.
type keyBeforeObjectS3 struct {
	storage.Storage
	t    *testing.T
	path string
}

func (k keyBeforeObjectS3) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	if key == ledgerKeyX {
		_, keys, _, err := readRestoreLedgerS3(k.path)
		if err != nil || !slices.Contains(keys, key) {
			k.t.Errorf("object %s put before its key is in the ledger (%v, %v)", key, keys, err)
		}
	}
	return k.Storage.Put(ctx, key, r)
}

// Never removed (1): an object the database that cleans up names.
func TestLedgerS3NeverRemovesWhatTheDatabaseNames(t *testing.T) {
	re := newRestoreEnv(t)
	st := re.bucketA()
	re.writeThroughS3Ledger(st, ledgerKeyX, ledgerKeyBoth)
	re.nameInRunningDB(ledgerKeyBoth)
	re.srv.settleRestoreLedgerS3(t.Context(), st, ledgerBucketA, true, namedBy(re.srv.q))
	if !there(t, st, ledgerKeyBoth) {
		t.Error("the cleanup removed an object the running database names")
	}
	if there(t, st, ledgerKeyX) {
		t.Error("an object only the restore wrote stays")
	}
	if _, _, found := re.ledgerS3(); found {
		t.Error("the ledger stays")
	}
}

// Never removed (2): an object that was there before the try, even
// rewritten by it (another size).
func TestLedgerS3NeverRemovesWhatWasThereBefore(t *testing.T) {
	re := newRestoreEnv(t)
	st := re.bucketA()
	if _, err := st.Put(t.Context(), ledgerKeyAlien, strings.NewReader("an older server's object")); err != nil {
		t.Fatal(err)
	}
	re.writeThroughS3Ledger(st, ledgerKeyX, ledgerKeyAlien)
	re.srv.settleRestoreLedgerS3(t.Context(), st, ledgerBucketA, true, namedBy(re.srv.q))
	if !there(t, st, ledgerKeyAlien) {
		t.Error("the cleanup removed an object that was there before the try")
	}
	if there(t, st, ledgerKeyX) {
		t.Error("an object the try created stays")
	}
}

// Never removed (3): an object of another bucket. The ledger becomes a list
// left, with its WARN, and nothing is removed.
func TestLedgerS3NeverRemovesFromAnotherBucket(t *testing.T) {
	re := newRestoreEnv(t)
	st := re.bucketA()
	re.writeThroughS3Ledger(st, ledgerKeyX)
	logs := re.captureLogs()
	// The storage at hand is bucket B (the same objects, to see a removal).
	re.srv.settleRestoreLedgerS3(t.Context(), st, ledgerBucketB, true, namedBy(re.srv.q))
	if !there(t, st, ledgerKeyX) {
		t.Fatal("a ledger of another bucket removed an object")
	}
	if _, _, found := re.ledgerS3(); found {
		t.Error("the ledger stays in place")
	}
	left := leftLists(t, re.data)
	if len(left) != 1 {
		t.Fatalf("lists left = %v", left)
	}
	b, err := os.ReadFile(left[0]) //nolint:gosec // G304: the test's folder
	if err != nil || !strings.Contains(string(b), ledgerKeyX) || !strings.HasPrefix(string(b), ledgerS3Header(ledgerBucketA)) {
		t.Errorf("list left = %q, %v", b, err)
	}
	if info, err := os.Stat(left[0]); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("list mode = %v, %v", info, err)
	}
	for _, want := range []string{"level=WARN", "objects an earlier restore wrote stay in a bucket this server does not use",
		"objects=1", "bucket=files", "prefix=orrby/", "list=" + left[0]} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log lacks %q: %s", want, logs)
		}
	}
	// The local storage (ok false) leaves it too.
	re.writeThroughS3Ledger(st, ledgerKeyBoth)
	re.srv.settleRestoreLedgerS3(t.Context(), st, storage.S3Identity{}, false, nil)
	if !there(t, st, ledgerKeyBoth) {
		t.Error("a ledger settled against the local storage removed an object")
	}
}

// A file without the identity line, or not a regular file, never removes
// anything and stays.
func TestLedgerS3WithoutHeaderStays(t *testing.T) {
	re := newRestoreEnv(t)
	st := re.bucketA()
	re.writeThroughS3Ledger(st, ledgerKeyX)
	path := re.srv.restoreLedgerS3Path()
	if err := os.WriteFile(path, []byte(ledgerKeyX+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	re.srv.settleRestoreLedgerS3(t.Context(), st, ledgerBucketA, true, nil)
	if !there(t, st, ledgerKeyX) {
		t.Error("a ledger without its identity line removed an object")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != ledgerKeyX+"\n" { //nolint:gosec // G304: the test's folder
		t.Errorf("ledger = %q, %v", b, err)
	}
}

// When a restore to a bucket starts: a ledger of that bucket loses what the
// restored database does not name and keeps the rest; one of another bucket
// is left, and the new restore writes its own.
func TestStartRestoreLedgerS3(t *testing.T) {
	re := newRestoreEnv(t)
	st := re.bucketA()
	re.writeThroughS3Ledger(st, ledgerKeyX, ledgerKeyBoth)
	conn, err := db.Open(restoredNaming(t, ledgerKeyBoth))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	got := re.srv.startRestoreLedgerS3(t.Context(), st, ledgerBucketA, store.New(conn))
	if there(t, st, ledgerKeyX) || !there(t, st, ledgerKeyBoth) {
		t.Errorf("after the start: X there %v, Both there %v", there(t, st, ledgerKeyX), there(t, st, ledgerKeyBoth))
	}
	if _, keys, _ := re.ledgerS3(); !slices.Equal(keys, []string{ledgerKeyBoth}) {
		t.Errorf("ledger = %v", keys)
	}
	if _, ok := got.(ledgerS3Storage); !ok {
		t.Errorf("the restore writes through %T", got)
	}
	// Another bucket: left, then a new ledger for it.
	got = re.srv.startRestoreLedgerS3(t.Context(), st, ledgerBucketB, store.New(conn))
	if !there(t, st, ledgerKeyBoth) || len(leftLists(t, re.data)) != 1 {
		t.Error("a ledger of another bucket was used or not left")
	}
	if _, err := got.Stat(t.Context(), ledgerKeyAlien); err == nil {
		t.Fatal("alien there")
	}
	if _, err := got.Put(t.Context(), ledgerKeyAlien, strings.NewReader("restored")); err != nil {
		t.Fatal(err)
	}
	if id, keys, _ := re.ledgerS3(); id != ledgerBucketB || !slices.Equal(keys, []string{ledgerKeyAlien}) {
		t.Errorf("new ledger = %+v %v", id, keys)
	}
	// A success to bucket A leaves bucket B's ledger; to B removes it.
	re.srv.finishRestoreLedgerS3(ledgerBucketA)
	if _, _, found := re.ledgerS3(); !found {
		t.Error("a success to another bucket removed the ledger")
	}
	re.srv.finishRestoreLedgerS3(ledgerBucketB)
	if _, _, found := re.ledgerS3(); found {
		t.Error("a success kept the ledger of its bucket")
	}
}

// A cut between the key written and its object: the key's object is
// missing, which the cleanup takes as removed.
func TestLedgerS3KeyWithoutItsObject(t *testing.T) {
	re := newRestoreEnv(t)
	st := re.bucketA()
	if err := appendRestoreLedgerS3(re.srv.restoreLedgerS3Path(), ledgerBucketA, ledgerKeyX); err != nil {
		t.Fatal(err)
	}
	// A key of another identity is refused rather than mixed in.
	if err := appendRestoreLedgerS3(re.srv.restoreLedgerS3Path(), ledgerBucketB, ledgerKeyBoth); err == nil {
		t.Error("a key of another bucket was added to the ledger")
	}
	re.srv.settleRestoreLedgerS3(t.Context(), st, ledgerBucketA, true, namedBy(re.srv.q))
	if _, _, found := re.ledgerS3(); found {
		t.Error("the ledger stays")
	}
}

// POST /setup to the local storage leaves the S3 ledger as a list; the
// start once setup is done settles one of the bucket it runs on.
func TestSetupAndStartSettleTheS3Ledger(t *testing.T) {
	re := newRestoreEnv(t)
	st := re.bucketA()
	re.writeThroughS3Ledger(st, ledgerKeyX)
	logs := re.captureLogs()
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup", setupBody("admin")), http.StatusCreated)
	if !there(t, st, ledgerKeyX) || len(leftLists(t, re.data)) != 1 {
		t.Fatal("a setup to the local storage used the S3 ledger")
	}
	if !strings.Contains(logs.String(), "stay in a bucket this server does not use") {
		t.Errorf("no WARN: %s", logs)
	}

	// The running server stores in bucket A (its settings), and the ledger
	// names a key it does not name and one it names.
	re.writeThroughS3Ledger(st, ledgerKeyBoth, ledgerKeyAlien)
	re.nameInRunningDB(ledgerKeyAlien)
	for k, v := range map[string]string{storage.SettingKind: storage.KindS3, storage.SettingS3Endpoint: ledgerBucketA.Endpoint,
		storage.SettingS3Bucket: ledgerBucketA.Bucket, storage.SettingS3Prefix: ledgerBucketA.Prefix} {
		if err := re.srv.q.SetSetting(t.Context(), store.SetSettingParams{Key: k, Value: v}); err != nil {
			t.Fatal(err)
		}
	}
	re.srv.storage = st
	re.srv.initRestore(re.srv.restore.opts, true)
	if there(t, st, ledgerKeyBoth) || !there(t, st, ledgerKeyAlien) {
		t.Errorf("after the start: Both there %v, Alien (named) there %v", there(t, st, ledgerKeyBoth), there(t, st, ledgerKeyAlien))
	}
	if _, _, found := re.ledgerS3(); found {
		t.Error("the ledger stays after the start")
	}
}
