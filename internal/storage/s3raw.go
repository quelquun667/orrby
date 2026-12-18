package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/minio/minio-go/v7"
)

// tempMark names the temporaries of the pass: <prefix>.orrby-crypt-<key>.
// Not a key (ValidKey): List, AbortStale and the sweep never see them.
const tempMark = ".orrby-crypt-"

var _ RawProvider = (*S3)(nil)

// RawObjects is the view of the objects as stored, for the pass of the
// encryption only (B-B3, V1, V4).
func (s *S3) RawObjects() RawObjects { return s3Raw{s} }

type s3Raw struct{ s *S3 }

func (r s3Raw) tempName(key string) (string, error) {
	if !ValidKey(key) {
		return "", ErrInvalidKey
	}
	return r.s.cfg.Prefix + tempMark + key, nil
}

// get is one GET of a whole object, without condition.
func (r s3Raw) get(ctx context.Context, name string, opts minio.GetObjectOptions) (RawObject, error) {
	body, oi, _, err := minio.Core{Client: r.s.client}.GetObject(ctx, r.s.cfg.Bucket, name, opts)
	if err != nil {
		if isS3NotFound(err) {
			if _, serr := r.s.stat(ctx, name); serr != nil {
				return RawObject{}, serr
			}
			return RawObject{}, ErrObjectChanged
		}
		return RawObject{}, r.s.getErr(ctx, err)
	}
	return RawObject{Body: body, Size: oi.Size, ETag: oi.ETag, VersionID: oi.VersionID}, nil
}

// GetRaw is the whole object as stored, with its ETag and VersionID.
func (r s3Raw) GetRaw(ctx context.Context, key string) (RawObject, error) {
	name, err := r.s.name(key)
	if err != nil {
		return RawObject{}, err
	}
	return r.get(ctx, name, minio.GetObjectOptions{})
}

// PutTemp writes the temporary of key, as is (never sealed again), and
// returns its VersionID ("" without versioning). A failure of rd comes
// back wrapped by %w, not as a failure of the service: a damaged block of
// the original read on the way is ErrDamaged, never ErrUnavailable.
func (r s3Raw) PutTemp(ctx context.Context, key string, rd io.Reader, size int64) (string, error) {
	name, err := r.tempName(key)
	if err != nil {
		return "", err
	}
	if size > S3MaxObjectSize {
		return "", fmt.Errorf("storage: s3 put temporary of %s: %d bytes: %w", key, size, ErrTooLarge)
	}
	src := &firstErrReader{r: rd}
	info, err := r.s.send(ctx, name, src, size, false, nil)
	if err != nil {
		if src.err != nil {
			return "", fmt.Errorf("storage: s3 put temporary of %s: %w", key, src.err)
		}
		return "", err
	}
	if size >= 0 && info.Size != size {
		// Its version, else (no right to delete a version) the object.
		if r.DeleteTemp(context.WithoutCancel(ctx), key, info.VersionID) != nil && info.VersionID != "" {
			_ = r.DeleteTemp(context.WithoutCancel(ctx), key, "")
		}
		return "", fmt.Errorf("storage: s3 put temporary of %s: stored %d bytes, sent %d", key, info.Size, size)
	}
	return info.VersionID, nil
}

// firstErrReader keeps the first error of the reader it wraps, io.EOF
// aside. minio-go reads it from one goroutine, and send returns after the
// last read.
type firstErrReader struct {
	r   io.Reader
	err error
}

func (f *firstErrReader) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && f.err == nil {
		f.err = err
	}
	return n, err
}

// OpenTemp reads the temporary of key whole, with its size and the ETag
// of the version read.
func (r s3Raw) OpenTemp(ctx context.Context, key string) (io.ReadCloser, int64, string, error) {
	name, err := r.tempName(key)
	if err != nil {
		return nil, 0, "", err
	}
	o, err := r.get(ctx, name, minio.GetObjectOptions{})
	if err != nil {
		return nil, 0, "", err
	}
	return o.Body, o.Size, o.ETag, nil
}

