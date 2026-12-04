package notes

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// extraOf is an extra field of n bytes, one block of an unknown tag.
func extraOf(n int) []byte {
	b := make([]byte, n)
	binary.LittleEndian.PutUint16(b, 0x6666)
	binary.LittleEndian.PutUint16(b[2:], uint16(n-4)) //nolint:gosec // G115: n is at most a few KiB in these tests
	return b
}

// headersZip writes a zip of the given headers, each with no content, and the
// given comment for the zip itself.
func headersZip(t *testing.T, comment string, headers ...zip.FileHeader) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := range headers {
		h := headers[i]
		h.Method = zip.Store
		if _, err := zw.CreateHeader(&h); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.SetComment(comment); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A name, an extra field or a comment over its bound, and a central
// directory over 16 MiB, are refused while the directory is walked: before
// archive/zip allocates them. At their bounds they are read.
func TestOpenZipBoundsTheCentralDirectory(t *testing.T) {
	open := func(b []byte) error {
		_, err := openZip(bytes.NewReader(b), int64(len(b)))
		return err
	}
	name := func(n int) string { return strings.Repeat("a", n-3) + ".md" }
	comment := strings.Repeat("c", maxZipComment)
	if err := open(headersZip(t, comment,
		zip.FileHeader{Name: name(maxZipName), Extra: extraOf(maxZipExtra), Comment: comment},
	)); err != nil {
		t.Fatalf("every field at its bound: %v", err)
	}
	cases := map[string][]byte{
		"name":        headersZip(t, "", zip.FileHeader{Name: name(maxZipName + 1)}),
		"extra":       headersZip(t, "", zip.FileHeader{Name: "a.md", Extra: extraOf(maxZipExtra + 1)}),
		"comment":     headersZip(t, "", zip.FileHeader{Name: "a.md", Comment: comment + "c"}),
		"zip comment": headersZip(t, comment+"c", zip.FileHeader{Name: "a.md"}),
	}
	// A directory just over 16 MiB, of entries each under its bounds.
	var big []zip.FileHeader
	per := dirHeaderLen + 1000 + maxZipExtra + maxZipComment
	for i := 0; i <= maxZipDirectory/per; i++ {
		big = append(big, zip.FileHeader{
			Name:    fmt.Sprintf("%06d", i) + name(994),
			Extra:   extraOf(maxZipExtra),
			Comment: comment,
		})
	}
	cases["directory"] = headersZip(t, "", big...)
	for what, b := range cases {
		if err := open(b); !errors.Is(err, errZipInvalid) {
			t.Errorf("%s over its bound: %v, want %v", what, err, errZipInvalid)
		}
	}
}

// zip64Tail forges the end of a zip64 archive with no entry: the zip64 end
// record (unless short), its locator pointing at off, and an end record
// that sends to them. dirSize and dirOffset are the zip64 figures.
func zip64Tail(short bool, off, dirSize, dirOffset uint64) []byte {
	var b []byte
	if !short {
		rec := make([]byte, zip64EndLen)
		copy(rec, "PK\x06\x06")
		binary.LittleEndian.PutUint64(rec[4:], zip64EndLen-12)
		binary.LittleEndian.PutUint64(rec[40:], dirSize)
		binary.LittleEndian.PutUint64(rec[48:], dirOffset)
		b = append(b, rec...)
	}
	loc := make([]byte, zip64LocatorLen)
	copy(loc, "PK\x06\x07")
	binary.LittleEndian.PutUint64(loc[8:], off)
	binary.LittleEndian.PutUint32(loc[16:], 1)
	end := make([]byte, eocdLen)
	copy(end, "PK\x05\x06")
	binary.LittleEndian.PutUint16(end[8:], 0xffff)
	binary.LittleEndian.PutUint16(end[10:], 0xffff)
	binary.LittleEndian.PutUint32(end[12:], 0xffffffff)
	binary.LittleEndian.PutUint32(end[16:], 0xffffffff)
	return append(append(b, loc...), end...)
}

// The figures a zip64 end declares on 64 bits are refused past
// math.MaxInt64, never read as negative offsets; a locator in a zip too
// short to hold the zip64 end record is refused.
func TestCheckDirectoryRefusesFiguresPastInt64(t *testing.T) {
	check := func(b []byte) error { return checkDirectory(bytes.NewReader(b), int64(len(b))) }
	if err := check(zip64Tail(false, 0, 0, 0)); err != nil {
		t.Fatalf("an empty zip64: %v", err)
	}
	cases := []struct {
		name string
		b    []byte
		want error
	}{
		{"locator offset", zip64Tail(false, 1<<63, 0, 0), errZipTooLarge},
		{"directory size", zip64Tail(false, 0, 1<<63, 0), errZipTooLarge},
		{"directory offset", zip64Tail(false, 0, 0, 1<<63), errZipTooLarge},
		{"locator past the end", zip64Tail(false, 43, 0, 0), errZipInvalid},
		{"no room for the zip64 end", zip64Tail(true, 0, 0, 0), errZipInvalid},
	}
	for _, c := range cases {
		if err := check(c.b); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}

// An entry that declares more than math.MaxInt64 bytes is too large, and
// is never opened.
func TestReadEntryRefusesASizePastInt64(t *testing.T) {
	f := &zip.File{FileHeader: zip.FileHeader{Name: "a.md", UncompressedSize64: 1 << 63}}
	if _, err := readEntry(f, maxEntry); !errors.Is(err, errEntryTooLarge) {
		t.Errorf("an entry of 2^63 bytes: %v", err)
	}
}

// An escape past the last code point is written as it is, never as a
// negative rune.
func TestDoubleQuotedEscapePastMaxRune(t *testing.T) {
	for in, want := range map[string]string{
		`"\UFFFFFFFF"`: "UFFFFFFFF",
		`"\U00110000"`: "U00110000",
		`"\U0001F600"`: "\U0001F600",
	} {
		if got, _ := doubleQuoted(in); got != want {
			t.Errorf("doubleQuoted(%s) = %q, want %q", in, got, want)
		}
	}
}
