package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/netguard"
	"github.com/quelquun667/orrby/internal/secrets"
)

// S3 stores objects in an S3 bucket, at <prefix><key>. A Put sends the
// object whole or not at all (a multipart upload that fails is aborted).
// Errors that come from the network or the service wrap ErrUnavailable (see
// S3Error); a missing object is ErrNotFound.
//
// The connections go only to the endpoint's addresses that netguard allows,
// checked on each connection, never through a proxy of the environment, and
// a redirect is never followed (minio-go answers it as an error).
type S3 struct {
	cfg    S3Config
	client *minio.Client
	// put is client.PutObject; tests replace it.
	put func(ctx context.Context, bucket, name string, r io.Reader, size int64,
		opts minio.PutObjectOptions) (minio.UploadInfo, error)
	// sending counts the Puts running per object name, shared by every S3
	// on the same endpoint and bucket (see sendingFor): AbortStale never
	// aborts their multipart uploads, whatever their start date says.
	sending *sendTable
	// noServerCopy is set once the service answered a copy with
	// NotImplemented: later copies read and put the bytes (CopyStream)
	// without asking again, and the logs say it once.
	noServerCopy atomic.Bool
	// crypt is the encryption of the managed storage (Factory.S3); nil
	// for every other S3, which never encrypts (R1).
	crypt *Crypt
}

var _ Storage = (*S3)(nil)

// Tuning of the S3 client.
const (
	// s3PartSize is the smallest multipart part (minio-go's smallest):
	// files above it are sent in parts, up to s3MaxParts of them, so a file
	// over 156.25 GiB gets bigger parts (s3PartSizeFor). A stream of unknown
	// size is sent in parts of this size, so it stops at 156.25 GiB.
	s3PartSize = 16 << 20
	// s3MaxParts is S3's limit on the parts of a multipart upload.
	s3MaxParts = 10_000
	// S3MaxObjectSize is S3's largest object, 5 TiB: a bigger Put fails with
	// ErrTooLarge.
	S3MaxObjectSize = 5 << 40
	// s3PutThreads parts are sent at once; each holds a part in memory.
	s3PutThreads = 2
	// s3Retries is how often minio-go tries a request again after a network
	// error or a 5xx: enough for a blip, short enough that a service that is
	// down answers 503 in seconds.
	s3Retries = 4
	// s3CleanupTimeout bounds the abort of a failed Put, which runs even when
	// the request that started it is gone.
	s3CleanupTimeout = time.Minute
)

// NewS3 returns the S3 storage for cfg. It does not contact the service, so
// a service that is down does not stop Orrby from starting: the requests
// that need it fail with ErrUnavailable until it is back. It fails only for
// a config that Validate refuses.
func NewS3(cfg S3Config) (*S3, error) {
	if fields := cfg.Validate(); len(fields) > 0 {
		return nil, fmt.Errorf("storage: invalid S3 config: %v", fields)
	}
	client, err := newS3Client(cfg, nil, s3Retries)
	if err != nil {
		return nil, err
	}
	return &S3{cfg: cfg, client: client, put: client.PutObject, sending: sendingFor(cfg)}, nil
}

// ErrTooLarge is a Put bigger than the storage can hold (S3MaxObjectSize for
// S3). The API answers 413.
var ErrTooLarge = errors.New("storage: object too large")

// s3PartSizeFor is the part size for an object of size bytes: 16 MiB, or
// size / 10,000 rounded up to the next MiB when that is bigger, so the
// object fits in S3's 10,000 parts. size -1 (unknown) is 16 MiB.
func s3PartSizeFor(size int64) uint64 {
	const mib = 1 << 20
	need := (size + s3MaxParts - 1) / s3MaxParts
	need = (need + mib - 1) / mib * mib
	return uint64(max(s3PartSize, need)) //nolint:gosec // positive
}

// sendTable counts the Puts running per object name.
type sendTable struct {
	mu sync.Mutex
	n  map[string]int
}

