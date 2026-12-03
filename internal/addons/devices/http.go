package devices

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/addon"
)

// maxRequest caps a JSON request body.
const maxRequest = 16 << 10

// maxWaitingSends is how many sends one account may have waiting at once:
// a send from a device holds no byte until its upload, so the quota does
// not bound them.
const maxWaitingSends = 200

// errTooManyWaiting: maxWaitingSends sends of the account are waiting.
var errTooManyWaiting = errors.New("devices: too many files waiting")

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z07:00") }

type deviceJSON struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Online     bool   `json:"online"`
	LastSeenAt string `json:"lastSeenAt"`
	CreatedAt  string `json:"createdAt"`
}

type peerJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type savedJSON struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	ParentID *string `json:"parentId"`
	SpaceID  int64   `json:"spaceId"`
}

type sendJSON struct {
	ID         string     `json:"id"`
	From       peerJSON   `json:"from"`
	To         peerJSON   `json:"to"`
	Name       string     `json:"name"`
	Size       int64      `json:"size"`
	MIME       string     `json:"mime"`
	HasPreview bool       `json:"hasPreview"`
	State      State      `json:"state"`
	CreatedAt  string     `json:"createdAt"`
	ExpiresAt  string     `json:"expiresAt"`
	SavedAs    *savedJSON `json:"savedAs"`
}

func (a *Addon) deviceOut(d Device, hb *hub, now time.Time) deviceJSON {
	online := hb.online(d.ID)
	seen := d.LastSeenAt
	if online {
		seen = now
	}
	return deviceJSON{ID: d.ID, Name: d.Name, Online: online, LastSeenAt: stamp(seen), CreatedAt: stamp(d.CreatedAt)}
}

func sendOut(r sendRow) sendJSON {
	return sendJSON{
		ID: r.ID, From: peerJSON{r.From, r.FromName}, To: peerJSON{r.To, r.ToName},
		Name: r.Name, Size: r.Size, MIME: r.MIME, HasPreview: HasPreview(r.MIME), State: r.State,
		CreatedAt: stamp(r.CreatedAt), ExpiresAt: stamp(ExpiresAt(r.Send)), SavedAs: r.Saved,
	}
}

func sendsOut(rows []sendRow) []sendJSON {
	out := make([]sendJSON, len(rows))
	for i, r := range rows {
		out[i] = sendOut(r)
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type errorDetail struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, struct {
		Error errorDetail `json:"error"`
	}{errorDetail{Code: code, Message: message}})
}

func writeFields(w http.ResponseWriter, fields map[string]string) {
	writeJSON(w, http.StatusUnprocessableEntity, struct {
		Error errorDetail `json:"error"`
	}{errorDetail{Code: "validation", Message: "invalid fields", Fields: fields}})
}

