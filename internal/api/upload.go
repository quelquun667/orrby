package api

// The tus 1.0 upload endpoint (UPLOAD_ENDPOINT in web/src/lib/api/types.ts).
// tusd does the protocol and keeps unfinished uploads in Options.UploadDir;
// Orrby decides who may upload where (the creation hook), who may touch an
// upload (serveUpload, before tusd), and turns a finished upload into a file
// node (the finish hook).

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tus/tusd/v2/pkg/filestore"
	tusd "github.com/tus/tusd/v2/pkg/handler"
	"github.com/tus/tusd/v2/pkg/memorylocker"
	expslog "golang.org/x/exp/slog"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/files"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/quota"
	"github.com/quelquun667/orrby/internal/reserve"
	"github.com/quelquun667/orrby/internal/sharing"
	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/storage"
)

const (
	uploadBasePath = "/api/v1/upload/"
	// uploadIdleTimeout drops a client that sends nothing for this long
	// (tusd's network timeout); it replaces the server's 60 s read and write
	// timeouts on upload requests, so a long PATCH is not cut.
	uploadIdleTimeout = time.Minute
	// uploadFinishTimeout bounds the work after the bytes reached the
	// storage (creating the node, waiting for a busy database), and the
	// cleanup of a failed finish.
	uploadFinishTimeout = time.Minute
	// uploadFinishIdle cancels a transfer to the storage that reads nothing
	// of the file for this long (S3 stuck): the upload is kept, and the
	// client's next request finishes it again. A slow line is not cut: only
	// a transfer that stops moving is.
	uploadFinishIdle = 5 * time.Minute
	// uploadFinishCap bounds a transfer to the storage that keeps moving.
	uploadFinishCap = 7 * 24 * time.Hour
	// finishedUploadRetention is how long a finished upload is remembered
	// (finished_uploads), so a client that lost the last response is told
	// the upload finished instead of 404.
	finishedUploadRetention = 7 * 24 * time.Hour
	// uploadLockTimeout bounds the wait for an upload's lock when cleaning.
	uploadLockTimeout = 5 * time.Second

	// Metadata keys the server sets on every upload, whatever the client sent.
	metaOwner     = "orrbyUserId"      // who created the upload
	metaQuotaUser = "orrbyQuotaUserId" // whose quota it counts in, if any
	// metaWholeInCreation marks an upload whose creation request carried
	// the whole file (creation-with-upload, the web page's small files):
	// cheap to send again, so a complete one is not kept for uploadFinishCap.
	metaWholeInCreation = "orrbyWholeInCreation"
	// A drop link's upload (drop.go): the link it was made under, and what
	// the visitor typed in "Your name", cleaned (sharing.UploaderName).
	metaLink         = "orrbyLinkId"
	metaUploaderName = "orrbyUploaderName"

	headerNodeID = "Orrby-Node-Id"

	// maxUploadMetaBytes caps the metadata kept from the client (keys and
	// values of uploadMetaKeys).
	maxUploadMetaBytes = 4 << 10
	// maxUnfinishedUploads caps one person's unfinished uploads: each costs
	// an .info file and an entry in uploadState.pending.
	maxUnfinishedUploads = 100
)

// uploadMetaKeys are the client metadata keys Orrby reads; the others are
// dropped.
var uploadMetaKeys = []string{"filename", "filetype", "spaceId", "parentId", metaReplace}

// uploadIDPattern is a tusd filestore id (16 random bytes in hex): anything
// else cannot name an upload, nor escape the upload folder.
var uploadIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// uploadState is what the upload routes share in one process.
type uploadState struct {
	once   sync.Once
	locker *memorylocker.MemoryLocker

	// quotaStep is the grain of the quota room a drop link's visitor learns
	// (0: sharing.QuotaStep); tests that count bytes set it to 1.
	quotaStep int64

	mu sync.Mutex
	// pending indexes the unfinished uploads by id, so a creation checks the
	// quota without reading every .info file. It is built from the upload
	// folder on first use (loaded), then kept up to date: an entry is added
	// when a creation passes its checks (before tusd writes the .info file),
	// and removed when the upload is finished, refused, cancelled or
	// cleaned. An entry whose files are gone is dropped when next seen.
	pending map[string]*pendingUpload
	loaded  bool

	// freeSpace returns the bytes free for the server on the disk holding
	// dir; nil is diskFree. Tests replace it.
	freeSpace func(dir string) (uint64, error)

	// storing holds the object keys a finish of this process is sending to
	// the storage, from before their upload_intents row is written until the
	// transaction that creates the node (or the cleanup of a failure) ends:
	// an intent whose key is not here is abandoned (sweepIntents). Under mu.
	storing map[string]bool

	// derived holds the derived files being written, by part path, with
	// their estimated size: what they may still write counts in owedBytes.
	// Under mu.
	derived map[string]int64
	// addonPuts holds the addon objects being written (AddonBlobPut), by
	// object key: their owner and size, reserved before the first byte is
	// read so that Puts in parallel cannot each see the whole quota or the
	// whole free disk. They count in the quota of their owner and in the
	// disk owed, as the unfinished uploads do. Under mu.
	addonPuts map[string]addonPut
	// copies holds the copies being made (files_copy_run.go), by copy id:
	// the bytes they may still add, reserved before the first is written,
	// in the quota of the target and, on a local storage, the disk owed.
	// copySlots and copySlotsAll count the copies made in requests, by
	// account and in all (takeCopySlot). Under mu.
	copies       map[string]*copyHold
	copySlots    map[int64]int
	copySlotsAll int
	// derivedRoomEvery replaces derivedRoomEvery when set (tests).
	derivedRoomEvery int64

	// finishIdle and netTimeout replace uploadFinishIdle and
	// uploadIdleTimeout when set (netTimeout before the handler is built).
	// Tests set them.
	finishIdle time.Duration
	netTimeout time.Duration
}

// reservedBytes is the room the writes in progress have reserved, which a
// local target of a storage move must hold too (storagemove.NeedSpace):
// what the unfinished uploads may still receive (owedBytes), the derived
// files being written, the addon objects being written, and the copies
// being made, local or not: whatever reaches the storage before the switch
// is copied to the target afterwards, so a copy to an S3 source counts too.
// Counting more than needed pauses a move for want of room; counting less
// would fill the target's disk.
//
// The index of the unfinished uploads is counted as it is in memory: not
// loaded yet, no upload began since the start, and an upload left from
// before it loads the index when it resumes, before its first byte.
func (u *uploadState) reservedBytes() int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	owed := owedBytes(u.pending, time.Now()) + u.derivedOwedLocked() + u.addonOwedLocked()
	for _, c := range u.copies {
		owed += uint64(max(c.bytes, 0)) //nolint:gosec // positive
	}
	return int64(min(owed, math.MaxInt64)) //nolint:gosec // G115: bounded just before
}

func (u *uploadState) idle() time.Duration {
	if u.finishIdle > 0 {
		return u.finishIdle
	}
	return uploadFinishIdle
}

// net is tusd's network timeout (uploadIdleTimeout): the read deadline of
// an upload request, moved forward while data arrives; the write deadline
// is twice it.
func (u *uploadState) net() time.Duration {
	if u.netTimeout > 0 {
		return u.netTimeout
	}
	return uploadIdleTimeout
}

// uploadDiskMargin is the room an upload must leave free on the upload
// folder's disk (the database and the other uploads need some too).
const uploadDiskMargin = 1 << 30

// diskFree is the space available to the server on the disk holding dir.
func diskFree(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, fmt.Errorf("free space of %s: %w", dir, err)
	}
	return st.Bavail * uint64(st.Bsize), nil //nolint:gosec // G115: a block size is positive
}

// diskAllows reports whether an upload of size bytes fits on a disk with
// free bytes available, keeping uploadDiskMargin free.
func diskAllows(free uint64, size int64) bool {
	return size >= 0 && free >= uploadDiskMargin && uint64(size) <= free-uploadDiskMargin
}

// ErrNoRoom: the disk of the data has less than the margin free once a
// write is counted (Server.DiskRoom). The addon host answers
// addon.ErrDiskFull.
var ErrNoRoom = errors.New("disk: not enough free space")

// DiskRoom reports whether the disk of the data can take size more bytes
// and still keep uploadDiskMargin free, the margin of the uploads: it is
// the one check an addon's growing write goes through (Host.RequireRoom).
// ErrNoRoom when it cannot. The unfinished uploads are not counted: they
// are checked against the same disk when they begin.
func (s *Server) DiskRoom(size int64) error {
	freeSpace := s.uploads.freeSpace
	if freeSpace == nil {
		freeSpace = diskFree
	}
	free, err := freeSpace(s.uploadDir)
	if err != nil {
		return err
	}
	if !diskAllows(free, size) {
		return ErrNoRoom
	}
	return nil
}

// owedBytes is what the unfinished uploads may still write to the upload
// folder's disk: each one's size less what its data file holds, while it
// holds its reservations (reserve.Owes). Without it, many uploads created
// at once each see the whole free room, and together fill the partition
// of the database (a quota does not stop them: mounted spaces count in
// none). An idle upload owes nothing, or announcing a big upload and
// sending nothing would hold the disk of everyone until the cleanup.
func owedBytes(pending map[string]*pendingUpload, now time.Time) uint64 {
	var total uint64
	for _, p := range pending {
		total += uint64(reserve.Owes(asUpload(p), now)) //nolint:gosec // non-negative
	}
	return total
}

// derivedOwedLocked is what the derived files being written may still
// write to the upload folder's disk: each one's estimate less what its part
// file holds. Under mu.
func (u *uploadState) derivedOwedLocked() uint64 {
	var total uint64
	for path, estimate := range u.derived {
		var held int64
		if st, err := os.Stat(path); err == nil {
			held = st.Size()
		}
		if estimate > held {
			total += uint64(estimate - held) //nolint:gosec // positive
		}
	}
	return total
}

// addonPut is an addon object being written: whose quota it counts in
// and how many bytes it reserved.
type addonPut struct {
	owner int64
	size  int64
}

// addonOwedLocked is what the addon objects being written may still write,
// counted whole (their bytes go to the storage, not to a file of the upload
// folder). Under mu.
func (u *uploadState) addonOwedLocked() uint64 {
	var total uint64
	for _, p := range u.addonPuts {
		total += uint64(max(p.size, 0)) //nolint:gosec // positive
	}
	return total
}

// addonChargedLocked is what the addon objects being written for userID
// reserve in their quota. Under mu.
func (u *uploadState) addonChargedLocked(userID int64) int64 {
	var total int64
	for _, p := range u.addonPuts {
		if p.owner == userID {
			total += p.size
		}
	}
	return total
}

// copyHold is a copy's reservation: the quota it counts in
// (quota.Subject.Key, 0: none) and the bytes it may still add; local when
// they go to the disk of the data.
type copyHold struct {
	quotaUser int64
	bytes     int64
	local     bool
	// mountID is the mounted space the copy writes to (0: none): its bytes
	// count on that space's disk (mountOwedLocked).
	mountID int64
}

// copyChargedLocked is what the copies being made may still add to the
// quota quotaUser. Under mu.
func (u *uploadState) copyChargedLocked(quotaUser int64) int64 {
	var total int64
	for _, c := range u.copies {
		if quotaUser != 0 && c.quotaUser == quotaUser {
			total += c.bytes
		}
	}
	return total
}

// copyOwedLocked is what the copies being made may still write to the disk
// of the data. Under mu.
func (u *uploadState) copyOwedLocked() uint64 {
	var total uint64
	for _, c := range u.copies {
		if c.local {
			total += uint64(max(c.bytes, 0)) //nolint:gosec // positive
		}
	}
	return total
}

// lessOwed is free less owed, 0 below it.
func lessOwed(free, owed uint64) uint64 {
	if free > owed {
		return free - owed
	}
	return 0
}

// quotaUserFor is the key of the quota an upload into sp counts in
// (quota.Subject.Key): the owner's id in a personal space, minus the
// space's id in a team space (its own quota, never the uploader's: owner's
// decision, 2026-11-25), 0 in a mounted space. The uploader does not
// matter any more; the parameter stays for the callers' reading.
func quotaUserFor(sp store.Space, _ int64) int64 {
	return quota.SubjectFor(sp).Key()
}

