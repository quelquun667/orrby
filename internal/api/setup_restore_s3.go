package api

// The restore from a bucket at setup (issue #54): the wizard lists the
// archives of a bucket, then downloads one into an ordinary tus upload of
// uploads/restore/ (same file, same .info). Once the upload is finished,
// what follows is what follows an upload: POST /setup/restore/manifest, then
// POST /setup/restore with {"source": {"upload": "<id>"}}.
//
// The keys of the bucket only live in memory, in the S3Archives of the
// download under way, and go with it: never in the .info, a ledger, a log,
// an error or an answer. After a restart the wizard asks for them again,
// and a new POST /setup/restore/s3/download resumes at the upload's offset.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"syscall"
	"time"

	tusd "github.com/tus/tusd/v2/pkg/handler"

	"github.com/quelquun667/orrby/internal/storage"
)

const (
	// The sources of an upload of the restore folder.
	restoreSourceFile = "file"
	restoreSourceS3   = "s3"

	// The states of a download from a bucket.
	downloadRunning = "running"
	downloadStopped = "stopped"
	downloadFailed  = "failed"

	// s3DownloadRetries is how many new tries in a row a download makes
	// after a cut before it fails; a try that writes bytes starts the count
	// again.
	s3DownloadRetries = 5
	// s3DownloadRetryWait is the pause before a new try.
	s3DownloadRetryWait = 5 * time.Second
	// s3DownloadIdle cuts a try that receives no byte for that long.
	s3DownloadIdle = 2 * time.Minute
)

// restoreBucket is what a restore from a bucket reads (storage.S3Archives);
// tests replace it.
type restoreBucket interface {
	List(ctx context.Context, limit int) ([]storage.ArchiveObject, bool, error)
	Stat(ctx context.Context, name string) (storage.ArchiveObject, error)
	OpenAt(ctx context.Context, name string, offset int64, etag string) (io.ReadCloser, error)
}

func openRestoreBucket(cfg storage.S3Config) (restoreBucket, error) {
	return storage.NewS3Archives(cfg)
}

var (
	errRestoreS3Changed = &apiError{status: http.StatusConflict, code: "restore_s3_changed",
		message: "The backup changed in the bucket while it was downloaded: start again."}
	errUploadBusy = &apiError{status: http.StatusConflict, code: "upload_busy",
		message: "Another upload is being received: wait for it to end, then try again."}
)

// restoreUploadS3 is the bucket an upload came from: never a key.
type restoreUploadS3 struct {
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region"`
	Bucket    string `json:"bucket"`
	Prefix    string `json:"prefix"`
	PathStyle bool   `json:"pathStyle"`
}

// restoreDownloadView is the "download" of GET /setup/restore.
type restoreDownloadView struct {
	UploadID string       `json:"upload_id"`
	State    string       `json:"state"`
	Error    *errorDetail `json:"error"`
}

// s3Download is a download from a bucket under way, or failed, in this
// process.
type s3Download struct {
	id    string // the upload it writes
	ident storage.S3Identity
	name  string
	// cancel stops it; done is closed once it returned.
	cancel context.CancelFunc
	done   chan struct{}
	// state and err, under restoreState.mu.
	state string
	err   *errorDetail
}

// The tus metadata of an upload downloaded from a bucket.
const (
	metaSource    = "source"
	metaEndpoint  = "s3_endpoint"
	metaRegion    = "s3_region"
	metaBucket    = "s3_bucket"
	metaPrefix    = "s3_prefix"
	metaPathStyle = "s3_path_style"
	metaETag      = "s3_etag"
)

// downloadMeta is the metadata of an upload downloaded from obj of cfg: no
// key. Pure.
func downloadMeta(cfg storage.S3Config, obj storage.ArchiveObject) tusd.MetaData {
	return tusd.MetaData{
		"filename": obj.Name, metaSource: restoreSourceS3,
		metaEndpoint: cfg.Endpoint, metaRegion: cfg.Region, metaBucket: cfg.Bucket,
		metaPrefix: storage.NormalizePrefix(cfg.Prefix), metaPathStyle: strconv.FormatBool(cfg.PathStyle),
		metaETag: obj.ETag,
	}
}

