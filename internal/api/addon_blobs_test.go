package api

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"
)

// blobEnv is the derived files' env: Alex's space with photo.jpg.
func newBlobEnv(t *testing.T) *derivedEnv { return newDerivedEnv(t) }

func (d *derivedEnv) used(userID int64) int64 {
	d.t.Helper()
	n, err := d.srv.q.UsedBytes(d.t.Context(), sql.NullInt64{Int64: userID, Valid: true})
	if err != nil {
		d.t.Fatal(err)
	}
	return n
}

func (d *derivedEnv) readBlob(key string) []byte {
	d.t.Helper()
	rc, size, err := d.srv.AddonBlobOpen(d.t.Context(), "devices", key)
	if err != nil {
		d.t.Fatalf("open %s: %v", key, err)
	}
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(rc)
	if err != nil || int64(len(b)) != size {
		d.t.Fatalf("read %s: %d bytes of %d, %v", key, len(b), size, err)
	}
	return b
}

// An object counts in its owner's quota while it is kept, is refused past
// the quota, and leaves nothing behind when its content is not the
// announced size.
func TestAddonBlobPutQuotaAndSize(t *testing.T) {
	d := newBlobEnv(t)
	ctx := t.Context()
	before := d.used(d.alex.ID)
	if err := d.srv.AddonBlobPut(ctx, "devices", "send-1", d.alex.ID, strings.NewReader("hello"), 5); err != nil {
		t.Fatal(err)
	}
	if got := d.used(d.alex.ID); got != before+5 {
		t.Errorf("used = %d, want %d (the object counts)", got, before+5)
	}
	if got := string(d.readBlob("send-1")); got != "hello" {
		t.Errorf("content = %q", got)
	}
	if err := d.srv.AddonBlobPut(ctx, "devices", "send-1", d.alex.ID, strings.NewReader("x"), 1); !errors.Is(err, ErrBlobExists) {
		t.Errorf("same key again: %v, want ErrBlobExists", err)
	}
	// The same key of another addon is another object.
	if err := d.srv.AddonBlobPut(ctx, "other", "send-1", d.alex.ID, strings.NewReader("x"), 1); err != nil {
		t.Errorf("another addon's key: %v", err)
	}
	d.exec(`UPDATE users SET quota_bytes = ? WHERE id = ?`, before+5+1+10, d.alex.ID)
	if err := d.srv.AddonBlobPut(ctx, "devices", "send-2", d.alex.ID, strings.NewReader("12345678901"), 11); !errors.Is(err, ErrDerivedQuota) {
		t.Errorf("past the quota: %v, want ErrDerivedQuota", err)
	}
	if left, limited, err := d.srv.AddonBlobRoom(ctx, d.alex.ID); err != nil || !limited || left != 10 {
		t.Errorf("room = %d %v %v, want 10 true", left, limited, err)
	}
	for _, c := range []struct {
		body string
		size int64
	}{{"short", 9}, {"too long", 3}} {
		if err := d.srv.AddonBlobPut(ctx, "devices", "send-3", d.alex.ID, strings.NewReader(c.body), c.size); !errors.Is(err, ErrBlobSize) {
			t.Errorf("%q as %d bytes: %v, want ErrBlobSize", c.body, c.size, err)
		}
	}
	if err := d.srv.AddonBlobPut(ctx, "devices", "../x", d.alex.ID, strings.NewReader(""), 0); !errors.Is(err, ErrBlobName) {
		t.Errorf("bad key: %v, want ErrBlobName", err)
	}
	if n := d.count(`SELECT count(*) FROM addon_blobs WHERE key = 'send-3' OR key = 'send-2'`); n != 0 {
		t.Errorf("%d rows kept of failed puts", n)
	}
	if n := d.count(`SELECT count(*) FROM upload_intents`); n != 0 {
		t.Errorf("%d upload intents left", n)
	}
}

