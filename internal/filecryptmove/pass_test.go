package filecryptmove

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// handled: n keys noted done or as a problem in the current pass.
func handled(v *env, n int64) func(store.FilesCrypt) bool {
	return func(r store.FilesCrypt) bool {
		return r.Paused != 0 || v.count(`SELECT (SELECT COUNT(*) FROM files_crypt_keys WHERE pass_id = ?) + (SELECT COUNT(*) FROM files_crypt_problems WHERE pass_id = ?)`, r.PassID, r.PassID) >= n
	}
}

func (v *env) start(to filecrypt.State) {
	v.t.Helper()
	if err := v.e.Start(v.ctx, to, true); err != nil {
		v.t.Fatalf("start %s: %v", to, err)
	}
}

// sizes: empty, one byte, one chunk, one chunk and a byte, several chunks.
var sizes = []int{0, 1, 65536, 65537, 200_000}

// TestPassEncryptAll: each object rewritten sealed, its SHA-256 the same;
// versioned, each replaced version removed; a refusal counts it kept.
func TestPassEncryptAll(t *testing.T) {
	for _, c := range []struct {
		name            string
		versioned, deny bool
	}{{"plain bucket", false, false}, {"versioned", true, false}, {"versions refused", true, true}} {
		t.Run(c.name, func(t *testing.T) {
			v := newEnv(t)
			v.s3.versioned, v.s3.denyVersion = c.versioned, c.deny
			for i, n := range sizes {
				v.file(string(rune('a'+i))+"-file", n)
			}
			v.node("f-nosum", []byte("no sum known"), []byte("no sum known"), false)
			v.start(filecrypt.StateEncrypting)
			r := v.run(handled(v, int64(len(sizes)+1)))
			if r.Paused != 0 || len(v.problems()) != 0 {
				t.Fatalf("row %+v, problems %v", r, v.problems())
			}
			v.checkAll(filecrypt.Ours)
			r = v.row()
			if r.ObjectsDone != int64(len(sizes)+1) {
				t.Errorf("objects_done %d", r.ObjectsDone)
			}
			want := int64(len(sizes) + 1)
			switch {
			case !c.versioned:
				if r.VersionsRemoved != 0 || r.VersionsKept != 0 {
					t.Errorf("versions %d/%d on a plain bucket", r.VersionsRemoved, r.VersionsKept)
				}
			case c.deny:
				if r.VersionsKept != want || r.VersionsRemoved != 0 {
					t.Errorf("versions removed %d, kept %d, want 0, %d", r.VersionsRemoved, r.VersionsKept, want)
				}
			default:
				if r.VersionsRemoved != want {
					t.Errorf("versions removed %d, want %d", r.VersionsRemoved, want)
				}
				for k, old := range v.s3.old {
					if len(old) != 0 {
						t.Errorf("%s: %d versions left in the clear", k, len(old))
					}
				}
			}
		})
	}
}

// TestPassMismatchKeepsOriginal: a temporary damaged by the bucket, and an
// object whose bytes are not the sum the database knows: the originals
// stay, each a mismatch.
func TestPassMismatchKeepsOriginal(t *testing.T) {
	v := newEnv(t)
	orig := v.file("k-1", 100_000)
	other := randBytes(5000)
	v.node("k-2", randBytes(5000), other, true) // the database's sum is another's
	v.file("k-3", 10)
	v.s3.corruptTemp["k-1"] = true
	v.start(filecrypt.StateEncrypting)
	v.run(handled(v, 3))
	if p := v.problems(); p["k-1"] != "mismatch" || p["k-2"] != "mismatch" || len(p) != 2 {
		t.Fatalf("problems %v", p)
	}
	if !bytes.Equal(v.s3.raw("k-1"), orig) || !bytes.Equal(v.s3.raw("k-2"), other) {
		t.Fatal("an original was replaced")
	}
	if v.classOf("k-3").Class != filecrypt.Ours {
		t.Fatal("k-3 not encrypted")
	}
	if len(v.s3.temps) != 0 {
		t.Fatalf("temporaries left: %d", len(v.s3.temps))
	}
}

