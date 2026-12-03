package archive

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
)

// A TAR whose size field says 2^63-1 is damaged, not a storage failure:
// skipping it overflowed the file offset, the seek failed, and the API
// answered 500 and logged an error for a file the user uploaded.
func TestListTarHugeSize(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	if err := w.WriteHeader(&tar.Header{Name: "a.txt", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644, ModTime: when}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteHeader(&tar.Header{Name: "huge", Typeflag: tar.TypeReg, Size: math.MaxInt64, Mode: 0o644, Format: tar.FormatGNU, ModTime: when}); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	for _, r := range []readSeeker{bytes.NewReader(b), newRequests(b)} {
		l, err := List(context.Background(), r, int64(len(b)), TAR, DefaultLimits)
		if err != nil || len(l.Entries) != 2 || !l.Truncated || l.Entries[1].Size != math.MaxInt64 {
			t.Errorf("%T: %+v, %v", r, l, err)
		}
	}
}

type readSeeker interface {
	Read(p []byte) (int, error)
	Seek(off int64, whence int) (int64, error)
}

// The invisible characters Orrby refuses in its own names (Cf, joiners
// aside) and the line separators are escaped too: "facture<U+200B>.pdf"
// would otherwise look like "facture.pdf" next to it.
func TestEscapeInvisible(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"facture\u200b.pdf":   `facture\u200b.pdf`,
		"\ufeffbom":           `\ufeffbom`,
		"a\u2028b\u2029c":     `a\u2028b\u2029c`,
		"soft\u00adhyphen":    `soft\u00adhyphen`,
		"word\u2060joiner":    `word\u2060joiner`,
		"tag\U000e0041":       `tag\udb40\udc41`,
		"\u206a\ufff9":        `\u206a\ufff9`,
		"می\u200cخواهم":       "می\u200cخواهم",
		"👨\u200d👩\u200d👧.jpg": "👨\u200d👩\u200d👧.jpg",
	} {
		if got := Escape(in); got != want {
			t.Errorf("Escape(%q) = %q, want %q", in, got, want)
		}
	}
}

// The names budget counts the bytes of the JSON answer: encoding/json
// writes "<" as <, so 4 MiB of names in "<" made a 24 MiB answer.
func TestListNamesBudgetJSON(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for i := range 1000 {
		if _, err := w.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("%04d%s\"\\&", i, strings.Repeat("<", 200)), Method: zip.Store}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	lim := Limits{Entries: 10_000, Names: 64 << 10, Read: 1 << 20, Index: 1 << 20}
	l, err := List(context.Background(), newRequests(buf.Bytes()), int64(buf.Len()), ZIP, lim)
	if err != nil || !l.Truncated || len(l.Entries) == 0 {
		t.Fatalf("%d entries, truncated %v, %v", len(l.Entries), l.Truncated, err)
	}
	total := 0
	for _, e := range l.Entries {
		b, err := json.Marshal(e.Name)
		if err != nil {
			t.Fatal(err)
		}
		total += len(b) - 2
	}
	if total > lim.Names {
		t.Errorf("%d entries make %d bytes of names in JSON, over %d", len(l.Entries), total, lim.Names)
	}
}

// End records that lie: offsets and sizes past the file or past 2^63,
// a directory that is the end record itself, a ZIP64 locator pointing
// anywhere, extra fields of a false length after a 65,535-byte name. No
// panic, no allocation from a field, and only the two documented errors.
func TestListZipHostileRecords(t *testing.T) {
	t.Parallel()
	le := binary.LittleEndian
	end := func(records uint16, cdSize, cdOff uint32) []byte {
		e := make([]byte, eocdLen)
		le.PutUint32(e, eocdSig)
		le.PutUint16(e[8:], records)
		le.PutUint16(e[10:], records)
		le.PutUint32(e[12:], cdSize)
		le.PutUint32(e[16:], cdOff)
		return e
	}
	zip64 := func(records, cdSize, cdOff, locOff uint64, withRecord bool) []byte {
		var b []byte
		if withRecord {
			rec := make([]byte, eocd64Len)
			le.PutUint32(rec, eocd64Sig)
			le.PutUint64(rec[32:], records)
			le.PutUint64(rec[40:], cdSize)
			le.PutUint64(rec[48:], cdOff)
			b = append(bytes.Repeat([]byte{1}, 40), rec...)
		} else {
			b = bytes.Repeat([]byte{1}, 100)
		}
		loc := make([]byte, loc64Len)
		le.PutUint32(loc, loc64Sig)
		le.PutUint64(loc[8:], locOff)
		return append(append(b, loc...), end(math.MaxUint16, math.MaxUint32, math.MaxUint32)...)
	}
	h := make([]byte, cdHeaderLen)
	le.PutUint32(h, cdHeaderSig)
	le.PutUint32(h[24:], math.MaxUint32) // size in a ZIP64 field that is not there
	le.PutUint16(h[28:], math.MaxUint16)
	le.PutUint16(h[30:], 12)
	dir := append(h, bytes.Repeat([]byte("\u202e"), math.MaxUint16/3)...)
	dir = append(dir, 1, 2, 0x01, 0x00, 0xff, 0xff, 0x0a, 0x00, 0x04, 0x00, 1, 2) //nolint:makezero // a name, then extra fields
	tooLarge := map[string]bool{"size 2^32-1": true, "zip64 size 2^63": true}
	for name, b := range map[string][]byte{
		"size 2^32-1":          append([]byte("junk"), end(1, math.MaxUint32, 0)...),
		"offset 2^32-1":        append([]byte("junk"), end(1, 10, math.MaxUint32)...),
		"directory is itself":  append(bytes.Repeat([]byte{2}, 10), end(5, 22, 10)...),
		"65534 records, none":  append(bytes.Repeat([]byte{2}, 10), end(65534, 0, 10)...),
		"zip64 size 2^63":      zip64(1, 1<<63+5, 0, 0, true),
		"zip64 offset 2^64-1":  zip64(1, 10, math.MaxUint64, 0, true),
		"zip64 2^64 records":   zip64(math.MaxUint64, 0, 0, 0, true),
		"locator to 2^64-1":    zip64(1, 0, 0, math.MaxUint64, false),
		"locator to 2^63":      zip64(1, 0, 0, 1<<63, false),
		"locator to its end":   zip64(1, 0, 0, 120, false),
		"long name, bad extra": append(dir, end(1, uint32(len(dir)), 0)...), //nolint:gosec // a test size
	} {
		l, err := List(context.Background(), newRequests(b), int64(len(b)), ZIP, DefaultLimits)
		switch {
		case tooLarge[name]:
			if !errors.Is(err, ErrTooLarge) {
				t.Errorf("%s: %+v, %v", name, l, err)
			}
		case name == "long name, bad extra":
			if err != nil || len(l.Entries) != 1 || len(l.Entries[0].Name) != 6*(math.MaxUint16/3) || l.Entries[0].Size != math.MaxUint32 {
				t.Errorf("%s: %d entries, %v", name, len(l.Entries), err)
			}
		case !errors.Is(err, ErrUnsupported):
			t.Errorf("%s: %+v, %v", name, l, err)
		}
	}
}
