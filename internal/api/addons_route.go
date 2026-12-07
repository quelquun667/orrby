package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

// AddonState is an addon's state as its routes see it.
type AddonState int

// The states of AddonRoutes.Route.
const (
	// AddonAbsent: not compiled in, not added, or removed: 404
	// addon_not_found.
	AddonAbsent AddonState = iota
	// AddonRunning: added and started.
	AddonRunning
	// AddonInError: added, but it failed to start or stopped after too many
	// panics: 503 addon_in_error.
	AddonInError
)

// AddedAddon is an added addon (running or in error), for GET /auth/me.
type AddedAddon struct {
	ID      string
	InError bool
	// Menu is its sidebar entries (its manifest's Menu).
	Menu []AddonMenuEntry
}

// AddonMenuEntry is one sidebar entry of an added addon (addon.MenuEntry).
type AddonMenuEntry struct {
	ID, LabelKey, Path, Icon string
}

// AddonRoutes is the addon registry as the API sees it
// (*addonhost.Registry). The routes of an addon go through it at every
// request, so an addon that is added, removed or put in error changes what
// its routes answer at once.
type AddonRoutes interface {
	// Route returns the addon's state and, when it runs and serves an API,
	// its handler (nil for an addon without Router).
	Route(id string) (http.Handler, AddonState)
	// Added lists the added addons, running or in error, in the order of
	// the registry.
	Added() []AddedAddon
	// ForServer reports whether the component id is marked ForServer; false
	// for an unknown id (#78).
	ForServer(id string) bool
}

// serveAddon serves /api/v1/addons/{id}/*, behind a session: the addon's
// handler gets the path without the /api/v1/addons/<id> prefix, and the
// signed-in user in the context (RequestUser, which Host.Caller reads).
func (s *Server) serveAddon(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var (
		h     http.Handler
		state = AddonAbsent
	)
	if s.addons != nil {
		h, state = s.addons.Route(id)
	}
	// #78: a component closed to the account answers as one never added,
	// before anything else (in error, waiting for Tools, exports off): the
	// same 404 addon_not_found, whoever asks and however (session, bearer
	// token, Basic on the drive and calendar addresses). The rule is read
	// at each request; a read error is a 500, never "allowed".
	if state != AddonAbsent {
		u, _ := RequestUser(r.Context())
		ok, err := s.AddonAllowed(r.Context(), u.ID, id)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if !ok {
			WriteAddonNotFound(w)
			return
		}
	}
	switch {
	case state == AddonInError:
		writeError(w, http.StatusServiceUnavailable, "addon_in_error",
			"This component is not working. An administrator can see why in Administration > Components.")
		return
	case state != AddonRunning || h == nil:
		WriteAddonNotFound(w)
		return
	}
	// A path that is not clean ("/api/v1/addons/notes/../../admin/addons",
	// "//", "/./") would reach the addon's handler with dot segments in it:
	// it is refused here, whoever the addon is, as a route that does not
	// exist. A final slash is kept as it is: an addon may have a route
	// there.
	if !cleanPath(r.URL.Path) {
		WriteAddonNotFound(w)
		return
	}
	// The exports of the addons are off when the administrator turned the
	// personal exports off (account_export.go); imports are not.
	if rest := strings.TrimPrefix(r.URL.Path, "/api/v1/addons/"+id); addonExportPath(rest) {
		on, err := s.personalExportOn(r.Context())
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if addonExportRefused(rest, on) {
			s.writeTxError(w, r, errExportDisabled)
			return
		}
	}
	// Whatever an addon answers is data, never a page: the core's CSP
	// (script-src 'self') would let a file it serves run its script on
	// Orrby's origin, so a sandbox with nothing allowed replaces it before
	// the addon runs (#329). An addon that serves files sets its own, by
	// Set, which wins (devices: "sandbox" on the files it serves). No addon
	// serves a page that needs scripts: the front is the core's.
	w.Header().Set("Content-Security-Policy", addonCSP)
	aw := &addonResponse{ResponseWriter: w}
	http.StripPrefix("/api/v1/addons/"+id, h).ServeHTTP(aw, addonRequest(r))
	// A handler that returns without writing leaves the response to
	// net/http, which sends the headers without passing through aw.
	aw.strip()
}

// addonCSP is the Content-Security-Policy an addon's answers carry unless
// it sets its own.
const addonCSP = "sandbox; default-src 'none'"

// addonResponse is the writer an addon's handler answers to (#297): it takes
// Set-Cookie and Clear-Site-Data out of the response, since a cookie set
// here would be set on Orrby's own origin (the session cookie included) and
// no addon has a reason to. It leaves Content-Security-Policy alone: addonCSP
// is on the writer before the addon runs, and the one addon that sets its
// own (devices: sandbox, on the files it serves) does so deliberately. Unwrap keeps Hijack (the devices' socket) and the other
// parts of http.ResponseController working; Flush and ReadFrom are here so
// that a flush or a copy cannot send the headers before they are filtered.
// An addon that takes the connection (Hijack) writes its own headers, out of
// reach of this filter.
type addonResponse struct {
	http.ResponseWriter
}