// TestPassForeignHeader: one of ours whose plain text is not the file's
// sum, and whose raw bytes are not either: foreign_header, left alone.
func TestPassForeignHeader(t *testing.T) {
	v := newEnv(t)
	stored := v.sealed([]byte("someone else's content"))
	v.node("k-1", []byte("the file"), stored, true)
	v.file("k-2", 10)
	v.start(filecrypt.StateEncrypting)
	v.run(handled(v, 2))
	if p := v.problems(); p["k-1"] != "foreign_header" || len(p) != 1 {
		t.Fatalf("problems %v", p)
	}
	if !bytes.Equal(v.s3.raw("k-1"), stored) {
		t.Fatal("k-1 was rewritten")
	}
}

// otherSealed seals plain under a key the ring does not have.
func otherSealed(t *testing.T, plain []byte) []byte {
	t.Helper()
	k := randBytes(32)
	ring, err := filecrypt.NewKeyring(map[string][]byte{filecrypt.KeyID(k): k})
	if err != nil {
		t.Fatal(err)
	}
	s, err := filecrypt.NewSealer(ring)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if _, err := b.ReadFrom(s.Reader(bytes.NewReader(plain))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// lookalikes: a person's files that are raw Orrby objects: ours, under an
// unknown key, damaged (cut).
func lookalikes(v *env) map[string][]byte {
	ours := v.sealed(randBytes(70_000))
	return map[string][]byte{
		"u-ours":    ours,
		"u-unknown": otherSealed(v.t, randBytes(3000)),
		"u-damaged": ours[:filecrypt.PayloadStart+5], // a size no object of ours has
	}
}

// TestPassUserFileLooksOurs (A-M5): sealed as they are in encrypting, left
// as they are in decrypting; each reads back the same.
func TestPassUserFileLooksOurs(t *testing.T) {
	v := newEnv(t)
	files := lookalikes(v)
	for k, b := range files {
		v.node(k, b, b, true)
	}
	v.start(filecrypt.StateEncrypting)
	v.run(handled(v, 3))
	if p := v.problems(); len(p) != 0 {
		t.Fatalf("problems %v", p)
	}
	v.checkAll(filecrypt.Ours)

	// Decrypting: the same files, stored as they are, stay as they are.
	w := newEnv(t)
	w.start(filecrypt.StateEncrypting) // empty: on at once
	files = lookalikes(w)
	for k, b := range files {
		w.node(k, b, b, true)
	}
	w.file("p-1", 1000)
	w.s3.mu.Lock()
	w.s3.set("p-1", w.sealed(w.plain["p-1"]))
	w.s3.mu.Unlock()
	w.start(filecrypt.StateDecrypting)
	w.run(handled(w, 4))
	if p := w.problems(); len(p) != 0 {
		t.Fatalf("decrypting: problems %v", p)
	}
	for k, b := range files {
		if !bytes.Equal(w.s3.raw(k), b) {
			t.Errorf("%s was changed by the decrypting pass", k)
		}
	}
	if !bytes.Equal(w.s3.raw("p-1"), w.plain["p-1"]) {
		t.Error("p-1 not decrypted")
	}
}

// TestPassServiceDown: Backoff (3 waits), then a probe that fails: pause
// service_down.
func TestPassServiceDown(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.s3.getErr = func(string, int) error { return storage.ErrUnavailable }
	v.s3.probeErr = storage.ErrUnavailable
	v.start(filecrypt.StateEncrypting)
	v.run(pausedFor("service_down"))
	if n := v.s3.gets["k-1"]; n != 4 {
		t.Fatalf("%d reads, want 4 (one, then three after the waits)", n)
	}
	if n := v.s3.probes.Load(); n != 1 {
		t.Fatalf("%d probes, want 1", n)
	}
}

func objectFault(t *testing.T, fault error) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.file("k-2", 10)
	v.s3.getErr = func(key string, _ int) error {
		if key == "k-1" {
			return fault
		}
		return nil
	}
	v.start(filecrypt.StateEncrypting)
	// A pass that ends with a blocking problem pauses itself (problems):
	// that is its final state, so wait for it instead of reading the row
	// in the moment before it.
	r := v.run(pausedFor("problems"))
	if r.ObjectsDone != 1 || r.ProblemsCount != 1 {
		t.Fatalf("objects done %d, problems %d, want 1 and 1: %+v", r.ObjectsDone, r.ProblemsCount, r)
	}
	if p := v.problems(); p["k-1"] != "read_failed" || len(p) != 1 {
		t.Fatalf("problems %v", p)
	}
	if v.classOf("k-2").Class != filecrypt.Ours {
		t.Fatal("the pass did not go on")
	}
}

// TestPassObjectDenied (B-B4): a policy denies one key; the bucket answers.
func TestPassObjectDenied(t *testing.T) {
	objectFault(t, errors.New("AccessDenied: Access Denied"))
}

// TestPassGlacierObject (B-B4): an archived object.
func TestPassGlacierObject(t *testing.T) {
	objectFault(t, errors.New("InvalidObjectState: The operation is not valid for the object's storage class"))
}

// TestPassObjectChangedTwice (B-B4): two ErrObjectChanged in a row: read_failed.
func TestPassObjectChangedTwice(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.s3.getErr = func(string, int) error { return storage.ErrObjectChanged }
	v.start(filecrypt.StateEncrypting)
	v.run(handled(v, 1))
	if p := v.problems(); p["k-1"] != "read_failed" {
		t.Fatalf("problems %v", p)
	}
	if n := v.s3.gets["k-1"]; n != 2 {
		t.Fatalf("%d reads, want 2", n)
	}
}

// TestPassDamagedMidStream (B-B4): a middle chunk damaged, in decrypting:
// damaged, the object left as it is.
func TestPassDamagedMidStream(t *testing.T) {
	v := newEnv(t)
	v.start(filecrypt.StateEncrypting) // empty: on
	plain := randBytes(200_000)
	stored := v.sealed(plain)
	stored[filecrypt.PayloadStart+filecrypt.SealedChunkSize+100] ^= 1 // chunk 1
	v.node("k-1", plain, stored, false)
	v.start(filecrypt.StateDecrypting)
	v.run(handled(v, 1))
	if p := v.problems(); p["k-1"] != "damaged" {
		t.Fatalf("problems %v", p)
	}
	if !bytes.Equal(v.s3.raw("k-1"), stored) {
		t.Fatal("k-1 was changed")
	}
}

// TestPassDeletedDuringCopy (V4 point 7): a file deleted while its
// temporary is written is not promoted; one deleted during its promotion
// is removed after it.
func TestPassDeletedDuringCopy(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 1000)
	v.file("k-2", 1000)
	v.file("k-3", 1000)
	drop := func(key string) {
		v.exec(`DELETE FROM nodes WHERE object_key = ?`, key)
		_ = v.s3.Delete(v.ctx, key)
	}
	v.s3.putTempHook = func(_ context.Context, key string) {
		if key == "k-1" {
			drop(key)
		}
	}
	v.s3.promoteHook = func(key string) {
		if key == "k-2" {
			drop(key)
		}
	}
	v.start(filecrypt.StateEncrypting)
	v.run(handled(v, 1))
	time.Sleep(50 * time.Millisecond) // the skipped keys are not counted
	if v.s3.raw("k-1") != nil || v.s3.raw("k-2") != nil {
		t.Fatalf("a deleted file came back: k-1 %v, k-2 %v", v.s3.raw("k-1") != nil, v.s3.raw("k-2") != nil)
	}
	if v.s3.promotes["k-1"] != 0 {
		t.Fatal("k-1 promoted after its deletion")
	}
	if len(v.problems()) != 0 || len(v.s3.temps) != 0 {
		t.Fatalf("problems %v, temporaries %d", v.problems(), len(v.s3.temps))
	}
}

