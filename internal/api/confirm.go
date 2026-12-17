package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/directory"
)

// The confirmed mode of a session (#329; owner's decision, 2026-12-02): a
// sensitive action asks again for the password, and the code when two-step
// sign-in is on, when the session's last sign-in or confirmation is older
// than confirmWindow. An account without a password here confirms at its
// single sign-on provider, by a forced new sign-in. An API token never
// confirms: the routes below refuse it.

const (
	// confirmWindow is how long a sign-in or a confirmation lets the
	// sensitive actions through.
	confirmWindow = 10 * time.Minute
	// confirmSkew is how far in the future a confirmation may stand (the
	// clock set back a little): beyond, it holds nothing.
	confirmSkew = time.Minute
)

// The ways a session confirms (confirmHow.Method).
const (
	confirmByPassword = "password"
	confirmBySSO      = "sso"
)

// confirmFresh reports whether a confirmation made at confirmedAt (unix
// seconds; 0 or less: never) still holds at now: for confirmWindow, the
// end included. Pure.
func confirmFresh(confirmedAt int64, now time.Time) bool {
	if confirmedAt <= 0 {
		return false
	}
	age := now.Sub(time.Unix(confirmedAt, 0))
	return age >= -confirmSkew && age <= confirmWindow
}

// confirmedPrefixes are the route prefixes (under /api/v1) of which every
// write asks a recent confirmation: the accounts and their roles, and the
// directory's routes that change an account (link, rename, apply a held
// sync, ignore).
var confirmedPrefixes = []string{"/admin/users", "/admin/directory"}

// confirmedRoutes are the other writes that ask one ("METHOD route", the
// router's pattern under /api/v1).
var confirmedRoutes = map[string]bool{
	// A token outlives the session that made it (#329 review, routes 1).
	"POST /account/tokens": true,
	// Every secret erased; the S3 keys of the storage.
	"POST /admin/storage/vault/reset": true,
	"PUT /admin/storage/s3/keys":      true,
	// The backup of the server (issue #23): the whole server in one file,
	// its schedule and passphrase, a backup to the folder now. Its files'
	// download (GET /admin/backup/archives/{name}) asks it in the route.
	"POST /admin/backup":         true,
	"PUT /admin/backup/schedule": true,
	"POST /admin/backup/run":     true,
	// The off-site copy (issue #54): where the backups go, with keys, and
	// a copy now.
	"PUT /admin/backup/offsite":      true,
	"POST /admin/backup/offsite/run": true,
	// Orrby's address (#95): it decides which pages may write, and whether
	// cookies are Secure.
	"PUT /admin/base-url": true,
	// The move of the storage (1.10.0): every file of the server moved, its
	// cancel, the approval of source problems, and the erase or the
	// forgetting of the old storage.
	"POST /admin/storage/move":         true,
	"POST /admin/storage/move/cancel":  true,
	"POST /admin/storage/move/approve": true,
	"POST /admin/storage/old/erase":    true,
	"POST /admin/storage/old/forget":   true,
	// The encryption of the files (1.12.0, R9): the recovery key given out,
	// a pass started either way, the problems of a disable approved.
	"POST /admin/storage/encryption/key":     true,
	"POST /admin/storage/encryption/start":   true,
	"POST /admin/storage/encryption/disable": true,
	"POST /admin/storage/encryption/approve": true,
}

// confirmedAddonSettings are the addons whose settings decide who signs
// in and who becomes an administrator: PUT /admin/addons/{id}/settings
// asks a confirmation for them only.
var confirmedAddonSettings = map[string]bool{"ldap": true, "sso": true, "entra": true}

// addonRoute is the router's pattern of the addons' own APIs (serveAddon):
// chi sees no route of theirs (they answer in their own handler), so
// addonNeedsConfirm decides for them.
const addonRoute = "/addons/{id}/*"