// sendTables holds one sendTable per endpoint and bucket, for the life of
// the process: the S3 that Holder.Set puts in place (keys entered again)
// sees the Puts still running on the one it replaced, so its AbortStale
// spares them. Two Orrby instances on the same bucket and prefix are not
// supported: each only knows its own Puts, and only the age threshold
// (StaleUploadAge) keeps it from aborting the other's.
var sendTables = struct {
	mu sync.Mutex
	m  map[string]*sendTable
}{m: map[string]*sendTable{}}

// sendingFor returns the table shared by every S3 on cfg's endpoint and
// bucket (object names hold the prefix).
func sendingFor(cfg S3Config) *sendTable {
	key := strings.ToLower(cfg.Endpoint)
	if u, err := url.Parse(cfg.Endpoint); err == nil {
		key = strings.ToLower(u.Scheme + "://" + u.Host)
	}
	key += "\x00" + cfg.Bucket
	sendTables.mu.Lock()
	defer sendTables.mu.Unlock()
	t := sendTables.m[key]
	if t == nil {
		t = &sendTable{n: map[string]int{}}
		sendTables.m[key] = t
	}
	return t
}

// s3Keys hands the keys to minio-go at each signature and keeps no copy of
// its own: Reveal is called at the last moment.
type s3Keys struct{ access, secret secrets.Value }

func (k s3Keys) Retrieve() (credentials.Value, error) {
	return credentials.Value{
		AccessKeyID: k.access.Reveal(), SecretAccessKey: k.secret.Reveal(), SignerType: credentials.SignatureV4,
	}, nil
}

func (k s3Keys) RetrieveWithCredContext(*credentials.CredContext) (credentials.Value, error) {
	return k.Retrieve()
}

// IsExpired is always true, so minio-go asks again for every request
// instead of caching the keys.
func (k s3Keys) IsExpired() bool { return true }

// newS3Client builds the minio-go client (it does not contact the service).
// rt nil is the default transport. minio-go's debug trace (TraceOn) is never
// turned on: it would log the requests' headers.
func newS3Client(cfg S3Config, rt http.RoundTripper, retries int) (*minio.Client, error) {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("storage: S3 endpoint: %w", err)
	}
	secure := u.Scheme == "https"
	if rt == nil {
		rt = s3Transport(secure)
	}
	lookup := minio.BucketLookupDNS
	if cfg.PathStyle {
		lookup = minio.BucketLookupPath
	}
	client, err := minio.New(u.Host, &minio.Options{
		Creds:        credentials.New(s3Keys{access: cfg.AccessKey, secret: cfg.SecretKey}),
		Secure:       secure,
		Transport:    rt,
		Region:       s3Region(cfg), // set, so minio-go never asks for the bucket's location
		BucketLookup: lookup,
		MaxRetries:   retries,
	})
	if err != nil {
		return nil, fmt.Errorf("storage: S3 client: %w", err)
	}
	client.SetAppInfo("orrby", "")
	return client, nil
}

func s3Region(cfg S3Config) string {
	if cfg.Region == "" {
		return "us-east-1"
	}
	return cfg.Region
}

// s3Transport is minio-go's transport with bounded waits: a service that
// does not answer fails the request instead of holding it forever.
func s3Transport(secure bool) *http.Transport { return s3TransportWith(secure, netguard.Control) }

// s3TransportWith is s3Transport checking the address of every connection
// with control (netguard.Control; tests pass their own). It ignores the
// proxy of the environment (HTTP_PROXY...), which would fetch any address
// for us, past the check.
func s3TransportWith(secure bool, control func(network, address string, c syscall.RawConn) error) *http.Transport {
	t, err := minio.DefaultTransport(secure)
	if err != nil {
		t = http.DefaultTransport.(*http.Transport).Clone() //nolint:forcetypeassert // the standard library's
	}
	t.Proxy = nil
	t.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: control}).DialContext
	t.TLSHandshakeTimeout = 10 * time.Second
	// Counted from the end of the request: a part is answered once received.
	t.ResponseHeaderTimeout = time.Minute
	return t
}

