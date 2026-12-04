package webdav

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/webdav"
	"golang.org/x/text/unicode/norm"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
)

// davFS is the drive as one person sees it during one request: the root
// lists their spaces, each space its folders and files, through the API.
// It keeps what it listed for the request only.
type davFS struct {
	c *client
	// spool opens the file a PUT sent in chunks waits in, in the core's
	// upload folder on the disk of the data (Host.Spool).
	spool func() (*os.File, error)
	// validName is the core's rule for a file or folder name (Host.ValidName).
	validName func(name string) bool
	// can is the core's access check for the request's person (Host.Can).
	can func(ctx context.Context, nodeID string, a access.Action) (bool, error)
	// body is the request's body: a PUT whose body failed is not saved.
	body *bodyReader
	// putSize is the Content-Length of a PUT (-1 unknown); a COPY's
	// destination files take their size from their source.
	putSize int64
	// lock is true for a LOCK: a file it creates is made at once, so that
	// a refusal answers the LOCK (RFC 4918, 9.10.4).
	lock bool
	// overwrite is the destination of a COPY or MOVE with Overwrite: T
	// (clean drive path), and source its source: the destination is not
	// trashed before the operation is known to pass (overwriteLater).
	overwrite, source string
	// replacing is the destination whose trash overwriteLater put off.
	replacing *entry

	mu     sync.Mutex
	spaces []space
	names  []string
	kids   map[string][]node           // by listKey
	index  map[string]map[string]*node // by listKey, then NFC name
	found  map[string]*node            // by listKey and name; nil: no such name
	ops    int
	// failure is the API's last refusal, whose status the client gets
	// instead of the one the webdav package would choose.
	failure *apiError
}

func listKey(spaceID int64, folderID string) string {
	return strconv.FormatInt(spaceID, 10) + "/" + folderID
}

// entry is what a drive path names: the root, a space, or a node in one.
type entry struct {
	root  bool
	space space
	name  string
	node  *node // nil for the root and a space
}

func (e entry) folderID() string {
	if e.node == nil {
		return ""
	}
	return e.node.ID
}

func (e entry) isDir() bool { return e.node == nil || e.node.IsDir }

// note keeps a refusal of the API for the status of the answer.
func (f *davFS) note(err error) error {
	var ae *apiError
	if errors.As(err, &ae) {
		f.mu.Lock()
		f.failure = ae
		f.mu.Unlock()
	}
	return asFS(err)
}

func (f *davFS) refuse(status int) error {
	f.mu.Lock()
	f.failure = &apiError{Status: status}
	f.mu.Unlock()
	return os.ErrPermission
}

func (f *davFS) step() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops++
	if f.ops > maxOps {
		f.failure = &apiError{Status: http.StatusForbidden, Code: "too_many_operations"}
		return os.ErrPermission
	}
	return nil
}

func (f *davFS) loadSpaces(ctx context.Context) ([]space, []string, error) {
	f.mu.Lock()
	if f.spaces != nil {
		defer f.mu.Unlock()
		return f.spaces, f.names, nil
	}
	f.mu.Unlock()
	if err := f.step(); err != nil {
		return nil, nil, err
	}
	sp, err := f.c.spaces(ctx)
	if err != nil {
		return nil, nil, f.note(err)
	}
	if sp == nil {
		sp = []space{}
	}
	names := spaceNames(sp)
	f.mu.Lock()
	f.spaces, f.names = sp, names
	f.mu.Unlock()
	return sp, names, nil
}

func (f *davFS) list(ctx context.Context, e entry) ([]node, error) {
	key := listKey(e.space.ID, e.folderID())
	f.mu.Lock()
	if f.kids == nil {
		f.kids = map[string][]node{}
	}
	if k, ok := f.kids[key]; ok {
		f.mu.Unlock()
		return k, nil
	}
	f.mu.Unlock()
	// Page by page (GET .../entries), never the whole folder at once with
	// its counts (.../children): a folder of 20,000 entries reads in a few
	// seconds instead of minutes.
	var k []node
	after := ""
	for {
		if err := f.step(); err != nil {
			return nil, err
		}
		page, next, err := f.c.entries(ctx, e.space.ID, e.folderID(), after)
		if err != nil {
			return nil, f.note(err)
		}
		k = append(k, page...)
		if next == "" || next <= after {
			break
		}
		after = next
	}
	idx := make(map[string]*node, len(k))
	for i := range k {
		idx[norm.NFC.String(k[i].Name)] = &k[i]
	}
	f.mu.Lock()
	f.kids[key] = k
	if f.index == nil {
		f.index = map[string]map[string]*node{}
	}
	f.index[key] = idx
	f.mu.Unlock()
	return k, nil
}

