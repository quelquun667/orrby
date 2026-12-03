package archive

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestListTarGz(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("dossier-très-long/", 12) + "fichier.txt" // over 100 bytes: a PAX header
	b := gz(t, buildTar(t,
		dir("./"),
		dir("./Photos 2025/"),
		reg("./Photos 2025/IMG_0001.jpg", strings.Repeat("j", 5000)),
		reg(long, "x"),
		tarFile{hdr: tar.Header{Name: "./latest", Typeflag: tar.TypeSymlink, Linkname: "Photos 2025/IMG_0001.jpg"}},
		tarFile{hdr: tar.Header{Name: "./hard", Typeflag: tar.TypeLink, Linkname: "./Photos 2025/IMG_0001.jpg"}},
		tarFile{hdr: tar.Header{Name: "./fifo", Typeflag: tar.TypeFifo}},
		reg("../../etc/cron.d/evil", "* * * * * root sh"),
		reg("/etc/passwd", "root"),
		reg("facture\u202efdp.exe", "MZ"),
		reg("bell\a\x1b[2J.txt", ""),
		tarFile{hdr: tar.Header{Name: "old", Typeflag: tar.TypeReg, ModTime: time.Unix(0, 0)}},
	))
	l := mustList(t, b, TARGZ, DefaultLimits)
	wantNames(t, l, ". (dir)", "./Photos 2025 (dir)", "./Photos 2025/IMG_0001.jpg", long, "./latest", "./hard", "./fifo",
		"../../etc/cron.d/evil", "/etc/passwd", `facture\u202efdp.exe`, `bell\u0007\u001b[2J.txt`, "old")
	if l.Format != TARGZ || l.Truncated || l.Encrypted {
		t.Errorf("listing = %+v", l)
	}
	sizes := map[string]int64{"./Photos 2025/IMG_0001.jpg": 5000, "./latest": 0, "./hard": 0, "./fifo": 0, "./Photos 2025": 0}
	for _, e := range l.Entries {
		if want, ok := sizes[e.Name]; ok && e.Size != want {
			t.Errorf("%s size = %d, want %d", e.Name, e.Size, want)
		}
		if e.ModifiedAt == nil {
			t.Errorf("%s has no date", e.Name)
		}
	}
	if got := *l.Entries[2].ModifiedAt; got != "2025-06-14T09:30:00Z" {
		t.Errorf("date = %s", got)
	}
	if got := *l.Entries[len(l.Entries)-1].ModifiedAt; got != "1970-01-01T00:00:00Z" {
		t.Errorf("date 0 = %s", got)
	}
}

// bombGz is a TAR.GZ whose one entry declares 1 TiB, then members of 1 MiB
// of zeros: gzip readers read concatenated members as one stream, so n of
// them decompress to n MiB from about n KiB.
func bombGz(t testing.TB, n int) []byte {
	t.Helper()
	var hdr bytes.Buffer
	w := tar.NewWriter(&hdr)
	if err := w.WriteHeader(&tar.Header{Name: "zeros.bin", Typeflag: tar.TypeReg, Size: 1 << 40, Mode: 0o644, ModTime: when}); err != nil {
		t.Fatal(err)
	}
	// No Flush: the content is never written, the header alone is.
	out := gz(t, hdr.Bytes())
	member := gz(t, make([]byte, 1<<20))
	for range n {
		out = append(out, member...)
	}
	return out
}

func TestListTarGzBomb(t *testing.T) {
	t.Parallel()
	b := bombGz(t, 64)
	src := newRequests(b)
	l, err := List(context.Background(), src, int64(len(b)), TARGZ, Limits{Entries: 100, Names: 1 << 20, Read: 8 << 20, Index: 1})
	if err != nil {
		t.Fatal(err)
	}
	// The entry is listed, then the budget stops the stream.
	if !l.Truncated || len(l.Entries) != 1 || l.Entries[0].Size != 1<<40 {
		t.Errorf("bomb = %+v", l)
	}
	if src.read > int64(len(b)) || src.read > 64<<10 {
		t.Errorf("read %d compressed bytes for an 8 MiB budget", src.read)
	}
}

