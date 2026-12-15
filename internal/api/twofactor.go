package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"rsc.io/qr"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/directory"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/secrets"
)

// Two-step sign-in (issue #203). An account turns it on from its own page
// (POST /auth/2fa/setup with the password, then /auth/2fa/enable with a first
// code); from then on, a right password at POST /auth/login answers a
// one-use token instead of a session, and POST /auth/login/2fa trades it,
// with a TOTP code or a recovery code, for the session.
//
// Rate limits of the code step, on top of the token's own limit
// (challengeMaxAttempts): wrong codes are counted per client address
// (twoFactorByIP), and per account and place (twoFactorByKey over 15
// minutes, twoFactorByKeyDay over a day). The place is the one the password
// step found (auth.NameLimitExemption): a device or network the person
// completed a sign-in from in the last 60 days counts on its own, any other
// place shares the account's budget. Someone who knows the password can thus
// block the code step from unknown places for a day, never from the
// person's known ones; with 20 guesses a day against 3 valid codes in a
// million, guessing stays hopeless.
const (
	twoFactorMaxPerIP     = 50
	twoFactorMaxPerKey    = 5
	twoFactorMaxPerKeyDay = 20
	twoFactorWindow       = 15 * time.Minute
	twoFactorDayWindow    = 24 * time.Hour
	// reauthMaxPerSession bounds the wrong passwords of the account routes
	// that ask for the password again (setting up two-step sign-in, turning
	// it off, new recovery codes, one's own password; never the sign-in
	// itself, whose limits are above) per session over 15 minutes;
	// a session that has used them is closed, so a stolen session gets 5
	// guesses and never blocks the owner's other sessions (owner's
	// decision, 2026-11-25). reauthMaxPerUser is a wide cap per account
	// over an hour, against a swarm of sessions.
	reauthMaxPerSession = 5
	reauthMaxPerUser    = 50
	reauthUserWindow    = time.Hour
	// challengeTTL is how long the token of the code step lasts, and
	// challengeMaxAttempts how many wrong codes it takes before it is
	// dropped (the password is then asked again).
	challengeTTL         = 5 * time.Minute
	challengeMaxAttempts = 5
	// maxChallenges bounds the tokens in memory. One is made only after a
	// right password, which the successful-login limits bound already.
	maxChallenges = 10_000
	// totpIssuer names the account in the authenticator app.
	totpIssuer = "Orrby"
)

// Errors of ResetTwoFactor.
var (
	ErrUserNotFound   = errors.New("no such user")
	ErrTwoFactorOff   = errors.New("two-step sign-in is not on for this user")
	errChallengesFull = errors.New("too many sign-ins waiting for a code")
)

// userVaultPrefix starts the vault names of a user's secrets. totpSecretName
// is their TOTP secret, totpPendingName the one being set up (until its
// first code); each under its own prefix, which the vault deletes by.
func userVaultPrefix(userID int64) string { return "user." + strconv.FormatInt(userID, 10) + "." }
func totpPrefix(userID int64) string      { return userVaultPrefix(userID) + "totp." }
func totpSetupPrefix(userID int64) string { return userVaultPrefix(userID) + "totp-setup." }
func totpSecretName(userID int64) string  { return totpPrefix(userID) + "key" }
func totpPendingName(userID int64) string { return totpSetupPrefix(userID) + "key" }

// totpSetupStampName keeps setupStamp of the setup in progress (#329).
func totpSetupStampName(userID int64) string { return totpSetupPrefix(userID) + "at" }

// challenge is a sign-in waiting for its code.
type challenge struct {
	userID   int64
	remember bool
	// codeKey is the key of the per-account code limits (see above).
	codeKey  string
	expires  time.Time
	attempts int
	// viaSSO: the token was made by the SSO callback, after a sign-in at
	// the provider and without a password. The option "linked accounts no
	// longer sign in with a password" (#325) never refuses it: it is about
	// passwords, and this sign-in is the single sign-on itself.
	viaSSO bool
	// passwordHash is the hash the password was checked against, and
	// ssoIssuer, ssoSubject the identity of a token of the SSO callback:
	// the code step opens a session only while they still hold (#329).
	passwordHash          sql.NullString
	ssoIssuer, ssoSubject string
}

