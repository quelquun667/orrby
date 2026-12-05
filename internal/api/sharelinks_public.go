package api

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/files"
	"github.com/quelquun667/orrby/internal/sharing"
)

// The visitor's side of the links (GET /public/{token}...): no session, the
// link's token. Every answer carries linkHeaders. Anything that does not
// work, whatever the reason, is the same 404 link_unavailable: an unknown
// token, a link that is not active (sharing.Usable), and a node outside the
// shared item, hidden, or that the creator may not read
// (sharing.VisitorSees). The visitor's page shows one neutral text.

const (
	// Wrong passwords in linkPasswordWindow, then 429 rate_limited with
	// Retry-After until the window ends, the right password included (a
	// visitor who has the link's cookie still passes). Each limiter
	// (auth.Limiter) tracks at most limiterMaxKeys keys plus a fixed
	// sketch, about 2.5 MiB each at most; a key past the table is counted
	// in the sketch, never less than its own attempts.
	//
	// linkPasswordMaxPerIP per address (limitIP: an IPv6 one by its /64),
	// for all links.
	//
	// linkPasswordMaxPerNetLink per network (limitNet: an IPv6 one by its
	// /48, which one home line commonly holds) on one link: what one host
	// may take of the link's limit, whichever of its addresses it uses.
	//
	// linkPasswordMaxPerLink per link, from every address. It is 100 times
	// the above, so that one address or one host cannot close a link to
	// the visitors who know its password (security review #329): that takes
	// 100 networks (IPv4 addresses or IPv6 /48) at once, which is accepted.
	// A link's password follows the links' rule, at least 8 characters
	// (auth.RuleMinLengthLow; with the four kinds by default, about 6e15
	// passwords): 1000 tries per 15 min leave it out of reach.
	linkPasswordMaxPerIP      = 10
	linkPasswordMaxPerNetLink = 10
	linkPasswordMaxPerLink    = 1000
	// linkPasswordOKMax right passwords per address in linkPasswordWindow:
	// each costs a password hash, as for sign-in (loginOKMax).
	linkPasswordOKMax  = 30
	linkPasswordWindow = 15 * time.Minute
	// linkCookieLife is how long a given password holds in a browser, at
	// most until the link expires.
	linkCookieLife = 24 * time.Hour
	// linkCookiePrefix + an opaque name per link names the password's cookie
	// (it tells nothing of the link's id).
	linkCookiePrefix = "orrby_link_"
	// linkCookiePurpose derives the password cookies' key from the secret key.
	linkCookiePurpose = "share link password cookies"
	// linkTicketPrefix + an opaque name per (link, file) names a download
	// ticket (see sharing.CountsDownload).
	linkTicketPrefix = "orrby_dl_"
	// linkTicketPurpose derives the tickets' key from the secret key.
	linkTicketPurpose = "share link download tickets"
	// linkZipMaxPerIP zips of share links per address in linkZipWindow;
	// maxLinkZipsPerLink at once per link, maxLinkZips at once for all the
	// links: the zips of the accounts keep their own slots (zip.go).
	linkZipMaxPerIP    = 10
	linkZipWindow      = 15 * time.Minute
	maxLinkZipsPerLink = 1
	maxLinkZips        = 2
	// linkListMaxPerIP folder listings of share links per address in
	// linkListWindow (a visitor opens a folder with one click: this is
	// generous); a listing returns at most linkListMax items.
	linkListMaxPerIP = 600
	linkListWindow   = 15 * time.Minute
)

// linkListMax is the most items one listing of a share link returns.
var linkListMax = 5000

var (
	errLinkUnavailable = &apiError{status: http.StatusNotFound, code: "link_unavailable",
		message: "This link does not work any more."}
	errLinkPasswordRequired = &apiError{status: http.StatusUnauthorized, code: "link_password_required",
		message: "This link needs its password."}
	errLinkPasswordWrong = &apiError{status: http.StatusForbidden, code: "link_password_wrong",
		message: "The password is not right."}
)

type linkCtxKey struct{}