func (s *S3) name(key string) (string, error) {
	if !ValidKey(key) {
		return "", ErrInvalidKey
	}
	return s.cfg.Prefix + key, nil
}

// MaxObjectSize is the largest object S3 stores (S3MaxObjectSize): a caller
// can refuse a bigger file before it has it all. Outside state off it is
// the largest plain size whose encrypted form fits (B-B13).
func (s *S3) MaxObjectSize() int64 {
	if s.cryptState() == filecrypt.StateOff {
		return S3MaxObjectSize
	}
	return maxPlainObjectSize
}

// Put sends r under key. The size is known for a file (a finished upload,
// from Holder.Adopt): minio-go then sends it in parts read in place. A Put
// that fails is aborted (minio-go aborts its multipart upload, and Put asks
// again, even when ctx is done), so nothing is left half sent; parts left by
// a crash are aborted by AbortStale.
func (s *S3) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	rep, _ := r.(SendReporter)
	if s.sealing() && cryptKey(key) {
		return s.putSealed(ctx, key, r, rep)
	}
	r, size := readerSize(r)
	return s.putObject(ctx, key, r, size, false, rep)
}

// putObject is the body of Put and PutChecked: size -1 is unknown; md5
// asks minio-go for the Content-MD5 of each part (the move of the storage
// only: with it, a file loses the parallel send by ReadAt). It goes through
// the field s.put, which the tests replace.
func (s *S3) putObject(ctx context.Context, key string, r io.Reader, size int64, md5 bool, rep SendReporter) (int64, error) {
	name, err := s.name(key)
	if err != nil {
		return 0, err
	}
	if size > S3MaxObjectSize {
		return 0, fmt.Errorf("storage: s3 put %s: %d bytes: %w", key, size, ErrTooLarge)
	}
	info, err := s.send(ctx, name, r, size, md5, rep)
	if err != nil {
		return 0, err
	}
	if size >= 0 && info.Size != size {
		// Cannot happen with a correct service; never keep a short object.
		_ = s.Delete(context.WithoutCancel(ctx), key)
		return 0, fmt.Errorf("storage: s3 put %s: stored %d bytes, sent %d", key, info.Size, size)
	}
	return info.Size, nil
}

// send puts r under the object name, size bytes (-1: unknown), marked as
// sending meanwhile; a send that fails is aborted.
func (s *S3) send(ctx context.Context, name string, r io.Reader, size int64, md5 bool, rep SendReporter) (minio.UploadInfo, error) {
	s.markSending(name, 1)
	defer s.markSending(name, -1)
	opts := minio.PutObjectOptions{
		ContentType:    "application/octet-stream",
		PartSize:       s3PartSizeFor(size),
		NumThreads:     s3PutThreads,
		SendContentMd5: md5,
	}
	if rep != nil {
		opts.Progress = sentHook{rep}
	}
	info, err := s.put(ctx, s.cfg.Bucket, name, r, size, opts)
	if err != nil {
		s.abortPut(ctx, name)
		return info, s.wrap(ctx, "put", err)
	}
	return info, nil
}

