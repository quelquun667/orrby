package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tus/tusd/v2/pkg/filestore"
	tusd "github.com/tus/tusd/v2/pkg/handler"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/files"
	"github.com/quelquun667/orrby/internal/reserve"
	"github.com/quelquun667/orrby/internal/sharing"
)

// Drop links (v0.5, #246): anyone who holds the link uploads files into its
// folder, without an account and without seeing what the folder holds.
//
// The uploads go through the very tus handler and checks of /upload
// (upload.go), with the link's creator's rights: the visitor's requests are
// /public/{token}/upload[/{id}], behind linkHeaders and requireLink, so the
// link is checked again at every request (POST, HEAD, PATCH and DELETE): a
// link disabled, expired, broken, at its limit of files or whose folder is
// in the trash answers 404 link_unavailable. The finish checks it again in
// the transaction that creates the node (recordDrop).
//
// An upload made under a link keeps the link's id in its metadata
// (metaLink, set by the server whatever the client sent): it is continued,
// read or cancelled only through that link (sharing.MayResume), never
// through another link nor through /upload; and an upload of /upload has no
// link id, so no link reaches it. Its upload id (128 random bits) is only
// ever sent to the visitor that created it.
//
// The answers never give a node id: the end of an upload answers
// Orrby-Upload-Complete: 1 instead of Orrby-Node-Id. Refusals carry the same
// JSON error body as /upload: too_large (the link's maxFileBytes, or the
// storage's largest object), quota_exceeded (the space owner's quota, or the
// server's disk, told as the quota), rate_limited.

const (
	// headerUploadComplete replaces Orrby-Node-Id on a drop link's upload.
	headerUploadComplete = "Orrby-Upload-Complete"
	// The uploads a drop link's visitors start, in dropWindow (security
	// review #329). All three limiters (auth.Limiter) track at most
	// limiterMaxKeys keys plus a fixed sketch, about 2.5 MiB each at most;
	// a full one answers 429 rate_limited with Retry-After until its window
	// ends, and a key past the table is counted in the sketch, never less
	// than its own attempts.
	//
	// dropMaxPerIP per address (limitIP: an IPv6 one by its /64), for all
	// links: every creation counts, refused ones included (a 413 too, or
	// the quota could be searched for free), except the malformed ones
	// (sharing.RefundsCreation).
	//
	// dropMaxPerNetLink per network (limitNet: an IPv6 one by its /48) on
	// one link, counted like the above: what one client may take of a link.
	//
	// dropMaxPerLink per link, from every address, counting only the
	// creations accepted (sharing.CountsForLink), which the link's files,
	// its unfinished uploads and the quota bound too: refusals cost the
	// server nothing, so one address cannot close a link to the other
	// visitors by sending refused ones. Closing it takes dropMaxPerLink
	// accepted uploads from dropMaxPerLink/dropMaxPerNetLink (5) networks,
	// while one visitor keeps the dropMaxPerNetLink an hour had before.
	dropMaxPerLink    = 300
	dropMaxPerNetLink = 60
	dropMaxPerIP      = 120
	dropWindow        = time.Hour
	// receivedPage is the size of a page of GET /links/{id}/received.
	receivedPage = 100
)

// errDropTooLarge refuses a file over the link's maxFileBytes.
var errDropTooLarge = &apiError{status: http.StatusRequestEntityTooLarge, code: "too_large",
	message: "This file is larger than this link accepts."}

type dropCtxKey struct{}

// dropNameKey carries what the visitor typed in "Your name" to the finish's
// transaction (recordDrop).
type dropNameKey struct{}

// dropOf is the drop link whose visitor made this request, nil on /upload.
func dropOf(ctx context.Context) *linkView {
	v, _ := ctx.Value(dropCtxKey{}).(*linkView)
	return v
}

// dropError turns a refusal of sharing.MayDrop into its answer.
func dropError(err error) error {
	switch {
	case errors.Is(err, sharing.ErrTooLarge):
		return errDropTooLarge
	case errors.Is(err, sharing.ErrUnavailable):
		return errLinkUnavailable
	}
	return err
}

