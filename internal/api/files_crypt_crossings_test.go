package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addons/webdav"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/preview"
	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/storage"
	"github.com/quelquun667/orrby/internal/tools"
)

// The crossings of the files encryption (contract "Les croisements"): each
// path that writes or reads a managed object, on a MinIO bucket whose
// Crypt the test drives. Each one reads the bytes the bucket holds, not only
// what the route answers, and the paths that can meet an object written in
// the clear by 1.11.1 read one during a pass (state encrypting).

// sealedMagic starts every encrypted object (internal/filecrypt).
const sealedMagic = "age-encryption.org/v1\n"

// cryptS3Opt is an option serving a new MinIO bucket built by a factory
// whose Crypt the test drives; that Crypt is returned, still off and
// without a key. The test is skipped without MinIO.
func cryptS3Opt(t *testing.T) (func(*Options), *storage.Crypt) {
	t.Helper()
	backend := minioCryptBackend(t)
	factory := storage.NewFactory(storage.NewCrypt())
	return func(o *Options) {
		o.StorageFactory = factory
		o.Storage = storage.NewHolder(backend(factory), storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	}, factory.Crypt()
}

// cryptOn gives c a new random key and turns it to state.
func cryptOn(t *testing.T, c *storage.Crypt, state filecrypt.State) {
	t.Helper()
	if c.Ring() == nil {
		cryptRing(t, c)
	}
	c.SetState(state)
}

// rawStored is what the bucket holds under key, past the encryption.
func rawStored(t *testing.T, srv *Server, key string) []byte {
	t.Helper()
	cur, _ := srv.blobs.Current()
	p, ok := cur.(storage.RawProvider)
	if !ok {
		t.Fatalf("the managed storage is %T, not a bucket", cur)
	}
	o, err := p.RawObjects().GetRaw(t.Context(), key)
	if err != nil {
		t.Fatalf("raw read of %s: %v", key, err)
	}
	defer func() { _ = o.Body.Close() }()
	b, err := io.ReadAll(o.Body)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// wantSealed fails unless raw is an encrypted object that does not show
// plain.
func wantSealed(t *testing.T, what string, raw, plain []byte) {
	t.Helper()
	probe := plain[:min(len(plain), 64)]
	if !bytes.HasPrefix(raw, []byte(sealedMagic)) || (len(probe) >= 4 && bytes.Contains(raw, probe)) {
		t.Errorf("%s: the bucket holds %d bytes that are not encrypted (%q...)", what, len(raw), raw[:min(len(raw), 24)])
	}
}

// wantPlainStored fails unless raw is plain as is (an object of 1.11.1).
func wantPlainStored(t *testing.T, what string, raw, plain []byte) {
	t.Helper()
	if !bytes.Equal(raw, plain) {
		t.Fatalf("%s: the bucket holds %d bytes, want the %d bytes in the clear", what, len(raw), len(plain))
	}
}

// TestUploadEncrypted: a tus upload in state on stores its object
// encrypted, keeps the SHA-256 of the plain bytes and downloads what was
// sent; an upload of 1.11.1 (in the clear) still downloads during a pass.
func TestUploadEncrypted(t *testing.T) {
	opt, crypt := cryptS3Opt(t)
	f := newFilesEnv(t, opt)
	u := &uploadEnv{filesEnv: f, blobDir: t.TempDir()}
	u.alexC = sessionCookieOf(t, f.login("alex", userPassword, false))
	upload := func(name string, content []byte) string {
		t.Helper()
		cut := len(content) / 3
		loc := u.mustCreate(u.alexC, len(content), u.alexMeta(name))
		wantStatus(t, u.patch(u.alexC, loc, 0, string(content[:cut])), http.StatusNoContent)
		rec := u.patch(u.alexC, loc, cut, string(content[cut:]))
		wantStatus(t, rec, http.StatusNoContent)
		return rec.Header().Get(headerNodeID)
	}
	download := func(id string) []byte {
		t.Helper()
		rec := u.do(http.MethodGet, "/api/v1/nodes/"+id+"/download", nil, withCookie(u.alexC))
		wantStatus(t, rec, http.StatusOK)
		return rec.Body.Bytes()
	}
	objectKey := func(id string) string {
		t.Helper()
		n, err := u.srv.q.GetNode(t.Context(), id)
		if err != nil || !n.ObjectKey.Valid {
			t.Fatalf("node %s: %+v %v", id, n, err)
		}
		return n.ObjectKey.String
	}
	old := randomBytes(t, 70_000)
	oldID := upload("before.bin", old)
	wantPlainStored(t, "upload of 1.11.1", rawStored(t, u.srv, objectKey(oldID)), old)

	cryptOn(t, crypt, filecrypt.StateOn)
	content := randomBytes(t, 3*65536+5)
	id := upload("sealed.bin", content)
	wantSealed(t, "tus upload", rawStored(t, u.srv, objectKey(id)), content)
	if got := download(id); !bytes.Equal(got, content) {
		t.Errorf("download: %d bytes, want the %d sent", len(got), len(content))
	}
	if got, want := u.nodeSum(id), sumOf(content); got != want {
		t.Errorf("hash = %q, want the plain bytes' %q", got, want)
	}
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Errorf("upload folder still holds %v", left)
	}
	crypt.SetState(filecrypt.StateEncrypting)
	if got := download(oldID); !bytes.Equal(got, old) {
		t.Errorf("the upload of 1.11.1 during a pass: %d bytes, want %d", len(got), len(old))
	}
}

// newCryptDAVEnv is newDAVEnvFor(webdav.New()) on opt's storage.
func newCryptDAVEnv(t *testing.T, opt func(*Options)) *davEnv {
	t.Helper()
	dav := webdav.New()
	reg := fakeAddons{
		states:   map[string]AddonState{"webdav": AddonRunning},
		handlers: map[string]http.Handler{"webdav": dav.Handler()},
	}
	e := newEnv(t, opt, func(o *Options) { o.Addons = reg })
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)
	rec := e.login("alex", userPassword, false)
	wantStatus(t, rec, http.StatusOK)
	alex := sessionCookieOf(t, rec)
	h := &addontest.Host{AddonID: "webdav", CallerID: addon.UserID(alexID), Loopback: e.srv.LoopbackFor, Spooler: e.srv.SpoolFile,
		Accounts: map[addon.UserID]addon.Account{addon.UserID(alexID): {ID: addon.UserID(alexID), Username: "alex"}}}
	if err := dav.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	d := &davEnv{testEnv: e, alex: alex, alexID: alexID, admin: admin, host: h}
	h.CanFunc = d.coreCan()
	d.rw = e.newToken(alex, "read_write").Secret
	var spaces struct {
		Spaces []spaceJSON `json:"spaces"`
	}
	if err := json.Unmarshal(e.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(alex)).Body.Bytes(), &spaces); err != nil || len(spaces.Spaces) == 0 {
		t.Fatalf("spaces: %v", err)
	}
	d.space, d.spaceID = spaces.Spaces[0].Name, spaces.Spaces[0].ID
	return d
}

