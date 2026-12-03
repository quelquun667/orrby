package space

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

const (
	nfc = "café"  // "café", é as one code point (Linux, Windows)
	nfd = "café" // "café", e + combining acute (macOS)
)

func TestCleanRel(t *testing.T) {
	for _, tc := range []struct {
		rel  string
		want error
	}{
		{"", nil},
		{"a", nil},
		{"Films/2024/vacances.mp4", nil},
		{nfc + "/" + nfd, nil},
		{"日本語/ファイル.txt", nil},
		{"a/.trash", nil},  // only the root's .trash is reserved
		{".hidden/x", nil}, // hidden files are a scanner choice, not a path rule
		{`a\..\b`, nil},    // a backslash is a plain character on Linux
		{"a b/ c ", nil},   // spaces are kept as they are on the disk
		{"..", ErrOutside},
		{"../etc/passwd", ErrOutside},
		{"a/../b", ErrOutside}, // refused even though it stays inside
		{"a/..", ErrOutside},
		{"/etc/passwd", ErrOutside},
		{"a//b", ErrBadPath},
		{"a/", ErrBadPath},
		{"./a", ErrBadPath},
		{"a/.", ErrBadPath},
		{"a\x00b", ErrBadPath},
		{"\xff\xfe", ErrBadPath},
		{".trash", ErrReserved},
		{".trash/b/x", ErrReserved},
		{".orrby-part-1", ErrReserved},
		{"a/.orrby-write-test", ErrReserved},
	} {
		got, err := CleanRel(tc.rel)
		if !errors.Is(err, tc.want) {
			t.Errorf("CleanRel(%q) error = %v, want %v", tc.rel, err, tc.want)
		}
		if err == nil && got != tc.rel {
			t.Errorf("CleanRel(%q) = %q, want it unchanged", tc.rel, got)
		}
	}
}

func TestValidNameAndJoin(t *testing.T) {
	for _, name := range []string{"", ".", "..", "a/b", "a\x00", "\xff", ".orrby-x"} {
		if ValidName(name) == nil {
			t.Errorf("ValidName(%q) accepted", name)
		}
	}
	for _, tc := range []struct {
		dir, name, want string
		err             error
	}{
		{"", "a", "a", nil},
		{"a", nfd, "a/" + nfd, nil},
		{"", ".trash", "", ErrReserved},
		{"a", ".trash", "a/.trash", nil},
		{"../x", "a", "", ErrOutside},
		{"a", "..", "", ErrBadName},
		{"a", "b/c", "", ErrBadName},
	} {
		got, err := Join(tc.dir, tc.name)
		if !errors.Is(err, tc.err) || got != tc.want {
			t.Errorf("Join(%q, %q) = %q, %v; want %q, %v", tc.dir, tc.name, got, err, tc.want, tc.err)
		}
	}
}

func TestTrashRel(t *testing.T) {
	got, err := TrashRel("0b1c", "photo.jpg")
	if err != nil || got != ".trash/0b1c/photo.jpg" {
		t.Fatalf("TrashRel = %q, %v", got, err)
	}
	if _, err := TrashRel("..", "x"); err == nil {
		t.Error("TrashRel accepted batch ..")
	}
	for _, tc := range []struct {
		rel string
		ok  bool
	}{
		{".trash/b/x", true},
		{".trash/b/x/y", true},
		{".trash/b", false},
		{".trash/b/../../etc", false},
		{"a/b/c", false},
		{"/.trash/b/x", false},
	} {
		if _, err := CleanTrashRel(tc.rel); (err == nil) != tc.ok {
			t.Errorf("CleanTrashRel(%q) error = %v, want ok %v", tc.rel, err, tc.ok)
		}
	}
}

func TestIndexable(t *testing.T) {
	for _, tc := range []struct {
		dir, name  string
		showHidden bool
		want       SkipReason
	}{
		{"", "Films", false, SkipNone},
		{"", nfd, false, SkipNone},
		{"", ".trash", true, SkipReserved},
		{"a", ".trash", true, SkipNone},
		{"a", ".orrby-part-x", true, SkipReserved},
		{"a", ".git", false, SkipHidden},
		{"a", ".git", true, SkipNone},
		{"a", "latin1-\xe9t\xe9.txt", false, SkipBadName},
	} {
		if got := Indexable(tc.dir, tc.name, tc.showHidden); got != tc.want {
			t.Errorf("Indexable(%q, %q, %v) = %q, want %q", tc.dir, tc.name, tc.showHidden, got, tc.want)
		}
	}
}

