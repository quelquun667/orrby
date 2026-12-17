package api

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"io"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// newRing is a keyring of one key drawn at random, and its id.
func newRing(t *testing.T) (*filecrypt.Keyring, string, []byte) {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	id := filecrypt.KeyID(key)
	ring, err := filecrypt.NewKeyring(map[string][]byte{id: key})
	if err != nil {
		t.Fatal(err)
	}
	return ring, id, key
}

// cryptOf is a Crypt in state st with ring.
func cryptOf(st filecrypt.State, ring *filecrypt.Keyring) *storage.Crypt {
	c := storage.NewCrypt()
	c.SetState(st)
	c.SetRing(ring)
	return c
}

// restoreOne does what the restore does for one object of the archive
// (plain bytes) on the restored bucket st, whose Crypt is c: kept or
// written again. It returns whether it was kept, then checks that st
// serves the plain bytes.
func restoreOne(t *testing.T, st storage.Storage, c *storage.Crypt, key string, plain []byte) bool {
	t.Helper()
	ctx := t.Context()
	key = restoreKey(key)
	keep, err := serverbackup.KeepOnRestore(ctx, keepOurs(st, st, c), key, int64(len(plain)))
	if err != nil {
		t.Fatalf("%s: the restore stops: %v", key, err)
	}
	if !keep {
		if _, err := st.Put(ctx, key, bytes.NewReader(plain)); err != nil {
			t.Fatalf("%s: put: %v", key, err)
		}
	}
	obj, err := st.Open(ctx, key)
	if err != nil {
		t.Fatalf("%s: open after the restore: %v", key, err)
	}
	defer func() { _ = obj.Close() }()
	got, err := io.ReadAll(obj)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("%s: read after the restore: %d bytes, %v; want the plain bytes", key, len(got), err)
	}
	return keep
}

// rawClass is the class of the object as stored.
func rawClass(t *testing.T, st storage.Storage, ring *filecrypt.Keyring, key string) filecrypt.Kind {
	t.Helper()
	raw, err := st.(storage.RawProvider).RawObjects().GetRaw(t.Context(), restoreKey(key))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Body.Close() }()
	b, _ := io.ReadAll(raw.Body)
	return filecrypt.Classify(b, raw.Size, ring)
}

func put(t *testing.T, st storage.Storage, key string, b []byte) {
	t.Helper()
	if _, err := st.Put(t.Context(), restoreKey(key), bytes.NewReader(b)); err != nil {
		t.Fatal(err)
	}
}

// restoreKey is a valid object key named after name.
func restoreKey(name string) string { return uuid.NewSHA1(uuid.NameSpaceOID, []byte(name)).String() }