// challenges holds the tokens of the code step, by token hash. They live in
// memory only: a restart asks for the password again.
type challenges struct {
	mu sync.Mutex
	m  map[string]*challenge
}

func (c *challenges) add(now time.Time, ch *challenge) (string, error) {
	token, hash, err := auth.NewSessionToken()
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = make(map[string]*challenge)
	}
	if len(c.m) >= maxChallenges {
		c.dropExpired(now)
		if len(c.m) >= maxChallenges {
			return "", errChallengesFull
		}
	}
	ch.expires = now.Add(challengeTTL)
	c.m[string(hash)] = ch
	return token, nil
}

// get returns a copy of the live challenge of token.
func (c *challenges) get(now time.Time, token string) (challenge, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.m[string(auth.HashSessionToken(token))]
	if !ok || !now.Before(ch.expires) {
		return challenge{}, false
	}
	return *ch, true
}

// fail counts a wrong code; the token is dropped at challengeMaxAttempts.
// It returns the attempts left.
func (c *challenges) fail(token string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	h := string(auth.HashSessionToken(token))
	ch, ok := c.m[h]
	if !ok {
		return 0
	}
	ch.attempts++
	left := challengeMaxAttempts - ch.attempts
	if left <= 0 {
		delete(c.m, h)
		return 0
	}
	return left
}

// take drops token and reports whether it was there: only one request can
// trade a token for a session.
func (c *challenges) take(token string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	h := string(auth.HashSessionToken(token))
	_, ok := c.m[h]
	delete(c.m, h)
	return ok
}

// dropUser drops every token of a user (two-step sign-in turned on or off).
func (c *challenges) dropUser(userID int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for h, ch := range c.m {
		if ch.userID == userID {
			delete(c.m, h)
		}
	}
}

func (c *challenges) dropExpired(now time.Time) {
	for h, ch := range c.m {
		if !now.Before(ch.expires) {
			delete(c.m, h)
		}
	}
}

// codeLimitKey is the key of the per-account code limits for a sign-in from
// place ("" for an unknown place).
func codeLimitKey(userID int64, place string) string {
	return strconv.FormatInt(userID, 10) + "\x00" + place
}

// startChallenge answers a right password of an account with two-step
// sign-in: a token for the code step, no session.
func (s *Server) startChallenge(w http.ResponseWriter, r *http.Request, user store.User, remember bool, place string) {
	token, err := s.challenges.add(s.now(), &challenge{
		userID: user.ID, remember: remember, codeKey: codeLimitKey(user.ID, place),
		passwordHash: user.PasswordHash,
	})
	if errors.Is(err, errChallengesFull) {
		writeBusy(w)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"twoFactor": map[string]any{
		"token": token, "expiresIn": int(challengeTTL / time.Second),
	}})
}

