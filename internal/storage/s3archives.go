package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/minio/minio-go/v7"
)

// S3Archives reads, writes and removes whole files directly under the
// prefix of a bucket, by plain names (ValidArchiveName), never keys: the
// off-site copies and the restore from a bucket. Same client and transport
// as S3 (newS3Client, s3Transport: netguard, no proxy, no redirect).
//
// A name is never a key (ValidKey): an archive name ends in ".orrby", a key
// is a UUID. So the cleanups of the S3 storage (its orphans, AbortStale)
// never touch an archive, and S3Archives never touches a key.
type S3Archives struct {
	cfg    S3Config
	client *minio.Client
	// put is client.PutObject; tests replace it.
	put func(ctx context.Context, bucket, name string, r io.Reader, size int64,
		opts minio.PutObjectOptions) (minio.UploadInfo, error)
}

// NewS3Archives does not contact the service; it fails for a config that
// Validate refuses. The prefix may be empty (reading the root of a bucket);
// callers that remove refuse that first.
func NewS3Archives(cfg S3Config) (*S3Archives, error) {
	if fields := cfg.Validate(); len(fields) > 0 {
		return nil, fmt.Errorf("storage: invalid S3 config: %v", fields)
	}
	client, err := newS3Client(cfg, nil, s3Retries)
	if err != nil {
		return nil, err
	}
	return &S3Archives{cfg: cfg, client: client, put: client.PutObject}, nil
}

// ArchiveObject is a file of the bucket. ETag has no quotes.
type ArchiveObject struct {
	Name    string
	Size    int64
	ModTime time.Time
	ETag    string
}

var (
	// ErrArchiveChanged: the object is not the one read before (If-Match
	// failed, or another ETag came back).
	ErrArchiveChanged = errors.New("storage: the object changed")
	// ErrRemoveRefused: the provider refused to remove an object (object
	// lock, retention, a key that may not delete).
	ErrRemoveRefused = errors.New("storage: the provider refused the removal")
	// ErrArchiveSize: after a Put, the bucket holds another size than sent
	// (the short object is removed).
	ErrArchiveSize = errors.New("storage: the bucket holds another size than sent")
	// ErrListTooLong: the listing of a bucket went past maxListEntries
	// entries (a service that pages without end would fill the memory).
	ErrListTooLong = errors.New("storage: bucket listing too long")
)

// maxListEntries bounds the entries List reads, refused names included:
// far more archives than a server keeps (365 at most in a copy).
const maxListEntries = 50_000

// archiveExt ends every archive name (serverbackup.Ext, which storage
// cannot import).
const archiveExt = ".orrby"

// maxArchiveName bounds a name, as most file systems do.
const maxArchiveName = 255

// ValidArchiveName: one plain name (no slash or backslash, not hidden, no
// control character, valid UTF-8, 255 bytes at most) ending in ".orrby".
// Pure.
func ValidArchiveName(name string) bool {
	if len(name) > maxArchiveName || len(name) <= len(archiveExt) || !strings.HasSuffix(name, archiveExt) ||
		strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") || !utf8.ValidString(name) {
		return false
	}
	return !strings.ContainsFunc(name, unicode.IsControl)
}

// object is the object name of an archive.
func (a *S3Archives) object(name string) (string, error) {
	if !ValidArchiveName(name) {
		return "", ErrInvalidKey
	}
	return a.cfg.Prefix + name, nil
}

// List lists the objects directly under the prefix (not recursive) whose
// name ValidArchiveName takes. limit 0: all; otherwise at most limit, and
// truncated says whether more were there. S3 lists in the order of the
// names: a limit keeps the first names, not the newest. Past
// maxListEntries entries read (any name), it stops with ErrListTooLong.
func (a *S3Archives) List(ctx context.Context, limit int) (objs []ArchiveObject, truncated bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // stops minio-go's listing when we stop early
	read := 0
	for obj := range a.client.ListObjects(ctx, a.cfg.Bucket, minio.ListObjectsOptions{Prefix: a.cfg.Prefix}) {
		if obj.Err != nil {
			return nil, false, wrapS3(ctx, "list", obj.Err)
		}
		if read++; read > maxListEntries {
			return nil, false, fmt.Errorf("%w: over %d entries", ErrListTooLong, maxListEntries)
		}
		name, ok := strings.CutPrefix(obj.Key, a.cfg.Prefix)
		if !ok || !ValidArchiveName(name) {
			continue // a "folder" (name/), another application's object
		}
		if limit > 0 && len(objs) == limit {
			return objs, true, nil
		}
		objs = append(objs, ArchiveObject{Name: name, Size: obj.Size, ModTime: obj.LastModified, ETag: trimETag(obj.ETag)})
	}
	return objs, false, nil
}

