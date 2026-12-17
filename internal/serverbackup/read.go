package serverbackup

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/all"
	"github.com/quelquun667/orrby/internal/agecrypt"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// ErrStorage: the storage the restored database names cannot be opened,
// read or written (restore_storage_unreachable). Nothing is put in place.
var ErrStorage = errors.New("serverbackup: the storage cannot be reached")

// StagingDir is the folder of the data folder where Restore writes the
// database and the key, and from which Recover puts them in place.
const StagingDir = "restore-staging"

// Files of the staging folder.
const (
	readyFile = "ready" // written last: the staging folder is whole
	asideFile = "aside" // Recover: where the old files go
	placeFile = "place" // Recover: the old files are aside, the new ones go in
)

// maxTrailer bounds what may follow the end of the tar stream (padding).
const maxTrailer = 64 << 10

// restoreMargin is the room kept free beyond the database when it is
// restored.
const restoreMargin = 64 << 20

// freeSpace returns the bytes an unprivileged user can still write in dir.
// Tests replace it.
var freeSpace = func(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * st.Bsize, nil //nolint:gosec // G115: block counts fit
}

// trap passes the plain stream through and keeps its first error: an error
// there is the age stream's (a cut or damaged file), not the tar's.
type trap struct {
	r   io.Reader
	err error
}

func (t *trap) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && t.err == nil {
		t.err = err
	}
	return n, err
}

// archive reads the entries of a backup in order and checks each one.
type archive struct {
	src     *trap
	tr      *tar.Reader
	kind    agecrypt.Kind // the protection, read from the age header
	m       Manifest
	objects int64
	bytes   int64
	lastKey string
	closing End
}

// openArchive opens the age file r, whatever its protection: passphrase is
// ignored for a backup without one (agecrypt.DecryptAny).
func openArchive(ctx context.Context, r io.Reader, passphrase string) (*archive, error) {
	plain, kind, err := agecrypt.DecryptAny(ctx, r, passphrase)
	switch {
	case err == nil:
	case errors.Is(err, agecrypt.ErrWrongPassphrase):
		return nil, ErrPassphrase
	case errors.Is(err, agecrypt.ErrPassphraseNeeded):
		return nil, ErrPassphraseNeeded
	case errors.Is(err, agecrypt.ErrUnknownKind):
		return nil, fmt.Errorf("%w: %w", ErrTooNew, err)
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return nil, fmt.Errorf("%w: %w", ErrIncomplete, err)
	default:
		return nil, fmt.Errorf("%w: %w", ErrNotBackup, err)
	}
	src := &trap{r: plain}
	return &archive{src: src, tr: tar.NewReader(src), kind: kind}, nil
}

// protectionOf says the protection of an archive whose header is of kind k
// and whose manifest is m. The header is the truth: a manifest without the
// field (Orrby 1.4.0 to 1.7.0) is one with a passphrase, and a manifest that
// says otherwise than the header is ErrNotBackup. Pure.
func protectionOf(m Manifest, k agecrypt.Kind) (string, error) {
	var want string
	switch k {
	case agecrypt.KindPassphrase:
		want = ProtectionPassphrase
	case agecrypt.KindOpen:
		want = ProtectionNone
	default:
		return "", notBackup("unknown protection")
	}
	got := m.Protection
	if got == "" {
		got = ProtectionPassphrase
	}
	if got != want {
		return "", notBackup("the manifest says protection %q, the file is %q", m.Protection, want)
	}
	return want, nil
}

// Protection reads the protection of an archive from its age header alone
// (at most 4 KiB, no key derived, the MAC not checked): ProtectionPassphrase
// or ProtectionNone; ErrTooNew for a protection of a newer Orrby;
// ErrIncomplete for a file cut inside its header; ErrNotBackup otherwise.
// For a list of archives: only reading the archive proves it whole.
func Protection(r io.Reader) (string, error) {
	kind, err := agecrypt.HeaderKind(r)
	switch {
	case err == nil:
	case errors.Is(err, agecrypt.ErrUnknownKind):
		return "", fmt.Errorf("%w: %w", ErrTooNew, err)
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "", fmt.Errorf("%w: %w", ErrIncomplete, err)
	default:
		return "", fmt.Errorf("%w: %w", ErrNotBackup, err)
	}
	switch kind {
	case agecrypt.KindPassphrase:
		return ProtectionPassphrase, nil
	case agecrypt.KindOpen:
		return ProtectionNone, nil
	}
	return "", notBackup("unknown protection")
}