// linkOf is the link requireLink resolved for this request.
func linkOf(r *http.Request) linkView {
	v, _ := r.Context().Value(linkCtxKey{}).(linkView)
	return v
}

// validLinkToken reports whether token has a token's shape, so that
// anything else is refused without reading the database.
func validLinkToken(token string) bool {
	if len(token) != linkTokenLen {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	return err == nil && len(b) == linkTokenBytes
}

// requireLink resolves the {token} of a public route: the link is looked up
// by the hash of its token, and anything but an active link (Usable) answers
// 404 link_unavailable, the same body whatever the reason, an unknown token
// included. A link with a password then needs its cookie (orrby_link_<opaque>,
// bound to the password's hash), else 401 link_password_required; GET
// /public/{token} and POST /public/{token}/password pass without it. The
// session is never used: a signed-in visitor is a visitor.
func (s *Server) requireLink(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		token := chi.URLParam(r, "token")
		if !validLinkToken(token) {
			s.writeTxError(w, r, errLinkUnavailable)
			return
		}
		row, err := s.q.GetShareLinkByTokenHash(ctx, auth.HashSessionToken(token))
		if errors.Is(err, sql.ErrNoRows) {
			s.writeTxError(w, r, errLinkUnavailable)
			return
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		v, err := s.resolveLink(ctx, row)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		// A visitor who holds the download ticket of a file still gets it
		// once the limit of downloads is reached (TicketServes).
		// A drop link's visitor who asks about an upload the link took
		// is still answered that it finished (dropFinishedAsked).
		if v.state != sharing.Active && (!sharing.TicketServes(v.state) || !s.ticketOK(r, v, ticketNode(r, token, v))) {
			done, err := s.dropFinishedAsked(r, token, v)
			if err != nil {
				writeBusy(w)
				return
			}
			if !done {
				s.writeTxError(w, r, errLinkUnavailable)
				return
			}
		}
		if row.PasswordHash.Valid && !passwordFree(r, token) && !s.linkCookieOK(r, v, token) {
			s.writeTxError(w, r, errLinkPasswordRequired)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, linkCtxKey{}, v)))
	})
}

// passwordFree reports whether the request is one that answers before the
// password is given: GET /public/{token} and POST /public/{token}/password.
func passwordFree(r *http.Request, token string) bool {
	_, rest, ok := strings.Cut(r.URL.Path, "/public/"+token)
	switch {
	case !ok:
		return false
	case rest == "" || rest == "/":
		return r.Method == http.MethodGet || r.Method == http.MethodHead
	case rest == "/password":
		return r.Method == http.MethodPost
	}
	return false
}

// linkCookieName is the cookie name of the link's password: opaque, so that
// it does not tell the link's id.
func linkCookieName(key []byte, linkID int64) string {
	return linkCookiePrefix + linkCookieMAC(key, "name", linkID, "", "", 0)[:16]
}

// linkCookieMAC binds a cookie to the link (its id and token), its password's
// hash and the time it was given: a new password ends every cookie of the
// old one. The key comes from the secret key (secret.key), never from the
// database: the database and the logs together do not make a cookie.
func linkCookieMAC(key []byte, what string, linkID int64, passwordHash, token string, issued int64) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("orrby-link-cookie\x00" + what + "\x00" + strconv.FormatInt(linkID, 10) + "\x00" + passwordHash +
		"\x00" + token + "\x00" + strconv.FormatInt(issued, 10)))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// linkCookieOK reports whether the request holds a cookie of the link's
// current password, given less than linkCookieLife ago.
func (s *Server) linkCookieOK(r *http.Request, v linkView, token string) bool {
	if !v.row.PasswordHash.Valid {
		return true
	}
	key := s.linkKey(linkCookiePurpose)
	c, err := r.Cookie(linkCookieName(key, v.row.ID))
	if err != nil {
		return false
	}
	at, mac, ok := strings.Cut(c.Value, ".")
	issued, err := strconv.ParseInt(at, 10, 64)
	if !ok || err != nil {
		return false
	}
	age := s.now().Unix() - issued
	if age < -60 || age >= int64(linkCookieLife/time.Second) {
		return false
	}
	return hmac.Equal([]byte(mac), []byte(linkCookieMAC(key, "cookie", v.row.ID, v.row.PasswordHash.String, token, issued)))
}