// addonResponseDenied are the headers an addon cannot set.
var addonResponseDenied = []string{"Set-Cookie", "Clear-Site-Data"}

// strip takes the denied headers out, whatever the case of their key: a
// handler can write to the map directly (h["set-cookie"]), which Del would
// miss, and net/http sends such a key as it is.
func (a *addonResponse) strip() {
	h := a.Header()
	for k := range h {
		// A trailer set after the body is a key with http.TrailerPrefix
		// ("Trailer:Set-Cookie"), which net/http sends after the last chunk.
		name := k
		if len(name) > len(http.TrailerPrefix) && strings.EqualFold(name[:len(http.TrailerPrefix)], http.TrailerPrefix) {
			name = name[len(http.TrailerPrefix):]
		}
		for _, d := range addonResponseDenied {
			if strings.EqualFold(name, d) {
				delete(h, k)
			}
		}
	}
}

// prepare readies the headers before they are sent: the denied ones out
// (strip), and no-store on a JSON answer that set no Cache-Control.
func (a *addonResponse) prepare() {
	a.strip()
	addonNoStore(a.Header())
}

// addonNoStore marks h no-store when it is a JSON answer's with no
// Cache-Control (#329): an addon's JSON holds the person's data (a note's
// text, an event, a device's name) that a cache, the browser's disk cache
// of a shared computer included, must not keep, as the core's own JSON
// (jsonHeaders). An addon's own policy stays, and so does every answer
// that is not JSON: the files, thumbnails and downloads an addon serves.
// Pure.
func addonNoStore(h http.Header) {
	if h.Get("Cache-Control") != "" {
		return
	}
	mt, _, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil {
		return
	}
	if mt == "application/json" || strings.HasSuffix(mt, "+json") {
		h.Set("Cache-Control", "no-store")
	}
}

func (a *addonResponse) WriteHeader(code int) {
	a.prepare()
	a.ResponseWriter.WriteHeader(code)
}

func (a *addonResponse) Write(b []byte) (int, error) {
	a.prepare()
	return a.ResponseWriter.Write(b)
}

func (a *addonResponse) ReadFrom(src io.Reader) (int64, error) {
	a.prepare()
	return io.Copy(a.ResponseWriter, src)
}

func (a *addonResponse) Flush() {
	a.prepare()
	_ = http.NewResponseController(a.ResponseWriter).Flush()
}

// Unwrap lets http.ResponseController reach the connection.
func (a *addonResponse) Unwrap() http.ResponseWriter { return a.ResponseWriter }

// addonRequest is r as an addon's handler gets it: with the headers of
// addonHeaderAllowed only (#297). #292 stripped Cookie and Authorization;
// an allow-list leaves out every other header too: Proxy-Authorization,
// X-Forwarded-For, X-Real-Ip, X-Setup-Code and whatever a client adds. The
// core already checked the person and put them in the context
// (RequestUser, RequestSession), and read the client's address; an addon
// has no use for the secrets themselves, and so cannot leak nor replay
// them.
func addonRequest(r *http.Request) *http.Request {
	out := r.WithContext(r.Context())
	// The drive's addon reads the API token of its Basic Authorization;
	// the caldav addon does not: the core signed the person in (#68).
	dav := davAddonOf(r.URL.Path) == "webdav"
	out.Header = make(http.Header, len(r.Header))
	for k, v := range r.Header {
		if addonHeaderAllowed(k, dav) {
			out.Header[http.CanonicalHeaderKey(k)] = slices.Clone(v)
		}
	}
	return out
}

// addonHeaders are the headers an addon's handler gets (#297), from an
// inventory of what the addons and their libraries read:
//   - HTTP: the content, the ranges and the conditions (http.ServeContent
//     of the device files, the GET of the drive), the agent;
//   - the drive (golang.org/x/net/webdav and the webdav addon): Depth,
//     Destination, Overwrite, If, Lock-Token, Timeout; its Authorization on
//     the drive's address only (addonHeaderAllowed). Transfer-Encoding is
//     not in the list: net/http takes it out of r.Header and sets
//     r.TransferEncoding and r.ContentLength, which is what the addons read;
//   - tus: Tus-Resumable, and Upload-* (addonHeaderPrefixes);
//   - the devices' socket: Upgrade, Connection, Sec-WebSocket-*; and the
//     two headers Host.SameOrigin reads, Origin and X-Forwarded-Host.
//
// Keys are canonical (http.CanonicalHeaderKey).
var addonHeaders = map[string]bool{
	"Content-Type": true, "Content-Length": true, "Content-Range": true, "Range": true,
	"If-Match": true, "If-None-Match": true, "If-Modified-Since": true,
	"If-Unmodified-Since": true, "If-Range": true, "User-Agent": true,
	"Depth": true, "Destination": true, "Overwrite": true, "If": true,
	"Lock-Token": true, "Timeout": true,
	"Tus-Resumable": true, "Upgrade": true, "Connection": true, "Origin": true, "X-Forwarded-Host": true,
}

