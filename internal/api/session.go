package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/directory"
	"github.com/quelquun667/orrby/internal/inflight"
)

const (
	sessionCookie = "orrby_session"
	// A session lasts a day, or 30 days with "remember me".
	sessionTTL         = 24 * time.Hour
	rememberSessionTTL = 30 * 24 * time.Hour
)

type sessionKey struct{}

// session is the logged-in user of a request.
type session struct {
	user      store.User
	tokenHash []byte
	// deviceKey is the known-login key of the session's device, "" if
	// unknown (see refreshPlace).
	deviceKey string
	// apiToken: the request carries an API token (#276), not a session
	// cookie; user.IsAdmin is then always false, and tokenHash is the
	// token's (a zip planned with it is taken with it only).
	apiToken bool
	// readOnly: the request carries an API token that may only read
	// (scope `read`). It may not write even through a method a read may
	// use: a HEAD on a complete upload never finishes it (#329).
	readOnly bool
	// dav is set for a request let in with an API token in Basic on the
	// drive's address (#279): what the webdav addon's loopback is bound to
	// (LoopbackFor).
	dav *davOrigin
	// confirmedAt is when the session's person last proved it is them
	// (sessions.confirmed_at, unix seconds; 0: never, and always for a
	// token): see confirmFresh (#329).
	confirmedAt int64
}

func currentSession(r *http.Request) *session {
	s, _ := r.Context().Value(sessionKey{}).(*session)
	return s
}

