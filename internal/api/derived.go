package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/files"
	"github.com/quelquun667/orrby/internal/quota"
	"github.com/quelquun667/orrby/internal/tools"
)

// A derived file is a file an addon makes from another one on a person's
// request (a conversion, #229): stored next to it, as that person, with
// the rights and the quota of an upload. The original is never changed.

// Errors of AddDerivedFile, besides ErrNoFile and ErrNoRoom.
var (
	// ErrDerivedForbidden: the person may no longer read the original or
	// add a file to its folder (or the account was disabled).
	ErrDerivedForbidden = errors.New("api: not allowed to add this file")
	// ErrDerivedQuota: the file would not fit in the quota.
	ErrDerivedQuota = errors.New("api: the quota would be exceeded")
	// ErrDerivedTooLarge: the file is larger than the caller's cap.
	ErrDerivedTooLarge = errors.New("api: the file is larger than its limit")
)

// DerivedFile asks for a new file next to an existing one.
type DerivedFile struct {
	// UserID is the person who asked: the file is added as them.
	UserID int64
	// NextTo is the live file the new one is made from; it goes in the
	// same folder.
	NextTo string
	// Name is the wanted name; a taken name becomes "name (2).ext".
	Name string
	// Key names the request once and for all ("convert:task:12"): a second
	// call with the same key returns the file the first one made, and the
	// partial data of an interrupted call is found by it (DiscardDerived).
	Key string
	// MaxSize caps the content; 0: no cap but the quota.
	MaxSize int64
	// Estimate is the expected size, checked against the free disk and the
	// quota before anything is written.
	Estimate int64
}

// derivedPartPath is where the content of key is written before it is
// stored: in the upload folder, on the disk of the data.
func (s *Server) derivedPartPath(key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(s.uploadDir, "derived-"+hex.EncodeToString(sum[:16])+".part")
}