// pendingUpload is one unfinished upload in uploadState.pending.
type pendingUpload struct {
	owner     int64
	quotaUser int64 // 0: counts in no quota
	size      int64
	dataPath  string
	creating  bool // the creation request is still running
	// mountID is the mounted space the upload goes to (0: none); its
	// finish copies it whole onto that space's disk.
	mountID   int64
	finishing bool // a finish is turning it into a node
	// linkID is the drop link the upload was made under (0: /upload); it
	// holds a place under the link's maxFiles (reservedUnder).
	linkID int64
}

// createSlot carries the id the creation hook gives a new upload back to
// serveUpload.
type createSlot struct {
	id string
	// linkID is the drop link the upload is made under (0: /upload).
	linkID int64
	// quotaCredit is the size of the file this upload replaces in place:
	// its old content becomes an old version, which counts in no quota
	// (owner's decision, 2026-11-19).
	quotaCredit int64
	// How the disk is shown to the caller (owner's decision, 16/11/2026): roundFree
	// compares the size with the free room rounded down to a GiB, as the
	// home page shows it (roundDisk), so that refusals do not tell the free
	// space to the byte; hideDisk refuses with the quota's message, for an
	// account that sees its quota only (homeDiskShown false). Their zero
	// values are an admin's: the exact free room, named.
	roundFree, hideDisk bool
	// whole: the creation request carries the whole file (see
	// metaWholeInCreation).
	whole bool
}

// serverMeta adds the slot's own keys to the metadata the server stores.
func (c *createSlot) serverMeta(meta tusd.MetaData) tusd.MetaData {
	if c.whole {
		meta[metaWholeInCreation] = "1"
	}
	return meta
}

// carriesBytes reports whether a creation request carries bytes of the file
// (tus creation-with-upload), as tusd decides it.
func carriesBytes(r *http.Request) bool {
	return r.Header.Get("Content-Type") == "application/offset+octet-stream"
}

// carriesWholeFile reports whether a creation request carries the whole file.
func carriesWholeFile(r *http.Request) bool {
	return carriesBytes(r) && r.ContentLength >= 0 &&
		r.Header.Get("Upload-Length") == strconv.FormatInt(r.ContentLength, 10)
}

// diskCheck refuses an upload of size bytes that does not fit in free bytes
// (less the margin), as the slot's caller is told.
func (c *createSlot) diskCheck(free uint64, size int64) error {
	if c.roundFree {
		free = free / gib * gib
	}
	if diskAllows(free, size) {
		return nil
	}
	if c.hideDisk {
		return errQuotaExceeded
	}
	return errDiskFull
}

type createSlotKey struct{}

// init sets the state up on first use and returns the lock of every upload.
func (u *uploadState) init() *memorylocker.MemoryLocker {
	u.once.Do(func() {
		u.locker = memorylocker.New()
	})
	return u.locker
}

// pendingLocked returns the index of unfinished uploads, building it on
// first use. s.uploads.mu must be held.
func (s *Server) pendingLocked() (map[string]*pendingUpload, error) {
	if s.uploads.loaded {
		return s.uploads.pending, nil
	}
	pending := map[string]*pendingUpload{}
	err := s.eachUpload(func(info tusd.FileInfo, _ time.Time) {
		owner, _ := strconv.ParseInt(info.MetaData[metaOwner], 10, 64)
		quotaUser, _ := strconv.ParseInt(info.MetaData[metaQuotaUser], 10, 64)
		pending[info.ID] = &pendingUpload{
			owner: owner, quotaUser: quotaUser, size: info.Size, linkID: uploadLinkID(info.MetaData),
			dataPath: info.Storage[filestore.StorageKeyPath],
		}
	})
	if err != nil {
		return nil, err
	}
	s.uploads.pending, s.uploads.loaded = pending, true
	return pending, nil
}

// forgetUpload removes an upload from the index.
func (s *Server) forgetUpload(id string) {
	s.uploads.mu.Lock()
	defer s.uploads.mu.Unlock()
	delete(s.uploads.pending, id)
}

// uploadRoutes registers the tus upload endpoint at /upload/.
func (s *Server) uploadRoutes(r chi.Router) {
	h, err := s.newTusHandler()
	if err != nil {
		s.logger.Error("uploads are unavailable", "error", err.Error())
		h = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusServiceUnavailable, "unavailable", "Uploads are unavailable on this server.")
		})
	} else {
		s.tus = h
		h = http.StripPrefix(strings.TrimSuffix(uploadBasePath, "/"), s.serveUpload(h))
	}
	r.Handle("/upload", h)
	r.Handle("/upload/*", h)
}

func (s *Server) uploadStore() filestore.FileStore {
	fsStore := filestore.New(s.uploadDir)
	fsStore.DirModePerm = 0o750
	fsStore.FileModePerm = 0o640
	return fsStore
}

// diskFullStore is the upload folder's store, which answers a full disk
// (even with S3, every upload is written whole on the data disk first) like
// the check at creation: 413 disk_full, "the server does not have
// enough free space", instead of a bare 500. The bytes already written stay,
// so the upload resumes once there is room.
type diskFullStore struct{ filestore.FileStore }

func (d diskFullStore) NewUpload(ctx context.Context, info tusd.FileInfo) (tusd.Upload, error) {
	u, err := d.FileStore.NewUpload(ctx, info)
	if err != nil {
		return nil, diskFullError(err)
	}
	return diskFullUpload{u}, nil
}

func (d diskFullStore) GetUpload(ctx context.Context, id string) (tusd.Upload, error) {
	u, err := d.FileStore.GetUpload(ctx, id)
	if err != nil {
		return nil, err
	}
	return diskFullUpload{u}, nil
}

func (d diskFullStore) AsTerminatableUpload(u tusd.Upload) tusd.TerminatableUpload {
	if w, ok := u.(diskFullUpload); ok {
		u = w.Upload
	}
	return d.FileStore.AsTerminatableUpload(u)
}

type diskFullUpload struct{ tusd.Upload }

func (u diskFullUpload) WriteChunk(ctx context.Context, offset int64, src io.Reader) (int64, error) {
	n, err := u.Upload.WriteChunk(ctx, offset, src)
	return n, diskFullError(err)
}

// diskFullError turns "no space left" (or a disk quota) into errDiskFull.
func diskFullError(err error) error {
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return tusError(errDiskFull)
	}
	return err
}

func (s *Server) newTusHandler() (http.Handler, error) {
	if s.uploadDir == "" {
		return nil, errors.New("no upload folder configured")
	}
	if err := os.MkdirAll(s.uploadDir, 0o750); err != nil {
		return nil, fmt.Errorf("create upload folder: %w", err)
	}
	composer := tusd.NewStoreComposer()
	fsStore := hashingStore{diskFullStore: diskFullStore{s.uploadStore()}, hashes: s.hashes, logger: s.logger}
	// Core and termination only: no deferred length, concatenation or
	// download.
	composer.UseCore(fsStore)
	composer.UseTerminater(fsStore)
	s.uploads.init().UseIn(composer)

	return tusd.NewHandler(tusd.Config{
		StoreComposer:             composer,
		BasePath:                  uploadBasePath,
		DisableDownload:           true,
		DisableConcatenation:      true,
		Cors:                      &tusd.CorsConfig{Disable: true},
		NetworkTimeout:            s.uploads.net(),
		Logger:                    expslog.New(tusdLogHandler{s.logger.Handler()}),
		PreUploadCreateCallback:   s.beforeUploadCreate,
		PreFinishResponseCallback: s.finishUpload,
	})
}

// serveUpload checks the session and the upload's owner before tusd runs.
func (s *Server) serveUpload(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess := currentSession(r)
		if sess == nil {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Log in to continue.")
			return
		}
		s.serveTus(next, w, r, sess.user.ID, 0, "")
	})
}