// metaIdentity is the identity of the bucket an upload's metadata names.
func metaIdentity(m tusd.MetaData) storage.S3Identity {
	return storage.S3Config{Endpoint: m[metaEndpoint], Bucket: m[metaBucket], Prefix: m[metaPrefix]}.Identity()
}

// restoreS3Resume says whether an upload (its metadata, size and offset)
// came from the same object as obj of the bucket id: same identity, name,
// size and ETag. Only then does a download resume it at its offset. Pure.
func restoreS3Resume(m tusd.MetaData, size, offset int64, id storage.S3Identity, obj storage.ArchiveObject) bool {
	return m[metaSource] == restoreSourceS3 && metaIdentity(m) == id &&
		m["filename"] == obj.Name && size == obj.Size && m[metaETag] != "" && m[metaETag] == obj.ETag &&
		offset >= 0 && offset <= size
}

// restoreUploadOf is the view of an upload of the restore folder.
func restoreUploadOf(id string, info tusd.FileInfo) *restoreUpload {
	up := &restoreUpload{ID: id, Size: info.Size, Received: info.Offset,
		Name: restoreUploadName(info.MetaData["filename"]), Source: restoreSourceFile}
	if m := info.MetaData; m[metaSource] == restoreSourceS3 {
		ps, _ := strconv.ParseBool(m[metaPathStyle])
		up.Source = restoreSourceS3
		up.S3 = &restoreUploadS3{Endpoint: m[metaEndpoint], Region: m[metaRegion], Bucket: m[metaBucket],
			Prefix: m[metaPrefix], PathStyle: ps}
	}
	return up
}

// downloadView is the download of up: nil for an upload of a file or a
// finished one; "stopped" for a partial upload from a bucket that no
// download writes (Orrby restarted: the keys are to be typed again).
func (s *Server) downloadView(up *restoreUpload) *restoreDownloadView {
	if up == nil || up.Source != restoreSourceS3 || up.Received >= up.Size {
		return nil
	}
	rs := &s.restore
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if d := rs.download; d != nil && d.id == up.ID {
		return &restoreDownloadView{UploadID: d.id, State: d.state, Error: d.err}
	}
	return &restoreDownloadView{UploadID: up.ID, State: downloadStopped}
}

// downloading is the upload a running download writes, "" if none.
func (s *Server) downloading() string {
	rs := &s.restore
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if d := rs.download; d != nil && d.state == downloadRunning {
		return d.id
	}
	return ""
}

// markSetupDone marks setup as done, under restoreState.mu, before POST
// /setup stops the download: a download whose start was past its first
// checks (a slow Stat) reads the mark at its last check and does not start.
func (s *Server) markSetupDone() {
	rs := &s.restore
	rs.mu.Lock()
	rs.setupDone = true
	rs.mu.Unlock()
}

// stopDownload stops the download of the upload id ("": any) and waits for
// it to return; a failed one is forgotten.
func (s *Server) stopDownload(id string) {
	rs := &s.restore
	rs.mu.Lock()
	d := rs.download
	rs.mu.Unlock()
	if d == nil || (id != "" && d.id != id) {
		return
	}
	d.cancel()
	<-d.done
	rs.mu.Lock()
	if rs.download == d {
		rs.download = nil
	}
	rs.mu.Unlock()
}

// writeS3Unreachable answers 502 restore_s3_unreachable with the reason
// (a storage.S3Reason word): never the service's own message.
func writeS3Unreachable(w http.ResponseWriter, err error) {
	writeErrorBody(w, http.StatusBadGateway, errorDetail{
		Code: "restore_s3_unreachable", Message: "The bucket cannot be read.", Reason: storage.S3Reason(err),
	})
}

// ---- POST /setup/restore/s3/list ----

type restoreS3ListRequest struct {
	S3 s3Input `json:"s3"`
}