// objectOfName is the object key of the live file named name.
func (e *testEnv) objectOfName(name string) string {
	e.t.Helper()
	var key string
	if err := e.db.QueryRowContext(e.t.Context(),
		`SELECT object_key FROM nodes WHERE name = ? AND NOT is_dir AND object_key IS NOT NULL ORDER BY updated_at DESC LIMIT 1`, name).Scan(&key); err != nil {
		e.t.Fatalf("object of %s: %v", name, err)
	}
	return key
}

// TestWebDAVEncrypted: a PUT through addons/webdav in state on stores the
// object encrypted, and a GET reads it back; a file put by 1.11.1 reads
// during a pass.
func TestWebDAVEncrypted(t *testing.T) {
	opt, crypt := cryptS3Opt(t)
	d := newCryptDAVEnv(t, opt)
	rw := davAuth("alex", d.rw)
	sp := "/" + d.space
	old := "put through WebDAV by 1.11.1, in the clear"
	wantStatus(t, d.dav(http.MethodPut, sp+"/old.txt", old, rw), http.StatusCreated)
	wantPlainStored(t, "WebDAV of 1.11.1", rawStored(t, d.srv, d.objectOfName("old.txt")), []byte(old))

	cryptOn(t, crypt, filecrypt.StateOn)
	content := strings.Repeat("a WebDAV file in state on. ", 4000)
	wantStatus(t, d.dav(http.MethodPut, sp+"/sealed.txt", content, rw), http.StatusCreated)
	wantSealed(t, "WebDAV PUT", rawStored(t, d.srv, d.objectOfName("sealed.txt")), []byte(content))
	if get := d.dav(http.MethodGet, sp+"/sealed.txt", "", rw); get.Code != http.StatusOK || get.Body.String() != content {
		t.Errorf("GET = %d, %d bytes, want %d", get.Code, get.Body.Len(), len(content))
	}
	crypt.SetState(filecrypt.StateEncrypting)
	if get := d.dav(http.MethodGet, sp+"/old.txt", "", rw); get.Code != http.StatusOK || get.Body.String() != old {
		t.Errorf("GET of the 1.11.1 file during a pass = %d %q", get.Code, get.Body.String())
	}
}