// fail answers the error of a rule, a store or a Blobs call.
func fail(w http.ResponseWriter, h addon.Host, err error) {
	switch {
	case errors.Is(err, ErrNotYours), errors.Is(err, ErrNotReady), errors.Is(err, addon.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, ErrGone):
		writeError(w, http.StatusGone, "devices_send_gone", "this file is not waiting any more")
	case errors.Is(err, ErrWrongEnd), errors.Is(err, addon.ErrExists):
		writeError(w, http.StatusConflict, "conflict", "not possible in this state")
	case errors.Is(err, ErrSameDevice):
		writeFields(w, map[string]string{"to": "same_device"})
	case errors.Is(err, ErrTooManyDevices):
		writeError(w, http.StatusConflict, "devices_too_many", "you have reached the limit of 50 devices")
	case errors.Is(err, addon.ErrQuotaExceeded):
		writeError(w, http.StatusRequestEntityTooLarge, "quota_exceeded", "the file does not fit in your quota")
	case errors.Is(err, addon.ErrDiskFull):
		// 507, with no figure: the free room of the disk is not for everyone.
		writeError(w, http.StatusInsufficientStorage, "devices_disk_full", "the server does not have enough free space")
	case errors.Is(err, addon.ErrSizeMismatch):
		writeError(w, http.StatusBadRequest, "devices_size_mismatch", "the content is not the announced size")
	case errors.Is(err, addon.ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "you may not add a file to this folder")
	case errors.Is(err, addon.ErrInvalidRequest):
		writeFields(w, map[string]string{"name": "invalid"})
	case errors.Is(err, addon.ErrStopped):
		writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the Devices addon is stopped")
	default:
		h.Logger().Error("devices request failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

// decode reads one JSON object of at most maxRequest bytes into v, unknown
// fields refused.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequest))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil && !errors.Is(dec.Decode(&struct{}{}), io.EOF) {
		err = errors.New("trailing data")
	}
	if err == nil {
		return true
	}
	writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
	return false
}

// liftDeadlines ends the server's deadlines of a request that moves a
// whole file, as the uploads and downloads of the core do.
func liftDeadlines(w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
}

// Handler serves the routes listed in the package comment.
func (a *Addon) Handler() http.Handler {
	mux := http.NewServeMux()
	route := func(pattern string, fn func(w http.ResponseWriter, r *http.Request, rt *rt)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			h, hb, err := a.state()
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the Devices addon is stopped")
				return
			}
			caller, ok := h.Caller(r.Context())
			if !ok {
				writeError(w, http.StatusUnauthorized, "unauthenticated", "no session")
				return
			}
			fn(w, r, &rt{a: a, h: h, hub: hb, caller: caller.ID, session: caller.Session})
		})
	}
	route("GET /devices", listDevicesRoute)
	route("POST /devices", registerRoute)
	route("PATCH /devices/{id}", renameRoute)
	route("DELETE /devices/{id}", forgetRoute)
	route("GET /ws", socketRoute)
	route("GET /sends", listSendsRoute)
	route("POST /sends", createSendRoute)
	route("PUT /sends/{id}/content", uploadRoute)
	route("GET /sends/{id}/content", previewRoute)
	route("GET /sends/{id}/download", downloadRoute)
	route("POST /sends/{id}/save", saveRoute)
	route("POST /sends/{id}/decline", declineRoute)
	route("DELETE /sends/{id}", cancelRoute)
	return mux
}

// rt is what a route works with.
type rt struct {
	a      *Addon
	h      addon.Host
	hub    *hub
	caller addon.UserID
	// session is the caller's session, kept by a socket.
	session string
}

// myDevice returns the caller's device id, ErrNotYours otherwise.
func (t *rt) myDevice(r *http.Request, id string) (Device, error) {
	d, err := getDevice(r.Context(), t.h.DB(), id)
	if err != nil {
		return Device{}, err
	}
	if !Mine(t.caller, d) {
		return Device{}, ErrNotYours
	}
	return d, nil
}

// devicesOut lists the caller's devices for the JSON.
func (t *rt) devicesOut(r *http.Request) ([]deviceJSON, error) {
	list, err := listDevices(r.Context(), t.h.DB(), t.caller)
	if err != nil {
		return nil, err
	}
	now := t.h.Now()
	out := make([]deviceJSON, len(list))
	for i, d := range list {
		out[i] = t.a.deviceOut(d, t.hub, now)
	}
	return out, nil
}

func listDevicesRoute(w http.ResponseWriter, r *http.Request, t *rt) {
	out, err := t.devicesOut(r)
	if err != nil {
		fail(w, t.h, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out})
}

func registerRoute(w http.ResponseWriter, r *http.Request, t *rt) {
	var in struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	name, ok := CleanName(in.Name)
	if !ok {
		writeFields(w, map[string]string{"name": "invalid"})
		return
	}
	ctx := r.Context()
	if d, err := t.myDevice(r, in.ID); err == nil {
		writeJSON(w, http.StatusOK, t.a.deviceOut(d, t.hub, t.h.Now()))
		return
	} else if !errors.Is(err, ErrNotYours) {
		fail(w, t.h, err)
		return
	}
	now := t.h.Now()
	d := Device{ID: uuid.NewString(), Owner: t.caller, Name: name, CreatedAt: now, LastSeenAt: now}
	err := inTx(ctx, t.h.DB(), func(tx *sql.Tx) error {
		n, err := countDevices(ctx, tx, t.caller)
		if err == nil {
			err = MayRegister(n)
		}
		if err == nil {
			err = insertDevice(ctx, tx, d)
		}
		return err
	})
	if err != nil {
		fail(w, t.h, err)
		return
	}
	t.a.presence(ctx, t.h, t.hub, t.caller)
	writeJSON(w, http.StatusCreated, t.a.deviceOut(d, t.hub, now))
}

