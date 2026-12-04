package api

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

// zt builds the nodes of a zip plan test.
func ztNode(id, parent, name string, isDir bool, size int64) store.Node {
	n := store.Node{ID: id, Name: name, IsDir: isDir, Size: size, InheritAcl: true,
		ParentID: sql.NullString{String: parent, Valid: parent != ""}}
	if !isDir {
		n.ObjectKey = sql.NullString{String: "k-" + id, Valid: true}
	}
	return n
}

const ztUser = 7

// ztRoot is a selected item of a shared space where user 7 reads
// everything, unless acl says otherwise.
func ztRoot(n store.Node, below []store.Node, acl aclIndex) zipRoot {
	if acl.byNode == nil {
		acl.byNode = map[string][]access.Entry{}
	}
	if acl.root == nil {
		acl.root = []access.Entry{{Type: access.User, ID: ztUser, Level: access.Read}}
	}
	return zipRoot{
		Judge: recentJudge{Person: access.Person{UserID: ztUser}, Space: access.Space{Kind: access.Shared}},
		Node:  n, Chain: acl.chain([]store.Node{n}), Below: below, ACL: acl,
	}
}

func ztPaths(p zipPlan) string {
	var out []string
	for _, e := range p.Entries {
		out = append(out, e.Path)
	}
	return strings.Join(out, " | ")
}

var bigLimits = zipLimits{Entries: 1000, Bytes: 1 << 40}

func TestPlanZipTreeAndAccess(t *testing.T) {
	trashed := ztNode("t", "p", "old.txt", false, 1)
	trashed.DeletedAt = sql.NullInt64{Int64: 1, Valid: true}
	hidden := ztNode("h", "p", "HR", true, 0)
	hidden.InheritAcl, hidden.HiddenWithoutAccess = false, true
	drop := ztNode("d", "p", "Inbox", true, 0)
	drop.InheritAcl = false
	noBlob := ztNode("u", "p", "partial.bin", false, 3)
	noBlob.ObjectKey = sql.NullString{}
	below := []store.Node{
		ztNode("y", "p", "2024", true, 0),
		ztNode("a", "y", "a.jpg", false, 10),
		ztNode("b", "y", "b.txt", false, 5),
		ztNode("e", "p", "Empty", true, 0),
		trashed, hidden, ztNode("hs", "h", "salaries.csv", false, 9),
		drop, ztNode("ds", "d", "letter.txt", false, 4), noBlob,
		ztNode("z", "p", "notes.md", false, 2),
	}
	acl := aclIndex{byNode: map[string][]access.Entry{
		"d": {{Type: access.User, ID: ztUser, Level: access.Drop}},
	}}
	plan, err := planZip([]zipRoot{ztRoot(ztNode("p", "", "Photos", true, 0), below, acl)}, bigLimits)
	if err != nil {
		t.Fatal(err)
	}
	want := "Photos/ | Photos/2024/ | Photos/2024/a.jpg | Photos/2024/b.txt | Photos/Empty/ | Photos/notes.md"
	if got := ztPaths(plan); got != want {
		t.Fatalf("paths = %s\nwant %s", got, want)
	}
	if plan.Files != 3 || plan.Bytes != 17 {
		t.Errorf("files, bytes = %d, %d; want 3, 17", plan.Files, plan.Bytes)
	}
	for _, never := range []string{"HR", "salaries", "Inbox", "letter", "old", "partial"} {
		if strings.Contains(ztPaths(plan), never) {
			t.Errorf("%q is named in the zip", never)
		}
	}
	if zipName(plan, "2026-11-20") != "Photos.zip" {
		t.Errorf("zipName = %q", zipName(plan, "2026-11-20"))
	}

	// The same folder with read on HR: it comes in, with what it holds.
	acl.byNode["h"] = []access.Entry{{Type: access.User, ID: ztUser, Level: access.Read}}
	plan, _ = planZip([]zipRoot{ztRoot(ztNode("p", "", "Photos", true, 0), below, acl)}, bigLimits)
	if !strings.Contains(ztPaths(plan), "Photos/HR/salaries.csv") {
		t.Errorf("HR with read: %s", ztPaths(plan))
	}
	// A file under a folder one may read, but not readable itself.
	below[6].InheritAcl = false
	acl.byNode["hs"] = []access.Entry{{Type: access.User, ID: ztUser, Level: access.None}}
	plan, _ = planZip([]zipRoot{ztRoot(ztNode("p", "", "Photos", true, 0), below, acl)}, bigLimits)
	if strings.Contains(ztPaths(plan), "salaries") {
		t.Errorf("a file at none is in the zip: %s", ztPaths(plan))
	}
}

