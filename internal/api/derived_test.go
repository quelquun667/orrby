package api

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// derivedEnv is Alex's space with one file, photo.jpg, to make others from.
type derivedEnv struct {
	*filesEnv
	photo string
}

func newDerivedEnv(t *testing.T) *derivedEnv {
	t.Helper()
	f := newFilesEnv(t)
	return &derivedEnv{filesEnv: f, photo: f.putFile(f.alexSpace, "photo.jpg", []byte("original picture"))}
}

// writes returns a produce that writes content, and counts its calls.
func writes(content []byte, calls *int) func(io.Writer) error {
	return func(w io.Writer) error {
		*calls++
		_, err := w.Write(content)
		return err
	}
}

// stored reads the content of node id back from the storage.
func (d *derivedEnv) stored(id string) []byte {
	d.t.Helper()
	var key string
	if err := d.db.QueryRowContext(d.t.Context(), `SELECT object_key FROM nodes WHERE id = ?`, id).Scan(&key); err != nil {
		d.t.Fatal(err)
	}
	o, err := d.srv.storage.Open(d.t.Context(), key)
	if err != nil {
		d.t.Fatal(err)
	}
	defer func() { _ = o.Close() }()
	b, err := io.ReadAll(o)
	if err != nil {
		d.t.Fatal(err)
	}
	return b
}

// noParts fails when a part file is left in the upload folder.
func (d *derivedEnv) noParts() {
	d.t.Helper()
	left, _ := filepath.Glob(filepath.Join(d.srv.uploadDir, "derived-*"))
	if len(left) != 0 {
		d.t.Errorf("part files left: %v", left)
	}
}

func (d *derivedEnv) files() int {
	return d.count(`SELECT COUNT(*) FROM nodes WHERE space_id = ? AND is_dir = 0 AND deleted_at IS NULL`, d.alexSpace)
}

// A derived file goes next to the original under the wanted name, then
// under "name (2).ext" when that one is taken; its content and size are
// what produce wrote.
func TestAddDerivedFileNames(t *testing.T) {
	d := newDerivedEnv(t)
	ctx := t.Context()
	calls := 0
	n, err := d.srv.AddDerivedFile(ctx, DerivedFile{UserID: d.alex.ID, NextTo: d.photo, Name: "photo.webp", Key: "convert:task:1", Estimate: 4},
		writes([]byte("webp one"), &calls))
	if err != nil || n.Name != "photo.webp" || n.Size != 8 || n.SpaceID != d.alexSpace || n.ParentID.Valid {
		t.Fatalf("first file = %+v, %v", n, err)
	}
	if got := d.stored(n.ID); string(got) != "webp one" {
		t.Errorf("stored %q", got)
	}
	n2, err := d.srv.AddDerivedFile(ctx, DerivedFile{UserID: d.alex.ID, NextTo: d.photo, Name: "photo.webp", Key: "convert:task:2"},
		writes([]byte("webp two"), &calls))
	if err != nil || n2.Name != "photo (2).webp" || n2.ID == n.ID {
		t.Fatalf("second file = %+v, %v; want photo (2).webp", n2, err)
	}
	if got := d.stored(n2.ID); string(got) != "webp two" {
		t.Errorf("second stored %q", got)
	}
	d.noParts()
}