// TestShareLinkEncrypted: a link serves the plain bytes of a file stored
// encrypted, and those of a file of 1.11.1 during a pass.
func TestShareLinkEncrypted(t *testing.T) {
	opt, crypt := cryptS3Opt(t)
	f := newFilesTest(t, withVault(t), opt)
	old := "shared by 1.11.1, in the clear"
	oldKey := f.addFile("old", f.alexSpace, "", "old.txt", old)
	wantPlainStored(t, "file of 1.11.1", rawStored(t, f.srv, oldKey), []byte(old))
	cryptOn(t, crypt, filecrypt.StateOn)
	content := strings.Repeat("a shared file in state on. ", 3000)
	key := f.addFile("f1", f.alexSpace, "", "notes.txt", content)
	wantSealed(t, "shared file", rawStored(t, f.srv, key), []byte(content))
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1"})
	if rec := f.pub(http.MethodGet, l.token, "/download", nil); rec.Code != http.StatusOK || rec.Body.String() != content {
		t.Errorf("link download = %d, %d bytes, want %d", rec.Code, rec.Body.Len(), len(content))
	}
	crypt.SetState(filecrypt.StateEncrypting)
	lo := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "old"})
	if rec := f.pub(http.MethodGet, lo.token, "/download", nil); rec.Code != http.StatusOK || rec.Body.String() != old {
		t.Errorf("link download of the 1.11.1 file during a pass = %d %q", rec.Code, rec.Body.String())
	}
}

// TestThumbnailEncrypted: the thumbnails of a managed file are stored
// encrypted (by Put) and served as pictures; a picture of 1.11.1 in the
// clear gets its thumbnails during a pass.
func TestThumbnailEncrypted(t *testing.T) {
	opt, crypt := cryptS3Opt(t)
	p := &previewEnv{filesTest: newFilesTest(t, opt)}
	p.addImage("old", p.alexSpace, "old.png", testPNG(t, 320, 240, 0xff), preview.PNG)
	cryptOn(t, crypt, filecrypt.StateOn)
	p.addImage("img", p.alexSpace, "new.png", testPNG(t, 300, 200, 0xff), preview.PNG)
	// The 1.11.1 picture is read in a pass; its thumbnails are written as
	// every write of a pass (WriteMode).
	crypt.SetState(filecrypt.StateEncrypting)
	p.runJobs()
	for _, id := range []string{"img", "old"} {
		if n := p.node(id); n.ThumbState != preview.StateReady {
			t.Fatalf("%s: thumb state %q, want ready", id, n.ThumbState)
		}
		keys := p.thumbKeys(id)
		if len(keys) == 0 {
			t.Fatalf("%s: no thumbnail", id)
		}
		for _, k := range keys {
			raw := rawStored(t, p.srv, k)
			if !bytes.HasPrefix(raw, []byte(sealedMagic)) || strings.HasPrefix(http.DetectContentType(raw), "image/") {
				t.Errorf("%s: thumbnail %s stored as %q, want encrypted", id, k, http.DetectContentType(raw))
			}
		}
	}
	crypt.SetState(filecrypt.StateOn)
	for _, id := range []string{"img", "old"} {
		rec := p.do(http.MethodGet, thumbURL(id, ""), nil, withCookie(p.alexC))
		if rec.Code != http.StatusOK || !strings.HasPrefix(http.DetectContentType(rec.Body.Bytes()), "image/") {
			t.Errorf("%s: thumbnail route = %d %q", id, rec.Code, http.DetectContentType(rec.Body.Bytes()))
		}
	}
}