// Delete takes the object out of the quota and out of the storage; a row
// deleted by SQL (the erase of the addon, the deletion of the account)
// queues its object; a queued object still named by a row is kept.
func TestAddonBlobDelete(t *testing.T) {
	d := newBlobEnv(t)
	ctx := t.Context()
	before := d.used(d.alex.ID)
	for _, k := range []string{"a", "b"} {
		if err := d.srv.AddonBlobPut(ctx, "devices", k, d.alex.ID, strings.NewReader("data"), 4); err != nil {
			t.Fatal(err)
		}
	}
	var objA, objB string
	if err := d.db.QueryRowContext(ctx, `SELECT object_key FROM addon_blobs WHERE key = 'a'`).Scan(&objA); err != nil {
		t.Fatal(err)
	}
	if err := d.db.QueryRowContext(ctx, `SELECT object_key FROM addon_blobs WHERE key = 'b'`).Scan(&objB); err != nil {
		t.Fatal(err)
	}
	if n, _ := d.srv.q.BlobKeyInUse(ctx, sql.NullString{String: objA, Valid: true}); n != 1 {
		t.Errorf("a kept object is in use %d times, want 1", n)
	}
	if err := d.srv.AddonBlobDelete(ctx, "devices", "a"); err != nil {
		t.Fatal(err)
	}
	if err := d.srv.AddonBlobDelete(ctx, "devices", "a"); err != nil {
		t.Errorf("deleting again: %v", err)
	}
	if _, err := d.srv.storage.Open(ctx, objA); err == nil {
		t.Error("the object is still in the storage")
	}
	if _, _, err := d.srv.AddonBlobOpen(ctx, "devices", "a"); !errors.Is(err, ErrNoFile) {
		t.Errorf("open a deleted object: %v, want ErrNoFile", err)
	}
	if got := d.used(d.alex.ID); got != before+4 {
		t.Errorf("used = %d, want %d", got, before+4)
	}
	d.exec(`DELETE FROM addon_blobs WHERE addon_id = 'devices'`)
	if n := d.count(`SELECT count(*) FROM pending_blob_deletes WHERE object_key = ?`, objB); n != 1 {
		t.Errorf("a deleted row queued %d deletes, want 1", n)
	}
	d.srv.DeleteQueuedObjects(ctx, []string{objB})
	if _, err := d.srv.storage.Open(ctx, objB); err == nil {
		t.Error("the queued object is still in the storage")
	}
}