// errNoIfMatch refuses a promotion that is not pinned on the ETag of the
// temporary as it was checked.
var errNoIfMatch = errors.New("storage: promote a temporary: no ETag given")

// PromoteTemp copies the temporary of key onto key inside the service:
// CopyObject up to 5 GiB, ComposeObject above, the bytes read and put
// again when the service answers NotImplemented. The source is pinned by
// ifMatch, the ETag OpenTemp read when the pass checked the temporary
// ("" is refused, never replaced by the ETag of a HEAD: a temporary
// rewritten after its check is never promoted); the destination has no
// condition (V4 point 8). The key is checked after: its
// size must be the temporary's. A failed promotion never deletes the key:
// the original stays (R4).
func (r s3Raw) PromoteTemp(ctx context.Context, key, ifMatch string) (int64, error) {
	tmp, err := r.tempName(key)
	if err != nil {
		return 0, err
	}
	name, _ := r.s.name(key)
	src, err := r.s.stat(ctx, tmp)
	if err != nil {
		return 0, err
	}
	ifMatch = strings.Trim(ifMatch, `"`)
	if ifMatch == "" {
		return 0, errNoIfMatch
	}
	if ifMatch != src.ETag {
		return 0, ErrObjectChanged
	}
	r.s.markSending(name, 1)
	defer r.s.markSending(name, -1)
	method := CopyPlan(src.Size, !r.s.noServerCopy.Load())
	err = r.promote(ctx, method, tmp, name, ifMatch, src.Size)
	if err != nil && method != CopyStream && isS3NotImplemented(err) {
		if r.s.noServerCopy.CompareAndSwap(false, true) {
			slog.Warn("the S3 service cannot copy objects by itself: copies now read and write every byte",
				"code", minio.ToErrorResponse(err).Code)
		}
		err = r.promote(ctx, CopyStream, tmp, name, ifMatch, src.Size)
	}
	if err != nil {
		return 0, err
	}
	got, err := r.s.stat(ctx, name)
	if err != nil {
		return 0, err
	}
	if got.Size != src.Size {
		return 0, fmt.Errorf("storage: s3 promote %s: %d bytes on the key, %d in the temporary", key, got.Size, src.Size)
	}
	return got.Size, nil
}

// promote is one try of PromoteTemp by method.
func (r s3Raw) promote(ctx context.Context, method CopyMethod, tmp, name, ifMatch string, size int64) error {
	if method == CopyStream {
		opts := minio.GetObjectOptions{}
		_ = opts.SetMatchETag(ifMatch)
		o, err := r.get(ctx, tmp, opts)
		if err != nil {
			return err
		}
		defer o.Body.Close() //nolint:errcheck // read only
		_, err = r.s.send(ctx, name, o.Body, size, false, nil)
		return err
	}
	dopts := minio.CopyDestOptions{Bucket: r.s.cfg.Bucket, Object: name}
	sopts := minio.CopySrcOptions{Bucket: r.s.cfg.Bucket, Object: tmp, MatchETag: ifMatch}
	var err error
	if method == CopyServer {
		_, err = r.s.client.CopyObject(ctx, dopts, sopts)
	} else {
		_, err = r.s.client.ComposeObject(ctx, dopts, sopts)
	}
	if err == nil {
		return nil
	}
	r.s.abortPut(ctx, name)
	if minio.ToErrorResponse(err).Code == "PreconditionFailed" {
		return ErrObjectChanged
	}
	if isS3NotImplemented(err) {
		return err
	}
	return r.s.wrap(ctx, "copy", err)
}

// DeleteTemp deletes the temporary of key: its version versionID, or the
// object itself for "". A temporary already gone is success.
func (r s3Raw) DeleteTemp(ctx context.Context, key, versionID string) error {
	name, err := r.tempName(key)
	if err != nil {
		return err
	}
	return r.remove(ctx, name, versionID)
}

func (r s3Raw) remove(ctx context.Context, name, versionID string) error {
	err := r.s.client.RemoveObject(ctx, r.s.cfg.Bucket, name, minio.RemoveObjectOptions{VersionID: versionID})
	if err == nil || isS3NotFound(err) && minio.ToErrorResponse(err).Code != "NoSuchBucket" {
		return nil
	}
	return r.s.wrap(ctx, "delete", err)
}