// TestPassYieldsToBackup (écart 8): no object starts while a backup runs.
func TestPassYieldsToBackup(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.h.backup.Store(true)
	v.start(filecrypt.StateEncrypting)
	go func() {
		time.Sleep(100 * time.Millisecond)
		v.s3.mu.Lock()
		n := v.s3.gets["k-1"]
		v.s3.mu.Unlock()
		if n != 0 {
			t.Errorf("k-1 read %d times during the backup", n)
		}
		v.h.backup.Store(false)
	}()
	v.run(handled(v, 1))
	if v.classOf("k-1").Class != filecrypt.Ours {
		t.Fatal("k-1 not encrypted after the backup")
	}
}

// TestPassBackupDuringPromotion (B-B8): a backup that starts between the
// reading back and the promotion: the temporary goes, the object is taken
// again after the backup.
func TestPassBackupDuringPromotion(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	first := true
	v.e.at = func(step, key string) bool {
		if step == "gone" && key == "k-1" && first {
			first = false
			v.h.backup.Store(true)
			go func() {
				time.Sleep(50 * time.Millisecond)
				v.h.backup.Store(false)
			}()
		}
		return false
	}
	v.s3.promoteHook = func(string) {
		if v.h.backup.Load() {
			t.Error("a promotion during the backup")
		}
	}
	v.start(filecrypt.StateEncrypting)
	v.run(handled(v, 1))
	if v.classOf("k-1").Class != filecrypt.Ours || v.s3.promotes["k-1"] != 1 {
		t.Fatalf("k-1: class %v, promoted %d times", v.classOf("k-1").Class, v.s3.promotes["k-1"])
	}
}