// SaveAs makes a file of the object with the same content and SHA-256,
// under "name (2).ext" when the name is taken, counted once in the quota;
// it needs the right to add a file to the folder.
func TestAddonBlobSaveAs(t *testing.T) {
	d := newBlobEnv(t)
	ctx := t.Context()
	content := []byte("original picture") // photo.jpg has the same name
	if err := d.srv.AddonBlobPut(ctx, "devices", "s", d.alex.ID, bytes.NewReader(content), int64(len(content))); err != nil {
		t.Fatal(err)
	}
	used := d.used(d.alex.ID)
	// A quota that holds the object, not the object and its file.
	d.exec(`UPDATE users SET quota_bytes = ? WHERE id = ?`, used, d.alex.ID)

	if _, err := d.srv.AddonBlobSaveAs(ctx, "devices", "s", d.alex.ID, "", "a/b"); !errors.Is(err, ErrBlobName) {
		t.Errorf("bad name: %v, want ErrBlobName", err)
	}
	adminFolder := "f-admin"
	d.addNode(adminFolder, d.adminSpace, "", "Private", true)
	if _, err := d.srv.AddonBlobSaveAs(ctx, "devices", "s", d.alex.ID, adminFolder, "photo.jpg"); !errors.Is(err, ErrNoFile) && !errors.Is(err, ErrDerivedForbidden) {
		t.Errorf("into a folder of another: %v, want ErrNoFile or ErrDerivedForbidden", err)
	}
	n, err := d.srv.AddonBlobSaveAs(ctx, "devices", "s", d.alex.ID, "", "photo.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if n.Name != "photo (2).jpg" || n.SpaceID != d.alexSpace || n.ParentID.Valid {
		t.Errorf("saved as %q in %d/%v, want photo (2).jpg at the root of Alex's space", n.Name, n.SpaceID, n.ParentID)
	}
	sum := sha256.Sum256(content)
	if !n.Sha256.Valid || n.Sha256.String != hex.EncodeToString(sum[:]) {
		t.Errorf("sha256 = %v", n.Sha256)
	}
	if got := d.stored(n.ID); !bytes.Equal(got, content) {
		t.Errorf("content = %q", got)
	}
	if got := d.used(d.alex.ID); got != used {
		t.Errorf("used = %d, want %d (counted once)", got, used)
	}
	if n := d.count(`SELECT count(*) FROM addon_blobs`); n != 0 {
		t.Errorf("%d objects left after the save", n)
	}
	if n := d.count(`SELECT count(*) FROM pending_blob_deletes`); n != 0 {
		t.Errorf("the saved file's object was queued for delete (%d)", n)
	}
	// Saved again (a save interrupted before the addon wrote it down): the
	// same file, nothing new; another account does not get it.
	if again, err := d.srv.AddonBlobSaveAs(ctx, "devices", "s", d.alex.ID, "", "x.jpg"); err != nil || again.ID != n.ID {
		t.Errorf("save twice: %v, %v; want the file %s", again.ID, err, n.ID)
	}
	if _, err := d.srv.AddonBlobSaveAs(ctx, "devices", "s", d.admin.ID, "", "x.jpg"); !errors.Is(err, ErrNoFile) {
		t.Errorf("another account resumes the save: %v, want ErrNoFile", err)
	}
	// Delete forgets the save; a new Put under the key is a new object.
	if err := d.srv.AddonBlobDelete(ctx, "devices", "s"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.srv.AddonBlobSaveAs(ctx, "devices", "s", d.alex.ID, "", "x.jpg"); !errors.Is(err, ErrNoFile) {
		t.Errorf("save after Delete: %v, want ErrNoFile", err)
	}
	if got := d.stored(n.ID); !bytes.Equal(got, content) {
		t.Errorf("the saved file lost its content to Delete: %q", got)
	}
	// Past the quota: nothing is made and the object stays.
	if err := d.srv.AddonBlobPut(ctx, "devices", "t", d.alex.ID, strings.NewReader(""), 0); err != nil {
		t.Fatal(err)
	}
	d.exec(`UPDATE addon_blobs SET size = 5 WHERE key = 't'`) // as if it held 5 bytes
	if _, err := d.srv.AddonBlobSaveAs(ctx, "devices", "t", d.alex.ID, "", "t.txt"); !errors.Is(err, ErrDerivedQuota) {
		t.Errorf("over the quota of the space: %v, want ErrDerivedQuota", err)
	}
	if n := d.count(`SELECT count(*) FROM addon_blobs WHERE key = 't' AND moved = 0`); n != 1 {
		t.Error("a refused save lost the object")
	}
}

// PutNode copies a file the owner may open, and only such a file.
func TestAddonBlobPutNode(t *testing.T) {
	d := newBlobEnv(t)
	ctx := t.Context()
	if err := d.srv.AddonBlobPutNode(ctx, "devices", "c", d.alex.ID, d.photo); err != nil {
		t.Fatal(err)
	}
	if got := string(d.readBlob("c")); got != "original picture" {
		t.Errorf("content = %q", got)
	}
	secret := d.putFile(d.adminSpace, "secret.txt", []byte("admin only"))
	if err := d.srv.AddonBlobPutNode(ctx, "devices", "d", d.alex.ID, secret); !errors.Is(err, ErrNoFile) {
		t.Errorf("a file Alex may not open: %v, want ErrNoFile", err)
	}
	if err := d.srv.AddonBlobPutNode(ctx, "devices", "e", d.alex.ID, "missing"); !errors.Is(err, ErrNoFile) {
		t.Errorf("a missing file: %v, want ErrNoFile", err)
	}
}

// gatedReader blocks its first Read until open is closed, and says on
// started that it was reached.
type gatedReader struct {
	r       io.Reader
	started chan<- struct{}
	open    <-chan struct{}
	once    bool
}

func (g *gatedReader) Read(p []byte) (int, error) {
	if !g.once {
		g.once = true
		g.started <- struct{}{}
		<-g.open
	}
	return g.r.Read(p)
}

// Puts in parallel reserve their size before they read a byte: with room
// for one object, one Put writes and the others are refused at once,
// whether the room is the quota or the free disk.
func TestAddonBlobPutReservesBeforeWriting(t *testing.T) {
	for _, limit := range []string{"quota", "disk"} {
		t.Run(limit, func(t *testing.T) {
			d := newBlobEnv(t)
			ctx := t.Context()
			want := ErrNoRoom
			if limit == "quota" {
				want = ErrDerivedQuota
				d.exec(`UPDATE users SET quota_bytes = ? WHERE id = ?`, d.used(d.alex.ID)+10, d.alex.ID)
			} else {
				d.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin + 10, nil }
			}
			const puts = 5
			started := make(chan struct{}, puts)
			open := make(chan struct{})
			errs := make(chan error, puts)
			for i := range puts {
				go func() {
					r := &gatedReader{r: strings.NewReader("0123456789"), started: started, open: open}
					errs <- d.srv.AddonBlobPut(ctx, "devices", "send-"+strconv.Itoa(i), d.alex.ID, r, 10)
				}()
			}
			// One Put reaches its reader; the four others end without it. If
			// none does (a full disk), the test fails instead of hanging.
			select {
			case <-started:
			case <-time.After(30 * time.Second):
				t.Fatal("no Put reached its reader")
			}
			refused := 0
		wait:
			for range puts - 1 {
				select {
				case err := <-errs:
					if !errors.Is(err, want) {
						t.Errorf("a parallel Put: %v, want %v before writing", err, want)
					}
					refused++
				case <-time.After(5 * time.Second):
					break wait
				}
			}
			if refused != puts-1 || len(started) != 0 {
				t.Errorf("%d Puts refused before writing, %d more reached their reader; want %d and 0", refused, len(started), puts-1)
			}
			close(open)
			for range puts - refused {
				if err := <-errs; err != nil {
					t.Errorf("the Put that writes: %v", err)
				}
			}
			d.srv.uploads.mu.Lock()
			left := len(d.srv.uploads.addonPuts)
			d.srv.uploads.mu.Unlock()
			if left != 0 {
				t.Errorf("%d reservations left after the Puts", left)
			}
			// The reservation was given back: once the object is deleted,
			// the room is there again.
			for _, k := range []string{"send-0", "send-1", "send-2", "send-3", "send-4"} {
				if err := d.srv.AddonBlobDelete(ctx, "devices", k); err != nil {
					t.Fatal(err)
				}
			}
			if err := d.srv.AddonBlobPut(ctx, "devices", "send-z", d.alex.ID, strings.NewReader("0123456789"), 10); err != nil {
				t.Errorf("a Put once the room is back: %v", err)
			}
		})
	}
}
