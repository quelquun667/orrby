//go:build linux

package control

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// longDataDir is a real data folder whose socket path is over the 107 bytes
// of a Unix socket.
func longDataDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(shortDir(t), strings.Repeat("long-data-folder-", 8))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if n, limit, tooLong := PathTooLong(SocketPath(dir)); !tooLong {
		t.Fatalf("the test folder is not long enough: %d bytes, limit %d", n, limit)
	}
	return dir
}

// A long ORRBY_DATA_DIR: the server's listen and the command both say why,
// and what to do (a shorter folder, or a short symbolic link), in both
// languages (owner's decision, 2026-12-03).
func TestLongDataDirIsSaidClearly(t *testing.T) {
	dir := longDataDir(t)
	path := SocketPath(dir)

	_, err := listen(path)
	if !errors.Is(err, ErrPathTooLong) || !strings.Contains(err.Error(), "107") {
		t.Errorf("listen = %v, want ErrPathTooLong naming 107", err)
	}

	for lang, want := range map[string][]string{
		"en": {path, "bytes", "107", "ORRBY_DATA_DIR", "symbolic link"},
		"fr": {path, "octets", "107", "ORRBY_DATA_DIR", "lien symbolique"},
	} {
		var errOut strings.Builder
		code := Main([]string{"list"}, Env{DataDir: dir, Stdin: strings.NewReader(""),
			Stdout: &strings.Builder{}, Stderr: &errOut, Lang: lang})
		if code != ExitFailed {
			t.Errorf("%s: exit %d, want %d", lang, code, ExitFailed)
		}
		for _, w := range want {
			if !strings.Contains(errOut.String(), w) {
				t.Errorf("%s: stderr %q lacks %q", lang, errOut.String(), w)
			}
		}
	}
}

// What the message advises works: a short symbolic link to the long data
// folder is a data directory the socket opens in, and the command passes
// through it.
func TestShortLinkToLongDataDirWorks(t *testing.T) {
	long := longDataDir(t)
	link := filepath.Join(shortDir(t), "d")
	if err := os.Symlink(long, link); err != nil {
		t.Fatal(err)
	}
	if _, _, tooLong := PathTooLong(SocketPath(link)); tooLong {
		t.Fatalf("the link path is still too long: %s", SocketPath(link))
	}

	srv, err := Start(Options{Path: SocketPath(link), Admin: newFake(), Lang: "en",
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)

	// The socket really is in the long folder, and private there.
	fi, err := os.Lstat(filepath.Join(long, "run", "orrby.sock"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket in the long folder: %v, %v", fi, err)
	}
	code, out, errOut := run(link, "", false, "list")
	if code != ExitOK || !strings.Contains(out, "COMPONENT") {
		t.Errorf("list through the link = %d %q %q", code, out, errOut)
	}
}
