package api

// Previews (phase 4, issues #38 and #39):
//   - the type of a file comes from its content (internal/preview.Detect):
//     at the end of an upload for a managed space (detectFileMime), and by
//     the worker for a mounted one, which reads at most preview.HeadSize
//     bytes of a file the scanner found new or changed;
//   - the worker (RunPreviews) takes the jobs of preview_jobs one at a
//     time, in one or two goroutines, and makes the thumbnails of images;
//   - thumbnails are stored in the managed storage (key "thumbs/<uuid>",
//     local or S3) for a managed space, and in Orrby's data folder (key
//     "mthumbs/<uuid>" in the database) for a mounted one, never in the
//     person's folder. Their rows go with their file (ON DELETE CASCADE),
//     and a trigger queues their objects in pending_blob_deletes;
//   - GET /nodes/{id}/thumbnail serves them, GET /nodes/{id}/content serves
//     the file to the viewer.
//
// The queue survives a restart (running is cleared at start), a storage
// that is down (the job waits, the thumbnail stays pending), a file that
// changes or is deleted while its thumbnails are made (the job's id is its
// version: a change replaces the row, and the commit finds it gone), and an
// image that kills the worker (attempts are counted when a job is taken).

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/preview"
	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/storage"
	"github.com/quelquun667/orrby/internal/sysmem"
)

const (
	// previewPoll is how often an idle worker looks at the queue; an
	// upload wakes it at once.
	previewPoll = 5 * time.Second
	// previewMaxAttempts is how many times a job is taken before its file
	// is given up on (failed): an image that crashes Orrby is not tried
	// forever.
	previewMaxAttempts = 3
	// previewLater is how long a job waits when the storage or the folder
	// is not available, or the file changed while it was read.
	previewLater = 2 * time.Minute
	// previewMaxDelay bounds a job's not_before: a later one was set by a
	// clock that has since gone back, and the job is due.
	previewMaxDelay = time.Hour
	// previewSpareDecoders is how many decodings, beyond one per worker,
	// may run at once: those given up on (preview.Limits.Timeout) keep
	// running until they end, and past these the queue waits for them.
	previewSpareDecoders = 2
	// thumbMaxAge is how long a browser keeps a thumbnail without asking
	// again (then it asks with If-None-Match and gets 304). Short: the URL
	// stays the same when the file changes.
	thumbMaxAge = 60
	// mountedThumbPrefix starts the key, in the database, of a thumbnail
	// of a mounted space: kept in the data folder, not in the storage.
	mountedThumbPrefix = "mthumbs/"
	// contentCSP is the Content-Security-Policy of the content route.
	contentCSP = "sandbox; default-src 'none'"
)

var (
	errThumbUnavailable = &apiError{status: http.StatusNotFound, code: "thumbnail_unavailable",
		message: "There is no thumbnail for this file."}
	errThumbSize = &apiError{status: http.StatusUnprocessableEntity, code: "validation",
		message: "The size must be 256 or 1024.", fields: map[string]string{"size": "invalid"}}
	// errPreviewLater: the source cannot be read now (storage or folder
	// down); the job waits previewLater, and the attempt does not count.
	errPreviewLater = errors.New("preview: try again later")
	// errPreviewChanged: a mounted file changed while it was read; the job
	// waits previewLater, and the attempt counts.
	errPreviewChanged = errors.New("preview: the file changed while it was read")
	// errPreviewStale: the job was replaced or its file deleted while the
	// thumbnails were made; they are thrown away.
	errPreviewStale = errors.New("preview: the job was replaced")
)

// previewState is the worker's state, in the Server.
type previewState struct {
	wake   chan struct{}
	limits preview.Limits
	budget *preview.Budget

	// claimMu serializes the claims; lastOwner is the owner of the last job
	// taken (store.PreviewJob.Owner), whose turn has passed.
	claimMu   sync.Mutex
	lastOwner string

	mu sync.Mutex
	// storing holds the thumbnail keys being written: the cleanup of
	// pending deletes leaves them alone.
	storing map[string]bool

	// mounted keeps the thumbnails of mounted spaces (opened on first use).
	mountedDir  string
	mountedOnce sync.Once
	mounted     storage.Storage
	mountedErr  error

	// afterMake, if set (tests), runs between making the thumbnails and
	// committing them.
	afterMake func(job store.PreviewJob)
}