// publicItemJSON is PublicItem: no owner, no path above the shared item.
type publicItemJSON struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	IsDir      bool   `json:"isDir"`
	Size       int64  `json:"size"`
	Mime       string `json:"mime"`
	Thumbnail  string `json:"thumbnail"`
	ModifiedAt string `json:"modifiedAt"`
}

func toPublicItem(n store.Node) publicItemJSON {
	return publicItemJSON{
		ID: n.ID, Name: n.Name, IsDir: n.IsDir, Size: n.Size, Mime: n.Mime,
		Thumbnail: nodeThumbState(n), ModifiedAt: isoTime(n.UpdatedAt),
	}
}

// publicLink is GET /public/{token} (PublicLink).
func (s *Server) publicLink(w http.ResponseWriter, r *http.Request) {
	v := linkOf(r)
	if !s.linkCookieOK(r, v, chi.URLParam(r, "token")) {
		writeJSON(w, http.StatusOK, map[string]any{"passwordRequired": true, "kind": v.row.Kind})
		return
	}
	expires := nullTime(v.row.ExpiresAt)
	if sharing.Kind(v.row.Kind) == sharing.Drop {
		var left *int64
		if v.row.MaxFiles.Valid {
			n := max(v.row.MaxFiles.Int64-v.row.FilesReceived, 0)
			left = &n
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"passwordRequired": false, "kind": v.row.Kind, "folderName": v.access.Node.Name,
			"maxFileBytes": nullInt(v.row.MaxFileBytes), "filesLeft": left, "expiresAt": expires,
		})
		return
	}
	na, _, err := s.visitorNode(r.Context(), v, "")
	if err != nil {
		s.publicError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"passwordRequired": false, "kind": v.row.Kind, "item": toPublicItem(na.Node), "expiresAt": expires,
		"downloadsLimited": v.row.MaxDownloads.Valid,
	})
}

// publicLinkPassword is POST /public/{token}/password (LinkPasswordRequest,
// 204 and the cookie): wrong passwords are limited per link and per address.
func (s *Server) publicLinkPassword(w http.ResponseWriter, r *http.Request) {
	v := linkOf(r)
	token := chi.URLParam(r, "token")
	var req struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if !v.row.PasswordHash.Valid {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// Wrong passwords are counted per address first: an address past its
	// own limit takes nothing from the link's. Right ones are counted per
	// address too, before the hash, and given back when the password is
	// wrong (counted above).
	client := s.clientIP(r)
	ip := limitIP(client)
	hits := []limitHit{
		{l: s.linkPassByIP, key: ip},
		{l: s.linkPassByNetLink, key: netTargetKey(limitNet(client), v.row.ID)},
		{l: s.linkPassByLink, key: strconv.FormatInt(v.row.ID, 10)},
	}
	if ok, wait := hitAll(hits); !ok {
		writeRateLimited(w, wait)
		return
	}
	okHits := []limitHit{{l: s.linkPassOKByIP, key: ip}}
	if ok, wait := hitAll(okHits); !ok {
		undoAll(hits)
		writeRateLimited(w, wait)
		return
	}
	right, err := s.verifyPassword(r.Context(), req.Password, v.row.PasswordHash.String)
	if err != nil {
		undoAll(hits)
		undoAll(okHits)
		s.hashFailed(w, r, err)
		return
	}
	if !right {
		undoAll(okHits)
		s.writeTxError(w, r, errLinkPasswordWrong)
		return
	}
	undoAll(hits)
	now := s.now()
	until := now.Add(linkCookieLife)
	if v.row.ExpiresAt.Valid && v.row.ExpiresAt.Int64 < until.Unix() {
		until = time.Unix(v.row.ExpiresAt.Int64, 0)
	}
	// Secure depends on the deployment, as for the session cookie (session.go).
	key := s.linkKey(linkCookiePurpose)
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // see above
		Name:     linkCookieName(key, v.row.ID),
		Value:    strconv.FormatInt(now.Unix(), 10) + "." + linkCookieMAC(key, "cookie", v.row.ID, v.row.PasswordHash.String, token, now.Unix()),
		Path:     "/api/v1/public/" + token,
		MaxAge:   max(int(until.Sub(now)/time.Second), 1),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   isHTTPS(r, s.trusted) || strings.HasPrefix(s.baseURL, "https://"),
	})
	w.WriteHeader(http.StatusNoContent)
}

