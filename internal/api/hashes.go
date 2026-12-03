package api

// Content hashes (v0.2, PLAN §9.3): the SHA-256 of each file, which the
// Storage page compares to find duplicates.
//
// In the managed space the upload stream already passes through Orrby: the
// tus store hashes the bytes as it writes them, and keeps the state of the
// hash beside the upload's data file with the count of bytes it covers, so
// a resumed upload goes on with it instead of reading the file again. The
// node is created with its hash.
//
// The other files (mounted spaces, files from before 0.2, an upload whose
// saved state was lost) are hashed in the background, one at a time in a
// heavy-job slot, at most ORRBY_HASH_MAX_MBPS: only the candidates, the live
// files whose size another live file of the same space has (the triggers
// of migration 00024 and QueueHashCandidates fill hash_jobs). A file that
// changes during the read is not stamped.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tus/tusd/v2/pkg/filestore"
	tusd "github.com/tus/tusd/v2/pkg/handler"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/storage"
)

const (
	// hashPoll is how often an idle worker looks for jobs (the scans of the
	// mounted spaces queue files without waking it).
	hashPoll = 5 * time.Second
	// hashMaxAttempts tries per file before the worker gives up on it (a
	// file that changes at each read); a later change queues it again.
	hashMaxAttempts = 3
	// hashLater delays a file that cannot be read now (storage down,
	// mounted folder offline, a mounted file changed a moment ago).
	hashLater = 2 * time.Minute
	// hashSettle: a mounted file whose last change (modification or status
	// change time) is closer than this to the read is not read yet. Some file
	// systems keep coarse times (FAT and exFAT: 2 seconds; some network
	// disks): a file rewritten in place with the same size within the tick
	// of its last change keeps its times, and the check after the read would
	// not see it. A write after the start of a read that begins hashSettle
	// past the last change lands in a later tick, and changes the times.
	hashSettle = 3 * time.Second
	// hashBufferSize is the size of each read.
	hashBufferSize = 256 << 10

	// uploadHashSuffix names the file beside an upload's data file that
	// keeps the hash state of the bytes received so far.
	uploadHashSuffix = ".sha256"
	uploadHashMagic  = "orrby-upload-sha256 1\n"
)

// hashChangedWaits is how long a file that changed during its read waits
// before the next read, by attempt: a large file still being copied is not
// read again and again.
var hashChangedWaits = [...]time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}

var (
	// errHashLater: the file cannot be read now; the attempt does not count.
	errHashLater = errors.New("hash: try again later")
	// errHashChanged: the file changed while it was read.
	errHashChanged = errors.New("hash: the file changed while it was read")
	// errHashStale: the file read matched the index when the read ended, but
	// the index changed before the stamp (a new blob, a scan that saw a
	// change): the new version is known, and is read at once.
	errHashStale = errors.New("hash: the index changed before the stamp")
	// errHashRecent: a mounted file changed less than hashSettle before the
	// read (hashSettle); it waits like a file that cannot be read now.
	errHashRecent = fmt.Errorf("%w: the file changed less than %s before the read", errHashLater, hashSettle)
	// errHashGone: there is nothing to read (no content, or gone from the
	// disk ahead of the index); the job ends without a hash.
	errHashGone = errors.New("hash: nothing to read")
)

// hashState is the state of the hash worker.
type hashState struct {
	wake chan struct{}
	// rate caps the background reads, in bytes a second (0: no cap).
	rate int64

	// What was read, for the logs and the tests: files the worker opened,
	// bytes it read, and bytes of upload data files read again because
	// their saved hash state was behind.
	opened, readBytes, uploadReread atomic.Int64

	// afterRead, if set (tests), runs between the read and the stamp;
	// afterCopy, between the last byte read and the check of a mounted file.
	afterRead, afterCopy func(nodeID string)

	// held are the jobs whose hand-back failed (the database was locked):
	// they stay running = 1 in hash_jobs, so no claim would take them again
	// before a restart. The worker hands them back before its next claim.
	heldMu sync.Mutex
	held   map[string]store.DelayHashJobParams
	// failDelay, if set (tests), is the error of the hand-backs.
	failDelay func() error
}