// lookup finds the child of e named name (GET .../entries?name=), without
// listing e; nil when there is none the person may see.
func (f *davFS) lookup(ctx context.Context, e entry, name string) (*node, error) {
	key := listKey(e.space.ID, e.folderID()) + "\x00" + name
	f.mu.Lock()
	if f.found == nil {
		f.found = map[string]*node{}
	}
	if n, ok := f.found[key]; ok {
		f.mu.Unlock()
		return n, nil
	}
	if idx, ok := f.index[listKey(e.space.ID, e.folderID())]; ok {
		// Listed already (a PROPFIND opens each entry it lists).
		f.mu.Unlock()
		return idx[norm.NFC.String(name)], nil
	}
	f.mu.Unlock()
	if err := f.step(); err != nil {
		return nil, err
	}
	n, err := f.c.lookup(ctx, e.space.ID, e.folderID(), norm.NFC.String(name))
	if err != nil {
		return nil, f.note(err)
	}
	f.mu.Lock()
	f.found[key] = n
	f.mu.Unlock()
	return n, nil
}

// forget drops what was listed or looked up in a folder after a change in
// it.
func (f *davFS) forget(e entry) {
	key := listKey(e.space.ID, e.folderID())
	f.mu.Lock()
	delete(f.kids, key)
	delete(f.index, key)
	for k := range f.found {
		if strings.HasPrefix(k, key+"\x00") {
			delete(f.found, k)
		}
	}
	f.mu.Unlock()
}

// resolve finds what a drive path names, name by name, each looked up by
// its name (lookup): a name the API does not give (a hidden folder, one in
// the trash, another person's) does not exist. No path ever reaches a
// disk: ".." and the like are only names that no node has.
func (f *davFS) resolve(ctx context.Context, p string) (entry, error) {
	segs := segments(p)
	if len(segs) == 0 {
		return entry{root: true, name: "/"}, nil
	}
	spaces, names, err := f.loadSpaces(ctx)
	if err != nil {
		return entry{}, err
	}
	cur := entry{}
	found := false
	for i, s := range spaces {
		if sameName(segs[0], names[i]) {
			cur, found = entry{space: s, name: names[i]}, true
			break
		}
	}
	if !found {
		return entry{}, os.ErrNotExist
	}
	for _, name := range segs[1:] {
		if !cur.isDir() {
			return entry{}, os.ErrNotExist
		}
		n, err := f.lookup(ctx, cur, name)
		if err != nil {
			return entry{}, err
		}
		if n == nil {
			return entry{}, os.ErrNotExist
		}
		cur = entry{space: cur.space, name: n.Name, node: n}
	}
	return cur, nil
}

// parentOf resolves the folder a new name goes into, and the name.
func (f *davFS) parentOf(ctx context.Context, p string) (entry, string, error) {
	segs := segments(p)
	if len(segs) < 2 {
		return entry{}, "", f.refuse(http.StatusForbidden)
	}
	parent, err := f.resolve(ctx, path.Dir(path.Clean("/"+p)))
	if err != nil {
		return entry{}, "", err
	}
	if !parent.isDir() {
		return entry{}, "", os.ErrNotExist
	}
	return parent, norm.NFC.String(segs[len(segs)-1]), nil
}

// ---- webdav.FileSystem ----

func (f *davFS) Mkdir(ctx context.Context, name string, _ os.FileMode) error {
	parent, base, err := f.parentOf(ctx, name)
	if err != nil {
		return err
	}
	if _, err := f.resolve(ctx, name); err == nil {
		return os.ErrExist
	}
	if err := f.step(); err != nil {
		return err
	}
	defer f.forget(parent)
	if err := f.c.mkdir(ctx, parent.space.ID, parent.folderID(), base); err != nil {
		return f.note(err)
	}
	return nil
}

// RemoveAll puts the node in the trash: a deletion through the drive is
// the web app's "Delete", never a deletion for good.
func (f *davFS) RemoveAll(ctx context.Context, name string) error {
	if len(segments(name)) < 2 {
		return f.refuse(http.StatusForbidden)
	}
	e, err := f.resolve(ctx, name)
	if err != nil {
		return err
	}
	if f.overwriteLater(ctx, name, e) {
		return nil
	}
	parent, _, err := f.parentOf(ctx, name)
	if err != nil {
		return err
	}
	if err := f.step(); err != nil {
		return err
	}
	defer f.forget(parent)
	if err := f.c.trash(ctx, e.node.ID); err != nil {
		return f.note(err)
	}
	return nil
}