// confirmedAddonWrites are the writes of the addons' own APIs that ask a
// recent confirmation ("METHOD id path", path as the addon sees it): the
// credentials Orrby uses with the directory and the provider, set as the
// settings that name them are (PUT /admin/addons/{id}/settings).
var confirmedAddonWrites = map[string]bool{
	"PUT ldap /password": true,
	"PUT sso /secret":    true,
	// The Entra ID addon's client secret, set or erased (owner's
	// decision, 2026-12-15).
	"PUT entra /secret":    true,
	"DELETE entra /secret": true,
	// An import that replaces the caller's own notes (issue #8).
	"POST notes /import/replace": true,
	// An import that replaces the caller's own events or reminders.
	"POST calendar /import/replace":  true,
	"POST reminders /import/replace": true,
}

// collectionRoutes are the addons whose data sits in collections (1.9.0,
// issue #119): the prefix of a collection's routes, as the addon sees them.
var collectionRoutes = map[string]string{"calendar": "/calendars/", "reminders": "/lists/"}

// collectionReplace reports whether path (as the addon id sees it) is the
// import that replaces one collection's content,
// <prefix>{cid}/import/replace: whatever {cid} holds, escaped slashes
// included, so the confirmation never depends on how the addon reads it.
// Pure.
func collectionReplace(id, path string) bool {
	prefix, ok := collectionRoutes[id]
	if !ok {
		return false
	}
	cid, ok := strings.CutPrefix(path, prefix)
	if !ok {
		return false
	}
	cid, ok = strings.CutSuffix(cid, "/import/replace")
	return ok && cid != ""
}

// addonNeedsConfirm reports whether the request method on path (as the
// addon id sees it, under /api/v1/addons/{id}) asks a recent confirmation.
// Pure.
func addonNeedsConfirm(method, id, path string) bool {
	if method == http.MethodPost && collectionReplace(id, path) {
		return true
	}
	return confirmedAddonWrites[method+" "+id+" "+path]
}

// addonConfirmsAnyone reports whether a confirmed write of an addon's own
// API (path as the addon sees it) is asked of anyone who sends it, not
// only of an administrator: an import that replaces a person's own data of
// a component erases it, whoever they are (issue #8), the whole component's
// or one calendar's or list's (issue #119). Pure.
func addonConfirmsAnyone(path string) bool {
	if path == "/import/replace" {
		return true
	}
	for id := range collectionRoutes {
		if collectionReplace(id, path) {
			return true
		}
	}
	return false
}

// needsConfirm reports whether the request method on route (the router's
// pattern under /api/v1, "" when none matches) asks a recent confirmation;
// id is the route's {id}, if any. A read never does. Pure.
func needsConfirm(method, route, id string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	for _, p := range confirmedPrefixes {
		if route == p || strings.HasPrefix(route, p+"/") {
			return true
		}
	}
	if route == "/admin/addons/{id}/settings" && method == http.MethodPut {
		return confirmedAddonSettings[id]
	}
	return confirmedRoutes[method+" "+route]
}

// confirmHow is how an account confirms: its method ("password" or "sso")
// and whether a code of two-step sign-in is asked with it.
type confirmHow struct {
	Method    string `json:"method"`
	NeedsCode bool   `json:"needsCode"`
}

// confirmStateJSON is GET /auth/me's confirm: confirmHow, and until when
// the session's last confirmation holds (absent: it holds no more, or
// never did).
type confirmStateJSON struct {
	confirmHow
	Until *string `json:"until"`
}

// confirmMethodOf is how account a confirms: with its password when it can
// sign in with one (a directory account's is its directory's, as reauth
// checks it; one the SSO created and that has a password too, which the
// sign-in takes, session.go), at the provider when it cannot (no password,
// or the SSO addon's option keeps it off: ssoRequired,
// directory.SSORequired). Pure.
func confirmMethodOf(a directory.Account, ssoRequired bool) string {
	switch {
	case ssoRequired:
		return confirmBySSO
	case directory.HasDirectoryPassword(a):
		return confirmByPassword
	case !a.HasPassword:
		return confirmBySSO
	}
	return confirmByPassword
}