// publicError answers an error of a public route: what a visitor may not
// see is the same answer as a link that does not work.
func (s *Server) publicError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errNodeNotFound) || errors.Is(err, errForbidden) {
		err = errLinkUnavailable
	}
	s.writeTxError(w, r, err)
}

// visitorNode resolves the node id ("" for the link's item) for the visitor
// of a share link v, with the creator's rights: a live node, the item or
// below it, nothing hidden on the way, that the creator may read
// (sharing.VisitorSees). steps runs from the node up to the item.
func (s *Server) visitorNode(ctx context.Context, v linkView, id string) (nodeAccess, []sharing.Step, error) {
	if sharing.Kind(v.row.Kind) != sharing.Share {
		return nodeAccess{}, nil, errLinkUnavailable
	}
	na := v.access
	if id != "" && id != v.row.NodeID {
		var err error
		if na, err = accessNode(ctx, s.q, v.creator, id); err != nil {
			return nodeAccess{}, nil, err
		}
	}
	// A name a mounted space does not show (a dot name) is not there for a
	// visitor either, as for the zip and the creator's own browsing.
	if shown, err := s.nameShownAlong(ctx, na); err != nil || !shown {
		if err == nil {
			err = errLinkUnavailable
		}
		return nodeAccess{}, nil, err
	}
	steps := []sharing.Step{{ID: na.Node.ID, Hidden: na.Node.HiddenWithoutAccess}}
	for i := len(na.Parent.Path) - 1; i >= 0 && steps[len(steps)-1].ID != v.row.NodeID; i-- {
		p := na.Parent.Path[i]
		steps = append(steps, sharing.Step{ID: p.ID, Hidden: p.HiddenWithoutAccess})
	}
	if !sharing.VisitorSees(v.link, sharing.Child{Steps: steps}, na.Level) {
		return nodeAccess{}, nil, errLinkUnavailable
	}
	return na, steps, nil
}

// publicChildren is GET /public/{token}/children?folder= (PublicChildren).
func (s *Server) publicChildren(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := linkOf(r)
	if ok, wait := s.linkListByIP.Hit(limitIP(s.clientIP(r))); !ok {
		writeRateLimited(w, wait)
		return
	}
	na, steps, err := s.visitorNode(ctx, v, r.URL.Query().Get("folder"))
	if err == nil && !na.Node.IsDir {
		err = errLinkUnavailable
	}
	if err != nil {
		s.publicError(w, r, err)
		return
	}
	names, err := s.nameJudge(ctx, na.Parent.Space)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	fa := folderAccess{
		Space: na.Parent.Space, Folder: &na.Node, Path: append(append([]store.Node{}, na.Parent.Path...), na.Node),
		Level: na.Level, Chain: na.Chain, ACL: na.Parent.ACL, Person: na.Parent.Person,
	}
	if isMounted(fa.Space) {
		s.refreshListing(ctx, fa)
	}
	rows, err := s.q.ListChildren(ctx, store.ListChildrenParams{SpaceID: fa.Space.ID, ParentID: nullID(na.Node.ID)})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	items := []publicItemJSON{}
	truncated := false
	for _, c := range visibleChildren(fa.Person, fa.Space, fa.Chain, rows, fa.ACL) {
		if !nameShown(names, c.Name) {
			continue
		}
		// A listing is cut at linkListMax items, and says so.
		if len(items) >= linkListMax {
			truncated = true
			break
		}
		level := levelIn(fa.Person, fa.Space, childChain(c, fa.ACL, fa.Chain))
		child := sharing.Child{Steps: append([]sharing.Step{{ID: c.ID, Hidden: c.HiddenWithoutAccess}}, steps...)}
		if sharing.VisitorSees(v.link, child, level) {
			items = append(items, toPublicItem(c))
		}
	}
	path := make([]map[string]string, 0, len(steps))
	for i := len(steps) - 1; i >= 0; i-- {
		name := na.Node.Name
		if i > 0 {
			name = fa.Path[len(fa.Path)-1-i].Name
		}
		path = append(path, map[string]string{"id": steps[i].ID, "name": name})
	}
	writeJSON(w, http.StatusOK, map[string]any{"folder": toPublicItem(na.Node), "path": path, "items": items, "truncated": truncated})
}