func renameRoute(w http.ResponseWriter, r *http.Request, t *rt) {
	var in struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	d, err := t.myDevice(r, r.PathValue("id"))
	if err != nil {
		fail(w, t.h, err)
		return
	}
	name, ok := CleanName(in.Name)
	if !ok {
		writeFields(w, map[string]string{"name": "invalid"})
		return
	}
	if err := renameDevice(r.Context(), t.h.DB(), d.ID, name); err != nil {
		fail(w, t.h, err)
		return
	}
	d.Name = name
	t.a.presence(r.Context(), t.h, t.hub, t.caller)
	writeJSON(w, http.StatusOK, t.a.deviceOut(d, t.hub, t.h.Now()))
}

func forgetRoute(w http.ResponseWriter, r *http.Request, t *rt) {
	ctx := r.Context()
	d, err := t.myDevice(r, r.PathValue("id"))
	if err != nil {
		fail(w, t.h, err)
		return
	}
	sends, err := ofDevice(ctx, t.h.DB(), d.ID)
	if err != nil {
		fail(w, t.h, err)
		return
	}
	// The device first (its sends go with it), then their files: a PUT that
	// ends in between finds its send gone and deletes what it wrote. A file
	// that cannot be deleted now is an object without a send, which the
	// next run of reconcile deletes (data review of #252, 2026-11-23).
	if err := deleteDevice(ctx, t.h.DB(), d.ID); err != nil {
		fail(w, t.h, err)
		return
	}
	t.hub.drop(d.ID)
	for _, s := range sends {
		unlock := t.a.lockSend(s.ID)
		err := t.h.Blobs().Delete(context.WithoutCancel(ctx), blobKey(s.ID))
		unlock()
		if err != nil {
			t.h.Logger().Error("devices: delete the file of a forgotten device's send", "send", s.ID, "err", err)
		}
	}
	for _, s := range sends {
		s.State = StateCancelled
		t.hub.toDevices(map[string]any{"type": "send_updated", "send": sendOut(s)}, s.From, s.To)
	}
	t.a.presence(ctx, t.h, t.hub, t.caller)
	w.WriteHeader(http.StatusNoContent)
}

func listSendsRoute(w http.ResponseWriter, r *http.Request, t *rt) {
	d, err := t.myDevice(r, r.URL.Query().Get("device"))
	if err != nil {
		fail(w, t.h, err)
		return
	}
	in, err := incoming(r.Context(), t.h.DB(), d.ID)
	if err != nil {
		fail(w, t.h, err)
		return
	}
	out, err := outgoing(r.Context(), t.h.DB(), d.ID)
	if err != nil {
		fail(w, t.h, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"incoming": sendsOut(in), "outgoing": sendsOut(out)})
}

// blobKey is the key of a send's file in the addon's store.
func blobKey(sendID string) string { return "send-" + sendID }

// cleanFileName checks the name of a file from a device with the rules of
// the names of Orrby (files.ValidateName: not empty, "." nor "..", valid
// UTF-8, no slash, no control or hidden format character such as U+202E
// but the joiners U+200C and U+200D, no space at either end, at most 255
// bytes), plus no backslash: the name the file is saved under later. An
// addon reaches the core through addon.Host only (the import guard), so the
// rule is written again here; TestDeviceFileNames keeps it equal to the
// core's, and SaveAs checks the name once more.
func cleanFileName(name string) (string, bool) {
	if name == "" || len(name) > 255 || name == "." || name == ".." ||
		!utf8.ValidString(name) || strings.TrimSpace(name) != name {
		return name, false
	}
	for _, r := range name {
		if r == '/' || r == '\\' || unicode.IsControl(r) ||
			r != '‌' && r != '‍' && unicode.Is(unicode.Cf, r) {
			return name, false
		}
	}
	return name, true
}

