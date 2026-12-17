package serverbackup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/quelquun667/orrby/internal/agecrypt"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// Names of the entries of the archive.
const (
	entryManifest = "manifest.json"
	entryKey      = "secret.key"
	entryDatabase = "orrby.db"
	entryObjects  = "objects/"
	entryEnd      = "end.json"
)

// Bounds of the small entries, checked when an archive is read.
const (
	maxManifest = 1 << 20
	maxKey      = 1 << 10
	maxEnd      = 1 << 20
)

// baseURLSetting is the key of the settings table that holds the address of
// Orrby saved in Administration, copied to Manifest.BaseURL.
const baseURLSetting = "base_url"

// statBatch is how many objects Write measures at once before the archive
// starts: on S3 each one is a request, and a large server has many.
const statBatch = 16

// progressEvery is how often, in bytes, a long object reports its progress.
const progressEvery = 8 << 20

// EstimateOf measures the database and the objects it names. The size of a
// thumbnail is estimated from its pixels: the database does not hold it.
func EstimateOf(ctx context.Context, conn *sql.DB) (Estimate, error) {
	var e Estimate
	size, err := db.Size(ctx, conn)
	if err != nil {
		return Estimate{}, fmt.Errorf("serverbackup: measure the database: %w", err)
	}
	e.DatabaseBytes = size
	if err := conn.QueryRowContext(ctx,
		`SELECT count(*), coalesce(sum(max(s, 0)), 0) FROM (`+keysQuery()+`)`).
		Scan(&e.Objects, &e.ObjectBytes); err != nil {
		return Estimate{}, fmt.Errorf("serverbackup: count the objects: %w", err)
	}
	return e, nil
}

// Snapshot copies db into a new file of dir (VACUUM INTO), after checking
// the free space, and returns its path: a consistent copy, which the caller
// removes once Write returns. Storage deletions must be held from before
// Snapshot until Write returns (the caller's job). Not enough room:
// ErrNoSpace.
func Snapshot(ctx context.Context, conn *sql.DB, dir string) (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	name := "orrby-server-backup-" + time.Now().UTC().Format(nameStamp) + "-" + hex.EncodeToString(b[:]) + ".db"
	path, err := db.CopyTo(ctx, conn, dir, name)
	if errors.Is(err, db.ErrNoSpace) {
		return "", fmt.Errorf("%w: %w", ErrNoSpace, err)
	}
	if err != nil {
		return "", fmt.Errorf("serverbackup: copy the database: %w", err)
	}
	return path, nil
}

// snapshotName matches the files Snapshot writes, finished or not.
var snapshotName = regexp.MustCompile(`^orrby-server-backup-\d{8}T\d{6}Z-[0-9a-f]{12}\.db(?:\.tmp(?:-journal)?)?$`)

