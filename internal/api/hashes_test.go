package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/storage"
)

func sumOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// keyOf is a valid object key (a UUID) named after name.
func keyOf(name string) string { return uuid.NewSHA1(uuid.NameSpaceURL, []byte(name)).String() }

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

// countingStorage counts the objects opened.
type countingStorage struct {
	storage.Storage
	opens atomic.Int64
}

func (c *countingStorage) Open(ctx context.Context, key string) (storage.Object, error) {
	c.opens.Add(1)
	return c.Storage.Open(ctx, key)
}

func (e *testEnv) nodeSum(id string) string {
	e.t.Helper()
	var s sql.NullString
	if err := e.db.QueryRowContext(e.t.Context(), `SELECT sha256 FROM nodes WHERE id = ?`, id).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s.String
}

func (e *testEnv) hashJobs() string {
	e.t.Helper()
	var s sql.NullString
	if err := e.db.QueryRowContext(e.t.Context(), `SELECT group_concat(node_id, ',') FROM (SELECT node_id FROM hash_jobs ORDER BY node_id)`).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s.String
}

// drainHashes runs the hash jobs until none is due and returns how many ran.
func (e *testEnv) drainHashes() int {
	e.t.Helper()
	n := 0
	for ; n < 100_000; n++ {
		worked, err := e.srv.runHashJob(e.t.Context())
		if err != nil {
			e.t.Fatalf("runHashJob() error = %v", err)
		}
		if !worked {
			return n
		}
	}
	e.t.Fatal("the hash jobs never end")
	return n
}