// newPreviewState sizes the worker for a machine of memTotal bytes (0:
// unknown): the memory of the decodings and the largest image
// (internal/sysmem).
func newPreviewState(dataDir string, memTotal int64) *previewState {
	limits := preview.DefaultLimits
	limits.MaxPixels = sysmem.MaxPixels(memTotal)
	limits.MaxTriangles = sysmem.MaxTriangles(memTotal)
	p := &previewState{
		wake:    make(chan struct{}, 1),
		limits:  limits,
		budget:  preview.NewBudget(sysmem.PreviewMemory(memTotal), previewWorkers(runtime.NumCPU())+previewSpareDecoders),
		storing: map[string]bool{},
	}
	if dataDir != "" {
		p.mountedDir = filepath.Join(dataDir, "previews")
	}
	return p
}

func (p *previewState) mountedStore() (storage.Storage, error) {
	p.mountedOnce.Do(func() {
		if p.mounted != nil {
			return
		}
		if p.mountedDir == "" {
			p.mountedErr = errors.New("preview: no data folder for the thumbnails of mounted spaces")
			return
		}
		p.mounted, p.mountedErr = storage.NewLocal(p.mountedDir)
	})
	return p.mounted, p.mountedErr
}

func (p *previewState) setStoring(keys []string, on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, k := range keys {
		if on {
			p.storing[k] = true
		} else {
			delete(p.storing, k)
		}
	}
}

func (p *previewState) isStoring(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.storing[key]
}

// objectStore returns where the object key of the database lives, and its
// key there: the thumbnails of mounted spaces are in the data folder,
// everything else in the managed storage.
func (s *Server) objectStore(key string) (storage.Storage, string, error) {
	if id, ok := strings.CutPrefix(key, mountedThumbPrefix); ok {
		st, err := s.previews.mountedStore()
		if err != nil {
			return nil, "", errors.Join(storage.ErrUnavailable, err)
		}
		return st, storage.ThumbPrefix + id, nil
	}
	return s.storage, key, nil
}

// ---- Decisions (pure) ----

// previewWorkers is how many workers make thumbnails on a machine of cpus
// cores: one on a small machine, which must stay responsive, two otherwise.
func previewWorkers(cpus int) int {
	if cpus <= 2 {
		return 1
	}
	return 2
}

// initialThumbState is the thumbnail state of a new node.
func initialThumbState(isDir bool, mime string) string {
	if isDir {
		return preview.StateNone
	}
	return preview.InitialState(mime)
}

// nodeThumbState is the thumbnail state the JSON of a node carries.
func nodeThumbState(n store.Node) string {
	if n.IsDir {
		return preview.StateNone
	}
	switch n.ThumbState {
	case preview.StatePending, preview.StateReady, preview.StateFailed:
		return n.ThumbState
	}
	return preview.StateNone
}

// sameOnDisk reports whether the file on the disk is still the one the
// index describes (the scanner's test, space.Same): its thumbnails can be
// kept.
func sameOnDisk(n store.Node, e space.Entry) bool {
	return !e.Dir && e.Size == n.Size && e.ModTime.UnixNano() == n.FsMtimeNs.Int64 &&
		e.ChangeTime.UnixNano() == n.FsCtimeNs.Int64
}

// checkPreview decides whether a resolved node can be shown: a file with
// view rights, stored as a blob or in a mounted space; 404 otherwise, as
// for a node the caller cannot see.
func checkPreview(na nodeAccess) error {
	if na.Node.IsDir || !access.Allows(na.Level, access.View) ||
		(!na.Node.ObjectKey.Valid && !isMounted(na.Parent.Space)) {
		return errNodeNotFound
	}
	return nil
}