// serveTus checks a tus request before tusd runs, for the person userID:
// a signed-in person on /upload (linkID 0), or a drop link's creator for its
// visitor (drop.go, linkID the link's id), whose uploads are told apart by
// sharing.MayResume. base, when set, is the path the Location of a new
// upload goes under instead of /api/v1/upload/.
func (s *Server) serveTus(next http.Handler, w http.ResponseWriter, r *http.Request, userID, linkID int64, base string) {
	// tusd honours X-HTTP-Method-Override on POST; apply it here so the
	// checks below see the method tusd will run.
	if m := r.Header.Get("X-HTTP-Method-Override"); r.Method == http.MethodPost && m != "" {
		r.Method = strings.ToUpper(m)
		r.Header.Del("X-HTTP-Method-Override")
	}
	id := strings.Trim(r.URL.Path, "/")
	// A drop link's visitor is a visitor, signed in or not.
	var sess *session
	if linkID == 0 {
		sess = currentSession(r)
	}
	// A new upload, or more bytes, only while the storage can take the
	// file (not while its keys cannot be read): otherwise they would land
	// on the disk to fail at the end. HEAD and DELETE stay open, to see
	// where an upload is or to cancel it.
	if (r.Method == http.MethodPost || r.Method == http.MethodPatch) && !s.uploadStorageReady() {
		writeStorageUnavailable(w)
		return
	}
	rc := http.NewResponseController(w)
	var kept func() string
	switch {
	case id == "" && r.Method == http.MethodPost:
		if r.Header.Get("Upload-Length") == "" {
			writeError(w, http.StatusBadRequest, "bad_request", "Upload-Length is required.")
			return
		}
		slot := &createSlot{whole: carriesWholeFile(r)}
		defer s.endCreation(slot)
		// Runs before endCreation: a person who cancels while the file is on its way in
		// the creation request leaves nothing behind. Only a creation that carries
		// bytes: one without them answers its Location before it ends, and the
		// client may already be sending the file to it.
		if carriesBytes(r) {
			defer s.abandonCreation(r.Context(), slot)
		}
		r = r.WithContext(context.WithValue(r.Context(), createSlotKey{}, slot))
		kept = func() string { return s.keptUpload(slot) }
	case id != "" && (r.Method == http.MethodHead || r.Method == http.MethodPatch || r.Method == http.MethodDelete):
		info, err := s.uploadInfo(r.Context(), id)
		if errors.Is(err, tusd.ErrNotFound) && r.Method != http.MethodDelete && s.answerFinished(w, r, sess, id) {
			return
		}
		if errors.Is(err, tusd.ErrNotFound) || (err == nil && !uploadResumable(info.MetaData, userID, linkID)) {
			writeError(w, http.StatusNotFound, "not_found", "No such upload.")
			return
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		// An upload that stopped holding its reservations takes them
		// back before it takes more bytes (retake).
		if r.Method == http.MethodPatch && !uploadComplete(info) {
			if err := s.retake(r.Context(), info, sess, linkID); err != nil {
				s.writeTxError(w, r, err)
				return
			}
		}
		if r.Method == http.MethodDelete {
			defer s.forgetIfGone(id)
		}
		// A finish that failed left the upload complete: HEAD, or the
		// retried last PATCH, finishes it again. Not a HEAD made with a
		// token that may only read: tusd answers it the offset (#329).
		if uploadComplete(info) && leftoverFinishAllowed(sess, r.Method) &&
			(r.Method == http.MethodHead ||
				(r.Method == http.MethodPatch && r.Header.Get("Upload-Offset") == strconv.FormatInt(info.Size, 10))) {
			if s.isFinishing(id) {
				writeFinishBusy(w)
				return
			}
			s.finishLeftover(w, r.WithContext(withDeadlines(r.Context(), s.deadlinePusher(rc))), sess, id)
			return
		}
	default:
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed on this endpoint.")
		return
	}
	// tusd moves these deadlines forward while data arrives (see
	// uploadIdleTimeout); setting them here also checks they can be set.
	if err := rc.SetReadDeadline(time.Now().Add(s.uploads.net())); err != nil && !errors.Is(err, http.ErrNotSupported) {
		s.logger.Warn("upload: cannot extend the read deadline", "error", err.Error())
	}
	if err := rc.SetWriteDeadline(time.Now().Add(2 * s.uploads.net())); err != nil && !errors.Is(err, http.ErrNotSupported) {
		s.logger.Warn("upload: cannot extend the write deadline", "error", err.Error())
	}
	// The last PATCH runs the finish in tusd's hook: it pushes these
	// deadlines back while the file moves to the storage.
	r = r.WithContext(withDeadlines(r.Context(), s.deadlinePusher(rc)))
	next.ServeHTTP(relativeLocation{ResponseWriter: w, base: base, drop: linkID != 0, kept: kept}, r)
}

// keptUpload is the id of the upload a creation made while its info file is
// still there, "" otherwise (a refused finish deletes it). The upload is
// complete when its finish failed (storage down, database busy), or partial
// when the body stopped short (a read that failed while the client stayed, a
// full disk, more bytes than Upload-Length): either way the client asks HEAD
// for its offset, then sends the rest with PATCH, or HEAD finishes it.
func (s *Server) keptUpload(slot *createSlot) string {
	if slot.id == "" {
		return ""
	}
	if _, err := os.Stat(filepath.Join(s.uploadDir, slot.id+".info")); err != nil {
		return ""
	}
	return slot.id
}

// uploadInfo reads an upload's info; tusd.ErrNotFound if there is none.
func (s *Server) uploadInfo(ctx context.Context, id string) (tusd.FileInfo, error) {
	if !uploadIDPattern.MatchString(id) {
		return tusd.FileInfo{}, tusd.ErrNotFound
	}
	up, err := s.uploadStore().GetUpload(ctx, id)
	if err != nil {
		return tusd.FileInfo{}, err
	}
	return up.GetInfo(ctx)
}

// relativeLocation turns tusd's absolute Location (built from the request's
// Host and scheme, wrong behind a TLS proxy) into a path.
// With base set (a drop link's uploads), the path goes under base instead
// of /api/v1/upload/.
// With drop set, only the headers that sharing.DropHeaderAllowed names reach
// the visitor: tusd's own (Upload-Metadata, which holds the server's keys)
// and any it adds later stay behind.
type relativeLocation struct {
	http.ResponseWriter
	base string
	drop bool
	// kept, on a creation, names the upload it made when that upload is
	// still on the disk (see keptUpload); nil on any other request.
	kept func() string
}

func (w relativeLocation) WriteHeader(code int) {
	// A creation that carried the file (creation-with-upload) and ended in
	// an error that is not a refusal leaves an upload behind (see
	// keptUpload: complete or not), and tusd answers the error without its
	// Location. Given it, the client takes that upload back with HEAD, then
	// PATCH, instead of sending the file again as a new upload.
	if code >= http.StatusBadRequest && w.kept != nil && w.Header().Get("Location") == "" {
		if id := w.kept(); id != "" {
			w.Header().Set("Location", uploadBasePath+id)
		}
	}
	if w.drop {
		h := w.Header()
		for k := range h {
			if !sharing.DropHeaderAllowed(k) {
				delete(h, k)
			}
		}
	}
	if loc := w.Header().Get("Location"); loc != "" {
		if u, err := url.Parse(loc); err == nil {
			p := u.EscapedPath()
			if rest, ok := strings.CutPrefix(p, uploadBasePath); ok && w.base != "" {
				p = w.base + rest
			}
			w.Header().Set("Location", p)
		}
	}
	w.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the connection.
func (w relativeLocation) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// uploadTarget is where an upload goes, read from its metadata.
type uploadTarget struct {
	SpaceID  int64
	ParentID string // "" for the space root
	Name     string
	Mime     string
	// ReplaceID is the file of the same name the person chose to replace
	// ("Replace" in the conflict dialog), "" for none (replaceFor).
	ReplaceID string
}

// parseUploadMeta reads the target from an upload's metadata: the name
// first (422), then the space (400 if it is not a number).
func parseUploadMeta(meta tusd.MetaData) (uploadTarget, *apiError) {
	name := meta["filename"]
	if code := files.ValidateName(name); code != "" {
		return uploadTarget{}, &apiError{
			status: http.StatusUnprocessableEntity, code: "validation",
			message: "This file name cannot be used.", fields: map[string]string{"name": code},
		}
	}
	spaceID, err := strconv.ParseInt(meta["spaceId"], 10, 64)
	if err != nil {
		return uploadTarget{}, &apiError{
			status: http.StatusBadRequest, code: "bad_request", message: "spaceId must be a space id.",
		}
	}
	return uploadTarget{
		SpaceID: spaceID, ParentID: meta["parentId"], Name: name, Mime: plausibleMime(meta["filetype"]),
		ReplaceID: meta[metaReplace],
	}, nil
}

// plausibleMime returns the media type s names ("type/subtype", lowercased,
// without parameters), or "" if s is not one.
func plausibleMime(s string) string {
	mt, _, err := mime.ParseMediaType(s)
	if err != nil || len(mt) > 127 {
		return ""
	}
	typ, sub, ok := strings.Cut(mt, "/")
	if !ok || typ == "" || sub == "" || strings.Contains(sub, "/") {
		return ""
	}
	return mt
}

var errUploadForbidden = &apiError{status: http.StatusForbidden, code: "forbidden", message: "You cannot upload files here."}

// uploadAllowed decides whether files may be uploaded into a folder the
// caller can see, like creating a folder there (canChange): 403 below
// Upload or in a read-only space.
func uploadAllowed(fa folderAccess) *apiError {
	if !access.Allows(fa.Level, access.Upload) || fa.Space.ReadOnly {
		return errUploadForbidden
	}
	return nil
}

// quotaAllows reports whether size more bytes fit in a quota (nil: no
// quota) that already holds used bytes and pending bytes of unfinished
// uploads.
func quotaAllows(quota *int64, used, pending, size int64) bool {
	if quota == nil {
		return true
	}
	return size >= 0 && used >= 0 && pending >= 0 && size <= *quota-used-pending
}

// ownsUpload reports whether the upload's metadata names userID as its
// creator.
func ownsUpload(meta tusd.MetaData, userID int64) bool {
	owner, ok := meta[metaOwner]
	return ok && owner == strconv.FormatInt(userID, 10)
}

// uploadLinkID is the drop link an upload was made under, 0 for none.
func uploadLinkID(meta tusd.MetaData) int64 {
	id, _ := strconv.ParseInt(meta[metaLink], 10, 64)
	return max(id, 0)
}

// uploadResumable reports whether a request through the link linkID (0:
// /upload) for the person userID (the link's creator for a drop link) may
// continue, read, finish or cancel the upload of meta: made under that very
// link (sharing.MayResume), and by that person.
func uploadResumable(meta tusd.MetaData, userID, linkID int64) bool {
	return sharing.MayResume(uploadLinkID(meta), linkID) && ownsUpload(meta, userID)
}

// clientUploadMeta keeps the client metadata keys Orrby reads and reports
// whether they fit in maxUploadMetaBytes.
func clientUploadMeta(client tusd.MetaData) (tusd.MetaData, bool) {
	meta := make(tusd.MetaData, len(uploadMetaKeys))
	n := 0
	for _, k := range uploadMetaKeys {
		if v, ok := client[k]; ok {
			meta[k] = v
			n += len(k) + len(v)
		}
	}
	return meta, n <= maxUploadMetaBytes
}

// uploadMetaFor is the metadata the server stores: the client's keys Orrby
// reads, and the server's own keys whatever the client sent.
func uploadMetaFor(client tusd.MetaData, ownerID, quotaUserID int64) tusd.MetaData {
	meta, _ := clientUploadMeta(client)
	meta[metaOwner] = strconv.FormatInt(ownerID, 10)
	if quotaUserID != 0 {
		meta[metaQuotaUser] = strconv.FormatInt(quotaUserID, 10)
	}
	return meta
}

// tusError is an Orrby JSON error that tusd sends as is.
func tusError(e *apiError) tusd.Error {
	body, _ := json.Marshal(errorBody{Error: errorDetail{Code: e.code, Message: e.message, Fields: e.fields}})
	header := tusd.HTTPHeader{"Content-Type": "application/json"}
	if e.retryAfter != "" {
		header["Retry-After"] = e.retryAfter
	}
	return tusd.Error{
		ErrorCode: e.code,
		Message:   e.message,
		HTTPResponse: tusd.HTTPResponse{
			StatusCode: e.status,
			Body:       string(body),
			Header:     header,
		},
	}
}

// errStorageUnavailable answers an upload while the storage cannot serve (S3
// down, keys unreadable). It is not a refusal: a finished upload is kept and
// the client's next request finishes it. It is only sent, never returned by
// a finish (an apiError there would delete the upload).
var errStorageUnavailable = &apiError{status: http.StatusServiceUnavailable, code: "storage_unavailable",
	message: "The storage is unavailable. Try again later."}

// errUploadKeyLocked answers an upload while the files key is locked. Like
// errStorageUnavailable it is only sent, never returned by a finish.
var errUploadKeyLocked = &apiError{status: errCryptKeyLocked.status, code: errCryptKeyLocked.code,
	message: errCryptKeyLocked.message}

var errUploadInternal = &apiError{status: http.StatusInternalServerError, code: "internal", message: "Something went wrong on the server."}

// hookError turns an error from a hook into what tusd answers: an apiError
// as is, anything else logged and sent as 500.
func (s *Server) hookError(ctx context.Context, err error) error {
	// The session that let the upload in ended meanwhile (#329, #352):
	// nothing was written, and the upload is kept for the next session.
	if cause := inflight.Cause(ctx); cause != nil {
		return tusError(endedError(cause))
	}
	var ae *apiError
	if errors.As(err, &ae) {
		return tusError(ae)
	}
	if errors.Is(err, storage.ErrUnavailable) {
		s.logger.WarnContext(ctx, "upload: storage unavailable", "error", err.Error())
		// Like the HEAD: the client waits as told, with no limit on the
		// count of tries, instead of giving up after its few retries.
		e := tusError(errStorageUnavailable)
		e.HTTPResponse.Header["Retry-After"] = storageRetryAfter
		return e
	}
	// The files key cannot be loaded (the vault is locked): as passing as a
	// storage that does not answer. The upload is kept (a finish that fails
	// this way is not final), and the client's next request finishes it once
	// the key is back.
	if errors.Is(err, filecrypt.ErrKeyLocked) {
		s.logger.WarnContext(ctx, "upload: the files key is locked", "error", err.Error())
		e := tusError(errUploadKeyLocked)
		e.HTTPResponse.Header["Retry-After"] = storageRetryAfter
		return e
	}
	s.logger.ErrorContext(ctx, "upload failed", "error", err.Error())
	return tusError(errUploadInternal)
}

func sessionOf(ctx context.Context) *session {
	sess, _ := ctx.Value(sessionKey{}).(*session)
	return sess
}

var (
	errUploadMetaTooLarge = &apiError{status: http.StatusBadRequest, code: "bad_request",
		message: "The upload metadata is too large."}
	// 429 like other "too many, try later" limits: the person finishes or
	// cancels uploads, then tries again.
	errTooManyUploads = &apiError{status: http.StatusTooManyRequests, code: "rate_limited",
		message: "Too many unfinished uploads. Finish or cancel some, then try again."}
	errQuotaExceeded = &apiError{status: http.StatusRequestEntityTooLarge, code: "quota_exceeded",
		message: "This file does not fit in the storage quota."}
	// A file over the largest object of the storage (S3: 5 TiB): sending it
	// again changes nothing.
	errTooLarge = &apiError{status: http.StatusRequestEntityTooLarge, code: "too_large",
		message: "This file is larger than the storage can hold."}
	// A code of its own, so that the page can say the server's disk is full
	// rather than the space's quota. The status stays 413, as for a quota:
	// the tus clients and the page's upload engine take a 413 as final and
	// never send the same request again in a loop (shouldRetry), and the
	// file does not fit either way. A drop link's visitor is still told the
	// quota (dropFolderError, diskCheck's hideDisk).
	errDiskFull = &apiError{status: http.StatusRequestEntityTooLarge, code: "disk_full",
		message: "The server does not have enough free space for this file."}
)

// beforeUploadCreate checks a new upload: its metadata, its name, its
// folder, the quota, then names it and records its owner.
func (s *Server) beforeUploadCreate(ev tusd.HookEvent) (tusd.HTTPResponse, tusd.FileInfoChanges, error) {
	ctx := ev.Context
	sess := sessionOf(ctx)
	slot, _ := ctx.Value(createSlotKey{}).(*createSlot)
	if link := dropOf(ctx); link != nil && slot != nil {
		return s.beforeDropCreate(ev, link, slot)
	}
	if sess == nil || slot == nil {
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, tusError(&apiError{
			status: http.StatusUnauthorized, code: "unauthenticated", message: "Log in to continue.",
		})
	}
	// A mounted space is a local folder: the storage of the managed spaces
	// (S3, its limits, its outages) has nothing to do with it.
	if !s.targetsMounted(ctx, ev.Upload.MetaData) {
		if err := s.storageServes(); err != nil {
			return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, s.hookError(ctx, err)
		}
		if !ev.Upload.SizeIsDeferred && s.objectTooLarge(ctx, ev.Upload.Size) {
			return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, s.hookError(ctx, errTooLarge)
		}
	}
	meta, ok := clientUploadMeta(ev.Upload.MetaData)
	if !ok {
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, s.hookError(ctx, errUploadMetaTooLarge)
	}
	target, ae := parseUploadMeta(meta)
	if ae != nil {
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, s.hookError(ctx, ae)
	}
	fa, err := s.uploadFolder(ctx, sess.user, target)
	var quotaUserID int64
	if err == nil {
		err = s.checkFileType(ctx, s.q, fa.Space, target.Name)
	}
	if err == nil {
		err = s.showDisk(ctx, sess.user, slot)
	}
	if err == nil {
		quotaUserID = quotaUserFor(fa.Space, sess.user.ID)
		slot.quotaCredit, err = s.replaceCredit(ctx, sess.user, fa.Space, target)
	}
	if err == nil {
		err = s.registerUpload(ctx, slot, sess.user.ID, quotaUserID, ev.Upload.Size)
	}
	if err == nil && isMounted(fa.Space) {
		err = s.reserveMount(slot, fa.Space.ID, ev.Upload.Size)
	}
	if err != nil {
		s.noteRefusedUpload(ctx, sess.user, fa.Space, target.Name, ev.Upload.Size, err) // #277
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, s.hookError(ctx, err)
	}
	return tusd.HTTPResponse{}, tusd.FileInfoChanges{
		ID:       slot.id,
		MetaData: slot.serverMeta(uploadMetaFor(meta, sess.user.ID, quotaUserID)),
	}, nil
}

// uploadFolder checks that user may upload target into its folder: the
// folder, the level (uploadAllowed) and, in a mounted space, the space's
// path rules (.trash at its root, .orrby-*), refused now rather than after
// every byte has arrived.
func (s *Server) uploadFolder(ctx context.Context, user store.User, target uploadTarget) (folderAccess, error) {
	fa, err := accessFolder(ctx, s.q, user, target.SpaceID, target.ParentID)
	if err != nil {
		return fa, err
	}
	if ae := uploadAllowed(fa); ae != nil {
		return fa, ae
	}
	if isMounted(fa.Space) {
		if _, jerr := space.Join(relOf(fa.Folder), target.Name); jerr != nil {
			return fa, diskError("check the name", jerr)
		}
		if herr := hiddenName(ctx, s.q, fa.Space, target.Name); herr != nil {
			return fa, herr
		}
		_, err = s.mountFor(fa.Space, fa.Level, access.Upload)
	}
	return fa, err
}

// rootPather is a mounted space that tells where its root is
// (space.MountedSpace).
type rootPather interface {
	RootPath() string
}

// reserveMount checks that an upload into the mounted space spaceID fits on
// that space's disk too, counting the uploads in progress to the same
// space, and marks it as going there. A space that does not tell its root
// (test fakes) is not checked.
func (s *Server) reserveMount(slot *createSlot, spaceID, size int64) error {
	ms, err := s.openMount(spaceID)
	if err != nil {
		return diskError("open the space", err)
	}
	rp, ok := ms.(rootPather)
	if !ok {
		return nil
	}
	s.uploads.mu.Lock()
	defer s.uploads.mu.Unlock()
	pending, err := s.pendingLocked()
	if err != nil {
		return err
	}
	if err := s.mountDiskLocked(pending, rp, slot.id, spaceID, size, slot.roundFree); err != nil {
		return err
	}
	if p := pending[slot.id]; p != nil {
		p.mountID = spaceID
	}
	return nil
}

// mountDiskLocked checks that size more bytes for the upload id fit on the
// disk of the mounted space spaceID (root: where it is), less what the other
// uploads to that space owe: their whole size (the finish copies the file
// there whole), while they hold their reservations (holdsPlace). A mounted space's disk is not the server's: rounded down for a
// non-admin (round), but named, since no quota counts in it.
// s.uploads.mu must be held.
func (s *Server) mountDiskLocked(pending map[string]*pendingUpload, root rootPather, id string, spaceID, size int64, round bool) error {
	freeSpace := s.uploads.freeSpace
	if freeSpace == nil {
		freeSpace = diskFree
	}
	free, err := freeSpace(root.RootPath())
	if err != nil {
		return err
	}
	return (&createSlot{roundFree: round}).diskCheck(lessOwed(free, s.mountOwedLocked(pending, id, spaceID)), size)
}

// mountOwedLocked is what the writes to the mounted space spaceID other
// than id may still put on its disk: the whole size of each upload to it
// that holds its reservation (the finish copies the file there whole), and
// what each copy to it has reserved. s.uploads.mu must be held.
func (s *Server) mountOwedLocked(pending map[string]*pendingUpload, id string, spaceID int64) uint64 {
	var owed uint64
	now := s.now()
	for other, p := range pending {
		if other != id && p.mountID == spaceID && p.size > 0 && holdsPlace(p, now) {
			owed += uint64(p.size)
		}
	}
	for other, c := range s.uploads.copies {
		if other != id && c.mountID == spaceID {
			owed += uint64(max(c.bytes, 0)) //nolint:gosec // positive
		}
	}
	return owed
}

// maxObjectSizer is a storage with a largest object (S3): an upload over it
// is refused at its creation, not after every byte has arrived.
type maxObjectSizer interface {
	MaxObjectSize() int64
}

// registerUpload checks that the owner may start one more upload and that
// size more bytes fit in the quota of quotaUserID (0: none), counting their
// files (trash included) and their unfinished uploads, then adds the new
// upload to the index under a fresh id, in slot.
func (s *Server) registerUpload(ctx context.Context, slot *createSlot, ownerID, quotaUserID, size int64) error {
	s.uploads.mu.Lock()
	defer s.uploads.mu.Unlock()
	pending, err := s.pendingLocked()
	if err != nil {
		return err
	}
	dropVanished(pending, func(p *pendingUpload) bool {
		return p.owner == ownerID || p.quotaUser == quotaUserID || (slot.linkID != 0 && p.linkID == slot.linkID)
	})
	if slot.linkID != 0 {
		// A drop link: its own cap of unfinished uploads (its visitors do
		// not take its creator's), then maxFiles and maxFileBytes, the
		// uploads in progress under the link holding their place: read
		// and reserved under the same lock, so creations at the same
		// moment cannot pass the limit.
		if countUnder(pending, slot.linkID) >= maxUnfinishedUploads {
			return errTooManyUploads
		}
		row, err := s.q.GetShareLink(ctx, slot.linkID)
		if err != nil {
			return fmt.Errorf("get link %d: %w", slot.linkID, err)
		}
		if err := sharing.MayDropNew(toSharingLink(row), row.FilesReceived, reservedUnder(pending, slot.linkID, s.now()), size); err != nil {
			return dropError(err)
		}
	} else if countOwned(pending, ownerID) >= maxUnfinishedUploads {
		return errTooManyUploads
	}
	if err := s.quotaRoomLocked(ctx, pending, quotaUserID, slot.quotaCredit, size, slot.linkID != 0); err != nil {
		return err
	}
	freeSpace := s.uploads.freeSpace
	if freeSpace == nil {
		freeSpace = diskFree
	}
	free, err := freeSpace(s.uploadDir)
	if err != nil {
		return err
	}
	now := s.now()
	if slot.linkID != 0 {
		// A drop link: at most sharing.MaxUploadsInProgress uploads
		// reserving at once, holding at most half the free disk together.
		n, linkOwed := linkReserving(pending, slot.linkID, now)
		if err := linkShareError(sharing.MayReserve(n, linkOwed, size, shownFree(slot, free))); err != nil {
			return err
		}
	}
	owed := owedBytes(pending, now) + s.uploads.derivedOwedLocked() + s.uploads.addonOwedLocked() + s.uploads.copyOwedLocked()
	if err := slot.diskCheck(lessOwed(free, owed), size); err != nil {
		return err
	}
	id, err := newUploadID()
	if err != nil {
		return err
	}
	slot.id = id
	pending[id] = &pendingUpload{
		owner: ownerID, quotaUser: quotaUserID, size: size,
		dataPath: filepath.Join(s.uploadDir, id), creating: true, linkID: slot.linkID,
	}
	return nil
}

// quotaRoomLocked checks that size more bytes fit in the quota of
// quotaUserID (0: none), counting their files (trash included, less credit:
// a file replaced in place leaves the quota, replaceCredit; the finish
// checks again when it is not replaced in place) and the unfinished uploads
// that count in it. s.uploads.mu must be held.
func (s *Server) quotaRoomLocked(ctx context.Context, pending map[string]*pendingUpload, quotaUserID, credit, size int64, forLink bool) error {
	if quotaUserID == 0 {
		return nil
	}
	// The effective quota (quota.Effective): the person's, their groups',
	// the server's default, or the team space's own. In warn mode it lets
	// the upload through (the space then shows over).
	st, err := quota.Load(ctx, s.q, quota.SubjectOfKey(quotaUserID))
	if err != nil {
		return err
	}
	if st.Limit == nil || st.Mode == quota.Warn {
		return nil
	}
	used := max(st.Used-credit, 0)
	charged := chargedBytes(pending, quotaUserID, s.now()) + s.uploads.copyChargedLocked(quotaUserID)
	if quotaUserID > 0 {
		charged += s.uploads.addonChargedLocked(quotaUserID)
	}
	if !st.Allows(used, charged, size) {
		return errQuotaExceeded
	}
	// A drop link's visitor compares with the room as sharing shows it
	// (rounded down), so its refusals do not tell the room to the byte.
	step := s.uploads.quotaStep
	if step == 0 {
		step = sharing.QuotaStep
	}
	if forLink && size > sharing.ShownQuotaRoom(*st.Limit-used-charged, step) {
		return errQuotaExceeded
	}
	return nil
}

// errDropInProgress refuses an upload past sharing.MaxUploadsInProgress
// under a drop link: one of them has to end or stop first.
var errDropInProgress = &apiError{status: http.StatusTooManyRequests, code: "rate_limited",
	message: "Too many attempts. Try again later.", retryAfter: "60"}

// linkShareError turns a refusal of sharing.MayReserve into its answer: the
// link's share of the disk reads as the quota, as every disk refusal does
// to a visitor.
func linkShareError(err error) error {
	switch {
	case errors.Is(err, sharing.ErrTooManyUploads):
		return errDropInProgress
	case errors.Is(err, sharing.ErrNoRoom):
		return errQuotaExceeded
	}
	return err
}

// shownFree is free as the slot's caller may learn it: rounded down to a
// GiB for roundFree.
func shownFree(slot *createSlot, free uint64) uint64 {
	if slot.roundFree {
		return free / gib * gib
	}
	return free
}

// asUpload is the upload p as package reserve's rules see it, from its
// data file now.
func asUpload(p *pendingUpload) reserve.Upload {
	u := reserve.Upload{Creating: p.creating, Size: p.size}
	if st, err := os.Stat(p.dataPath); err == nil {
		u.LastWrite, u.Received = st.ModTime(), st.Size()
	}
	return u
}

// linkReserving is how many unfinished uploads of the drop link linkID
// hold their reservations at now (reserve.Holds), and what they owe the
// disk together.
func linkReserving(pending map[string]*pendingUpload, linkID int64, now time.Time) (int, int64) {
	n, owed := 0, int64(0)
	for _, p := range pending {
		if p.linkID != linkID {
			continue
		}
		if u := asUpload(p); reserve.Holds(u, now) {
			n++
			owed += reserve.Owes(u, now)
		}
	}
	return n, owed
}

// retake gives an upload that stopped holding its reservations (idle for
// reserve.ActiveFor) its reservations back before it takes more bytes,
// under the lock of the creations and in a creation's order: for a drop
// link's upload (linkID) a place under maxFiles; the disk of the mounted
// space it goes to; for a drop link's upload the link's share of the
// disk; the quota; the disk. It refuses otherwise, and nothing is written.
// An upload that holds them still passes. sess is the signed-in person of
// an upload of /upload, nil under a drop link.
func (s *Server) retake(ctx context.Context, info tusd.FileInfo, sess *session, linkID int64) error {
	// The PATCH of an active upload, the usual case, does no more than on
	// a server without this check: a copy of its entry read under the lock,
	// its data file read outside, and no statfs.
	s.uploads.mu.Lock()
	pending, err := s.pendingLocked()
	var seen pendingUpload
	found := false
	if err == nil {
		if p := pending[info.ID]; p != nil {
			seen, found = *p, true
		}
	}
	s.uploads.mu.Unlock()
	if err != nil {
		return err
	}
	if !found || reserve.Holds(asUpload(&seen), s.now()) {
		return nil
	}
	s.uploads.mu.Lock()
	defer s.uploads.mu.Unlock()
	if pending, err = s.pendingLocked(); err != nil {
		return err
	}
	p := pending[info.ID]
	now := s.now()
	if p == nil {
		return nil
	}
	u := asUpload(p)
	if reserve.Holds(u, now) {
		// Another PATCH of it took them back meanwhile.
		return nil
	}
	// The free room is read under the lock: the bytes other uploads write
	// meanwhile lower what they owe and the free room together.
	freeSpace := s.uploads.freeSpace
	if freeSpace == nil {
		freeSpace = diskFree
	}
	free, err := freeSpace(s.uploadDir)
	if err != nil {
		s.logger.WarnContext(ctx, "upload: cannot read the free room of the uploads' disk", "upload", info.ID, "error", err.Error())
		return errRetakeBusy
	}
	// A visitor learns the disk rounded and as the quota; an account as
	// at its creation (accountSlot).
	slot := &createSlot{roundFree: true, hideDisk: true, linkID: linkID}
	if linkID != 0 {
		row, err := s.q.GetShareLink(ctx, linkID)
		if errors.Is(err, sql.ErrNoRows) {
			return errLinkUnavailable
		}
		if err != nil {
			return fmt.Errorf("get link %d: %w", linkID, err)
		}
		if err := sharing.MayDropNew(toSharingLink(row), row.FilesReceived, reservedUnder(pending, linkID, now), p.size); err != nil {
			return dropError(err)
		}
	} else if sess != nil {
		if slot, err = s.accountSlot(ctx, sess.user, info); err != nil {
			return err
		}
	}
	want := p.size - u.Received
	if p.mountID != 0 {
		// Going to a mounted space: its disk too, for the whole size as at
		// the creation. The bytes that arrived are on the uploads' disk,
		// not on the mount's: the finish copies the whole file there.
		if ms, err := s.openMount(p.mountID); err == nil {
			if rp, ok := ms.(rootPather); ok {
				if err := s.mountDiskLocked(pending, rp, info.ID, p.mountID, p.size, slot.roundFree); err != nil {
					if linkID != 0 {
						return dropFolderError(err)
					}
					return err
				}
			}
		}
	}
	if linkID != 0 {
		n, linkOwed := linkReserving(pending, linkID, now)
		if err := linkShareError(sharing.MayReserve(n, linkOwed, want, shownFree(slot, free))); err != nil {
			return err
		}
	}
	if err := s.quotaRoomLocked(ctx, pending, p.quotaUser, slot.quotaCredit, p.size, linkID != 0); err != nil {
		return err
	}
	owed := owedBytes(pending, now) + s.uploads.derivedOwedLocked() + s.uploads.addonOwedLocked() + s.uploads.copyOwedLocked()
	if err := slot.diskCheck(lessOwed(free, owed), want); err != nil {
		return err
	}
	// Active again from now: its reservations hold for another
	// reserve.ActiveFor, as the bytes it takes keep them.
	if err := os.Chtimes(p.dataPath, now, now); err != nil {
		return fmt.Errorf("upload %s: mark it active: %w", info.ID, err)
	}
	return nil
}

// errRetakeBusy refuses the PATCH of an idle upload when the free room of
// the uploads' disk cannot be read: nothing is lost, the client tries again.
var errRetakeBusy = &apiError{status: http.StatusServiceUnavailable, code: "busy",
	message: "The server is busy. Try again in a few seconds.", retryAfter: "5"}

// accountSlot is the creation slot of an upload of /upload by user, as its
// creation saw it (beforeUploadCreate): how the disk is shown to user
// (showDisk), and the credit of the file it replaces in place.
func (s *Server) accountSlot(ctx context.Context, user store.User, info tusd.FileInfo) (*createSlot, error) {
	slot := &createSlot{}
	if err := s.showDisk(ctx, user, slot); err != nil {
		return nil, err
	}
	target, ae := parseUploadMeta(info.MetaData)
	if ae != nil {
		return nil, ae
	}
	sp, err := s.q.GetSpace(ctx, target.SpaceID)
	if errors.Is(err, sql.ErrNoRows) {
		// The space went while the upload waited: it has nowhere to go,
		// as its finish would say (finishAllowed).
		return nil, errNodeNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read space %d: %w", target.SpaceID, err)
	}
	if slot.quotaCredit, err = s.replaceCredit(ctx, user, sp, target); err != nil {
		return nil, err
	}
	return slot, nil
}

// showDisk sets how the disk is shown to user in slot (owner's decision,
// 16/11/2026): exact and named to an admin; rounded down to a GiB to
// anyone else, and read as the quota by an account that sees its quota
// only (homeDiskShown false).
func (s *Server) showDisk(ctx context.Context, user store.User, slot *createSlot) error {
	if user.IsAdmin {
		return nil
	}
	slot.roundFree = true
	if has, err := hasQuota(ctx, s.q, user); err != nil || !has {
		return err
	}
	forQuotaUsers, err := s.homeDiskForQuotaUsers(ctx)
	if err != nil {
		return err
	}
	slot.hideDisk = !homeDiskShown(false, true, forQuotaUsers)
	return nil
}

// newUploadID is a fresh upload id in tusd's file store format (16 random
// bytes in hex, uploadIDPattern).
func newUploadID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("upload id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// endCreation runs when a creation request ends: the upload stops being
// "creating", or leaves the index if tusd did not create it; if it was
// dropped meanwhile (its owner deleted), its files go too.
func (s *Server) endCreation(slot *createSlot) {
	if slot.id == "" {
		return
	}
	s.uploads.mu.Lock()
	defer s.uploads.mu.Unlock()
	p := s.uploads.pending[slot.id]
	_, err := os.Stat(filepath.Join(s.uploadDir, slot.id+".info"))
	switch {
	case p == nil:
		removeUploadFiles(s.uploadFiles(slot.id))
	case err != nil:
		delete(s.uploads.pending, slot.id)
	default:
		p.creating = false
	}
}

// abandonCreation deletes the upload a creation request that carried bytes
// made when the client left before the request ended (the person cancelled, the
// network dropped) and the upload is not complete: the client never saw its
// Location, so nobody could continue it, and it would sit in the upload folder
// until the cleaning of idle uploads. A complete one is a file the client sent
// whole: the finish decides. serveTus calls it only for a creation that carried
// bytes: one without them gave its Location before it ended.
func (s *Server) abandonCreation(ctx context.Context, slot *createSlot) {
	if slot.id == "" || ctx.Err() == nil {
		return
	}
	// The request context is cancelled: the deletion must not be.
	ctx = context.WithoutCancel(ctx)
	s.underUploadLock(ctx, slot.id, func() {
		// Read under the lock: a request that held it may have completed
		// or finished the upload meanwhile.
		info, err := s.uploadInfo(ctx, slot.id)
		if err != nil || uploadComplete(info) {
			return
		}
		removeUploadFiles(s.uploadFiles(slot.id))
		s.forgetUpload(slot.id)
	})
}

// uploadFiles is the info of the upload id as far as its files go.
func (s *Server) uploadFiles(id string) tusd.FileInfo {
	return tusd.FileInfo{ID: id, Storage: map[string]string{
		filestore.StorageKeyPath:     filepath.Join(s.uploadDir, id),
		filestore.StorageKeyInfoPath: filepath.Join(s.uploadDir, id+".info"),
	}}
}

// dropUserUploads deletes the unfinished uploads a deleted user created or
// whose quota they paid: user ids are reused, and the next user given the
// same id must neither reach them nor be charged for them. A creation still
// running for them leaves the index here, and endCreation deletes its
// files.
func (s *Server) dropUserUploads(ctx context.Context, userID int64) {
	if s.uploadDir == "" {
		return
	}
	s.uploads.mu.Lock()
	pending, err := s.pendingLocked()
	var ids []string
	if err == nil {
		for id, p := range pending {
			if p.owner == userID || p.quotaUser == userID {
				ids = append(ids, id)
				delete(pending, id)
			}
		}
	}
	s.uploads.mu.Unlock()
	if err != nil {
		s.logger.ErrorContext(ctx, "upload: list the uploads of a deleted user", "user", userID, "error", err.Error())
		return
	}
	for _, id := range ids {
		if !s.removeUpload(ctx, s.uploadFiles(id)) {
			s.logger.ErrorContext(ctx, "upload: delete an upload of a deleted user", "user", userID, "upload", id)
		}
	}
}

// forgetIfGone removes an upload from the index once its files are gone
// (a DELETE).
func (s *Server) forgetIfGone(id string) {
	if !uploadIDPattern.MatchString(id) {
		return
	}
	//nolint:gosec // G703: id matches uploadIDPattern, so it stays in the upload folder
	if _, err := os.Stat(filepath.Join(s.uploadDir, id+".info")); errors.Is(err, fs.ErrNotExist) {
		s.forgetUpload(id)
	}
}

// dropVanished removes from pending the uploads that match and whose data
// file is gone while no creation runs for them (removed behind the index's
// back).
func dropVanished(pending map[string]*pendingUpload, match func(*pendingUpload) bool) {
	for id, p := range pending {
		if !match(p) || p.creating || p.finishing {
			continue
		}
		if _, err := os.Stat(p.dataPath); errors.Is(err, fs.ErrNotExist) {
			delete(pending, id)
		}
	}
}

// countOwned is how many unfinished uploads ownerID has through /upload
// (those of their drop links' visitors are the links' own, countUnder).
func countOwned(pending map[string]*pendingUpload, ownerID int64) int {
	n := 0
	for _, p := range pending {
		if p.owner == ownerID && p.linkID == 0 {
			n++
		}
	}
	return n
}

// countUnder is how many unfinished uploads were made under the drop link
// linkID.
func countUnder(pending map[string]*pendingUpload, linkID int64) int {
	n := 0
	for _, p := range pending {
		if p.linkID == linkID {
			n++
		}
	}
	return n
}

// reservedUnder is how many unfinished uploads hold a place under the drop
// link linkID's maxFiles at now: those holdsPlace keeps. One that stopped
// receiving data gives its place back after reserve.ActiveFor; the finish
// checks the limit again (CountDropReceived), so it never passes.
func reservedUnder(pending map[string]*pendingUpload, linkID int64, now time.Time) int64 {
	var n int64
	for _, p := range pending {
		if p.linkID == linkID && holdsPlace(p, now) {
			n++
		}
	}
	return n
}

// holdsPlace reports whether an unfinished upload holds its reservations
// at now (reserve.Holds): while its creation runs, while it is active, or,
// whatever its date, once its bytes all arrived (being finished or not).
func holdsPlace(p *pendingUpload, now time.Time) bool {
	return reserve.Holds(asUpload(p), now)
}

// chargedBytes is the declared size of the unfinished uploads that count in
// userID's quota at now: those holdsPlace keeps (an upload whose bytes all
// arrived is about to become a node: a finish that waits for S3 for hours
// must not let a second big upload in).
func chargedBytes(pending map[string]*pendingUpload, userID int64, now time.Time) int64 {
	var total int64
	for _, p := range pending {
		if p.quotaUser == userID && holdsPlace(p, now) {
			total += p.size
		}
	}
	return total
}

// eachUpload calls fn with every upload in the upload folder and the time
// it last received data (uploadLastWrite). Unreadable entries are skipped.
func (s *Server) eachUpload(fn func(info tusd.FileInfo, lastWrite time.Time)) error {
	entries, err := os.ReadDir(s.uploadDir)
	if err != nil {
		return fmt.Errorf("list uploads: %w", err)
	}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".info")
		if !ok || !uploadIDPattern.MatchString(id) || !e.Type().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.uploadDir, e.Name()))
		if err != nil {
			continue
		}
		var info tusd.FileInfo
		if json.Unmarshal(data, &info) != nil || info.ID != id {
			continue
		}
		st, err := e.Info()
		if err != nil {
			continue
		}
		fn(info, uploadLastWrite(st, statOrNil(info.Storage[filestore.StorageKeyPath])))
	}
	return nil
}