// putFile stores content and adds a managed file without a hash (a file
// from before 0.2) in space spaceID; it returns the node id.
func (e *testEnv) putFile(spaceID int64, name string, content []byte) string {
	e.t.Helper()
	key := keyOf(name)
	if _, err := e.srv.storage.Put(e.t.Context(), key, bytes.NewReader(content)); err != nil {
		e.t.Fatal(err)
	}
	id := "old-" + name
	e.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, object_key, created_at, updated_at)
		VALUES (?, ?, ?, 0, ?, 'application/octet-stream', ?, 1, 1)`, id, spaceID, name, len(content), key)
	return id
}

// An upload cut at 65 % and resumed gets the hash of its content, without
// reading anything again.
func TestUploadHashResumed(t *testing.T) {
	u := newUploadEnv(t)
	content := randomBytes(t, 3<<20)
	cut := len(content) * 65 / 100
	loc := u.mustCreate(u.alexC, len(content), u.alexMeta("big.bin"))
	wantStatus(t, u.patch(u.alexC, loc, 0, string(content[:cut])), http.StatusNoContent)
	rec := u.patch(u.alexC, loc, cut, string(content[cut:]))
	wantStatus(t, rec, http.StatusNoContent)
	id := rec.Header().Get(headerNodeID)
	if got, want := u.nodeSum(id), sumOf(content); got != want {
		t.Errorf("hash = %q, want %q", got, want)
	}
	if n := u.srv.hashes.uploadReread.Load(); n != 0 {
		t.Errorf("%d bytes read again, want 0", n)
	}
	if jobs := u.hashJobs(); jobs != "" {
		t.Errorf("an upload with its hash was queued: %s", jobs)
	}
	// The empty file has the hash of nothing.
	rec = u.create(u.alexC, 0, u.alexMeta("empty"))
	wantStatus(t, rec, http.StatusCreated)
	if got, want := u.nodeSum(rec.Header().Get(headerNodeID)), sumOf(nil); got != want {
		t.Errorf("hash of the empty file = %q, want %q", got, want)
	}
}

// Orrby stopped while a chunk was written (its end not recorded), or the
// upload began before 0.2 (no state): the bytes the state lacks are read
// from the data file, and only those.
func TestUploadHashCatchesUp(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cut    func(state string, saved []byte)
		reread int
	}{
		{"state behind", func(state string, saved []byte) {
			if err := os.WriteFile(state, saved, 0o600); /* #nosec G703 -- a test folder */ err != nil {
				t.Fatal(err)
			}
		}, 300},
		{"no state", func(state string, _ []byte) {
			if err := os.Remove(state); err != nil {
				t.Fatal(err)
			}
		}, 400},
		{"unreadable state", func(state string, _ []byte) {
			if err := os.WriteFile(state, []byte("garbage"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := newUploadEnv(t)
			content := randomBytes(t, 1000)
			loc := u.mustCreate(u.alexC, len(content), u.alexMeta("f.bin"))
			wantStatus(t, u.patch(u.alexC, loc, 0, string(content[:100])), http.StatusNoContent)
			state := filepath.Join(u.srv.uploadDir, filepath.Base(loc)+uploadHashSuffix)
			saved, err := os.ReadFile(state) /* #nosec G304 -- a test folder */
			if err != nil {
				t.Fatalf("no hash state after a chunk: %v", err)
			}
			wantStatus(t, u.patch(u.alexC, loc, 100, string(content[100:400])), http.StatusNoContent)
			tc.cut(state, saved)
			rec := u.patch(u.alexC, loc, 400, string(content[400:]))
			wantStatus(t, rec, http.StatusNoContent)
			if got, want := u.nodeSum(rec.Header().Get(headerNodeID)), sumOf(content); got != want {
				t.Errorf("hash = %q, want %q", got, want)
			}
			if n := u.srv.hashes.uploadReread.Load(); n != int64(tc.reread) {
				t.Errorf("%d bytes read again, want %d", n, tc.reread)
			}
		})
	}
}

// The hash state goes with its upload: cancelled by the client, or left
// behind by a stop.
func TestUploadHashStateIsCleaned(t *testing.T) {
	u := newUploadEnv(t)
	loc := u.mustCreate(u.alexC, 10, u.alexMeta("gone.bin"))
	wantStatus(t, u.patch(u.alexC, loc, 0, "01234"), http.StatusNoContent)
	if left := filesIn(t, u.srv.uploadDir); len(left) != 3 {
		t.Fatalf("upload folder = %v, want the data, the info and the hash state", left)
	}
	wantStatus(t, u.do(http.MethodDelete, loc, nil, tusOpts(u.alexC)...), http.StatusNoContent)
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Errorf("after a cancel the upload folder holds %v", left)
	}
	stray := filepath.Join(u.srv.uploadDir, strings.Repeat("ab", 16)+uploadHashSuffix)
	if err := os.WriteFile(stray, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	u.srv.CleanUploadsOnce(t.Context(), time.Hour)
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Errorf("after the cleanup the upload folder holds %v", left)
	}
}

// An upload of the size of a file from before 0.2 queues that file, and
// the worker hashes it; two uploads of one size (a replaced file, the old
// one in the trash) are both hashed at upload and queue nothing.
func TestUploadQueuesTheOldFileOfItsSize(t *testing.T) {
	u := newUploadEnv(t)
	same := randomBytes(t, 64)
	old := u.putFile(u.alexSpace, "old.bin", same)
	if jobs := u.hashJobs(); jobs != "" {
		t.Fatalf("a file alone was queued: %s", jobs)
	}
	upload := func(name string, content []byte) string {
		loc := u.mustCreate(u.alexC, len(content), u.alexMeta(name))
		rec := u.patch(u.alexC, loc, 0, string(content))
		wantStatus(t, rec, http.StatusNoContent)
		return rec.Header().Get(headerNodeID)
	}
	first := upload("new.bin", same)
	if jobs := u.hashJobs(); jobs != old {
		t.Fatalf("jobs = %q, want the old file %s", jobs, old)
	}
	wantStatus(t, u.do(http.MethodDelete, "/api/v1/nodes/"+first, nil, withCookie(u.alexC)), http.StatusNoContent)
	other := randomBytes(t, 64)
	second := upload("new.bin", other)
	if got := u.nodeSum(second); got != sumOf(other) {
		t.Errorf("hash of the replacing upload = %q, want %q", got, sumOf(other))
	}
	if ran := u.drainHashes(); ran != 1 {
		t.Errorf("%d jobs ran, want 1", ran)
	}
	if got := u.nodeSum(old); got != sumOf(same) || u.nodeSum(first) != got {
		t.Errorf("hash of the old file = %q, want %q like the first upload", got, sumOf(same))
	}
}

// On 50,000 unhashed files of which 200 share their size, only those 200
// are queued and read, and their hashes are right. Under the race detector
// (the CI), 2,000 files: 5,000 inserts take a minute there.
func TestHashWorkerReadsOnlyCandidates(t *testing.T) {
	t.Parallel()
	files := 50_000
	if raceEnabled {
		files = 2_000
	}
	u := newUploadEnv(t)
	counting := &countingStorage{Storage: u.srv.storage}
	u.srv.storage = counting
	ctx := t.Context()
	contents := map[string][]byte{}
	began := time.Now()
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range files {
		id := fmt.Sprintf("n%05d", i)
		size := 1000 + i
		if i < 200 {
			size = 1 + i/2 // 100 pairs
			b := randomBytes(t, size)
			if i%4 == 1 {
				b = contents[fmt.Sprintf("n%05d", i-1)] // every other pair: a duplicate
			}
			contents[id] = b
			if _, err := u.srv.storage.Put(ctx, keyOf(id), bytes.NewReader(b)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO nodes (id, space_id, name, is_dir, size, mime, object_key, created_at, updated_at)
			VALUES (?, ?, ?, 0, ?, 'application/octet-stream', ?, 1, 1)`, id, u.alexSpace, id, size, keyOf(id)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d files indexed (200 objects stored) in %s", files, time.Since(began))
	// Indexed as a scan would: the triggers queued the 200.
	if n := u.count(`SELECT count(*) FROM hash_jobs`); n != 200 {
		t.Errorf("the triggers queued %d files, want 200", n)
	}
	// Files from before 0.2: the Storage page queues the same 200.
	u.exec(`DELETE FROM hash_jobs`)
	if n, err := u.srv.QueueHashCandidates(ctx, u.alexSpace); err != nil || n != 200 {
		t.Fatalf("QueueHashCandidates() = %d, %v; want 200", n, err)
	}
	if left, err := u.srv.HashJobsLeft(ctx, u.alexSpace); err != nil || left != 200 {
		t.Errorf("HashJobsLeft() = %d, %v; want 200", left, err)
	}
	if ran := u.drainHashes(); ran != 200 {
		t.Errorf("%d jobs ran, want 200", ran)
	}
	if n := counting.opens.Load(); n != 200 {
		t.Errorf("%d files read, want 200", n)
	}
	for id, b := range contents {
		if got := u.nodeSum(id); got != sumOf(b) {
			t.Fatalf("hash of %s = %q, want %q", id, got, sumOf(b))
		}
	}
	if n := u.count(`SELECT count(*) FROM nodes WHERE sha256 IS NOT NULL`); n != 200 {
		t.Errorf("%d files hashed, want 200", n)
	}
	if left, err := u.srv.HashJobsLeft(ctx, u.alexSpace); err != nil || left != 0 {
		t.Errorf("HashJobsLeft() = %d, %v; want 0", left, err)
	}
	// Asked again, nothing is queued nor read again.
	if n, err := u.srv.QueueHashCandidates(ctx, u.alexSpace); err != nil || n != 0 {
		t.Errorf("QueueHashCandidates() again = %d, %v; want 0", n, err)
	}
}

