package serverbackup

import (
	"archive/tar"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/agecrypt"
)

// entry is an entry of a crafted archive.
type entry struct {
	hdr  tar.Header
	body []byte
}

// explode reads a backup into its entries.
func explode(t *testing.T, archive []byte) []entry {
	t.Helper()
	plain, err := agecrypt.Decrypt(bytes.NewReader(archive), testPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(plain)
	var out []entry
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, entry{*h, b})
	}
}

// pack writes entries as a backup.
func pack(t *testing.T, entries []entry) []byte {
	t.Helper()
	var out bytes.Buffer
	w, err := agecrypt.Encrypt(&out, testPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(w)
	for _, e := range entries {
		h := e.hdr
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), w.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// editManifest changes the manifest entry of entries.
func editManifest(t *testing.T, entries []entry, edit func(*Manifest)) {
	t.Helper()
	var m Manifest
	if err := json.Unmarshal(entries[0].body, &m); err != nil {
		t.Fatal(err)
	}
	edit(&m)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	entries[0].body = b
}

func reg(name string, body []byte) entry {
	return entry{tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o600}, body}
}

// Each crafted archive is refused, by Check and by Restore, and a restore
// leaves nothing behind.
func TestTrappedArchives(t *testing.T) {
	s := newServer(t)
	archive, _, _ := s.backup()
	base := explode(t, archive)
	if len(base) < 6 || base[len(base)-1].hdr.Name != entryEnd {
		t.Fatalf("unexpected archive: %d entries", len(base))
	}
	firstObject := 3
	roomy := func(t *testing.T, e []entry) {
		editManifest(t, e, func(m *Manifest) { m.Objects += 10; m.ObjectBytes += 1 << 20 })
	}
	foreignDB := func(t *testing.T) []byte {
		path := filepath.Join(t.TempDir(), "other.db")
		conn, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(t.Context(), `CREATE TABLE photos (id INTEGER PRIMARY KEY, name TEXT)`); err != nil {
			t.Fatal(err)
		}
		_ = conn.Close()
		b, err := os.ReadFile(path) //nolint:gosec // G304: a test file
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cases := []struct {
		name string
		want error
		edit func(t *testing.T, e []entry) []entry
		// restoreOnly: Check writes nothing, so it cannot open the
		// database; Restore checks it.
		restoreOnly bool
	}{
		{"order changed", ErrNotBackup, func(_ *testing.T, e []entry) []entry {
			e[0], e[1] = e[1], e[0]
			return e
		}, false},
		{"objects out of order", ErrNotBackup, func(_ *testing.T, e []entry) []entry {
			e[firstObject], e[firstObject+1] = e[firstObject+1], e[firstObject]
			return e
		}, false},
		{"an object twice", ErrNotBackup, func(t *testing.T, e []entry) []entry {
			roomy(t, e)
			e = append(e[:firstObject+1], e[firstObject:]...)
			// The closing record counts the copy too: only the order
			// tells the duplicate.
			var end End
			if err := json.Unmarshal(e[len(e)-1].body, &end); err != nil {
				t.Fatal(err)
			}
			end.Objects++
			end.ObjectBytes += int64(len(e[firstObject].body))
			b, err := json.Marshal(end)
			if err != nil {
				t.Fatal(err)
			}
			e[len(e)-1].body = b
			return e
		}, false},
		{"a symbolic link", ErrNotBackup, func(t *testing.T, e []entry) []entry {
			roomy(t, e)
			link := entry{tar.Header{Typeflag: tar.TypeSymlink, Name: entryObjects + "00000000-0000-0000-0000-000000000000",
				Linkname: "/etc/passwd"}, nil}
			return append(e[:firstObject], append([]entry{link}, e[firstObject:]...)...)
		}, false},
		{"a name out of the folder", ErrNotBackup, func(t *testing.T, e []entry) []entry {
			roomy(t, e)
			return append(e[:firstObject], append([]entry{reg(entryObjects+"../x", []byte("x"))}, e[firstObject:]...)...)
		}, false},
		{"a path at the top", ErrNotBackup, func(_ *testing.T, e []entry) []entry {
			e[1].hdr.Name = "../secret.key"
			return e
		}, false},
		{"a key of a mounted space's thumbnail", ErrNotBackup, func(t *testing.T, e []entry) []entry {
			roomy(t, e)
			bad := reg(entryObjects+"mthumbs/"+uuid.NewString(), []byte("jpeg"))
			return append(e[:firstObject], append([]entry{bad}, e[firstObject:]...)...)
		}, false},
		{"an object larger than the manifest says", ErrNotBackup, func(_ *testing.T, e []entry) []entry {
			e[firstObject].body = append(e[firstObject].body, bytes.Repeat([]byte("x"), 1<<10)...)
			return e
		}, false},
		{"more objects than the manifest says", ErrNotBackup, func(_ *testing.T, e []entry) []entry {
			editManifest(t, e, func(m *Manifest) { m.Objects-- })
			return e
		}, false},
		{"a database of another size", ErrNotBackup, func(_ *testing.T, e []entry) []entry {
			e[2].body = e[2].body[:len(e[2].body)-512]
			return e
		}, false},
		{"a database that is not Orrby's", ErrNotBackup, func(t *testing.T, e []entry) []entry {
			e[2].body = foreignDB(t)
			editManifest(t, e, func(m *Manifest) { m.DatabaseBytes = int64(len(e[2].body)) })
			return e
		}, true},
		{"a damaged database", ErrNotBackup, func(_ *testing.T, e []entry) []entry {
			b := bytes.Clone(e[2].body)
			for i := 4096; i < len(b); i++ {
				b[i] ^= 0x5a
			}
			e[2].body = b
			return e
		}, true},
		{"not a database at all", ErrNotBackup, func(_ *testing.T, e []entry) []entry {
			e[2].body = bytes.Repeat([]byte("not sqlite"), 100)
			editManifest(t, e, func(m *Manifest) { m.DatabaseBytes = int64(len(e[2].body)) })
			return e
		}, false},
		{"a key too large", ErrNotBackup, func(_ *testing.T, e []entry) []entry {
			e[1].body = bytes.Repeat([]byte("k"), maxKey+1)
			return e
		}, false},
		{"another format", ErrNotBackup, func(_ *testing.T, e []entry) []entry {
			editManifest(t, e, func(m *Manifest) { m.Format = FormatVersion + 1 })
			return e
		}, false},
		{"no closing record", ErrIncomplete, func(_ *testing.T, e []entry) []entry { return e[:len(e)-1] }, false},
		{"a closing record that counts otherwise", ErrNotBackup, func(_ *testing.T, e []entry) []entry {
			e[len(e)-1].body = []byte(`{"objects":1,"object_bytes":1,"missing":[],"missing_count":0}`)
			return e
		}, false},
		{"an entry after the closing record", ErrNotBackup, func(_ *testing.T, e []entry) []entry {
			return append(e, reg("extra", []byte("x")))
		}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			entries := c.edit(t, append([]entry(nil), base...))
			crafted := pack(t, entries)
			_, _, err := Check(t.Context(), bytes.NewReader(crafted), testPassphrase, nil)
			if c.restoreOnly {
				if err != nil {
					t.Errorf("Check: %v", err)
				}
			} else if !errors.Is(err, c.want) {
				t.Errorf("Check: %v, want %v", err, c.want)
			}
			target, dir := localTarget(t, s.schema)
			_, _, err = Restore(t.Context(), bytes.NewReader(crafted), testPassphrase, target, nil)
			if !errors.Is(err, c.want) {
				t.Errorf("Restore: %v, want %v", err, c.want)
			}
			noStaging(t, dir)
			for _, name := range []string{"x", "secret.key"} {
				if _, err := os.Lstat(filepath.Join(filepath.Dir(dir), name)); err == nil {
					t.Errorf("%s written outside the data folder", name)
				}
			}
		})
	}
	// The untouched entries, packed again, pass: the cases above fail for
	// their own change.
	if _, _, err := Check(t.Context(), bytes.NewReader(pack(t, base)), testPassphrase, nil); err != nil {
		t.Fatalf("the archive packed again: %v", err)
	}
	if !strings.HasPrefix(base[firstObject].hdr.Name, entryObjects) {
		t.Fatalf("entry %d is %s", firstObject, base[firstObject].hdr.Name)
	}
}