// thumbSize reads the size parameter: 256 (the default) or 1024.
func thumbSize(q string) (int64, error) {
	switch q {
	case "", "256":
		return 256, nil
	case "1024":
		return 1024, nil
	}
	return 0, errThumbSize
}

// detectFileMime reads the type of the file at path (a finished upload)
// from its first bytes.
func detectFileMime(path, name string) string {
	f, err := os.Open(path) //nolint:gosec // G304: a finished upload in the server's own upload folder
	if err != nil {
		return preview.Detect(name, nil)
	}
	defer func() { _ = f.Close() }()
	head, err := preview.ReadHead(f)
	if err != nil {
		return preview.Detect(name, nil)
	}
	return preview.Detect(name, head)
}

// ---- Routes ----

// nodeContent serves a file to the viewer: inline only for the types a
// browser shows without running anything (preview.View), always sandboxed.
func (s *Server) nodeContent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	na, err := accessNode(ctx, s.q, currentSession(r).user, chi.URLParam(r, "id"))
	if err == nil {
		err = checkPreview(na)
	}
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	s.serveContent(w, r, na, "", nil)
}

// serveContent serves the file of na, already checked (checkPreview), as
// nodeContent does; cacheControl replaces the default when set, and
// beforeSend (may be nil) is fileHeaders.BeforeSend.
func (s *Server) serveContent(w http.ResponseWriter, r *http.Request, na nodeAccess, cacheControl string, beforeSend func() error) {
	ctx := r.Context()
	n := na.Node
	ctype, inline := preview.View(n.Mime)
	kind := "attachment"
	if inline {
		kind = "inline"
	}
	fh := fileHeaders{ContentType: ctype, Disposition: disposition(kind, n.Name), CSP: contentCSP, CacheControl: cacheControl, BeforeSend: beforeSend}
	open := func() (io.ReadSeekCloser, error) { return s.openBlob(ctx, n) }
	if isMounted(na.Parent.Space) {
		open = func() (io.ReadSeekCloser, error) { return s.openMounted(ctx, na) }
	}
	switch r.URL.Query().Get("as") {
	case "":
	case "svg":
		// An SVG as a picture (<img>): its own type, but sandboxed like the
		// rest, so a script in it runs nowhere, even opened in a tab.
		fh.ContentType, fh.Disposition = preview.SVG, disposition("inline", n.Name)
		open = svgOnly(open, n.Name)
	default:
		s.writeTxError(w, r, errContentAs)
		return
	}
	s.serveFileAs(w, r, n, open, fh)
}

// errContentAs: ?as= names something else than svg, or the file is not an
// SVG.
var errContentAs = &apiError{status: http.StatusUnprocessableEntity, code: "validation",
	message: "This file cannot be shown this way.", fields: map[string]string{"as": "invalid"}}

// svgOnly opens with open and lets the file through only when its content,
// read now (not the type in the index, which may predate a change of a
// mounted file), is an SVG; errContentAs otherwise.
func svgOnly(open func() (io.ReadSeekCloser, error), name string) func() (io.ReadSeekCloser, error) {
	return func() (io.ReadSeekCloser, error) {
		obj, err := open()
		if err != nil {
			return nil, err
		}
		head, err := preview.ReadHead(obj)
		if err == nil && preview.Detect(name, head) != preview.SVG {
			err = errContentAs
		}
		if err == nil {
			_, err = obj.Seek(0, io.SeekStart)
		}
		if err != nil {
			_ = obj.Close()
			return nil, err
		}
		return obj, nil
	}
}