// Copy copies the object srcKey to dstKey, a key that must not exist,
// inside the service (CopyPlan): one CopyObject up to 5 GiB, a multipart
// copy in parts (ComposeObject) above. The source is pinned by its ETag, so
// a copy never mixes two versions. A service that answers NotImplemented
// gets the bytes read and put back (CopyStream), now and for every later
// copy of this S3. A copy that fails leaves nothing: its multipart upload
// is aborted and an object the service finished after Orrby gave up is
// deleted.
func (s *S3) Copy(ctx context.Context, srcKey, dstKey string) (int64, error) {
	srcName, err := s.name(srcKey)
	if err != nil {
		return 0, err
	}
	dstName, err := s.name(dstKey)
	if err != nil {
		return 0, err
	}
	if srcKey == dstKey {
		return 0, fmt.Errorf("storage: s3 copy %s: %w", dstKey, fs.ErrExist)
	}
	src, err := s.stat(ctx, srcName)
	if err != nil {
		return 0, err
	}
	if err := s.absent(ctx, dstName); err != nil {
		return 0, err
	}
	size := src.Size
	if st := s.cryptState(); st != filecrypt.StateOff {
		asIs, plain, err := s.copyForm(ctx, st, srcName, src)
		if err != nil {
			return 0, err
		}
		if !asIs {
			return streamCopy(ctx, s, srcKey, dstKey)
		}
		size = plain
	}
	// The plan is made on the stored size: S3's limits are on it.
	method := CopyPlan(src.Size, !s.noServerCopy.Load())
	if method == CopyStream {
		return streamCopy(ctx, s, srcKey, dstKey)
	}
	s.markSending(dstName, 1)
	defer s.markSending(dstName, -1)
	dopts := minio.CopyDestOptions{Bucket: s.cfg.Bucket, Object: dstName}
	sopts := minio.CopySrcOptions{Bucket: s.cfg.Bucket, Object: srcName, MatchETag: src.ETag}
	if method == CopyServer {
		_, err = s.client.CopyObject(ctx, dopts, sopts)
	} else {
		_, err = s.client.ComposeObject(ctx, dopts, sopts)
	}
	if err == nil {
		return size, nil
	}
	s.abortPut(ctx, dstName)
	if isS3NotImplemented(err) {
		if s.noServerCopy.CompareAndSwap(false, true) {
			slog.Warn("the S3 service cannot copy objects by itself: copies now read and write every byte",
				"code", minio.ToErrorResponse(err).Code)
		}
		return streamCopy(ctx, s, srcKey, dstKey)
	}
	// A copy the service finished after the request gave up must not stay.
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s3CleanupTimeout)
	defer cancel()
	_ = s.client.RemoveObject(dctx, s.cfg.Bucket, dstName, minio.RemoveObjectOptions{})
	if minio.ToErrorResponse(err).Code == "PreconditionFailed" {
		// The object at srcKey is no longer the one planned: replaced, or gone.
		return 0, s.copyChanged(ctx, srcName)
	}
	return 0, s.wrap(ctx, "copy", err)
}

// absent checks that nothing is stored at name: fs.ErrExist if something
// is. A missing bucket is left to the copy, which then fails with it.
func (s *S3) absent(ctx context.Context, name string) error {
	_, err := s.client.StatObject(ctx, s.cfg.Bucket, name, minio.StatObjectOptions{})
	switch {
	case err == nil:
		return fmt.Errorf("storage: s3 copy %s: %w", strings.TrimPrefix(name, s.cfg.Prefix), fs.ErrExist)
	case isS3NotFound(err):
		return nil
	}
	return s.wrap(ctx, "stat", err)
}

// SendReporter is a reader passed to Put that wants to know of every byte
// sent to S3, as it goes out, not only when a part of it is read (a part is
// 16 MiB or more): a caller that cancels a transfer making no progress sees
// a slow but working S3 progress.
type SendReporter interface {
	Sent(n int)
}

// sentHook is minio-go's progress reader: it is given each chunk of the
// body as it is sent.
type sentHook struct{ r SendReporter }

func (h sentHook) Read(b []byte) (int, error) {
	h.r.Sent(len(b))
	return len(b), nil
}

// readerSize returns how many bytes r yields when it is a regular file, -1
// otherwise (or its Len, for an in-memory reader). A file read from its middle is hidden behind a plain reader:
// minio-go reads an io.ReaderAt from offset 0.
func readerSize(r io.Reader) (io.Reader, int64) {
	if l, ok := r.(interface{ Len() int }); ok {
		return r, int64(l.Len())
	}
	f, ok := r.(*os.File)
	if !ok {
		return r, -1
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return r, -1
	}
	pos, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return struct{ io.Reader }{r}, -1
	}
	if pos != 0 {
		return struct{ io.Reader }{r}, st.Size() - pos
	}
	return r, st.Size()
}

func (s *S3) markSending(name string, d int) {
	t := s.sending
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.n[name] += d; t.n[name] <= 0 {
		delete(t.n, name)
	}
}