// fail says what an error met while reading means.
func (a *archive) fail(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case a.src.err != nil:
		return fmt.Errorf("%w: the file is cut or damaged: %w", ErrIncomplete, a.src.err)
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return ErrIncomplete
	default:
		return fmt.Errorf("%w: %w", ErrNotBackup, err)
	}
}

func notBackup(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrNotBackup}, args...)...)
}

// next returns the next entry, a regular file.
func (a *archive) next(ctx context.Context) (*tar.Header, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h, err := a.tr.Next()
	if err != nil {
		return nil, a.fail(ctx, err)
	}
	if h.Typeflag != tar.TypeReg {
		return nil, notBackup("entry %q is not a regular file", h.Name)
	}
	if h.Size < 0 {
		return nil, notBackup("entry %q has a negative size", h.Name)
	}
	return h, nil
}

// small reads the whole entry h, named name, of at most limit bytes.
func (a *archive) small(ctx context.Context, h *tar.Header, name string, limit int64) ([]byte, error) {
	if h.Name != name {
		return nil, notBackup("%q where %s was expected", h.Name, name)
	}
	if h.Size > limit {
		return nil, notBackup("%s is larger than %d bytes", name, limit)
	}
	b, err := io.ReadAll(a.tr)
	if err != nil {
		return nil, a.fail(ctx, err)
	}
	return b, nil
}

// manifest reads the first entry.
func (a *archive) manifest(ctx context.Context) (Manifest, error) {
	h, err := a.next(ctx)
	if err != nil {
		return Manifest{}, err
	}
	b, err := a.small(ctx, h, entryManifest, maxManifest)
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return Manifest{}, notBackup("manifest: %w", err)
	}
	switch {
	case m.Format != FormatVersion:
		return Manifest{}, notBackup("format %d, this Orrby reads %d", m.Format, FormatVersion)
	case m.Schema <= 0, m.DatabaseBytes <= 0, m.Objects < 0, m.ObjectBytes < 0, m.Accounts < 0, m.Spaces < 0:
		return Manifest{}, notBackup("the manifest's counts are invalid")
	case m.Storage.Kind != storage.KindLocal && m.Storage.Kind != storage.KindS3:
		return Manifest{}, notBackup("unknown storage %q", m.Storage.Kind)
	}
	if m.Mounts == nil {
		m.Mounts = []Mount{}
	}
	if m.Components == nil {
		m.Components = []string{}
	}
	if m.Protection, err = protectionOf(m, a.kind); err != nil {
		return Manifest{}, err
	}
	a.m = m
	return m, nil
}

// key reads the second entry.
func (a *archive) key(ctx context.Context) ([]byte, error) {
	h, err := a.next(ctx)
	if err != nil {
		return nil, err
	}
	key, err := a.small(ctx, h, entryKey, maxKey)
	if err != nil {
		return nil, err
	}
	if len(key) == 0 {
		return nil, notBackup("the key is empty")
	}
	return key, nil
}

// database copies the third entry to dst.
func (a *archive) database(ctx context.Context, dst io.Writer, p *Progress, progress func(Progress)) error {
	h, err := a.next(ctx)
	if err != nil {
		return err
	}
	if h.Name != entryDatabase {
		return notBackup("%q where %s was expected", h.Name, entryDatabase)
	}
	if h.Size != a.m.DatabaseBytes {
		return notBackup("the database has %d bytes, the manifest says %d", h.Size, a.m.DatabaseBytes)
	}
	head := make([]byte, len(sqliteMagic))
	if _, err := io.ReadFull(a.tr, head); err != nil {
		return a.fail(ctx, err)
	}
	if string(head) != sqliteMagic {
		return notBackup("%s is not an SQLite database", entryDatabase)
	}
	if _, err := dst.Write(head); err != nil {
		return err
	}
	p.BytesDone += int64(len(head))
	n, err := io.Copy(dst, progressReader{ctx: ctx, r: a.tr, p: p, progress: progress})
	if err == nil && n+int64(len(head)) != h.Size {
		err = io.ErrUnexpectedEOF
	}
	return err
}

// sqliteMagic starts every SQLite database file.
const sqliteMagic = "SQLite format 3\x00"