// ticketNode is the file a request of a public file route asks for (its
// node=, else the link's item), or "" for any other route: only a file's
// download and preview take a ticket. The files next to a glTF model
// (/related) ride on the model's ticket (model_related.go).
func ticketNode(r *http.Request, token string, v linkView) string {
	_, rest, _ := strings.Cut(r.URL.Path, "/public/"+token)
	if r.Method != http.MethodGet || (rest != "/download" && rest != "/content" && rest != "/related") {
		return ""
	}
	return cmp.Or(r.URL.Query().Get("node"), v.row.NodeID)
}

// linkKey is the key of the download tickets or of the password cookies
// (purpose): derived from the secret key (secret.key), never from anything
// kept in the database. While the vault is locked, a key drawn at start
// serves, and tickets and cookies end with the process (their MACs name
// their use, so one fallback key does not mix them).
func (s *Server) linkKey(purpose string) []byte {
	if s.secrets != nil {
		if k, err := s.secrets.DeriveKey(purpose, 32); err == nil {
			return k
		}
	}
	return s.ticketFallback
}

// linkTicketKey is the key of the download tickets.
func (s *Server) linkTicketKey() []byte { return s.linkKey(linkTicketPurpose) }

// ticketMAC binds a ticket to the link, the file and the time it was given.
func ticketMAC(key []byte, what string, linkID int64, nodeID string, issued int64) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("orrby-link-ticket\x00" + what + "\x00" + strconv.FormatInt(linkID, 10) + "\x00" + nodeID +
		"\x00" + strconv.FormatInt(issued, 10)))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// ticketName is the cookie name of the ticket of (link, file): opaque, so
// it tells neither the link's id nor the file's.
func ticketName(key []byte, linkID int64, nodeID string) string {
	return linkTicketPrefix + ticketMAC(key, "name", linkID, nodeID, 0)[:16]
}

// ticketOK reports whether the request holds the download ticket of the
// link v and the file nodeID, given less than sharing.TicketLife ago.
func (s *Server) ticketOK(r *http.Request, v linkView, nodeID string) bool {
	if nodeID == "" {
		return false
	}
	key := s.linkTicketKey()
	c, err := r.Cookie(ticketName(key, v.row.ID, nodeID))
	if err != nil {
		return false
	}
	at, mac, ok := strings.Cut(c.Value, ".")
	issued, err := strconv.ParseInt(at, 10, 64)
	if !ok || err != nil {
		return false
	}
	age := s.now().Unix() - issued
	if age < -60 || age >= int64(sharing.TicketLife/time.Second) {
		return false
	}
	return hmac.Equal([]byte(mac), []byte(ticketMAC(key, "ticket", v.row.ID, nodeID, issued)))
}