func (s *S3) isSending(name string) bool {
	t := s.sending
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.n[name] > 0
}

// abortPut aborts what a failed Put may have left: minio-go already tried
// once, but this second try, with a context of its own, also covers a Put
// whose context was cancelled.
func (s *S3) abortPut(ctx context.Context, name string) {
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s3CleanupTimeout)
	defer cancel()
	_ = s.client.RemoveIncompleteUpload(actx, s.cfg.Bucket, name)
}

// Open returns the object. It asks for its size and ETag now (ErrNotFound if
// there is none); bytes are fetched as they are read, from where the last
// Seek put the object, so http.ServeContent answers a Range request with a
// ranged GET. Every GET must match the ETag: an object replaced meanwhile
// fails the read instead of mixing two versions.
func (s *S3) Open(ctx context.Context, key string) (Object, error) {
	name, err := s.name(key)
	if err != nil {
		return nil, err
	}
	if s.cryptState() != filecrypt.StateOff && cryptKey(key) {
		return s.openCrypt(ctx, name)
	}
	oi, err := s.stat(ctx, name)
	if err != nil {
		return nil, err
	}
	return &s3Object{ctx: ctx, s: s, name: name, etag: oi.ETag, info: Info{Size: oi.Size, ModTime: oi.LastModified}}, nil
}

// Stat describes the object.
func (s *S3) Stat(ctx context.Context, key string) (Info, error) {
	name, err := s.name(key)
	if err != nil {
		return Info{}, err
	}
	oi, err := s.stat(ctx, name)
	if err != nil {
		return Info{}, err
	}
	st := s.cryptState()
	if !cryptKey(key) {
		st = filecrypt.StateOff
	}
	size, err := s.statSize(ctx, st, name, oi)
	if err != nil {
		return Info{}, err
	}
	return Info{Size: size, ModTime: oi.LastModified}, nil
}

// stat is a HEAD on the object. A HEAD answer has no body, so a missing
// bucket also reads as a missing key: the bucket is checked before saying
// ErrNotFound, so a deleted bucket is "unavailable", not "file gone".
func (s *S3) stat(ctx context.Context, name string) (minio.ObjectInfo, error) {
	oi, err := s.client.StatObject(ctx, s.cfg.Bucket, name, minio.StatObjectOptions{})
	if err == nil {
		return oi, nil
	}
	if !isS3NotFound(err) {
		return oi, s.wrap(ctx, "stat", err)
	}
	ok, berr := s.client.BucketExists(ctx, s.cfg.Bucket)
	switch {
	case berr != nil:
		return oi, s.wrap(ctx, "stat", berr)
	case !ok:
		return oi, &S3Error{Op: "stat", Reason: S3ReasonNoBucket, Detail: "NoSuchBucket"}
	}
	return oi, ErrNotFound
}

// Delete removes the object. S3 answers success for a missing key; a
// NoSuchKey from a service that says it anyway is success too, so an object
// already gone never blocks emptying the trash. A missing bucket is an error.
func (s *S3) Delete(ctx context.Context, key string) error {
	name, err := s.name(key)
	if err != nil {
		return err
	}
	err = s.client.RemoveObject(ctx, s.cfg.Bucket, name, minio.RemoveObjectOptions{})
	if err == nil || isS3NotFound(err) && minio.ToErrorResponse(err).Code != "NoSuchBucket" {
		return nil
	}
	return s.wrap(ctx, "delete", err)
}

// StaleUploadAge is the age past which a multipart upload that no Put of
// this process is sending counts as abandoned: the largest of 24 hours, the
// longest a finish may take (finishCap, the caller's), and 7 days. Callers
// pass it to AbortStale. It is long on purpose: the start date comes from
// the service's clock, and AbortStale cannot see the Puts of another process
// (two Orrby instances on the same bucket and prefix are not supported) nor
// tell ours from another application's upload named like a key under an
// empty prefix.
func StaleUploadAge(finishCap time.Duration) time.Duration {
	return max(24*time.Hour, finishCap, 7*24*time.Hour)
}