// object returns the key and size of the next object, or done at end.json.
func (a *archive) object(ctx context.Context) (key string, size int64, done bool, err error) {
	h, err := a.next(ctx)
	if err != nil {
		return "", 0, false, err
	}
	if h.Name == entryEnd {
		return "", 0, true, a.end(ctx, h)
	}
	key, ok := strings.CutPrefix(h.Name, entryObjects)
	switch {
	case !ok:
		return "", 0, false, notBackup("%q where an object or %s was expected", h.Name, entryEnd)
	case !storage.ValidKey(key):
		return "", 0, false, notBackup("%q is not the name of an object", h.Name)
	case key <= a.lastKey:
		return "", 0, false, notBackup("object %s is out of order or twice in the archive", key)
	case a.objects+1 > a.m.Objects || a.bytes+h.Size > a.m.ObjectBytes:
		return "", 0, false, notBackup("the objects go beyond what the manifest announces")
	}
	a.lastKey = key
	a.objects++
	a.bytes += h.Size
	return key, h.Size, false, nil
}

// end checks the closing record, and that nothing follows it.
func (a *archive) endRecord(ctx context.Context, h *tar.Header) (End, error) {
	b, err := a.small(ctx, h, entryEnd, maxEnd)
	if err != nil {
		return End{}, err
	}
	var e End
	if err := json.Unmarshal(b, &e); err != nil {
		return End{}, notBackup("closing record: %w", err)
	}
	switch {
	case e.Objects != a.objects || e.ObjectBytes != a.bytes:
		return End{}, notBackup("the closing record counts %d objects (%d bytes), the archive holds %d (%d bytes)",
			e.Objects, e.ObjectBytes, a.objects, a.bytes)
	case len(e.Missing) > MaxMissing, e.MissingCount < int64(len(e.Missing)):
		return End{}, notBackup("the closing record's missing objects are invalid")
	}
	if e.Missing == nil {
		e.Missing = []string{}
	}
	if _, err := a.tr.Next(); !errors.Is(err, io.EOF) {
		if err != nil {
			return End{}, a.fail(ctx, err)
		}
		return End{}, notBackup("an entry follows %s", entryEnd)
	}
	// Read to the end of the age stream: its last chunk is authenticated
	// only there.
	n, err := io.Copy(io.Discard, io.LimitReader(a.src, maxTrailer+1))
	if err != nil {
		return End{}, a.fail(ctx, err)
	}
	if n > maxTrailer {
		return End{}, notBackup("data follows the end of the archive")
	}
	return e, nil
}

// end is set by object when it meets end.json.
func (a *archive) end(ctx context.Context, h *tar.Header) error {
	e, err := a.endRecord(ctx, h)
	a.closing = e
	return err
}

// ReadManifest opens the archive with passphrase and returns its manifest,
// reading nothing past it. For a backup without a passphrase, passphrase is
// ignored; for one with a passphrase, "" is ErrPassphraseNeeded. Check and
// Restore do the same.
func ReadManifest(ctx context.Context, r io.Reader, passphrase string) (Manifest, error) {
	a, err := openArchive(ctx, r, passphrase)
	if err != nil {
		return Manifest{}, err
	}
	return a.manifest(ctx)
}

// Check reads the whole archive and verifies it (every entry, its order and
// size, the closing record), writing nothing anywhere.
func Check(ctx context.Context, r io.Reader, passphrase string, progress func(Progress)) (Manifest, End, error) {
	if progress == nil {
		progress = func(Progress) {}
	}
	a, err := openArchive(ctx, r, passphrase)
	if err != nil {
		return Manifest{}, End{}, err
	}
	m, err := a.manifest(ctx)
	if err != nil {
		return Manifest{}, End{}, err
	}
	if _, err := a.key(ctx); err != nil {
		return Manifest{}, End{}, err
	}
	p := Progress{Step: StepDatabase, ObjectsTotal: m.Objects, BytesTotal: m.DatabaseBytes + m.ObjectBytes}
	progress(p)
	if err := a.database(ctx, io.Discard, &p, progress); err != nil {
		return Manifest{}, End{}, a.fail(ctx, err)
	}
	p.Step = StepObjects
	progress(p)
	for {
		_, size, done, err := a.object(ctx)
		if err != nil {
			return Manifest{}, End{}, err
		}
		if done {
			break
		}
		n, err := io.Copy(io.Discard, progressReader{ctx: ctx, r: a.tr, p: &p, progress: progress})
		if err == nil && n != size {
			err = io.ErrUnexpectedEOF
		}
		if err != nil {
			return Manifest{}, End{}, a.fail(ctx, err)
		}
		p.ObjectsDone++
		progress(p)
	}
	return m, a.closing, nil
}