// setTicket gives the visitor the download ticket of the link v and the
// file nodeID, scoped to the link's routes like the password's cookie.
func (s *Server) setTicket(w http.ResponseWriter, r *http.Request, v linkView, nodeID string) {
	key, now := s.linkTicketKey(), s.now().Unix()
	// Secure depends on the deployment, as for the session cookie (session.go).
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // see above
		Name:     ticketName(key, v.row.ID, nodeID),
		Value:    strconv.FormatInt(now, 10) + "." + ticketMAC(key, "ticket", v.row.ID, nodeID, now),
		Path:     "/api/v1/public/" + chi.URLParam(r, "token"),
		MaxAge:   int(sharing.TicketLife / time.Second),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   isHTTPS(r, s.trusted) || strings.HasPrefix(s.baseURL, "https://"),
	})
}

// countDownload counts one download of the link v; false when its limit
// was reached meanwhile.
func (s *Server) countDownload(ctx context.Context, v linkView) (bool, error) {
	n, err := s.q.CountShareDownload(ctx, v.row.ID)
	return n > 0, err
}

// ticketGate is what a file's download or preview runs once the file is
// open, before anything is sent: without the ticket of this file, the
// request counts one download (sharing.CountsDownload), whatever its Range,
// If-Range or conditional headers, and gives the ticket; with it, nothing
// is counted. Counted after the open, a file that cannot be read costs
// nothing.
func (s *Server) ticketGate(w http.ResponseWriter, r *http.Request, nodeID string, kind sharing.DownloadKind) func() error {
	return func() error {
		v := linkOf(r)
		if !sharing.CountsDownload(v.link, sharing.DownloadRequest{Kind: kind, Ticket: s.ticketOK(r, v, nodeID)}) {
			return nil
		}
		ok, err := s.countDownload(r.Context(), v)
		if err != nil {
			return err
		}
		if !ok {
			return errLinkUnavailable
		}
		s.setTicket(w, r, v, nodeID)
		return nil
	}
}

// publicFile resolves the file node= (the shared file when omitted) for a
// preview or a download: a file the visitor sees, stored somewhere.
func (s *Server) publicFile(r *http.Request) (nodeAccess, error) {
	na, _, err := s.visitorNode(r.Context(), linkOf(r), r.URL.Query().Get("node"))
	if err == nil {
		err = checkPreview(na)
	}
	return na, err
}

// publicDownload is GET /public/{token}/download?node=: a file, Range supported.
func (s *Server) publicDownload(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	na, err := s.publicFile(r)
	if err != nil {
		s.publicError(w, r, err)
		return
	}
	n := na.Node
	open := func() (io.ReadSeekCloser, error) { return s.openBlob(ctx, n) }
	if isMounted(na.Parent.Space) {
		open = func() (io.ReadSeekCloser, error) { return s.openMounted(ctx, na) }
	}
	s.serveFileAs(w, r, n, open, fileHeaders{
		ContentType: "application/octet-stream", Disposition: contentDisposition(n.Name), CSP: "sandbox",
		CacheControl: "no-store", BeforeSend: s.ticketGate(w, r, n.ID, sharing.WholeFile),
	})
}

// visitorBelow keeps, of the nodes under the folder root (a zip's tree),
// those a visitor sees: nothing hidden on the way from the node up to root
// (sharing.VisitorSees). The creator's rights on each are the zip plan's
// own check (zipNodeOK), so Read stands for them here.
func visitorBelow(link sharing.Link, rootID string, below []store.Node) []store.Node {
	byID := make(map[string]store.Node, len(below))
	for _, n := range below {
		byID[n.ID] = n
	}
	out := below[:0:0]
	for _, n := range below {
		steps := []sharing.Step{{ID: n.ID, Hidden: n.HiddenWithoutAccess}}
		for at := n.ParentID.String; at != rootID; {
			p, ok := byID[at]
			if !ok {
				steps = nil
				break
			}
			steps = append(steps, sharing.Step{ID: p.ID, Hidden: p.HiddenWithoutAccess})
			at = p.ParentID.String
		}
		if steps == nil {
			continue
		}
		steps = append(steps, sharing.Step{ID: rootID})
		if sharing.VisitorSees(sharing.Link{Kind: link.Kind, NodeID: rootID}, sharing.Child{Steps: steps}, access.Read) {
			out = append(out, n)
		}
	}
	return out
}