// hasTwoFactor reports whether userID has two-step sign-in on.
func hasTwoFactor(ctx context.Context, q *store.Queries, userID int64) (bool, error) {
	_, err := q.GetUserTOTP(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// factorOf reads what auth.CheckSecondFactor needs of userID, and the ids
// of its unused recovery codes in the same order. A secret the vault cannot
// give (locked, or lost by a reset) leaves Secret nil: recovery codes still
// work.
func (s *Server) factorOf(ctx context.Context, userID int64) (auth.Factor, []int64, error) {
	row, err := s.q.GetUserTOTP(ctx, userID)
	if err != nil {
		return auth.Factor{}, nil, err
	}
	f := auth.Factor{UserID: userID, LastStep: row.LastStep}
	if s.secrets != nil {
		v, err := s.secrets.Get(ctx, totpSecretName(userID))
		switch {
		case err == nil:
			if f.Secret, err = auth.DecodeTOTPSecret(v.Reveal()); err != nil {
				s.logger.ErrorContext(ctx, "unreadable TOTP secret", "user_id", userID)
				f.Secret = nil
			}
		case errors.Is(err, secrets.ErrNotFound), errors.Is(err, secrets.ErrLocked), errors.Is(err, secrets.ErrCorrupt):
			s.logger.WarnContext(ctx, "TOTP secret unavailable: only recovery codes work", "user_id", userID, "error", err.Error())
		default:
			return auth.Factor{}, nil, err
		}
	}
	codes, err := s.q.ListUnusedRecoveryCodes(ctx, userID)
	if err != nil {
		return auth.Factor{}, nil, err
	}
	ids := make([]int64, len(codes))
	for i, c := range codes {
		f.Recovery = append(f.Recovery, c.CodeHash)
		ids[i] = c.ID
	}
	return f, ids, nil
}

// errFactorUsed: the step or the recovery code that matched was used
// meanwhile.
var errFactorUsed = errors.New("code used meanwhile")

// factorMatch is a code that matched userID's second factor, not yet
// recorded (record).
type factorMatch struct {
	userID int64
	res    auth.FactorResult
	ids    []int64
}

// checkFactor checks typed against userID's second factor.
func (s *Server) checkFactor(ctx context.Context, userID int64, typed string) (factorMatch, error) {
	f, ids, err := s.factorOf(ctx, userID)
	if err != nil {
		return factorMatch{}, err
	}
	return factorMatch{userID: userID, res: auth.CheckSecondFactor(f, typed, s.now()), ids: ids}, nil
}

// record records a match with q so that it never works again; it returns
// errFactorUsed when the step or the code was used meanwhile.
func (s *Server) record(ctx context.Context, q *store.Queries, m factorMatch) error {
	var n int64
	var err error
	switch m.res.Kind {
	case auth.FactorTOTP:
		n, err = q.UseTOTPStep(ctx, store.UseTOTPStepParams{Step: m.res.Step, UserID: m.userID})
	case auth.FactorRecovery:
		n, err = q.UseRecoveryCode(ctx, store.UseRecoveryCodeParams{
			Now: sql.NullInt64{Int64: s.now().Unix(), Valid: true}, ID: m.ids[m.res.Index], UserID: m.userID,
		})
		if err == nil && n == 1 {
			s.logger.InfoContext(ctx, "recovery code used", "user_id", m.userID)
		}
	default:
		return fmt.Errorf("record a %v factor", m.res.Kind)
	}
	if err == nil && n == 0 {
		err = errFactorUsed
	}
	return err
}

// useFactor checks typed against userID's second factor and records a match
// so that it never works again. It returns the outcome (FactorWrong when the
// step or the code was used meanwhile).
func (s *Server) useFactor(ctx context.Context, userID int64, typed string) (auth.FactorKind, error) {
	m, err := s.checkFactor(ctx, userID, typed)
	if err != nil {
		return auth.FactorWrong, err
	}
	if m.res.Kind != auth.FactorTOTP && m.res.Kind != auth.FactorRecovery {
		return m.res.Kind, nil
	}
	switch err := s.record(ctx, s.q, m); {
	case errors.Is(err, errFactorUsed):
		return auth.FactorWrong, nil
	case err != nil:
		return auth.FactorWrong, err
	}
	return m.res.Kind, nil
}

// codeHits are the limits of one code attempt.
func (s *Server) codeHits(ip, key string) []limitHit {
	return []limitHit{
		{l: s.twoFactorByIP, key: ip},
		{l: s.twoFactorByKey, key: key},
		{l: s.twoFactorByKeyDay, key: key},
	}
}

func writeInvalidCode(w http.ResponseWriter, left *int) {
	detail := errorDetail{Code: "invalid_code", Message: "This code is not valid. Check it and try again."}
	if left != nil {
		detail.AttemptsLeft = left
	}
	writeErrorBody(w, http.StatusForbidden, detail)
}

func writeFactorUnavailable(w http.ResponseWriter) {
	writeError(w, http.StatusServiceUnavailable, "code_unavailable",
		"Codes from the app cannot be checked right now (the secrets vault is locked or was reset): use a recovery code.")
}

type loginCodeRequest struct {
	Token string `json:"token"`
	Code  string `json:"code"`
}

// loginCode is the code step of a sign-in: the token of a right password
// and a code, for the session.
func (s *Server) loginCode(w http.ResponseWriter, r *http.Request) {
	var req loginCodeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ch, ok := s.challenges.get(s.now(), req.Token)
	if !ok {
		writeError(w, http.StatusUnauthorized, "challenge_expired", "This sign-in has expired: enter your password again.")
		return
	}
	ip := limitIP(s.clientIP(r))
	hits := s.codeHits(ip, ch.codeKey)
	if ok, wait := hitAll(hits); !ok {
		writeRateLimited(w, wait)
		return
	}
	user, err := s.q.GetUserByID(r.Context(), ch.userID)
	if err == nil && user.Disabled {
		err = sql.ErrNoRows
	}
	var on bool
	if err == nil {
		on, err = hasTwoFactor(r.Context(), s.q, user.ID)
	}
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !on) {
		// The account was disabled, deleted or had its two-step sign-in
		// removed meanwhile: the password is asked again.
		undoAll(hits)
		s.challenges.take(req.Token)
		writeError(w, http.StatusUnauthorized, "challenge_expired", "This sign-in has expired: enter your password again.")
		return
	}
	if err != nil {
		undoAll(hits)
		s.internalError(w, r, err)
		return
	}
	// The match is recorded in the transaction that opens the session
	// (finishLogin), so a used step and a new session go together.
	m, err := s.checkFactor(r.Context(), user.ID, req.Code)
	if err != nil {
		undoAll(hits)
		s.internalError(w, r, err)
		return
	}
	switch m.res.Kind {
	case auth.FactorUnavailable:
		undoAll(hits)
		writeFactorUnavailable(w)
		return
	case auth.FactorTOTP, auth.FactorRecovery:
	default:
		left := s.challenges.fail(req.Token)
		if err := s.auditAlone(r, loginFailedEvent(user, true, "wrong_code")); err != nil { // #277
			s.internalError(w, r, err)
			return
		}
		writeInvalidCode(w, &left)
		return
	}
	// A right code does not count. Only one request trades the token.
	undoAll(hits)
	if !s.challenges.take(req.Token) {
		writeError(w, http.StatusUnauthorized, "challenge_expired", "This sign-in has expired: enter your password again.")
		return
	}
	known, err := s.knownLogins(r.Context(), s.q, user.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	proof := signInProof{hash: &ch.passwordHash}
	if ch.viaSSO {
		proof = signInProof{issuer: ch.ssoIssuer, subject: ch.ssoSubject}
	}
	err = s.finishLogin(w, r, user, proof, known, ip, s.knownDevice(known, r, user.ID), ch.remember,
		func(ctx context.Context, q *store.Queries) error {
			// The option may have been turned on since the password was
			// checked (the token lives challengeTTL): no session then. A
			// token of the SSO callback had no password step: never refused.
			if !ch.viaSSO {
				if err := s.checkSSOStillAllows(ctx, q, user); err != nil {
					return err
				}
			}
			return s.record(ctx, q, m)
		})
	switch {
	case errors.Is(err, errSSORequiredNow):
		s.writeSSORequired(w, r, user)
	case errors.Is(err, errAccountChanged):
		// The password changed, or the account was disabled, since the
		// password step: it is asked again (#329).
		writeError(w, http.StatusUnauthorized, "challenge_expired", "This sign-in has expired: enter your password again.")
	case errors.Is(err, errFactorUsed):
		// The code was used meanwhile (by another request): the token is
		// gone, the password is asked again.
		writeError(w, http.StatusUnauthorized, "challenge_expired", "This sign-in has expired: enter your password again.")
	case err != nil:
		s.internalError(w, r, err)
	}
}

// twoFactorStatus answers GET /auth/2fa.
func (s *Server) twoFactorStatus(w http.ResponseWriter, r *http.Request) {
	user := currentSession(r).user
	row, err := s.q.GetUserTOTP(r.Context(), user.ID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "available": user.Source == "local"})
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	left, err := s.q.CountUnusedRecoveryCodes(r.Context(), user.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": true, "available": true, "enabledAt": isoTime(row.EnabledAt), "recoveryCodesLeft": left,
	})
}