// newCryptToolsEnv is newToolsEnv on opt's storage, without its files.
func newCryptToolsEnv(t *testing.T, opt func(*Options)) *toolsEnv {
	t.Helper()
	te := &toolsEnv{filesEnv: newFilesEnv(t, opt), clock: time.Unix(1_700_000_000, 0), logs: &bytes.Buffer{}}
	logger := slog.New(slog.NewJSONHandler(te.logs, nil))
	te.srv.logger = logger
	te.internal = httptest.NewServer(te.srv.ToolsHandler())
	t.Cleanup(te.internal.Close)
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"format":"mov","duration":1,"streams":[]}`))
	}))
	t.Cleanup(service.Close)
	var err error
	te.client, err = tools.NewClient(tools.ClientConfig{
		ServiceURL: service.URL, BlobBase: te.internal.URL, Logger: logger,
		Now: func() time.Time { te.mu.Lock(); defer te.mu.Unlock(); return te.clock },
	})
	if err != nil {
		t.Fatal(err)
	}
	te.srv.tools = te.client
	return te
}

// TestToolsTokenEncrypted: the token of the Tools compares the end of the
// opened file to the plain size (Info().Size of an encrypted object): a
// file stored encrypted is served whole and by ranges; a file of 1.11.1
// in the clear is served during a pass.
func TestToolsTokenEncrypted(t *testing.T) {
	opt, crypt := cryptS3Opt(t)
	te := newCryptToolsEnv(t, opt)
	old := "a clip of 1.11.1 in the clear, index at the end: MOOV"
	oldKey := te.addFile("old", te.adminSpace, "", "old.mp4", old)
	wantPlainStored(t, "clip of 1.11.1", rawStored(t, te.srv, oldKey), []byte(old))
	cryptOn(t, crypt, filecrypt.StateOn)
	key := te.addFile("clip", te.adminSpace, "", "clip.mp4", clipContent)
	raw := rawStored(t, te.srv, key)
	wantSealed(t, "clip", raw, []byte(clipContent))
	if len(raw) == len(clipContent) {
		t.Fatal("the stored size is the plain size: the comparison proves nothing")
	}
	u := te.issue("clip")
	if code, body := blobGet(t, http.MethodGet, u); code != http.StatusOK || body != clipContent {
		t.Errorf("whole file = %d %q", code, body)
	}
	if code, body := blobGet(t, http.MethodGet, u, "Range", "bytes=-4"); code != http.StatusPartialContent || body != "MOOV" {
		t.Errorf("last bytes = %d %q", code, body)
	}
	crypt.SetState(filecrypt.StateEncrypting)
	if code, body := blobGet(t, http.MethodGet, te.issue("old")); code != http.StatusOK || body != old {
		t.Errorf("the 1.11.1 clip during a pass = %d %q", code, body)
	}
}

// TestAddonBlobEncrypted: an object of a component is stored encrypted and
// reads back plain; one put by 1.11.1 reads during a pass.
func TestAddonBlobEncrypted(t *testing.T) {
	opt, crypt := cryptS3Opt(t)
	d := &derivedEnv{filesEnv: newFilesEnv(t, opt)}
	ctx := t.Context()
	stored := func(k string) []byte {
		t.Helper()
		var key string
		if err := d.db.QueryRowContext(ctx, `SELECT object_key FROM addon_blobs WHERE addon_id = 'devices' AND key = ?`, k).Scan(&key); err != nil {
			t.Fatal(err)
		}
		return rawStored(t, d.srv, key)
	}
	old := "sent by 1.11.1"
	if err := d.srv.AddonBlobPut(ctx, "devices", "old-1", d.alex.ID, strings.NewReader(old), int64(len(old))); err != nil {
		t.Fatal(err)
	}
	wantPlainStored(t, "object of 1.11.1", stored("old-1"), []byte(old))
	cryptOn(t, crypt, filecrypt.StateOn)
	content := strings.Repeat("an object of a component. ", 5000)
	if err := d.srv.AddonBlobPut(ctx, "devices", "send-1", d.alex.ID, strings.NewReader(content), int64(len(content))); err != nil {
		t.Fatal(err)
	}
	wantSealed(t, "component object", stored("send-1"), []byte(content))
	if got := string(d.readBlob("send-1")); got != content {
		t.Errorf("content: %d bytes, want %d", len(got), len(content))
	}
	crypt.SetState(filecrypt.StateEncrypting)
	if got := string(d.readBlob("old-1")); got != old {
		t.Errorf("the 1.11.1 object during a pass = %q", got)
	}
}

// TestMountedThumbnailsPlain (R1): in state on, the thumbnails of a mounted
// space stay in the clear under /data/previews, and none goes to the
// bucket. The path never reads a managed object: no object of 1.11.1 to
// meet.
func TestMountedThumbnailsPlain(t *testing.T) {
	opt, crypt := cryptS3Opt(t)
	m := newMountEnv(t, opt)
	cryptOn(t, crypt, filecrypt.StateOn)
	m.write("photos/real.png", string(testPNG(t, 300, 200, 0xff)))
	id := m.mount("photos")
	ms, err := m.srv.openMount(id)
	if err != nil {
		t.Fatal(err)
	}
	e, err := ms.Stat(t.Context(), space.Ref{Path: "real.png"})
	if err != nil {
		t.Fatal(err)
	}
	nid := uuid.NewString()
	m.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, rel_path, fs_mtime_ns, fs_ctime_ns)
		VALUES (?, ?, 'real.png', 0, ?, ?, 'real.png', ?, ?)`, nid, id, e.Size, preview.PNG, e.ModTime.UnixNano(), e.ChangeTime.UnixNano())
	p := &previewEnv{filesTest: &filesTest{filesEnv: &filesEnv{testEnv: m.testEnv}}}
	p.runJobs()
	keys := p.thumbKeys(nid)
	if len(keys) == 0 {
		t.Fatal("no thumbnail")
	}
	for _, k := range keys {
		if !strings.HasPrefix(k, mountedThumbPrefix) {
			t.Errorf("thumbnail key %s is not of a mounted space", k)
			continue
		}
		if _, err := m.srv.storage.Stat(t.Context(), storage.ThumbPrefix+strings.TrimPrefix(k, mountedThumbPrefix)); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("%s: in the bucket too (%v)", k, err)
		}
	}
	var found int
	err = filepath.WalkDir(filepath.Join(m.data, "previews"), func(path string, de fs.DirEntry, err error) error {
		if err != nil || !de.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path) //nolint:gosec // G304: the test's own data folder
		if err != nil {
			return err
		}
		found++
		if bytes.HasPrefix(b, []byte(sealedMagic)) || !strings.HasPrefix(http.DetectContentType(b), "image/") {
			t.Errorf("%s: %q, want a picture in the clear", path, http.DetectContentType(b))
		}
		return nil
	})
	if err != nil || found != len(keys) {
		t.Fatalf("%d thumbnails under /data/previews for %d keys (%v)", found, len(keys), err)
	}
}
