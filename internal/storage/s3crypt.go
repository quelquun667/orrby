package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// The encryption of the managed S3 storage (R1 to R5, R10). An S3 built by
// Factory.S3 reads its Crypt at each call: the form of a Put follows the
// state of that moment (WriteMode, R3), and a read classifies the object
// only outside state off. In state off, and for an S3 without Crypt, every
// method does what 1.11.1 did.

// SweepMarkerKey is the one key of the managed storage that is always
// plain, whatever the state, written and read (R1): the orphan sweep's
// marker, whose token is compared byte for byte by this installation and
// by any other Orrby that meets the bucket (a parent prefix, a database put
// back, the target of a storage move). The pass of the encryption never
// sees it (its inventory comes from the database), so a marker sealed in
// one state would be unreadable, or read as a foreign token, in the next.
// No key Orrby makes is the nil UUID (they are version 4).
const SweepMarkerKey = "00000000-0000-0000-0000-000000000000"

// cryptKey reports whether key follows the state of the encryption: every
// key but SweepMarkerKey.
func cryptKey(key string) bool { return key != SweepMarkerKey }

// cryptState is the state this S3 follows: off without a Crypt.
func (s *S3) cryptState() filecrypt.State {
	if s.crypt == nil {
		return filecrypt.StateOff
	}
	return s.crypt.State()
}

// sealing reports whether a Put now writes the encrypted form.
func (s *S3) sealing() bool {
	return filecrypt.WriteMode(s.cryptState()) == filecrypt.WriteEncrypt
}