// uploadLastWrite is when an upload last received data: its data file's
// modification time (tusd appends to it), or, without one, its .info
// file's (written once, at creation).
func uploadLastWrite(infoStat, dataStat fs.FileInfo) time.Time {
	if dataStat != nil {
		return dataStat.ModTime()
	}
	return infoStat.ModTime()
}

func statOrNil(path string) fs.FileInfo {
	if path == "" {
		return nil
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil
	}
	return st
}

// finishUpload is tusd's finish hook: it turns a finished upload into a
// file node and answers its id in Orrby-Node-Id.
func (s *Server) finishUpload(ev tusd.HookEvent) (tusd.HTTPResponse, error) {
	// The client may hang up after the last byte: finish anyway. The
	// transfer to the storage is bounded by its progress (transferFile),
	// the rest by uploadFinishTimeout.
	ctx := context.WithoutCancel(ev.Context)
	nodeID, err := s.completeUpload(ctx, sessionOf(ev.Context), ev.Upload)
	if err != nil {
		return tusd.HTTPResponse{}, s.hookError(ctx, err)
	}
	if dropOf(ctx) != nil {
		return tusd.HTTPResponse{Header: tusd.HTTPHeader{headerUploadComplete: "1"}}, nil
	}
	return tusd.HTTPResponse{Header: tusd.HTTPHeader{headerNodeID: nodeID}}, nil
}