// addonHeaderPrefixes are the families of headers an addon's handler gets:
// Accept and Accept-*; tus's Upload-*; the socket's Sec-WebSocket-*
// (canonical: Sec-Websocket-*).
var addonHeaderPrefixes = []string{"Accept", "Upload-", "Sec-Websocket-"}

// addonHeaderAllowed reports whether the header k reaches an addon's
// handler; dav is true on the drive's address, whose addon reads the API
// token of its Basic Authorization. Pure.
func addonHeaderAllowed(k string, dav bool) bool {
	k = http.CanonicalHeaderKey(k)
	if addonHeaders[k] || (dav && k == "Authorization") {
		return true
	}
	for _, p := range addonHeaderPrefixes {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

// cleanPath reports whether p is its own path.Clean, a final slash apart.
func cleanPath(p string) bool {
	c := path.Clean(p)
	if strings.HasSuffix(p, "/") && c != "/" {
		c += "/"
	}
	return c == p
}

// WriteAddonNotFound answers 404 addon_not_found, as the addon routes do for
// an addon that is not added: the registry answers it to a request that
// reached an addon's handler while the addon was being removed.
func WriteAddonNotFound(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "addon_not_found", "No such component.")
}

// RequestUser returns the signed-in user of a request's context: the
// addons' Host.Caller reads it in the requests their Router serves.
func RequestUser(ctx context.Context) (store.User, bool) {
	sess, _ := ctx.Value(sessionKey{}).(*session)
	if sess == nil {
		return store.User{}, false
	}
	return sess.user, true
}

// RequestSession returns the token hash of the session of a request's
// context, nil without one: the addons' Host.Caller hands it on, so that
// an addon holding a socket open can check the session again.
func RequestSession(ctx context.Context) []byte {
	sess, _ := ctx.Value(sessionKey{}).(*session)
	if sess == nil {
		return nil
	}
	return sess.tokenHash
}

// NodeLevel resolves a live node for the user with that id, with the same
// rules as the file routes (accessNode): the node and the user's level on
// it. ok is false, without error, when the user or the node does not exist,
// the user is disabled, the node is trashed, or it is not the user's to see.
// The addons' Host checks access with it.
func (s *Server) NodeLevel(ctx context.Context, userID int64, nodeID string) (n store.Node, level access.Level, ok bool, err error) {
	u, err := s.q.GetUserByID(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Node{}, access.None, false, nil
	}
	if err != nil {
		return store.Node{}, access.None, false, fmt.Errorf("get user %d: %w", userID, err)
	}
	if u.Disabled {
		return store.Node{}, access.None, false, nil
	}
	u = RequestPerson(ctx, u)
	na, err := accessNode(ctx, s.q, u, nodeID)
	if errors.Is(err, errNodeNotFound) {
		return store.Node{}, access.None, false, nil
	}
	if err != nil {
		return store.Node{}, access.None, false, err
	}
	return na.Node, na.Level, true, nil
}

// OpenNode opens the content of a file, managed or in a mounted space, with
// no access check: the addons' Host.Nodes().Open, for background work.
func (s *Server) OpenNode(ctx context.Context, n store.Node) (io.ReadSeekCloser, error) {
	switch {
	case n.IsDir:
		return nil, fmt.Errorf("open node %s: a folder has no content", n.ID)
	case n.RelPath.Valid && !n.ObjectKey.Valid:
		ms, err := s.openMount(n.SpaceID)
		if err != nil {
			return nil, err
		}
		return ms.Open(ctx, nodeRef(n))
	case n.ObjectKey.Valid:
		return s.storage.Open(ctx, n.ObjectKey.String)
	}
	return nil, fmt.Errorf("open node %s: no content stored", n.ID)
}

// ContextWithUser returns ctx as the context of a request signed in as u:
// what RequestUser reads. It is for the tests of the addon host, which have
// no session to go through.
func ContextWithUser(ctx context.Context, u store.User) context.Context {
	return context.WithValue(ctx, sessionKey{}, &session{user: u})
}

// ContextWithAPIToken is ContextWithUser for a request made with an API
// token of u, for the tests of the addon host.
func ContextWithAPIToken(ctx context.Context, u store.User) context.Context {
	u.IsAdmin = false
	return context.WithValue(ctx, sessionKey{}, &session{user: u, apiToken: true})
}

// ContextWithSession is ContextWithUser with the token hash of a session,
// for the tests of Host.SessionAlive.
func ContextWithSession(ctx context.Context, u store.User, tokenHash []byte) context.Context {
	return context.WithValue(ctx, sessionKey{}, &session{user: u, tokenHash: tokenHash})
}