// reauth checks the password of the signed-in account, for the account's
// routes that ask for it again. It answers the request and returns false
// when the password is wrong, missing or cannot be checked. Wrong passwords
// are counted per session (reauthBySession) and per account
// (reauthByUser, a wide cap); right ones are not. The wrong password that
// uses the session's last try closes the session (401 unauthenticated): its
// holder signs in again, and a stolen session cannot lock the owner out.
func (s *Server) reauth(w http.ResponseWriter, r *http.Request, password string) bool {
	sess := currentSession(r)
	user := sess.user
	sessionKey := hex.EncodeToString(sess.tokenHash)
	bySession := []limitHit{{l: s.reauthBySession, key: sessionKey}}
	if ok, _ := hitAll(bySession); !ok {
		s.closeReauthSession(w, r, sess)
		return false
	}
	byUser := []limitHit{{l: s.reauthByUser, key: strconv.FormatInt(user.ID, 10)}}
	if ok, wait := hitAll(byUser); !ok {
		undoAll(bySession)
		writeRateLimited(w, wait)
		return false
	}
	hits := []limitHit{bySession[0], byUser[0]}
	match := false
	switch {
	case directory.HasDirectoryPassword(directory.AccountOf(user)):
		// An LDAP account's password is its directory's (#303): the
		// link of an SSO identity asks it (owner's decision, 2026-11-27).
		switch s.directoryReauth(r.Context(), user, password) {
		case directory.OutcomeOK:
			match = true
		case directory.OutcomeBusy:
			undoAll(hits)
			writeBusy(w)
			return false
		case directory.OutcomeUnavailable:
			undoAll(hits)
			writeDirectoryUnavailable(w)
			return false
		}
	case user.PasswordHash.Valid && password != "":
		var err error
		match, err = s.verifyPassword(r.Context(), password, user.PasswordHash.String)
		if errors.Is(err, auth.ErrBusy) {
			undoAll(hits)
			writeBusy(w)
			return false
		}
		if err != nil {
			s.logger.ErrorContext(r.Context(), "unreadable password hash", "user_id", user.ID, "error", err.Error())
			match = false
		}
	}
	if match {
		undoAll(hits)
		return true
	}
	// Would one more try be refused? Then this one was the last: close now,
	// rather than leave the session open until it tries again.
	if probe, ok, _ := s.reauthBySession.Take(sessionKey); ok {
		probe.Undo()
	} else {
		s.closeReauthSession(w, r, sess)
		return false
	}
	writeError(w, http.StatusForbidden, "wrong_password", "This password is not right.")
	return false
}