// TestPauseResumeQuick (B-B5): pause then resume while two objects are in
// their PutTemp: the resume waits for them; never two PutTemp of one key.
func TestPauseResumeQuick(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 1000)
	v.file("k-2", 1000)
	gate := make(chan struct{})
	var once bool
	v.s3.putTempHook = func(_ context.Context, key string) {
		v.s3.mu.Lock()
		wait := !once
		v.s3.mu.Unlock()
		if wait {
			<-gate // a part in flight finishes, whatever the context
		}
	}
	v.start(filecrypt.StateEncrypting)
	ctx, cancel := context.WithCancel(v.ctx)
	defer cancel()
	go v.e.Run(ctx)
	deadline := time.Now().Add(limit())
	for {
		v.s3.mu.Lock()
		n := v.s3.putTempNow["k-1"] + v.s3.putTempNow["k-2"]
		v.s3.mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the two objects did not start")
		}
		time.Sleep(time.Millisecond)
	}
	// The pause gives up waiting once the row is paused (a request that
	// ends): the two objects are still in their PutTemp.
	short, stop := context.WithCancel(v.ctx)
	paused := make(chan error, 1)
	go func() { paused <- v.e.Pause(short) }()
	for v.row().Paused == 0 {
		if time.Now().After(deadline) {
			t.Fatal("not paused")
		}
		time.Sleep(time.Millisecond)
	}
	stop()
	if err := <-paused; err != nil {
		t.Fatal(err)
	}
	resumed := make(chan error, 1)
	go func() { resumed <- v.e.Resume(v.ctx) }()
	select {
	case err := <-resumed:
		t.Fatalf("Resume returned (%v) while two objects were still in their PutTemp", err)
	case <-time.After(200 * time.Millisecond):
	}
	v.s3.mu.Lock()
	once = true
	v.s3.mu.Unlock()
	close(gate)
	if err := <-resumed; err != nil {
		t.Fatal(err)
	}
	for v.count(`SELECT COUNT(*) FROM files_crypt_keys`) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("not done: %+v", v.row())
		}
		time.Sleep(2 * time.Millisecond)
	}
	if v.s3.doublePut.Load() {
		t.Fatal("two PutTemp of one key at once")
	}
	cancel()
	_ = v.e.waitObjects(v.ctx)
}