// publicUpload is the tus endpoint of a drop link,
// /public/{token}/upload[/{id}]: requireLink has resolved an active link.
func (s *Server) publicUpload(w http.ResponseWriter, r *http.Request) {
	v := linkOf(r)
	if sharing.Kind(v.row.Kind) != sharing.Drop {
		s.writeTxError(w, r, errLinkUnavailable)
		return
	}
	if s.tus == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Uploads are unavailable on this server.")
		return
	}
	method := r.Method
	if m := r.Header.Get("X-HTTP-Method-Override"); method == http.MethodPost && m != "" {
		method = strings.ToUpper(m)
	}
	base := "/api/v1/public/" + chi.URLParam(r, "token") + "/upload"
	var hits []limitHit
	if method == http.MethodPost && strings.Trim(strings.TrimPrefix(r.URL.Path, base), "/") == "" {
		ip := s.clientIP(r)
		hits = []limitHit{
			{l: s.dropByIP, key: limitIP(ip)},
			{l: s.dropByNetLink, key: netTargetKey(limitNet(ip), v.row.ID)},
			{l: s.dropByLink, key: strconv.FormatInt(v.row.ID, 10)},
		}
		if ok, wait := hitAll(hits); !ok {
			writeRateLimited(w, wait)
			return
		}
		// A malformed creation gives every try back
		// (sharing.RefundsCreation); any other one that is not accepted
		// gives back the link's (sharing.CountsForLink).
		sw := &statusSeen{ResponseWriter: w}
		w = sw
		defer func() {
			switch {
			case sharing.RefundsCreation(sw.status):
				undoAll(hits)
			case !sharing.CountsForLink(sw.status):
				undoAll(hits[2:])
			}
		}()
	}
	ctx := context.WithValue(r.Context(), dropCtxKey{}, &v)
	http.StripPrefix(base, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.serveTus(s.tus, w, r, v.row.CreatedBy, v.row.ID, base+"/")
	})).ServeHTTP(w, r.WithContext(ctx))
}

// statusSeen keeps the status code a handler wrote (200 if none).
type statusSeen struct {
	http.ResponseWriter
	status int
}

func (w *statusSeen) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusSeen) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the connection.
func (w *statusSeen) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// errDropName is what a visitor is told of every name its link's folder
// refuses, whatever the reason.
var errDropName = &apiError{status: http.StatusUnprocessableEntity, code: "validation",
	message: "This file name cannot be used.", fields: map[string]string{"name": auth.FieldInvalid}}

// dropFolderError is what a visitor is told when its creator's check of the
// link's folder (uploadFolder) fails: nothing that tells what the folder
// is. What the creator may no longer do, and a mounted space that is gone
// or off line, read as a link that does not work; a name the space refuses
// (hidden, reserved) reads as any invalid name. Any other error is kept as
// it is, for the log.
func dropFolderError(err error) error {
	var ae *apiError
	switch {
	case errors.Is(err, errNodeNotFound), errors.Is(err, errForbidden), errors.Is(err, errUploadForbidden),
		errors.Is(err, errSpaceOffline), errors.Is(err, errMountNotFound):
		return errLinkUnavailable
	case errors.Is(err, errDiskFull):
		// The disk of a mounted space is told as the quota, as the server's.
		return errQuotaExceeded
	case errors.Is(err, errMountNameInvalid):
		return errDropName
	case errors.As(err, &ae) && ae.fields["name"] == fieldHidden:
		return errDropName
	}
	return err
}