func newHashState(maxMBps int) *hashState {
	return &hashState{wake: make(chan struct{}, 1), rate: int64(max(maxMBps, 0)) * 1_000_000}
}

// ---- During the upload ----

// uploadHashPath is where the hash state of the upload at dataPath is kept.
func uploadHashPath(dataPath string) string { return dataPath + uploadHashSuffix }

// saveUploadHash records that h covers the first offset bytes of the data
// file, through a temporary file renamed over the old state: a crash leaves
// the old state or the new one, never half of one.
func saveUploadHash(dataPath string, offset int64, h hash.Hash) error {
	m, ok := h.(encoding.BinaryMarshaler)
	if !ok {
		return errors.New("hash: the state cannot be saved")
	}
	state, err := m.MarshalBinary()
	if err != nil {
		return err
	}
	buf := make([]byte, 0, len(uploadHashMagic)+8+len(state))
	buf = append(buf, uploadHashMagic...)
	buf = binary.BigEndian.AppendUint64(buf, uint64(offset)) //nolint:gosec // offset is never negative
	buf = append(buf, state...)
	p := uploadHashPath(dataPath)
	if err := os.WriteFile(p+".tmp", buf, 0o600); err != nil { //nolint:gosec // G703: the path of an upload's data file, set by tusd's filestore in the upload folder
		return err
	}
	return os.Rename(p+".tmp", p) //nolint:gosec // G703: the path of an upload's data file, set by tusd's filestore in the upload folder
}

// loadUploadHash returns the saved state of the upload at dataPath and the
// count of bytes it covers; ok is false without a readable one.
func loadUploadHash(dataPath string) (offset int64, h hash.Hash, ok bool) {
	buf, err := os.ReadFile(uploadHashPath(dataPath)) //nolint:gosec // G703: the path of an upload's data file, set by tusd's filestore in the upload folder
	if err != nil {
		return 0, nil, false
	}
	rest, found := bytes.CutPrefix(buf, []byte(uploadHashMagic))
	if !found || len(rest) < 8 {
		return 0, nil, false
	}
	at := int64(binary.BigEndian.Uint64(rest[:8])) //nolint:gosec // checked below
	h = sha256.New()
	if at < 0 || h.(encoding.BinaryUnmarshaler).UnmarshalBinary(rest[8:]) != nil {
		return 0, nil, false
	}
	return at, h, true
}

// removeUploadHash deletes the hash state of the upload at dataPath.
func removeUploadHash(dataPath string) {
	p := uploadHashPath(dataPath)
	_ = os.Remove(p)          //nolint:gosec // G703: the path of an upload's data file, set by tusd's filestore in the upload folder
	_ = os.Remove(p + ".tmp") //nolint:gosec // G703: the path of an upload's data file, set by tusd's filestore in the upload folder
}

// resumeUploadHash returns the hash of the first offset bytes of the data
// file at dataPath: the saved state, caught up with the bytes it lacks (a
// chunk whose end was not recorded: Orrby stopped while it was written) read
// from the data file, or all of them without a usable state. reread is the
// count of bytes read from the file.
func resumeUploadHash(dataPath string, offset int64) (h hash.Hash, reread int64, err error) {
	at, h, ok := loadUploadHash(dataPath)
	if !ok || at > offset {
		at, h = 0, sha256.New()
	}
	if at == offset {
		return h, 0, nil
	}
	f, err := os.Open(dataPath) //nolint:gosec // the upload's data file, set by tusd's filestore
	if err != nil {
		return nil, 0, err
	}
	defer f.Close() //nolint:errcheck // read only
	n, err := io.Copy(h, io.NewSectionReader(f, at, offset-at))
	if err == nil && n != offset-at {
		err = io.ErrUnexpectedEOF
	}
	return h, n, err
}

// hashingStore is the upload store that hashes what it writes (hashingUpload)
// and deletes the hash state with the upload.
type hashingStore struct {
	diskFullStore
	hashes *hashState
	logger *slog.Logger
}