// overwriteLater reports whether the destination e of a COPY or MOVE with
// Overwrite: T, which the webdav package deletes before the operation, is
// kept until the operation is known to pass: a MOVE checks first, then
// trashes it and restores it if the move fails (Rename); a COPY of a file
// onto a file replaces it at the end of the upload only (replaceId), so a
// refused COPY leaves it whole. A COPY onto a folder, or of a folder,
// trashes it first, as the package does.
func (f *davFS) overwriteLater(ctx context.Context, name string, e entry) bool {
	if f.overwrite == "" || f.replacing != nil || path.Clean("/"+name) != f.overwrite {
		return false
	}
	if f.source == "" { // a MOVE
		f.replacing = &e
		return true
	}
	src, err := f.resolve(ctx, f.source)
	if err != nil || src.isDir() || e.isDir() {
		return false
	}
	f.replacing = &e
	return true
}

// mayMove checks, before the destination d of a MOVE is trashed, what the
// API would refuse: the new name, and the person changing the node, its
// folder, the destination and its folder (access.Modify). A folder that is
// a space's root is left to the API.
func (f *davFS) mayMove(ctx context.Context, e, from, to entry, base string, d *entry) error {
	if !f.validName(base) {
		return f.refuse(http.StatusForbidden)
	}
	for _, n := range []*node{e.node, from.node, to.node, d.node} {
		if n == nil {
			continue
		}
		ok, err := f.can(ctx, n.ID, access.Modify)
		if err != nil {
			return err
		}
		if !ok {
			return f.refuse(http.StatusForbidden)
		}
	}
	return nil
}

// Rename moves or renames a node inside its space; between spaces it is
// refused 502 (no move between spaces in v0.6, owner's decision,
// 2026-11-25), which the handler answers before reaching here.
func (f *davFS) Rename(ctx context.Context, oldName, newName string) error {
	if !sameSpace(oldName, newName) {
		return f.refuse(http.StatusBadGateway)
	}
	e, err := f.resolve(ctx, oldName)
	if err != nil {
		return err
	}
	if e.node == nil {
		return f.refuse(http.StatusForbidden)
	}
	from, _, err := f.parentOf(ctx, oldName)
	if err != nil {
		return err
	}
	to, base, err := f.parentOf(ctx, newName)
	if err != nil {
		return err
	}
	var name *string
	if base != e.node.Name {
		name = &base
	}
	moved := to.folderID() != from.folderID()
	if name == nil && !moved {
		return nil
	}
	if err := f.step(); err != nil {
		return err
	}
	defer f.forget(from)
	defer f.forget(to)
	d := f.replacing
	if d != nil && d.node != nil {
		// Overwrite: T (overwriteLater). Every check first; then the
		// destination goes to the trash, and comes back if the move fails.
		if err := f.mayMove(ctx, e, from, to, base, d); err != nil {
			return err
		}
		if err := f.c.trash(ctx, d.node.ID); err != nil {
			return f.note(err)
		}
	}
	if err := f.c.update(ctx, e.node.ID, name, nullable(to.folderID()), moved); err != nil {
		if d != nil && d.node != nil {
			if rerr := f.c.restore(context.WithoutCancel(ctx), d.node.ID); rerr != nil {
				err = errors.Join(err, fmt.Errorf("restore the destination: %w", rerr))
			}
		}
		return f.note(err)
	}
	return nil
}

func (f *davFS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	e, err := f.resolve(ctx, name)
	if err != nil {
		return nil, err
	}
	return infoOf(e), nil
}

func (f *davFS) OpenFile(ctx context.Context, name string, flag int, _ os.FileMode) (webdav.File, error) {
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) == 0 {
		e, err := f.resolve(ctx, name)
		if err != nil {
			return nil, err
		}
		if e.isDir() {
			return &dirFile{fs: f, e: e, ctx: ctx}, nil
		}
		return &readFile{fs: f, e: e, ctx: ctx}, nil
	}
	parent, base, err := f.parentOf(ctx, name)
	if err != nil {
		return nil, err
	}
	w := &writeFile{fs: f, ctx: ctx, parent: parent, name: base, size: f.putSize}
	if old, err := f.resolve(ctx, name); err == nil {
		if old.isDir() {
			return nil, f.refuse(http.StatusMethodNotAllowed)
		}
		w.old = old.node
	}
	if f.lock {
		// A LOCK on an unmapped address makes an empty file now, so that a
		// refusal answers the LOCK instead of a 201 for nothing.
		w.size = 0
	}
	if w.size >= 0 {
		if err := w.start(w.size); err != nil {
			return nil, err
		}
	}
	return w, nil
}

