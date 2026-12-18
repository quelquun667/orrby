package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestBackupEncryptedServer (MinIO, the crossings, "Server backup"): a
// server whose files are encrypted in the bucket (state on, the pass done)
// makes a backup with a passphrase. The archive, read as orrby backup check
// and the restore read it, holds every file in the clear, byte for byte,
// none of them sealed, and its encryption line says the state on.
func TestBackupEncryptedServer(t *testing.T) {
	e, admin := newCryptEnv(t, storage.KindS3, minioCryptBackend(t))
	crypt := e.srv.factory.Crypt()
	cryptRing(t, crypt)
	crypt.SetState(filecrypt.StateOn)
	_ = e.cryptOn(admin) // a files key made by the route, the pass done
	var spaceID int64
	if err := e.db.QueryRowContext(t.Context(), `SELECT id FROM spaces ORDER BY id LIMIT 1`).Scan(&spaceID); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{} // object key -> its bytes in the clear
	for i, size := range []int{17, 65536, 3*65536 + 5} {
		content := make([]byte, size)
		if _, err := rand.Read(content); err != nil {
			t.Fatal(err)
		}
		name := "crypt-backup-" + strconv.Itoa(i) + ".bin"
		e.putFile(spaceID, name, content)
		files[keyOf(name)] = content
	}
	// The bucket holds them sealed: the backup has something to undo.
	cur, _ := e.srv.blobs.Current()
	rawView := cur.(storage.RawProvider).RawObjects()
	for key := range files {
		obj, err := rawView.GetRaw(t.Context(), key)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(obj.Body)
		_ = obj.Body.Close()
		if err != nil || !bytes.HasPrefix(b, []byte(sealedPrefix)) {
			t.Fatalf("%s is not sealed in the bucket (%v)", key, err)
		}
	}

	// The server key goes into the archive (newCryptEnv names no path).
	keyPath := filepath.Join(t.TempDir(), "secret.key")
	if err := os.WriteFile(keyPath, []byte("a fake server key, not a real one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.srv.secretKeyPath = keyPath
	const pass = "a long enough passphrase"
	rec := e.do(http.MethodPost, "/api/v1/admin/backup", url.Values{"passphrase": {pass}}.Encode(),
		withCookie(admin), withHeader("Content-Type", "application/x-www-form-urlencoded"))
	wantStatus(t, rec, http.StatusOK)
	archive := rec.Body.Bytes()

	// orrby backup check's path: the whole archive verified, its line.
	m, end, err := serverbackup.Check(t.Context(), bytes.NewReader(archive), pass, nil)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if end.MissingCount != 0 || end.Objects < int64(len(files)) {
		t.Fatalf("end %+v, want at least %d objects and none missing", end, len(files))
	}
	if m.FilesCrypt != string(filecrypt.StateOn) {
		t.Fatalf("manifest files_crypt %q, want on", m.FilesCrypt)
	}
	if got := serverbackup.FilesLine(m, false, ""); got != serverbackup.FilesLineEncryptedAfter {
		t.Errorf("the line for a bucket: %q, want %q", got, serverbackup.FilesLineEncryptedAfter)
	}
	if got := serverbackup.FilesLine(m, true, ""); got != serverbackup.FilesLineClearOnThisDisk {
		t.Errorf("the line for a disk: %q, want %q", got, serverbackup.FilesLineClearOnThisDisk)
	}

	// The objects of the archive, read by the same reader into a folder.
	dir := t.TempDir()
	filesDir := filepath.Join(dir, "files")
	target := serverbackup.Target{DataDir: dir, KnownSchema: m.Schema,
		Storage: func(context.Context, string, []byte) (storage.Storage, error) {
			return storage.NewLocal(filesDir)
		}}
	if _, _, err := serverbackup.Restore(t.Context(), bytes.NewReader(archive), pass, target, nil); err != nil {
		t.Fatalf("restore into a folder: %v", err)
	}
	restored, err := storage.NewLocal(filesDir)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range files {
		obj, err := restored.Open(t.Context(), key)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		got, err := io.ReadAll(obj)
		_ = obj.Close()
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: %d bytes in the archive, not the %d sent (%v)", key, len(got), len(want), err)
		}
	}
	sealed := 0
	err = filepath.WalkDir(filesDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path) //nolint:gosec // G304: the test's folder
		if err != nil {
			return err
		}
		if bytes.HasPrefix(b, []byte(sealedPrefix)) {
			sealed++
		}
		return nil
	})
	if err != nil || sealed != 0 {
		t.Fatalf("%d objects of the archive are sealed (%v), want none", sealed, err)
	}
}

// sealedPrefix opens every sealed object (written out, not agecrypt.Magic).
const sealedPrefix = "age-encryption.org/v1"