func TestPlanZipRootRules(t *testing.T) {
	file := func(id, name string) zipRoot { return ztRoot(ztNode(id, "", name, false, 1), nil, aclIndex{}) }
	// Same names from two places, a case difference, an id twice, an item
	// inside a selected folder.
	inner := file("in", "inside.txt")
	inner.Ancestors = []string{"f"}
	folder := ztRoot(ztNode("f", "", "Docs", true, 0), []store.Node{ztNode("in", "f", "inside.txt", false, 1)}, aclIndex{})
	roots := []zipRoot{file("1", "x.txt"), file("2", "x.txt"), file("3", "X.TXT"), file("1", "x.txt"), inner, folder}
	plan, err := planZip(roots, bigLimits)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ztPaths(plan), "x.txt | x (2).txt | X (3).TXT | Docs/ | Docs/inside.txt"; got != want {
		t.Errorf("paths = %s; want %s", got, want)
	}
	if zipName(plan, "2026-11-20") != "Orrby-2026-11-20.zip" {
		t.Errorf("zipName = %q", zipName(plan, "2026-11-20"))
	}

	// A root the caller may not read, a hidden one, a trashed one: nothing
	// is left, so nothing is found.
	none := ztRoot(ztNode("n", "", "secret.txt", false, 1), nil, aclIndex{root: []access.Entry{{Type: access.User, ID: 99, Level: access.Full}}})
	gone := file("g", "gone.txt")
	gone.Node.DeletedAt = sql.NullInt64{Int64: 1, Valid: true}
	if p, err := planZip([]zipRoot{none, gone}, bigLimits); !errors.Is(err, errNodeNotFound) {
		t.Errorf("unreadable roots: %s, err = %v; want errNodeNotFound", ztPaths(p), err)
	}
	// A root in a folder hidden from the caller (its chain says so).
	inHidden := file("ih", "in-hidden.txt")
	inHidden.Chain = append(inHidden.Chain[:1:1], access.Node{InheritACL: false, HiddenWithoutAccess: true},
		access.Node{InheritACL: true, Entries: []access.Entry{{Type: access.User, ID: ztUser, Level: access.Read}}})
	inHidden.Chain[0].Entries = []access.Entry{{Type: access.User, ID: ztUser, Level: access.Read}}
	if _, err := planZip([]zipRoot{inHidden}, bigLimits); !errors.Is(err, errNodeNotFound) {
		t.Errorf("a root inside a hidden folder: err = %v; want errNodeNotFound", err)
	}
}

func TestPlanZipMounted(t *testing.T) {
	below := []store.Node{ztNode("e", "m", ".env", false, 1), ztNode("v", "m", "video.mkv", false, 4)}
	for _, n := range below {
		n.ObjectKey = sql.NullString{}
	}
	below[1].ObjectKey = sql.NullString{} // a mounted file has no blob
	root := ztRoot(ztNode("m", "", "Films", true, 0), below, aclIndex{})
	root.Judge.Mounted, root.Judge.Available, root.Judge.Space.Kind = true, true, access.Mounted
	plan, err := planZip([]zipRoot{root}, bigLimits)
	if err != nil || ztPaths(plan) != "Films/ | Films/video.mkv" {
		t.Fatalf("mounted, dot names not shown: %s, %v", ztPaths(plan), err)
	}
	root.Judge.ShowHidden = true
	if plan, _ = planZip([]zipRoot{root}, bigLimits); ztPaths(plan) != "Films/ | Films/.env | Films/video.mkv" {
		t.Errorf("mounted, dot names shown: %s", ztPaths(plan))
	}
	root.Judge.Available = false
	if _, err := planZip([]zipRoot{root}, bigLimits); !errors.Is(err, errNodeNotFound) {
		t.Errorf("offline space: err = %v", err)
	}
}