// ssoSignInConfirmedAt is the confirmation an SSO sign-in that asked no
// code of Orrby gives its session (unix seconds; 0: none): the provider's
// auth_time, when it says it signed the person in within confirmWindow of
// now (no later than now). A sign-in the provider made silently, on a
// session it already held, proves nothing: the session opens unconfirmed
// (#329; owner's decision, 2026-12-02: a sign-in where nothing was typed
// does not prove presence). Pure.
func ssoSignInConfirmedAt(authTime, now time.Time) int64 {
	if authTime.IsZero() || !confirmFresh(authTime.Unix(), now) {
		return 0
	}
	return min(authTime.Unix(), now.Unix())
}

// setupStamp is what POST /auth/2fa/setup keeps of the password it took
// (#329): when, and in which session (directory.SessionPrint of its token
// hash). Pure.
func setupStamp(at time.Time, tokenHash []byte) string {
	return strconv.FormatInt(at.Unix(), 10) + " " + directory.SessionPrint(tokenHash)
}

// setupConfirmedAt is the confirmation the activation of two-step sign-in
// gives the session of tokenHash it renews (unix seconds; 0: none, the
// session keeps its own): the time of the setup's password, when the setup
// ran in this very session and that password holds (confirmFresh) at now.
// stamp is setupStamp's ("" for a setup made before it was kept). Pure.
func setupConfirmedAt(stamp string, tokenHash []byte, now time.Time) int64 {
	at, print, ok := strings.Cut(stamp, " ")
	if !ok || print == "" || print != directory.SessionPrint(tokenHash) {
		return 0
	}
	unix, err := strconv.ParseInt(at, 10, 64)
	if err != nil || !confirmFresh(unix, now) {
		return 0
	}
	return unix
}

// confirmStateOf is confirmStateJSON of how, for a session confirmed at
// confirmedAt, at now. Pure.
func confirmStateOf(how confirmHow, confirmedAt int64, now time.Time) confirmStateJSON {
	out := confirmStateJSON{confirmHow: how}
	if confirmFresh(confirmedAt, now) {
		until := isoTime(time.Unix(confirmedAt, 0).Add(confirmWindow).Unix())
		out.Until = &until
	}
	return out
}

// confirmHowOf reads how user confirms.
func (s *Server) confirmHowOf(ctx context.Context, q *store.Queries, user store.User) (confirmHow, error) {
	required, err := s.ssoRequired(ctx, q, user)
	if err != nil {
		return confirmHow{}, err
	}
	on, err := hasTwoFactor(ctx, q, user.ID)
	if err != nil {
		return confirmHow{}, err
	}
	return confirmHow{Method: confirmMethodOf(directory.AccountOf(user), required), NeedsCode: on}, nil
}

// requireRecentConfirm refuses, with 403 confirm_required and how to
// confirm, a request that needsConfirm when its session's last
// confirmation no longer holds; a token always. The route is found as the
// /api/v1 router (s.confirmRoutes, set by routes) will find it (the same
// path, chi's Find), before any handler runs. An /admin route of a person
// who is not an administrator goes on: requireAdmin refuses it.
func (s *Server) requireRecentConfirm(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		routes := s.confirmRoutes.Load()
		sess := currentSession(r)
		if routes == nil {
			// Never: routes sets it before any request. Closed.
			s.internalError(w, r, errors.New("the confirmed mode has no router"))
			return
		}
		if sess == nil {
			next.ServeHTTP(w, r)
			return
		}
		path := r.URL.Path
		if rctx := chi.RouteContext(r.Context()); rctx != nil && rctx.RoutePath != "" {
			path = rctx.RoutePath
		}
		probe := chi.NewRouteContext()
		route := (*routes).Find(probe, r.Method, path)
		id := probe.URLParam("id")
		need := needsConfirm(r.Method, route, id)
		anyone := false
		if route == addonRoute {
			// The path the addon will see: serveAddon strips this prefix
			// from the decoded path (http.StripPrefix), whatever escapes
			// the router read.
			rest, ok := strings.CutPrefix(r.URL.Path, "/api/v1/addons/"+id)
			need = ok && addonNeedsConfirm(r.Method, id, rest)
			anyone = need && addonConfirmsAnyone(rest)
		}
		// The confirmed addon writes are an administrator's too (the
		// addon refuses anyone else), but for a person's own data.
		adminOnly := strings.HasPrefix(route, "/admin/") || (route == addonRoute && !anyone)
		if !need || (adminOnly && !sess.user.IsAdmin) {
			next.ServeHTTP(w, r)
			return
		}
		if s.recentlyConfirmed(w, r, sess) {
			next.ServeHTTP(w, r)
		}
	})
}