// maxPlainObjectSize is the largest plain size whose encrypted form fits
// in S3MaxObjectSize (B-B13).
var maxPlainObjectSize = func() int64 {
	lo, hi := int64(0), int64(S3MaxObjectSize)
	for lo < hi {
		mid := lo + (hi-lo+1)/2
		if filecrypt.EncSize(mid) <= S3MaxObjectSize {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}()

// countReader counts the bytes read through it.
type countReader struct {
	r io.Reader
	n int64
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// putSealed is Put in the encrypted form. A file of known size is sealed
// in place (Sealer.ReaderAt: minio-go still sends its parts in parallel),
// and must not change meanwhile: it is checked again after the send, and
// the object deleted if it did (A-F-d). It returns the plain size.
func (s *S3) putSealed(ctx context.Context, key string, r io.Reader, rep SendReporter) (int64, error) {
	name, err := s.name(key)
	if err != nil {
		return 0, err
	}
	sealer, err := filecrypt.NewSealer(s.crypt.Ring())
	if err != nil {
		return 0, err
	}
	r, size := readerSize(r)
	if size > maxPlainObjectSize {
		return 0, fmt.Errorf("storage: s3 put %s: %d bytes: %w", key, size, ErrTooLarge)
	}
	var (
		body   io.Reader
		enc    = int64(-1)
		count  *countReader
		file   *os.File
		before os.FileInfo
	)
	if f, ok := r.(*os.File); ok && size >= 0 {
		if before, err = f.Stat(); err != nil {
			return 0, err
		}
		file = f
		ra := sealer.ReaderAt(f, size)
		enc = ra.Size()
		body = io.NewSectionReader(ra, 0, enc)
	} else if size >= 0 {
		enc = filecrypt.EncSize(size)
		body = sealer.Reader(io.LimitReader(r, size))
	} else {
		count = &countReader{r: r}
		body = sealer.Reader(count)
	}
	info, err := s.send(ctx, name, body, enc, false, rep)
	if err != nil {
		return 0, err
	}
	plain := size
	if count != nil {
		plain = count.n
	}
	if info.Size != filecrypt.EncSize(plain) {
		_ = s.Delete(context.WithoutCancel(ctx), key)
		return 0, fmt.Errorf("storage: s3 put %s: stored %d bytes, sealed %d", key, info.Size, filecrypt.EncSize(plain))
	}
	if file != nil {
		after, err := file.Stat()
		if err != nil || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
			_ = s.Delete(context.WithoutCancel(ctx), key)
			return 0, fmt.Errorf("storage: s3 put %s: the file changed while it was sent", key)
		}
	}
	return plain, nil
}

// putCheckedSealed is PutChecked in the encrypted form: size is the plain
// size; EncSize(size) bytes are sent, each part with its Content-MD5.
func (s *S3) putCheckedSealed(ctx context.Context, key string, r io.Reader, size int64) (int64, error) {
	name, err := s.name(key)
	if err != nil {
		return 0, err
	}
	sealer, err := filecrypt.NewSealer(s.crypt.Ring())
	if err != nil {
		return 0, err
	}
	if size < 0 || size > maxPlainObjectSize {
		return 0, fmt.Errorf("storage: s3 put %s: %d bytes: %w", key, size, ErrTooLarge)
	}
	enc := filecrypt.EncSize(size)
	info, err := s.send(ctx, name, sealer.Reader(io.LimitReader(r, size)), enc, true, nil)
	if err != nil {
		return 0, err
	}
	if info.Size != enc {
		_ = s.Delete(context.WithoutCancel(ctx), key)
		return 0, fmt.Errorf("storage: s3 put %s: stored %d bytes, sealed %d", key, info.Size, enc)
	}
	return size, nil
}

// s3Window is the start of an object, read by one ranged GET, with what
// the answer says of the whole object.
type s3Window struct {
	head    []byte // the first bytes (all of them for a short object)
	size    int64  // the stored size of the whole object
	etag    string
	modTime time.Time
}

// window reads the first n bytes of the object by one GET: its size comes
// from Content-Range (206), or Content-Length when the service ignored the
// range (200: only the window is read before the body is closed, A-F-c). An
// empty object (416, or Content-Range bytes */0) is a window of 0 bytes,
// not an error (A-M1).
func (s *S3) window(ctx context.Context, name string, n int64) (s3Window, error) {
	opts := minio.GetObjectOptions{}
	if err := opts.SetRange(0, n-1); err != nil {
		return s3Window{}, err
	}
	body, oi, h, err := minio.Core{Client: s.client}.GetObject(ctx, s.cfg.Bucket, name, opts)
	if err != nil {
		switch {
		case minio.ToErrorResponse(err).StatusCode == http.StatusRequestedRangeNotSatisfiable:
			return s.emptyWindow(ctx, name)
		case isS3NotFound(err):
			// The HEAD tells a missing key from a missing bucket.
			if _, serr := s.stat(ctx, name); serr != nil {
				return s3Window{}, serr
			}
			return s3Window{}, ErrObjectChanged
		}
		return s3Window{}, s.wrap(ctx, "get", err)
	}
	defer body.Close() //nolint:errcheck // read only
	w := s3Window{size: oi.Size, etag: oi.ETag, modTime: oi.LastModified}
	if cr := h.Get("Content-Range"); cr != "" {
		total, ok := rangeTotal(cr)
		if !ok {
			return s3Window{}, fmt.Errorf("storage: s3 get %s: unreadable Content-Range %q", name, cr)
		}
		w.size = total
	}
	if w.size == 0 {
		return w, nil
	}
	w.head = make([]byte, min(n, w.size))
	if _, err := io.ReadFull(body, w.head); err != nil {
		return s3Window{}, s.wrap(ctx, "get", err)
	}
	return w, nil
}

// emptyWindow answers a 416 on a range from 0: the object is empty. Its
// date and ETag come from a HEAD; a HEAD that sees bytes means the object
// was replaced meanwhile.
func (s *S3) emptyWindow(ctx context.Context, name string) (s3Window, error) {
	oi, err := s.stat(ctx, name)
	if err != nil {
		return s3Window{}, err
	}
	if oi.Size != 0 {
		return s3Window{}, ErrObjectChanged
	}
	return s3Window{etag: oi.ETag, modTime: oi.LastModified}, nil
}

// rangeTotal reads the total of "bytes a-b/total" or "bytes */total".
func rangeTotal(cr string) (int64, bool) {
	_, total, ok := strings.Cut(cr, "/")
	if !ok || !strings.HasPrefix(cr, "bytes ") {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(total), 10, 64)
	return n, err == nil && n >= 0
}

// getRange is one GET of the bytes from to to (included), pinned by etag:
// an object replaced meanwhile answers ErrObjectChanged (V3).
func (s *S3) getRange(ctx context.Context, name, etag string, from, to int64) (io.ReadCloser, error) {
	opts := minio.GetObjectOptions{}
	if err := opts.SetRange(from, to); err != nil {
		return nil, err
	}
	if etag != "" {
		_ = opts.SetMatchETag(etag)
	}
	body, _, _, err := minio.Core{Client: s.client}.GetObject(ctx, s.cfg.Bucket, name, opts)
	if err != nil {
		return nil, s.getErr(ctx, err)
	}
	return body, nil
}

// getErr is wrap for a GET pinned by an ETag: PreconditionFailed is the
// object replaced, not the service down (écart 6).
func (s *S3) getErr(ctx context.Context, err error) error {
	if minio.ToErrorResponse(err).Code == "PreconditionFailed" {
		return fmt.Errorf("storage: s3 get: %w", ErrObjectChanged)
	}
	return s.wrap(ctx, "get", err)
}

// openCrypt is Open outside state off: one GET of the first window gives
// the size, the ETag and the bytes Classify needs; ReadPolicy decides.
// An encrypted object has its header and first chunk checked here, before
// any byte is read.
func (s *S3) openCrypt(ctx context.Context, name string) (Object, error) {
	st := s.cryptState()
	w, err := s.window(ctx, name, filecrypt.FirstWindow)
	if err != nil {
		return nil, err
	}
	ring := s.crypt.Ring()
	class := filecrypt.Plain
	if w.size > 0 {
		class = filecrypt.Classify(w.head, w.size, ring).Class
	}
	policy, err := filecrypt.ReadPolicy(st, class)
	if err != nil {
		return nil, &ObjectError{Name: name, Err: err}
	}
	info := Info{Size: w.size, ModTime: w.modTime}
	if policy == filecrypt.ReadAsIs {
		return &s3Object{ctx: ctx, s: s, name: name, etag: w.etag, info: info, head: w.head}, nil
	}
	size := w.size
	fetch := func(ctx context.Context, off int64) (io.ReadCloser, error) {
		return s.getRange(ctx, name, w.etag, off, size-1)
	}
	r, err := filecrypt.Open(ctx, w.head, w.size, fetch, ring)
	if err != nil {
		return nil, &ObjectError{Name: name, Err: err}
	}
	info.Size = r.Size()
	return &s3SealedObject{Reader: r, info: info, name: name}, nil
}

// ObjectError names the object of the bucket an error of an encrypted
// object is about, so that a log line can say which one is damaged: the
// object's name is an identifier, never the name of a file. Its text is
// the wrapped error's.
type ObjectError struct {
	Name string
	Err  error
}

func (e *ObjectError) Error() string { return e.Err.Error() }
func (e *ObjectError) Unwrap() error { return e.Err }

// s3SealedObject is an encrypted object read in the clear.
type s3SealedObject struct {
	*filecrypt.Reader
	info Info
	name string
}

func (o *s3SealedObject) Info() Info { return o.info }

// Read names the object in the errors of its chunks (a damaged one found
// while it is served).
func (o *s3SealedObject) Read(p []byte) (int, error) {
	n, err := o.Reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		err = &ObjectError{Name: o.name, Err: err}
	}
	return n, err
}

// classify reads the header of the object described by oi (one GET of
// PayloadStart bytes at most, pinned by its ETag).
func (s *S3) classify(ctx context.Context, name string, oi minio.ObjectInfo) (filecrypt.Kind, error) {
	body, err := s.getRange(ctx, name, oi.ETag, 0, min(filecrypt.PayloadStart, oi.Size)-1)
	if err != nil {
		return filecrypt.Kind{}, err
	}
	defer body.Close() //nolint:errcheck // read only
	head, err := io.ReadAll(io.LimitReader(body, filecrypt.PayloadStart))
	if err != nil {
		return filecrypt.Kind{}, s.wrap(ctx, "get", err)
	}
	return filecrypt.Classify(head, oi.Size, s.crypt.Ring()), nil
}

// statSize is the size Stat gives for the object described by oi in state
// st: the stored size in off; PlainSize in on; in a mixed state the class
// of the object decides (an empty object needs no GET: plain, A-M1).
func (s *S3) statSize(ctx context.Context, st filecrypt.State, name string, oi minio.ObjectInfo) (int64, error) {
	switch st {
	case filecrypt.StateOff:
		return oi.Size, nil
	case filecrypt.StateOn:
		p, err := filecrypt.PlainSize(oi.Size)
		if err != nil {
			return 0, filecrypt.ErrDamaged
		}
		return p, nil
	}
	if oi.Size == 0 {
		return 0, nil
	}
	k, err := s.classify(ctx, name, oi)
	if err != nil {
		return 0, err
	}
	policy, err := filecrypt.ReadPolicy(st, k.Class)
	if err != nil {
		return 0, err
	}
	if policy == filecrypt.ReadDecrypt {
		return filecrypt.PlainSize(oi.Size)
	}
	return oi.Size, nil
}

// listedSize is the size List gives for an object of raw bytes: raw in
// off; PlainSize in on, -1 for a size no plain size gives; -1 in a mixed
// state, where only a GET would tell (écart 7).
func (s *S3) listedSize(raw int64) int64 {
	switch s.cryptState() {
	case filecrypt.StateOff:
		return raw
	case filecrypt.StateOn:
		if p, err := filecrypt.PlainSize(raw); err == nil {
			return p
		}
	}
	return -1
}

// copyForm says whether a copy keeps the source's bytes as they are, and
// the source's plain size. In state on every object is ours: bytes as they
// are. In a mixed state the destination always takes the form of
// WriteMode (B-B1): a source already in that form keeps its bytes, another
// one is read and put again (asIs false); a source that cannot be read
// (unknown key, locked, damaged) is refused.
func (s *S3) copyForm(ctx context.Context, st filecrypt.State, name string, oi minio.ObjectInfo) (asIs bool, plain int64, err error) {
	if st == filecrypt.StateOn {
		p, err := filecrypt.PlainSize(oi.Size)
		if err != nil {
			return false, 0, filecrypt.ErrDamaged
		}
		return true, p, nil
	}
	class := filecrypt.Plain
	if oi.Size > 0 {
		k, err := s.classify(ctx, name, oi)
		if err != nil {
			return false, 0, err
		}
		class = k.Class
	}
	if _, err := filecrypt.ReadPolicy(st, class); err != nil {
		return false, 0, err
	}
	sealed := class == filecrypt.Ours
	if sealed != s.sealing() {
		return false, 0, nil
	}
	if sealed {
		p, err := filecrypt.PlainSize(oi.Size)
		return err == nil, p, err
	}
	return true, oi.Size, nil
}

// copyChanged is the answer to a copy refused on the source's ETag: the
// source was replaced (ErrObjectChanged) if it is still there, gone
// (ErrNotFound) otherwise.
func (s *S3) copyChanged(ctx context.Context, srcName string) error {
	_, err := s.stat(ctx, srcName)
	if err == nil {
		return ErrObjectChanged
	}
	return err
}