func (h hashingStore) NewUpload(ctx context.Context, info tusd.FileInfo) (tusd.Upload, error) {
	u, err := h.diskFullStore.NewUpload(ctx, info)
	if err != nil {
		return nil, err
	}
	return hashingUpload{Upload: u, store: h}, nil
}

func (h hashingStore) GetUpload(ctx context.Context, id string) (tusd.Upload, error) {
	u, err := h.diskFullStore.GetUpload(ctx, id)
	if err != nil {
		return nil, err
	}
	return hashingUpload{Upload: u, store: h}, nil
}

func (h hashingStore) AsTerminatableUpload(u tusd.Upload) tusd.TerminatableUpload {
	if w, ok := u.(hashingUpload); ok {
		u = w.Upload
	}
	return hashTerminator{TerminatableUpload: h.diskFullStore.AsTerminatableUpload(u), upload: u}
}

// hashTerminator deletes the hash state of an upload the client cancels.
type hashTerminator struct {
	tusd.TerminatableUpload
	upload tusd.Upload
}

func (t hashTerminator) Terminate(ctx context.Context) error {
	info, infoErr := t.upload.GetInfo(ctx)
	err := t.TerminatableUpload.Terminate(ctx)
	if p := info.Storage[filestore.StorageKeyPath]; infoErr == nil && p != "" {
		removeUploadHash(p)
	}
	return err
}

// hashingUpload hashes each chunk as it is written, after the bytes before
// it (the saved state, caught up if it is behind).
type hashingUpload struct {
	tusd.Upload
	store hashingStore
}

func (u hashingUpload) WriteChunk(ctx context.Context, offset int64, src io.Reader) (int64, error) {
	info, err := u.GetInfo(ctx)
	path := info.Storage[filestore.StorageKeyPath]
	if err != nil || path == "" {
		return u.Upload.WriteChunk(ctx, offset, src)
	}
	h, reread, err := resumeUploadHash(path, offset)
	u.store.hashes.uploadReread.Add(reread)
	if reread > 0 {
		u.store.logger.InfoContext(ctx, "upload: hashed the bytes the saved hash state lacked",
			"upload", info.ID, "bytes", reread)
	}
	if err != nil {
		// Written without a hash; the finish reads the file for it.
		u.store.logger.WarnContext(ctx, "upload: the hash state cannot be resumed; the finish will read the file",
			"upload", info.ID, "error", err.Error())
		removeUploadHash(path)
		return u.Upload.WriteChunk(ctx, offset, src)
	}
	r := &hashReader{r: src, h: h}
	n, err := u.Upload.WriteChunk(ctx, offset, r)
	// The store writes every byte it reads, unless a write fails: then the
	// state saved before this chunk stays, and the next chunk or the finish
	// reads the bytes it lacks from the data file.
	if r.n == n {
		if serr := saveUploadHash(path, offset+n, h); serr != nil {
			u.store.logger.WarnContext(ctx, "upload: save the hash state", "upload", info.ID, "error", serr.Error())
			removeUploadHash(path)
		}
	}
	return n, err
}

// hashReader hashes what it reads and counts it.
type hashReader struct {
	r io.Reader
	h hash.Hash
	n int64
}

func (r *hashReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.h.Write(p[:n])
	r.n += int64(n)
	return n, err
}

// uploadSum is the hex SHA-256 of a complete upload, from its saved state
// (caught up from the data file if it is behind); "" when it cannot be
// computed: the node is created without one, and the worker hashes it if
// it is a candidate.
func (s *Server) uploadSum(ctx context.Context, info tusd.FileInfo) string {
	path := info.Storage[filestore.StorageKeyPath]
	if path == "" {
		return ""
	}
	h, reread, err := resumeUploadHash(path, info.Size)
	s.hashes.uploadReread.Add(reread)
	if err != nil {
		s.logger.WarnContext(ctx, "upload: hash the file", "upload", info.ID, "error", err.Error())
		return ""
	}
	if reread > 0 {
		s.logger.InfoContext(ctx, "upload: hashed the bytes the saved hash state lacked",
			"upload", info.ID, "bytes", reread)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// cleanUploadHashes deletes the hash states whose upload is gone (Orrby
// stopped between deleting an upload and its state).
func (s *Server) cleanUploadHashes() {
	entries, err := os.ReadDir(s.uploadDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		id, ok := strings.CutSuffix(strings.TrimSuffix(e.Name(), ".tmp"), uploadHashSuffix)
		if !ok || !uploadIDPattern.MatchString(id) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(s.uploadDir, id+".info")); errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(filepath.Join(s.uploadDir, e.Name()))
		}
	}
}

