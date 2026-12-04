package notes

import (
	"archive/zip"
	"bytes"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// What Orrby writes, it reads back exactly: every field, the text byte for
// byte (line ends, a leading rule, a BOM inside, a header-like start).
func TestMarkdownRoundTrip(t *testing.T) {
	at := time.Date(2026, 12, 4, 9, 0, 0, 123e6, time.UTC)
	for _, n := range []mdNote{
		{ID: "1234@orrby", Title: "Courses", Tags: []string{"maison", "Été"}, Pinned: true, Created: at, Updated: at.Add(time.Hour), Body: "# Courses\n\n- pain\n"},
		{ID: "x", Title: "", Body: ""},
		{ID: `a"b\c`, Title: `Guillemets "et" \ barres: #pas un commentaire`, Tags: []string{"a, b", "[c]", "'d'"}, Created: at, Updated: at,
			Body: "---\ntitle: piège\n---\ntexte\r\nfin sans saut"},
		{ID: "u", Title: "Unicode \u200d ok", Body: "\ufeffBOM au début du texte\n\u2028\n"},
	} {
		var b bytes.Buffer
		if err := writeMarkdown(&b, n); err != nil {
			t.Fatal(err)
		}
		h, body := readMarkdown(b.String())
		if !h.Found || h.ID != n.ID || !h.HasTitle || h.Title != n.Title || h.Pinned != n.Pinned ||
			!slices.Equal(h.Tags, n.Tags) || body != n.Body ||
			!h.Created.Equal(n.Created.UTC()) || !h.Updated.Equal(n.Updated.UTC()) {
			t.Errorf("round trip of %+v\ngave %+v and body %q\nfrom %s", n, h, body, b.String())
		}
	}
}

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS("testdata"), name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The headers other applications write: Obsidian (tags as "- a" lines, a
// date without a zone, keys of its own), Joplin (its dates, its keys, and
// Windows line ends), Bear (no header; a rule further down is text).
func TestMarkdownOtherApps(t *testing.T) {
	h, body := readMarkdown(readFixture(t, "obsidian.md"))
	if !h.Found || h.HasTitle || h.ID != "" || !slices.Equal(h.Tags, []string{"maison", "#courses"}) ||
		!h.Created.Equal(time.Date(2026, 11, 30, 9, 15, 0, 0, time.UTC)) || !h.Updated.IsZero() ||
		!strings.HasPrefix(body, "# Courses\n") {
		t.Errorf("Obsidian: %+v %q", h, body)
	}

	joplin := strings.ReplaceAll(readFixture(t, "joplin.md"), "\n", "\r\n")
	h, body = readMarkdown(joplin)
	if !h.Found || !h.HasTitle || h.Title != "Réunion du lundi" || !slices.Equal(h.Tags, []string{"travail", "réunions"}) ||
		!h.Updated.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) ||
		!h.Created.Equal(time.Date(2026, 11, 30, 8, 30, 0, 0, time.UTC)) || body != "\r\nOrdre du jour : budget.\r\n" {
		t.Errorf("Joplin: %+v %q", h, body)
	}

	bear := readFixture(t, "bear.md")
	if h, body = readMarkdown(bear); h.Found || body != bear {
		t.Errorf("Bear: %+v %q", h, body)
	}
}

// A first line "---" that does not open a header leaves the file whole:
// no closing line, a line that is not "key: value", or a header too long.
func TestMarkdownNotAHeader(t *testing.T) {
	for _, s := range []string{
		"---\nune ligne de texte\n---\nsuite",
		"---\ntitle: sans fin\n",
		"---\nkey:value\n---\n",
		"---\n" + strings.Repeat("x: y\n", maxHeader/5+1) + "---\n",
		"--- \nno: header? yes\n",
		"",
		"---",
	} {
		if h, body := readMarkdown(s); h.Found || body != s {
			t.Errorf("readMarkdown(%.40q) = %+v, %.40q", s, h, body)
		}
	}
	// A BOM before the header is dropped; tag: and plain lists are read.
	h, body := readMarkdown("\ufeff---\ntag: a, b\npinned: yes\nid: abc # note\n...\nx")
	if !h.Found || !slices.Equal(h.Tags, []string{"a", "b"}) || !h.Pinned || h.ID != "abc" || body != "x" {
		t.Errorf("got %+v %q", h, body)
	}
}

// File names fit every system, keep no separator nor "..", are bounded,
// and two equal titles give "Title (2)", case aside.
func TestSafeFileNames(t *testing.T) {
	cases := map[string]string{ //nolint:gosec // G101: file names and their safe form, no credential
		"Courses":             "Courses",
		"a/b\\c:d*e?f\"g<h>|": "a_b_c_d_e_f_g_h__",
		"..":                  "Untitled",
		"../../etc/passwd":    "_._.._etc_passwd",
		".env":                "_env",
		"  ":                  "Untitled",
		"fin.":                "fin",
		"CON":                 "_CON",
		"nul.txt":             "_nul.txt",
		"Console":             "Console",
		"a\u202eb\x00c":       "a_b_c",
		// Characters Windows writes as "/", "\" or "." in an ANSI code page.
		"\uff0e\uff0e\uff0fetc\uff3cx": "___etc_x",
		"a\u2215b\u2044c\u29f8d":       "a_b_c_d",
		// The other names Windows keeps, whatever the case and extension.
		"COM0":        "_COM0",
		"lpt0.md":     "_lpt0.md",
		"COM\u00b9":   "_COM\u00b9",
		"com\u00b2.x": "_com\u00b2.x",
		"Com\u00b3":   "_Com\u00b3",
		"LPT\u00b9":   "_LPT\u00b9",
		"lpt\u00b2":   "_lpt\u00b2",
		"LPT\u00b3.a": "_LPT\u00b3.a",
		"CONIN$":      "_CONIN$",
		"conout$.txt": "_conout$.txt",
		"Conin$ .md":  "_Conin$ .md",
		"COM10":       "COM10",
		"CONIN":       "CONIN",
	}
	for in, want := range cases {
		if got := safeFileName(in); got != want {
			t.Errorf("safeFileName(%q) = %q, want %q", in, got, want)
		}
	}
	long := safeFileName(strings.Repeat("é", 300))
	if len(long) > maxFileStem || !strings.HasPrefix(long, "éé") || strings.ContainsRune(long, '�') {
		t.Errorf("long name %q (%d bytes)", long, len(long))
	}
	s := nameSet{}
	got := []string{s.unique("Titre", ".md"), s.unique("titre", ".md"), s.unique("Titre", ".md"), s.unique("Titre (2)", ".md")}
	if !slices.Equal(got, []string{"Titre", "titre (2)", "Titre (3)", "Titre (2) (2)"}) {
		t.Errorf("unique = %q", got)
	}
	if !folderOf("a_b (3)", "a/b") || !folderOf("A_B", "a/b") || folderOf("a_b (1)", "a/b") || folderOf("autre", "a/b") {
		t.Error("folderOf")
	}
}

// The names of the entries of a zip: a notebook from the first folder, a
// deeper one flagged, ".." refused, hidden files and __MACOSX ignored.
func TestSplitZipPath(t *testing.T) {
	cases := map[string]zipPath{
		"a.md":               {File: "a.md"},
		"Travail/a.md":       {Folder: "Travail", File: "a.md"},
		`Travail\Sous\a.md`:  {Folder: "Travail", Nested: true, File: "a.md"},
		"./x/./a.md":         {Folder: "x", File: "a.md"},
		"../a.md":            {Bad: true, File: "../a.md"},
		"x/../../a.md":       {Bad: true, File: "x/../../a.md"},
		".obsidian/app.json": {Ignore: true},
		"__MACOSX/._a.md":    {Ignore: true},
		"Travail/.DS_Store":  {Ignore: true},
		"Travail/":           {Ignore: true},
		"/abs/a.md":          {Folder: "abs", File: "a.md"},
	}
	for in, want := range cases {
		if got := splitZipPath(in); got != want {
			t.Errorf("splitZipPath(%q) = %+v, want %+v", in, got, want)
		}
	}
	if stem, ok := markdownStem("Note.MD"); !ok || stem != "Note" {
		t.Error("markdownStem .MD")
	}
	if _, ok := markdownStem("image.png"); ok {
		t.Error("markdownStem .png")
	}
}

// zipOf builds a zip in memory: name → content.
func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, name := range slices.Sorted(mapsKeys(files)) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(files[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func mapsKeys(m map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// countingReaderAt counts the bytes read from a zip.
type countingReaderAt struct {
	r    *bytes.Reader
	read int64
}

func (c *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.r.ReadAt(p, off)
	c.read += int64(n)
	return n, err
}

// A zip bomb is refused before any entry is read: too many entries (even
// when the end record lies about their number), an entry that declares
// more than the ceiling, an extreme ratio. A good zip opens.
func TestOpenZipRefusesBombs(t *testing.T) {
	open := func(b []byte) (int64, error) {
		c := &countingReaderAt{r: bytes.NewReader(b)}
		_, err := openZip(c, int64(len(b)))
		return c.read, err
	}
	if _, err := open(zipOf(t, map[string]string{"a.md": "x"})); err != nil {
		t.Fatalf("a good zip: %v", err)
	}
	if _, err := open(zipOf(t, map[string]string{})); err != nil {
		t.Fatalf("an empty zip: %v", err)
	}
	if _, err := open([]byte("not a zip at all, but long enough to hold an end record")); !errors.Is(err, errZipInvalid) {
		t.Errorf("not a zip: %v", err)
	}

	// Many entries: empty files, one more than the bound.
	many := map[string]string{}
	for i := range maxZipEntries + 1 {
		many[strings.Repeat("d", 1+i%7)+"/"+strconv.Itoa(i)] = ""
	}
	b := zipOf(t, many)
	if read, err := open(b); !errors.Is(err, errZipTooLarge) || read > int64(len(b)) {
		t.Errorf("too many entries: %v after %d bytes", err, read)
	}
	// The same, with the end record saying 1 entry (archive/zip compares
	// 16 bits only, and would read them all).
	lie := slices.Clone(b)
	end := bytes.LastIndex(lie, []byte("PK\x05\x06"))
	lie[end+8], lie[end+9], lie[end+10], lie[end+11] = 1, 0, 1, 0
	if read, err := open(lie); err == nil || read > int64(len(b)) {
		t.Errorf("a lying count: %v after %d bytes", err, read)
	}

	// An entry of 300 MiB of zeros, packed to some 300 KiB: refused by its
	// declared size; read: the directory and the end only.
	var big bytes.Buffer
	zw := zip.NewWriter(&big)
	w, _ := zw.Create("big.md")
	zeros := make([]byte, 1<<20)
	for range 300 {
		_, _ = w.Write(zeros)
	}
	_ = zw.Close()
	if read, err := open(big.Bytes()); !errors.Is(err, errZipTooLarge) || read > 70<<10 {
		t.Errorf("an entry of 300 MiB: %v after %d bytes", err, read)
	}
	// An entry of 8 MiB of zeros (under the ceiling): an extreme ratio.
	big.Reset()
	zw = zip.NewWriter(&big)
	w, _ = zw.Create("ratio.md")
	for range 8 {
		_, _ = w.Write(zeros)
	}
	_ = zw.Close()
	if read, err := open(big.Bytes()); !errors.Is(err, errZipBomb) || read > 70<<10 {
		t.Errorf("an extreme ratio: %v after %d bytes", err, read)
	}
}