// ---- file infos ----

type info struct {
	name string
	size int64
	dir  bool
	mod  time.Time
	mime string
	id   string
}

func infoOf(e entry) *info {
	if e.node == nil {
		return &info{name: e.name, dir: true, mod: time.Unix(0, 0)}
	}
	mod, _ := time.Parse(time.RFC3339Nano, e.node.ModifiedAt)
	return &info{name: e.node.Name, size: e.node.Size, dir: e.node.IsDir, mod: mod, mime: e.node.Mime, id: e.node.ID}
}

func (i *info) Name() string       { return i.name }
func (i *info) Size() int64        { return i.size }
func (i *info) ModTime() time.Time { return i.mod }
func (i *info) IsDir() bool        { return i.dir }
func (i *info) Sys() any           { return nil }
func (i *info) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir | 0o755
	}
	return 0o644
}

// ContentType is the type the API knows, so that a PROPFIND never reads a
// file to guess it.
func (i *info) ContentType(context.Context) (string, error) {
	if i.dir {
		return "", webdav.ErrNotImplemented
	}
	if i.mime != "" {
		return i.mime, nil
	}
	if t := mime.TypeByExtension(path.Ext(i.name)); t != "" {
		return t, nil
	}
	return "application/octet-stream", nil
}

// ETag changes with the node, its content's time or its size.
func (i *info) ETag(context.Context) (string, error) {
	return fmt.Sprintf(`"%s-%x-%x"`, i.id, i.mod.UnixNano(), i.size), nil
}

// ---- files ----

type dirFile struct {
	fs  *davFS
	e   entry
	ctx context.Context
	pos int
}

func (d *dirFile) Close() error                   { return nil }
func (d *dirFile) Read([]byte) (int, error)       { return 0, os.ErrInvalid }
func (d *dirFile) Write([]byte) (int, error)      { return 0, os.ErrInvalid }
func (d *dirFile) Seek(int64, int) (int64, error) { return 0, os.ErrInvalid }
func (d *dirFile) Stat() (os.FileInfo, error)     { return infoOf(d.e), nil }
func (d *dirFile) Readdir(count int) ([]fs.FileInfo, error) {
	var all []fs.FileInfo
	if d.e.root {
		spaces, names, err := d.fs.loadSpaces(d.ctx)
		if err != nil {
			return nil, err
		}
		for i, s := range spaces {
			all = append(all, infoOf(entry{space: s, name: names[i]}))
		}
	} else {
		kids, err := d.fs.list(d.ctx, d.e)
		if err != nil {
			return nil, err
		}
		for i := range kids {
			all = append(all, infoOf(entry{space: d.e.space, node: &kids[i]}))
		}
	}
	if d.pos >= len(all) {
		if count > 0 {
			return nil, io.EOF
		}
		return nil, nil
	}
	all = all[d.pos:]
	if count > 0 && count < len(all) {
		all = all[:count]
	}
	d.pos += len(all)
	return all, nil
}

// readFile reads a file through the API's download, from where it is
// asked (a Range), only when it is read.
type readFile struct {
	fs   *davFS
	e    entry
	ctx  context.Context
	off  int64
	body io.ReadCloser
}

func (r *readFile) Stat() (os.FileInfo, error)         { return infoOf(r.e), nil }
func (r *readFile) Readdir(int) ([]fs.FileInfo, error) { return nil, os.ErrInvalid }
func (r *readFile) Write([]byte) (int, error)          { return 0, os.ErrInvalid }
func (r *readFile) size() int64                        { return r.e.node.Size }
func (r *readFile) Close() error {
	if r.body != nil {
		err := r.body.Close()
		r.body = nil
		return err
	}
	return nil
}

func (r *readFile) Read(b []byte) (int, error) {
	if r.off >= r.size() {
		return 0, io.EOF
	}
	if r.body == nil {
		if err := r.fs.step(); err != nil {
			return 0, err
		}
		body, err := r.fs.c.download(r.ctx, r.e.node.ID, r.off)
		if err != nil {
			return 0, r.fs.note(err)
		}
		r.body = body
	}
	n, err := r.body.Read(b)
	r.off += int64(n)
	return n, err
}