// TestPassKeyLocked: a locked ring pauses key_locked; the key back (a
// Crypt.Load that succeeds), the pass resumes alone.
func TestPassKeyLocked(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.start(filecrypt.StateEncrypting)
	v.h.crypt.SetRing(nil)
	v.run(pausedFor("key_locked"))
	if v.s3.promotes["k-1"] != 0 {
		t.Fatal("promoted with a locked ring")
	}
	v.load()
	v.run(func(r store.FilesCrypt) bool { return r.Paused == 0 && handled(v, 1)(r) })
	if r := v.row(); r.Paused != 0 || v.classOf("k-1").Class != filecrypt.Ours {
		t.Fatalf("row %+v, class %v", r, v.classOf("k-1").Class)
	}
}

// TestPassPromotePinned: a temporary rewritten between its check and its
// promotion is never promoted (the promotion is pinned on the ETag the
// check read): tried once more, then mismatch; the original stays.
func TestPassPromotePinned(t *testing.T) {
	v := newEnv(t)
	orig := v.file("k-1", 100_000)
	v.file("k-2", 10)
	v.s3.promoteHook = func(key string) {
		if key != "k-1" {
			return
		}
		v.s3.mu.Lock()
		defer v.s3.mu.Unlock()
		tmp := v.s3.temps[key]
		tmp.data = append([]byte("rewritten "), tmp.data...)
		v.s3.temps[key] = tmp
	}
	v.start(filecrypt.StateEncrypting)
	v.run(handled(v, 2))
	if p := v.problems(); p["k-1"] != "mismatch" || len(p) != 1 {
		t.Fatalf("problems %v", p)
	}
	if !bytes.Equal(v.s3.raw("k-1"), orig) {
		t.Fatal("a temporary rewritten after its check was promoted")
	}
	if n := v.s3.promotes["k-1"]; n != 2 {
		t.Fatalf("%d promotions of k-1, want 2", n)
	}
	if v.classOf("k-2").Class != filecrypt.Ours {
		t.Fatal("k-2 not encrypted")
	}
}

// TestPassVersionGuards: the pass deletes a replaced version as the
// bucket's guards say (VersionAction), read once a round, not once an
// object; a version kept by the guards counts in versions_kept.
func TestPassVersionGuards(t *testing.T) {
	const n = 4
	for _, c := range []struct {
		name             string
		versioned        bool
		guards           *storage.BucketGuards
		removed, kept    int64
		oldLeftPerObject int
	}{
		{"not versioned", false, &storage.BucketGuards{Versioning: filecrypt.VersioningOff}, 0, 0, 0},
		{"versioned, may delete", true, &storage.BucketGuards{Versioning: filecrypt.VersioningEnabled, CanDeleteVersions: true}, n, 0, 0},
		{"versioned, may not delete", true, &storage.BucketGuards{Versioning: filecrypt.VersioningEnabled}, 0, n, 1},
		{"suspended, may delete", true, &storage.BucketGuards{Versioning: filecrypt.VersioningSuspended, CanDeleteVersions: true}, n, 0, 0},
		{"unknown", true, &storage.BucketGuards{Versioning: filecrypt.VersioningUnknown, CanDeleteVersions: true}, 0, n, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := newEnv(t)
			v.s3.versioned, v.s3.guards = c.versioned, c.guards
			keys := make([]string, n)
			for i := range keys {
				keys[i] = fmt.Sprintf("g-%d", i)
				v.file(keys[i], 1000+i)
			}
			v.start(filecrypt.StateEncrypting)
			v.run(handled(v, n))
			r := v.row()
			if r.VersionsRemoved != c.removed || r.VersionsKept != c.kept {
				t.Fatalf("versions removed %d, kept %d, want %d, %d", r.VersionsRemoved, r.VersionsKept, c.removed, c.kept)
			}
			v.checkAll(filecrypt.Ours)
			v.s3.mu.Lock()
			for _, k := range keys {
				if got := len(v.s3.old[k]); got != c.oldLeftPerObject {
					t.Errorf("%s: %d old versions left, want %d", k, got, c.oldLeftPerObject)
				}
			}
			v.s3.mu.Unlock()
			if reads := v.s3.guardsReads.Load(); reads < 1 || reads >= n {
				t.Errorf("the guards were read %d times for %d objects: once a round", reads, n)
			}
		})
	}
}

