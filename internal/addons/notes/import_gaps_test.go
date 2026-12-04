package notes

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

// The byte ceiling is checked before anything is written, as the one of
// notes: an account one byte from its text ceiling refuses an import that
// adds two, with the figures laid flat.
func TestImportBytesCeilingBeforeAnyWrite(t *testing.T) {
	e := newEnv(t)
	e.seed(alex, 1, MaxBytesPerAccount-1)
	e.failWrites()
	rec := e.importZip(alex, "merge", zipOf(t, map[string]string{"a.md": "ab"}))
	code, ol := overLimitOf(t, rec)
	if code != "import_over_limit" || ol != (overLimit{"bytes", MaxBytesPerAccount - 1, 2, MaxBytesPerAccount}) {
		t.Errorf("bytes: %s %+v", code, ol)
	}
	var flat struct {
		Error map[string]json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &flat); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"unit", "existing", "adding", "limit"} {
		if _, ok := flat.Error[k]; !ok {
			t.Errorf("error has no %q: %s", k, rec.Body)
		}
	}
	if n := e.countRows(`SELECT count(*) FROM a_notes_notes WHERE owner_id = ?`, alex); n != 1 {
		t.Errorf("%d notes after a refused import, want 1", n)
	}
}

// flipReader serves a zip whose text changes after the first read: from the
// second read of the bytes from..to on, they are other bytes.
type flipReader struct {
	data     []byte
	from, to int
	reads    int // reads that touch the text
}

func (r *flipReader) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(r.data)) {
		return 0, io.EOF
	}
	src := r.data
	if off >= int64(r.from) && off < int64(r.to) {
		r.reads++
	}
	if r.reads > 1 {
		src = bytes.Clone(r.data)
		for i := r.from; i < r.to; i++ {
			src[i] = 'Z'
		}
	}
	n := copy(p, src[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// A text read again when it is written must be the one read first: an entry
// that reads differently the second time fails the import, and nothing is
// written.
func TestImportEntryReadDifferentlyTwice(t *testing.T) {
	e := newEnv(t)
	defer func(v int64) { maxHeldText = v }(maxHeldText)
	maxHeldText = 0
	// A stored entry with no checksum (zero), so that only the digest of the
	// text can notice the change.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	text := []byte("le texte de la note")
	w, err := zw.CreateRaw(&zip.FileHeader{Name: "a.md", Method: zip.Store, UncompressedSize64: uint64(len(text)), CompressedSize64: uint64(len(text))})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(text); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	from := bytes.Index(data, text)
	if from < 0 {
		t.Fatal("text not found in the zip")
	}
	fr := &flipReader{data: data, from: from, to: from + len(text)}
	zr, err := zip.NewReader(fr, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	e.h.CallerID = alex
	_, err = runImport(t.Context(), e.h, alex, zr, false)
	if err == nil || err.Error() != "notes: an entry of the zip read differently twice" {
		t.Fatalf("runImport error = %v, want the entry read differently twice", err)
	}
	if n := e.countRows(`SELECT count(*) FROM a_notes_notes`); n != 0 {
		t.Errorf("%d notes written, want 0", n)
	}
}

// A duplicate is left out before it counts: an account one note from its
// ceiling takes the first of two entries of one identity, and lists the
// second as a duplicate instead of refusing the import.
func TestImportDuplicateAtNotesCeiling(t *testing.T) {
	e := newEnv(t)
	e.seed(alex, MaxNotesPerAccount-1, 0)
	rec := e.importZip(alex, "merge", zipOf(t, map[string]string{
		"a.md": "---\nid: \"same\"\ntitle: Premier\n---\nle premier",
		"b.md": "---\nid: \"same\"\ntitle: Second\n---\nle second",
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("import = %d %s", rec.Code, rec.Body)
	}
	var res importResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Added != 1 || len(res.Skipped) != 1 || res.Skipped[0] != (skippedJSON{Name: "Second", Reason: "duplicate"}) {
		t.Errorf("import = %+v", res)
	}
	if n := e.countRows(`SELECT count(*) FROM a_notes_notes WHERE owner_id = ?`, alex); n != MaxNotesPerAccount {
		t.Errorf("%d notes, want %d", n, MaxNotesPerAccount)
	}
}