// With the real limits, the deadline or the 512 MiB budget ends the bomb.
func TestListTarGzBombDefaultLimits(t *testing.T) {
	if testing.Short() {
		t.Skip("decompresses up to 512 MiB")
	}
	b := bombGz(t, 600)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	l, err := List(ctx, newRequests(b), int64(len(b)), TARGZ, DefaultLimits)
	took := time.Since(start)
	t.Logf("a %d-byte bomb of 600 MiB: listed in %v", len(b), took)
	if err != nil || !l.Truncated || len(l.Entries) != 1 {
		t.Errorf("bomb = %+v, %v", l, err)
	}
	if took > 2500*time.Millisecond {
		t.Errorf("took %v, past the deadline", took)
	}
}

func TestListTarDamaged(t *testing.T) {
	t.Parallel()
	whole := buildTar(t, reg("a.txt", strings.Repeat("a", 3000)), reg("b.txt", strings.Repeat("b", 3000)), reg("c.txt", "c"))
	// Cut inside b.txt: a.txt and b.txt, flagged as incomplete.
	for _, f := range []Format{TAR, TARGZ} {
		b := whole[:5000]
		if f == TARGZ {
			b = gz(t, whole)
			b = b[:len(b)*2/3]
		}
		l := mustList(t, b, f, DefaultLimits)
		if len(l.Entries) == 0 || len(l.Entries) == 3 || !l.Truncated {
			t.Errorf("%s cut short: %v, truncated %v", f, names(l), l.Truncated)
		}
	}
	// Nothing that reads as a TAR.
	text := []byte(strings.Repeat("plain text, not a tar ", 50))
	for _, tc := range []struct {
		f Format
		b []byte
	}{{TAR, text}, {TARGZ, text}, {TARGZ, gz(t, text)}, {TAR, whole[:100]}, {TARGZ, []byte{0x1f, 0x8b}}} {
		if _, err := list(t, tc.b, tc.f, DefaultLimits); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s of %q...: %v, want ErrUnsupported", tc.f, tc.b[:min(len(tc.b), 12)], err)
		}
	}
	// An empty TAR (only its end blocks) is an empty listing.
	l := mustList(t, buildTar(t), TAR, DefaultLimits)
	if len(l.Entries) != 0 || l.Truncated {
		t.Errorf("empty tar = %+v", l)
	}
}

// A plain TAR reads small gaps through and seeks past large contents: one
// more request per large file, not one per entry.
func TestListTarSeeks(t *testing.T) {
	t.Parallel()
	files := []tarFile{reg("big.iso", string(make([]byte, 3<<20)))}
	for i := range 50 {
		files = append(files, reg("small-"+strconv.Itoa(i)+".txt", strings.Repeat("s", 700)))
	}
	b := buildTar(t, files...)
	src := newRequests(b)
	l, err := List(context.Background(), src, int64(len(b)), TAR, DefaultLimits)
	if err != nil || len(l.Entries) != 51 || l.Truncated {
		t.Fatalf("listing = %v entries, truncated %v, %v", len(l.Entries), l.Truncated, err)
	}
	if src.count != 2 || src.read > 1<<20 {
		t.Errorf("%d requests, %d bytes read; want 2 requests and the big file skipped", src.count, src.read)
	}
}