// DiscardDerived removes the partial data an interrupted AddDerivedFile
// with key left. Safe to call when there is none.
func (s *Server) DiscardDerived(key string) error {
	err := os.Remove(s.derivedPartPath(key))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// QuotaLeft returns how many bytes userID may still add next to the live
// file nodeID: limited false when no quota applies (none set, or a mounted
// space). ErrNoFile when the file is gone or userID may not see it,
// ErrDerivedForbidden when they may not add a file to its folder.
func (s *Server) QuotaLeft(ctx context.Context, userID int64, nodeID string) (left int64, limited bool, err error) {
	user, target, err := s.derivedTarget(ctx, s.q, DerivedFile{UserID: userID, NextTo: nodeID})
	if err != nil {
		return 0, false, err
	}
	return quotaLeftIn(ctx, s.q, user.ID, target.SpaceID)
}

// quotaLeftIn is what userID may still add to spaceID.
func quotaLeftIn(ctx context.Context, q *store.Queries, userID, spaceID int64) (int64, bool, error) {
	sp, err := q.GetSpace(ctx, spaceID)
	if err != nil {
		return 0, false, fmt.Errorf("read space %d: %w", spaceID, err)
	}
	quotaUserID := quotaUserFor(sp, userID)
	if quotaUserID == 0 {
		return 0, false, nil
	}
	st, err := quota.Load(ctx, q, quota.SubjectOfKey(quotaUserID))
	if err != nil {
		return 0, false, err
	}
	left, limited := st.Room(st.Used)
	return left, limited, nil
}

// derivedTarget checks, from fresh reads, that d.UserID may still read
// d.NextTo and add a file to its folder, and returns the folder.
func (s *Server) derivedTarget(ctx context.Context, q *store.Queries, d DerivedFile) (store.User, uploadTarget, error) {
	user, err := q.GetUserByID(ctx, d.UserID)
	if err := uploaderStillAllowed(user, err); err != nil {
		return user, uploadTarget{}, derivedError(err)
	}
	user = RequestPerson(ctx, user)
	n, _, ok, err := s.NodeLevel(ctx, d.UserID, d.NextTo)
	if err != nil {
		return user, uploadTarget{}, err
	}
	if !ok || !liveFile(n) {
		return user, uploadTarget{}, ErrNoFile
	}
	target := uploadTarget{SpaceID: n.SpaceID, ParentID: n.ParentID.String, Name: d.Name}
	if _, err := finishAllowed(ctx, q, d.UserID, target); err != nil {
		return user, target, derivedError(err)
	}
	if err := s.checkFileTypeIn(ctx, q, target.SpaceID, target.Name); err != nil {
		return user, target, derivedError(err)
	}
	return user, target, nil
}

// derivedError sorts the refusals of the upload checks for the addons.
func derivedError(err error) error {
	var ae *apiError
	if !errors.As(err, &ae) {
		return err
	}
	switch {
	case ae == errFileTypeBlocked:
		return fmt.Errorf("%w: %w", ErrFileTypeBlocked, err)
	case ae == errQuotaExceeded || ae == errDiskFull || ae.code == "quota_exceeded":
		return fmt.Errorf("%w: %w", ErrDerivedQuota, err)
	case ae.status == http.StatusNotFound:
		return fmt.Errorf("%w: %w", ErrNoFile, err)
	case ae.status == http.StatusForbidden:
		return fmt.Errorf("%w: %w", ErrDerivedForbidden, err)
	}
	return err
}

// derivedRoomEvery is how often a derived file's write checks the free
// disk again, in bytes written: a conversion may write gigabytes after the
// check of its estimate.
const derivedRoomEvery = 64 << 20

// capWriter writes to w up to limit bytes, then fails with over. With
// room, every `every` bytes it asks room for the next `every` and fails
// with its error (ErrNoRoom).
type capWriter struct {
	w     io.Writer
	n     int64
	limit int64
	over  error
	room  func(size int64) error
	every int64
	next  int64
}

func (c *capWriter) Write(p []byte) (int, error) {
	if c.n+int64(len(p)) > c.limit {
		return 0, c.over
	}
	if c.room != nil && c.n >= c.next {
		if err := c.room(c.every); err != nil {
			return 0, err
		}
		c.next = c.n + c.every
	}
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// AddDerivedFile writes what produce writes into a new file next to
// d.NextTo, as d.UserID, and returns it. Checked before produce runs: the
// person may read the original and add a file to its folder, the free disk
// and the quota hold d.Estimate. While it writes, the content is cut at
// d.MaxSize (ErrDerivedTooLarge) and at what is left of the quota
// (ErrDerivedQuota). Then, in the transaction that creates the file, the
// rights and the quota are checked again. Nothing is created when produce
// fails, and its partial data is removed.
func (s *Server) AddDerivedFile(ctx context.Context, d DerivedFile, produce func(w io.Writer) error) (store.Node, error) {
	if d.Key == "" || files.ValidateName(d.Name) != "" {
		return store.Node{}, fmt.Errorf("api: derived file: bad key or name %q", d.Name)
	}
	if done, err := s.q.GetFinishedUpload(ctx, d.Key); err == nil {
		return store.Node{ID: done.NodeID}, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return store.Node{}, fmt.Errorf("derived file: read the finished files: %w", err)
	}
	user, target, err := s.derivedTarget(ctx, s.q, d)
	if err != nil {
		return store.Node{}, err
	}
	limit := d.MaxSize
	if limit <= 0 {
		limit = tools.DefaultMaxOutput
	}
	over := ErrDerivedTooLarge
	left, limited, err := quotaLeftIn(ctx, s.q, user.ID, target.SpaceID)
	if err != nil {
		return store.Node{}, err
	}
	if limited && (left < d.Estimate || left == 0) {
		return store.Node{}, ErrDerivedQuota
	}
	if limited && left < limit {
		limit, over = left, ErrDerivedQuota
	}
	if err := s.DiskRoom(max(d.Estimate, 1)); err != nil {
		return store.Node{}, err
	}

	path := s.derivedPartPath(d.Key)
	defer func() { _ = os.Remove(path) }()
	s.uploads.mu.Lock()
	if s.uploads.derived == nil {
		s.uploads.derived = map[string]int64{}
	}
	s.uploads.derived[path] = d.Estimate
	s.uploads.mu.Unlock()
	defer func() {
		s.uploads.mu.Lock()
		delete(s.uploads.derived, path)
		s.uploads.mu.Unlock()
	}()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) //nolint:gosec // a name of ours, in the upload folder
	if err != nil {
		return store.Node{}, fmt.Errorf("derived file: create the part: %w", err)
	}
	h := sha256.New()
	every := s.uploads.derivedRoomEvery
	if every <= 0 {
		every = derivedRoomEvery
	}
	// The estimate was checked above: the next check comes after it.
	cw := &capWriter{w: io.MultiWriter(f, h), limit: limit, over: over, room: s.DiskRoom, every: every, next: max(d.Estimate, every)}
	err = produce(cw)
	if cerr := f.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("derived file: write the part: %w", cerr)
	}
	if err != nil {
		if errors.Is(err, over) {
			return store.Node{}, over
		}
		return store.Node{}, err
	}
	target.Mime = detectFileMime(path, target.Name)
	sum := hex.EncodeToString(h.Sum(nil))

	if sp, err := s.q.GetSpace(ctx, target.SpaceID); err == nil && isMounted(sp) {
		// The original's read right is checked again with the rest.
		node, err := s.storeMountedUpload(ctx, user, d.Key, path, cw.n, target, func(tctx context.Context, q *store.Queries) error {
			_, _, err := s.derivedTarget(tctx, q, d)
			return err
		})
		return node, derivedError(err)
	}
	key := uuid.NewString()
	if err := s.beginStoring(ctx, key, d.Key); err != nil {
		return store.Node{}, fmt.Errorf("derived file: %w", err)
	}
	defer s.endStoring(key)
	size, err := s.transferFile(ctx, key, path, d.Key)
	tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), uploadFinishTimeout)
	defer cancel()
	var node store.Node
	switch {
	case err != nil:
		err = fmt.Errorf("derived file: store: %w", err)
	case size != cw.n:
		err = fmt.Errorf("derived file: stored %d bytes, wrote %d", size, cw.n)
	default:
		err = s.withTxRetry(tctx, func(q *store.Queries) error {
			u, fresh, err := s.derivedTarget(tctx, q, d)
			if err != nil {
				return err
			}
			fresh.Mime = target.Mime
			if err := s.checkQuotaAtFinish(tctx, q, u, fresh, size, replaceNothing, 0); err != nil {
				return err
			}
			node, err = createNode(tctx, q, newNode{
				SpaceID: fresh.SpaceID, ParentID: fresh.ParentID, Name: fresh.Name,
				Rename: true, Size: size, Mime: fresh.Mime, ObjectKey: key, SHA256: sum,
				UserID: u.ID, Now: s.now(),
			})
			if err != nil {
				return err
			}
			if n, err := q.DeleteUploadIntent(tctx, key); err != nil {
				return fmt.Errorf("delete the upload intent: %w", err)
			} else if n != 1 {
				return errIntentGone
			}
			return q.InsertFinishedUpload(tctx, store.InsertFinishedUploadParams{
				UploadID: d.Key, UserID: u.ID, NodeID: node.ID, Size: size, FinishedAt: s.now().Unix(),
			})
		})
	}
	if err != nil {
		s.abandonObject(context.WithoutCancel(ctx), key)
		return store.Node{}, derivedError(err)
	}
	s.wakePreviews()
	s.wakeHashes()
	return node, nil
}

// ConvertMedia converts the current version of the file nodeID through the
// Tools service and writes the result to w as it comes. No access is
// checked: AddDerivedFile does it, around it.
func (s *Server) ConvertMedia(ctx context.Context, nodeID string, o tools.ConvertOptions, w io.Writer) error {
	g, err := s.toolGrant(ctx, nodeID)
	if err != nil {
		return err
	}
	return s.tools.Convert(ctx, g, o, w)
}