// TestPassTotalsFollowNewFiles: twenty files written while the pass is
// paused are handled once it resumes. At every reading of the state done
// stays within the total, and at the end the two are equal (objects and
// bytes).
// TestPassTotalsHoldFilesWrittenDuringARound: files written while a round
// runs, with keys the same round still reaches, are handled in it; the
// progress written after each object keeps the total at least what is done.
func TestPassTotalsHoldFilesWrittenDuringARound(t *testing.T) {
	v := newEnv(t)
	v.e.t.PassLot = 4
	v.e.t.PassWorkers = 1
	v.e.t.ProgressEvery = 0
	for i := range 10 {
		v.file(fmt.Sprintf("a-%02d", i), 1000+i)
	}
	var added, checked atomic.Bool
	var seenDone, seenTotal atomic.Int64
	v.e.at = func(step, key string) bool {
		if step != "get" {
			return false
		}
		if key == "a-00" && added.CompareAndSwap(false, true) {
			for i := range 10 {
				v.file(fmt.Sprintf("z-%02d", i), 3000+i)
			}
		}
		if key == "z-09" && checked.CompareAndSwap(false, true) {
			if row, err := v.h.q.GetFilesCrypt(context.Background()); err == nil {
				seenDone.Store(row.ObjectsDone)
				seenTotal.Store(row.ObjectsTotal)
			}
		}
		return false
	}
	v.start(filecrypt.StateEncrypting)
	r := v.run(func(r store.FilesCrypt) bool { return r.State == string(filecrypt.StateOn) })
	if !checked.Load() {
		t.Fatal("the round never reached z-09")
	}
	if d, tot := seenDone.Load(), seenTotal.Load(); d != 19 || tot < d {
		t.Errorf("at the last object of the round: objects %d/%d, want 19 done and the total at least that", d, tot)
	}
	if r.ObjectsDone != 20 || r.ObjectsTotal != 20 {
		t.Errorf("objects %d/%d, want 20/20", r.ObjectsDone, r.ObjectsTotal)
	}
}

func TestPassTotalsFollowNewFiles(t *testing.T) {
	v := newEnv(t)
	for i := range 20 {
		v.file(fmt.Sprintf("before-%02d", i), 1000+i)
	}
	v.start(filecrypt.StateEncrypting)
	if err := v.e.Pause(v.ctx); err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		v.file(fmt.Sprintf("during-%02d", i), 2000+i)
	}
	// The total is counted again when the round starts, before the first
	// object: read at the first object, it already holds the 20 new files
	// (a cap on done alone would show 20 there, then grow one by one).
	var firstTotal atomic.Int64
	firstTotal.Store(-1)
	v.e.at = func(step, _ string) bool {
		if step == "get" && firstTotal.Load() < 0 {
			if row, err := v.h.q.GetFilesCrypt(context.Background()); err == nil {
				firstTotal.CompareAndSwap(-1, row.ObjectsTotal)
			}
		}
		return false
	}
	resumed := false
	r := v.run(func(r store.FilesCrypt) bool {
		if r.ObjectsDone > r.ObjectsTotal || r.BytesDone > r.BytesTotal {
			t.Fatalf("done passes total: objects %d/%d, bytes %d/%d", r.ObjectsDone, r.ObjectsTotal, r.BytesDone, r.BytesTotal)
		}
		if !resumed {
			resumed = true
			if err := v.e.Resume(v.ctx); err != nil {
				t.Fatal(err)
			}
			return false
		}
		return r.State == string(filecrypt.StateOn)
	})
	if r.ObjectsDone != 40 || r.ObjectsTotal != 40 {
		t.Errorf("objects %d/%d, want 40/40", r.ObjectsDone, r.ObjectsTotal)
	}
	if got := firstTotal.Load(); got != 40 {
		t.Errorf("total at the first object after the resume = %d, want 40", got)
	}
	if r.BytesDone != r.BytesTotal || r.BytesTotal == 0 {
		t.Errorf("bytes %d/%d, want equal and not zero", r.BytesDone, r.BytesTotal)
	}
}