// nodeThumbnail serves a thumbnail of an image. The thumbnails of a mounted
// space are kept in Orrby's data folder: they are still served while its
// folder is offline (the rights are checked all the same, from the index),
// as the listing still shows its files.
func (s *Server) nodeThumbnail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	size, err := thumbSize(r.URL.Query().Get("size"))
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	na, err := accessNode(ctx, s.q, currentSession(r).user, chi.URLParam(r, "id"))
	if err == nil {
		err = checkPreview(na)
	}
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	s.serveThumbnail(w, r, na, size, "private, max-age="+strconv.Itoa(thumbMaxAge))
}

// serveThumbnail serves the thumbnail of size of na, already checked
// (checkPreview), with cacheControl.
func (s *Server) serveThumbnail(w http.ResponseWriter, r *http.Request, na nodeAccess, size int64, cacheControl string) {
	ctx := r.Context()
	if na.Node.ThumbState != preview.StateReady {
		s.writeTxError(w, r, errThumbUnavailable)
		return
	}
	th, err := s.q.PickThumbnail(ctx, store.PickThumbnailParams{NodeID: na.Node.ID, Size: size})
	if errors.Is(err, sql.ErrNoRows) {
		s.writeTxError(w, r, errThumbUnavailable)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	st, key, err := s.objectStore(th.ObjectKey)
	var obj storage.Object
	if err == nil {
		obj, err = st.Open(ctx, key)
	}
	if errors.Is(err, storage.ErrNotFound) {
		s.logger.WarnContext(ctx, "thumbnail object missing", slog.String("node", na.Node.ID), slog.String("key", th.ObjectKey))
		s.writeTxError(w, r, errThumbUnavailable)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer func() { _ = obj.Close() }()
	h := w.Header()
	h.Set("Content-Type", th.ContentType)
	h.Set("Cache-Control", cacheControl)
	// The key is new for every thumbnail made: a changed file never keeps
	// its ETag, even within the same second.
	h.Set("ETag", `"`+th.ObjectKey[strings.LastIndexByte(th.ObjectKey, '/')+1:]+`"`)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", contentCSP)
	http.ServeContent(keepCacheControl(w, cacheControl), r, "", time.Time{}, obj)
}

// ---- Worker ----

// wakePreviews tells an idle worker there may be work.
func (s *Server) wakePreviews() {
	select {
	case s.previews.wake <- struct{}{}:
	default:
	}
}

// RunPreviews runs the preview workers until ctx is done. Jobs a previous
// run held (a crash, a stop) are freed first.
// The scheduler runs the same: ResetPreviewJobs, then PreviewWorkers times
// PreviewWorker, each through Group.Go (a panic restarts that worker).
func (s *Server) RunPreviews(ctx context.Context) {
	s.ResetPreviewJobs(ctx)
	var wg sync.WaitGroup
	for range s.PreviewWorkers() {
		wg.Go(func() { s.PreviewWorker(ctx) })
	}
	wg.Wait()
}

// ResetPreviewJobs frees the jobs a previous run held (a crash, a stop);
// run once before the workers start.
func (s *Server) ResetPreviewJobs(ctx context.Context) {
	if err := s.q.ResetPreviewJobs(ctx); err != nil && ctx.Err() == nil {
		s.logger.Error("previews: free the jobs of the last run", "error", err.Error())
	}
}

// PreviewWorkers is how many preview workers to run on this machine.
func (s *Server) PreviewWorkers() int { return previewWorkers(runtime.NumCPU()) }

// PreviewWorker takes preview jobs one at a time until ctx is done. Each
// job holds a heavy-job slot (Options.HeavySlots) while it runs.
func (s *Server) PreviewWorker(ctx context.Context) {
	t := time.NewTimer(previewPoll)
	defer t.Stop()
	for ctx.Err() == nil {
		worked, err := s.runPreviewJobInSlot(ctx)
		if err != nil && ctx.Err() == nil {
			s.logger.Error("previews", "error", err.Error())
		}
		if worked && err == nil {
			continue
		}
		t.Reset(previewPoll)
		select {
		case <-ctx.Done():
		case <-s.previews.wake:
		case <-t.C:
		}
	}
}

// runPreviewJobInSlot runs runPreviewJob holding a heavy-job slot. The
// slot is taken before the claim, so a job is never held while it waits
// for one.
func (s *Server) runPreviewJobInSlot(ctx context.Context) (bool, error) {
	if s.heavySlots == nil {
		return s.runPreviewJob(ctx)
	}
	release, err := s.heavySlots.Acquire(ctx)
	if err != nil {
		return false, err
	}
	defer release()
	return s.runPreviewJob(ctx)
}

// runPreviewJob takes the next due job and runs it; false when there was
// none.
func (s *Server) runPreviewJob(ctx context.Context) (bool, error) {
	job, err := s.claimPreviewJob(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	err = s.previewJob(ctx, job)
	if errors.Is(err, errPreviewLater) || errors.Is(err, errPreviewChanged) || errors.Is(err, storage.ErrUnavailable) {
		s.logger.InfoContext(ctx, "previews: the file cannot be read now; trying again later",
			slog.String("node", job.NodeID), slog.String("error", err.Error()))
		return true, s.delayPreviewJob(ctx, job, errors.Is(err, errPreviewChanged))
	}
	if err != nil {
		// Handed back for the next pass; the attempt counts.
		return true, errors.Join(err, s.delayPreviewJob(ctx, job, true))
	}
	return true, nil
}

// claimPreviewJob takes the next due job: the owners take turns (the
// owner after the last one served, in order). Claims are one at a time, so
// two workers do not both start after the same owner.
func (s *Server) claimPreviewJob(ctx context.Context) (store.PreviewJob, error) {
	s.previews.claimMu.Lock()
	defer s.previews.claimMu.Unlock()
	now := s.now()
	job, err := s.q.ClaimPreviewJob(ctx, store.ClaimPreviewJobParams{
		Now: now.Unix(), Latest: now.Add(previewMaxDelay).Unix(), After: s.previews.lastOwner,
	})
	if err == nil {
		s.previews.lastOwner = job.Owner
	}
	return job, err
}

// delayPreviewJob hands a job back for previewLater. An attempt that
// failed because the storage or the folder was down does not count.
func (s *Server) delayPreviewJob(ctx context.Context, job store.PreviewJob, counts bool) error {
	attempts := job.Attempts
	if !counts {
		attempts--
	}
	ctx = context.WithoutCancel(ctx)
	_, err := s.q.DelayPreviewJob(ctx, store.DelayPreviewJobParams{
		NotBefore: s.now().Add(previewLater).Unix(), Attempts: attempts, ID: job.ID,
	})
	return err
}

// previewResult is what the worker found of a file.
type previewResult struct {
	mime   string
	state  string
	thumbs []preview.Thumb
}

func (s *Server) previewJob(ctx context.Context, job store.PreviewJob) error {
	n, err := s.q.GetNode(ctx, job.NodeID)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = s.q.FinishPreviewJob(ctx, job.ID)
		return err
	}
	if err != nil {
		return err
	}
	if n.IsDir {
		_, err = s.q.FinishPreviewJob(ctx, job.ID)
		return err
	}
	var res previewResult
	if job.Attempts > previewMaxAttempts {
		s.logger.WarnContext(ctx, "previews: given up on a file after several attempts", slog.String("node", n.ID))
		res = previewResult{mime: n.Mime, state: givenUp(n.Mime)}
	} else {
		res, err = s.makePreview(ctx, n)
		if err != nil {
			return err
		}
	}
	if s.previews.afterMake != nil {
		s.previews.afterMake(job)
	}
	return s.commitPreview(ctx, job, n, res)
}

// makeThumbs makes the thumbnails of a file (preview.MakeWith); a variable
// so that tests can stand in the drawing of a 3D model.
var makeThumbs = preview.MakeWith

// typeIsSure reports whether a stored file of type mime needs no reading
// to know what it is: anything but an image or a 3D model (whose
// thumbnails need its content) and an unknown type.
func typeIsSure(mime string) bool {
	return !strings.HasPrefix(mime, "image/") && !preview.Thumbable(mime) && mime != preview.Octet && mime != ""
}

// storedTypeIsSure is typeIsSure for the file name stored as mime: never
// for a name with a 3D extension, whatever its type. A file stored before
// 1.5.0 (text/plain, application/octet-stream...) is read again, and
// SetNodePreview gives it its 3D type and its thumbnails.
func storedTypeIsSure(name, mime string) bool {
	return typeIsSure(mime) && !preview.IsModelName(name)
}

// givenUp is the state of a file the worker gave up on.
func givenUp(mime string) string {
	if preview.InitialState(mime) == preview.StateNone {
		return preview.StateNone
	}
	return preview.StateFailed
}

// makePreview reads the file of n: its type, and its thumbnails if it is
// an image Make reads.
func (s *Server) makePreview(ctx context.Context, n store.Node) (previewResult, error) {
	var (
		obj storage.Object
		ms  space.Space
		err error
	)
	mounted := n.RelPath.Valid && !n.ObjectKey.Valid
	if !mounted && storedTypeIsSure(n.Name, n.Mime) {
		// Its type was read at the end of its upload, or is one its content
		// would not change into an image: not read (on S3, a GET).
		return previewResult{mime: n.Mime, state: preview.InitialState(n.Mime)}, nil
	}
	switch {
	case mounted:
		if ms, err = s.openMount(n.SpaceID); err != nil {
			return previewResult{}, errors.Join(errPreviewLater, err)
		}
		obj, err = ms.Open(ctx, nodeRef(n))
	case n.ObjectKey.Valid:
		obj, err = s.openReopening(ctx, n.ObjectKey.String)
	default:
		return previewResult{mime: n.Mime, state: preview.StateNone}, nil
	}
	switch {
	case errors.Is(err, storage.ErrNotFound) && !mounted:
		s.logger.ErrorContext(ctx, "previews: blob missing", slog.String("node", n.ID))
		return previewResult{mime: n.Mime, state: givenUp(n.Mime)}, nil
	case errors.Is(err, space.ErrNotFound) || errors.Is(err, os.ErrNotExist):
		// The index is behind the disk: the next scan forgets or requeues it.
		return previewResult{mime: n.Mime, state: givenUp(n.Mime)}, nil
	case errors.Is(err, space.ErrOffline):
		return previewResult{}, errors.Join(errPreviewLater, err)
	case err != nil:
		return previewResult{}, err
	}
	defer func() { _ = obj.Close() }()

	head, err := preview.ReadHead(obj)
	if err != nil {
		return previewResult{}, err
	}
	res := previewResult{mime: preview.Detect(n.Name, head)}
	res.state = preview.InitialState(res.mime)
	if res.state == preview.StatePending {
		res.state = preview.StateFailed
		if n.Size <= s.previews.limits.MaxSourceBytes {
			thumbs, err := makeThumbs(ctx, obj, res.mime, s.previews.limits, s.previews.budget)
			switch {
			case err == nil:
				res.thumbs, res.state = thumbs, preview.StateReady
			case errors.Is(err, storage.ErrUnavailable), ctx.Err() != nil:
				return previewResult{}, err
			default:
				s.logger.InfoContext(ctx, "previews: no thumbnail", slog.String("node", n.ID), slog.String("reason", err.Error()))
			}
		}
	}
	if mounted {
		// Read from a file that changed meanwhile, the result may mix two
		// versions: the next scan sees the change and queues it again.
		e, err := ms.Stat(ctx, nodeRef(n))
		if err != nil || !sameOnDisk(n, e) {
			return previewResult{}, errors.Join(errPreviewChanged, err)
		}
	}
	return res, nil
}

// commitPreview stores the thumbnails and records the result, unless the
// job was replaced or its file deleted meanwhile. The keys are queued as
// pending deletes before their objects are written, and leave the queue in
// the transaction that records them: a crash in between leaves no object
// that nothing deletes.
func (s *Server) commitPreview(ctx context.Context, job store.PreviewJob, n store.Node, res previewResult) error {
	keys := make([]string, len(res.thumbs))
	for i := range res.thumbs {
		prefix := storage.ThumbPrefix
		if n.RelPath.Valid && !n.ObjectKey.Valid {
			prefix = mountedThumbPrefix
		}
		keys[i] = prefix + uuid.NewString()
	}
	s.previews.setStoring(keys, true)
	abandon := func() {
		s.previews.setStoring(keys, false)
		s.deleteQueuedBlobs(ctx, keys)
	}
	if err := queueBlobDeletes(ctx, s.q, keys, s.now()); err != nil {
		s.previews.setStoring(keys, false)
		return err
	}
	for i, th := range res.thumbs {
		st, key, err := s.objectStore(keys[i])
		if err == nil {
			_, err = st.Put(ctx, key, bytes.NewReader(th.Data))
		}
		if err != nil {
			abandon()
			return err
		}
	}
	var old []string
	err := s.withTxRetry(ctx, func(q *store.Queries) error {
		old = old[:0]
		if n, err := q.FinishPreviewJob(ctx, job.ID); err != nil {
			return err
		} else if n == 0 {
			return errPreviewStale
		}
		rows, err := q.ListThumbnails(ctx, n.ID)
		if err != nil {
			return err
		}
		// A file the worker makes no thumbnail of (a video) keeps those an
		// addon made (a poster): they go only with a change of its content
		// (trigger thumbnails_addon_content) or the erase of the addon.
		keepAddons := len(res.thumbs) == 0
		lostCore := false
		for _, r := range rows {
			if !keepAddons || !r.MadeBy.Valid {
				old = append(old, r.ObjectKey)
			}
			if keepAddons && !r.MadeBy.Valid {
				lostCore = true
			}
		}
		state := res.state
		if keepAddons {
			if err := q.DeleteCoreThumbnails(ctx, n.ID); err != nil {
				return err
			}
			if kept, err := q.CountAddonThumbnails(ctx, n.ID); err != nil {
				return err
			} else if kept > 0 {
				state = preview.StateReady
			} else if lostCore && strings.HasPrefix(res.mime, "video/") {
				// An addon that makes posters was refused this video while
				// Orrby's thumbnails stood (ErrHasThumbnails) and has none
				// of its own: the content did not change, so the feed would
				// never tell it. A "content" change queues the video again.
				if err := q.AddContentChange(ctx, store.AddContentChangeParams{NodeID: n.ID, SpaceID: n.SpaceID}); err != nil {
					return err
				}
			}
		} else if err := q.DeleteThumbnails(ctx, n.ID); err != nil {
			return err
		}
		for i, th := range res.thumbs {
			if err := q.InsertThumbnail(ctx, store.InsertThumbnailParams{
				NodeID: n.ID, Size: int64(th.Size), ObjectKey: keys[i], ContentType: th.ContentType,
			}); err != nil {
				return err
			}
			if err := q.DeletePendingBlobDelete(ctx, keys[i]); err != nil {
				return err
			}
		}
		return q.SetNodePreview(ctx, store.SetNodePreviewParams{Mime: res.mime, ThumbState: state, ID: n.ID})
	})
	if err != nil {
		abandon()
		if errors.Is(err, errPreviewStale) {
			return nil
		}
		return err
	}
	s.previews.setStoring(keys, false)
	s.deleteQueuedBlobs(ctx, old)
	return nil
}

// openReopening opens an object of the managed storage for a long read
// (previews, archive listings): when the encryption pass replaces it under
// the read (storage.ErrObjectChanged, V3), it is opened again once and the
// read goes on where it was. The pass changes the stored form, never the
// plain bytes, so the same position holds the same bytes.
func (s *Server) openReopening(ctx context.Context, key string) (storage.Object, error) {
	st := s.storage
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

// reopen replaces the object after err, at the same position; err itself
// when it is not a change or the one reopen is spent.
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