// Restore reads the archive and writes it to t: the database and the key to
// the staging folder, the objects to the storage. An object already there
// with the same size is kept. It ends by marking the staging folder ready;
// nothing replaces the running server's files until Recover runs. On any
// error the staging folder is removed: only a whole restore is ever ready.
func Restore(ctx context.Context, r io.Reader, passphrase string, t Target, progress func(Progress)) (m Manifest, e End, err error) {
	if !filepath.IsAbs(t.DataDir) || t.Storage == nil || t.KnownSchema <= 0 {
		return Manifest{}, End{}, errors.New("serverbackup: invalid restore target")
	}
	if progress == nil {
		progress = func(Progress) {}
	}
	a, err := openArchive(ctx, r, passphrase)
	if err != nil {
		return Manifest{}, End{}, err
	}
	if m, err = a.manifest(ctx); err != nil {
		return Manifest{}, End{}, err
	}
	if m.Schema > t.KnownSchema {
		return Manifest{}, End{}, fmt.Errorf("%w: schema %d, this Orrby knows up to %d", ErrTooNew, m.Schema, t.KnownSchema)
	}
	key, err := a.key(ctx)
	if err != nil {
		return Manifest{}, End{}, err
	}

	staging := filepath.Join(t.DataDir, StagingDir)
	// What an earlier restore left, ready or not, gives way to this one.
	if err := os.RemoveAll(staging); err != nil {
		return Manifest{}, End{}, fmt.Errorf("serverbackup: remove %s: %w", staging, err)
	}
	free, err := freeSpace(t.DataDir)
	if err != nil {
		return Manifest{}, End{}, fmt.Errorf("serverbackup: measure the free space: %w", err)
	}
	if need := m.DatabaseBytes + m.DatabaseBytes/10 + restoreMargin; free < need {
		return Manifest{}, End{}, fmt.Errorf("%w: %d bytes are needed in %s, %d are free", ErrNoSpace, need, t.DataDir, free)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(staging))
		}
	}()
	defer func() {
		// A panic leaves no staging folder either.
		if v := recover(); v != nil {
			_ = os.RemoveAll(staging)
			panic(v)
		}
	}()
	if err := os.Mkdir(staging, 0o700); err != nil {
		return Manifest{}, End{}, fmt.Errorf("serverbackup: create %s: %w", staging, err)
	}
	if err := writeFile(filepath.Join(staging, entryKey), bytes.NewReader(key)); err != nil {
		return Manifest{}, End{}, diskError(err)
	}

	p := Progress{Step: StepDatabase, ObjectsTotal: m.Objects, BytesTotal: m.DatabaseBytes + m.ObjectBytes}
	progress(p)
	dbPath := filepath.Join(staging, entryDatabase)
	if err := a.restoreDatabase(ctx, dbPath, &p, progress); err != nil {
		return Manifest{}, End{}, err
	}
	schema, err := db.CheckCopy(ctx, dbPath, addonMigrations()...)
	if err != nil {
		return Manifest{}, End{}, fmt.Errorf("%w: %w", ErrNotBackup, err)
	}
	if schema != m.Schema {
		return Manifest{}, End{}, notBackup("the database is at schema %d, the manifest says %d", schema, m.Schema)
	}

	st, err := t.Storage(ctx, dbPath, key)
	if err != nil {
		return Manifest{}, End{}, fmt.Errorf("%w: %w", ErrStorage, err)
	}
	p.Step = StepObjects
	progress(p)
	for {
		key, size, done, err := a.object(ctx)
		if err != nil {
			return Manifest{}, End{}, err
		}
		if done {
			break
		}
		if err := a.restoreObject(ctx, st, key, size, &p); err != nil {
			return Manifest{}, End{}, err
		}
		p.ObjectsDone++
		progress(p)
	}

	p.Step = StepInstall
	progress(p)
	if err := syncPath(dbPath); err != nil {
		return Manifest{}, End{}, diskError(err)
	}
	if err := writeFile(filepath.Join(staging, readyFile), strings.NewReader(FileName(m.CreatedAt)+"\n")); err != nil {
		return Manifest{}, End{}, diskError(err)
	}
	if err := errors.Join(syncPath(staging), syncPath(t.DataDir)); err != nil {
		return Manifest{}, End{}, diskError(err)
	}
	return m, a.closing, nil
}

func (a *archive) restoreDatabase(ctx context.Context, path string, p *Progress, progress func(Progress)) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: a fixed name in the staging folder
	if err != nil {
		return diskError(err)
	}
	err = a.database(ctx, f, p, progress)
	if cerr := f.Close(); err == nil && cerr != nil {
		return diskError(cerr)
	}
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			return diskError(err)
		}
		return a.fail(ctx, err)
	}
	return nil
}