func (s *Server) setupRestoreS3List(w http.ResponseWriter, r *http.Request) {
	if s.refuseRestore(w, r) {
		return
	}
	var req restoreS3ListRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	// An empty prefix is taken here: a list only reads.
	cfg, fields := s.s3Config(r.Context(), &req.S3, "s3.")
	if len(fields) > 0 {
		writeValidation(w, "Some S3 settings are invalid.", fields)
		return
	}
	release, ok := s.beginStorageTest(w, r)
	if !ok {
		return
	}
	defer release()
	b, err := s.restore.openBucket(cfg)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), storageTestTimeout)
	defer cancel()
	// S3 lists by name: every archive is read, then the newest are kept.
	objs, _, err := b.List(ctx, 0)
	if err != nil {
		if errors.Is(err, storage.ErrListTooLong) {
			s.logger.WarnContext(r.Context(), "restore: bucket listing too long", "error", err.Error())
		} else {
			s.logger.WarnContext(r.Context(), "restore: list a bucket", "reason", storage.S3Reason(err))
		}
		writeS3Unreachable(w, err)
		return
	}
	archives, truncated := bucketArchives(objs, s.restore.parseName, maxRestoreArchives)
	writeJSON(w, http.StatusOK, map[string]any{"archives": archives, "truncated": truncated})
}

// bucketArchives are the archives of a bucket's list: a name
// ValidArchiveName takes, more than 0 bytes; the date of the name
// (parseName), else the object's; newest first, limit at most. Pure.
func bucketArchives(objs []storage.ArchiveObject, parseName func(string) (time.Time, bool), limit int) ([]restoreArchive, bool) {
	out := []restoreArchive{}
	for _, o := range objs {
		if !storage.ValidArchiveName(o.Name) || o.Size <= 0 {
			continue
		}
		at, ok := parseName(o.Name)
		if !ok {
			at = o.ModTime
		}
		out = append(out, restoreArchive{Name: o.Name, Size: o.Size, CreatedAt: at.UTC()})
	}
	slices.SortStableFunc(out, func(a, b restoreArchive) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return compareStrings(b.Name, a.Name)
	})
	if len(out) > limit {
		return out[:limit], true
	}
	return out, false
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// ---- POST /setup/restore/s3/download ----

type restoreS3DownloadRequest struct {
	S3   s3Input `json:"s3"`
	Name string  `json:"name"`
}

func (s *Server) setupRestoreS3Download(w http.ResponseWriter, r *http.Request) {
	if s.refuseRestore(w, r) {
		return
	}
	var req restoreS3DownloadRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !storage.ValidArchiveName(req.Name) {
		writeError(w, errBackupNotFound.status, errBackupNotFound.code, errBackupNotFound.message)
		return
	}
	cfg, fields := s.s3Config(r.Context(), &req.S3, "s3.")
	if len(fields) > 0 {
		writeValidation(w, "Some S3 settings are invalid.", fields)
		return
	}
	rs := &s.restore
	// No upload is created or removed, and no restore picks its archive,
	// while this one is set up.
	rs.createMu.Lock()
	defer rs.createMu.Unlock()
	rs.mu.Lock()
	busy, setup, cur := rs.busyLocked(), rs.setups > 0 || rs.setupDone, rs.download
	rs.mu.Unlock()
	switch {
	case busy:
		writeRestoreRunning(w)
		return
	case setup:
		writeError(w, http.StatusConflict, "setup_done", "Setup is being done.")
		return
	}
	ident := cfg.Identity()
	if cur != nil && s.downloading() == cur.id && cur.ident == ident && cur.name == req.Name {
		// Already under way for this object: nothing changes.
		s.writeDownloadStarted(w, r)
		return
	}
	release, ok := s.beginStorageTest(w, r)
	if !ok {
		return
	}
	defer release()
	// A download of another object stops first: it holds patchMu while it
	// writes.
	s.stopDownload("")
	if !rs.patchMu.TryLock() {
		writeError(w, errUploadBusy.status, errUploadBusy.code, errUploadBusy.message)
		return
	}
	locked := true
	defer func() {
		if locked {
			rs.patchMu.Unlock()
		}
	}()
	if s.setupDoneSince(w, r) {
		return
	}
	dir := s.restoreUploadDir()
	if dir == "" {
		s.internalError(w, r, errors.New("restore: no upload folder"))
		return
	}
	b, err := rs.openBucket(cfg)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	statCtx, cancel := context.WithTimeout(r.Context(), storageTestTimeout)
	obj, err := b.Stat(statCtx, req.Name)
	cancel()
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, errBackupNotFound.status, errBackupNotFound.code, errBackupNotFound.message)
		return
	case err != nil:
		s.logger.WarnContext(r.Context(), "restore: read an archive of a bucket", "reason", storage.S3Reason(err))
		writeS3Unreachable(w, err)
		return
	case obj.Size <= 0 || obj.ETag == "":
		writeError(w, errBackupNotFound.status, errBackupNotFound.code, errBackupNotFound.message)
		return
	}
	free, err := rs.freeSpace(dir)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !restoreUploadFits(free+s.restoreUploadsBytes(), obj.Size) {
		writeError(w, errRestoreNoSpace.status, errRestoreNoSpace.code, errRestoreNoSpace.message)
		return
	}
	id, err := s.downloadUpload(r.Context(), cfg, ident, obj)
	if err != nil {
		if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
			writeError(w, errRestoreNoSpace.status, errRestoreNoSpace.code, errRestoreNoSpace.message)
			return
		}
		s.internalError(w, r, err)
		return
	}
	ctx, leave, ok := s.life.enter()
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Orrby is stopping.")
		return
	}
	dctx, stop := context.WithCancel(ctx)
	d := &s3Download{id: id, ident: ident, name: obj.Name, cancel: stop, done: make(chan struct{}), state: downloadRunning}
	rs.mu.Lock()
	if rs.busyLocked() || rs.setups > 0 || rs.setupDone {
		done := rs.setupDone
		rs.mu.Unlock()
		stop()
		leave()
		if done {
			// POST /setup removed the uploads while the Stat ran: the
			// one made since is of no use.
			s.removeRestoreUpload(id)
		}
		writeError(w, http.StatusConflict, "setup_done", "Setup is being done.")
		return
	}
	rs.download = d
	rs.mu.Unlock()
	rs.patchMu.Unlock()
	locked = false
	go s.runDownload(dctx, leave, d, b, obj)
	s.writeDownloadStarted(w, r)
}