func TestPlanZipLimits(t *testing.T) {
	below := []store.Node{ztNode("a", "f", "a", false, 600), ztNode("b", "f", "b", false, 600)}
	root := func() zipRoot { return ztRoot(ztNode("f", "", "F", true, 0), below, aclIndex{}) }
	if _, err := planZip([]zipRoot{root()}, zipLimits{Entries: 3, Bytes: 1200}); err != nil {
		t.Errorf("at the limits: %v", err)
	}
	if _, err := planZip([]zipRoot{root()}, zipLimits{Entries: 2, Bytes: 1 << 20}); !errors.Is(err, errZipTooLarge) {
		t.Errorf("over the entries: %v", err)
	}
	if _, err := planZip([]zipRoot{root()}, zipLimits{Entries: 10, Bytes: 1199}); !errors.Is(err, errZipTooLarge) {
		t.Errorf("over the bytes: %v", err)
	}
}

func TestZipNames(t *testing.T) {
	for in, want := range map[string]string{
		"a.txt": "a.txt", "..": "_", ".": "_", "": "_", `a\..\b`: "a_.._b", "x\x01y": "x_y",
		"bad\xffutf8": "bad_utf8", "Ünïcødé 📷.jpg": "Ünïcødé 📷.jpg", "a/b": "a_b",
	} {
		if got := zipSegment(in); got != want {
			t.Errorf("zipSegment(%q) = %q; want %q", in, got, want)
		}
	}
	for p, want := range map[string]bool{
		"a/b.txt": true, "a/": true, "a/b/": true, "/a": false, "../a": false, "a/../b": false,
		`a\b`: false, "a//b": false, "./a": false, "": false, "a/./b": false, "a\x00": false,
	} {
		if zipPathSafe(p) != want {
			t.Errorf("zipPathSafe(%q) = %v", p, !want)
		}
	}
	// Whatever the names, every planned path is safe.
	var below []store.Node
	for i, name := range []string{"..", ".", `..\..\evil`, "\x7f", "a\xff", "/abs"} {
		below = append(below, ztNode(string(rune('a'+i)), "r", name, i%2 == 0, 1))
	}
	plan, err := planZip([]zipRoot{ztRoot(ztNode("r", "", "..", true, 0), below, aclIndex{})}, bigLimits)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range plan.Entries {
		if !zipPathSafe(e.Path) {
			t.Errorf("unsafe path %q", e.Path)
		}
	}
	for name, want := range map[string]bool{"a.JPG": true, "b.mkv": true, "c.zip": true, "d.txt": false, "e": false, "f.docx": true} {
		if zipStored(name) != want {
			t.Errorf("zipStored(%q) = %v", name, !want)
		}
	}
}