// RemoveSnapshots removes from dir the copies Snapshot wrote, finished or
// left half-written by a stop: for the start of the server, when no backup
// runs. Only regular files with the names Snapshot gives are touched.
func RemoveSnapshots(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if e.Type().IsRegular() && snapshotName.MatchString(e.Name()) {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// manifestOf fills a manifest from the database copy at path; measure
// adds its objects.
func manifestOf(ctx context.Context, conn *sql.DB, path string) (Manifest, error) {
	m := Manifest{Format: FormatVersion, Mounts: []Mount{}, Components: []string{}}
	info, err := os.Stat(path)
	if err != nil {
		return Manifest{}, err
	}
	m.DatabaseBytes = info.Size()
	q := func(query string, dst ...any) error { return conn.QueryRowContext(ctx, query).Scan(dst...) }
	if err := q(`SELECT coalesce(max(version_id), 0) FROM goose_db_version`, &m.Schema); err != nil {
		return Manifest{}, fmt.Errorf("read the schema: %w", err)
	}
	if err := q(`SELECT count(*) FROM users`, &m.Accounts); err != nil {
		return Manifest{}, fmt.Errorf("count the accounts: %w", err)
	}
	if err := q(`SELECT count(*) FROM spaces`, &m.Spaces); err != nil {
		return Manifest{}, fmt.Errorf("count the spaces: %w", err)
	}
	rows, err := conn.QueryContext(ctx,
		`SELECT name, root_path FROM spaces WHERE type = 'mounted' ORDER BY name, id`)
	if err != nil {
		return Manifest{}, fmt.Errorf("list the mounted spaces: %w", err)
	}
	for rows.Next() {
		var mt Mount
		if err := rows.Scan(&mt.Name, &mt.Path); err != nil {
			_ = rows.Close()
			return Manifest{}, err
		}
		m.Mounts = append(m.Mounts, mt)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return Manifest{}, err
	}
	rows, err = conn.QueryContext(ctx, `SELECT id FROM addons WHERE state = 'added' ORDER BY id`)
	if err != nil {
		return Manifest{}, fmt.Errorf("list the components: %w", err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return Manifest{}, err
		}
		m.Components = append(m.Components, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return Manifest{}, err
	}
	setting := func(key string) (string, error) {
		var v string
		err := conn.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return v, err
	}
	if m.BaseURL, err = setting(baseURLSetting); err != nil {
		return Manifest{}, fmt.Errorf("read the address: %w", err)
	}
	var crypt string
	if err := conn.QueryRowContext(ctx, `SELECT state FROM files_crypt WHERE id = 1`).Scan(&crypt); err != nil {
		return Manifest{}, fmt.Errorf("read the encryption of the files: %w", err)
	}
	if crypt != string(filecrypt.StateOff) {
		m.FilesCrypt = crypt // off is left out, as in the manifests of 1.11.1
	}
	kind, err := setting(storage.SettingKind)
	if err != nil {
		return Manifest{}, fmt.Errorf("read the storage settings: %w", err)
	}
	m.Storage.Kind = storage.KindLocal
	if kind == storage.KindS3 {
		m.Storage.Kind = storage.KindS3
		for key, dst := range map[string]*string{
			storage.SettingS3Endpoint: &m.Storage.Endpoint,
			storage.SettingS3Bucket:   &m.Storage.Bucket,
			storage.SettingS3Prefix:   &m.Storage.Prefix,
		} {
			if *dst, err = setting(key); err != nil {
				return Manifest{}, fmt.Errorf("read the storage settings: %w", err)
			}
		}
	}
	return m, nil
}

// forEachKey calls fn for every key the copy names, in order.
func forEachKey(ctx context.Context, conn *sql.DB, fn func(key string) error) error {
	rows, err := conn.QueryContext(ctx, keysQuery())
	if err != nil {
		return fmt.Errorf("list the objects: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key string
		var size sql.NullInt64
		if err := rows.Scan(&key, &size); err != nil {
			return err
		}
		if err := fn(key); err != nil {
			return err
		}
	}
	return rows.Err()
}

// missingList gathers the keys End.Missing names.
type missingList struct{ end *End }

func (l missingList) add(key string) {
	l.end.MissingCount++
	if len(l.end.Missing) < MaxMissing {
		l.end.Missing = append(l.end.Missing, key)
	}
}

// measure stats every object the copy names, statBatch at a time, and sets
// the object count and bytes of m. Write announces them first, and a reader
// trusts nothing beyond them.
func measure(ctx context.Context, conn *sql.DB, st storage.Storage, m *Manifest) error {
	var batch []string
	flush := func() error {
		infos := make([]int64, len(batch))
		errs := make([]error, len(batch))
		done := make(chan struct{}, len(batch))
		for i, key := range batch {
			go func() {
				defer func() { done <- struct{}{} }()
				if !storage.ValidKey(key) {
					infos[i] = -1
					return
				}
				info, err := st.Stat(ctx, key)
				switch {
				case errors.Is(err, storage.ErrNotFound):
					infos[i] = -1
				case err != nil:
					errs[i] = fmt.Errorf("measure object %s: %w", key, err)
				default:
					infos[i] = info.Size
				}
			}()
		}
		for range batch {
			<-done
		}
		if err := errors.Join(errs...); err != nil {
			return err
		}
		for _, size := range infos {
			if size >= 0 {
				m.Objects++
				m.ObjectBytes += size
			}
		}
		batch = batch[:0]
		return nil
	}
	err := forEachKey(ctx, conn, func(key string) error {
		batch = append(batch, key)
		if len(batch) < statBatch {
			return nil
		}
		return flush()
	})
	if err != nil {
		return err
	}
	return flush()
}

// Write writes the backup of src into dst, encrypted with passphrase, and
// returns its manifest and closing record. An object the copy names that the
// storage does not have is listed in End.Missing, not an error. progress may
// be nil. On an error, what was written to dst is not a usable backup. An
// empty passphrase is ErrPassphraseTooShort, never a backup without one:
// that is WriteOpen, a separate call.
func Write(ctx context.Context, dst io.Writer, passphrase string, src Source, progress func(Progress)) (Manifest, End, error) {
	if err := CheckPassphrase(passphrase); err != nil {
		return Manifest{}, End{}, err
	}
	return write(ctx, dst, src, progress, ProtectionPassphrase, func(w io.Writer) (io.WriteCloser, error) {
		return agecrypt.Encrypt(w, passphrase)
	})
}

// WriteOpen is Write without a passphrase (owner's decision, 2026-12-11): an
// age file whose key is in its header (agecrypt.EncryptOpen). Anyone with the
// file reads it; a changed or cut byte is still found before it is used. It
// never waits for a key derivation.
func WriteOpen(ctx context.Context, dst io.Writer, src Source, progress func(Progress)) (Manifest, End, error) {
	return write(ctx, dst, src, progress, ProtectionNone, agecrypt.EncryptOpen)
}

func write(ctx context.Context, dst io.Writer, src Source, progress func(Progress),
	protection string, encrypt func(io.Writer) (io.WriteCloser, error),
) (Manifest, End, error) {
	if len(src.SecretKey) == 0 || len(src.SecretKey) > maxKey {
		return Manifest{}, End{}, errors.New("serverbackup: the secret key is empty or too large")
	}
	if src.Storage == nil {
		return Manifest{}, End{}, errors.New("serverbackup: no storage")
	}
	if progress == nil {
		progress = func(Progress) {}
	}
	now := time.Now
	if src.Now != nil {
		now = src.Now
	}
	conn, err := db.OpenReadOnly(src.DatabaseCopy)
	if err != nil {
		return Manifest{}, End{}, fmt.Errorf("serverbackup: open the copy: %w", err)
	}
	defer func() { _ = conn.Close() }()

	p := Progress{Step: StepDatabase}
	progress(p)
	m, err := manifestOf(ctx, conn, src.DatabaseCopy)
	if err != nil {
		return Manifest{}, End{}, fmt.Errorf("serverbackup: read the copy: %w", err)
	}
	m.OrrbyVersion = src.OrrbyVersion
	m.Protection = protection
	m.CreatedAt = now().UTC().Truncate(time.Second)
	if err := measure(ctx, conn, src.Storage, &m); err != nil {
		return Manifest{}, End{}, fmt.Errorf("serverbackup: %w", err)
	}
	p.ObjectsTotal, p.BytesTotal = m.Objects, m.DatabaseBytes+m.ObjectBytes
	progress(p)

	enc, err := encrypt(dst)
	if err != nil {
		return Manifest{}, End{}, fmt.Errorf("serverbackup: encrypt: %w", err)
	}
	tw := tar.NewWriter(enc)
	end, err := writeEntries(ctx, tw, conn, &m, src, &p, progress)
	if err == nil {
		err = tw.Close()
	}
	if err == nil {
		err = enc.Close()
	}
	if err != nil {
		return Manifest{}, End{}, err
	}
	return m, end, nil
}

func writeEntries(ctx context.Context, tw *tar.Writer, conn *sql.DB, m *Manifest, src Source,
	p *Progress, progress func(Progress),
) (End, error) {
	put := func(name string, size int64, r io.Reader) error {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: size, Mode: 0o600,
			ModTime: m.CreatedAt, Format: tar.FormatPAX}); err != nil {
			return err
		}
		n, err := io.Copy(tw, r)
		if err == nil && n != size {
			err = fmt.Errorf("%s: %d bytes instead of %d", name, n, size)
		}
		return err
	}
	manifest, err := json.Marshal(m)
	if err != nil {
		return End{}, err
	}
	if err := put(entryManifest, int64(len(manifest)), bytes.NewReader(manifest)); err != nil {
		return End{}, fmt.Errorf("serverbackup: write the manifest: %w", err)
	}
	if err := put(entryKey, int64(len(src.SecretKey)), bytes.NewReader(src.SecretKey)); err != nil {
		return End{}, fmt.Errorf("serverbackup: write the key: %w", err)
	}
	f, err := os.Open(src.DatabaseCopy)
	if err != nil {
		return End{}, fmt.Errorf("serverbackup: open the copy: %w", err)
	}
	err = put(entryDatabase, m.DatabaseBytes, progressReader{ctx: ctx, r: f, p: p, progress: progress})
	_ = f.Close()
	if err != nil {
		return End{}, fmt.Errorf("serverbackup: write the database: %w", err)
	}

	end := End{Missing: []string{}}
	missing := missingList{&end}
	p.Step = StepObjects
	progress(*p)
	err = forEachKey(ctx, conn, func(key string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !storage.ValidKey(key) {
			missing.add(key)
			return nil
		}
		obj, err := openReopening(ctx, src.Storage, key)
		if errors.Is(err, storage.ErrNotFound) {
			missing.add(key)
			return nil
		}
		if err != nil {
			return fmt.Errorf("read object %s: %w", key, err)
		}
		defer func() { _ = obj.Close() }()
		size := obj.Info().Size
		// Measured before: deletions are held and keys never get new
		// content, so the storage cannot have changed. If it did, the
		// manifest would be wrong and a reader refuse the archive.
		if end.Objects+1 > m.Objects || end.ObjectBytes+size > m.ObjectBytes {
			return fmt.Errorf("object %s: the storage changed during the backup", key)
		}
		if err := put(entryObjects+key, size, progressReader{ctx: ctx, r: obj, p: p, progress: progress}); err != nil {
			return fmt.Errorf("write object %s: %w", key, err)
		}
		end.Objects++
		end.ObjectBytes += size
		p.ObjectsDone++
		progress(*p)
		return nil
	})
	if err != nil {
		return End{}, fmt.Errorf("serverbackup: %w", err)
	}
	closing, err := json.Marshal(end)
	if err != nil {
		return End{}, err
	}
	if err := put(entryEnd, int64(len(closing)), bytes.NewReader(closing)); err != nil {
		return End{}, fmt.Errorf("serverbackup: write the closing record: %w", err)
	}
	return end, nil
}

// progressReader counts what is read into p.BytesDone, reports it every
// progressEvery bytes, and stops when ctx is done.
type progressReader struct {
	ctx      context.Context
	r        io.Reader
	p        *Progress
	progress func(Progress)
}

func (r progressReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(b)
	before := r.p.BytesDone
	r.p.BytesDone += int64(n)
	if before/progressEvery != r.p.BytesDone/progressEvery {
		r.progress(*r.p)
	}
	return n, err
}

// openReopening opens key for the backup: when the encryption pass
// replaces the object under the read (storage.ErrObjectChanged, B-B8), it
// is opened again once and the read goes on where it was. The pass
// changes the stored form, never the plain bytes or their size.
func openReopening(ctx context.Context, st storage.Storage, key string) (storage.Object, error) {
	o := &reopeningObject{ctx: ctx, open: func(ctx context.Context) (storage.Object, error) { return st.Open(ctx, key) }}
	obj, err := o.open(ctx)
	if errors.Is(err, storage.ErrObjectChanged) {
		o.reopened = true
		obj, err = o.open(ctx)
	}
	if err != nil {
		return nil, err
	}
	o.Object = obj
	return o, nil
}

// reopeningObject is an object opened again, once, on ErrObjectChanged.
// A second change, or an object of another size, is the error.
type reopeningObject struct {
	storage.Object
	ctx      context.Context
	open     func(context.Context) (storage.Object, error)
	pos      int64
	reopened bool
}

func (o *reopeningObject) reopen(err error) error {
	if o.reopened || !errors.Is(err, storage.ErrObjectChanged) {
		return err
	}
	o.reopened = true
	obj, oerr := o.open(o.ctx)
	if oerr != nil {
		return errors.Join(err, oerr)
	}
	if obj.Info().Size != o.Object.Info().Size {
		_ = obj.Close()
		return err
	}
	if _, serr := obj.Seek(o.pos, io.SeekStart); serr != nil {
		_ = obj.Close()
		return errors.Join(err, serr)
	}
	_ = o.Object.Close()
	o.Object = obj
	return nil
}

func (o *reopeningObject) Read(p []byte) (int, error) {
	n, err := o.Object.Read(p)
	o.pos += int64(n)
	if err == nil || errors.Is(err, io.EOF) {
		return n, err
	}
	if rerr := o.reopen(err); rerr != nil {
		return n, rerr
	}
	if n > 0 {
		return n, nil
	}
	n, err = o.Object.Read(p)
	o.pos += int64(n)
	return n, err
}

func (o *reopeningObject) Seek(offset int64, whence int) (int64, error) {
	pos, err := o.Object.Seek(offset, whence)
	if err != nil {
		if rerr := o.reopen(err); rerr != nil {
			return pos, rerr
		}
		pos, err = o.Object.Seek(offset, whence)
	}
	if err == nil {
		o.pos = pos
	}
	return pos, err
}