// A file that changes during its read is not stamped; it is read again.
func TestHashWorkerSkipsAFileChangedDuringItsRead(t *testing.T) {
	u := newUploadEnv(t)
	a := u.putFile(u.alexSpace, "a.bin", []byte("0123456789"))
	u.putFile(u.alexSpace, "b.bin", []byte("abcdefghij"))
	newer := []byte("ABCDEFGHIJ")
	if _, err := u.srv.storage.Put(t.Context(), keyOf("a2"), bytes.NewReader(newer)); err != nil {
		t.Fatal(err)
	}
	changed := false
	u.srv.hashes.afterRead = func(id string) {
		if id == a && !changed {
			changed = true
			u.exec(`UPDATE nodes SET object_key = ? WHERE id = ?`, keyOf("a2"), a)
		}
	}
	u.drainHashes()
	if !changed {
		t.Fatal("the file was never read")
	}
	if got := u.nodeSum(a); got != sumOf(newer) {
		t.Errorf("hash = %q, want the one of the new content %q", got, sumOf(newer))
	}
}

// The worker waits for a heavy-job slot, stops with Orrby without losing
// its job (the attempt does not count), and goes on with the files left.
func TestHashWorkerSlotStopAndResume(t *testing.T) {
	u := newUploadEnv(t)
	counting := &countingStorage{Storage: u.srv.storage}
	u.srv.storage = counting
	big := randomBytes(t, 2_000_000)
	a := u.putFile(u.alexSpace, "a.bin", big)
	b := u.putFile(u.alexSpace, "b.bin", big)
	slots := scheduler.NewSlots(1)
	u.srv.heavySlots = slots
	// 1 MB/s: each file takes 2 s.
	u.srv.hashes.rate = 1_000_000

	held, err := slots.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		u.srv.HashWorker(ctx)
	}()
	time.Sleep(300 * time.Millisecond)
	if n := counting.opens.Load(); n != 0 {
		t.Fatalf("%d files read while the slot was taken", n)
	}
	held()
	deadline := time.Now().Add(5 * time.Second)
	for counting.opens.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	cancel()
	<-done
	if n := counting.opens.Load(); n != 1 {
		t.Fatalf("%d files read before the stop, want 1", n)
	}
	// Handed back: free, due, its attempt given back; nothing stamped.
	if n := u.count(`SELECT count(*) FROM hash_jobs WHERE running = 0 AND attempts = 0 AND not_before <= ?`, u.clock.Unix()); n != 2 {
		t.Errorf("%d jobs free and due after the stop, want 2", n)
	}
	if u.nodeSum(a) != "" || u.nodeSum(b) != "" {
		t.Error("a file was stamped from a cut read")
	}
	// Started again (as at boot): both files, each read once more.
	u.srv.hashes.rate = 0
	u.srv.ResetHashJobs(t.Context())
	if ran := u.drainHashes(); ran != 2 {
		t.Errorf("%d jobs ran after the restart, want 2", ran)
	}
	if n := counting.opens.Load(); n != 3 {
		t.Errorf("%d reads in all, want 3 (the cut one and the two files)", n)
	}
	if u.nodeSum(a) != sumOf(big) || u.nodeSum(b) != sumOf(big) {
		t.Error("wrong hashes after the restart")
	}
	// A job a crash left running is freed at the start.
	u.exec(`INSERT INTO hash_jobs (node_id, running) VALUES (?, 1)`, a)
	u.srv.ResetHashJobs(t.Context())
	if n := u.count(`SELECT count(*) FROM hash_jobs WHERE running = 1`); n != 0 {
		t.Errorf("%d jobs still held after ResetHashJobs", n)
	}
}

