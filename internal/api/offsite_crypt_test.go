package api

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/serverbackup"
)

// openArchive writes a real backup without a passphrase in the folder.
func (o *offsiteEnv) openArchive(d int) string {
	o.t.Helper()
	copyPath, err := serverbackup.Snapshot(o.t.Context(), o.db, o.t.TempDir())
	if err != nil {
		o.t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, _, err := serverbackup.WriteOpen(o.t.Context(), &buf, serverbackup.Source{DatabaseCopy: copyPath,
		SecretKey: []byte("a key of the test"), Storage: o.srv.storage, OrrbyVersion: "1.12.0"}, nil); err != nil {
		o.t.Fatal(err)
	}
	name := serverbackup.FileName(o.clock.AddDate(0, 0, d-30))
	if err := os.WriteFile(filepath.Join(o.dir, name), buf.Bytes(), 0o600); err != nil {
		o.t.Fatal(err)
	}
	return name
}

// TestOffsiteRefusesOpenArchiveWhenEncrypted (A-F-e): while the files are
// encrypted, an archive without a passphrase is not sent.
func TestOffsiteRefusesOpenArchiveWhenEncrypted(t *testing.T) {
	o := newOffsiteEnv(t)
	name := o.openArchive(1)
	o.srv.factory.Crypt().SetState(filecrypt.StateOn)
	wantStatus(t, o.put(offsiteBody(true, 3, "orrby-backups/")), http.StatusOK)
	if _, ok := o.bucket.objs[name]; ok {
		t.Fatal("an archive without a passphrase was sent while the files are encrypted")
	}
	if last := o.last(); last.OK {
		t.Errorf("the copy says ok: %+v", last)
	}
}

// TestOffsiteSendsOpenArchiveWhenOff: in off, it is sent as before, and
// the encryption's check then sees it (TestCheckOffsiteUnprotectedSent).
func TestOffsiteSendsOpenArchiveWhenOff(t *testing.T) {
	o := newOffsiteEnv(t)
	name := o.openArchive(1)
	wantStatus(t, o.put(offsiteBody(true, 3, "orrby-backups/")), http.StatusOK)
	if _, ok := o.bucket.objs[name]; !ok {
		t.Fatal("not sent in off")
	}
}

// TestCheckOffsiteUnprotectedSent (A-F-e): the copy is turned off, but an
// archive without a passphrase was sent before: still unprotected.
func TestCheckOffsiteUnprotectedSent(t *testing.T) {
	o := newOffsiteEnv(t)
	o.openArchive(1)
	wantStatus(t, o.put(offsiteBody(true, 3, "orrby-backups/")), http.StatusOK)
	wantStatus(t, o.put(offsiteBody(false, 3, "orrby-backups/")), http.StatusOK)
	if !o.srv.offsiteUnprotected(t.Context()) {
		t.Fatal("an archive without a passphrase already sent is not seen")
	}
}
