package api

// The guards of the content hashes that the other tests do not reach. Each
// test says which guard it checks: without it, a false hash is stamped, a
// file is read again and again, or a job is never handed back.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tus/tusd/v2/pkg/filestore"
	tusd "github.com/tus/tusd/v2/pkg/handler"

	"github.com/quelquun667/orrby/internal/space"
)

// hashMount mounts a folder holding contents (name to content) and returns
// the env, the manager, the space and the node id of each file. The server
// clock is set an hour past the files' times, so that they are not too
// recent to read (hashSettle).
func hashMount(t *testing.T, contents map[string][]byte) (*mountEnv, *space.Manager, int64, map[string]string) {
	t.Helper()
	m, mgr := realEnv(t)
	for name, b := range contents {
		m.write("music/"+name, string(b))
	}
	rec := m.do(http.MethodPost, mountsPath, map[string]any{"path": filepath.Join(m.mounts, "music"), "access": []any{}}, withCookie(m.adminC))
	wantStatus(t, rec, http.StatusCreated)
	sp := decodeAs[mountResponse](t, rec).Mount.ID
	waitState(t, mgr, sp, space.StateReady)
	ids := make(map[string]string, len(contents))
	for name := range contents {
		var id string
		if err := m.db.QueryRowContext(t.Context(), `SELECT id FROM nodes WHERE space_id = ? AND name = ?`, sp, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	m.clock = time.Now().Add(time.Hour).Truncate(time.Second)
	return m, mgr, sp, ids
}

// hashJobOf returns the job of a node: due time, attempts, running.
func (e *testEnv) hashJobOf(id string) (notBefore, attempts, running int64, ok bool) {
	e.t.Helper()
	err := e.db.QueryRowContext(e.t.Context(), `SELECT not_before, attempts, running FROM hash_jobs WHERE node_id = ?`, id).
		Scan(&notBefore, &attempts, &running)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, 0, false
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return notBefore, attempts, running, true
}

// Guard: the Stat of a mounted file after its read (hashNode). A file
// rewritten in place during its read, with its size, has new times on the
// disk that the index does not know yet: it is not stamped, and once the
// scan saw the change it gets the hash of the new content. Without the
// check, the hash of the old content is stamped.
func TestHashMountedFileRewrittenDuringItsRead(t *testing.T) {
	old, other, newer := randomBytes(t, 4096), randomBytes(t, 4096), randomBytes(t, 4096)
	m, mgr, sp, ids := hashMount(t, map[string][]byte{"a.bin": old, "b.bin": other})
	a, path := ids["a.bin"], filepath.Join(m.mounts, "music", "a.bin")
	rewritten := false
	m.srv.hashes.afterCopy = func(id string) {
		if id != a || rewritten {
			return
		}
		rewritten = true
		if err := os.WriteFile(path, newer, 0o600); err != nil {
			t.Error(err)
		}
		back := m.clock.Add(-time.Hour)
		if err := os.Chtimes(path, back, back); err != nil {
			t.Error(err)
		}
	}
	m.drainHashes()
	if !rewritten {
		t.Fatal("a.bin was never read")
	}
	if got := m.nodeSum(a); got != "" {
		t.Fatalf("a.bin rewritten during its read was stamped %q (the old content: %v), want no hash", got, got == sumOf(old))
	}
	if got := m.nodeSum(ids["b.bin"]); got != sumOf(other) {
		t.Errorf("hash of b.bin = %q, want %q", got, sumOf(other))
	}

	if err := mgr.RescanDir(t.Context(), sp, ""); err != nil {
		t.Fatal(err)
	}
	m.clock = m.clock.Add(hashChangedWaits[0])
	m.drainHashes()
	if got := m.nodeSum(a); got != sumOf(newer) {
		t.Errorf("after the scan: hash of a.bin = %q, want the new content's %q", got, sumOf(newer))
	}
}

// Guard: the fs_mtime_ns and fs_ctime_ns conditions of StampNodeHash. When
// the index of a mounted file gets a new modification or status change
// time between the read and the stamp (a scan saw another version), the
// hash of the version read is not recorded. Without the condition, it is.
func TestHashStampKeepsToTheTimesRead(t *testing.T) {
	for _, col := range []string{"fs_mtime_ns", "fs_ctime_ns"} {
		t.Run(col, func(t *testing.T) {
			m, _, _, ids := hashMount(t, map[string][]byte{"a.bin": randomBytes(t, 4096), "b.bin": randomBytes(t, 4096)})
			a := ids["a.bin"]
			moved := false
			m.srv.hashes.afterRead = func(id string) {
				if id == a && !moved {
					moved = true
					m.exec(`UPDATE nodes SET `+col+` = `+col+` + 1000000000 WHERE id = ?`, a)
				}
			}
			m.drainHashes()
			if !moved {
				t.Fatal("a.bin was never read")
			}
			if got := m.nodeSum(a); got != "" {
				t.Fatalf("a.bin whose %s changed after its read was stamped %q, want no hash", col, got)
			}
			if _, _, _, ok := m.hashJobOf(a); !ok {
				t.Error("a.bin left the queue without a hash")
			}
		})
	}
}

// Guard: hashSettle. A mounted file whose modification time, or status
// change time, is less than 3 seconds from the read waits without being
// read (on FAT or exFAT a rewrite within that tick would keep its times),
// and the attempt does not count; it is hashed once the time has passed.
// Without either condition, the file is read and stamped at once.
func TestHashMountedRecentFileWaits(t *testing.T) {
	for _, recent := range []string{"mtime", "ctime"} {
		t.Run(recent, func(t *testing.T) {
			content := randomBytes(t, 4096)
			m, mgr, sp, ids := hashMount(t, map[string][]byte{"a.bin": content, "b.bin": randomBytes(t, 4096)})
			a, path := ids["a.bin"], filepath.Join(m.mounts, "music", "a.bin")
			// mtime: an hour ahead, the status change time now. ctime: the
			// modification time an hour back, the status change time now.
			at := time.Now().Add(time.Hour)
			if recent == "ctime" {
				at = time.Now().Add(-time.Hour)
			}
			if err := os.Chtimes(path, at, at); err != nil {
				t.Fatal(err)
			}
			if err := mgr.RescanDir(t.Context(), sp, ""); err != nil {
				t.Fatal(err)
			}
			var mtime, ctime int64
			if err := m.db.QueryRowContext(t.Context(), `SELECT fs_mtime_ns, fs_ctime_ns FROM nodes WHERE id = ?`, a).Scan(&mtime, &ctime); err != nil {
				t.Fatal(err)
			}
			near := time.Unix(0, mtime)
			if recent == "ctime" {
				near = time.Unix(0, ctime)
			}
			// The read starts 2 seconds after that time; the other one is
			// an hour away.
			m.clock = near.Add(2 * time.Second)
			read := m.srv.hashes.readBytes.Load()
			for {
				worked, err := m.srv.runHashJob(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if !worked {
					break
				}
			}
			if got := m.nodeSum(a); got != "" {
				t.Fatalf("a.bin changed 2 s before the read was stamped %q, want it to wait", got)
			}
			notBefore, attempts, _, ok := m.hashJobOf(a)
			if !ok || notBefore != m.clock.Add(hashLater).Unix() || attempts != 0 {
				t.Errorf("job of a.bin = due %d, %d attempts, queued %v; want due %d, 0 attempts",
					notBefore, attempts, ok, m.clock.Add(hashLater).Unix())
			}
			if recent == "mtime" && m.srv.hashes.readBytes.Load()-read != 4096 {
				t.Errorf("read %d bytes, want only b.bin's 4096", m.srv.hashes.readBytes.Load()-read)
			}

			m.clock = m.clock.Add(hashLater)
			m.drainHashes()
			if got := m.nodeSum(a); got != sumOf(content) {
				t.Errorf("after the wait: hash of a.bin = %q, want %q", got, sumOf(content))
			}
		})
	}
}

// A file that changes at each read waits 1, then 5, then 15 minutes before
// its next read, then is given up without another read. Without the waits,
// it is read again at once, three times in a row.
func TestHashChangedFileWaitsLongerEachTime(t *testing.T) {
	u := newUploadEnv(t)
	u.putFile(u.alexSpace, "b.bin", []byte("0123456789"))
	a := u.putFile(u.alexSpace, "a.bin", []byte("0123456789AB"))
	// The index says 10 bytes and the blob holds 12: each read sees a change.
	u.exec(`UPDATE nodes SET size = 10 WHERE id = ?`, a)
	for i, wait := range hashChangedWaits {
		u.drainHashes()
		notBefore, attempts, running, ok := u.hashJobOf(a)
		if !ok || notBefore != u.clock.Add(wait).Unix() || attempts != int64(i+1) || running != 0 {
			t.Fatalf("after read %d: job = due %d, %d attempts, running %d, queued %v; want due %d (%s), %d attempts",
				i+1, notBefore, attempts, running, ok, u.clock.Add(wait).Unix(), wait, i+1)
		}
		if ran := u.drainHashes(); ran != 0 {
			t.Fatalf("after read %d: %d jobs ran before the wait was over", i+1, ran)
		}
		u.clock = u.clock.Add(wait)
	}
	opened := u.srv.hashes.opened.Load()
	u.drainHashes()
	if _, _, _, ok := u.hashJobOf(a); ok {
		t.Error("the job is still queued after three changed reads")
	}
	if n := u.srv.hashes.opened.Load() - opened; n != 0 {
		t.Errorf("the file was read %d more times after its last attempt", n)
	}
	if got := u.nodeSum(a); got != "" {
		t.Errorf("hash = %q, want none", got)
	}
}

// Point of the hand-backs: a job whose hand-back fails (the database was
// locked) does not stay running = 1 until a restart. The worker hands it
// back before its next claim, and the queue empties. Without that, the job
// is never claimed again and HashJobsLeft never reaches 0.
func TestHashJobHandBackIsMadeAgain(t *testing.T) {
	u := newUploadEnv(t)
	ctx := t.Context()
	a := u.putFile(u.alexSpace, "a.bin", []byte("0123456789"))
	u.putFile(u.alexSpace, "b.bin", []byte("abcdefghij"))
	newer := []byte("ABCDEFGHIJ")
	if _, err := u.srv.storage.Put(ctx, keyOf("a2"), bytes.NewReader(newer)); err != nil {
		t.Fatal(err)
	}
	changed := false
	u.srv.hashes.afterRead = func(id string) {
		if id == a && !changed {
			changed = true
			u.exec(`UPDATE nodes SET object_key = ? WHERE id = ?`, keyOf("a2"), a)
		}
	}
	locked := errors.New("database is locked")
	u.srv.hashes.failDelay = func() error { return locked }

	worked, err := u.srv.runHashJob(ctx)
	if !worked || !errors.Is(err, locked) || !changed {
		t.Fatalf("runHashJob() = %v, %v (a.bin read: %v); want the hand-back error", worked, err, changed)
	}
	if _, _, running, _ := u.hashJobOf(a); running != 1 {
		t.Fatalf("running = %d after the failed hand-back, want 1 (the case to cure)", running)
	}
	// Still locked: no claim before the job is handed back.
	if worked, err := u.srv.runHashJob(ctx); worked || !errors.Is(err, locked) {
		t.Fatalf("runHashJob() while locked = %v, %v; want false and the error", worked, err)
	}

	u.srv.hashes.failDelay = nil
	u.drainHashes()
	if got := u.nodeSum(a); got != sumOf(newer) {
		t.Errorf("hash of a.bin = %q, want %q", got, sumOf(newer))
	}
	if left, err := u.srv.HashJobsLeft(ctx, u.alexSpace); err != nil || left != 0 {
		t.Errorf("HashJobsLeft() = %d, %v; want 0", left, err)
	}
}

// shortUpload is a tus upload whose writes keep only the first keep bytes
// of each chunk (-1: all) after reading all of them, as a store whose write
// fails after it read a buffer.
type shortUpload struct {
	tusd.Upload
	path string
	keep int
}

func (f *shortUpload) GetInfo(context.Context) (tusd.FileInfo, error) {
	return tusd.FileInfo{ID: "short", Storage: map[string]string{filestore.StorageKeyPath: f.path}}, nil
}

func (f *shortUpload) WriteChunk(_ context.Context, offset int64, src io.Reader) (int64, error) {
	b, err := io.ReadAll(src)
	if err != nil {
		return 0, err
	}
	var werr error
	if f.keep >= 0 && f.keep < len(b) {
		b, werr = b[:f.keep], errors.New("no space left on device")
	}
	out, err := os.OpenFile(f.path, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return 0, err
	}
	defer out.Close() //nolint:errcheck // the test reads it back
	n, err := out.WriteAt(b, offset)
	return int64(n), errors.Join(werr, err)
}

// Guard: r.n == n before the hash state of an upload is saved. A chunk
// whose write fails after the store read more bytes than it wrote leaves
// the state of the bytes before it; the next chunk catches up from the data
// file, and the hash is the one of the file. Without the check, the state
// covers bytes the file does not hold, and the hash is false.
func TestUploadHashAfterAShortWrite(t *testing.T) {
	data := randomBytes(t, 1000)
	f := &shortUpload{path: filepath.Join(t.TempDir(), "upload"), keep: 300}
	up := hashingUpload{Upload: f, store: hashingStore{hashes: newHashState(0), logger: slog.New(slog.DiscardHandler)}}
	ctx := t.Context()
	if n, err := up.WriteChunk(ctx, 0, bytes.NewReader(data[:600])); n != 300 || err == nil {
		t.Fatalf("short WriteChunk() = %d, %v; want 300 and an error", n, err)
	}
	f.keep = -1
	if n, err := up.WriteChunk(ctx, 300, bytes.NewReader(data[300:])); n != 700 || err != nil {
		t.Fatalf("WriteChunk() = %d, %v; want 700", n, err)
	}
	h, _, err := resumeUploadHash(f.path, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sumOf(data) {
		t.Errorf("hash after a short write = %q, want the file's %q", got, sumOf(data))
	}
}