// directoryReauth checks the password of the directory account user with
// its directory, as the sign-in does (checkDirectoryPassword): never an
// empty one, and the answer must name this very account
// (directory.Verified). No directory added: unavailable.
func (s *Server) directoryReauth(ctx context.Context, user store.User, password string) directory.Outcome {
	v := s.passwordVerifier()
	if v == nil {
		return directory.OutcomeUnavailable
	}
	if strings.TrimSpace(password) == "" {
		return directory.OutcomeWrong
	}
	res, err := v.VerifyPassword(ctx, addon.VerifyRequest{Username: user.Username, Password: addon.NewSecret(password)})
	if err != nil && !errors.Is(err, addon.ErrDirectoryUnavailable) {
		s.logger.WarnContext(ctx, "directory password check failed", "error", err.Error())
	}
	out := directory.VerifyOutcome(res, err)
	if out == directory.OutcomeOK {
		a := directory.AccountOf(user)
		if !directory.Verified(res, &a) {
			return directory.OutcomeWrong
		}
	}
	return out
}

// closeReauthSession ends a session that has used its tries of reauth.
func (s *Server) closeReauthSession(w http.ResponseWriter, r *http.Request, sess *session) {
	if err := s.withSQLTx(r.Context(), func(tx *sql.Tx, _ *store.Queries) error {
		return s.gate.EndSessions(r.Context(), tx, inflight.Scope{UserID: sess.user.ID, Session: sess.tokenHash})
	}); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.logger.WarnContext(r.Context(), "session closed after too many wrong passwords", "user_id", sess.user.ID)
	s.clearSessionCookie(w, r)
	writeError(w, http.StatusUnauthorized, "unauthenticated", "Too many wrong passwords: this session is closed, sign in again.")
}

// vaultReady answers 503 when the vault cannot store a secret.
func (s *Server) vaultReady(w http.ResponseWriter) bool {
	if s.secrets == nil || s.secrets.Locked() {
		writeError(w, http.StatusServiceUnavailable, "vault_locked",
			"The secrets vault is locked: an administrator must unlock it (Administration > Storage) first.")
		return false
	}
	return true
}

type passwordRequest struct {
	Password string `json:"password"`
}