// Stat describes name: ErrNotFound when it is not there, an S3Error with
// S3ReasonNoBucket when the bucket is not.
func (a *S3Archives) Stat(ctx context.Context, name string) (ArchiveObject, error) {
	obj, err := a.object(name)
	if err != nil {
		return ArchiveObject{}, err
	}
	oi, err := a.client.StatObject(ctx, a.cfg.Bucket, obj, minio.StatObjectOptions{})
	if err == nil {
		return ArchiveObject{Name: name, Size: oi.Size, ModTime: oi.LastModified, ETag: trimETag(oi.ETag)}, nil
	}
	if !isS3NotFound(err) {
		return ArchiveObject{}, wrapS3(ctx, "stat", err)
	}
	// A HEAD has no body: a missing bucket reads as a missing object.
	switch ok, berr := a.client.BucketExists(ctx, a.cfg.Bucket); {
	case berr != nil:
		return ArchiveObject{}, wrapS3(ctx, "stat", berr)
	case !ok:
		return ArchiveObject{}, &S3Error{Op: "stat", Reason: S3ReasonNoBucket, Detail: "NoSuchBucket"}
	}
	return ArchiveObject{}, ErrNotFound
}

// Put sends f (size bytes) as name, in parts read in place; aborts on
// failure; checks the size with Stat after, removes a short object.
//
// f is read from its start (minio-go reads an io.ReaderAt), size bytes; a
// file shorter than size fails. sent, if not nil, is told of every byte
// sent, as it goes out. A failed Put aborts its multipart upload, even when
// ctx is done. After the Put, Stat must give size: otherwise the object is
// removed and Put fails with ErrArchiveSize.
func (a *S3Archives) Put(ctx context.Context, name string, f *os.File, size int64, sent func(n int64)) error {
	obj, err := a.object(name)
	if err != nil {
		return err
	}
	if size < 0 || size > S3MaxObjectSize {
		return fmt.Errorf("storage: s3 put %s: %d bytes: %w", name, size, ErrTooLarge)
	}
	opts := minio.PutObjectOptions{
		ContentType: "application/octet-stream",
		PartSize:    s3PartSizeFor(size),
		NumThreads:  s3PutThreads,
	}
	if sent != nil {
		opts.Progress = sentFunc(sent)
	}
	// minio-go reads a file sent in one part from its position, not its
	// start (the parts of a bigger one are read in place, by offset): a
	// file read before, or a second Put of the same file, starts again
	// from its first byte.
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("storage: s3 put %s: %w", name, err)
	}
	if _, err := a.put(ctx, a.cfg.Bucket, obj, f, size, opts); err != nil {
		a.abort(ctx, obj)
		return wrapS3(ctx, "put", err)
	}
	got, err := a.Stat(ctx, name)
	if err != nil {
		return err
	}
	if got.Size != size {
		// Never keep a short object: the next copy would take it as sent.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s3CleanupTimeout)
		defer cancel()
		_ = a.client.RemoveObject(rctx, a.cfg.Bucket, obj, minio.RemoveObjectOptions{})
		return fmt.Errorf("storage: s3 put %s: stored %d bytes, sent %d: %w", name, got.Size, size, ErrArchiveSize)
	}
	return nil
}

// sentFunc is minio-go's progress reader: it is given each chunk of the
// body as it is sent.
type sentFunc func(n int64)

func (s sentFunc) Read(b []byte) (int, error) {
	s(int64(len(b)))
	return len(b), nil
}

// abort aborts what a failed Put may have left, with a context of its own.
func (a *S3Archives) abort(ctx context.Context, obj string) {
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s3CleanupTimeout)
	defer cancel()
	_ = a.client.RemoveIncompleteUpload(actx, a.cfg.Bucket, obj)
}