// recentlyConfirmed reports whether sess's last confirmation still holds
// (confirmFresh); when it does not, it has answered 403 confirm_required
// with how to confirm, and a token always. requireRecentConfirm asks it for
// the routes of needsConfirm; a handler whose body decides (an erase of
// POST /admin/addons/apply, addonChangesErase) asks it the same way.
func (s *Server) recentlyConfirmed(w http.ResponseWriter, r *http.Request, sess *session) bool {
	if sess.apiToken {
		writeError(w, http.StatusForbidden, "confirm_required", "A session confirms, never a token.")
		return false
	}
	if confirmFresh(sess.confirmedAt, s.now()) {
		return true
	}
	how, err := s.confirmHowOf(r.Context(), s.q, sess.user)
	if err != nil {
		s.internalError(w, r, err)
		return false
	}
	writeErrorBody(w, http.StatusForbidden, errorDetail{Code: "confirm_required",
		Message: "Confirm it is you to do this.", Confirm: &how})
	return false
}

// confirmRequest is the body of POST /auth/confirm.
type confirmRequest struct {
	Password string `json:"password"`
	Code     string `json:"code"`
}

// errSessionEnded answers a confirmation whose session ended meanwhile.
var errSessionEnded = &apiError{status: http.StatusUnauthorized, code: "unauthenticated", message: "This session has ended."}