// ---- In the background ----

// wakeHashes tells an idle hash worker there may be work.
func (s *Server) wakeHashes() {
	select {
	case s.hashes.wake <- struct{}{}:
	default:
	}
}

// QueueHashCandidates queues the files of a space worth hashing that are
// not queued yet (the Storage page, when it shows duplicates), and wakes the
// worker. It returns how many were queued.
func (s *Server) QueueHashCandidates(ctx context.Context, spaceID int64) (int64, error) {
	n, err := s.q.QueueHashCandidates(ctx, spaceID)
	if err == nil && n > 0 {
		s.wakeHashes()
	}
	return n, err
}

// HashJobsLeft is how many live files of a space wait for their hash.
func (s *Server) HashJobsLeft(ctx context.Context, spaceID int64) (int64, error) {
	return s.q.CountHashJobsInSpace(ctx, spaceID)
}

// ResetHashJobs frees the jobs a previous run held (a crash, a stop); run
// once before the worker starts.
func (s *Server) ResetHashJobs(ctx context.Context) {
	if err := s.q.ResetHashJobs(ctx); err != nil && ctx.Err() == nil {
		s.logger.Error("hashes: free the jobs of the last run", "error", err.Error())
	}
}

// HashWorker hashes the queued files one at a time until ctx is done, each
// in a heavy-job slot (Options.HeavySlots). A file cut by the stop is read
// again from its start at the next run.
func (s *Server) HashWorker(ctx context.Context) {
	t := time.NewTimer(hashPoll)
	defer t.Stop()
	// What a run of jobs did, logged once the queue is empty.
	jobs, opened, read := 0, s.hashes.opened.Load(), s.hashes.readBytes.Load()
	for ctx.Err() == nil {
		worked, err := s.runHashJobInSlot(ctx)
		if err != nil && ctx.Err() == nil {
			s.logger.Error("hashes", "error", err.Error())
		}
		if worked {
			jobs++
		}
		if worked && err == nil {
			continue
		}
		if !worked && err == nil && jobs > 0 {
			s.logger.Info("hashes: no file left to hash", "jobs", jobs,
				"files_read", s.hashes.opened.Load()-opened, "bytes_read", s.hashes.readBytes.Load()-read)
			jobs, opened, read = 0, s.hashes.opened.Load(), s.hashes.readBytes.Load()
		}
		t.Reset(hashPoll)
		select {
		case <-ctx.Done():
		case <-s.hashes.wake:
		case <-t.C:
		}
	}
}

// runHashJobInSlot runs runHashJob holding a heavy-job slot, taken before
// the claim so a job is never held while it waits for one.
func (s *Server) runHashJobInSlot(ctx context.Context) (bool, error) {
	if s.heavySlots == nil {
		return s.runHashJob(ctx)
	}
	release, err := s.heavySlots.Acquire(ctx)
	if err != nil {
		return false, err
	}
	defer release()
	return s.runHashJob(ctx)
}