// twoFactorSetup answers POST /auth/2fa/setup: a new secret, kept aside
// until its first code (twoFactorEnable). It is shown this once.
func (s *Server) twoFactorSetup(w http.ResponseWriter, r *http.Request) {
	var req passwordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	user := currentSession(r).user
	if user.Source != "local" {
		writeError(w, http.StatusConflict, "not_local", "Directory accounts sign in through their directory.")
		return
	}
	on, err := hasTwoFactor(r.Context(), s.q, user.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if on {
		writeError(w, http.StatusConflict, "already_enabled", "Two-step sign-in is already on.")
		return
	}
	if !s.vaultReady(w) || !s.reauth(w, r, req.Password) {
		return
	}
	_, secret, err := auth.NewTOTPSecret()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := s.secrets.Put(r.Context(), totpPendingName(user.ID), secrets.NewValue(secret)); err != nil {
		s.internalError(w, r, err)
		return
	}
	// The password was typed now, in this session: the activation may
	// confirm the session it renews, within confirmWindow (#329).
	if err := s.secrets.Put(r.Context(), totpSetupStampName(user.ID),
		secrets.NewValue(setupStamp(s.now(), currentSession(r).tokenHash))); err != nil {
		s.internalError(w, r, err)
		return
	}
	uri := auth.TOTPURI(totpIssuer, user.Username, secret)
	img, err := qrDataURI(uri)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"secret": secret, "uri": uri, "qr": img})
}

type codeRequest struct {
	Code string `json:"code"`
}

// twoFactorEnable answers POST /auth/2fa/enable: the first code of the
// secret being set up turns two-step sign-in on, gives the recovery codes
// (shown this once), ends the account's other sessions and renews the
// caller's (a new cookie, same expiry: #329).
func (s *Server) twoFactorEnable(w http.ResponseWriter, r *http.Request) {
	var req codeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	sess := currentSession(r)
	user := sess.user
	if !s.vaultReady(w) {
		return
	}
	pending, err := s.secrets.Get(r.Context(), totpPendingName(user.ID))
	if errors.Is(err, secrets.ErrNotFound) {
		writeError(w, http.StatusConflict, "no_setup", "Start the setup again.")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	secret, err := auth.DecodeTOTPSecret(pending.Reveal())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// When and in which session the setup's password was typed (#329); none
	// for a setup made before it was kept.
	stamp, err := s.secrets.Get(r.Context(), totpSetupStampName(user.ID))
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		s.internalError(w, r, err)
		return
	}
	hits := s.codeHits(limitIP(s.clientIP(r)), codeLimitKey(user.ID, "account"))
	if ok, wait := hitAll(hits); !ok {
		writeRateLimited(w, wait)
		return
	}
	res := auth.CheckSecondFactor(auth.Factor{UserID: user.ID, Secret: secret}, req.Code, s.now())
	if res.Kind != auth.FactorTOTP {
		writeInvalidCode(w, nil)
		return
	}
	undoAll(hits)
	codes, err := auth.NewRecoveryCodes()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var renewed *http.Cookie
	err = s.withSQLTx(r.Context(), func(tx *sql.Tx, q *store.Queries) error {
		ctx := r.Context()
		if on, err := hasTwoFactor(ctx, q, user.ID); err != nil || on {
			if err == nil {
				err = &apiError{status: http.StatusConflict, code: "already_enabled", message: "Two-step sign-in is already on."}
			}
			return err
		}
		if err := s.secrets.PutTx(ctx, tx, totpSecretName(user.ID), pending); err != nil {
			return err
		}
		if _, err := s.secrets.DeletePrefixTx(ctx, tx, totpSetupPrefix(user.ID)); err != nil {
			return err
		}
		if err := q.CreateUserTOTP(ctx, store.CreateUserTOTPParams{UserID: user.ID, LastStep: res.Step}); err != nil {
			return err
		}
		if err := replaceRecoveryCodes(ctx, q, user.ID, codes); err != nil {
			return err
		}
		if err := s.audit(ctx, q, r, audit.Event{Action: audit.AuthTwoFactorOn, Target: userTarget(user)}); err != nil { // #277
			return err
		}
		if err := s.gate.EndSessions(ctx, tx, inflight.Scope{UserID: user.ID, Keep: sess.tokenHash}); err != nil {
			return err
		}
		// The caller's own session gets a new token (#329). It is confirmed
		// at the setup's password if that was typed in this session within
		// confirmWindow (setupConfirmedAt); otherwise it keeps its own
		// confirmation: the secret waits for its first code without a
		// limit, and a code of it is no password.
		renewed, err = s.renewSession(ctx, tx, r, sess, setupConfirmedAt(stamp.Reveal(), sess.tokenHash, s.now()))
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	s.challenges.dropUser(user.ID)
	s.setSessionCookie(w, r, renewed)
	s.logger.InfoContext(r.Context(), "two-step sign-in turned on", "user_id", user.ID)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string][]string{"recoveryCodes": codes})
}