func (r *readFile) Seek(offset int64, whence int) (int64, error) {
	var to int64
	switch whence {
	case io.SeekStart:
		to = offset
	case io.SeekCurrent:
		to = r.off + offset
	case io.SeekEnd:
		to = r.size() + offset
	default:
		return 0, os.ErrInvalid
	}
	if to < 0 {
		return 0, os.ErrInvalid
	}
	if to != r.off {
		_ = r.Close()
		r.off = to
	}
	return to, nil
}

// writeFile is a file being written (PUT, or the destination of a COPY).
// With its size known, its bytes stream to the API's upload as they come.
// Without (a PUT in chunks), they wait in a spool file of the core's upload
// folder (Host.Spool, never os.TempDir) and are sent at Close; room for
// them is reserved first, by an upload of the API of that many bytes
// (reserve): the quota of the place, the uploads in progress and the free
// disk less its margin, as for any upload. Past what is granted, the PUT
// stops with 507 and its spool file is gone.
type writeFile struct {
	fs     *davFS
	ctx    context.Context
	parent entry
	name   string
	old    *node // the file of that name, replaced at the end only (replaceId)
	size   int64

	up      *upload
	pw      *io.PipeWriter
	done    chan error
	written int64
	spool   *os.File
	closed  bool
	// failed is the error that stopped the file: Close saves nothing.
	failed error

	// res is the upload holding the room of a spooled PUT, of reserved
	// bytes; refused is the smallest size refused (0: none).
	res      *upload
	reserved int64
	refused  int64
}

// minReserve is the first room a PUT in chunks reserves; it doubles as the
// bytes come.
const minReserve = 1 << 20

func (w *writeFile) replaceID() string {
	if w.old == nil {
		return ""
	}
	// Always the old file's id: it goes to the trash, or becomes an old
	// version, only once the new one has arrived whole, in the finish's
	// transaction (a cut upload leaves it in place).
	return w.old.ID
}

func (w *writeFile) target() string {
	if w.old != nil {
		return w.old.Name // the finish replaces the node of that exact name
	}
	return w.name
}

// start creates the upload with its size (every early check of the API),
// then streams the bytes written next to it.
func (w *writeFile) start(size int64) error {
	if err := w.fs.step(); err != nil {
		return err
	}
	mt := mime.TypeByExtension(path.Ext(w.name))
	up, done, err := w.fs.c.begin(w.ctx, w.parent.space.ID, w.parent.folderID(), w.target(), mt, w.replaceID(), size)
	if err != nil {
		return w.fs.note(err)
	}
	w.up, w.size = up, size
	if done {
		w.done = make(chan error, 1)
		w.done <- nil
		return nil
	}
	pr, pw := io.Pipe()
	w.pw = pw
	w.done = make(chan error, 1)
	go func() {
		err := up.send(w.ctx, pr, size)
		_ = pr.CloseWithError(errors.Join(err, io.ErrClosedPipe))
		w.done <- err
	}()
	return nil
}

// isFull reports whether a refusal of the API means no room (507).
func isFull(err error) bool {
	var ae *apiError
	return errors.As(err, &ae) && davStatus(ae.Status, ae.Code) == http.StatusInsufficientStorage
}

// reserve holds room for need bytes of a spooled PUT: an upload of the API
// of a size from need up (doubling, then halving the gap to the smallest
// size refused), whose creation runs every check of an upload (permission,
// file type, quota and the uploads in progress, free disk less its
// margin). The previous reservation is given back first. Past the room,
// 507.
func (w *writeFile) reserve(need int64) error {
	target := max(need, 2*w.reserved, minReserve)
	if w.refused > 0 {
		if need >= w.refused {
			return w.fs.refuse(http.StatusInsufficientStorage)
		}
		if target >= w.refused {
			target = max(need, w.reserved+(w.refused-w.reserved)/2)
		}
	}
	w.release()
	mt := mime.TypeByExtension(path.Ext(w.name))
	sizes := []int64{target}
	if need < target {
		sizes = append(sizes, need)
	}
	for _, size := range sizes {
		if err := w.fs.step(); err != nil {
			return err
		}
		up, _, err := w.fs.c.begin(w.ctx, w.parent.space.ID, w.parent.folderID(), w.target(), mt, w.replaceID(), size)
		if err == nil {
			w.res, w.reserved = up, size
			return nil
		}
		if !isFull(err) {
			return w.fs.note(err)
		}
		w.refused = size
	}
	return w.fs.refuse(http.StatusInsufficientStorage)
}