// runHashJob takes the next due job and runs it; false when there was none.
func (s *Server) runHashJob(ctx context.Context) (bool, error) {
	if err := s.handBackHeldHashJobs(ctx); err != nil {
		return false, err
	}
	job, err := s.q.ClaimHashJob(ctx, s.now().Unix())
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	err = s.hashJob(ctx, job)
	switch {
	case err == nil:
		return true, nil
	case ctx.Err() != nil:
		// Orrby stops: the job is handed back, due at once, and the
		// attempt does not count.
		return true, errors.Join(err, s.delayHashJob(ctx, job, 0, false))
	case errors.Is(err, errHashLater), errors.Is(err, storage.ErrUnavailable):
		s.logger.InfoContext(ctx, "hashes: the file cannot be read now; trying again later",
			slog.String("node", job.NodeID), slog.String("error", err.Error()))
		return true, s.delayHashJob(ctx, job, hashLater, false)
	case errors.Is(err, errHashStale):
		return true, s.delayHashJob(ctx, job, 0, true)
	case errors.Is(err, errHashChanged):
		wait := hashChangedWaits[min(max(job.Attempts, 1), int64(len(hashChangedWaits)))-1]
		s.logger.InfoContext(ctx, "hashes: the file changed while it was read; reading it again later",
			slog.String("node", job.NodeID), slog.Duration("wait", wait))
		return true, s.delayHashJob(ctx, job, wait, true)
	default:
		return true, errors.Join(err, s.delayHashJob(ctx, job, hashLater, true))
	}
}

// delayHashJob hands a job back, due after wait; an attempt that does not
// count (storage down, Orrby stopping) is given back. A hand-back that fails
// is kept, and made again before the next claim (handBackHeldHashJobs).
func (s *Server) delayHashJob(ctx context.Context, job store.ClaimHashJobRow, wait time.Duration, counts bool) error {
	attempts := job.Attempts
	if !counts {
		attempts--
	}
	p := store.DelayHashJobParams{NotBefore: s.now().Add(wait).Unix(), Attempts: attempts, NodeID: job.NodeID}
	err := s.handBackHashJob(ctx, p)
	if err != nil {
		s.hashes.heldMu.Lock()
		if s.hashes.held == nil {
			s.hashes.held = make(map[string]store.DelayHashJobParams)
		}
		s.hashes.held[p.NodeID] = p
		s.hashes.heldMu.Unlock()
	}
	return err
}

func (s *Server) handBackHashJob(ctx context.Context, p store.DelayHashJobParams) error {
	if f := s.hashes.failDelay; f != nil {
		if err := f(); err != nil {
			return err
		}
	}
	return s.q.DelayHashJob(context.WithoutCancel(ctx), p)
}

// handBackHeldHashJobs makes again the hand-backs that failed; an error
// when one still fails (the worker waits and tries again).
func (s *Server) handBackHeldHashJobs(ctx context.Context) error {
	s.hashes.heldMu.Lock()
	defer s.hashes.heldMu.Unlock()
	for id, p := range s.hashes.held {
		if err := s.handBackHashJob(ctx, p); err != nil {
			return fmt.Errorf("hashes: hand a job back again: %w", err)
		}
		delete(s.hashes.held, id)
	}
	return nil
}

// hashJob hashes the file of a job and stamps it, or ends the job when the
// file no longer needs a hash.
func (s *Server) hashJob(ctx context.Context, job store.ClaimHashJobRow) error {
	finish := func() error { return s.q.FinishHashJob(context.WithoutCancel(ctx), job.NodeID) }
	n, err := s.q.GetNode(ctx, job.NodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return finish()
	}
	if err != nil {
		return err
	}
	if n.IsDir || n.DeletedAt.Valid || n.Sha256.Valid || n.Size <= 0 {
		return finish()
	}
	// Still a candidate: another file of the space has its size.
	shared, err := s.q.SizeShared(ctx, store.SizeSharedParams{SpaceID: n.SpaceID, Size: n.Size, ID: n.ID})
	if err != nil {
		return err
	}
	if shared == 0 {
		return finish()
	}
	if job.Attempts > hashMaxAttempts {
		s.logger.WarnContext(ctx, "hashes: given up on a file after several attempts", slog.String("node", n.ID))
		return finish()
	}
	sum, err := s.hashNode(ctx, n)
	if errors.Is(err, errHashGone) {
		return finish()
	}
	if err != nil {
		return err
	}
	if s.hashes.afterRead != nil {
		s.hashes.afterRead(n.ID)
	}
	wctx := context.WithoutCancel(ctx)
	return s.withTxRetry(wctx, func(q *store.Queries) error {
		stamped, err := q.StampNodeHash(wctx, store.StampNodeHashParams{
			Sha256: sql.NullString{String: sum, Valid: true}, ID: n.ID, Size: n.Size,
			ObjectKey: n.ObjectKey, FsMtimeNs: n.FsMtimeNs, FsCtimeNs: n.FsCtimeNs,
		})
		if err != nil {
			return err
		}
		if stamped == 0 {
			// Changed (or hashed, trashed) since it was read: the content
			// read is not the file's any more.
			return errHashStale
		}
		return q.FinishHashJob(wctx, n.ID)
	})
}

