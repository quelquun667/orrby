package archive

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The fixtures are built in memory: nothing is read from or written to the
// disk, by the tests or by the code they test.

var when = time.Date(2025, 6, 14, 9, 30, 0, 0, time.UTC)

// zipFile is one entry of a fixture ZIP: a name ending in "/" is a folder.
type zipFile struct {
	name string
	data string
}

func buildZip(t testing.TB, files ...zipFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, f := range files {
		fw, err := w.CreateHeader(&zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: when})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(fw, f.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// tarFile is one entry of a fixture TAR.
type tarFile struct {
	hdr  tar.Header
	data string
}

func buildTar(t testing.TB, files ...tarFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, f := range files {
		h := f.hdr
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(f.data))
		}
		if h.ModTime.IsZero() {
			h.ModTime = when
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, f.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gz(t testing.TB, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func reg(name, data string) tarFile {
	return tarFile{hdr: tar.Header{Name: name, Typeflag: tar.TypeReg}, data: data}
}

func dir(name string) tarFile {
	return tarFile{hdr: tar.Header{Name: name, Typeflag: tar.TypeDir, Mode: 0o755}}
}

// requests is an io.ReadSeeker that counts requests as S3 makes them: a
// Read after a Seek to a new position opens a new GET.
type requests struct {
	r     *bytes.Reader
	open  bool
	count int
	read  int64
	fail  error // returned by every Read when set
}

func newRequests(b []byte) *requests { return &requests{r: bytes.NewReader(b)} }

func (c *requests) Read(p []byte) (int, error) {
	if c.fail != nil {
		return 0, c.fail
	}
	if !c.open {
		c.count++
		c.open = true
	}
	n, err := c.r.Read(p)
	c.read += int64(n)
	return n, err
}

func (c *requests) Seek(off int64, whence int) (int64, error) {
	before, _ := c.r.Seek(0, io.SeekCurrent)
	after, err := c.r.Seek(off, whence)
	if after != before {
		c.open = false
	}
	return after, err
}

func list(t testing.TB, b []byte, f Format, lim Limits) (Listing, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return List(ctx, newRequests(b), int64(len(b)), f, lim)
}

func mustList(t testing.TB, b []byte, f Format, lim Limits) Listing {
	t.Helper()
	l, err := list(t, b, f, lim)
	if err != nil {
		t.Fatalf("List(%s) error = %v", f, err)
	}
	return l
}

func names(l Listing) []string {
	out := make([]string, len(l.Entries))
	for i, e := range l.Entries {
		out[i] = e.Name
		if e.IsDir {
			out[i] += " (dir)"
		}
	}
	return out
}

func wantNames(t *testing.T, l Listing, want ...string) {
	t.Helper()
	if got := names(l); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("entries\n got %q\nwant %q", got, want)
	}
}

func TestDetect(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, mime string
		want       Format
		ok         bool
	}{
		{"backup.zip", "application/zip", ZIP, true},
		{"readme.txt", "application/zip", ZIP, true}, // the content says zip
		{"old.zip", "application/x-zip-compressed", ZIP, true},
		{"site.tar", "application/x-tar", TAR, true},
		{"site.TAR", "application/octet-stream", TAR, true},
		{"site.tar.gz", "application/gzip", TARGZ, true},
		{"site.tgz", "application/x-gzip; charset=binary", TARGZ, true},
		{"site.tar.gz", "", TARGZ, true},
		{"export.zip", "", ZIP, true},
		{"data.csv.gz", "application/gzip", "", false}, // one file, not an archive
		{"photo.zip", "image/png", "", false},          // the content says otherwise
		{"site.7z", "application/x-7z-compressed", "", false},
		{"report.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "", false},
		{"notes.txt", "text/plain", "", false},
	} {
		got, ok := Detect(tc.name, tc.mime)
		if got != tc.want || ok != tc.ok {
			t.Errorf("Detect(%q, %q) = %q, %v; want %q, %v", tc.name, tc.mime, got, ok, tc.want, tc.ok)
		}
	}
}

func TestEscape(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"Photos/été 2025.jpg":      "Photos/été 2025.jpg",
		"facture\u202efdp.exe":     `facture\u202efdp.exe`,
		"a\x00b\x1fc\x7fd\u0085":   `a\u0000b\u001fc\u007fd\u0085`,
		"\x1b[31mred":              `\u001b[31mred`,
		"x\u061cy\u200e\u200f":     `x\u061cy\u200e\u200f`,
		"\u2066\u2067\u2068\u2069": `\u2066\u2067\u2068\u2069`,
		"\u202a\u202b\u202c\u202d": `\u202a\u202b\u202c\u202d`,
		"bad\xffbyte":              "bad\uFFFDbyte",
		`C:\Windows\x`:             `C:\Windows\x`, // a backslash is kept as it is
		"line\nbreak":              `line\u000abreak`,
	} {
		if got := Escape(in); got != want {
			t.Errorf("Escape(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestListNestedZip(t *testing.T) {
	t.Parallel()
	inner := buildZip(t, zipFile{"inner.txt", "inside"})
	b := buildZip(t,
		zipFile{"Photos 2025/", ""},
		zipFile{"Photos 2025/Janvier/IMG_0001.jpg", strings.Repeat("j", 4000)},
		zipFile{"Documents/old.zip", string(inner)},
		zipFile{"README.txt", "hello"},
	)
	l := mustList(t, b, ZIP, DefaultLimits)
	// The nested ZIP is one entry: it is never opened.
	wantNames(t, l, "Photos 2025 (dir)", "Photos 2025/Janvier/IMG_0001.jpg", "Documents/old.zip", "README.txt")
	if l.Format != ZIP || l.Truncated || l.Encrypted {
		t.Errorf("listing = %+v", l)
	}
	if e := l.Entries[1]; e.Size != 4000 || e.ModifiedAt == nil || *e.ModifiedAt != "2025-06-14T09:30:00Z" {
		t.Errorf("IMG_0001.jpg = size %d, modified %v; want 4000, 2025-06-14T09:30:00Z", e.Size, e.ModifiedAt)
	}
	if e := l.Entries[2]; e.Size != int64(len(inner)) {
		t.Errorf("old.zip size = %d, want %d", e.Size, len(inner))
	}
}

func TestListEmptyZip(t *testing.T) {
	t.Parallel()
	l := mustList(t, buildZip(t), ZIP, DefaultLimits)
	if len(l.Entries) != 0 || l.Truncated {
		t.Errorf("empty zip = %+v", l)
	}
}

// rawZip writes entries with the sizes and flags given, whatever the data:
// what a bomb or a crafted file declares.
func rawZip(t testing.TB, prefix []byte, hdrs ...*zip.FileHeader) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.Write(prefix)
	w := zip.NewWriter(&buf)
	w.SetOffset(int64(len(prefix)))
	for _, h := range hdrs {
		fw, err := w.CreateRaw(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(make([]byte, h.CompressedSize64)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestListZip64Sizes(t *testing.T) {
	t.Parallel()
	b := rawZip(t, nil,
		&zip.FileHeader{Name: "disk.img", Method: zip.Store, CompressedSize64: 16, UncompressedSize64: 5 << 30, Modified: when},
		&zip.FileHeader{Name: "small.txt", Method: zip.Store, CompressedSize64: 3, UncompressedSize64: 3, Modified: when},
	)
	l := mustList(t, b, ZIP, DefaultLimits)
	wantNames(t, l, "disk.img", "small.txt")
	if l.Entries[0].Size != 5<<30 || l.Entries[1].Size != 3 {
		t.Errorf("sizes = %d, %d; want %d, 3", l.Entries[0].Size, l.Entries[1].Size, int64(5<<30))
	}
}

// More than 65,535 entries: the writer adds the ZIP64 end records, and the
// listing stops at the entry limit.
func TestListZip64ManyEntries(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for i := range 70_000 {
		if _, err := w.CreateHeader(&zip.FileHeader{Name: "f/" + strings.Repeat("x", i%7) + strconv.Itoa(i), Method: zip.Store}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	if !bytes.Contains(b[len(b)-200:], []byte{0x50, 0x4b, 0x06, 0x06}) {
		t.Fatal("the fixture has no ZIP64 end record")
	}
	src := newRequests(b)
	l, err := List(context.Background(), src, int64(len(b)), ZIP, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Entries) != 10_000 || !l.Truncated || l.Entries[0].Name != "f/0" || l.Entries[9_999].Name != "f/xxx9999" {
		t.Errorf("got %d entries (truncated %v), first %q, last %q", len(l.Entries), l.Truncated, l.Entries[0].Name, l.Entries[len(l.Entries)-1].Name)
	}
	// The tail, then the directory: two requests, and only the start of
	// the directory read.
	if src.count != 2 {
		t.Errorf("requests = %d, want 2", src.count)
	}
	if src.read > 2<<20 {
		t.Errorf("read %d bytes of a %d-byte file", src.read, len(b))
	}
	l, err = List(context.Background(), newRequests(b), int64(len(b)), ZIP, Limits{Entries: 100_000, Names: 4 << 20, Read: 1, Index: 64 << 20})
	if err != nil || len(l.Entries) != 70_000 || l.Truncated {
		t.Errorf("with room for all: %d entries, truncated %v, %v", len(l.Entries), l.Truncated, err)
	}
}

// noise is n bytes that do not compress.
func noise(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.NewChaCha8([32]byte{1, 2}).Read(b)
	return b
}

// A zip bomb: 1 PiB declared in a few bytes, and 64 MiB of zeros that
// deflate to almost nothing. Listing reads only the directory.
func TestListZipBomb(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	fw, err := w.Create("zeros.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(fw, zeroReader{}, 64<<20); err != nil {
		t.Fatal(err)
	}
	fh := &zip.FileHeader{Name: "petabyte.bin", Method: zip.Deflate, CompressedSize64: 10, UncompressedSize64: 1 << 50}
	raw, err := w.CreateRaw(fh)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Write(make([]byte, 10)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	if len(b) > 1<<20 {
		t.Fatalf("the bomb is %d bytes", len(b))
	}
	src := newRequests(b)
	start := time.Now()
	l, err := List(context.Background(), src, int64(len(b)), ZIP, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, l, "zeros.bin", "petabyte.bin")
	if l.Entries[0].Size != 64<<20 || l.Entries[1].Size != 1<<50 {
		t.Errorf("sizes = %d, %d", l.Entries[0].Size, l.Entries[1].Size)
	}
	if src.read > tailLen {
		t.Errorf("read %d bytes, more than the tail", src.read)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v", d)
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestListZipBadNames(t *testing.T) {
	t.Parallel()
	b := rawZip(t, nil,
		&zip.FileHeader{Name: "../../etc/passwd", Method: zip.Store},
		&zip.FileHeader{Name: "/etc/shadow", Method: zip.Store},
		&zip.FileHeader{Name: `C:\Windows\evil.dll`, Method: zip.Store},
		&zip.FileHeader{Name: "facture\u202efdp.exe", Method: zip.Store},
		&zip.FileHeader{Name: "a\x00b\x1b[2J", Method: zip.Store},
		&zip.FileHeader{Name: "link", Method: zip.Store, CreatorVersion: 3 << 8, ExternalAttrs: 0o120777 << 16, CompressedSize64: 11, UncompressedSize64: 11},
	)
	l := mustList(t, b, ZIP, DefaultLimits)
	wantNames(t, l, "../../etc/passwd", "/etc/shadow", `C:\Windows\evil.dll`, `facture\u202efdp.exe`, `a\u0000b\u001b[2J`, "link")
	// A symbolic link is an entry like another: its size is its target's length.
	if l.Entries[5].IsDir || l.Entries[5].Size != 11 {
		t.Errorf("link = %+v", l.Entries[5])
	}
}

func TestListZipEncrypted(t *testing.T) {
	t.Parallel()
	b := rawZip(t, nil,
		&zip.FileHeader{Name: "public.txt", Method: zip.Store, CompressedSize64: 4, UncompressedSize64: 4},
		&zip.FileHeader{Name: "secret.pdf", Method: zip.Deflate, Flags: flagEncrypted, CompressedSize64: 40, UncompressedSize64: 1000},
	)
	l := mustList(t, b, ZIP, DefaultLimits)
	if !l.Encrypted || l.Entries[0].Encrypted || !l.Entries[1].Encrypted || l.Entries[1].Size != 1000 {
		t.Errorf("listing = %+v", l)
	}
}

func TestListZipFolders(t *testing.T) {
	t.Parallel()
	b := rawZip(t, nil,
		&zip.FileHeader{Name: "unix/", Method: zip.Store},
		&zip.FileHeader{Name: "dos", Method: zip.Store, CreatorVersion: 0, ExternalAttrs: 0x10},
		&zip.FileHeader{Name: "mode", Method: zip.Store, CreatorVersion: 3 << 8, ExternalAttrs: 0o040755 << 16},
		&zip.FileHeader{Name: "file", Method: zip.Store, CreatorVersion: 3 << 8, ExternalAttrs: 0o100644 << 16},
	)
	wantNames(t, mustList(t, b, ZIP, DefaultLimits), "unix (dir)", "dos (dir)", "mode (dir)", "file")
}

// A self-extracting archive: an executable in front, the offsets of the
// directory counted from the start of the ZIP part.
func TestListZipWithDataInFront(t *testing.T) {
	t.Parallel()
	inner := buildZip(t, zipFile{"a.txt", "a"}, zipFile{"b/c.txt", "c"})
	b := append(bytes.Repeat([]byte("MZ"), 40_000), inner...)
	wantNames(t, mustList(t, b, ZIP, DefaultLimits), "a.txt", "b/c.txt")
	// Written with the offsets of the whole file, as zip.Writer.SetOffset does.
	b = rawZip(t, bytes.Repeat([]byte("MZ"), 40_000), &zip.FileHeader{Name: "d.txt", Method: zip.Store, CompressedSize64: 1, UncompressedSize64: 1})
	wantNames(t, mustList(t, b, ZIP, DefaultLimits), "d.txt")
}

func TestListZipNames(t *testing.T) {
	t.Parallel()
	// Code page 437 when the name is not UTF-8 and not flagged as such.
	b := rawZip(t, nil, &zip.FileHeader{Name: "caf\x82.txt", NonUTF8: true, Method: zip.Store})
	wantNames(t, mustList(t, b, ZIP, DefaultLimits), "café.txt")

	// The Info-ZIP Unicode path field wins while its CRC matches the name.
	extra := func(name, unicode string) []byte {
		data := append([]byte{1, 0, 0, 0, 0}, unicode...)
		le.PutUint32(data[1:], crc32IEEE([]byte(name)))
		return append(le.AppendUint16([]byte{0x75, 0x70}, uint16(len(data))), data...) //nolint:gosec // a few bytes
	}
	b = rawZip(t, nil,
		&zip.FileHeader{Name: "Gr\x81\xe1e.txt", NonUTF8: true, Method: zip.Store, Extra: extra("Gr\x81\xe1e.txt", "Grüße.txt")},
		&zip.FileHeader{Name: "other.txt", Method: zip.Store, Extra: extra("stale.txt", "ignored.txt")},
	)
	wantNames(t, mustList(t, b, ZIP, DefaultLimits), "Grüße.txt", "other.txt")
}

func TestZipTimes(t *testing.T) {
	t.Parallel()
	if got := dosTime(0x5ace, 0x4bc0); !got.Equal(time.Date(2025, 6, 14, 9, 30, 0, 0, time.UTC)) {
		t.Errorf("dosTime = %v", got)
	}
	for _, d := range [][2]uint16{{0, 0}, {0x5a0e, 0}, {0x5ace, 0xc000}} { // nothing, month 0, hour 24
		if got := dosTime(d[0], d[1]); !got.IsZero() {
			t.Errorf("dosTime(%#x, %#x) = %v, want unknown", d[0], d[1], got)
		}
	}
	// NTFS: 4 reserved bytes, tag 1 of 24 bytes, modification first.
	data := make([]byte, 4+4+24)
	le.PutUint16(data[4:], 1)
	le.PutUint16(data[6:], 24)
	le.PutUint64(data[8:], uint64(when.Unix())*1e7+116444736000000000) //nolint:gosec // a fixed date
	if got, ok := ntfsTime(data); !ok || !got.Equal(when) {
		t.Errorf("ntfsTime = %v, %v", got, ok)
	}
	if _, ok := ntfsTime(data[:10]); ok {
		t.Error("ntfsTime of a cut field is known")
	}
	if s := stamp(time.Date(12000, 1, 1, 0, 0, 0, 0, time.UTC)); s != nil {
		t.Errorf("a date in year 12000 = %q, want unknown", *s)
	}
	if got := len(cp437); got != 128 {
		t.Errorf("cp437 has %d runes", got)
	}
}

func TestListZipLimits(t *testing.T) {
	t.Parallel()
	files := make([]zipFile, 30)
	for i := range files {
		files[i] = zipFile{name: strings.Repeat("n", 100) + strconv.Itoa(i), data: ""}
	}
	b := buildZip(t, files...)

	l := mustList(t, b, ZIP, Limits{Entries: 10, Names: 1 << 20, Read: 1, Index: 1 << 20})
	if len(l.Entries) != 10 || !l.Truncated {
		t.Errorf("entry limit: %d entries, truncated %v", len(l.Entries), l.Truncated)
	}
	l = mustList(t, b, ZIP, Limits{Entries: 100, Names: 1000, Read: 1, Index: 1 << 20})
	if len(l.Entries) != 9 || !l.Truncated {
		t.Errorf("name limit: %d entries, truncated %v", len(l.Entries), l.Truncated)
	}
	if _, err := list(t, b, ZIP, Limits{Entries: 100, Names: 1 << 20, Read: 1, Index: 1000}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("index limit: %v, want ErrTooLarge", err)
	}
}

func TestListZipDamaged(t *testing.T) {
	t.Parallel()
	b := buildZip(t, zipFile{"a.txt", "a"}, zipFile{"b.txt", "b"}, zipFile{"c.txt", "c"})
	// Cut short: no end record, nothing to list.
	if _, err := list(t, b[:len(b)/2], ZIP, DefaultLimits); !errors.Is(err, ErrUnsupported) {
		t.Errorf("cut zip: %v, want ErrUnsupported", err)
	}
	// Not a zip at all.
	if _, err := list(t, []byte(strings.Repeat("plain text ", 100)), ZIP, DefaultLimits); !errors.Is(err, ErrUnsupported) {
		t.Errorf("text: %v, want ErrUnsupported", err)
	}
	if _, err := list(t, []byte("PK"), ZIP, DefaultLimits); !errors.Is(err, ErrUnsupported) {
		t.Errorf("2 bytes: %v, want ErrUnsupported", err)
	}
	// The third header damaged: the first two, flagged as incomplete.
	at := bytes.LastIndex(b, []byte("PK\x01\x02"))
	bad := bytes.Clone(b)
	bad[at+2] = 'X'
	l := mustList(t, bad, ZIP, DefaultLimits)
	if len(l.Entries) != 2 || !l.Truncated {
		t.Errorf("damaged third header: %v, truncated %v", names(l), l.Truncated)
	}
	// The first header damaged: nothing to list.
	bad = bytes.Clone(b)
	bad[bytes.Index(b, []byte("PK\x01\x02"))+2] = 'X'
	if _, err := list(t, bad, ZIP, DefaultLimits); !errors.Is(err, ErrUnsupported) {
		t.Errorf("damaged first header: %v, want ErrUnsupported", err)
	}
}

// A small ZIP is read in one request: the tail holds its directory.
func TestListZipRequests(t *testing.T) {
	t.Parallel()
	small := buildZip(t, zipFile{"a.txt", "a"})
	src := newRequests(small)
	if _, err := List(context.Background(), src, int64(len(small)), ZIP, DefaultLimits); err != nil || src.count != 1 {
		t.Errorf("small zip: %d requests, %v", src.count, err)
	}
	big := buildZip(t, zipFile{"big.bin", string(noise(300_000))}, zipFile{"after.txt", "x"})
	src = newRequests(big)
	if _, err := List(context.Background(), src, int64(len(big)), ZIP, DefaultLimits); err != nil || src.count != 1 {
		t.Errorf("a big entry, a small directory: %d requests, %v", src.count, err)
	}
}

func TestListStorageError(t *testing.T) {
	t.Parallel()
	down := errors.New("storage down")
	for _, f := range []Format{ZIP, TAR, TARGZ} {
		src := newRequests(make([]byte, 4096))
		src.fail = down
		_, err := List(context.Background(), src, 4096, f, DefaultLimits)
		if !errors.Is(err, down) || errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: %v, want the storage's error", f, err)
		}
	}
}

func TestListDeadline(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b := buildZip(t, zipFile{"a.txt", "a"})
	for _, f := range []Format{ZIP, TAR, TARGZ} {
		l, err := List(ctx, newRequests(b), int64(len(b)), f, DefaultLimits)
		if err != nil || !l.Truncated || len(l.Entries) != 0 {
			t.Errorf("%s past the deadline: %+v, %v; want nothing, truncated", f, l, err)
		}
	}
}

func TestListUnknownFormat(t *testing.T) {
	t.Parallel()
	if _, err := List(context.Background(), newRequests(nil), 0, "7z", DefaultLimits); err == nil {
		t.Error("List(7z) succeeded")
	}
}

func crc32IEEE(b []byte) uint32 {
	var h uint32 = 0xffffffff
	for _, c := range b {
		h ^= uint32(c)
		for range 8 {
			if h&1 != 0 {
				h = h>>1 ^ 0xedb88320
			} else {
				h >>= 1
			}
		}
	}
	return ^h
}
