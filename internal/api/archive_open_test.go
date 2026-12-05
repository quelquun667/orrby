package api

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// trapArchives makes, in dir, a named pipe, a folder and a link named like
// archives, and a real archive; it returns their names.
func trapArchives(t *testing.T, dir string) (fifo, folder, link, real string) {
	t.Helper()
	fifo, folder, link, real = "x.orrby", "y.orrby", "z.orrby", "r.orrby"
	if err := syscall.Mkfifo(filepath.Join(dir, fifo), 0o600); err != nil {
		t.Skipf("no named pipe here: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, folder), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, real), []byte("FAKE"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, real), filepath.Join(dir, link)); err != nil {
		t.Fatal(err)
	}
	return fifo, folder, link, real
}

// notBlocked fails the test when f does not return in time: an open that waits
// for a writer on a named pipe.
func notBlocked(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("%s: still waiting after 3 s", what)
	}
}

// An archive is opened without waiting and only when it is a regular file:
// a named pipe or a folder named x.orrby is refused at once, a link is not
// followed.
func TestOpenArchiveFileRefusesWhatIsNotAFile(t *testing.T) {
	dir := t.TempDir()
	fifo, folder, link, real := trapArchives(t, dir)
	for _, name := range []string{fifo, folder, link} {
		notBlocked(t, name, func() {
			f, info, err := openArchiveFile(filepath.Join(dir, name))
			if err == nil {
				_ = f.Close()
				t.Errorf("%s opened: %v", name, info.Mode())
			}
			if name != link && !errors.Is(err, errNotArchiveFile) {
				t.Errorf("%s: %v, want errNotArchiveFile", name, err)
			}
		})
	}
	f, info, err := openArchiveFile(filepath.Join(dir, real))
	if err != nil || info.Size() != 4 {
		t.Fatalf("a real archive: %v, %v", info, err)
	}
	_ = f.Close()
	notBlocked(t, "openRestoreSource", func() {
		if f, err := openRestoreSource(filepath.Join(dir, fifo)); err == nil {
			_ = f.Close()
			t.Error("openRestoreSource opened a named pipe")
		}
	})
}

// Administration > Backup never waits on a named pipe of the folder, and
// answers 404 for it and for a folder.
func TestAdminBackupArchiveRefusesAPipeAndAFolder(t *testing.T) {
	b := newBackupEnv(t)
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fifo, folder, link, real := trapArchives(t, b.dir)
	for _, name := range []string{fifo, folder, link} {
		notBlocked(t, name, func() {
			rec := b.do(http.MethodGet, "/api/v1/admin/backup/archives/"+name, nil, withCookie(b.admin))
			wantStatus(t, rec, http.StatusNotFound)
		})
	}
	rec := b.do(http.MethodGet, "/api/v1/admin/backup/archives/"+real, nil, withCookie(b.admin))
	wantStatus(t, rec, http.StatusOK)
	if rec.Body.String() != "FAKE" {
		t.Errorf("body = %q", rec.Body.String())
	}
}