// OpenAt reads name from offset, only while its ETag is etag
// (ErrArchiveChanged otherwise).
//
// The GET carries If-Match: a 412 is ErrArchiveChanged, and so is an answer
// with another ETag (a service that ignores If-Match). From an offset above
// 0, only a 206 whose Content-Range starts at offset is taken: a service
// that ignores Range sends the object from its start, whose bytes would be
// written at the wrong place; it fails as an S3Error (S3ReasonNotS3).
func (a *S3Archives) OpenAt(ctx context.Context, name string, offset int64, etag string) (io.ReadCloser, error) {
	obj, err := a.object(name)
	if err != nil {
		return nil, err
	}
	etag = trimETag(etag)
	if etag == "" || offset < 0 {
		return nil, fmt.Errorf("storage: s3 get %s: an ETag and an offset of 0 or more are needed", name)
	}
	opts := minio.GetObjectOptions{}
	if offset > 0 {
		if err := opts.SetRange(offset, 0); err != nil {
			return nil, err
		}
	}
	if err := opts.SetMatchETag(etag); err != nil {
		return nil, err
	}
	body, oi, header, err := minio.Core{Client: a.client}.GetObject(ctx, a.cfg.Bucket, obj, opts)
	if err != nil {
		if minio.ToErrorResponse(err).Code == "PreconditionFailed" {
			return nil, fmt.Errorf("storage: s3 get %s: %w", name, ErrArchiveChanged)
		}
		return nil, wrapS3(ctx, "get", err)
	}
	if trimETag(oi.ETag) != etag {
		_ = body.Close()
		return nil, fmt.Errorf("storage: s3 get %s: %w", name, ErrArchiveChanged)
	}
	if offset > 0 && !strings.HasPrefix(header.Get("Content-Range"), fmt.Sprintf("bytes %d-", offset)) {
		_ = body.Close()
		return nil, &S3Error{Op: "get", Reason: S3ReasonNotS3, Detail: "the Range was ignored"}
	}
	return body, nil
}

// Remove removes name. A missing object is success. A refusal of the
// provider (AccessDenied, an object lock or retention) is ErrRemoveRefused,
// so the caller can tell it from a service that is down.
func (a *S3Archives) Remove(ctx context.Context, name string) error {
	obj, err := a.object(name)
	if err != nil {
		return err
	}
	err = a.client.RemoveObject(ctx, a.cfg.Bucket, obj, minio.RemoveObjectOptions{})
	code := minio.ToErrorResponse(err).Code
	switch {
	case err == nil, isS3NotFound(err) && code != "NoSuchBucket":
		return nil
	case removeRefused(code):
		return fmt.Errorf("storage: s3 delete %s: %s: %w", name, code, ErrRemoveRefused)
	}
	return wrapS3(ctx, "delete", err)
}

// removeRefused reports whether an S3 error code of a DELETE is the
// provider's refusal to remove, not a service down or keys refused.
func removeRefused(code string) bool {
	switch code {
	case "AccessDenied", "Forbidden", "ObjectLocked", "MethodNotAllowed":
		return true
	}
	return false
}

// AbortUploads aborts the multipart uploads left for name (a Put cut by a
// crash), and only them.
func (a *S3Archives) AbortUploads(ctx context.Context, name string) error {
	obj, err := a.object(name)
	if err != nil {
		return err
	}
	err = a.client.RemoveIncompleteUpload(ctx, a.cfg.Bucket, obj)
	if err == nil || isS3NotFound(err) && minio.ToErrorResponse(err).Code != "NoSuchBucket" {
		return nil
	}
	return wrapS3(ctx, "abort upload", err)
}

func trimETag(etag string) string { return strings.Trim(etag, `"`) }

// S3Identity says which bucket and prefix: never a key.
type S3Identity struct {
	Endpoint string `json:"endpoint"`
	Bucket   string `json:"bucket"`
	Prefix   string `json:"prefix"`
}

// Identity is c's endpoint (scheme and host in lowercase, no final slash),
// bucket and normalized prefix. Two configs with the same identity write
// the same objects.
func (c S3Config) Identity() S3Identity {
	endpoint := strings.TrimRight(strings.TrimSpace(c.Endpoint), "/")
	if u, err := url.Parse(endpoint); err == nil && u.Scheme != "" && u.Host != "" {
		endpoint = strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + strings.TrimRight(u.Path, "/")
	}
	return S3Identity{Endpoint: endpoint, Bucket: c.Bucket, Prefix: NormalizePrefix(c.Prefix)}
}

// PrefixesOverlap reports whether the objects under a and under b may be
// the same: one prefix, normalized, starts the other. An empty prefix
// overlaps every other. Pure.
func PrefixesOverlap(a, b string) bool {
	a, b = NormalizePrefix(a), NormalizePrefix(b)
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}