// release gives the reserved room back.
func (w *writeFile) release() {
	if w.res != nil {
		w.res.cancel()
		w.res, w.reserved = nil, 0
	}
}

func (w *writeFile) Write(b []byte) (int, error) {
	if w.failed != nil {
		return 0, w.failed
	}
	if w.pw != nil {
		if w.written+int64(len(b)) > w.size {
			return 0, io.ErrShortWrite // more bytes than announced
		}
		n, err := w.pw.Write(b)
		w.written += int64(n)
		return n, err
	}
	if w.up != nil { // an empty file, already made
		if len(b) == 0 {
			return 0, nil
		}
		return 0, io.ErrShortWrite
	}
	if len(b) == 0 {
		return 0, nil
	}
	// Room first, then the bytes: past the room, nothing more is written.
	if need := w.written + int64(len(b)); need > w.reserved {
		if err := w.reserve(need); err != nil {
			w.failed = err
			return 0, err
		}
	}
	if w.spool == nil {
		f, err := w.fs.spool()
		if err != nil {
			if errors.Is(err, addon.ErrDiskFull) { // the room went between the reservation and the spool: 507, as reserve does
				err = w.fs.refuse(http.StatusInsufficientStorage)
			}
			w.failed = err
			return 0, err
		}
		w.spool = f
	}
	n, err := w.spool.Write(b)
	w.written += int64(n)
	if err != nil {
		w.failed = err
	}
	return n, err
}

// ReadFrom takes the size of a COPY's source, so its bytes stream.
func (w *writeFile) ReadFrom(src io.Reader) (int64, error) {
	if rf, ok := src.(*readFile); ok && w.up == nil && w.spool == nil && w.failed == nil {
		if err := w.start(rf.size() - rf.off); err != nil {
			w.failed = err // Close makes nothing: no empty file left
			return 0, err
		}
	}
	return io.Copy(writerOnly{w}, src)
}

type writerOnly struct{ io.Writer }

// abort ends a file that is not saved: the upload is ended and its room,
// as the reserved one, given back; the spool file is gone.
func (w *writeFile) abort() {
	if w.pw != nil {
		_ = w.pw.CloseWithError(io.ErrUnexpectedEOF)
		<-w.done //nolint:errcheck // the upload ends on that same cut: its own error says nothing more
	}
	if w.up != nil && w.pw != nil {
		w.up.cancel()
	}
	w.release()
	if w.spool != nil {
		_ = w.spool.Close()
		w.spool = nil
	}
}

func (w *writeFile) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	defer w.fs.forget(w.parent)
	if w.failed == nil && w.fs.body != nil && w.fs.body.failed() {
		// The client stopped before the end (a cut, a read timeout):
		// nothing is saved, the old file stays.
		w.failed = io.ErrUnexpectedEOF
	}
	if w.failed != nil {
		w.abort()
		return w.failed
	}
	if w.spool != nil {
		defer func() { _ = w.spool.Close() }()
		if _, err := w.spool.Seek(0, io.SeekStart); err != nil {
			w.abort()
			return err
		}
		// The real upload takes the reserved room's place.
		w.release()
		if err := w.start(w.written); err != nil {
			return err
		}
		_, err := io.Copy(w.pw, w.spool)
		_ = w.pw.CloseWithError(err)
	} else if w.up == nil {
		if err := w.start(0); err != nil {
			return err
		}
	}
	if w.pw != nil {
		if w.written < w.size {
			// The client stopped before the end: the upload is ended
			// and its reserved room given back.
			w.abort()
			return io.ErrUnexpectedEOF
		}
		_ = w.pw.Close()
	}
	if err := <-w.done; err != nil {
		return w.fs.note(err)
	}
	return nil
}

func (w *writeFile) Stat() (os.FileInfo, error) {
	return &info{name: w.name, size: w.written, mod: time.Now()}, nil
}
func (w *writeFile) Read([]byte) (int, error)           { return 0, os.ErrInvalid }
func (w *writeFile) Readdir(int) ([]fs.FileInfo, error) { return nil, os.ErrInvalid }
func (w *writeFile) Seek(offset int64, whence int) (int64, error) {
	if offset == 0 && (whence == io.SeekCurrent || whence == io.SeekEnd) {
		return w.written, nil
	}
	return 0, os.ErrInvalid
}