// beforeDropCreate checks a new upload of a drop link's visitor: its
// metadata (filename, filetype and uploaderName only), its name, the link's
// folder with its creator's rights, maxFiles and maxFileBytes, the quota of
// the space's owner and the disk; then names it and records the link.
func (s *Server) beforeDropCreate(ev tusd.HookEvent, link *linkView, slot *createSlot) (tusd.HTTPResponse, tusd.FileInfoChanges, error) {
	ctx := ev.Context
	refuse := func(err error) (tusd.HTTPResponse, tusd.FileInfoChanges, error) {
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, s.hookError(ctx, err)
	}
	client := ev.Upload.MetaData
	name, uploader := client["filename"], client["uploaderName"]
	if len(name)+len(client["filetype"])+len(uploader) > maxUploadMetaBytes {
		return refuse(errUploadMetaTooLarge)
	}
	if ev.Upload.SizeIsDeferred {
		return refuse(&apiError{status: http.StatusBadRequest, code: "bad_request", message: "Upload-Length is required."})
	}
	if code := files.ValidateName(name); code != "" {
		return refuse(&apiError{status: http.StatusUnprocessableEntity, code: "validation",
			message: "This file name cannot be used.", fields: map[string]string{"name": code}})
	}
	// The link's maxFileBytes first: refused before anything is reserved.
	if err := sharing.MayDrop(link.link, 0, ev.Upload.Size); errors.Is(err, sharing.ErrTooLarge) {
		return refuse(errDropTooLarge)
	}
	if link.item == nil {
		return refuse(errLinkUnavailable)
	}
	target := uploadTarget{SpaceID: link.item.SpaceID, ParentID: link.row.NodeID, Name: name,
		Mime: plausibleMime(client["filetype"])}
	fa, err := s.uploadFolder(ctx, link.creator, target)
	if err != nil {
		return refuse(dropFolderError(err))
	}
	if !isMounted(fa.Space) {
		if err := s.storageServes(); err != nil {
			return refuse(err)
		}
		if m, ok := s.currentStorage().(maxObjectSizer); ok && ev.Upload.Size > m.MaxObjectSize() {
			return refuse(errTooLarge)
		}
	}
	// A visitor is told neither the disk's free space nor whose quota it
	// is: every refusal reads as the quota's.
	slot.roundFree, slot.hideDisk = true, true
	slot.linkID = link.row.ID
	// The file type rules of the server and of the space it drops into
	// (and its owner's groups in a personal space, #274).
	// A refusal by a rule or the quota is logged as the link's visitor's,
	// with no actor (upload.refused, #277).
	refused := refusedUpload{link: link, sp: fa.Space, name: name, size: ev.Upload.Size}
	if err := s.checkFileType(ctx, s.q, fa.Space, name); err != nil {
		s.noteRefused(ctx, refused, err) // #277
		return refuse(err)
	}
	quotaUserID := quotaUserFor(fa.Space, link.creator.ID)
	if err := s.registerUpload(ctx, slot, link.creator.ID, quotaUserID, ev.Upload.Size); err != nil {
		s.noteRefused(ctx, refused, err) // #277
		return refuse(err)
	}
	if isMounted(fa.Space) {
		if err := s.reserveMount(slot, fa.Space.ID, ev.Upload.Size); err != nil {
			return refuse(dropFolderError(err))
		}
	}
	meta := tusd.MetaData{"filename": name, "spaceId": strconv.FormatInt(target.SpaceID, 10), "parentId": target.ParentID}
	if target.Mime != "" {
		meta["filetype"] = target.Mime
	}
	// The server's keys, whatever the client sent: the creator, the quota,
	// the link, and the cleaned name (never logged).
	meta = uploadMetaFor(meta, link.creator.ID, quotaUserID)
	meta[metaLink] = strconv.FormatInt(link.row.ID, 10)
	if n := sharing.UploaderName(uploader); n != "" {
		meta[metaUploaderName] = n
	}
	return tusd.HTTPResponse{}, tusd.FileInfoChanges{ID: slot.id, MetaData: slot.serverMeta(meta)}, nil
}

// dropTakes checks, from a fresh read with q, that the drop link linkID
// still takes a file of size bytes: an active link (sharing.Usable, its
// creator's rights read again) within its limits (sharing.MayDrop). The
// upload's own place is not counted: it is the one about to be taken.
func (s *Server) dropTakes(ctx context.Context, q *store.Queries, linkID, size int64) error {
	row, err := q.GetShareLink(ctx, linkID)
	if errors.Is(err, sql.ErrNoRows) {
		return errLinkUnavailable
	}
	if err != nil {
		return fmt.Errorf("get link %d: %w", linkID, err)
	}
	v, err := resolveLinkWith(ctx, q, s.now(), row)
	if err != nil {
		return err
	}
	if v.state != sharing.Active {
		return errLinkUnavailable
	}
	return dropError(sharing.MayDrop(v.link, row.FilesReceived, size))
}