func createSendRoute(w http.ResponseWriter, r *http.Request, t *rt) {
	var in struct {
		From   string  `json:"from"`
		To     string  `json:"to"`
		NodeID *string `json:"nodeId"`
		Name   *string `json:"name"`
		Size   *int64  `json:"size"`
		MIME   *string `json:"mime"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	db := t.h.DB()
	from, err := getDevice(ctx, db, in.From)
	if err != nil {
		fail(w, t.h, err)
		return
	}
	to, err := getDevice(ctx, db, in.To)
	if err != nil {
		fail(w, t.h, err)
		return
	}
	if err := MaySend(t.caller, from, to); err != nil {
		fail(w, t.h, err)
		return
	}
	fromNode := in.NodeID != nil
	if fromNode == (in.Name != nil || in.Size != nil || in.MIME != nil) || (!fromNode && (in.Name == nil || in.Size == nil)) {
		writeFields(w, map[string]string{"nodeId": "nodeId, or name and size"})
		return
	}
	if n, err := countWaiting(ctx, db, t.caller); err != nil {
		fail(w, t.h, err)
		return
	} else if n >= maxWaitingSends {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many files waiting")
		return
	}
	now := t.h.Now()
	s := Send{ID: uuid.NewString(), Owner: t.caller, From: from.ID, To: to.ID, State: StateUploading, CreatedAt: now}
	if fromNode {
		node, err := t.h.Nodes().Get(ctx, t.caller, *in.NodeID)
		if err != nil {
			fail(w, t.h, err)
			return
		}
		if node.IsDir {
			writeFields(w, map[string]string{"nodeId": "not_a_file"})
			return
		}
		s.Name, s.Size, s.MIME = node.Name, node.Size, node.MIME
	} else {
		name, ok := cleanFileName(*in.Name)
		if !ok {
			writeFields(w, map[string]string{"name": "invalid"})
			return
		}
		if *in.Size < 0 {
			writeFields(w, map[string]string{"size": "invalid"})
			return
		}
		s.Name, s.Size = name, *in.Size
		if in.MIME != nil && len(*in.MIME) <= 255 {
			s.MIME = strings.ToLower(strings.TrimSpace(*in.MIME))
		}
	}
	left, limited, err := t.h.Blobs().Room(ctx, t.caller)
	if err == nil && limited && s.Size > left {
		err = addon.ErrQuotaExceeded
	}
	if err == nil {
		// Counted again with the insert: the check above only spares the
		// work of a send that cannot be.
		err = inTx(ctx, db, func(tx *sql.Tx) error {
			n, err := countWaiting(ctx, tx, t.caller)
			if err != nil {
				return err
			}
			if n >= maxWaitingSends {
				return errTooManyWaiting
			}
			return insertSend(ctx, tx, s, now)
		})
	}
	if errors.Is(err, errTooManyWaiting) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many files waiting")
		return
	}
	if err != nil {
		fail(w, t.h, err)
		return
	}
	if fromNode {
		liftDeadlines(w)
		if err := t.h.Blobs().PutNode(ctx, t.caller, blobKey(s.ID), *in.NodeID); err != nil {
			_ = deleteSend(ctx, db, s.ID)
			fail(w, t.h, err)
			return
		}
		if err := t.a.finishUpload(ctx, t, s); err != nil {
			fail(w, t.h, err)
			return
		}
	}
	row, err := getSend(ctx, db, s.ID)
	if err != nil {
		fail(w, t.h, err)
		return
	}
	writeJSON(w, http.StatusCreated, sendOut(row))
}

func uploadRoute(w http.ResponseWriter, r *http.Request, t *rt) {
	ctx := r.Context()
	s, err := t.mySend(r)
	if err != nil {
		fail(w, t.h, err)
		return
	}
	if _, err := Next(s.Send, Sender, Upload, t.h.Now()); err != nil {
		fail(w, t.h, err)
		return
	}
	if r.ContentLength != s.Size {
		writeError(w, http.StatusBadRequest, "devices_size_mismatch", "the content is not the announced size")
		return
	}
	done, ok := t.a.claimUpload(s.ID)
	if !ok {
		writeError(w, http.StatusConflict, "conflict", "this file is being sent already")
		return
	}
	defer done()
	liftDeadlines(w)
	body := &stallReader{r: r.Body, rc: http.NewResponseController(w), after: t.a.stallAfter}
	if body.after <= 0 {
		body.after = StallAfter
	}
	err = t.h.Blobs().Put(ctx, t.caller, blobKey(s.ID), body, s.Size)
	if body.stalled {
		// The Put has returned, so its reservation is given back already;
		// the rest of the body will not be read: the connection goes.
		w.Header().Set("Connection", "close")
		writeError(w, http.StatusRequestTimeout, "devices_upload_stalled", "no data came for too long; send the file again")
		return
	}
	_ = body.rc.SetReadDeadline(time.Time{})
	if clientWentAway(ctx, err, body.end) {
		// Not a fault of the server: the sender closed the page or lost
		// the network. The Put has returned, so its reservation is given
		// back; the send stays "uploading" until it expires.
		t.h.Logger().Info("devices upload: client went away", "send", s.ID)
		writeError(w, http.StatusBadRequest, "devices_client_gone", "the sending device went away")
		return
	}
	if err != nil {
		fail(w, t.h, err)
		return
	}
	if err := t.a.finishUpload(ctx, t, s.Send); err != nil {
		fail(w, t.h, err)
		return
	}
	row, err := getSend(ctx, t.h.DB(), s.ID)
	if err != nil {
		fail(w, t.h, err)
		return
	}
	writeJSON(w, http.StatusOK, sendOut(row))
}

// clientWentAway reports whether err of a Put is the sender leaving: the
// body it was reading failed (it ended before its announced size, or the
// connection broke: bodyErr, as the stallReader saw it), or the request was
// cancelled. It is the body's own error that counts, not the text of err: a
// storage that fails with an unexpected EOF of its own (S3 closing its
// connection) is a fault of the storage, which stays an error.
func clientWentAway(ctx context.Context, err, bodyErr error) bool {
	if err == nil {
		return false
	}
	if bodyErr != nil && !errors.Is(bodyErr, io.EOF) && !errors.Is(bodyErr, os.ErrDeadlineExceeded) {
		return true
	}
	return errors.Is(ctx.Err(), context.Canceled)
}

// errStalled ends the Put of a PUT that received no byte for StallAfter.
var errStalled = errors.New("devices: no data came for too long")

// stallReader is the body of a PUT, each wait for bytes bounded by a read
// deadline of the connection (StallDeadline): a client that announces a
// large size and stops sending would otherwise hold its reservation of
// disk and quota as long as its connection lives (counter verification of
// #252, 2026-11-23). Bytes already buffered come without waiting, and the
// time the storage takes between two reads does not count. A server that
// cannot set the deadline (http.ErrNotSupported) leaves the wait unbounded.
//
// Once the body has ended or failed, no deadline is set again: net/http
// then reads the connection in the background (HTTP/1.1), and a deadline
// passing there would cancel the request while the storage finishes the
// object; a reader that checks for a byte past the size reads once more.
type stallReader struct {
	r       io.Reader
	rc      *http.ResponseController
	after   time.Duration
	stalled bool
	end     error
}

func (s *stallReader) Read(p []byte) (int, error) {
	if s.end != nil {
		return 0, s.end
	}
	from := time.Now()
	_ = s.rc.SetReadDeadline(StallDeadline(from, s.after))
	n, err := s.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && Stalled(from, time.Now(), s.after) {
		s.stalled = true
		err = errStalled
	}
	if err != nil {
		s.end = err
	}
	return n, err
}

// mySend returns the caller's send of the path, ErrNotYours otherwise.
func (t *rt) mySend(r *http.Request) (sendRow, error) {
	s, err := getSend(r.Context(), t.h.DB(), r.PathValue("id"))
	if err != nil {
		return sendRow{}, err
	}
	if !SendMine(t.caller, s.Send) {
		return sendRow{}, ErrNotYours
	}
	return s, nil
}

// openSend opens the file of a send the target may take now.
func (t *rt) openSend(w http.ResponseWriter, r *http.Request, s sendRow) (io.ReadSeekCloser, bool) {
	if _, err := Next(s.Send, Target, Download, t.h.Now()); err != nil {
		fail(w, t.h, err)
		return nil, false
	}
	rc, _, err := t.h.Blobs().Open(r.Context(), blobKey(s.ID))
	if err != nil {
		fail(w, t.h, err)
		return nil, false
	}
	return rc, true
}

func previewRoute(w http.ResponseWriter, r *http.Request, t *rt) {
	s, err := t.mySend(r)
	if err != nil {
		fail(w, t.h, err)
		return
	}
	if !HasPreview(s.MIME) {
		writeError(w, http.StatusNotFound, "not_found", "no preview")
		return
	}
	rc, ok := t.openSend(w, r, s)
	if !ok {
		return
	}
	defer func() { _ = rc.Close() }()
	hd := w.Header()
	hd.Set("Content-Type", s.MIME)
	hd.Set("Content-Disposition", "inline")
	hd.Set("Content-Security-Policy", "sandbox")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", s.CreatedAt, rc)
}

func downloadRoute(w http.ResponseWriter, r *http.Request, t *rt) {
	ctx := r.Context()
	unlock := t.a.lockSend(r.PathValue("id"))
	s, err := t.mySend(r)
	if err == nil {
		var next State
		if next, err = Next(s.Send, Target, Download, t.h.Now()); err == nil && s.State != next {
			var moved bool
			if moved, err = setState(ctx, t.h.DB(), s.ID, s.State, next, t.h.Now(), nil); err == nil && moved {
				t.a.updated(ctx, t.h, t.hub, s.ID)
			}
		}
	}
	unlock()
	if err != nil {
		fail(w, t.h, err)
		return
	}
	rc, ok := t.openSend(w, r, s)
	if !ok {
		return
	}
	defer func() { _ = rc.Close() }()
	liftDeadlines(w)
	hd := w.Header()
	hd.Set("Content-Type", "application/octet-stream")
	hd.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": s.Name}))
	hd.Set("Content-Security-Policy", "sandbox")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", s.CreatedAt, rc)
}

func saveRoute(w http.ResponseWriter, r *http.Request, t *rt) {
	var in struct {
		FolderID string  `json:"folderId"`
		Name     *string `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	defer t.a.lockSend(r.PathValue("id"))()
	s, err := t.mySend(r)
	if err != nil {
		fail(w, t.h, err)
		return
	}
	if _, err := Next(s.Send, Target, Save, t.h.Now()); err != nil {
		fail(w, t.h, err)
		return
	}
	name := s.Name
	if in.Name != nil {
		name = strings.TrimSpace(*in.Name)
	}
	liftDeadlines(w)
	node, err := t.h.Blobs().SaveAs(ctx, t.caller, blobKey(s.ID), in.FolderID, name)
	if err != nil {
		fail(w, t.h, err)
		return
	}
	if _, err := setState(ctx, t.h.DB(), s.ID, s.State, StateSaved, t.h.Now(), &node); err != nil {
		fail(w, t.h, err)
		return
	}
	t.a.updated(ctx, t.h, t.hub, s.ID)
	saved := savedJSON{ID: node.ID, Name: node.Name, SpaceID: node.SpaceID}
	if node.ParentID != "" {
		p := node.ParentID
		saved.ParentID = &p
	}
	writeJSON(w, http.StatusOK, map[string]any{"node": saved})
}

func declineRoute(w http.ResponseWriter, r *http.Request, t *rt) { t.end(w, r, Target, Decline) }

func cancelRoute(w http.ResponseWriter, r *http.Request, t *rt) { t.end(w, r, Sender, Cancel) }

// end declines or cancels a send: its file is deleted at once.
func (t *rt) end(w http.ResponseWriter, r *http.Request, by Role, act Action) {
	ctx := r.Context()
	defer t.a.lockSend(r.PathValue("id"))()
	s, err := t.mySend(r)
	if err != nil {
		fail(w, t.h, err)
		return
	}
	if err := t.a.finish(ctx, t.h, t.hub, s.Send, by, act); err != nil {
		fail(w, t.h, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func socketRoute(w http.ResponseWriter, r *http.Request, t *rt) {
	d, err := t.myDevice(r, r.URL.Query().Get("device"))
	if err != nil {
		fail(w, t.h, err)
		return
	}
	if !t.h.SameOrigin(r) {
		writeError(w, http.StatusForbidden, "forbidden", "cross-origin socket refused")
		return
	}
	if !isUpgrade(r) {
		writeError(w, http.StatusBadRequest, "bad_request", "a WebSocket upgrade is expected")
		return
	}
	release, ok := t.hub.reserve(t.caller, d.ID)
	if !ok {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many open connections")
		return
	}
	defer release()
	nc, br, err := upgrade(w, r)
	if err != nil {
		t.h.Logger().Warn("devices: websocket upgrade failed", "err", err)
		return
	}
	t.a.serve(t.h, t.hub, newConn(d.ID, t.caller, t.session, nc, br), release)
}