// A key already finished returns the file it made, without running produce
// again (a run after a stop that came after the commit), and a part left by
// a crash before the commit is replaced, not appended to.
func TestAddDerivedFileRerun(t *testing.T) {
	d := newDerivedEnv(t)
	ctx := t.Context()
	req := DerivedFile{UserID: d.alex.ID, NextTo: d.photo, Name: "photo.png", Key: "convert:task:7"}
	if err := os.WriteFile(d.srv.derivedPartPath(req.Key), []byte("half of a crashed run"), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	n, err := d.srv.AddDerivedFile(ctx, req, writes([]byte("png"), &calls))
	if err != nil {
		t.Fatal(err)
	}
	if got := d.stored(n.ID); string(got) != "png" {
		t.Errorf("stored %q after a crashed part, want only the new content", got)
	}
	before := d.files()
	again, err := d.srv.AddDerivedFile(ctx, req, writes([]byte("png"), &calls))
	if err != nil || again.ID != n.ID {
		t.Fatalf("rerun = %+v, %v; want the same node %s", again, err, n.ID)
	}
	if calls != 1 || d.files() != before {
		t.Errorf("rerun ran produce %d times and left %d files (was %d)", calls, d.files(), before)
	}
	d.noParts()
	if err := d.srv.DiscardDerived(req.Key); err != nil {
		t.Errorf("DiscardDerived with no part: %v", err)
	}
}

// The quota is checked before (the estimate) and cut while writing: the
// write stops at what is left, nothing is created, the part is removed.
func TestAddDerivedFileQuota(t *testing.T) {
	d := newDerivedEnv(t)
	ctx := t.Context()
	used := int64(len("original picture"))
	d.exec(`UPDATE users SET quota_bytes = ? WHERE id = ?`, used+100, d.alex.ID)
	calls := 0
	before := d.files()

	_, err := d.srv.AddDerivedFile(ctx, DerivedFile{UserID: d.alex.ID, NextTo: d.photo, Name: "a.png", Key: "k1", Estimate: 101},
		writes([]byte("x"), &calls))
	if !errors.Is(err, ErrDerivedQuota) || calls != 0 {
		t.Errorf("estimate over the quota: %v, produce ran %d times", err, calls)
	}

	written := 0
	_, err = d.srv.AddDerivedFile(ctx, DerivedFile{UserID: d.alex.ID, NextTo: d.photo, Name: "a.png", Key: "k2", Estimate: 10},
		func(w io.Writer) error {
			for range 30 {
				n, err := w.Write(bytes.Repeat([]byte("y"), 10))
				written += n
				if err != nil {
					return err
				}
			}
			return nil
		})
	if !errors.Is(err, ErrDerivedQuota) {
		t.Errorf("a write past the quota: %v, want ErrDerivedQuota", err)
	}
	if written != 100 {
		t.Errorf("%d bytes accepted, want the 100 left", written)
	}
	if d.files() != before {
		t.Errorf("%d files, want %d", d.files(), before)
	}
	d.noParts()

	// Exactly what is left fits.
	if _, err := d.srv.AddDerivedFile(ctx, DerivedFile{UserID: d.alex.ID, NextTo: d.photo, Name: "a.png", Key: "k3"},
		writes(bytes.Repeat([]byte("z"), 100), &calls)); err != nil {
		t.Errorf("a write of exactly the room left: %v", err)
	}
	// And the caller's cap cuts with its own error.
	if _, err := d.srv.AddDerivedFile(ctx, DerivedFile{UserID: d.admin.ID, NextTo: d.putFile(d.adminSpace, "b.jpg", []byte("b")),
		Name: "b.png", Key: "k4", MaxSize: 5}, writes([]byte("123456"), &calls)); !errors.Is(err, ErrDerivedTooLarge) {
		t.Errorf("over MaxSize: %v, want ErrDerivedTooLarge", err)
	}
	d.noParts()
}

// Rights taken back while ffmpeg runs are seen in the transaction: nothing
// is created, the part is removed.
func TestAddDerivedFileRightsTakenBack(t *testing.T) {
	d := newDerivedEnv(t)
	ctx := t.Context()
	cases := []struct {
		name  string
		user  func() int64
		setup func()
		take  func()
		want  []error
	}{
		{"account disabled", func() int64 { return d.alex.ID }, func() {},
			func() { d.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, d.alex.ID) }, []error{ErrDerivedForbidden}},
		{"share removed", func() int64 { return d.admin.ID },
			func() {
				d.exec(`UPDATE users SET disabled = 0 WHERE id = ?`, d.alex.ID)
				d.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, NULL, 'user', ?, 'write')`, d.alexSpace, d.admin.ID)
			},
			func() { d.exec(`DELETE FROM acl_entries WHERE principal_id = ?`, d.admin.ID) }, []error{ErrDerivedForbidden, ErrNoFile}},
		{"original deleted", func() int64 { return d.alex.ID }, func() {},
			func() { d.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = ?`, d.photo) }, []error{ErrNoFile}},
	}
	for i, c := range cases {
		c.setup()
		before := d.files()
		_, err := d.srv.AddDerivedFile(ctx, DerivedFile{UserID: c.user(), NextTo: d.photo, Name: "photo.webp", Key: "rights:" + c.name},
			func(w io.Writer) error {
				if _, err := w.Write([]byte("converted")); err != nil {
					return err
				}
				c.take()
				return nil
			})
		ok := false
		for _, want := range c.want {
			ok = ok || errors.Is(err, want)
		}
		if !ok {
			t.Errorf("%d %s: %v, want one of %v", i, c.name, err, c.want)
		}
		if after := d.files(); after > before {
			t.Errorf("%s: a file was created (%d, was %d)", c.name, after, before)
		}
		if n := d.count(`SELECT COUNT(*) FROM finished_uploads WHERE upload_id = ?`, "rights:"+c.name); n != 0 {
			t.Errorf("%s: finished row kept", c.name)
		}
		d.noParts()
	}
	// Refused before produce when the rights are already gone.
	calls := 0
	if _, err := d.srv.AddDerivedFile(ctx, DerivedFile{UserID: d.admin.ID, NextTo: d.photo, Name: "x.png", Key: "k"}, writes(nil, &calls)); err == nil || calls != 0 {
		t.Errorf("no right from the start: %v, produce ran %d times", err, calls)
	}
}