// downloadUpload is the upload a download of obj writes: the one of the
// restore folder that came from the same object (restoreS3Resume), resumed
// at its offset; otherwise, as a tus creation, the others are removed and a
// new one is made. patchMu and createMu are held.
func (s *Server) downloadUpload(ctx context.Context, cfg storage.S3Config, ident storage.S3Identity, obj storage.ArchiveObject) (string, error) {
	st := restoreUploadStore(s.restoreUploadDir())
	for _, id := range s.restoreUploadIDs() {
		up, err := st.GetUpload(ctx, id)
		if err != nil {
			continue
		}
		info, err := up.GetInfo(ctx)
		if err == nil && restoreS3Resume(info.MetaData, info.Size, info.Offset, ident, obj) {
			s.logger.InfoContext(ctx, "restore: a download from a bucket resumes", "upload", id, "offset", info.Offset, "size", info.Size)
			return id, nil
		}
	}
	for _, id := range s.restoreUploadIDs() {
		s.removeRestoreUpload(id)
	}
	up, err := st.NewUpload(ctx, tusd.FileInfo{Size: obj.Size, MetaData: downloadMeta(cfg, obj)})
	if err != nil {
		return "", err
	}
	info, err := up.GetInfo(ctx)
	if err != nil {
		return "", err
	}
	if !uploadIDPattern.MatchString(info.ID) {
		return "", fmt.Errorf("restore: an upload id %q", info.ID)
	}
	return info.ID, nil
}

// writeDownloadStarted answers 202 with the upload, as GET /setup/restore.
func (s *Server) writeDownloadStarted(w http.ResponseWriter, r *http.Request) {
	up, err := s.currentRestoreUpload(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"upload": up})
}

// errDownloadCut is a try that ended before the object's end.
var errDownloadCut = errors.New("restore: the download was cut")