// confirmSession answers POST /auth/confirm {password, code}: the
// account's password (reauth: its limits, and the session closed after
// too many wrong ones) and its code when two-step sign-in is on
// (accountCode) mark the session confirmed now. 204. Refused to a token
// and to an account that confirms at its provider (403 confirm_by_sso).
func (s *Server) confirmSession(w http.ResponseWriter, r *http.Request) {
	var req confirmRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	sess := currentSession(r)
	if sess.apiToken { // never: /auth refuses tokens; kept as a second lock
		writeError(w, http.StatusForbidden, "forbidden", "A session confirms, never a token.")
		return
	}
	how, err := s.confirmHowOf(r.Context(), s.q, sess.user)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if how.Method != confirmByPassword {
		writeError(w, http.StatusForbidden, "confirm_by_sso", "This account confirms at its single sign-on provider.")
		return
	}
	if !s.reauth(w, r, req.Password) {
		return
	}
	if how.NeedsCode && !s.confirmCode(w, r, sess, req.Code) {
		return
	}
	if err := s.markConfirmed(r.Context(), sess); err != nil {
		s.writeTxError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// confirmCode is accountCode for a confirmation of sess (#329): a wrong
// code also uses one of the session's tries, as reauth's wrong passwords
// do, and once they are used the session is closed (401), so a session
// left open cannot try codes on and on, through the password or the
// provider. A refusal that is no wrong code (a limit, the vault) gives the
// try back.
func (s *Server) confirmCode(w http.ResponseWriter, r *http.Request, sess *session, code string) bool {
	bySession := []limitHit{{l: s.reauthBySession, key: hex.EncodeToString(sess.tokenHash)}}
	if ok, _ := hitAll(bySession); !ok {
		s.closeReauthSession(w, r, sess)
		return false
	}
	ok, wrong := s.checkAccountCode(w, r, sess.user.ID, code)
	if !wrong {
		undoAll(bySession)
	}
	return ok
}

// markConfirmed marks the live session sess confirmed now, in a
// transaction that reads it again: errSessionEnded when it ended (signed
// out, its password changed, the account disabled) since the request came
// in.
func (s *Server) markConfirmed(ctx context.Context, sess *session) error {
	return s.withTx(ctx, func(q *store.Queries) error {
		n, err := q.ConfirmSession(ctx, store.ConfirmSessionParams{Now: s.now().Unix(), TokenHash: sess.tokenHash,
			ConfirmedAt: sql.NullInt64{Int64: s.now().Unix(), Valid: true}})
		if err != nil {
			return err
		}
		if n == 0 {
			return errSessionEnded
		}
		return nil
	})
}

// confirmSSORequest is the body of POST /auth/confirm/sso.
type confirmSSORequest struct {
	// Return is the page of Orrby the browser comes back to, with
	// ?confirm=<code> added (confirmBackURL).
	Return string `json:"return"`
	Code   string `json:"code"`
}

// startSSOConfirm answers POST /auth/confirm/sso {return, code}: for an
// account that confirms at its provider, with its code when two-step
// sign-in is on, it keeps a confirmation in flight (LinkTTL) and answers
// {url} at the provider, which is asked for a new sign-in. The same
// per-address limit as an SSO sign-in's start (ssoByIP). return must be a
// clean path of Orrby (directory.SafeReturn), never another site.
func (s *Server) startSSOConfirm(w http.ResponseWriter, r *http.Request) {
	var req confirmSSORequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	sess := currentSession(r)
	if sess.apiToken { // never: /auth refuses tokens; kept as a second lock
		writeError(w, http.StatusForbidden, "forbidden", "A session confirms, never a token.")
		return
	}
	if req.Return == "" || directory.SafeReturn(req.Return) != req.Return {
		writeValidation(w, "The page to come back to must be a page of Orrby.", map[string]string{"return": "invalid"})
		return
	}
	user := sess.user
	how, err := s.confirmHowOf(ctx, s.q, user)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if how.Method != confirmBySSO {
		writeError(w, http.StatusForbidden, "confirm_by_password", "This account confirms with its password.")
		return
	}
	el := s.externalLogin()
	issuer := s.ssoIssuer()
	if issuer == "" {
		s.writeTxError(w, r, errSSOOff)
		return
	}
	client := s.clientIP(r)
	key := limitIP(client)
	if ok, wait := s.ssoByIP.Hit(key); !ok {
		writeRateLimited(w, wait)
		return
	}
	redirect := s.ssoRedirectURL()
	if redirect == "" {
		writeError(w, http.StatusServiceUnavailable, "sso_needs_base_url",
			"Single sign-on needs Orrby's address (Administration > Security, or ORRBY_BASE_URL).")
		return
	}
	if _, linked, err := identityOf(ctx, s.q, user.ID, issuer); err != nil {
		s.internalError(w, r, err)
		return
	} else if !linked {
		s.writeTxError(w, r, errNotLinked)
		return
	}
	// The code before the provider (a choice: the same proof as the SSO
	// sign-in's code after it, both bound to this session).
	if how.NeedsCode && !s.confirmCode(w, r, sess, req.Code) {
		return
	}
	state, err1 := directory.RandomToken()
	nonce, err2 := directory.RandomToken()
	verifier, err3 := directory.RandomToken()
	if err := errors.Join(err1, err2, err3); err != nil {
		s.internalError(w, r, err)
		return
	}
	sum := sha256.Sum256([]byte(verifier))
	// A new sign-in at the provider (prompt=login, max_age=0), as for a
	// link: a session the provider already holds proves nothing now.
	authURL, err := el.Begin(ctx, addon.LoginStart{State: state, Nonce: nonce,
		Challenge: base64.RawURLEncoding.EncodeToString(sum[:]), RedirectURL: redirect, ForceLogin: true})
	if err != nil {
		s.logger.WarnContext(ctx, "sso confirm start failed", "reason", addon.SSORefusalOf(err))
		writeDirectoryUnavailable(w)
		return
	}
	id, err := s.ssoPending.Put(key, limitNet(client), directory.Pending{State: state, Nonce: nonce, Verifier: verifier,
		Issuer: issuer, Return: req.Return, LinkUser: user.ID, LinkSession: directory.SessionPrint(sess.tokenHash),
		LinkStamp: directory.CredentialStamp(user.PasswordHash.String), LinkStart: s.now(), Confirm: true,
		RedirectURL: redirect})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.setSSOCookie(w, r, id)
	writeJSON(w, http.StatusOK, map[string]string{"url": authURL})
}

// confirmBackURL is ret (a path SafeReturn kept) with ?confirm=code added,
// the other parameters kept; "/?confirm=code" if it would not be a clean
// path of Orrby. Pure.
func confirmBackURL(ret, code string) string {
	u, err := url.Parse(ret)
	if err == nil {
		q := u.Query()
		q.Set("confirm", code)
		u.RawQuery = q.Encode()
		if out := u.String(); directory.SafeReturn(out) == out {
			return out
		}
	}
	return "/?" + url.Values{"confirm": {code}}.Encode()
}

// ssoConfirmBack returns the answer that sends the browser back to the
// page a confirmation started from, with its code.
func ssoConfirmBack(ret string) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, code string) {
		http.Redirect(w, r, confirmBackURL(ret, code), http.StatusFound)
	}
}

