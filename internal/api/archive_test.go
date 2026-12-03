package api

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/archive"
	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/storage"
)

func archivePath(id string) string { return "/api/v1/nodes/" + id + "/archive" }

// testZip is a ZIP of the named entries ("/" at the end: a folder), each
// holding its own name.
func testZip(t testing.TB, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, name := range names {
		fw, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Date(2025, 3, 1, 10, 0, 0, 0, time.UTC)})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(name, "/") {
			if _, err := io.WriteString(fw, name); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// testTarGz is a TAR.GZ of n small files.
func testTarGz(t testing.TB, n int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for i := range n {
		data := "file " + strconv.Itoa(i)
		if err := tw.WriteHeader(&tar.Header{Name: "dir/f" + strconv.Itoa(i) + ".txt", Typeflag: tar.TypeReg, Mode: 0o644,
			Size: int64(len(data)), ModTime: time.Unix(1_700_000_000, 0)}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// writeCounter is a storage that counts the writes and deletes made while
// archives are listed: there must be none.
type writeCounter struct {
	storage.Storage
	writes atomic.Int64
}

func (w *writeCounter) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	w.writes.Add(1)
	return w.Storage.Put(ctx, key, r)
}

func (w *writeCounter) Delete(ctx context.Context, key string) error {
	w.writes.Add(1)
	return w.Storage.Delete(ctx, key)
}

// addArchive stores data as a file of alex's space, of type mime.
func (f *filesTest) addArchive(id, name string, data []byte, mime string) {
	f.t.Helper()
	f.addFile(id, f.alexSpace, "", name, string(data))
	f.exec(`UPDATE nodes SET mime = ? WHERE id = ?`, mime, id)
}

func (f *filesTest) listing(cookie *http.Cookie, id string) archive.Listing {
	f.t.Helper()
	rec := f.do(http.MethodGet, archivePath(id), nil, withCookie(cookie))
	wantStatus(f.t, rec, http.StatusOK)
	if cc := rec.Header().Get("Cache-Control"); cc != "private, no-cache" {
		f.t.Errorf("Cache-Control = %q", cc)
	}
	return decodeAs[archive.Listing](f.t, rec)
}

func TestArchiveRoute(t *testing.T) {
	t.Parallel()
	f := newFilesTest(t)
	f.addArchive("z1", "Photos.zip", testZip(t, "Photos 2025/", "Photos 2025/IMG_0001.jpg", "README.txt"), "application/zip")
	f.addArchive("t1", "site.tar.gz", testTarGz(t, 3), "application/gzip")
	f.addArchive("z2", "export.ZIP", testZip(t, "a.txt"), "") // no type: the name decides

	l := f.listing(f.alexC, "z1")
	if l.Format != archive.ZIP || l.Truncated || l.Encrypted || len(l.Entries) != 3 {
		t.Fatalf("zip listing = %+v", l)
	}
	if e := l.Entries[0]; e.Name != "Photos 2025" || !e.IsDir || e.Size != 0 {
		t.Errorf("folder entry = %+v", e)
	}
	if e := l.Entries[1]; e.Name != "Photos 2025/IMG_0001.jpg" || e.IsDir || e.Size != 24 ||
		e.ModifiedAt == nil || *e.ModifiedAt != "2025-03-01T10:00:00Z" {
		t.Errorf("file entry = %+v", e)
	}
	if l := f.listing(f.alexC, "t1"); l.Format != archive.TARGZ || len(l.Entries) != 3 || l.Entries[2].Name != "dir/f2.txt" {
		t.Errorf("tar.gz listing = %+v", l)
	}
	if l := f.listing(f.alexC, "z2"); len(l.Entries) != 1 {
		t.Errorf("untyped zip listing = %+v", l)
	}

	// The JSON is the contract's, field for field; entries is [] when empty.
	f.addArchive("z3", "empty.zip", testZip(t), "application/zip")
	rec := f.do(http.MethodGet, archivePath("z3"), nil, withCookie(f.alexC))
	if got := strings.TrimSpace(rec.Body.String()); got != `{"format":"zip","entries":[],"truncated":false,"encrypted":false}` {
		t.Errorf("empty zip body = %s", got)
	}
	rec = f.do(http.MethodGet, archivePath("z1"), nil, withCookie(f.alexC))
	if !strings.Contains(rec.Body.String(), `{"name":"Photos 2025","size":0,"isDir":true,"modifiedAt":"2025-03-01T10:00:00Z","encrypted":false}`) {
		t.Errorf("zip body = %s", rec.Body.String())
	}
}

// Read access, as for the content: someone else's file, a missing one and
// a trashed one are 404, whatever they hold.
func TestArchiveAccess(t *testing.T) {
	t.Parallel()
	f := newFilesTest(t)
	f.addFile("adm", f.adminSpace, "", "admin.zip", string(testZip(t, "secret.txt")))
	f.addArchive("gone", "gone.zip", testZip(t, "a"), "application/zip")
	f.exec(`UPDATE nodes SET deleted_at = 1, trash_batch = 'b' WHERE id = 'gone'`)
	for _, id := range []string{"adm", "missing", "gone"} {
		wantError(t, f.do(http.MethodGet, archivePath(id), nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	}
	// No session: 401 before anything.
	wantStatus(t, f.do(http.MethodGet, archivePath("adm"), nil), http.StatusUnauthorized)

	// Drop only (upload into a folder): nothing to read.
	f.newTeamSpace()
	f.addNode("inbox", 200, "", "Inbox", true)
	f.cutInheritance("inbox")
	f.grant("inbox", "drop")
	f.addFile("dropped", 200, "inbox", "dropped.zip", string(testZip(t, "a")))
	wantError(t, f.do(http.MethodGet, archivePath("dropped"), nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	// The admin, who can read it, can list it.
	if l := f.listing(f.adminC, "dropped"); len(l.Entries) != 1 {
		t.Errorf("admin listing = %+v", l)
	}
}

func TestArchiveUnsupported(t *testing.T) {
	t.Parallel()
	f := newFilesTest(t)
	f.addNode("folder", f.alexSpace, "", "Archives.zip", true)
	f.addArchive("txt", "notes.txt", []byte("plain text"), "text/plain")
	f.addArchive("7z", "site.7z", []byte("7z\xbc\xaf\x27\x1c"), "application/x-7z-compressed")
	f.addArchive("gz", "data.csv.gz", testTarGz(t, 1), "application/gzip") // a lone .gz
	f.addArchive("fake", "fake.zip", []byte(strings.Repeat("not a zip ", 100)), "application/zip")
	f.addArchive("notgz", "fake.tar.gz", []byte(strings.Repeat("not gzip ", 100)), "application/gzip")
	z := testZip(t, "a.txt", "b.txt")
	f.addArchive("cut", "cut.zip", z[:len(z)/2], "application/zip")
	for _, id := range []string{"folder", "txt", "7z", "gz", "fake", "notgz", "cut"} {
		wantError(t, f.do(http.MethodGet, archivePath(id), nil, withCookie(f.alexC)), http.StatusUnsupportedMediaType, "archive_unsupported")
	}
}

// A ZIP whose end record announces an 80 MiB directory: 413 without
// reading it.
func TestArchiveTooLarge(t *testing.T) {
	t.Parallel()
	f := newFilesTest(t)
	end := make([]byte, 22)
	binary.LittleEndian.PutUint32(end, 0x06054b50)
	binary.LittleEndian.PutUint16(end[10:], 60_000)
	binary.LittleEndian.PutUint32(end[12:], 80<<20)
	f.addArchive("big", "huge.zip", append(make([]byte, 1000), end...), "application/zip")
	wantError(t, f.do(http.MethodGet, archivePath("big"), nil, withCookie(f.alexC)), http.StatusRequestEntityTooLarge, "archive_too_large")
}

// A zip bomb, names that climb out with "../", and more entries than an
// answer holds: listed within the limits, and nothing written.
func TestArchiveHostileFiles(t *testing.T) {
	t.Parallel()
	f := newFilesTest(t)
	counter := &writeCounter{Storage: f.srv.storage}

	var bomb bytes.Buffer
	w := zip.NewWriter(&bomb)
	fw, err := w.Create("zeros.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(make([]byte, 32<<20)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../../../etc/passwd", "/root/.ssh/authorized_keys", "evil\u202etxt.exe", "a\x00b"} {
		if _, err := w.Create(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.addArchive("bomb", "bomb.zip", bomb.Bytes(), "application/zip")
	f.addArchive("many", "many.tar.gz", testTarGz(t, 10_050), "application/gzip")
	f.srv.storage = counter

	start := time.Now()
	l := f.listing(f.alexC, "bomb")
	if took := time.Since(start); took > time.Second {
		t.Errorf("the bomb took %v", took)
	}
	got := make([]string, len(l.Entries))
	for i, e := range l.Entries {
		got[i] = e.Name
	}
	want := []string{"zeros.bin", "../../../etc/passwd", "/root/.ssh/authorized_keys", `evil\u202etxt.exe`, `a\u0000b`}
	if strings.Join(got, "|") != strings.Join(want, "|") || l.Entries[0].Size != 32<<20 {
		t.Errorf("bomb entries = %q (size %d), want %q", got, l.Entries[0].Size, want)
	}

	l = f.listing(f.alexC, "many")
	if len(l.Entries) != 10_000 || !l.Truncated || l.Entries[9_999].Name != "dir/f9999.txt" {
		t.Errorf("many: %d entries, truncated %v", len(l.Entries), l.Truncated)
	}
	if n := counter.writes.Load(); n != 0 {
		t.Errorf("%d writes to the storage while listing", n)
	}
}

// failingOpen is a storage that cannot be reached.
type failingOpen struct{ storage.Storage }

func (failingOpen) Open(context.Context, string) (storage.Object, error) {
	return nil, storage.ErrUnavailable
}

func TestArchiveStorageDown(t *testing.T) {
	t.Parallel()
	f := newFilesTest(t)
	f.addArchive("z", "a.zip", testZip(t, "a"), "application/zip")
	f.srv.storage = failingOpen{f.srv.storage}
	wantError(t, f.do(http.MethodGet, archivePath("z"), nil, withCookie(f.alexC)), http.StatusServiceUnavailable, "storage_unavailable")
}

// Every slot taken until the deadline: 503 busy, with Retry-After.
func TestArchiveBusy(t *testing.T) {
	t.Parallel()
	f := newFilesTest(t)
	f.addArchive("z", "a.zip", testZip(t, "a"), "application/zip")
	for range cap(f.srv.archiveSlots) {
		f.srv.archiveSlots <- struct{}{}
	}
	start := time.Now()
	rec := f.do(http.MethodGet, archivePath("z"), nil, withCookie(f.alexC))
	wantError(t, rec, http.StatusServiceUnavailable, "busy")
	if rec.Header().Get("Retry-After") == "" || time.Since(start) < archiveTimeout {
		t.Errorf("Retry-After %q after %v", rec.Header().Get("Retry-After"), time.Since(start))
	}
	<-f.srv.archiveSlots
	if l := f.listing(f.alexC, "z"); len(l.Entries) != 1 {
		t.Errorf("with a slot free: %+v", l)
	}
}

// A ZIP in a mounted space is read from the disk, with the same access
// rules; nothing is written next to it.
func TestArchiveMountedSpace(t *testing.T) {
	m, mgr := realEnv(t)
	c := withCookie(m.adminC)
	m.write("music/album.zip", string(testZip(t, "cd1/", "cd1/01.flac", "cover.jpg")))
	music := filepath.Join(m.mounts, "music")
	rec := m.do(http.MethodPost, mountsPath, map[string]any{"path": music, "access": []any{}}, c)
	wantStatus(t, rec, http.StatusCreated)
	id := decodeAs[mountResponse](t, rec).Mount.ID
	waitState(t, mgr, id, space.StateReady)
	before := filesUnder(music)

	zipID := m.listNames(spacePath(id))["album.zip"]
	rec = m.do(http.MethodGet, archivePath(zipID), nil, c)
	wantStatus(t, rec, http.StatusOK)
	if l := decodeAs[archive.Listing](t, rec); len(l.Entries) != 3 || l.Entries[1].Name != "cd1/01.flac" {
		t.Errorf("mounted listing = %+v", l)
	}
	if after := filesUnder(music); strings.Join(after, "|") != strings.Join(before, "|") {
		t.Errorf("files in the mounted folder: %v, then %v", before, after)
	}
	// Someone without access to the space: 404.
	m.createUser(m.adminC, "alex", false)
	alexC := sessionCookieOf(t, m.login("alex", userPassword, false))
	wantError(t, m.do(http.MethodGet, archivePath(zipID), nil, withCookie(alexC)), http.StatusNotFound, "not_found")
}