// publicZip is GET /public/{token}/zip?folder=: the shared folder, or one
// below it, as one zip, made while it is sent; it counts once.
func (s *Server) publicZip(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := linkOf(r)
	na, _, err := s.visitorNode(ctx, v, r.URL.Query().Get("folder"))
	if err == nil && !na.Node.IsDir {
		err = errLinkUnavailable
	}
	if err != nil {
		s.publicError(w, r, err)
		return
	}
	// A visitor never takes the slots of the accounts' zips: the links have
	// their own (one per link), and each address a limited rate.
	if _, ok, wait := s.linkZipByIP.Take(limitIP(s.clientIP(r))); !ok {
		writeRateLimited(w, wait)
		return
	}
	slotCtx, cancel := context.WithTimeout(ctx, zipSlotWait)
	release, err := takeSlot(slotCtx, &s.linkZipUsers, s.linkZipSlots, maxLinkZipsPerLink, v.row.ID)
	cancel()
	if err != nil {
		w.Header().Set("Retry-After", "5")
		writeError(w, http.StatusServiceUnavailable, "busy", "Too many zips are being made right now. Try again in a few seconds.")
		return
	}
	defer release()
	judge, err := s.zipJudge(ctx, na.Parent.Person, na.Parent.Space)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	root := zipRoot{Judge: judge, Node: na.Node, Chain: na.Chain, ACL: na.Parent.ACL}
	budget := defaultZipLimits.Entries + 1
	if err := s.zipTree(ctx, na.Parent.Space, &root, &budget); err != nil {
		s.writeTxError(w, r, err)
		return
	}
	root.Below = visitorBelow(v.link, root.Node.ID, root.Below)
	roots := []zipRoot{root}
	plan, err := planZip(roots, defaultZipLimits)
	if err != nil {
		s.publicError(w, r, err)
		return
	}
	ok, err := s.countDownload(ctx, v)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !ok {
		s.writeTxError(w, r, errLinkUnavailable)
		return
	}
	roots[0].Below = nil
	lz := s.newLinkZip(v.row)
	s.streamZip(w, r, v.creator, roots, plan, lz.vet)
}

// errLinkZipEnded cuts a link's zip whose link no longer serves (#329).
var errLinkZipEnded = errors.New("zip: the link no longer serves")

// linkZipFresh is how long what a public zip's vet read again holds
// (#359): a change to the link, its creator or a folder on the way counts
// at most this late. One entry read again costs then a node by its key;
// the link with its creator's access, and each folder, are read again at
// most once per linkZipFresh.
const linkZipFresh = time.Second

// linkZip judges, on its turn, each entry of the zip of one link (#329,
// #359): an entry goes only while a new request of the same zip would
// still send it (sharing.ZipEntryFate). The link is read again (disabled,
// expired, deleted, its item trashed, its creator without the right, or a
// password set or changed since the zip began: cut), and so is the way
// from the entry up to the link's item, not only up to the zipped folder
// (that folder moved out of the item, hidden, or a folder hidden between
// them: the entry is left out, as one hidden below). Used by one zip, in
// its own goroutine.
type linkZip struct {
	s        *Server
	linkID   int64
	item     string // the link's item, where the way up ends
	password string // the hash when the zip began, "" for none
	// run and link are the link read again at linkAt.
	run    sharing.ZipRun
	link   sharing.Link
	linkAt time.Time
	read   bool
	// folders are the folders read again on the way up, each at its own
	// time. A file is read at its own entry, never on the way up of
	// another: it is not kept (about 100 bytes each, 5 MB for a zip of
	// 50,000 files, #329).
	folders map[string]zipWay
}

// zipWay is a node on the way up, as read at at.
type zipWay struct {
	gone   bool // deleted or trashed
	parent string
	top    bool // no parent: at a space's top
	hidden bool
	at     time.Time
}

func (s *Server) newLinkZip(row store.ShareLink) *linkZip {
	return &linkZip{s: s, linkID: row.ID, item: row.NodeID, password: row.PasswordHash.String,
		folders: map[string]zipWay{}}
}