// A full disk refuses before produce runs; a failed produce leaves nothing.
func TestAddDerivedFileDiskAndFailure(t *testing.T) {
	d := newDerivedEnv(t)
	ctx := t.Context()
	d.srv.uploads.freeSpace = func(string) (uint64, error) { return 0, nil }
	calls := 0
	if _, err := d.srv.AddDerivedFile(ctx, DerivedFile{UserID: d.alex.ID, NextTo: d.photo, Name: "a.png", Key: "d1", Estimate: 10},
		writes([]byte("x"), &calls)); !errors.Is(err, ErrNoRoom) || calls != 0 {
		t.Errorf("full disk: %v, produce ran %d times", err, calls)
	}
	d.srv.uploads.freeSpace = nil
	boom := errors.New("ffmpeg failed")
	before := d.files()
	if _, err := d.srv.AddDerivedFile(ctx, DerivedFile{UserID: d.alex.ID, NextTo: d.photo, Name: "a.png", Key: "d2"},
		func(w io.Writer) error { _, _ = w.Write([]byte("half")); return boom }); !errors.Is(err, boom) {
		t.Errorf("failed produce: %v", err)
	}
	if d.files() != before {
		t.Error("a failed produce created a file")
	}
	d.noParts()
	for _, bad := range []DerivedFile{{UserID: d.alex.ID, NextTo: d.photo, Name: "a.png"}, {UserID: d.alex.ID, NextTo: d.photo, Name: "a/b", Key: "k"}} {
		if _, err := d.srv.AddDerivedFile(ctx, bad, writes(nil, &calls)); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

// The free disk is checked again as the file grows, and what a conversion
// may still write counts against the uploads that begin meanwhile.
func TestAddDerivedFileDiskWhileWriting(t *testing.T) {
	d := newDerivedEnv(t)
	ctx := t.Context()
	d.srv.uploads.derivedRoomEvery = 1 << 10
	var free uint64 = 1 << 40
	d.srv.uploads.freeSpace = func(string) (uint64, error) { return free, nil }
	before := d.files()
	var owed []uint64
	written := 0
	_, err := d.srv.AddDerivedFile(ctx, DerivedFile{UserID: d.alex.ID, NextTo: d.photo, Name: "big.png", Key: "grow", Estimate: 3 << 10},
		func(w io.Writer) error {
			for i := range 20 {
				d.srv.uploads.mu.Lock()
				owed = append(owed, d.srv.uploads.derivedOwedLocked())
				d.srv.uploads.mu.Unlock()
				if i == 5 {
					free = 0 // the disk fills while ffmpeg writes
				}
				n, err := w.Write(bytes.Repeat([]byte("z"), 512))
				written += n
				if err != nil {
					return err
				}
			}
			return nil
		})
	if !errors.Is(err, ErrNoRoom) {
		t.Fatalf("disk filled while writing: %v, want ErrNoRoom", err)
	}
	// The estimate (3 KiB) was checked before: the next check comes after it.
	if written != 3<<10 {
		t.Errorf("%d bytes written, want the 3 KiB of the estimate", written)
	}
	if len(owed) < 2 || owed[0] != 3<<10 || owed[1] != 3<<10-512 {
		t.Errorf("owed while writing: %v", owed)
	}
	d.srv.uploads.mu.Lock()
	left := d.srv.uploads.derivedOwedLocked()
	d.srv.uploads.mu.Unlock()
	if left != 0 || d.files() != before {
		t.Errorf("after: owed %d, %d files (was %d)", left, d.files(), before)
	}
	d.noParts()
}

// The quota is checked again in the transaction: two conversions of 8
// bytes with 10 left, run at the same time; the one that finishes second
// is refused.
func TestAddDerivedFileQuotaInTransaction(t *testing.T) {
	d := newDerivedEnv(t)
	ctx := t.Context()
	used := int64(len("original picture"))
	d.exec(`UPDATE users SET quota_bytes = ? WHERE id = ?`, used+10, d.alex.ID)
	before := d.files()
	var inner error
	_, outer := d.srv.AddDerivedFile(ctx, DerivedFile{UserID: d.alex.ID, NextTo: d.photo, Name: "a.png", Key: "q1", Estimate: 8},
		func(w io.Writer) error {
			if _, err := w.Write([]byte("12345678")); err != nil {
				return err
			}
			_, inner = d.srv.AddDerivedFile(ctx, DerivedFile{UserID: d.alex.ID, NextTo: d.photo, Name: "b.png", Key: "q2", Estimate: 8},
				func(w io.Writer) error { _, err := w.Write([]byte("abcdefgh")); return err })
			return nil
		})
	if inner != nil {
		t.Fatalf("the first to finish: %v", inner)
	}
	if !errors.Is(outer, ErrDerivedQuota) {
		t.Fatalf("the second to finish: %v, want ErrDerivedQuota", outer)
	}
	if d.files() != before+1 {
		t.Errorf("%d files, want %d", d.files(), before+1)
	}
	d.noParts()
}

// In a mounted space too, the original that was trashed or hidden while
// ffmpeg ran is seen in the transaction: nothing is indexed, and the file
// written to the space is removed.
func TestAddDerivedFileMountedOriginalTakenBack(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	for _, c := range []struct {
		name string
		take func(song string)
	}{
		{"trashed", func(song string) { m.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = ?`, song) }},
		{"hidden", func(song string) {
			// The file itself is hidden from Alex; its folder stays open.
			m.exec(`UPDATE nodes SET hidden_without_access = 1, inherit_acl = 0 WHERE id = ?`, song)
		}},
	} {
		m.write("music/"+c.name+"/"+c.name+".wav", "RIFF sound")
		dir := m.index(id, "", c.name, true)
		song := m.index(id, dir, c.name+".wav", false)
		_, err := m.srv.AddDerivedFile(m.t.Context(), DerivedFile{UserID: m.alexID, NextTo: song, Name: c.name + ".mp3", Key: "mounted:" + c.name},
			func(w io.Writer) error {
				if _, err := w.Write([]byte("converted")); err != nil {
					return err
				}
				c.take(song)
				return nil
			})
		if !errors.Is(err, ErrNoFile) && !errors.Is(err, ErrDerivedForbidden) {
			t.Errorf("%s: %v, want a refusal", c.name, err)
		}
		if m.onDisk("music/" + c.name + "/" + c.name + ".mp3") {
			t.Errorf("%s: the converted file stayed in the space", c.name)
		}
		var n int
		if err := m.db.QueryRowContext(m.t.Context(), `SELECT COUNT(*) FROM nodes WHERE name = ?`, c.name+".mp3").Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d nodes (%v)", c.name, n, err)
		}
	}
	// Still readable: the file is made.
	m.write("music/kept.wav", "RIFF sound")
	song := m.index(id, "", "kept.wav", false)
	if _, err := m.srv.AddDerivedFile(m.t.Context(), DerivedFile{UserID: m.alexID, NextTo: song, Name: "kept.mp3", Key: "mounted:kept"},
		func(w io.Writer) error { _, err := w.Write([]byte("converted")); return err }); err != nil || !m.onDisk("music/kept.mp3") {
		t.Errorf("a readable original: %v, on disk %v", err, m.onDisk("music/kept.mp3"))
	}
}

// A full disk, now told by its own code (disk_full), still reads as the
// quota for an addon's derived file, as when it shared quota_exceeded.
func TestDerivedErrorTellsAFullDiskAsTheQuota(t *testing.T) {
	for _, err := range []error{errDiskFull, errQuotaExceeded} {
		if got := derivedError(err); !errors.Is(got, ErrDerivedQuota) {
			t.Errorf("derivedError(%v) = %v; want ErrDerivedQuota", err, got)
		}
	}
}