// recordDrop, in the transaction that creates the node of a drop link's
// upload (nothing on /upload), checks the link again (dropTakes), counts
// the file in the link's files_received (CountDropReceived, which never
// passes maxFiles), and records it in link_received.
func (s *Server) recordDrop(ctx context.Context, q *store.Queries, uploadID string, size int64, nodeID string) error {
	link := dropOf(ctx)
	if link == nil {
		return nil
	}
	if err := s.dropTakes(ctx, q, link.row.ID, size); err != nil {
		return err
	}
	now := s.now().Unix()
	n, err := q.CountDropReceived(ctx, store.CountDropReceivedParams{Now: sql.NullInt64{Int64: now, Valid: true}, ID: link.row.ID})
	if err != nil {
		return fmt.Errorf("count a received file: %w", err)
	}
	if n != 1 {
		return errLinkUnavailable
	}
	name, _ := ctx.Value(dropNameKey{}).(string)
	return q.InsertLinkReceived(ctx, store.InsertLinkReceivedParams{
		LinkID: link.row.ID, UploadID: uploadID, NodeID: nodeID,
		UploaderName: sql.NullString{String: name, Valid: name != ""}, Size: size, ReceivedAt: now,
	})
}

// linkKeeps is what the cleanup read of a drop link, once per run.
type linkKeeps struct {
	exists bool
	state  sharing.State
	err    error
}

// dropUploadKept reports whether the cleanup keeps an unfinished upload for
// what its drop link decides (sharing.UploadKept); an upload of /upload, or
// one whose link cannot be read now, is kept. links caches the links read
// in this run.
func (s *Server) dropUploadKept(ctx context.Context, links map[int64]linkKeeps, info tusd.FileInfo, lastWrite time.Time) bool {
	linkID := uploadLinkID(info.MetaData)
	if linkID == 0 {
		return true
	}
	k, ok := links[linkID]
	if !ok {
		row, err := s.q.GetShareLink(ctx, linkID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			k.err = err
		default:
			k.exists = true
			var v linkView
			v, k.err = s.resolveLink(ctx, row)
			k.state = v.state
		}
		links[linkID] = k
	}
	if k.err != nil {
		s.logger.ErrorContext(ctx, "clean uploads: read a drop link", "link", linkID, "error", k.err.Error())
		return true
	}
	u := reserve.Upload{LastWrite: lastWrite, Size: info.Size}
	if st := statOrNil(info.Storage[filestore.StorageKeyPath]); st != nil {
		u.Received = st.Size()
	}
	return sharing.UploadKept(k.exists, k.state, u, s.now())
}

// dropFinishedAsked reports whether the request is a visitor's HEAD or
// PATCH of an upload that the drop link v took already (link_received),
// while the link still answers it (sharing.FinishedAnswered): a link that
// took its last file since still tells that this file finished. An error
// reading link_received is returned, for 503 busy.
func (s *Server) dropFinishedAsked(r *http.Request, token string, v linkView) (bool, error) {
	if sharing.Kind(v.row.Kind) != sharing.Drop || !sharing.FinishedAnswered(v.state) {
		return false, nil
	}
	method := r.Method
	if m := r.Header.Get("X-HTTP-Method-Override"); method == http.MethodPost && m != "" {
		method = strings.ToUpper(m)
	}
	if method != http.MethodHead && method != http.MethodPatch {
		return false, nil
	}
	_, rest, ok := strings.Cut(r.URL.Path, "/public/"+token+"/upload/")
	id := strings.Trim(rest, "/")
	if !ok || !uploadIDPattern.MatchString(id) {
		return false, nil
	}
	rec, err := s.q.GetLinkReceivedByUpload(r.Context(), id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		s.logger.ErrorContext(r.Context(), "upload: read the received files", "upload", id, "error", err.Error())
		return false, err
	}
	return rec.LinkID == v.row.ID, nil
}