// fresh reports whether something read at at still holds at now (a clock
// that went back reads again).
func fresh(at, now time.Time) bool {
	return !now.Before(at) && now.Sub(at) < linkZipFresh
}

// vet is streamZip's vet: nil sends e, errZipSkip leaves it out,
// errLinkZipEnded cuts the zip.
func (z *linkZip) vet(ctx context.Context, e zipEntry) error {
	now := z.s.now()
	if !z.read || !fresh(z.linkAt, now) {
		row, err := z.s.q.GetShareLink(ctx, z.linkID)
		if errors.Is(err, sql.ErrNoRows) {
			return errLinkZipEnded
		}
		if err != nil {
			return fmt.Errorf("zip: read link %d: %w", z.linkID, err)
		}
		v, err := z.s.resolveLink(ctx, row)
		if err != nil {
			return err
		}
		z.run = sharing.ZipRun{State: v.state, PasswordAtStart: z.password, PasswordNow: row.PasswordHash.String}
		z.link, z.linkAt, z.read = sharing.Link{Kind: v.link.Kind, NodeID: z.item}, now, true
	}
	steps, err := z.steps(ctx, e.Node.ID, now)
	if err != nil {
		return err
	}
	switch sharing.ZipEntryFate(z.run, z.link, sharing.Child{Steps: steps}) {
	case sharing.ZipStop:
		return errLinkZipEnded
	case sharing.ZipSkip:
		return errZipSkip
	}
	return nil
}

// steps is the way from the node id up to the link's item, as the steps of
// sharing.Child: id read now, the folders above it from what was read
// within linkZipFresh. Nil when a node on the way is gone, trashed, or no
// longer under the item.
func (z *linkZip) steps(ctx context.Context, id string, now time.Time) ([]sharing.Step, error) {
	var steps []sharing.Step
	for i := range files.MaxFolderDepth + 2 {
		w, ok := z.folders[id]
		if i == 0 || !ok || !fresh(w.at, now) {
			var err error
			if w, err = z.readWay(ctx, id, now); err != nil {
				return nil, err
			}
		}
		switch {
		case w.gone:
			return nil, nil
		case id == z.item:
			return append(steps, sharing.Step{ID: id}), nil
		case w.top:
			return nil, nil
		}
		steps = append(steps, sharing.Step{ID: id, Hidden: w.hidden})
		id = w.parent
	}
	return nil, nil
}

// readWay reads the node id now, and keeps it when it is a folder.
func (z *linkZip) readWay(ctx context.Context, id string, now time.Time) (zipWay, error) {
	n, err := z.s.q.GetNode(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return zipWay{}, fmt.Errorf("zip: read node %s: %w", id, err)
	}
	w := zipWay{gone: err != nil || n.DeletedAt.Valid, parent: n.ParentID.String, top: !n.ParentID.Valid,
		hidden: n.HiddenWithoutAccess, at: now}
	if err == nil && n.IsDir {
		z.folders[id] = w
	}
	return w, nil
}

// publicThumbnail is GET /public/{token}/thumbnail?node=&size=: never counts.
func (s *Server) publicThumbnail(w http.ResponseWriter, r *http.Request) {
	size, err := thumbSize(r.URL.Query().Get("size"))
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	na, err := s.publicFile(r)
	if err != nil {
		s.publicError(w, r, err)
		return
	}
	s.serveThumbnail(w, r, na, size, "no-store")
}

// publicContent is GET /public/{token}/content?node=&as=: the rules of
// /nodes/{id}/content; counts like a download, with the same ticket, so a
// preview followed by the download of the same file counts once.
func (s *Server) publicContent(w http.ResponseWriter, r *http.Request) {
	na, err := s.publicFile(r)
	if err != nil {
		s.publicError(w, r, err)
		return
	}
	s.serveContent(w, r, na, "no-store", s.ticketGate(w, r, na.Node.ID, sharing.Preview))
}