// loadSession attaches the logged-in user to the request when its cookie
// names a live session of an enabled user. Otherwise the request goes on
// anonymous. A request with an Authorization header is read as an API
// token's, and never falls back on the cookie (loadAPIToken, #276).
func (s *Server) loadSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requestAuthKind(r) != authNone {
			s.loadAPIToken(w, r, next)
			return
		}
		token, legacy := cookieValue(r, sessionCookie, s.secureCookies(r))
		if token == "" {
			next.ServeHTTP(w, r)
			return
		}
		hash := auth.HashSessionToken(token)
		// Taken before the session is read (#329, package inflight).
		ticket := s.gate.Ticket()
		defer ticket.Release()
		sess, err := s.q.GetSessionByTokenHash(r.Context(), store.GetSessionByTokenHashParams{
			TokenHash: hash, Now: s.now().Unix(),
		})
		if errors.Is(err, sql.ErrNoRows) {
			next.ServeHTTP(w, r)
			return
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		user, err := s.q.GetUserByID(r.Context(), sess.UserID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			s.internalError(w, r, err)
			return
		}
		if err != nil || user.Disabled {
			next.ServeHTTP(w, r)
			return
		}
		if user.MustChangePassword == 1 && user.Source == "local" && !passwordChangeReaches(r.Method, r.URL.Path) {
			writeError(w, http.StatusForbidden, "password_change_required",
				"Change the temporary password first.")
			return
		}
		if legacy {
			// The cookie under its old name, over https (#329): a session
			// opened before the upgrade is set again under the __Host-
			// name, the old one cleared; a later one goes on anonymous.
			if !adoptLegacySession(sess.CreatedAt, s.hostCookiesSince) {
				next.ServeHTTP(w, r)
				return
			}
			s.setSessionCookie(w, r, s.sessionCookieOf(r, token, sess))
		}
		ctx, leave := s.gate.Enter(r.Context(), ticket, user.ID, hash)
		defer leave()
		ctx = context.WithValue(ctx, sessionKey{}, &session{user: user, tokenHash: hash, deviceKey: sess.DeviceKey,
			confirmedAt: sess.ConfirmedAt.Int64})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// passwordChangeReaches reports whether a session that must change its
// temporary password (`orrby admin reset-password`) reaches the API route
// method path: its own view, the sign-out, the change and the password
// rules the change screen shows (already public) only; any other answers
// 403 password_change_required (owner's decision, 2026-11-26). Pure.
func passwordChangeReaches(method, path string) bool {
	switch strings.TrimPrefix(path, "/api/v1") {
	case "/auth/me", "/auth/password-rules":
		return method == http.MethodGet
	case "/auth/logout", "/account/password":
		return method == http.MethodPost
	}
	return false
}

func (s *Server) requireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if currentSession(r) == nil {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Log in to continue.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess := currentSession(r)
		if sess == nil {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Log in to continue.")
			return
		}
		// UseAdmin marks the request as let in by the role, which its
		// withdrawal ends (403), and refuses when it was withdrawn since
		// the session was read (#352).
		if !sess.user.IsAdmin || !inflight.UseAdmin(r.Context()) {
			writeError(w, http.StatusForbidden, "forbidden", "Only administrators can do this.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// startSession creates a session for user and sets its cookie. With remember,
// it lasts 30 days and the cookie persists; otherwise it lasts 24 hours and
// the cookie ends with the browser session. deviceKey is the known-login key
// of the client's device, "" if none.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, user store.User, remember bool, deviceKey string) error {
	// Its only caller, the setup's first account, has just typed its
	// password: the session is confirmed (#329).
	c, err := s.createSession(r.Context(), s.q, r, user, remember, deviceKey, s.now().Unix())
	if err != nil {
		return err
	}
	s.setSessionCookie(w, r, c)
	return nil
}

// createSession stores a new session of user with q and returns its cookie.
// confirmedAt (unix seconds) is when the person proved it is them by what
// they typed (#329, confirmFresh): a password or a code of this sign-in,
// the setup's first account, or a fresh sign-in at the provider
// (ssoSignInConfirmedAt). 0: the session opens unconfirmed, and its first
// sensitive action asks again (a silent sign-in at the provider proves
// nothing).
func (s *Server) createSession(ctx context.Context, q *store.Queries, r *http.Request, user store.User, remember bool,
	deviceKey string, confirmedAt int64,
) (*http.Cookie, error) {
	token, hash, err := auth.NewSessionToken()
	if err != nil {
		return nil, err
	}
	ttl := sessionTTL
	if remember {
		ttl = rememberSessionTTL
	}
	expires := s.now().Add(ttl)
	ua := r.UserAgent()
	if len(ua) > 256 {
		ua = ua[:256]
	}
	if _, err := q.CreateSession(ctx, store.CreateSessionParams{
		UserID: user.ID, TokenHash: hash, ExpiresAt: expires.Unix(), UserAgent: ua, Ip: s.clientIP(r),
		DeviceKey: deviceKey, ConfirmedAt: sql.NullInt64{Int64: confirmedAt, Valid: confirmedAt > 0},
	}); err != nil {
		return nil, err
	}
	c := s.newCookie(r, sessionCookie, "/", token) //nolint:gosec // Secure depends on the deployment, see secureCookies
	if remember {
		c.Expires = expires
		c.MaxAge = int(ttl.Seconds())
	}
	return c, nil
}

// rememberedSession reports whether row was opened with "remember me": its
// cookie then persists. A renewal keeps the expiry and the creation time
// (RenewSession), so the span between them tells; it is compared with the
// middle of the two lengths, which a few seconds between the two clocks
// that wrote them never cross.
func rememberedSession(row store.Session) bool {
	return time.Duration(row.ExpiresAt-row.CreatedAt)*time.Second > (sessionTTL+rememberSessionTTL)/2
}

// sessionCookieOf is the cookie of the live session row under token: with
// "remember me", it persists until the session's expiry, never later.
func (s *Server) sessionCookieOf(r *http.Request, token string, row store.Session) *http.Cookie {
	c := s.newCookie(r, sessionCookie, "/", token) //nolint:gosec // Secure depends on the deployment, see secureCookies
	if left := row.ExpiresAt - s.now().Unix(); rememberedSession(row) && left > 0 {
		c.Expires = time.Unix(row.ExpiresAt, 0)
		c.MaxAge = int(left)
	}
	return c
}

// setSessionCookie sets the session cookie c, and clears the one of the old
// name over https (#329).
func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, c *http.Cookie) {
	http.SetCookie(w, c)
	s.clearLegacy(w, r, sessionCookie, "/")
}

// clearSessionCookie clears the session cookie under both names (#329).
func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	s.clearCookie(w, r, sessionCookie, "/")
}

// sessionToken is the session token r carries ("" if none): see
// cookieValue.
func (s *Server) sessionToken(r *http.Request) string {
	token, _ := cookieValue(r, sessionCookie, s.secureCookies(r))
	return token
}

// renewSession gives the caller's session sess a new token in tx, with its
// expiry and "remember me" (#329): a password change, two-step sign-in
// turned on or off. A copy of the old cookie, often the reason of the
// change, stops working; the caller ends the other sessions in tx too. It
// returns the new cookie, or 401 when the session ended meanwhile.
//
// confirmedAt is when the person typed their password for this change (0:
// they did not); the copy keeps the later of it and the old session's
// confirmation (#329).
func (s *Server) renewSession(ctx context.Context, tx *sql.Tx, r *http.Request, sess *session, confirmedAt int64) (*http.Cookie, error) {
	token, hash, err := auth.NewSessionToken()
	if err != nil {
		return nil, err
	}
	row, err := s.gate.RenewSession(ctx, tx, sess.tokenHash, hash, s.now().Unix(), confirmedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &apiError{status: http.StatusUnauthorized, code: "unauthenticated", message: "This session has ended."}
	}
	if err != nil {
		return nil, err
	}
	return s.sessionCookieOf(r, token, row), nil
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Remember bool   `json:"remember"`
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	ip := limitIP(s.clientIP(r))
	userKey := limitKey(ip, req.Username)
	hits := []limitHit{{l: s.loginByUser, key: userKey}, {l: s.loginByIP, key: ip}}
	if ok, wait := hitAll(hits); !ok {
		writeRateLimited(w, wait)
		return
	}
	// The per-username limit comes last, and only once the cheap limits let
	// the attempt through, as it reads the database: a network or device the
	// user logged in from recently skips it (issue #86).
	network, err := s.networkLoginKey(r.Context(), s.q, ip, false)
	var user store.User
	exists := false
	if err == nil {
		user, err = s.q.GetUserByUsername(r.Context(), req.Username)
		exists = err == nil
		if errors.Is(err, sql.ErrNoRows) {
			user, err = store.User{}, nil
		}
	}
	// Read for an unknown user too (id 0 has no rows), so that the answer
	// takes as long whether the user exists or not.
	var known []auth.KnownLogin
	if err == nil {
		known, err = s.knownLogins(r.Context(), s.q, user.ID)
	}
	if err != nil {
		undoAll(hits)
		s.internalError(w, r, err)
		return
	}
	device := s.knownDevice(known, r, user.ID)
	exempt := auth.NameLimitExemption(known, network, device.key, s.now(), knownLoginMaxAge)
	var deviceKey string
	// place is what the code step of two-step sign-in counts this
	// sign-in's wrong codes under (codeLimitKey): "" for an unknown place.
	var place string
	switch exempt {
	case auth.NotExempt:
		hits = append(hits, limitHit{l: s.loginByName, key: limitKey("", req.Username)})
	case auth.ExemptDevice:
		// A device token works from any network: its attempts are counted
		// per (device, username) like a pair, so a stolen token gives no more
		// guesses than one address does.
		deviceKey = limitKey(device.key, req.Username)
		hits = append(hits, limitHit{l: s.loginByUser, key: deviceKey})
		place = device.key
	case auth.ExemptNetwork:
		place = network
	}
	if ok, wait := hitAll(hits[2:]); !ok {
		undoAll(hits[:2])
		if exempt == auth.NotExempt {
			writeNameRateLimited(w, wait)
		} else {
			writeRateLimited(w, wait)
		}
		return
	}

	// Successful logins are counted too, per address and per username, so
	// that a right password (any account's) cannot keep the hash busy. The
	// slot is taken before the hash and given back if the login fails, as
	// failures are counted above. Like the failures, the per-username count
	// of a known place (device or network) is its own: someone who knows the
	// password and signs in over and over from elsewhere (with two-step
	// sign-in, the password step alone) cannot lock the person out of their
	// known places.
	okNameKey := limitKey("", req.Username)
	if place != "" {
		okNameKey = limitKey(place, req.Username)
	}
	okHits := []limitHit{{l: s.loginOKByIP, key: ip}, {l: s.loginOKByName, key: okNameKey}}
	if ok, wait := hitAll(okHits); !ok {
		undoAll(hits)
		writeRateLimited(w, wait)
		return
	}

	// #303: the check follows the account's source (directory.LoginRoute).
	var ok bool
	// dirAccount: an account the directory brought; unavailable: the
	// directory did not answer this sign-in (directory.RefusalFor).
	v := s.passwordVerifier()
	dirAccount := exists && directory.HasDirectoryPassword(directory.AccountOf(user))
	unavailable := false
	switch directory.LoginRoute(exists, user.Source, user.DirectoryKind, v != nil) {
	case directory.RouteDirectory:
		var out directory.Outcome
		user, out, err = s.checkDirectoryPassword(r, v, user, exists, req)
		exists = exists || out == directory.OutcomeOK
		if err == nil && out != directory.OutcomeBusy {
			s.dirDown.Store(out == directory.OutcomeUnavailable)
		}
		switch out {
		case directory.OutcomeBusy:
			// No password was checked: the attempt does not count.
			undoAll(hits)
			undoAll(okHits)
			writeBusy(w)
			return
		case directory.OutcomeUnavailable:
			unavailable = true
		case directory.OutcomeOK:
			ok = err == nil
		}
	case directory.RouteNoPassword:
		// No password here: a dummy hash, then "wrong name or password".
		_, err = s.checkCredentials(r, user, false, req.Password)
	default:
		ok, err = s.checkCredentials(r, user, exists, req.Password)
	}
	if errors.Is(err, auth.ErrBusy) {
		// No password was checked: the attempt does not count.
		undoAll(hits)
		undoAll(okHits)
		writeBusy(w)
		return
	}
	if err != nil {
		undoAll(okHits)
		s.internalError(w, r, err)
		return
	}
	if !ok {
		refusal := directory.RefusalFor(dirAccount, unavailable, s.directoryDown(v))
		if refusal == directory.RefuseUnavailableFree {
			// No password was checked for a directory account: not counted,
			// so Orrby never locks it out while the directory is down.
			undoAll(hits)
			undoAll(okHits)
			writeDirectoryUnavailable(w)
			return
		}
		undoAll(okHits)
		if err := s.auditLoginFailed(r, user, exists); err != nil { // #277
			s.internalError(w, r, err)
			return
		}
		if refusal == directory.RefuseUnavailable {
			// The same answer as an unknown name's while the directory is
			// down, and counted: a local name tells nothing, for free.
			writeDirectoryUnavailable(w)
			return
		}
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "Wrong username or password.")
		return
	}
	// #325: only once the password is right, the SSO addon's option may
	// refuse it (directory.SSORequired). Not a wrong password: the failures
	// are given back. The refusal keeps its place among the successes
	// (loginOKByName and the like): the hash ran, as for any right password,
	// and giving the places back would let argon2 run without a limit.
	// Neither the SSO sign-in (it uses none of these limiters) nor the known
	// places (their own key) suffer from it. No session, no code step; asked
	// again when the session opens (checkSSOStillAllows).
	refuse, err := s.ssoRequired(r.Context(), s.q, user)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if refuse {
		undoAll(hits)
		s.writeSSORequired(w, r, user)
		return
	}
	// A success does not count, and clears the failures of this (IP,
	// username). If the table was full and the attempts were counted in the
	// sketch, only this attempt is given back there.
	undoAll(hits)
	s.loginByUser.Reset(userKey)
	if deviceKey != "" {
		s.loginByUser.Reset(deviceKey)
	}
	// An older password outside the rule is flagged, never refused (#275).
	if user.Source == directory.SourceLocal { // a directory's password is the directory's to judge
		user = s.notePasswordRule(r.Context(), user, req.Password)
	}

	// With two-step sign-in, the right password gives a token for the
	// code step, not a session; the place is recorded once the code is
	// right (loginCode), so a password alone never makes a place known.
	on, err := hasTwoFactor(r.Context(), s.q, user.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if on {
		s.startChallenge(w, r, user, req.Remember, place)
		return
	}
	// Read again in the transaction that opens the session: two-step
	// sign-in turned on meanwhile (/2fa/enable ends the other sessions in
	// its own transaction) asks for the code instead.
	err = s.finishLogin(w, r, user, signInProof{hash: &user.PasswordHash}, known, ip, device, req.Remember, func(ctx context.Context, q *store.Queries) error {
		if err := s.checkSSOStillAllows(ctx, q, user); err != nil {
			return err
		}
		on, err := hasTwoFactor(ctx, q, user.ID)
		if err == nil && on {
			return errTwoFactorOn
		}
		return err
	})
	switch {
	case errors.Is(err, errTwoFactorOn):
		s.startChallenge(w, r, user, req.Remember, place)
	case errors.Is(err, errAccountChanged):
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "Wrong username or password.")
	case errors.Is(err, errSSORequiredNow):
		s.writeSSORequired(w, r, user)
	case err != nil:
		s.internalError(w, r, err)
	}
}