func plainOf(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

// TestRestoreBeforeEncryption (V5): a backup made before the encryption
// (restored database off) over a bucket whose objects are sealed: each one
// has another raw size and is written again in the clear.
func TestRestoreBeforeEncryption(t *testing.T) {
	t.Parallel()
	backend := minioCryptBackend(t)
	ring, _, _ := newRing(t)
	sealed := backend(storage.NewFactory(cryptOf(filecrypt.StateOn, ring)))
	restored := cryptOf(filecrypt.StateOff, nil)
	st := backend(storage.NewFactory(restored))
	plain := plainOf(70_000)
	put(t, sealed, "report", plain)
	if restoreOne(t, st, restored, "report", plain) {
		t.Fatal("a sealed object was kept by a restore in off")
	}
	if k := rawClass(t, st, ring, "report"); k.Class != filecrypt.Plain {
		t.Fatalf("stored as %v, want plain", k.Class)
	}
}

// TestRestoreEncryptedArchive (V5): a backup made in state on, restored
// with its database and key: the Crypt is loaded from the restored
// database; a missing object is written sealed under the restored key, an
// object already sealed under it with the plain size is kept.
func TestRestoreEncryptedArchive(t *testing.T) {
	t.Parallel()
	backend := minioCryptBackend(t)
	e, _ := newCryptEnv(t, storage.KindLocal, nil)
	ctx := t.Context()
	ring, id, key := newRing(t)
	if err := e.srv.secrets.Put(ctx, filesKeySecret(id), secrets.NewValue(base64.StdEncoding.EncodeToString(key))); err != nil {
		t.Fatal(err)
	}
	for _, st := range []string{"encrypting", "on"} {
		e.exec(`UPDATE files_crypt SET key_id = ?, state = ?`, id, st)
	}
	restored, err := loadRestoredCrypt(ctx, store.New(e.db), e.srv.secrets)
	if err != nil || restored.State() != filecrypt.StateOn {
		t.Fatalf("loaded %v, %v", restored, err)
	}
	st := backend(storage.NewFactory(restored))
	plainA, plainB := plainOf(100), plainOf(65_740)
	put(t, st, "b", plainB)
	if restoreOne(t, st, restored, "a", plainA) {
		t.Fatal("a missing object was kept")
	}
	if !restoreOne(t, st, restored, "b", plainB) {
		t.Fatal("an object sealed under the restored key was written again")
	}
	for _, k := range []string{"a", "b"} {
		if c := rawClass(t, st, ring, k); c.Class != filecrypt.Ours || c.KeyID != id {
			t.Errorf("%s stored as %+v, want ours under the restored key", k, c)
		}
	}
}

// TestRestoreOverOtherKey (A-B1): a backup made under K1, restored on the
// same bucket after the files were turned off and on again under K2. The
// objects of K2 (same plain size), a damaged one and a plain one are
// written again under K1; one of K1 is kept; the restore never stops, and
// every file reads.
func TestRestoreOverOtherKey(t *testing.T) {
	t.Parallel()
	backend := minioCryptBackend(t)
	k1, id1, _ := newRing(t)
	k2, _, _ := newRing(t)
	restored := cryptOf(filecrypt.StateOn, k1)
	st := backend(storage.NewFactory(restored))
	other := backend(storage.NewFactory(cryptOf(filecrypt.StateOn, k2)))
	clear := backend(storage.NewFactory(cryptOf(filecrypt.StateOff, nil)))
	files := map[string][]byte{"k2": plainOf(66_000), "damaged": plainOf(500), "plain": plainOf(300), "k1": plainOf(1_000)}
	put(t, other, "k2", files["k2"])
	put(t, clear, "damaged", []byte("age-encryption.org/v1\n-> orrby"))
	put(t, clear, "plain", files["plain"])
	put(t, st, "k1", files["k1"])
	for key, wantKeep := range map[string]bool{"k2": false, "damaged": false, "plain": false, "k1": true} {
		if got := restoreOne(t, st, restored, key, files[key]); got != wantKeep {
			t.Errorf("%s kept = %v, want %v", key, got, wantKeep)
		}
		if c := rawClass(t, st, k1, key); c.Class != filecrypt.Ours || c.KeyID != id1 {
			t.Errorf("%s stored as %+v, want ours under K1", key, c)
		}
	}
}

// restoredRow reads files_crypt and whether the key is still in the vault.
func restoredRow(t *testing.T, e *testEnv, id string) (store.FilesCrypt, int) {
	t.Helper()
	row := e.cryptRow()
	var keys int
	if err := e.db.QueryRowContext(t.Context(), `SELECT count(*) FROM secrets WHERE name = ?`, filesKeySecret(id)).Scan(&keys); err != nil {
		t.Fatal(err)
	}
	return row, keys
}

// toLocalCase restores a database whose files are in the states steps (the
// last one is the archive's) to the local disk: the state ends off, the key
// is gone from the vault, one journal line.
func toLocalCase(t *testing.T, steps []string, pause string) {
	t.Helper()
	e, _ := newCryptEnv(t, storage.KindLocal, nil)
	ctx := t.Context()
	_, id, key := newRing(t)
	if err := e.srv.secrets.Put(ctx, filesKeySecret(id), secrets.NewValue(base64.StdEncoding.EncodeToString(key))); err != nil {
		t.Fatal(err)
	}
	for _, st := range steps {
		e.exec(`UPDATE files_crypt SET key_id = ?, state = ?`, id, st)
	}
	if pause != "" {
		e.exec(`UPDATE files_crypt SET paused = 1, pause_reason = ?`, pause)
	}
	if err := restoredToLocal(ctx, e.db, time.Unix(1_800_000_000, 0)); err != nil {
		t.Fatalf("%v: %v", steps, err)
	}
	row, keys := restoredRow(t, e, id)
	if row.State != "off" || row.KeyID != "" || row.Paused != 0 || row.PauseReason != "" || keys != 0 {
		t.Fatalf("%v: state %q key %q paused %d %q, %d keys in the vault; want off, no key", steps, row.State, row.KeyID,
			row.Paused, row.PauseReason, keys)
	}
	var lines int
	if err := e.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action = 'storage.files_decryption_finished'
		AND details LIKE '%restored_to_local%'`).Scan(&lines); err != nil || lines != 1 {
		t.Fatalf("%v: %d journal lines, %v", steps, lines, err)
	}
}

// TestRestoreToLocalTurnsOff (V5, B-B11): an archive in on, or in a pass,
// restored to the local disk turns the files' encryption off.
func TestRestoreToLocalTurnsOff(t *testing.T) {
	t.Parallel()
	toLocalCase(t, []string{"encrypting", "on"}, "")
	toLocalCase(t, []string{"encrypting"}, "")
	toLocalCase(t, []string{"encrypting", "on", "decrypting"}, "")
	e, _ := newCryptEnv(t, storage.KindLocal, nil)
	if err := restoredToLocal(t.Context(), e.db, time.Now()); err != nil || e.cryptRow().State != "off" {
		t.Fatalf("off stays off: %v", err)
	}
}

// TestRestoreToLocalPausedArchive (B-B11): an archive taken during a pass
// paused for problems is turned off too.
func TestRestoreToLocalPausedArchive(t *testing.T) {
	t.Parallel()
	toLocalCase(t, []string{"encrypting"}, "problems")
	toLocalCase(t, []string{"encrypting", "on", "decrypting"}, "admin")
}