// finishedBy reports whether the finished upload id, which userID made,
// may be answered as finished to this request: through the very link it was
// made under (link_received), or, on /upload, to the person who made it and
// only if no link made it. An error reading link_received is returned (the
// caller answers 503 busy, not 404: a 404 makes the client send the file
// again).
func (s *Server) finishedBy(ctx context.Context, sess *session, id string, userID int64) (bool, error) {
	var linkID int64
	if link := dropOf(ctx); link != nil {
		linkID = link.row.ID
	} else if sess == nil || sess.user.ID != userID {
		return false, nil
	}
	var made int64
	rec, err := s.q.GetLinkReceivedByUpload(ctx, id)
	switch {
	case err == nil:
		made = rec.LinkID
	case !errors.Is(err, sql.ErrNoRows):
		s.logger.ErrorContext(ctx, "upload: read the received files", "upload", id, "error", err.Error())
		return false, err
	}
	return sharing.MayResume(made, linkID), nil
}

// setFinishedHeader tells that an upload finished: its node's id on
// /upload, Orrby-Upload-Complete on a drop link (a visitor learns no id).
func setFinishedHeader(h http.Header, r *http.Request, nodeID string) {
	if dropOf(r.Context()) != nil {
		h.Set(headerUploadComplete, "1")
		return
	}
	h.Set(headerNodeID, nodeID)
}

// redactAttr passes a log attribute's text through redactPath: tusd's
// records name the request's path.
func redactAttr(a slog.Attr) slog.Attr {
	if a.Value.Kind() == slog.KindString {
		return slog.String(a.Key, redactPath(a.Value.String()))
	}
	return a
}

// receivedFileJSON is ReceivedFile.
type receivedFileJSON struct {
	Node         *linkItemJSON `json:"node"`
	UploaderName *string       `json:"uploaderName"`
	ReceivedAt   string        `json:"receivedAt"`
	Size         int64         `json:"size"`
}

// linkReceived is GET /links/{id}/received?cursor= (ReceivedFilesResponse):
// the files a drop link received, to its creator only, newest first. A
// file is shown only while it is live and its owner may see it now
// (sharing.ItemShown).
func (s *Server) linkReceived(w http.ResponseWriter, r *http.Request) {
	row, err := s.ownLink(r)
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	if sharing.Kind(row.Kind) != sharing.Drop {
		writeValidation(w, "A share link receives no files.", map[string]string{"id": auth.FieldInvalid})
		return
	}
	var before int64
	if c := r.URL.Query().Get("cursor"); c != "" {
		if before, err = strconv.ParseInt(c, 10, 64); err != nil || before <= 0 {
			writeValidation(w, "Some parameters are invalid.", map[string]string{"cursor": auth.FieldInvalid})
			return
		}
	}
	ctx := r.Context()
	rows, err := s.q.ListLinkReceived(ctx, store.ListLinkReceivedParams{LinkID: row.ID, Before: before, Lim: receivedPage + 1})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var cursor *string
	if len(rows) > receivedPage {
		rows = rows[:receivedPage]
		c := strconv.FormatInt(rows[len(rows)-1].ID, 10)
		cursor = &c
	}
	viewer := currentSession(r).user
	out := make([]receivedFileJSON, 0, len(rows))
	for _, rec := range rows {
		f := receivedFileJSON{ReceivedAt: isoTime(rec.ReceivedAt), Size: rec.Size}
		if rec.UploaderName.Valid {
			f.UploaderName = &rec.UploaderName.String
		}
		n, err := s.q.GetNode(ctx, rec.NodeID)
		live := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			s.internalError(w, r, err)
			return
		}
		item := sharing.ItemState{Exists: live, Trashed: live && n.DeletedAt.Valid}
		sees := false
		if sharing.ItemShown(item, true) {
			_, err := accessNode(ctx, s.q, viewer, n.ID)
			switch {
			case errors.Is(err, errNodeNotFound):
			case err != nil:
				s.internalError(w, r, err)
				return
			default:
				sees = true
			}
		}
		if sharing.ItemShown(item, sees) {
			f.Node = toLinkItem(n)
		}
		out = append(out, f)
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": out, "cursor": cursor})
}