func TestCopyPacedRespectsTheCap(t *testing.T) {
	data := make([]byte, 400_000)
	began := time.Now()
	n, err := copyPaced(t.Context(), io.Discard, bytes.NewReader(data), 1_000_000)
	if err != nil || n != int64(len(data)) {
		t.Fatalf("copyPaced() = %d, %v", n, err)
	}
	if took := time.Since(began); took < 350*time.Millisecond {
		t.Errorf("400 kB at 1 MB/s took %s, want at least 0.4 s", took)
	}
	began = time.Now()
	if _, err := copyPaced(t.Context(), io.Discard, bytes.NewReader(data), 0); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 200*time.Millisecond {
		t.Errorf("without a cap it took %s", took)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := copyPaced(ctx, io.Discard, bytes.NewReader(data), 1000); err == nil {
		t.Error("copyPaced() went on after its context ended")
	}
}

// A mounted space: two files of a size are queued by the scan and hashed;
// one changed outside Orrby loses its hash and gets the new one.
func TestHashMountedFileChangedOutsideOrrby(t *testing.T) {
	m, mgr := realEnv(t)
	first, second, third := randomBytes(t, 4096), randomBytes(t, 4096), randomBytes(t, 4096)
	m.write("music/a.bin", string(first))
	m.write("music/b.bin", string(second))
	m.write("music/c.txt", "alone")
	rec := m.do(http.MethodPost, mountsPath, map[string]any{"path": filepath.Join(m.mounts, "music"), "access": []any{}}, withCookie(m.adminC))
	wantStatus(t, rec, http.StatusCreated)
	id := decodeAs[mountResponse](t, rec).Mount.ID
	waitState(t, mgr, id, space.StateReady)
	nodeOf := func(name string) string {
		var nid string
		if err := m.db.QueryRowContext(t.Context(), `SELECT id FROM nodes WHERE space_id = ? AND name = ?`, id, name).Scan(&nid); err != nil {
			t.Fatal(err)
		}
		return nid
	}
	a, b := nodeOf("a.bin"), nodeOf("b.bin")
	if n := m.count(`SELECT count(*) FROM hash_jobs`); n != 2 {
		t.Fatalf("the scan queued %d files, want the 2 of one size", n)
	}
	// The files were written a moment ago: a mounted file is read only
	// hashSettle after its last change (owner's decision, 2026-11-17).
	m.clock = m.clock.Add(time.Hour)
	if ran := m.drainHashes(); ran != 2 {
		t.Errorf("%d jobs ran, want 2", ran)
	}
	if m.nodeSum(a) != sumOf(first) || m.nodeSum(b) != sumOf(second) {
		t.Fatalf("hashes %q %q, want %q %q", m.nodeSum(a), m.nodeSum(b), sumOf(first), sumOf(second))
	}
	if m.srv.hashes.readBytes.Load() != 2*4096 {
		t.Errorf("read %d bytes, want %d", m.srv.hashes.readBytes.Load(), 2*4096)
	}

	m.write("music/a.bin", string(third))
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(filepath.Join(m.mounts, "music", "a.bin"), later, later); err != nil {
		t.Fatal(err)
	}
	if err := mgr.RescanDir(t.Context(), id, ""); err != nil {
		t.Fatal(err)
	}
	if got := m.nodeSum(a); got != "" {
		t.Fatalf("after a change outside Orrby the hash is still %q", got)
	}
	if jobs := m.hashJobs(); jobs != a {
		t.Fatalf("jobs = %q, want the changed file %s", jobs, a)
	}
	if ran := m.drainHashes(); ran != 1 {
		t.Errorf("%d jobs ran, want 1", ran)
	}
	if m.nodeSum(a) != sumOf(third) || m.nodeSum(b) != sumOf(second) {
		t.Errorf("after the change: hashes %q %q, want %q %q", m.nodeSum(a), m.nodeSum(b), sumOf(third), sumOf(second))
	}
}

// The upload and the background worker against a real S3 (MinIO).
func TestUploadHashMinio(t *testing.T) {
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := storage.S3Config{
		Endpoint: endpoint, Bucket: "orrby-hash-" + fmt.Sprint(time.Now().UnixNano()), Prefix: "orrby/", PathStyle: true,
		AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")),
		SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY")),
	}
	s3, err := storage.NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := makeBucket(t, cfg); err != nil {
		t.Fatal(err)
	}
	u := newUploadEnv(t)
	u.srv.storage = storage.NewHolder(s3, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	content := randomBytes(t, 1<<20)
	cut := len(content) * 65 / 100
	loc := u.mustCreate(u.alexC, len(content), u.alexMeta("s3.bin"))
	wantStatus(t, u.patch(u.alexC, loc, 0, string(content[:cut])), http.StatusNoContent)
	rec := u.patch(u.alexC, loc, cut, string(content[cut:]))
	wantStatus(t, rec, http.StatusNoContent)
	if got := u.nodeSum(rec.Header().Get(headerNodeID)); got != sumOf(content) {
		t.Errorf("hash of the upload = %q, want %q", got, sumOf(content))
	}
	// A file from before 0.2 of the same size, hashed in the background
	// from S3.
	old := u.putFile(u.alexSpace, "old.bin", content)
	if _, err := u.srv.QueueHashCandidates(t.Context(), u.alexSpace); err != nil {
		t.Fatal(err)
	}
	if ran := u.drainHashes(); ran != 1 {
		t.Errorf("%d jobs ran, want 1", ran)
	}
	if got := u.nodeSum(old); got != sumOf(content) {
		t.Errorf("hash of the old file = %q, want %q", got, sumOf(content))
	}
}