// hashNode reads the file of n and returns its hex SHA-256.
func (s *Server) hashNode(ctx context.Context, n store.Node) (string, error) {
	var (
		obj storage.Object
		ms  space.Space
		err error
	)
	mounted := n.RelPath.Valid && !n.ObjectKey.Valid
	switch {
	case mounted:
		// The check after the read compares the times of the disk with
		// these ones: they must be far enough from the read to change with
		// any write during it.
		if start := s.now(); nearTime(n.FsMtimeNs, start) || nearTime(n.FsCtimeNs, start) {
			return "", errHashRecent
		}
		if ms, err = s.openMount(n.SpaceID); err != nil {
			return "", errors.Join(errHashLater, err)
		}
		obj, err = ms.Open(ctx, nodeRef(n))
	case n.ObjectKey.Valid:
		obj, err = s.storage.Open(ctx, n.ObjectKey.String)
	default:
		return "", errHashGone
	}
	switch {
	case errors.Is(err, storage.ErrNotFound) && !mounted:
		s.logger.ErrorContext(ctx, "hashes: blob missing", slog.String("node", n.ID))
		return "", errHashGone
	case errors.Is(err, space.ErrNotFound) || errors.Is(err, os.ErrNotExist):
		// The index is behind the disk: the next scan forgets or requeues it.
		return "", errHashGone
	case errors.Is(err, space.ErrOffline):
		return "", errors.Join(errHashLater, err)
	case err != nil:
		return "", err
	}
	defer func() { _ = obj.Close() }()
	s.hashes.opened.Add(1)

	h := sha256.New()
	// One byte past the size is enough to see that the file grew.
	read, err := copyPaced(ctx, h, io.LimitReader(obj, n.Size+1), s.hashes.rate)
	s.hashes.readBytes.Add(read)
	if err != nil {
		return "", err
	}
	if read != n.Size {
		return "", fmt.Errorf("%w: read %d bytes, the index says %d", errHashChanged, read, n.Size)
	}
	if s.hashes.afterCopy != nil {
		s.hashes.afterCopy(n.ID)
	}
	if mounted {
		e, err := ms.Stat(ctx, nodeRef(n))
		if err != nil || !sameOnDisk(n, e) {
			return "", errors.Join(errHashChanged, err)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// nearTime reports whether the time ns (Unix nanoseconds) is less than
// hashSettle from t, before or after it.
func nearTime(ns sql.NullInt64, t time.Time) bool {
	if !ns.Valid {
		return false
	}
	d := t.Sub(time.Unix(0, ns.Int64))
	return d > -hashSettle && d < hashSettle
}

// copyPaced copies src to dst at most rate bytes a second (0: no cap), and
// stops when ctx ends.
func copyPaced(ctx context.Context, dst io.Writer, src io.Reader, rate int64) (int64, error) {
	buf := make([]byte, hashBufferSize)
	start := time.Now()
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := src.Read(buf)
		if n > 0 {
			_, _ = dst.Write(buf[:n]) // a hash never fails
			total += int64(n)
			if rate > 0 {
				due := time.Duration(float64(total) / float64(rate) * float64(time.Second))
				if wait := due - time.Since(start); wait > 0 {
					t := time.NewTimer(wait)
					select {
					case <-ctx.Done():
						t.Stop()
						return total, ctx.Err()
					case <-t.C:
					}
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}