// completeUpload turns a finished upload into a file node. The upload is
// deleted once its node is committed, or on a definitive refusal; on any
// other error (a busy or closed database, a disk error) it stays, complete,
// and the client's next HEAD or PATCH finishes it again (finishLeftover):
// tusd never calls the finish hook twice for one upload.
func (s *Server) completeUpload(ctx context.Context, sess *session, info tusd.FileInfo) (string, error) {
	s.setFinishing(info.ID, true)
	defer s.setFinishing(info.ID, false)
	node, err := s.storeUpload(ctx, sess, info)
	if err == nil || finishIsFinal(err) {
		s.dropUpload(info)
	}
	return node.ID, err
}

// finishIsFinal reports whether a finish error is a refusal that retrying
// cannot change (no access, folder gone, bad name, quota), after which the
// upload is deleted. Anything else may pass: the upload is kept.
func finishIsFinal(err error) bool {
	var ae *apiError
	return errors.As(err, &ae)
}

// leftoverFinishAllowed reports whether a request by sess with method may
// finish an upload left complete (finishLeftover): the finish writes (a
// node, and "Replace" trashes the old file), so never for a request whose
// API token may only read, even on HEAD (#329). sess is nil for a drop
// link's visitor, who carries no token. Pure.
func leftoverFinishAllowed(sess *session, method string) bool {
	if sess != nil && sess.readOnly {
		return false
	}
	return method == http.MethodHead || method == http.MethodPatch
}

