package space

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

func TestOffline(t *testing.T) {
	disk := FileID{Dev: 8, Ino: 2}
	parent := FileID{Dev: 1, Ino: 99} // the empty folder left when the disk is not mounted
	for _, tc := range []struct {
		name                 string
		exists, isDir, empty bool
		indexed              int64
		root, last           FileID
		want                 State
		offline              bool
	}{
		{"missing", false, false, false, 10, FileID{}, disk, StateOffline, true},
		{"a file", true, false, false, 10, disk, disk, StateOffline, true},
		{"unmounted", true, true, true, 10, parent, disk, StateOffline, true},
		{"emptied by someone", true, true, true, 10, disk, disk, StateSuspectEmpty, true},
		{"empty, never scanned", true, true, true, 10, disk, FileID{}, StateSuspectEmpty, true},
		{"empty and nothing indexed", true, true, true, 0, parent, disk, "", false},
		// A network share gets a new device number at each mount: with
		// files in it, it is the same share, not an offline one.
		{"remounted share", true, true, false, 10, parent, disk, "", false},
		{"normal", true, true, false, 10, disk, disk, "", false},
	} {
		got, off := Offline(tc.exists, tc.isDir, tc.empty, tc.indexed, tc.root, tc.last)
		if got != tc.want || off != tc.offline {
			t.Errorf("%s: Offline = %q, %v; want %q, %v", tc.name, got, off, tc.want, tc.offline)
		}
	}
}

func TestSame(t *testing.T) {
	mt := time.Unix(1_700_000_000, 5)
	ct := mt.Add(time.Second)
	ix := Indexed{ID: FileID{1, 2}, Size: 10, MtimeNS: mt.UnixNano(), CtimeNS: ct.UnixNano()}
	e := Entry{ID: FileID{1, 2}, Size: 10, ModTime: mt, ChangeTime: ct}
	if !Same(ix, e) {
		t.Fatal("Same refused an unchanged file")
	}
	// rsync -t / cp -p: same size, mtime set back; only the ctime moved.
	e.ChangeTime = ct.Add(time.Minute)
	if Same(ix, e) {
		t.Error("Same missed a change that kept size and mtime")
	}
}

func TestManagedSpace(t *testing.T) {
	st, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	m := ManagedSpace{Storage: st}
	if m.Supports(ReadOnlyOption) || !m.Supports(Versions) || !m.Supports(S3) {
		t.Error("ManagedSpace features are wrong")
	}
	ref, e, err := m.Write(ctx, Ref{}, "a.txt", strings.NewReader("hello"), WriteOptions{})
	if err != nil || e.Size != 5 || !storage.ValidKey(ref.Key) {
		t.Fatalf("Write = %+v, %+v, %v", ref, e, err)
	}
	obj, err := m.Open(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(obj)
	_ = obj.Close()
	if string(b) != "hello" {
		t.Errorf("Open read %q", b)
	}
	if moved, err := m.Move(ctx, ref, Ref{Dir: true}, "b.txt"); err != nil || moved != ref {
		t.Errorf("Move = %+v, %v; want the same ref", moved, err)
	}
	if _, err := m.List(ctx, Ref{Dir: true}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("List error = %v", err)
	}
	if err := m.Delete(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Stat(ctx, ref); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stat after Delete = %v, want ErrNotFound", err)
	}
}