// errSSORequiredNow stops a sign-in whose account the SSO addon's option
// refused meanwhile (#325).
var errSSORequiredNow = errors.New("the account signs in through single sign-on")

// checkSSOStillAllows asks ssoRequired again, in the transaction that opens
// the session: the option turned on, or an identity linked, between the
// first check and the session (and, for the code step, in the minutes the
// token lives) must not let a session open. It returns errSSORequiredNow
// when the password is refused.
func (s *Server) checkSSOStillAllows(ctx context.Context, q *store.Queries, user store.User) error {
	refuse, err := s.ssoRequired(ctx, q, user)
	if err != nil {
		return err
	}
	if refuse {
		return errSSORequiredNow
	}
	return nil
}

// writeSSORequired answers a refusal of the SSO addon's option (403
// sso_required), journaled as a failed sign-in with that reason.
func (s *Server) writeSSORequired(w http.ResponseWriter, r *http.Request, user store.User) {
	s.logger.InfoContext(r.Context(), "sign-in refused: the account signs in through single sign-on",
		"user", user.ID)
	if err := s.auditAlone(r, loginFailedEvent(user, true, directory.SSORequiredCode)); err != nil { // #277
		s.internalError(w, r, err)
		return
	}
	writeError(w, http.StatusForbidden, directory.SSORequiredCode, "This account signs in through single sign-on.")
}