func replaceRecoveryCodes(ctx context.Context, q *store.Queries, userID int64, codes []string) error {
	if err := q.DeleteRecoveryCodes(ctx, userID); err != nil {
		return err
	}
	for _, c := range codes {
		if err := q.AddRecoveryCode(ctx, store.AddRecoveryCodeParams{UserID: userID, CodeHash: auth.HashRecoveryCode(userID, c)}); err != nil {
			return err
		}
	}
	return nil
}

// twoFactorRecoveryCodes answers POST /auth/2fa/recovery-codes: 10 new
// codes, with the password and a code (or a recovery code), as for turning
// it off: a stolen session and password alone do not give new codes, which
// would bypass the code step from then on. The old codes stop working.
func (s *Server) twoFactorRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	var req disableRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	user := currentSession(r).user
	if !s.requireTwoFactor(w, r, user.ID) || !s.reauth(w, r, req.Password) || !s.accountCode(w, r, user.ID, req.Code) {
		return
	}
	codes, err := auth.NewRecoveryCodes()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	err = s.withTx(r.Context(), func(q *store.Queries) error {
		if on, err := hasTwoFactor(r.Context(), q, user.ID); err != nil || !on {
			if err == nil {
				err = errTwoFactorOff
			}
			return err
		}
		if err := replaceRecoveryCodes(r.Context(), q, user.ID, codes); err != nil {
			return err
		}
		return s.audit(r.Context(), q, r, audit.Event{Action: audit.AuthTwoFactorOn, Target: userTarget(user),
			Details: map[string]any{"reason": "recovery_codes"}}) // #277
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	s.logger.InfoContext(r.Context(), "new recovery codes made", "user_id", user.ID)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string][]string{"recoveryCodes": codes})
}

var errTwoFactorOff = &apiError{status: http.StatusConflict, code: "not_enabled", message: "Two-step sign-in is off."}

// requireTwoFactor answers 409 when userID has two-step sign-in off.
func (s *Server) requireTwoFactor(w http.ResponseWriter, r *http.Request, userID int64) bool {
	on, err := hasTwoFactor(r.Context(), s.q, userID)
	if err != nil {
		s.internalError(w, r, err)
		return false
	}
	if !on {
		s.writeTxError(w, r, errTwoFactorOff)
		return false
	}
	return true
}

// accountCode checks and uses a code (or a recovery code) of userID for an
// account route, under the account's code limits. It answers the request
// and returns false when the code is wrong or cannot be checked.
func (s *Server) accountCode(w http.ResponseWriter, r *http.Request, userID int64, code string) bool {
	ok, _ := s.checkAccountCode(w, r, userID, code)
	return ok
}

// checkAccountCode is accountCode, and whether its refusal was a wrong code
// (not a limit, the vault or an error).
func (s *Server) checkAccountCode(w http.ResponseWriter, r *http.Request, userID int64, code string) (ok, wrong bool) {
	hits := s.codeHits(limitIP(s.clientIP(r)), codeLimitKey(userID, "account"))
	if ok, wait := hitAll(hits); !ok {
		writeRateLimited(w, wait)
		return false, false
	}
	kind, err := s.useFactor(r.Context(), userID, code)
	if err != nil {
		undoAll(hits)
		s.internalError(w, r, err)
		return false, false
	}
	switch kind {
	case auth.FactorUnavailable:
		undoAll(hits)
		writeFactorUnavailable(w)
		return false, false
	case auth.FactorWrong:
		writeInvalidCode(w, nil)
		return false, true
	}
	undoAll(hits)
	return true, false
}

// disableRequest is the body of the routes that ask for the password and a
// code: turning off, new recovery codes.
type disableRequest struct {
	Password string `json:"password"`
	Code     string `json:"code"`
}