func TestContainsAndCheckRoot(t *testing.T) {
	if Contains("/srv/orrby", "/srv/orrby2") || !Contains("/srv", "/srv/orrby") || !Contains("/", "/x") {
		t.Fatal("Contains got a prefix wrong")
	}
	for _, tc := range []struct {
		root, mounts, data string
		want               RootReason
	}{
		{"/mnt/films", "/mnt", "/data", ""},
		{"/mnt/a/b", "/mnt", "/data", ""},
		{"/srv/orrby2", "/srv", "/srv/orrby", ""}, // a sibling with a longer name
		{"/srv/orrby", "/srv", "/srv/orrby", RootIsData},
		{"/srv", "/", "/srv/orrby", RootContainsData},
		{"/mnt", "/", "/mnt/data", RootContainsData},
		{"/srv/orrby/files", "/srv", "/srv/orrby", RootInsideData},
		{"/mnt", "/mnt", "/data", RootNotUnderMounts},
		{"/media/films", "/mnt", "/data", RootNotUnderMounts},
		{"/mnt/../etc", "/mnt", "/data", RootBadPath},
		{"mnt/films", "/mnt", "/data", RootBadPath},
	} {
		err := CheckRoot(tc.root, tc.mounts, tc.data)
		var re *RootError
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("CheckRoot(%q, %q, %q) = %v, want nil", tc.root, tc.mounts, tc.data, err)
		case tc.want != "" && (!errors.As(err, &re) || re.Reason != tc.want):
			t.Errorf("CheckRoot(%q, %q, %q) = %v, want %s", tc.root, tc.mounts, tc.data, err, tc.want)
		}
	}
}

func TestLinkTarget(t *testing.T) {
	for _, tc := range []struct {
		link, target, want string
		ok                 bool
	}{
		{"a/l", "b", "a/b", true},
		{"a/l", "../b", "b", true},
		{"a/l", "..", "", true}, // the root itself
		{"a/l", "../../etc/passwd", "", false},
		{"l", "../outside", "", false},
		{"a/l", "/etc/passwd", "", false},
		{"a/l", "/mnt/films/a/b", "", false}, // absolute, even pointing inside
		{"a/l", "", "", false},
		{"a/l", "x/../../../data/secret.key", "", false},
	} {
		got, ok := LinkTarget("/mnt/films", tc.link, tc.target)
		if got != tc.want || ok != tc.ok {
			t.Errorf("LinkTarget(%q, %q) = %q, %v; want %q, %v", tc.link, tc.target, got, ok, tc.want, tc.ok)
		}
	}
}

// fixture builds, in a temporary folder:
//
//	root/  file.txt, sub/inner.txt, café (NFC) and café (NFD) with different
//	       contents, and links: in -> sub/inner.txt, up -> .., esc ->
//	       ../outside/secret, abs -> /etc/passwd, chain -> sub/out, todata ->
//	       ../data/secret.key; sub/out -> ../../outside/secret
//	outside/secret
//	data/secret.key
func fixture(t *testing.T) (dir string, root *os.Root) {
	t.Helper()
	dir = t.TempDir()
	mk := func(p, content string) {
		t.Helper()
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, p string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(dir, p)); err != nil {
			t.Fatal(err)
		}
	}
	mk("root/file.txt", "file")
	mk("root/sub/inner.txt", "inner")
	mk("root/"+nfc, "nfc")
	mk("root/"+nfd, "nfd")
	mk("outside/secret", "secret")
	mk("data/secret.key", "key")
	link("sub/inner.txt", "root/in")
	link("..", "root/up")
	link("../outside/secret", "root/esc")
	link("/etc/passwd", "root/abs")
	link("../../outside/secret", "root/sub/out")
	link("sub/out", "root/chain")
	link("../data/secret.key", "root/todata")
	r, err := os.OpenRoot(filepath.Join(dir, "root"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return dir, r
}

func readIn(root *os.Root, rel string) (string, error) {
	f, err := OpenIn(root, rel)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(f)
	return string(b), err
}

func TestOpenInOnDisk(t *testing.T) {
	_, root := fixture(t)
	for _, tc := range []struct {
		rel, want string
	}{
		{"file.txt", "file"},
		{"sub/inner.txt", "inner"},
		{nfc, "nfc"}, // two names that only differ by normalization
		{nfd, "nfd"}, // are two files, each opened as named
	} {
		if got, err := readIn(root, tc.rel); err != nil || got != tc.want {
			t.Errorf("OpenIn(%q) = %q, %v; want %q", tc.rel, got, err, tc.want)
		}
	}
	for _, rel := range []string{
		"in",                // a link that stays inside: never followed (#329)
		"../outside/secret", // refused by CleanRel
		"/etc/passwd",
		"esc",     // relative link out of the root
		"abs",     // absolute link to /etc/passwd
		"chain",   // inside link to a link that leaves
		"sub/out", // link that leaves from a subfolder
		"todata",  // link into the data directory
		"up/outside/secret",
		"up/data/secret.key",
	} {
		if got, err := readIn(root, rel); err == nil {
			t.Errorf("OpenIn(%q) read %q, want a refusal", rel, got)
		}
	}
	if _, err := StatIn(root, "esc"); err == nil {
		t.Error("StatIn followed a link out of the root")
	}
	if fi, err := LstatIn(root, "esc"); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("LstatIn(esc) = %v, %v; want the link itself", fi, err)
	}
}