// uploadComplete reports whether every byte of the upload has arrived.
func uploadComplete(info tusd.FileInfo) bool {
	return !info.SizeIsDeferred && info.Offset == info.Size
}

// finishLeftover finishes an upload whose bytes all arrived but whose
// finish failed: tusd would only answer its offset. It runs the finish under
// the upload's lock and answers like the last PATCH (204) or a HEAD (200),
// with Orrby-Node-Id.
func (s *Server) finishLeftover(w http.ResponseWriter, r *http.Request, sess *session, id string) {
	lock, err := s.uploads.init().NewLock(id)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	lctx, cancel := context.WithTimeout(r.Context(), uploadLockTimeout)
	defer cancel()
	if err := lock.Lock(lctx, func() {}); err != nil {
		writeFinishBusy(w)
		return
	}
	defer lock.Unlock() //nolint:errcheck // the memory locker never fails
	info, err := s.uploadInfo(r.Context(), id)
	if errors.Is(err, tusd.ErrNotFound) {
		// Finished by the request that held the lock.
		if !s.answerFinished(w, r, sess, id) {
			writeError(w, http.StatusNotFound, "not_found", "No such upload.")
		}
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	ctx := context.WithoutCancel(r.Context())
	nodeID, err := s.completeUpload(ctx, sess, info)
	if errors.Is(err, storage.ErrUnavailable) {
		s.logger.WarnContext(ctx, "upload: storage unavailable, the upload is kept", "upload", id, "error", err.Error())
		w.Header().Set("Retry-After", storageRetryAfter)
		writeError(w, errStorageUnavailable.status, errStorageUnavailable.code, errStorageUnavailable.message)
		return
	}
	if errors.Is(err, filecrypt.ErrKeyLocked) {
		s.logger.WarnContext(ctx, "upload: the files key is locked, the upload is kept", "upload", id, "error", err.Error())
		w.Header().Set("Retry-After", storageRetryAfter)
		writeError(w, errUploadKeyLocked.status, errUploadKeyLocked.code, errUploadKeyLocked.message)
		return
	}
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Tus-Resumable", "1.0.0")
	h.Set("Cache-Control", "no-store")
	h.Set("Upload-Offset", strconv.FormatInt(info.Offset, 10))
	setFinishedHeader(h, r, nodeID)
	if r.Method == http.MethodHead {
		h.Set("Upload-Length", strconv.FormatInt(info.Size, 10))
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) storeUpload(ctx context.Context, sess *session, info tusd.FileInfo) (store.Node, error) {
	// A drop link's upload finishes with its creator's rights, the link
	// checked again before the bytes move and in the node's transaction
	// (recordDrop).
	var uploaderID int64
	link := dropOf(ctx)
	switch {
	case link != nil:
		uploaderID = link.row.CreatedBy
		if !uploadResumable(info.MetaData, uploaderID, link.row.ID) {
			return store.Node{}, errNodeNotFound
		}
	case sess == nil || !uploadResumable(info.MetaData, sess.user.ID, 0):
		return store.Node{}, errNodeNotFound
	default:
		uploaderID = sess.user.ID
	}
	// Finished already: Orrby stopped between the node's commit and the
	// upload's deletion. The node is there; the upload only has to go.
	// Asked before the link's limits: the link may have taken this very
	// file as its last one.
	if done, err := s.q.GetFinishedUpload(ctx, info.ID); err == nil {
		return store.Node{ID: done.NodeID}, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return store.Node{}, fmt.Errorf("upload %s: read the finished uploads: %w", info.ID, err)
	}
	if link != nil {
		if err := s.dropTakes(ctx, s.q, link.row.ID, info.Size); err != nil {
			return store.Node{}, err
		}
		ctx = context.WithValue(ctx, dropNameKey{}, info.MetaData[metaUploaderName])
	}
	target, ae := parseUploadMeta(info.MetaData)
	if ae != nil {
		return store.Node{}, ae
	}
	// The type comes from the content, never from what the client declared.
	target.Mime = detectFileMime(info.Storage[filestore.StorageKeyPath], target.Name)
	// Checked before the bytes move, outside a transaction (sending to S3
	// takes a while, and transactions take the write lock), then again in
	// the transaction that creates the node.
	user, err := finishAllowed(ctx, s.q, uploaderID, target)
	if err != nil {
		return store.Node{}, err
	}
	// The file type rules too, as every other way a file appears (#329):
	// a rule set while the bytes arrived, or a rule of the place the
	// upload was resumed for, refuses the file before it moves.
	if err := s.checkFileTypeIn(ctx, s.q, target.SpaceID, target.Name); err != nil {
		s.noteRefusedFinish(ctx, user, target, info.Size, err)
		return store.Node{}, err
	}
	// The quota too, early: a file that no longer fits is refused before
	// it moves to the storage (with S3, the whole file over the network).
	// The check in the node's transaction (finishNode) is the one that
	// decides.
	if err := s.quotaFitsEarly(ctx, user, target, info.Size); err != nil {
		// A replace grown past the quota, or a quota lowered meanwhile:
		// logged as the refusals at the creation are (#277).
		s.noteRefusedFinish(ctx, user, target, info.Size, err)
		return store.Node{}, err
	}
	if sp, err := s.q.GetSpace(ctx, target.SpaceID); err == nil && isMounted(sp) {
		return s.storeMountedUpload(ctx, user, info.ID, info.Storage[filestore.StorageKeyPath], info.Size, target, nil)
	}
	// The upload's data file stays until the node is committed (the
	// storage links or copies it): a failure here keeps the transfer, and
	// no node ever points to an object that was not stored. The intent
	// names the object first, so a crash before the node leaves a row the
	// cleanup finds, not an object nothing points to.
	// The hash comes from the state the chunks left (hashes.go), before
	// the storage adopts the data file.
	sum := s.uploadSum(ctx, info)
	key := uuid.NewString()
	if err := s.beginStoring(ctx, key, info.ID); err != nil {
		return store.Node{}, fmt.Errorf("upload %s: %w", info.ID, err)
	}
	defer s.endStoring(key)
	size, err := s.transferFile(ctx, key, info.Storage[filestore.StorageKeyPath], info.ID)
	// The node's transaction and the cleanup of a failure have their own
	// time, however long the transfer took.
	deadlinesFrom(ctx)(uploadFinishTimeout + 2*s.uploads.net())
	tctx, cancel := context.WithTimeout(ctx, uploadFinishTimeout)
	defer cancel()
	var node store.Node
	var dropped []string // thumbnails of a content replaced in place
	switch {
	case errors.Is(err, storage.ErrTooLarge):
		// A refusal: the upload is deleted, the client gets 413 too_large.
		s.logger.WarnContext(ctx, "upload: the storage refused the file as too large", "upload", info.ID, "size", info.Size)
		err = fmt.Errorf("upload %s: %w", info.ID, errTooLarge)
	case err != nil:
		err = fmt.Errorf("upload %s: store the file: %w", info.ID, err)
	case size != info.Size:
		err = fmt.Errorf("upload %s: stored %d bytes, expected %d", info.ID, size, info.Size)
	default:
		err = s.withTxRetry(tctx, func(q *store.Queries) error {
			user, err := finishAllowed(tctx, q, uploaderID, target)
			if err != nil {
				return err
			}
			if err := s.checkFileTypeIn(tctx, q, target.SpaceID, target.Name); err != nil {
				return err
			}
			node, dropped, err = s.finishNode(tctx, q, user, target, info.Size, key, sum)
			if err != nil {
				return err
			}
			if err := s.recordDrop(tctx, q, info.ID, info.Size, node.ID); err != nil {
				return err
			}
			// The cleanup took the intent (it judged the finish abandoned):
			// the object may be gone, so no node may point to it.
			if n, err := q.DeleteUploadIntent(tctx, key); err != nil {
				return fmt.Errorf("delete the upload intent: %w", err)
			} else if n != 1 {
				return errIntentGone
			}
			return q.InsertFinishedUpload(tctx, store.InsertFinishedUploadParams{
				UploadID: info.ID, UserID: user.ID, NodeID: node.ID, Size: info.Size, FinishedAt: s.now().Unix(),
			})
		})
	}
	if err != nil {
		s.abandonObject(context.WithoutCancel(ctx), key)
	} else {
		s.deleteQueuedBlobs(ctx, dropped)
		s.wakePreviews()
		s.wakeHashes() // a file of the same size may have been queued
	}
	return node, err
}

// quotaFitsEarly is the finish's quota check (checkQuotaAtFinish, with the
// replace as replaceFor reads it now) outside a transaction, before the
// file moves to the storage.
func (s *Server) quotaFitsEarly(ctx context.Context, user store.User, target uploadTarget, size int64) error {
	na, mode, err := replaceFor(ctx, s.q, user, target)
	if err != nil {
		return err
	}
	return s.checkQuotaAtFinish(ctx, s.q, user, target, size, mode, na.Node.Size)
}

// errIntentGone fails a finish whose upload intent the cleanup took; the
// upload is kept and the next request finishes it again under a new key.
var errIntentGone = errors.New("the upload intent is gone")

// beginStoring records that key is about to be stored for the upload: in
// memory (this process sends it), then as an upload intent.
func (s *Server) beginStoring(ctx context.Context, key, uploadID string) error {
	s.uploads.mu.Lock()
	if s.uploads.storing == nil {
		s.uploads.storing = map[string]bool{}
	}
	s.uploads.storing[key] = true
	s.uploads.mu.Unlock()
	// Like the node's transaction, it waits for a busy database.
	ictx, cancel := context.WithTimeout(ctx, uploadFinishTimeout)
	defer cancel()
	err := s.withTxRetry(ictx, func(q *store.Queries) error {
		return q.InsertUploadIntent(ictx, store.InsertUploadIntentParams{ObjectKey: key, UploadID: uploadID, Since: s.now().Unix()})
	})
	if err != nil {
		s.endStoring(key)
		return fmt.Errorf("record the upload intent: %w", err)
	}
	return nil
}

// endStoring forgets that this process sends key; its intent, if still
// there, is abandoned from now on.
func (s *Server) endStoring(key string) {
	s.uploads.mu.Lock()
	defer s.uploads.mu.Unlock()
	delete(s.uploads.storing, key)
}

// isStoring reports whether a finish of this process is storing key.
func (s *Server) isStoring(key string) bool {
	s.uploads.mu.Lock()
	defer s.uploads.mu.Unlock()
	return s.uploads.storing[key]
}

// abandonObject turns the intent of a failed finish into a pending delete,
// in one transaction, then deletes the object if it can. If the transaction
// fails, the intent stays, and the cleanup takes it once this finish ends.
func (s *Server) abandonObject(ctx context.Context, key string) {
	// A cleanup: it runs even when the request's session ended (#352).
	ctx = inflight.Cleanup(ctx)
	dctx, cancel := context.WithTimeout(ctx, uploadFinishTimeout)
	defer cancel()
	if err := s.withTx(dctx, func(q *store.Queries) error { return intentToPendingDelete(dctx, q, key, s.now()) }); err != nil {
		s.logger.ErrorContext(ctx, "upload: queue the delete of an unused object", "key", key, "error", err.Error())
		return
	}
	s.deleteQueuedBlobs(dctx, []string{key})
}

// intentToPendingDelete removes key's upload intent and, if it was there,
// queues the object's delete.
func intentToPendingDelete(ctx context.Context, q *store.Queries, key string, now time.Time) error {
	n, err := q.DeleteUploadIntent(ctx, key)
	if err != nil || n == 0 {
		return err
	}
	return q.InsertPendingBlobDelete(ctx, store.InsertPendingBlobDeleteParams{ObjectKey: key, Since: now.Unix()})
}

// finishAllowed checks, from a fresh read (the session was read when the
// PATCH started, maybe hours ago), that the uploader may still add the file
// to the target folder, and returns them.
func finishAllowed(ctx context.Context, q *store.Queries, userID int64, target uploadTarget) (store.User, error) {
	user, err := q.GetUserByID(ctx, userID)
	if err := uploaderStillAllowed(user, err); err != nil {
		return user, err
	}
	user = RequestPerson(ctx, user)
	fa, err := accessFolder(ctx, q, user, target.SpaceID, target.ParentID)
	if err != nil {
		return user, err
	}
	if ae := uploadAllowed(fa); ae != nil {
		return user, ae
	}
	return user, nil
}

// storageServes returns an error wrapping storage.ErrUnavailable while the
// storage is out of service (S3 keys unreadable): an upload started then
// could not be finished. It does not contact S3.
func (s *Server) storageServes() error {
	if u, ok := s.currentStorage().(storage.Unavailable); ok {
		return u.Delete(context.Background(), "")
	}
	return nil
}

// uploaderStillAllowed decides from a fresh read of the uploader (user,
// err from GetUserByID) whether they may still finish an upload: 404 if
// they were deleted, 403 if they were disabled.
func uploaderStillAllowed(user store.User, err error) error {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return errNodeNotFound
	case err != nil:
		return fmt.Errorf("get uploader: %w", err)
	case user.Disabled:
		return errUploadForbidden
	}
	return nil
}

// finishRetryDelay is the pause between two tries of a finish that found
// the database busy.
const finishRetryDelay = 200 * time.Millisecond

// withTxRetry runs fn in a transaction like withTx, trying again while the
// database is busy (another writer held it past busy_timeout), until ctx
// ends. Only the finish uses it: losing its transaction costs a transfer.
func (s *Server) withTxRetry(ctx context.Context, fn func(q *store.Queries) error) error {
	for {
		err := s.withTx(ctx, fn)
		if !isBusy(err) {
			return err
		}
		s.logger.WarnContext(ctx, "upload: database busy, finishing again", "error", err.Error())
		select {
		case <-ctx.Done():
			return err
		case <-time.After(finishRetryDelay):
		}
	}
}

// isBusy reports whether err is SQLite's "database is busy" or "locked".
func isBusy(err error) bool {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return false
	}
	code := se.Code() & 0xff // extended codes keep the primary code in the low byte
	return code == sqlite3.SQLITE_BUSY || code == sqlite3.SQLITE_LOCKED
}