// twoFactorDisable answers POST /auth/2fa/disable: with the password and a
// code (or a recovery code), it turns two-step sign-in off, ends the
// account's other sessions and renews the caller's (#329).
func (s *Server) twoFactorDisable(w http.ResponseWriter, r *http.Request) {
	var req disableRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	sess := currentSession(r)
	user := sess.user
	if !s.requireTwoFactor(w, r, user.ID) || !s.reauth(w, r, req.Password) || !s.accountCode(w, r, user.ID, req.Code) {
		return
	}
	var renewed *http.Cookie
	err := s.withSQLTx(r.Context(), func(tx *sql.Tx, q *store.Queries) error {
		ctx := r.Context()
		if err := removeTwoFactorTx(ctx, s, tx, q, user.ID, sess.tokenHash); err != nil {
			return err
		}
		if err := s.audit(ctx, q, nil, audit.Event{Action: audit.AuthTwoFactorOff, Target: userIDTarget(user.ID)}); err != nil { // #277
			return err
		}
		// The caller's own session gets a new token (#329), confirmed: the
		// password and a code were just typed.
		var err error
		renewed, err = s.renewSession(ctx, tx, r, sess, s.now().Unix())
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	s.challenges.dropUser(user.ID)
	s.setSessionCookie(w, r, renewed)
	s.logger.InfoContext(r.Context(), "two-step sign-in turned off", "user_id", user.ID)
	w.WriteHeader(http.StatusNoContent)
}

// removeTwoFactor turns two-step sign-in off for userID: its secret, its
// recovery codes, its sign-ins waiting for a code, and its sessions but
// keep (nil: all of them).
func (s *Server) removeTwoFactor(ctx context.Context, userID int64, keep []byte) error {
	err := s.withSQLTx(ctx, func(tx *sql.Tx, q *store.Queries) error {
		if err := removeTwoFactorTx(ctx, s, tx, q, userID, keep); err != nil {
			return err
		}
		return s.audit(ctx, q, nil, audit.Event{Action: audit.AuthTwoFactorOff, Target: userIDTarget(userID)}) // #277
	})
	if err == nil {
		s.challenges.dropUser(userID)
	}
	return err
}

func removeTwoFactorTx(ctx context.Context, s *Server, tx *sql.Tx, q *store.Queries, userID int64, keep []byte) error {
	n, err := q.DeleteUserTOTP(ctx, userID)
	if err != nil {
		return err
	}
	if n == 0 {
		return errTwoFactorOff
	}
	if err := q.DeleteRecoveryCodes(ctx, userID); err != nil {
		return err
	}
	// The secret goes too, even from a locked vault, which deletes without
	// the key.
	if s.secrets != nil {
		for _, prefix := range []string{totpPrefix(userID), totpSetupPrefix(userID)} {
			if _, err := s.secrets.DeletePrefixTx(ctx, tx, prefix); err != nil {
				return err
			}
		}
	}
	return s.gate.EndSessions(ctx, tx, inflight.Scope{UserID: userID, Keep: keep})
}

// ResetTwoFactor turns two-step sign-in off for username and ends its
// sessions: the local command `orrby 2fa reset <name>` (internal/control),
// for the last administrator who lost their phone and their codes. actor is
// logged. It returns ErrUserNotFound or ErrTwoFactorOff when there is
// nothing to do.
func (s *Server) ResetTwoFactor(ctx context.Context, actor, username string) error {
	user, err := s.q.GetUserByUsername(ctx, username)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUserNotFound
	}
	if err != nil {
		return err
	}
	err = s.removeTwoFactor(ctx, user.ID, nil)
	if errors.Is(err, errTwoFactorOff) {
		return ErrTwoFactorOff
	}
	if err != nil {
		return err
	}
	s.logger.WarnContext(ctx, "two-step sign-in removed", "user_id", user.ID, "by", actor)
	return nil
}

// qrDataURI is the QR code of text as an SVG data URI (img-src allows
// data:), with a 4-module quiet zone.
func qrDataURI(text string) (string, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", fmt.Errorf("qr code: %w", err)
	}
	const quiet = 4
	n := code.Size + 2*quiet
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`, n, n)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, n, n)
	for y := range code.Size {
		for x := range code.Size {
			if code.Black(x, y) {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(b.String())), nil
}
