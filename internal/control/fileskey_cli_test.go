package control

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// testNow is the date written in the recovery key files of the tests.
var testNow = time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)

// testFilesKey is a made-up files key (00 01 ... 1f, id 9e4d0b08ef4dbef7).
func testFilesKey() []byte {
	k := make([]byte, 32)
	for i := range k {
		k[i] = byte(i)
	}
	return k
}

// filesKeyFake is the registry with the API server's files-key methods; its
// import stores whatever it is given (the id is checked by the socket).
type filesKeyFake struct {
	*fakeAdmin
	mu       sync.Mutex
	id       string
	imported [][]byte
	exported int
}

func (f *filesKeyFake) FilesKeyID(context.Context) (string, error) { return f.id, nil }

func (f *filesKeyFake) ExportFilesKey(context.Context, string) (string, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exported++
	_, body := filecrypt.RecoveryFile(testFilesKey(), testNow)
	return f.id, body, nil
}

func (f *filesKeyFake) ImportFilesKey(_ context.Context, _ string, key []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imported = append(f.imported, key)
	return filecrypt.KeyID(key), nil
}

func startFilesKey(t *testing.T) (string, *filesKeyFake) {
	t.Helper()
	dir := shortDir(t)
	fake := &filesKeyFake{fakeAdmin: newFake(), id: filecrypt.KeyID(testFilesKey())}
	srv, err := Start(Options{Path: SocketPath(dir), Admin: fake, Lang: "en",
		Logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return dir, fake
}

// TestFilesKeyImportMismatch: a recovery key of another key is refused
// (exit 1) and never handed to the server; a mistyped one too; the key in
// use is imported.
func TestFilesKeyImportMismatch(t *testing.T) {
	dir, fake := startFilesKey(t)
	files := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(files, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	other := make([]byte, 32)
	other[0] = 0xff
	_, otherFile := filecrypt.RecoveryFile(other, testNow)
	_, right := filecrypt.RecoveryFile(testFilesKey(), testNow)
	good := filecrypt.EncodeRecovery(testFilesKey())
	for name, tc := range map[string]struct{ text, want string }{
		"other":    {string(otherFile), "is not the files key in use"},
		"mistyped": {strings.Replace(good, "AAAQ", "AAAR", 1), "holds no recovery key, or it is mistyped"},
	} {
		code, out, errOut := run(dir, "", false, "files-key", "import", "--in", write(name, tc.text))
		if code != ExitFailed || !strings.Contains(errOut, tc.want) || out != "" {
			t.Errorf("%s: import = %d %q %q", name, code, out, errOut)
		}
		if strings.Contains(errOut+out, "ORRBY-FILES-KEY") {
			t.Errorf("%s: the output shows the key", name)
		}
	}
	if len(fake.imported) != 0 {
		t.Fatalf("a refused key reached the server: %d", len(fake.imported))
	}
	code, out, errOut := run(dir, "", false, "files-key", "import", "--in", write("right", string(right)))
	if code != ExitOK || out != "Imported the files key (id 9e4d0b08ef4dbef7).\n" {
		t.Fatalf("import = %d %q %q", code, out, errOut)
	}
	if len(fake.imported) != 1 || !bytes.Equal(fake.imported[0], testFilesKey()) {
		t.Errorf("imported %d keys", len(fake.imported))
	}
}

// TestFilesKeyExportStdout: --out - writes the recovery key file to the
// standard output (for docker exec ... > file), the message to the errors;
// --out <file> writes a new 0600 file and refuses one that exists, before
// asking the server.
func TestFilesKeyExportStdout(t *testing.T) {
	dir, fake := startFilesKey(t)
	_, want := filecrypt.RecoveryFile(testFilesKey(), testNow)
	code, out, errOut := run(dir, "", false, "files-key", "export", "--out", "-")
	if code != ExitOK || out != string(want) || !strings.Contains(errOut, "Wrote the recovery key (id 9e4d0b08ef4dbef7)") {
		t.Fatalf("export --out - = %d %q %q", code, out, errOut)
	}
	p := filepath.Join(t.TempDir(), "key.txt")
	if code, out, errOut := run(dir, "", false, "files-key", "export", "--out="+p); code != ExitOK || strings.Contains(out, "ORRBY-FILES-KEY") {
		t.Fatalf("export --out file = %d %q %q", code, out, errOut)
	}
	if b, err := os.ReadFile(p); err != nil || !bytes.Equal(b, want) {
		t.Fatalf("file written: %v", err)
	}
	if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("mode of the file: %v %v", st.Mode(), err)
	}
	before := fake.exported
	if code, _, errOut := run(dir, "", false, "files-key", "export", "--out", p); code != ExitFailed || !strings.Contains(errOut, "exists already") {
		t.Errorf("export over a file = %d %q", code, errOut)
	}
	if fake.exported != before {
		t.Error("the server was asked although the file exists")
	}
	for _, args := range [][]string{{"files-key"}, {"files-key", "export"}, {"files-key", "import"}, {"files-key", "export", "--in", "x"}} {
		if code, _, _ := run(dir, "", false, args...); code != ExitUsage {
			t.Errorf("%v = %d, want usage", args, code)
		}
	}
}