// runDownload downloads obj into the upload of d, in the background: new
// tries after a cut, from the offset written, s3DownloadRetries in a row at
// most. It ends finished (the upload is a finished upload), stopped (d's
// context: abandon, POST /setup, Orrby stopping; the bytes stay) or failed.
func (s *Server) runDownload(ctx context.Context, leave func(), d *s3Download, b restoreBucket, obj storage.ArchiveObject) {
	rs := &s.restore
	defer leave()
	defer close(d.done)
	err := s.downloadTries(ctx, d, b, obj)
	// The code's hour starts again here, before rs.mu is taken, while
	// downloading() still answers: a request between the end of the download
	// and this call would find the old setupCodeAt and renew the code. No
	// defer: it would run after rs.mu is released. touchSetupCode takes
	// setupMu only, so no lock is held in the other order.
	s.touchSetupCode("")
	defer func() {
		if h := s.testHookDownloadSettled; h != nil {
			h()
		}
	}()
	rs.mu.Lock()
	defer rs.mu.Unlock()
	switch {
	case err == nil, ctx.Err() != nil:
		if rs.download == d {
			rs.download = nil
		}
		if err == nil {
			s.logger.Info("restore: the download from the bucket is finished", "upload", d.id, "size", obj.Size)
		}
		return
	}
	ae := &apiError{code: "restore_s3_unreachable", message: "The bucket cannot be read."}
	switch {
	case errors.Is(err, storage.ErrArchiveChanged):
		ae = errRestoreS3Changed
	case errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT):
		ae = errRestoreNoSpace
	}
	d.state, d.err = downloadFailed, &errorDetail{Code: ae.code, Message: ae.message}
	if ae.code == "restore_s3_unreachable" {
		d.err.Reason = storage.S3Reason(err)
	}
	s.logger.Warn("restore: the download from the bucket failed", "upload", d.id, "code", ae.code, "reason", storage.S3Reason(err))
}

// downloadTries runs the tries of a download.
func (s *Server) downloadTries(ctx context.Context, d *s3Download, b restoreBucket, obj storage.ArchiveObject) error {
	rs := &s.restore
	fails := 0
	for {
		wrote, err := s.downloadOnce(ctx, d, b, obj)
		switch {
		case err == nil:
			return nil
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, storage.ErrArchiveChanged), errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT),
			errors.Is(err, tusd.ErrNotFound), errors.Is(err, errUploadGone):
			return err
		}
		if wrote {
			fails = 0
		}
		fails++
		if fails > s3DownloadRetries {
			return err
		}
		s.logger.Warn("restore: the download from the bucket was cut; it resumes", "upload", d.id,
			"try", fails, "reason", storage.S3Reason(err))
		t := time.NewTimer(rs.downloadRetryWait)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// errUploadGone is an upload removed under a download.
var errUploadGone = errors.New("restore: the upload of the download is gone")

// downloadOnce is one try: GetObject from the upload's offset, with If-Match
// on the ETag, its bytes written by the upload's WriteChunk under patchMu
// read-held, as a PATCH. wrote says whether it wrote any byte.
func (s *Server) downloadOnce(ctx context.Context, d *s3Download, b restoreBucket, obj storage.ArchiveObject) (wrote bool, err error) {
	rs := &s.restore
	rs.patchMu.RLock()
	defer rs.patchMu.RUnlock()
	if !slices.Contains(s.restoreUploadIDs(), d.id) {
		return false, errUploadGone
	}
	up, err := restoreUploadStore(s.restoreUploadDir()).GetUpload(ctx, d.id)
	if err != nil {
		return false, err
	}
	info, err := up.GetInfo(ctx)
	if err != nil {
		return false, err
	}
	switch {
	case info.Size != obj.Size:
		return false, storage.ErrArchiveChanged
	case info.Offset >= info.Size:
		return false, nil
	}
	tctx, cancel := context.WithCancel(ctx)
	defer cancel()
	body, err := b.OpenAt(tctx, obj.Name, info.Offset, obj.ETag)
	if err != nil {
		return false, err
	}
	defer func() { _ = body.Close() }()
	idle := time.AfterFunc(rs.downloadIdle, cancel)
	defer idle.Stop()
	src := &idleReader{r: io.LimitReader(body, info.Size-info.Offset), timer: idle, after: rs.downloadIdle}
	n, err := up.WriteChunk(tctx, info.Offset, src)
	switch {
	case err != nil && (errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)):
		return n > 0, err
	case err != nil && tctx.Err() != nil && ctx.Err() == nil:
		return n > 0, fmt.Errorf("%w: no byte for %s", errDownloadCut, rs.downloadIdle)
	case err != nil:
		return n > 0, err
	case info.Offset+n < info.Size:
		return n > 0, errDownloadCut
	}
	return true, nil
}

// idleReader pushes its timer back at each read that returns bytes.
type idleReader struct {
	r     io.Reader
	timer *time.Timer
	after time.Duration
}

func (i *idleReader) Read(p []byte) (int, error) {
	n, err := i.r.Read(p)
	if n > 0 {
		i.timer.Reset(i.after)
	}
	return n, err
}