// restoreObject writes one object to st, unless KeepOnRestore keeps the
// one there.
func (a *archive) restoreObject(ctx context.Context, st storage.Storage, key string, size int64, p *Progress) error {
	keep, err := KeepOnRestore(ctx, st, key, size)
	switch {
	case err != nil:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %w", ErrStorage, err)
	case keep:
		p.BytesDone += size
		return nil // read past by the next entry
	}
	n, err := st.Put(ctx, key, progressReader{ctx: ctx, r: io.LimitReader(a.tr, size), p: p, progress: func(Progress) {}})
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case a.src.err != nil || errors.Is(err, io.ErrUnexpectedEOF):
		return a.fail(ctx, io.ErrUnexpectedEOF)
	case diskFull(err):
		return fmt.Errorf("%w: %w", ErrNoSpace, err)
	case err != nil:
		return fmt.Errorf("%w: %w", ErrStorage, err)
	case n != size:
		return a.fail(ctx, io.ErrUnexpectedEOF)
	}
	return nil
}

// diskFull reports whether err is a full disk or a full quota: both are
// ErrNoSpace (backup_no_space), and the restore resumes once there is room.
func diskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

// diskError marks a full disk or quota as ErrNoSpace.
func diskError(err error) error {
	if diskFull(err) {
		return fmt.Errorf("%w: %w", ErrNoSpace, err)
	}
	return fmt.Errorf("serverbackup: %w", err)
}

// writeFile writes r to path, a new file, 0600, and flushes it.
func writeFile(path string, r io.Reader) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: a fixed name in the data folder
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// syncPath flushes a file or a folder to disk.
func syncPath(path string) error {
	f, err := os.Open(path) //nolint:gosec // G304: a path of the data folder
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// addonMigrations are the migrations of the addons of this build, for
// db.CheckCopy: the tables of an addon not in this build are refused.
func addonMigrations() []db.MigrationSet {
	var out []db.MigrationSet
	for _, a := range all.Addons() {
		if fsys := a.Migrations(); fsys != nil {
			out = append(out, db.MigrationSet{Table: addon.VersionTable(a.Manifest().ID), FS: fsys})
		}
	}
	return out
}

// ObjectKeeper is a storage that has the last word on keeping an object a
// restore finds there with the archive's plain size: the encrypted bucket
// of a restored server keeps only an object sealed under the restored
// keyring (A-B1, internal/api/files_crypt_restore.go).
type ObjectKeeper interface {
	KeepObject(ctx context.Context, key string) (bool, error)
}

// KeepOnRestore says whether the object st holds under key may stay
// instead of the archive's size bytes: it is there, its plain size is
// size, and an ObjectKeeper agrees. An object the encryption cannot read
// (damaged, another key, a locked key, a size no encrypted object has) is
// written again from the archive, which holds the plain bytes: never an
// error that stops the restore (A-B1).
func KeepOnRestore(ctx context.Context, st storage.Storage, key string, size int64) (bool, error) {
	info, err := st.Stat(ctx, key)
	switch {
	case errors.Is(err, storage.ErrNotFound) || unreadable(err):
		return false, nil
	case err != nil:
		return false, err
	case info.Size != size:
		return false, nil
	}
	if k, ok := st.(ObjectKeeper); ok {
		return k.KeepObject(ctx, key)
	}
	return true, nil
}

// unreadable reports an error of the encryption on an object, or one
// replaced under the read: the object is written again.
func unreadable(err error) bool {
	for _, e := range []error{filecrypt.ErrDamaged, filecrypt.ErrUnknownKey, filecrypt.ErrKeyLocked,
		filecrypt.ErrNotOurs, filecrypt.ErrImpossibleSize, storage.ErrObjectChanged} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// The lines a check or a restore says about the files' encryption (V5).
const (
	FilesLineNone            = ""
	FilesLineClearBefore     = "Files will be stored in the clear: this backup was made before the files were encrypted."
	FilesLineEncryptedAfter  = "Files will be encrypted in the bucket after the restore."
	FilesLineClearOnThisDisk = "Files will be stored in the clear on this server's disk."
)

// FilesLine is the line about the files' encryption for a backup whose
// manifest is m, restored to a local disk (toLocal) or to a bucket, on a
// server whose files are in state current ("" when unknown, as for orrby
// backup check of a file alone).
func FilesLine(m Manifest, toLocal bool, current filecrypt.State) string {
	archived := filecrypt.State(m.FilesCrypt)
	if archived == "" {
		archived = filecrypt.StateOff
	}
	switch {
	case archived != filecrypt.StateOff && toLocal:
		return FilesLineClearOnThisDisk
	case archived != filecrypt.StateOff:
		return FilesLineEncryptedAfter
	case !toLocal && current != "" && current != filecrypt.StateOff:
		return FilesLineClearBefore
	}
	return FilesLineNone
}