// transferFile moves the finished file at path into the storage under key:
// adopted without a copy when the storage can (local), otherwise sent with
// Put (S3), cancelled when the storage reads nothing of it for
// uploadFinishIdle (errTransferStalled, which wraps storage.ErrUnavailable:
// the upload is kept), or after uploadFinishCap.
//
// The write goes through the Holder's gate (beginWrite): during the freeze
// of a storage move it waits, then goes to the storage the switch set; the
// freeze waits for a transfer already running. The commit that names the
// key comes after the release: the move's last pass copies the keys
// announced in upload_intents (beginStoring, before this call).
func (s *Server) transferFile(ctx context.Context, key, path, uploadID string) (int64, error) {
	st, release, err := s.beginWrite(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	if a, ok := st.(storage.Adopter); ok {
		actx, cancel := context.WithTimeout(ctx, uploadFinishTimeout)
		defer cancel()
		return a.Adopt(actx, key, path)
	}
	f, err := os.Open(path) //nolint:gosec // path is the upload's data file, set by tusd's filestore
	if err != nil {
		return 0, err
	}
	defer f.Close() //nolint:errcheck // read only
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	idle := s.uploads.idle()
	wctx, progress, stop := watchProgress(ctx, idle, 2*s.uploads.net(), deadlinesFrom(ctx))
	defer stop()
	n, err := st.Put(wctx, key, &progressFile{f: f, size: fi.Size(), progress: progress})
	if err != nil {
		switch cause := context.Cause(wctx); {
		case errors.Is(cause, errTransferStalled):
			s.logger.WarnContext(ctx, "upload: the storage read nothing of the file for "+idle.String()+
				"; the transfer is cancelled, the upload is kept and the client's next request sends it again",
				"upload", uploadID, "size", fi.Size())
			return 0, errors.Join(cause, err)
		case errors.Is(cause, errTransferCapped):
			s.logger.WarnContext(ctx, "upload: the transfer to the storage took longer than "+uploadFinishCap.String()+
				"; it is cancelled, the upload is kept", "upload", uploadID, "size", fi.Size())
			return 0, errors.Join(cause, err)
		}
	}
	return n, err
}

var (
	errTransferStalled = fmt.Errorf("%w: the transfer to the storage made no progress", storage.ErrUnavailable)
	errTransferCapped  = fmt.Errorf("%w: the transfer to the storage took too long", storage.ErrUnavailable)
)

// watchProgress returns a context cancelled with errTransferStalled once
// progress was not called for idle, or with errTransferCapped after
// uploadFinishCap; progress also pushes the request's deadlines to idle +
// margin from now, past the moment a stalled transfer is cancelled. stop releases it.
func watchProgress(ctx context.Context, idle, margin time.Duration, push func(time.Duration)) (context.Context, func(), func()) {
	wctx, cancel := context.WithCancelCause(ctx)
	wctx, cancelCap := context.WithTimeoutCause(wctx, uploadFinishCap, errTransferCapped)
	var last, pushed atomic.Int64
	start := time.Now().UnixNano()
	last.Store(start)
	pushed.Store(start)
	push(idle + margin)
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(max(idle/8, time.Millisecond))
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-wctx.Done():
				return
			case <-t.C:
				if time.Since(time.Unix(0, last.Load())) >= idle {
					cancel(errTransferStalled)
					return
				}
			}
		}
	}()
	progress := func() {
		now := time.Now().UnixNano()
		last.Store(now)
		// Deadlines are pushed at most once a second, not on every read.
		if p := pushed.Load(); now-p >= int64(time.Second) && pushed.CompareAndSwap(p, now) {
			push(idle + margin)
		}
	}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			close(done)
			cancelCap()
			cancel(nil)
		})
	}
	return wctx, progress, stop
}

// progressFile is the finished upload's file as the storage reads it: every
// read counts as progress. It keeps what storage.S3 needs to send it in
// parts read in place: its length (Len) and io.ReaderAt.
type progressFile struct {
	f        *os.File
	size     int64
	progress func()
}

// Sent counts the bytes S3 sends as progress (storage.SendReporter): a
// part is read at once, then sent for as long as the line takes.
func (p *progressFile) Sent(int) { p.progress() }

func (p *progressFile) Read(b []byte) (int, error) {
	n, err := p.f.Read(b)
	if n > 0 {
		p.progress()
	}
	return n, err
}

func (p *progressFile) ReadAt(b []byte, off int64) (int, error) {
	n, err := p.f.ReadAt(b, off)
	if n > 0 {
		p.progress()
	}
	return n, err
}

// Len is the file's size (it is read from its start).
func (p *progressFile) Len() int { return int(p.size) }

// deadlinesKey carries, in a request's context, the function that pushes
// its read and write deadlines (deadlinePusher).
type deadlinesKey struct{}

func withDeadlines(ctx context.Context, push func(time.Duration)) context.Context {
	return context.WithValue(ctx, deadlinesKey{}, push)
}

// deadlinesFrom returns the deadline pusher of ctx's request, or one that
// does nothing.
func deadlinesFrom(ctx context.Context) func(time.Duration) {
	if push, ok := ctx.Value(deadlinesKey{}).(func(time.Duration)); ok {
		return push
	}
	return func(time.Duration) {}
}

// deadlinePusher returns a function that moves the read and write deadlines
// of the request behind rc to d from now: a finish that takes minutes still
// sends its answer.
func (s *Server) deadlinePusher(rc *http.ResponseController) func(time.Duration) {
	return func(d time.Duration) {
		at := time.Now().Add(d)
		if err := rc.SetWriteDeadline(at); err != nil && !errors.Is(err, http.ErrNotSupported) {
			s.logger.Warn("upload: cannot extend the write deadline", "error", err.Error())
		}
		if err := rc.SetReadDeadline(at); err != nil && !errors.Is(err, http.ErrNotSupported) {
			s.logger.Warn("upload: cannot extend the read deadline", "error", err.Error())
		}
	}
}