// finishSSOConfirm ends a confirmation at /auth/sso/callback, once the
// token is verified (nonce and issuer included) exactly as for a sign-in.
// It never opens a session: the facts are read, decided
// (directory.DecideConfirm) and the session marked in one transaction; a
// refusal is journaled here, once.
func (s *Server) finishSSOConfirm(w http.ResponseWriter, r *http.Request, p directory.Pending, id addon.Identity) {
	ctx := r.Context()
	back := ssoConfirmBack(p.Return)
	ret := directory.LinkReturn{Identity: id}
	sess := currentSession(r)
	ok, why := false, directory.LinkRefusedSession
	gate := s.entraGate()
	err := s.withTx(ctx, func(q *store.Queries) error {
		if sess != nil && !sess.apiToken {
			// The session that came back; that it still lives now, not only
			// when the request came in, is the write's below (no row).
			ret.Session, ret.SessionUser = directory.SessionPrint(sess.tokenHash), sess.user.ID
		}
		u, err := q.GetUserByID(ctx, p.LinkUser)
		switch {
		case err == nil:
			a := directory.AccountOf(u)
			ret.Account, ret.Stamp = &a, directory.CredentialStamp(u.PasswordHash.String)
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		holder, err := q.GetUserByIdentity(ctx, store.GetUserByIdentityParams{Issuer: id.Issuer, Subject: id.Subject})
		switch {
		case err == nil:
			ret.Holder = holder.ID
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if ok, why = directory.DecideConfirm(p, ret, gate); !ok {
			return nil
		}
		n, err := q.ConfirmSession(ctx, store.ConfirmSessionParams{Now: s.now().Unix(), TokenHash: sess.tokenHash,
			ConfirmedAt: sql.NullInt64{Int64: s.now().Unix(), Valid: true}})
		if err == nil && n == 0 {
			// The session ended or expired during the round trip (an end
			// through the gate stops this request before; one that did not
			// pass through it, or the expiry, gets here): nothing is
			// written, the person signs in again.
			ok, why = false, directory.LinkRefusedSession
		}
		return err
	})
	if err != nil {
		s.logger.ErrorContext(ctx, "sso confirm failed", "error", err.Error())
		back(w, r, "failed")
		return
	}
	if !ok {
		// The one line of a refused confirmation (owner's decision,
		// 2026-12-15): the callback writes none for it.
		s.ssoRefused(r, confirmRefusal(why, id, ret.Account, gate), nil, &id)
		back(w, r, why)
		return
	}
	if id.AuthTime.IsZero() {
		// Some providers ignore max_age and send no auth_time: the
		// confirmation stands on the provider's page alone.
		s.logger.InfoContext(ctx, "sso confirm: the token has no auth_time, the fresh sign-in is not checked")
	}
	back(w, r, directory.ConfirmOK)
}

// confirmRefusal is the journal's reason for a confirmation DecideConfirm
// refused with why: an Entra ID refusal as at a sign-in ("entra_" + its
// code), the SSO's access rule as the callback wrote it before, any other
// "confirm_" + why.
func confirmRefusal(why string, id addon.Identity, a *directory.Account, gate directory.EntraGate) string {
	if why != directory.LinkRefusedAccess {
		return "confirm_" + why
	}
	if a != nil {
		if code := directory.EntraSSORefusal(id, a, gate); code != "" {
			return "entra_" + code
		}
	}
	return cmp.Or(id.Refusal, addon.SSORefusalAccessGroup)
}