// errCurrentVersion refuses to delete the version a key reads now.
var errCurrentVersion = errors.New("storage: refused to delete the current version of an object")

// DeleteVersion deletes the version versionID of key for good (the one a
// promotion replaced, V1). It refuses "" (that would delete the object
// itself) and the version the key reads now: only a replaced version goes.
func (r s3Raw) DeleteVersion(ctx context.Context, key, versionID string) error {
	name, err := r.s.name(key)
	if err != nil {
		return err
	}
	if versionID == "" {
		return errors.New("storage: delete a version: no version given")
	}
	cur, err := r.s.stat(ctx, name)
	if err != nil {
		return err
	}
	if cur.VersionID == versionID {
		return errCurrentVersion
	}
	return r.remove(ctx, name, versionID)
}

// ListTemps lists the temporaries under the prefix: every version of them
// in a bucket with versioning (delete markers aside), so that none stays.
func (r s3Raw) ListTemps(ctx context.Context) ([]TempObject, error) {
	v, err := r.s.client.GetBucketVersioning(ctx, r.s.cfg.Bucket)
	return r.listTemps(ctx, err == nil && (v.Enabled() || v.Suspended()))
}

// ListCurrentTemps lists the temporaries a key reads now, with no version:
// in a bucket where a version cannot be deleted, the cleanup removes those
// (a delete marker each) and leaves the versions it could not delete,
// instead of trying them again at every cleanup.
func (r s3Raw) ListCurrentTemps(ctx context.Context) ([]TempObject, error) {
	out, err := r.listTemps(ctx, false)
	for i := range out {
		out[i].VersionID = ""
	}
	return out, err
}

func (r s3Raw) listTemps(ctx context.Context, versioned bool) ([]TempObject, error) {
	prefix := r.s.cfg.Prefix + tempMark
	lctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var out []TempObject
	for obj := range r.s.client.ListObjects(lctx, r.s.cfg.Bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true, WithVersions: versioned}) {
		if obj.Err != nil {
			return nil, r.s.wrap(ctx, "list", obj.Err)
		}
		key, ok := strings.CutPrefix(obj.Key, prefix)
		if !ok || obj.IsDeleteMarker || !ValidKey(key) {
			continue
		}
		out = append(out, TempObject{Key: key, VersionID: obj.VersionID})
	}
	return out, ctx.Err()
}

// AbortTemps aborts the unfinished multipart uploads of temporaries, but
// those a Put of this process is sending.
func (r s3Raw) AbortTemps(ctx context.Context) error {
	prefix := r.s.cfg.Prefix + tempMark
	var firstErr error
	for up := range r.s.client.ListIncompleteUploads(ctx, r.s.cfg.Bucket, "", true) {
		if up.Err != nil {
			return r.s.wrap(ctx, "list uploads", up.Err)
		}
		if !strings.HasPrefix(up.Key, prefix) || r.s.isSending(up.Key) {
			continue
		}
		if err := r.s.client.RemoveIncompleteUpload(ctx, r.s.cfg.Bucket, up.Key); err != nil && firstErr == nil {
			firstErr = r.s.wrap(ctx, "abort upload", err)
		}
	}
	return firstErr
}

// BucketGuards is S3.BucketGuards: the pass reads it at the start of each
// round and gives it to filecrypt.VersionAction for each object.
func (r s3Raw) BucketGuards(ctx context.Context) BucketGuards { return r.s.BucketGuards(ctx) }

// Probe says whether the bucket answers (B-B4).
func (r s3Raw) Probe(ctx context.Context) error {
	ok, err := r.s.client.BucketExists(ctx, r.s.cfg.Bucket)
	switch {
	case err != nil:
		return r.s.wrap(ctx, "probe", err)
	case !ok:
		return &S3Error{Op: "probe", Reason: S3ReasonNoBucket, Detail: "NoSuchBucket"}
	}
	return nil
}