// setFinishing marks an upload as being finished (HEAD answers busy at
// once) or not.
func (s *Server) setFinishing(id string, on bool) {
	s.uploads.mu.Lock()
	defer s.uploads.mu.Unlock()
	pending, err := s.pendingLocked()
	if err != nil {
		return
	}
	if p := pending[id]; p != nil {
		p.finishing = on
	}
}

// isFinishing reports whether a finish of upload id is running.
func (s *Server) isFinishing(id string) bool {
	s.uploads.mu.Lock()
	defer s.uploads.mu.Unlock()
	p := s.uploads.pending[id]
	return p != nil && p.finishing
}

// storageRetryAfter is the Retry-After of an upload answered 503
// storage_unavailable: the client finishes it again later.
const storageRetryAfter = "30"

// writeFinishBusy answers a request for an upload whose finish is running:
// 503 busy, to ask again in 5 seconds.
func writeFinishBusy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	writeError(w, http.StatusServiceUnavailable, "busy", "This upload is being finished. Try again in a few seconds.")
}

// answerFinished answers a HEAD or PATCH for an upload that is gone because
// it finished (finished_uploads), like the finish did: HEAD 200 and PATCH
// 204 with its offset at its length and Orrby-Node-Id; a PATCH at another
// offset gets 409, and the client asks with HEAD. It reports false, and
// writes nothing, if the caller finished no such upload.
func (s *Server) answerFinished(w http.ResponseWriter, r *http.Request, sess *session, id string) bool {
	if !uploadIDPattern.MatchString(id) {
		return false
	}
	done, err := s.q.GetFinishedUpload(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		// Not "no such upload": a 404 makes the client send the file again.
		s.logger.ErrorContext(r.Context(), "upload: read the finished uploads", "upload", id, "error", err.Error())
		writeBusy(w)
		return true
	}
	mine, err := s.finishedBy(r.Context(), sess, id, done.UserID)
	if err != nil {
		writeBusy(w)
		return true
	}
	if !mine {
		return false
	}
	length := strconv.FormatInt(done.Size, 10)
	h := w.Header()
	h.Set("Tus-Resumable", "1.0.0")
	h.Set("Cache-Control", "no-store")
	h.Set("Upload-Offset", length)
	switch {
	case r.Method == http.MethodHead:
		h.Set("Upload-Length", length)
		setFinishedHeader(h, r, done.NodeID)
		w.WriteHeader(http.StatusOK)
	case r.Header.Get("Upload-Offset") == length:
		setFinishedHeader(h, r, done.NodeID)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusConflict, "conflict", "This upload already finished: ask for its state with HEAD.")
	}
	return true
}

// uploadStorageReady reports whether new uploads and their bytes may come:
// not while the storage's keys cannot be read.
func (s *Server) uploadStorageReady() bool {
	if h, ok := s.storage.(*storage.Holder); ok {
		if _, st := h.Current(); !storageServes(st) {
			return false
		}
	}
	return s.storageServes() == nil
}

// removeUploadFiles deletes an upload's data and info files and its hash
// state, if still there.
func removeUploadFiles(info tusd.FileInfo) {
	for _, k := range []string{filestore.StorageKeyPath, filestore.StorageKeyInfoPath} {
		if p := info.Storage[k]; p != "" {
			_ = os.Remove(p)
		}
	}
	if p := info.Storage[filestore.StorageKeyPath]; p != "" {
		removeUploadHash(p)
	}
}

// dropUpload deletes a finished or refused upload, and syncs the upload
// folder so a power cut cannot bring back an upload whose node exists.
func (s *Server) dropUpload(info tusd.FileInfo) {
	removeUploadFiles(info)
	s.forgetUpload(info.ID)
	if d, err := os.Open(s.uploadDir); err == nil {
		if err := d.Sync(); err != nil {
			s.logger.Warn("upload: sync the upload folder", "error", err.Error())
		}
		_ = d.Close()
	}
}

// CleanUploads deletes the unfinished uploads that received nothing for
// more than maxAge (a big upload on a slow line is still writing),
// now and then every interval, until ctx is done. A complete upload whose
// finish is blocked (S3 down) is kept for uploadFinishCap instead: its bytes
// are all there, and the client keeps asking for the finish. Not one whose
// whole file came in its creation request: sending it again costs little, and
// a kept one its client never takes back would hold its place for days.
func (s *Server) CleanUploads(ctx context.Context, every, maxAge time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		s.CleanUploadsOnce(ctx, maxAge)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// uploadKeptFor is how long after its last write an upload is kept: maxAge
// for one still receiving bytes, at least uploadFinishCap for a complete one
// (all its bytes are here; only its finish into the storage is missing),
// maxAge again for a complete one whose whole file came in its creation
// request (metaWholeInCreation).
func uploadKeptFor(info tusd.FileInfo, maxAge time.Duration) time.Duration {
	if bytesAllHere(info) && info.MetaData[metaWholeInCreation] == "" {
		return max(maxAge, uploadFinishCap)
	}
	return maxAge
}

// bytesAllHere reports whether the data file of a stored upload holds all
// its bytes. The .info file does not follow the offset (the file store
// reads it from the data file's size), so the size on disk decides.
func bytesAllHere(info tusd.FileInfo) bool {
	if info.SizeIsDeferred {
		return false
	}
	st, err := os.Stat(info.Storage[filestore.StorageKeyPath])
	return err == nil && st.Size() == info.Size
}

// CleanUploadsOnce is one run of CleanUploads (the scheduler's hourly task).
func (s *Server) CleanUploadsOnce(ctx context.Context, maxAge time.Duration) {
	s.cleanUploads(ctx, maxAge)
}

func (s *Server) cleanUploads(ctx context.Context, maxAge time.Duration) {
	s.cleanBlobs(ctx)
	if s.uploadDir == "" {
		return
	}
	var expired []tusd.FileInfo
	links := map[int64]linkKeeps{}
	err := s.eachUpload(func(info tusd.FileInfo, lastWrite time.Time) {
		// Finished, but Orrby stopped before deleting it: its node is there.
		_, ferr := s.q.GetFinishedUpload(ctx, info.ID)
		if ferr == nil || s.now().Sub(lastWrite) > uploadKeptFor(info, maxAge) ||
			!s.dropUploadKept(ctx, links, info, lastWrite) {
			expired = append(expired, info)
		}
	})
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) && ctx.Err() == nil {
			s.logger.Error("clean uploads", "error", err.Error())
		}
		return
	}
	n := 0
	for _, info := range expired {
		if s.removeUpload(ctx, info) {
			n++
		}
	}
	if n > 0 {
		s.logger.Info("deleted expired uploads", "count", n)
	}
	s.cleanUploadHashes()
	s.abortStaleParts(ctx)
}

// staleAborter is a storage that keeps abandoned partial uploads (S3's
// multipart uploads) and can abort them.
type staleAborter interface {
	AbortStale(ctx context.Context, olderThan time.Duration) (int, error)
}

// beginWrite lets one write of the managed storage begin through the
// Holder's gate (storage.Holder.BeginWrite): it waits while a storage move
// freezes the writes, then returns the storage to write to and release, to
// call once the write is over. Between the two, the caller writes only to
// the returned storage, never through s.storage (it would wait for itself
// during a freeze). A server whose storage is not a Holder (tests) writes
// to it directly.
//
// Every write that captured the storage itself goes through here
// (transferFile, AddonBlobPut, rollSweepMarker); currentStorage is never
// followed by a write (TestCurrentStorageReadOnly).
func (s *Server) beginWrite(ctx context.Context) (storage.Storage, func(), error) {
	if h, ok := s.storage.(*storage.Holder); ok {
		return h.BeginWrite(ctx)
	}
	return s.storage, func() {}, nil
}

// objectTooLarge reports whether an object of size bytes is over the
// largest object of the managed storage (S3), or, while a storage move to
// S3 has not switched, over the target's (storage.S3MaxObjectSize): the
// move copies every object there, and one the target cannot hold would
// stop it (1.10.0). An error reading the move counts as a move to S3, the
// closed answer. The database is read only for a size the target refuses.
func (s *Server) objectTooLarge(ctx context.Context, size int64) bool {
	if m, ok := s.currentStorage().(maxObjectSizer); ok && size > m.MaxObjectSize() {
		return true
	}
	if size <= storage.S3MaxObjectSize {
		return false
	}
	m, open, err := s.moveBeforeSwitch(ctx)
	return open && (err != nil || m.TargetKind == storage.KindS3)
}

// currentStorage is the storage behind the holder, if there is one.
// Reads only (Open, Stat, its type): a write takes the gate (beginWrite).
func (s *Server) currentStorage() storage.Storage {
	if h, ok := s.storage.(*storage.Holder); ok {
		cur, _ := h.Current()
		return cur
	}
	return s.storage
}

// abortStaleParts aborts the S3 multipart uploads that no Put is sending and
// that are older than storage.StaleUploadAge: what a crash, or S3 down during
// an abort, left behind. The age is not the cleanup's maxAge (how long an
// unfinished upload waits for its client): a finish may send to S3 for up to
// uploadFinishCap, and its parts must not be aborted meanwhile.
func (s *Server) abortStaleParts(ctx context.Context) {
	a, ok := s.currentStorage().(staleAborter)
	if !ok {
		return
	}
	n, err := a.AbortStale(ctx, storage.StaleUploadAge(uploadFinishCap))
	if err != nil && ctx.Err() == nil {
		s.logger.Warn("abort stale S3 uploads", "error", err.Error())
	}
	if n > 0 {
		s.logger.Info("aborted stale S3 uploads", "count", n)
	}
}

// removeUpload deletes an upload under its lock, so a running request
// stops first.
func (s *Server) removeUpload(ctx context.Context, info tusd.FileInfo) bool {
	return s.underUploadLock(ctx, info.ID, func() {
		removeUploadFiles(info)
		s.forgetUpload(info.ID)
	})
}

// underUploadLock runs fn under the lock of upload id, waiting at most
// uploadLockTimeout for it; false, without running fn, if it did not get it.
func (s *Server) underUploadLock(ctx context.Context, id string, fn func()) bool {
	lock, err := s.uploads.init().NewLock(id)
	if err != nil {
		return false
	}
	lctx, cancel := context.WithTimeout(ctx, uploadLockTimeout)
	defer cancel()
	if err := lock.Lock(lctx, func() {}); err != nil {
		return false
	}
	defer lock.Unlock() //nolint:errcheck // the memory locker never fails
	fn()
	return true
}

// tusdLogHandler passes tusd's records (golang.org/x/exp/slog) to Orrby's
// logger, from Warn up: tusd logs every request at Info, which the request
// log already covers.
type tusdLogHandler struct{ h slog.Handler }

func (t tusdLogHandler) Enabled(ctx context.Context, l expslog.Level) bool {
	return l >= expslog.LevelWarn && t.h.Enabled(ctx, slog.Level(l))
}

func (t tusdLogHandler) Handle(ctx context.Context, r expslog.Record) error {
	nr := slog.NewRecord(r.Time, slog.Level(r.Level), "tusd: "+r.Message, r.PC)
	r.Attrs(func(a expslog.Attr) bool {
		nr.AddAttrs(redactAttr(slog.Any(a.Key, a.Value.Any())))
		return true
	})
	return t.h.Handle(ctx, nr)
}

func (t tusdLogHandler) WithAttrs(attrs []expslog.Attr) expslog.Handler {
	as := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		as[i] = redactAttr(slog.Any(a.Key, a.Value.Any()))
	}
	return tusdLogHandler{t.h.WithAttrs(as)}
}

func (t tusdLogHandler) WithGroup(name string) expslog.Handler {
	return tusdLogHandler{t.h.WithGroup(name)}
}

// targetsMounted reports whether an upload's metadata names a mounted space
// (an unknown or invalid space is judged later, like any other).
func (s *Server) targetsMounted(ctx context.Context, meta tusd.MetaData) bool {
	id, err := strconv.ParseInt(meta["spaceId"], 10, 64)
	if err != nil {
		return false
	}
	sp, err := s.q.GetSpace(ctx, id)
	return err == nil && isMounted(sp)
}
