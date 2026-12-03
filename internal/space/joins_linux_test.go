//go:build linux

package space

import (
	"errors"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// keepsBirth reports whether the file system under dir keeps birth times.
func keepsBirth(dir string) bool {
	var sx unix.Statx_t
	return unix.Statx(unix.AT_FDCWD, dir, 0, unix.STATX_BTIME, &sx) == nil && sx.Mask&unix.STATX_BTIME != 0
}

// One statx gives the birth time: the scan, Write and Stat carry it, and
// Put records it.
func TestBirthTimeFromOneStatx(t *testing.T) {
	f := newMountFixture(t)
	if !keepsBirth(f.root) {
		t.Skip("no birth time on this file system")
	}
	f.write("scanned.txt", "s")
	f.full()
	if !f.mustNode("scanned.txt").FsBtimeNs.Valid {
		t.Error("the scan recorded no birth time")
	}
	ref, e, err := f.sp.Write(f.ctx, Ref{}, "new.txt", strings.NewReader("n"), WriteOptions{})
	must(t, err)
	if e.BirthNS == 0 {
		t.Fatal("Write returned no birth time")
	}
	st, err := f.sp.Stat(f.ctx, ref)
	must(t, err)
	if st.BirthNS != e.BirthNS {
		t.Errorf("Stat birth = %d, Write's = %d", st.BirthNS, e.BirthNS)
	}
	_, err = f.idx.Put(f.ctx, ref.Path, st)
	must(t, err)
	if n := f.mustNode("new.txt"); n.FsBtimeNs.Int64 != e.BirthNS {
		t.Errorf("Put recorded birth %v, want %d", n.FsBtimeNs, e.BirthNS)
	}
	// A link is never followed (#329): Stat does not describe its target.
	must(t, os.Symlink("new.txt", f.abs("link")))
	if l, err := f.sp.Stat(f.ctx, Ref{Path: "link"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stat(link) = %+v, %v; want ErrNotFound", l, err)
	}
	// A file in a subfolder too.
	f.write("sub/deep.txt", "d")
	if d, err := f.sp.Stat(f.ctx, Ref{Path: "sub/deep.txt"}); err != nil || d.BirthNS == 0 {
		t.Errorf("Stat(sub/deep.txt) birth = %d, %v", d.BirthNS, err)
	}
}