// TestOpenInAfterSwap: a folder replaced by a link to the outside after the
// space was opened (the time-of-check race of #33) is refused at the time of
// use.
func TestOpenInAfterSwap(t *testing.T) {
	dir, root := fixture(t)
	if _, err := readIn(root, "sub/inner.txt"); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "root", "sub")
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "outside"), sub); err != nil {
		t.Fatal(err)
	}
	if got, err := readIn(root, "sub/secret"); err == nil {
		t.Fatalf("OpenIn followed a swapped-in link out of the root: read %q", got)
	}
}

func TestResolveRoot(t *testing.T) {
	dir := t.TempDir()
	mounts, data := filepath.Join(dir, "mnt"), filepath.Join(dir, "mnt", "orrby")
	for _, p := range []string{filepath.Join(mounts, "films"), filepath.Join(data, "files"), filepath.Join(dir, "elsewhere")} {
		if err := os.MkdirAll(p, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "elsewhere"), filepath.Join(mounts, "away")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("orrby", filepath.Join(mounts, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mounts, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		root string
		want RootReason
	}{
		{filepath.Join(mounts, "films"), ""},
		{data, RootIsData},
		{filepath.Join(mounts, "alias"), RootIsData}, // a link to the data dir
		{filepath.Join(data, "files"), RootInsideData},
		{filepath.Join(mounts, "away"), RootNotUnderMounts}, // a link out of the mounts dir
		{filepath.Join(mounts, "none"), RootMissing},
		{filepath.Join(mounts, "file"), RootNotDir},
		{mounts + "/films/..", RootBadPath},
	} {
		got, err := ResolveRoot(tc.root, mounts, data)
		var re *RootError
		switch {
		case tc.want == "" && (err != nil || got != tc.root):
			t.Errorf("ResolveRoot(%q) = %q, %v; want it accepted", tc.root, got, err)
		case tc.want != "" && (!errors.As(err, &re) || re.Reason != tc.want):
			t.Errorf("ResolveRoot(%q) = %v, want %s", tc.root, err, tc.want)
		}
	}
	if _, err := ResolveRoot(mounts, filepath.Dir(mounts), data); err == nil {
		t.Error("ResolveRoot accepted a root that contains the data dir")
	}
}

// TestResolveRootAliases: one folder reached by two paths (bind mounts,
// Docker volumes) is caught by its identity. Bind mounts need root, so the
// identities are made up: the strings alone would accept every case.
func TestResolveRootAliases(t *testing.T) {
	dir := t.TempDir()
	mounts, data := filepath.Join(dir, "mnt"), filepath.Join(dir, "data")
	for _, p := range []string{filepath.Join(mounts, "x"), filepath.Join(data, "files", "ab")} {
		if err := os.MkdirAll(p, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(mounts, "x")
	for _, tc := range []struct {
		name  string
		alias map[string]string // path -> the path whose identity it has
		want  RootReason
	}{
		{"apart", nil, ""},
		{"root is data", map[string]string{root: data}, RootIsData},
		{"root is a folder of data", map[string]string{root: filepath.Join(data, "files", "ab")}, RootInsideData},
		{"data is a parent of root", map[string]string{mounts: data}, RootInsideData},
		{"root is a parent of data", map[string]string{dir: root}, RootContainsData},
	} {
		ids := map[string]FileID{}
		next := uint64(1)
		idOf := func(p string) (FileID, bool) {
			if a, ok := tc.alias[p]; ok {
				p = a
			}
			if _, ok := ids[p]; !ok {
				ids[p] = FileID{Dev: 1, Ino: next}
				next++
			}
			return ids[p], true
		}
		_, err := resolveRoot(root, mounts, data, idOf)
		var re *RootError
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v, want accepted", tc.name, err)
		case tc.want != "" && (!errors.As(err, &re) || re.Reason != tc.want):
			t.Errorf("%s: %v, want %s", tc.name, err, tc.want)
		}
	}
}