func TestListTarLimits(t *testing.T) {
	t.Parallel()
	files := make([]tarFile, 40)
	for i := range files {
		files[i] = reg("f"+strconv.Itoa(i), "x")
	}
	b := gz(t, buildTar(t, files...))
	l := mustList(t, b, TARGZ, Limits{Entries: 25, Names: 1 << 20, Read: 1 << 20, Index: 1})
	if len(l.Entries) != 25 || !l.Truncated {
		t.Errorf("entry limit: %d entries, truncated %v", len(l.Entries), l.Truncated)
	}
	// 1 KiB of decompressed TAR holds the first header only.
	l = mustList(t, b, TARGZ, Limits{Entries: 100, Names: 1 << 20, Read: 1024, Index: 1})
	if len(l.Entries) != 1 || !l.Truncated {
		t.Errorf("read limit: %d entries, truncated %v", len(l.Entries), l.Truncated)
	}
	// A plain TAR counts its bytes read the same way.
	l = mustList(t, buildTar(t, files...), TAR, Limits{Entries: 100, Names: 1 << 20, Read: 2048, Index: 1})
	if len(l.Entries) == 0 || len(l.Entries) > 2 || !l.Truncated {
		t.Errorf("tar read limit: %d entries, truncated %v", len(l.Entries), l.Truncated)
	}
}

// The time of a large listing, measured: 10,000 entries of a TAR.GZ and of
// a ZIP, the most an answer holds.
func TestListLargeArchiveTime(t *testing.T) {
	files := make([]tarFile, 12_000)
	zipFiles := make([]zipFile, 12_000)
	for i := range files {
		name := "projet/src/module-" + strconv.Itoa(i/100) + "/fichier-" + strconv.Itoa(i) + ".go"
		files[i] = reg(name, strings.Repeat("package x\n", 30))
		zipFiles[i] = zipFile{name, strings.Repeat("package x\n", 30)}
	}
	for _, tc := range []struct {
		f Format
		b []byte
	}{{TARGZ, gz(t, buildTar(t, files...))}, {ZIP, buildZip(t, zipFiles...)}} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		start := time.Now()
		l, err := List(ctx, newRequests(tc.b), int64(len(tc.b)), tc.f, DefaultLimits)
		took := time.Since(start)
		cancel()
		t.Logf("%s of %d bytes, 12,000 entries: %d listed in %v", tc.f, len(tc.b), len(l.Entries), took)
		if err != nil || len(l.Entries) != 10_000 || !l.Truncated {
			t.Errorf("%s: %d entries, truncated %v, %v", tc.f, len(l.Entries), l.Truncated, err)
		}
	}
}

// FuzzList: whatever the bytes, a listing ends within its limits, without
// a panic, with names safe to show.
func FuzzList(f *testing.F) {
	f.Add(buildZip(f, zipFile{"a/", ""}, zipFile{"a/b.txt", "b"}, zipFile{"../c\u202e", "c"}))
	f.Add(rawZip(f, []byte("MZ"), &zip.FileHeader{Name: "big", Method: zip.Store, CompressedSize64: 4, UncompressedSize64: 5 << 30}))
	f.Add(buildTar(f, dir("d/"), reg("d/e.txt", "e"), reg("\x1b[2J", "")))
	f.Add(gz(f, buildTar(f, reg("f.txt", "f"))))
	f.Add([]byte("PK\x05\x06" + strings.Repeat("\x00", 18)))
	lim := Limits{Entries: 50, Names: 4096, Read: 1 << 20, Index: 1 << 20}
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, format := range []Format{ZIP, TAR, TARGZ} {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			l, err := List(ctx, newRequests(b), int64(len(b)), format, lim)
			cancel()
			if err != nil {
				if !errors.Is(err, ErrUnsupported) && !errors.Is(err, ErrTooLarge) {
					t.Fatalf("%s: unexpected error %v", format, err)
				}
				continue
			}
			if len(l.Entries) > lim.Entries {
				t.Fatalf("%s: %d entries over the limit", format, len(l.Entries))
			}
			total := 0
			for _, e := range l.Entries {
				total += len(e.Name)
				if !utf8.ValidString(e.Name) || strings.IndexFunc(e.Name, escaped) >= 0 {
					t.Fatalf("%s: name %q not escaped", format, e.Name)
				}
				if e.Size < 0 || (e.IsDir && e.Size != 0) {
					t.Fatalf("%s: entry %+v", format, e)
				}
			}
			if total > lim.Names {
				t.Fatalf("%s: %d bytes of names over the limit", format, total)
			}
		}
	})
}