// errTwoFactorOn stops a one-step sign-in of an account whose two-step
// sign-in was turned on meanwhile.
var errTwoFactorOn = errors.New("two-step sign-in turned on meanwhile")

// finishLogin opens the session of a sign-in that proved everything it
// had to and answers the user. One transaction (BEGIN IMMEDIATE, so no
// other write comes between) runs before, which checks what must still
// hold, then records the place and the last login and stores the session.
// An error, from before or from the database, is returned with nothing
// written or answered.
func (s *Server) finishLogin(w http.ResponseWriter, r *http.Request, user store.User, proof signInProof, known []auth.KnownLogin,
	ip string, device deviceToken, remember bool, before func(ctx context.Context, q *store.Queries) error,
) error {
	// Every caller typed a password or a code for this sign-in: confirmed.
	cookie, device, err := s.openSession(r, user, proof, known, ip, device, remember, s.now().Unix(), before)
	if err != nil {
		return err
	}
	ctx := r.Context()
	user.LastLoginAt = sql.NullInt64{Int64: s.now().Unix(), Valid: true}
	s.setSessionCookie(w, r, cookie)
	s.setDeviceCookie(w, r, user.ID, device.token)
	resp, err := s.userResponse(ctx, user)
	if err != nil {
		s.internalError(w, r, err)
		return nil
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// openSession is finishLogin without the answer: the transaction that runs
// before, records the place and the last login and stores the session. It
// returns the session's cookie and the place's device token. The SSO
// callback (directory.go) answers with a redirect instead. confirmedAt is
// createSession's.
func (s *Server) openSession(r *http.Request, user store.User, proof signInProof, known []auth.KnownLogin,
	ip string, device deviceToken, remember bool, confirmedAt int64, before func(ctx context.Context, q *store.Queries) error,
) (*http.Cookie, deviceToken, error) {
	ctx := r.Context()
	now := s.now().Unix()
	var cookie *http.Cookie
	err := s.withSQLTx(ctx, func(tx *sql.Tx, q *store.Queries) error {
		if err := proof.stillHolds(ctx, q, user.ID); err != nil {
			return err
		}
		if err := before(ctx, q); err != nil {
			return err
		}
		var err error
		if device, _, err = s.recordPlace(ctx, q, user.ID, known, ip, device, loginTouchAfter); err != nil {
			return err
		}
		if err := q.SetUserLastLogin(ctx, store.SetUserLastLoginParams{
			LastLoginAt: sql.NullInt64{Int64: now, Valid: true}, ID: user.ID,
		}); err != nil {
			return err
		}
		// The new session replaces the one this browser had, if any, so a
		// login never leaves an earlier session behind (session fixation).
		if token := s.sessionToken(r); token != "" {
			if err := s.gate.EndSessions(ctx, tx, inflight.Scope{Session: auth.HashSessionToken(token)}); err != nil {
				return err
			}
		}
		cookie, err = s.createSession(ctx, q, r, user, remember, device.key, confirmedAt)
		if err != nil {
			return err
		}
		return s.audit(ctx, q, r, audit.Event{Action: audit.AuthLogin, Actor: actorOf(user)}) // #277
	})
	return cookie, device, err
}

// errAccountChanged stops a sign-in whose account changed since it proved
// itself (#329): its password (the hash it was checked against is no
// longer in place), its single sign-on identity unlinked, or the account
// disabled or deleted.
var errAccountChanged = errors.New("the account changed during the sign-in")

// signInProof is what a sign-in proved, read again by openSession in the
// transaction that opens the session (#329): a password checked against
// hash (an account without a local password: a null hash), or a single
// sign-on identity (issuer, subject).
type signInProof struct {
	hash            *sql.NullString
	issuer, subject string
}

// stillHolds returns errAccountChanged unless account userID is still
// enabled and proof still names it. A proof of nothing is refused.
func (p signInProof) stillHolds(ctx context.Context, q *store.Queries, userID int64) error {
	u, err := q.GetUserByID(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return errAccountChanged
	}
	if err != nil {
		return err
	}
	if u.Disabled {
		return errAccountChanged
	}
	switch {
	case p.hash != nil:
		if *p.hash != u.PasswordHash {
			return errAccountChanged
		}
	case p.issuer != "":
		linked, err := q.GetUserByIdentity(ctx, store.GetUserByIdentityParams{Issuer: p.issuer, Subject: p.subject})
		if errors.Is(err, sql.ErrNoRows) || (err == nil && linked.ID != userID) {
			return errAccountChanged
		}
		return err
	default:
		return errors.New("a sign-in proved nothing")
	}
	return nil
}

// checkCredentials reports whether password belongs to user, the caller's
// lookup of the username (exists says whether it found one), and user is
// enabled with a password. It always verifies one hash (a dummy one for
// unknown users and users without a password), so the answer takes the same
// time whether the user exists or not. It returns auth.ErrBusy when the hash
// could not run.
func (s *Server) checkCredentials(r *http.Request, user store.User, exists bool, password string) (bool, error) {
	known := exists && user.PasswordHash.Valid
	hash := s.dummyHash
	if known {
		hash = user.PasswordHash.String
	}
	match, err := s.verifyPassword(r.Context(), password, hash)
	if errors.Is(err, auth.ErrBusy) {
		return false, err
	}
	if err != nil {
		s.logger.ErrorContext(r.Context(), "unreadable password hash", "user_id", user.ID, "error", err.Error())
		match = false
	}
	return known && match && !user.Disabled, nil
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if token := s.sessionToken(r); token != "" {
		// The session's person signs out: logged with the deletion (#277).
		err := s.withSQLTx(r.Context(), func(tx *sql.Tx, q *store.Queries) error {
			// Its requests still in flight end with it (#329).
			if err := s.gate.EndSessions(r.Context(), tx, inflight.Scope{Session: auth.HashSessionToken(token)}); err != nil {
				return err
			}
			if sess := sessionOf(r.Context()); sess != nil && !sess.apiToken {
				return s.audit(r.Context(), q, r, audit.Event{Action: audit.AuthLogout, Target: userTarget(sess.user)})
			}
			return nil
		})
		if err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	s.clearSessionCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

// me returns the logged-in user and the added addons, and refreshes the
// place of the session (refreshPlace): the web app calls it each time it
// opens.
func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	if err := s.refreshPlace(w, r, sess); err != nil {
		s.internalError(w, r, err)
		return
	}
	resp, err := s.userResponse(r.Context(), sess.user)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	addons, err := s.addedAddons(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	how, err := s.confirmHowOf(r.Context(), s.q, sess.user)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	canExport, err := s.personalExportOn(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	upd, err := s.meUpdate(r.Context(), sess.user.IsAdmin)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	user := resp["user"]
	writeJSON(w, http.StatusOK, meJSON{User: user, Addons: addons, CanExport: canExport,
		CanCreateLinks: user.LinkPermission != nil && user.LinkPermission.Effective,
		Confirm:        confirmStateOf(how, sess.confirmedAt, s.now()),
		Update:         upd, BaseURL: s.baseURL()})
}