// AbortStale aborts the multipart uploads under the prefix that started more
// than olderThan ago, by the service's clock, and that no Put of this
// process is sending, on this S3 or one it replaced (see sendTables): the
// parts that a crash, or a service down during the abort, left behind (S3
// keeps and bills them, and does not list them as objects). It returns how
// many it aborted. olderThan should be StaleUploadAge.
func (s *S3) AbortStale(ctx context.Context, olderThan time.Duration) (int, error) {
	n := 0
	var firstErr error
	// MinIO lists multipart uploads only for no prefix or a whole object
	// name: list them all and keep ours, <prefix><key>, never another
	// application's in a shared bucket.
	for up := range s.client.ListIncompleteUploads(ctx, s.cfg.Bucket, "", true) {
		if up.Err != nil {
			return n, s.wrap(ctx, "list uploads", up.Err)
		}
		key, ours := strings.CutPrefix(up.Key, s.cfg.Prefix)
		if !ours || !ValidKey(key) || !staleUpload(up.Initiated, time.Now(), olderThan, s.isSending(up.Key)) {
			continue
		}
		if err := s.client.RemoveIncompleteUpload(ctx, s.cfg.Bucket, up.Key); err != nil {
			if firstErr == nil {
				firstErr = s.wrap(ctx, "abort upload", err)
			}
			continue
		}
		n++
	}
	return n, firstErr
}

// staleUpload decides whether a multipart upload is abandoned. Its start
// date comes from the service's clock, which may be off: a Put of this
// process is never stale, however old its date looks.
func staleUpload(initiated, now time.Time, olderThan time.Duration, sending bool) bool {
	return !sending && now.Sub(initiated) > olderThan
}

// s3Object reads an object by ranged GETs, one per position: Seek only
// moves the position, the next Read asks from there to the end.
type s3Object struct {
	ctx  context.Context //nolint:containedctx // the request that opened it; Read has no context of its own
	s    *S3
	name string
	etag string
	info Info
	off  int64
	body io.ReadCloser
	// head is the object's first bytes, read by Open outside state off:
	// served from memory, the GETs start after them.
	head []byte
}

func (o *s3Object) Info() Info { return o.info }

func (o *s3Object) Read(p []byte) (int, error) {
	if o.off >= o.info.Size {
		return 0, io.EOF
	}
	if o.off < int64(len(o.head)) {
		n := copy(p, o.head[o.off:])
		o.off += int64(n)
		return n, nil
	}
	if o.body == nil {
		opts := minio.GetObjectOptions{}
		if err := opts.SetRange(o.off, o.info.Size-1); err != nil {
			return 0, err
		}
		if o.etag != "" {
			_ = opts.SetMatchETag(o.etag)
		}
		body, _, _, err := minio.Core{Client: o.s.client}.GetObject(o.ctx, o.s.cfg.Bucket, o.name, opts)
		if err != nil {
			return 0, o.s.getErr(o.ctx, err)
		}
		o.body = body
	}
	n, err := o.body.Read(p)
	o.off += int64(n)
	switch {
	case errors.Is(err, io.EOF) && o.off < o.info.Size:
		o.closeBody()
		return n, fmt.Errorf("storage: s3 get %s: %w", o.name, io.ErrUnexpectedEOF)
	case err != nil && !errors.Is(err, io.EOF):
		o.closeBody()
		return n, o.s.wrap(o.ctx, "get", err)
	}
	return n, err
}

func (o *s3Object) Seek(offset int64, whence int) (int64, error) {
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = o.off + offset
	case io.SeekEnd:
		abs = o.info.Size + offset
	default:
		return o.off, errors.New("storage: s3 seek: bad whence")
	}
	if abs < 0 {
		return o.off, errors.New("storage: s3 seek: negative position")
	}
	if abs != o.off {
		o.closeBody()
		o.off = abs
	}
	return abs, nil
}

func (o *s3Object) closeBody() {
	if o.body != nil {
		_ = o.body.Close()
		o.body = nil
	}
}

func (o *s3Object) Close() error {
	o.closeBody()
	return nil
}