func TestWriteZip(t *testing.T) {
	entries := []zipEntry{
		{Path: "Été/", Node: store.Node{IsDir: true}},
		{Path: "Été/photo.jpg", Node: store.Node{ID: "1", Name: "photo.jpg"}},
		{Path: "Été/gone.txt", Node: store.Node{ID: "2", Name: "gone.txt"}},
		{Path: "Été/notes.txt", Node: store.Node{ID: "3", Name: "notes.txt"}},
	}
	content := map[string]string{"1": "jpeg bytes", "3": strings.Repeat("note ", 1000)}
	open := func(e zipEntry) (io.ReadCloser, error) {
		if e.Node.ID == "2" {
			return nil, errZipSkip
		}
		return io.NopCloser(strings.NewReader(content[e.Node.ID])), nil
	}
	var buf bytes.Buffer
	if err := writeZip(t.Context(), &buf, entries, open, nil); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
		if f.Flags&0x800 == 0 {
			t.Errorf("%s: no UTF-8 flag", f.Name)
		}
		if f.Name == "Été/photo.jpg" && f.Method != zip.Store || f.Name == "Été/notes.txt" && f.Method != zip.Deflate {
			t.Errorf("%s: method %d", f.Name, f.Method)
		}
		if !f.FileInfo().IsDir() {
			rc, _ := f.Open()
			b, err := io.ReadAll(rc)
			if err != nil || string(b) != content[map[string]string{"Été/photo.jpg": "1", "Été/notes.txt": "3"}[f.Name]] {
				t.Errorf("%s: content differs (%v)", f.Name, err)
			}
		}
	}
	if strings.Join(names, ",") != "Été/,Été/photo.jpg,Été/notes.txt" {
		t.Errorf("names = %v", names)
	}

	// A context that ends stops the zip; an unsafe path is never written.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := writeZip(ctx, io.Discard, entries, open, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
	if err := writeZip(t.Context(), io.Discard, []zipEntry{{Path: "../x", Node: store.Node{IsDir: true}}}, open, nil); err == nil {
		t.Error("an unsafe path was written")
	}
	// A context that ends in the middle of a file stops it there.
	ctx, cancel = context.WithCancel(t.Context())
	stop := func(e zipEntry) (io.ReadCloser, error) {
		return io.NopCloser(io.MultiReader(strings.NewReader("abc"), readerFunc(func([]byte) (int, error) {
			cancel()
			return 1, nil
		}), strings.NewReader("never"))), nil
	}
	if err := writeZip(ctx, io.Discard, entries[1:2], stop, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled in a file: %v", err)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// A file over 4 GiB gets ZIP64 records, and what comes after it is found:
// 4 GiB and 1 MiB are made on the fly and written to a disk that keeps only
// the start and the end, which zip.NewReader then reads back.
func TestWriteZipZip64(t *testing.T) {
	const size = 4<<30 + 1<<20
	entries := []zipEntry{
		{Path: "empty/", Node: store.Node{ID: "d", Name: "empty", IsDir: true}},
		{Path: "zero.txt", Node: store.Node{ID: "0", Name: "zero.txt"}},
		{Path: "café.txt", Node: store.Node{ID: "c", Name: "café.txt"}},
		{Path: "big.mkv", Node: store.Node{ID: "1", Name: "big.mkv"}},
		{Path: "after.txt", Node: store.Node{ID: "2", Name: "after.txt"}},
	}
	sum := crc32.NewIEEE()
	open := func(e zipEntry) (io.ReadCloser, error) {
		switch e.Node.ID {
		case "1":
			// Bytes that are not all zeros, so a CRC of zeros would not pass.
			var n int64
			return io.NopCloser(io.TeeReader(io.LimitReader(readerFunc(func(p []byte) (int, error) {
				clear(p)
				p[0] = byte(n>>15) & 0xff //nolint:gosec // only the low byte is wanted
				n += int64(len(p))
				return len(p), nil
			}), size), sum)), nil
		case "0":
			return io.NopCloser(strings.NewReader("")), nil
		case "c":
			return io.NopCloser(strings.NewReader("crème")), nil
		}
		return io.NopCloser(strings.NewReader("after")), nil
	}
	d := &headTailDisk{}
	if err := writeZip(t.Context(), d, entries, open, nil); err != nil {
		t.Fatal(err)
	}
	if d.n < size {
		t.Fatalf("%d bytes written", d.n)
	}
	zr, err := zip.NewReader(d, d.n)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	big := files["big.mkv"]
	if big == nil || big.UncompressedSize64 != size || big.CompressedSize64 != size || big.CRC32 != sum.Sum32() || big.Method != zip.Store {
		t.Fatalf("big.mkv = %+v", big)
	}
	if off, err := files["after.txt"].DataOffset(); err != nil || off < 4<<30 {
		t.Errorf("after.txt at %d (%v)", off, err)
	}
	for name, want := range map[string]string{"after.txt": "after", "zero.txt": "", "café.txt": "crème", "empty/": ""} {
		f := files[name]
		if f == nil {
			t.Errorf("no %s", name)
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(rc) // checks the CRC at the end
		if err != nil || string(got) != want {
			t.Errorf("%s = %q (%v)", name, got, err)
		}
	}
	if files["café.txt"].Flags&0x800 == 0 {
		t.Error("café.txt has no UTF-8 flag")
	}
	if !files["empty/"].Mode().IsDir() || files["zero.txt"].UncompressedSize64 != 0 {
		t.Errorf("empty/ = %v, zero.txt = %d", files["empty/"].Mode(), files["zero.txt"].UncompressedSize64)
	}
}

// headTailDisk keeps the first and the last 64 KiB written (up to twice
// that at the end), and counts them all; ReadAt reads them back.
type headTailDisk struct {
	n          int64
	head, tail []byte
}

const headTailKeep = 1 << 16

func (d *headTailDisk) Write(p []byte) (int, error) {
	d.n += int64(len(p))
	if room := headTailKeep - len(d.head); room > 0 {
		d.head = append(d.head, p[:min(room, len(p))]...)
	}
	if len(p) >= headTailKeep {
		d.tail = append(d.tail[:0], p[len(p)-headTailKeep:]...)
	} else {
		d.tail = append(d.tail, p...)
		if len(d.tail) > 2*headTailKeep {
			d.tail = append(d.tail[:0], d.tail[len(d.tail)-headTailKeep:]...)
		}
	}
	return len(p), nil
}

func (d *headTailDisk) ReadAt(p []byte, off int64) (int, error) {
	tailAt := d.n - int64(len(d.tail))
	for i := range p {
		switch at := off + int64(i); {
		case at >= d.n:
			return i, io.EOF
		case at < int64(len(d.head)):
			p[i] = d.head[at]
		case at >= tailAt:
			p[i] = d.tail[at-tailAt]
		default:
			return i, fmt.Errorf("byte %d was not kept", at)
		}
	}
	return len(p), nil
}

// Entry times are written in UTC, from 1980-01-01 (a time never set, 0,
// gave 2098) to the last 32-bit unix time.
func TestZipTime(t *testing.T) {
	for unix, want := range map[int64]string{
		0: "1980-01-01T00:00:00Z", -5: "1980-01-01T00:00:00Z", 1_800_000_000: "2027-01-15T08:00:00Z",
		1 << 40: "2106-02-07T06:28:15Z",
	} {
		if got := zipTime(unix); got.Format(time.RFC3339) != want {
			t.Errorf("zipTime(%d) = %v; want %s", unix, got, want)
		}
	}
	var buf bytes.Buffer
	entries := []zipEntry{{Path: "old/", Node: store.Node{IsDir: true}}, {Path: "new/", Node: store.Node{IsDir: true, UpdatedAt: 1_800_000_000}}}
	if err := writeZip(t.Context(), &buf, entries, nil, nil); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"1980-01-01T00:00:00Z", "2027-01-15T08:00:00Z"} {
		if got := zr.File[i].Modified.UTC().Format(time.RFC3339); got != want {
			t.Errorf("%s: %s; want %s", zr.File[i].Name, got, want)
		}
	}
}

// Names that would mislead or break on Windows are made plain; two names
// that only differ by case or Unicode form are numbered.
func TestZipSegmentWindows(t *testing.T) {
	for in, want := range map[string]string{
		"invoice\u202etxt.exe": "invoice_txt.exe", "a\u200bb": "a_b", "👨\u200d👩": "👨\u200d👩", "a\u200cb": "a\u200cb",
		"name. ": "name__", "dots...": "dots___", "x ": "x_",
		"CON": "_CON", "nul.txt": "_nul.txt", "Com1.tar.gz": "_Com1.tar.gz", "LPT9": "_LPT9", "con .txt": "_con .txt",
		"CONSOLE": "CONSOLE", "COM10": "COM10", "context.txt": "context.txt",
		"C:": "C_", "c:evil": "c_evil", "12:30.txt": "12:30.txt",
		// Full-width forms that Windows' best-fit turns into "/", "\", "." and ":".
		"a／b": "a_b", "a＼b": "a_b", "．．": "__", "Ｃ：x": "Ｃ_x", "x．": "x_",
		"０１.txt": "０１.txt", "。.txt": "。.txt",
	} {
		if got := zipSegment(in); got != want {
			t.Errorf("zipSegment(%q) = %q; want %q", in, got, want)
		}
	}
	f := newZipFolder()
	got := []string{f.claim("caf\u00e9.txt", false), f.claim("cafe\u0301.txt", false), f.claim("CAFÉ.TXT", false)}
	if got[0] != "caf\u00e9.txt" || got[1] != "cafe\u0301 (2).txt" || got[2] != "CAFÉ (3).TXT" {
		t.Errorf("claims = %q", got)
	}
}
