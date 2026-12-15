package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/tasks"
)

// Personal API tokens (#276): their routes, and how a request carrying one
// is read. The contract, and the order of the checks, are in types.ts,
// "Teams: personal API tokens".

const (
	// apiTokenPrefix starts every token, so that a leaked one is easy to
	// recognise (and the audit log refuses any value starting with it).
	apiTokenPrefix = "orrby_"
	// apiTokenBytes random bytes, written as 43 base64url characters.
	apiTokenBytes = 32
	// A token lasts 90 days by default and one year at most, never "never"
	// (owner's decision, 2026-11-25). 366 so that "one year" holds in a
	// leap year; the migration checks the same bound.
	apiTokenDefaultDays = 90
	apiTokenMaxDays     = 366
	// apiTokenMaxActive is the most tokens one account keeps active.
	apiTokenMaxActive = 50
	apiTokenNameMax   = 80
	// apiTokenKeptDead is how long a revoked or expired token stays listed
	// before the hourly clean-up deletes it.
	apiTokenKeptDead = 30 * 24 * time.Hour
	// apiTokenTouchEvery: the last use is written at most once a minute.
	apiTokenTouchEvery = 60
	// apiTokenFailMaxPerIP wrong tokens per address in loginWindow.
	apiTokenFailMaxPerIP = 30

	tokenScopeRead      = "read"
	tokenScopeReadWrite = "read_write"
)

// apiTokenLen is the length of a token: the prefix and 43 characters.
var apiTokenLen = len(apiTokenPrefix) + base64.RawURLEncoding.EncodedLen(apiTokenBytes)

// newAPIToken returns a new token and the SHA-256 the database keeps.
func newAPIToken() (secret string, hash []byte, err error) {
	b := make([]byte, apiTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	secret = apiTokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	return secret, hashAPIToken(secret), nil
}

func hashAPIToken(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}

// authKind is what a request's credentials are, for the first two checks
// of the contract.
type authKind int

const (
	// authNone: no Authorization header, a cookie session or nobody.
	authNone authKind = iota
	// authBoth: a session cookie and an Authorization header together,
	// 400 before anything else.
	authBoth
	// authBearer: `Bearer orrby_…` without a cookie; the same-origin check
	// is skipped for it, and only for it.
	authBearer
	// authOther: any other Authorization (Basic included), 401 on /api.
	authOther
	// authBasicToken (#279): `Basic` with an API token as the password, on
	// the drive's address (isDAVPath) only; anywhere else it is authOther.
	authBasicToken
)

// requestAuthKind reads the credentials of r. Pure: no database.
func requestAuthKind(r *http.Request) authKind {
	values, sent := r.Header["Authorization"]
	if !sent {
		return authNone
	}
	// Either name of the session cookie (#329, cookieValue).
	for _, name := range []string{sessionCookie, hostPrefix + sessionCookie} {
		if c, err := r.Cookie(name); err == nil && c.Value != "" {
			return authBoth
		}
	}
	if len(values) != 1 {
		return authOther
	}
	if _, ok := bearerToken(values[0]); ok {
		return authBearer
	}
	if _, _, ok := davBasicToken(values[0]); ok && isDAVPath(r.URL.Path) {
		return authBasicToken
	}
	return authOther
}

// bearerToken returns the token of an `Authorization: Bearer orrby_…`
// value. The scheme is case-insensitive (RFC 9110), the token is not.
func bearerToken(v string) (string, bool) {
	scheme, token, ok := strings.Cut(v, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, apiTokenPrefix) {
		return "", false
	}
	return token, true
}

// tokenRefusedPrefixes are the areas a token never reaches.
var tokenRefusedPrefixes = []string{"/admin", "/account", "/auth", "/setup"}

// tokenRefusedRoutes are the routes, outside those areas, that a token never
// reaches: it never leaves a link behind that would outlive its revocation,
// and never changes a permission (owner's decision, 2026-11-25). Matched on
// the path rather than on the route, so that a route added later under the
// same address is refused too, whether or not it exists yet.
var tokenRefusedRoutes = []struct {
	method string // "" for any method
	path   *regexp.Regexp
}{
	{http.MethodPost, regexp.MustCompile(`^/links/?$`)},
	{http.MethodPatch, regexp.MustCompile(`^/links/[^/]+/?$`)},
	// Every route of a folder's permissions, read or change (#273,
	// decision 5 of its review): the token never sees nor sets who has
	// access to what.
	{"", regexp.MustCompile(`^/nodes/[^/]+/access(/.*)?$`)},
	{"", regexp.MustCompile(`^/principals(/.*)?$`)},
	// The devices' WebSocket checks a cookie session again and again
	// (Host.SessionAlive), which a token is not: refused here rather than
	// cut at its first check.
	{"", regexp.MustCompile(`^/addons/devices/ws/?$`)},
	// An addon's export, as the archive of GET /account/export: a token
	// never takes all of a person's data out (owner's decision,
	// 2026-12-04). The addons' other routes stay open to tokens.
	{"", regexp.MustCompile(`^/addons/[^/]+/export/?$`)},
	// The Entra ID addon's client secret (1.11.0): a confirmed route
	// already refuses a token; this is the second lock.
	{"", regexp.MustCompile(`^/addons/entra/secret/?$`)},
	// The export of one calendar or list, and who it is shared with (1.9.0):
	// the same two rules, a person's data and who has access to what.
	{"", regexp.MustCompile(`^/addons/(calendar|reminders)/(calendars|lists)/[^/]+/(export|shares)(/.*)?$`)},
	// The move of the storage and the erase of the old one (1.10.0): never
	// by a token. Under /admin already; named here too, so that the rule
	// holds whatever becomes of the area.
	{"", regexp.MustCompile(`^/admin/storage/(move|old)(/.*)?$`)},
}

// tokenRouteAllowed reports whether a token may reach method on the path of
// a request (its decoded path and, when set, its raw one: both are read,
// so that neither a doubled slash, a dot segment, a case nor an escaped
// character slips past). Pure.
func tokenRouteAllowed(method, p, rawPath string) bool {
	for _, candidate := range []string{p, rawPath} {
		if candidate == "" {
			continue
		}
		if !tokenPathAllowed(method, candidate) {
			return false
		}
	}
	return true
}

func tokenPathAllowed(method, p string) bool {
	c := strings.ToLower(path.Clean("/" + p))
	rest, ok := strings.CutPrefix(c, "/api/v1")
	if !ok || (rest != "" && rest[0] != '/') {
		// Not an /api/v1 route: none of the token's to reach.
		return false
	}
	if rest == "" {
		rest = "/"
	}
	for _, prefix := range tokenRefusedPrefixes {
		if rest == prefix || strings.HasPrefix(rest, prefix+"/") {
			return false
		}
	}
	for _, route := range tokenRefusedRoutes {
		if (route.method == "" || strings.EqualFold(route.method, method)) && route.path.MatchString(rest) {
			return false
		}
	}
	return true
}

// tokenMethodAllowed reports whether a token of scope may use method: a
// `read` token has a list of what it may do (GET, HEAD, OPTIONS, WebDAV's
// PROPFIND and CalDAV's REPORT, a read: #68), never a list of what it may
// not. Pure.
func tokenMethodAllowed(scope, method string) bool {
	switch scope {
	case tokenScopeReadWrite:
		return true
	case tokenScopeRead:
		switch method {
		case http.MethodGet, http.MethodHead, http.MethodOptions, "PROPFIND", "REPORT":
			return true
		}
	}
	return false
}

// apiTokenState is a token's state at now. Pure.
func apiTokenState(t store.ApiToken, now int64) string {
	switch {
	case t.RevokedAt.Valid:
		return "revoked"
	case t.ExpiresAt <= now:
		return "expired"
	default:
		return "active"
	}
}

// apiTokenUsable reports whether a token found by its hash lets its person
// in at now: neither revoked nor expired, and its account enabled. Pure.
func apiTokenUsable(t store.ApiToken, disabled bool, now int64) bool {
	return !disabled && apiTokenState(t, now) == "active"
}

// apiTokenListed reports whether a token is still shown at now: a revoked
// or expired one stays 30 days, until the clean-up deletes it. Pure.
func apiTokenListed(t store.ApiToken, now int64) bool {
	keep := int64(apiTokenKeptDead / time.Second)
	if t.RevokedAt.Valid && t.RevokedAt.Int64 < now-keep {
		return false
	}
	return t.ExpiresAt >= now-keep
}

// apiTokenTouchDue reports whether a use at now is written (at most once a
// minute). Pure.
func apiTokenTouchDue(t store.ApiToken, now int64) bool {
	return !t.LastUsedAt.Valid || t.LastUsedAt.Int64 <= now-apiTokenTouchEvery
}

// loadAPIToken is loadSession for a request with an Authorization header:
// the checks of the contract, in their order, then the request goes on as
// the token's person, never an administrator.
func (s *Server) loadAPIToken(w http.ResponseWriter, r *http.Request, next http.Handler) {
	// 1 and 2, again here in case a route is ever served without the
	// router's apiAuthorization.
	switch requestAuthKind(r) {
	case authBoth:
		writeError(w, http.StatusBadRequest, "bad_request", "Send a session cookie or an Authorization header, not both.")
		return
	case authOther:
		writeError(w, http.StatusUnauthorized, "unauthenticated", "Log in to continue.")
		return
	case authNone:
		next.ServeHTTP(w, r)
		return
	case authBearer, authBasicToken:
	}
	secret, _ := bearerToken(r.Header.Get("Authorization"))
	// Taken before the token is read (#329, package inflight).
	ticket := s.gate.Ticket()
	defer ticket.Release()
	// #279: WebDAV's Basic carries the username too, checked below.
	davUser, davSecret, basic := davBasicToken(r.Header.Get("Authorization"))
	if basic {
		secret = davSecret
	}

	// 3. An unknown, expired or revoked token, or one of a disabled
	// account: 401, never a fall back on anything else. The token is looked
	// up first (an indexed read of a SHA-256, no argon2), so that a good
	// token is never blocked by the failures of others at its address;
	// only a failure takes a slot, and a full address answers 429.
	now := s.now().Unix()
	var row store.GetAPITokenByHashRow
	err := sql.ErrNoRows
	if len(secret) == apiTokenLen {
		row, err = s.q.GetAPITokenByHash(r.Context(), hashAPIToken(secret))
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.internalError(w, r, err)
		return
	}
	tok := store.ApiToken{
		ID: row.ID, UserID: row.UserID, Name: row.Name, TokenHash: row.TokenHash, Scope: row.Scope,
		CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt, LastUsedAt: row.LastUsedAt, RevokedAt: row.RevokedAt,
	}
	// #279: a token sent with another person's username is not valid
	// either, and counts as a failure.
	if err != nil || !apiTokenUsable(tok, row.Disabled, now) || (basic && !davUserMatches(davUser, row.Username)) {
		if _, ok, wait := s.apiTokenFailByIP.Take(limitIP(s.clientIP(r))); !ok {
			writeRateLimited(w, wait)
			return
		}
		writeError(w, http.StatusUnauthorized, "unauthenticated", "This token is not valid.")
		return
	}
	// #68: the calendar sync's requests, per token. A client that loops
	// is stopped; one that works never meets the limit (calDAVMaxPerToken).
	if davAddonOf(r.URL.Path) == "caldav" {
		if _, ok, wait := s.calDAVByToken.Take(strconv.FormatInt(tok.ID, 10)); !ok {
			writeRateLimited(w, wait)
			return
		}
	}
	if apiTokenTouchDue(tok, now) {
		if err := s.q.TouchAPIToken(r.Context(), store.TouchAPITokenParams{
			UsedAt: sql.NullInt64{Int64: now, Valid: true}, ID: tok.ID,
		}); err != nil && r.Context().Err() == nil {
			s.logger.WarnContext(r.Context(), "record the last use of an API token", "token_id", tok.ID, "error", err.Error())
		}
	}

	// 4. A route a token never reaches.
	if !tokenRouteAllowed(r.Method, r.URL.Path, r.URL.RawPath) {
		writeError(w, http.StatusForbidden, "token_not_allowed", "An API token cannot be used here.")
		return
	}
	// 5. The method, for a `read` token.
	if !tokenMethodAllowed(tok.Scope, r.Method) {
		writeError(w, http.StatusForbidden, "token_read_only", "This API token can only read.")
		return
	}

	user, err := s.q.GetUserByID(r.Context(), tok.UserID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && user.Disabled) {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "This token is not valid.")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// Never an administrator with a token, whoever owns it (owner's
	// decision, 2026-11-25): the whole request sees a person without the
	// flag, so `requireAdmin` refuses and the source `admin` of the
	// effective access never applies.
	user.IsAdmin = false
	sess := &session{user: user, tokenHash: tok.TokenHash, apiToken: true,
		readOnly: !tokenMethodAllowed(tok.Scope, http.MethodPatch)}
	// The loopback to the API is the drive's only (#68: the calendar sync
	// reads its sources through the addon host, never through the API).
	if basic && davAddonOf(r.URL.Path) == "webdav" {
		sess.dav = newDAVOrigin(r, secret)
		// The loopback bound to this request ends with its handler, even
		// one that panics, and not before (#292).
		defer sess.dav.end()
	}
	ctx, leave := s.gate.EnterToken(r.Context(), ticket, user.ID, tok.ID)
	defer leave()
	ctx = context.WithValue(ctx, sessionKey{}, sess)
	next.ServeHTTP(w, r.WithContext(ctx))
}

// RequestPerson returns u as the request in ctx may act: without the
// administrator flag when ctx is a request made with an API token of u
// (owner's decision, 2026-11-25). Every read of a person by id while a
// request is served goes through it, so that the source `admin` of the
// effective access never comes back by a fresh read of the account
// (TestGetUserByIDSites refuses a new read that does not).
func RequestPerson(ctx context.Context, u store.User) store.User {
	if RequestIsTokenOf(ctx, u.ID) {
		u.IsAdmin = false
	}
	return u
}

// RequestIsTokenOf reports whether ctx is a request made with an API token
// of the account id, or the run of a task such a request asked for
// (tasks.RunByTokenOf, migration 00033): the code outside this package
// that reads the account again by its id (internal/history) uses it to
// drop the administrator flag.
func RequestIsTokenOf(ctx context.Context, id int64) bool {
	if tasks.RunByTokenOf(ctx, id) {
		return true
	}
	sess, _ := ctx.Value(sessionKey{}).(*session)
	return sess != nil && sess.apiToken && sess.user.ID == id
}

// accountTokenRoutes are the routes of the caller's own tokens.
func (s *Server) accountTokenRoutes(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(s.requireUser)
		r.Get("/account/tokens", s.listOwnTokens)
		r.Post("/account/tokens", s.createOwnToken)
		r.Delete("/account/tokens/{id}", s.revokeOwnToken)
	})
}

// adminTokenRoutes are everyone's tokens, under /admin (requireAdmin).
func (s *Server) adminTokenRoutes(r chi.Router) {
	r.Get("/tokens", s.listAllTokens)
	r.Delete("/tokens/{id}", s.revokeAnyToken)
}

type apiTokenJSON struct {
	ID         int64   `json:"id"`
	Name       string  `json:"name"`
	Scope      string  `json:"scope"`
	State      string  `json:"state"`
	CreatedAt  string  `json:"createdAt"`
	ExpiresAt  string  `json:"expiresAt"`
	LastUsedAt *string `json:"lastUsedAt"`
	RevokedAt  *string `json:"revokedAt"`
}

type apiTokenUserJSON struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

type adminAPITokenJSON struct {
	apiTokenJSON
	User apiTokenUserJSON `json:"user"`
}

func nullISO(v sql.NullInt64) *string {
	if !v.Valid {
		return nil
	}
	s := isoTime(v.Int64)
	return &s
}

func apiTokenToJSON(t store.ApiToken, now int64) apiTokenJSON {
	return apiTokenJSON{
		ID: t.ID, Name: t.Name, Scope: t.Scope, State: apiTokenState(t, now),
		CreatedAt: isoTime(t.CreatedAt), ExpiresAt: isoTime(t.ExpiresAt),
		LastUsedAt: nullISO(t.LastUsedAt), RevokedAt: nullISO(t.RevokedAt),
	}
}

type createAPITokenRequest struct {
	Name          string `json:"name"`
	Scope         string `json:"scope"`
	ExpiresInDays *int   `json:"expiresInDays"`
}

// checkAPITokenRequest checks a new token's fields (the contract's field
// rules) and returns its trimmed name and its number of days. Pure.
func checkAPITokenRequest(req createAPITokenRequest) (name string, days int, fields map[string]string) {
	fields = map[string]string{}
	name = strings.TrimSpace(req.Name)
	switch {
	case name == "":
		fields["name"] = "required"
	case !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0:
		fields["name"] = "invalid"
	case utf8.RuneCountInString(name) > apiTokenNameMax:
		fields["name"] = "too_long"
	}
	if req.Scope != tokenScopeRead && req.Scope != tokenScopeReadWrite {
		fields["scope"] = "invalid"
	}
	days = apiTokenDefaultDays
	if req.ExpiresInDays != nil {
		days = *req.ExpiresInDays
		switch {
		case days < 1:
			fields["expiresInDays"] = "invalid"
		case days > apiTokenMaxDays:
			fields["expiresInDays"] = "too_long"
		}
	}
	if len(fields) == 0 {
		fields = nil
	}
	return name, days, fields
}

func (s *Server) listOwnTokens(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	rows, err := s.q.ListAPITokensOfUser(r.Context(), sess.user.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	now := s.now().Unix()
	out := make([]apiTokenJSON, 0, len(rows))
	for _, t := range rows {
		if apiTokenListed(t, now) {
			out = append(out, apiTokenToJSON(t, now))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": out})
}

var errTooManyTokens = errors.New("too many active API tokens")

func (s *Server) createOwnToken(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	var req createAPITokenRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	name, days, fields := checkAPITokenRequest(req)
	if fields != nil {
		writeValidation(w, "Check the token's fields.", fields)
		return
	}
	secret, hash, err := newAPIToken()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	now := s.now().Unix()
	var created store.ApiToken
	// One transaction (BEGIN IMMEDIATE): two creations at once cannot both
	// pass the count.
	err = s.withTx(r.Context(), func(q *store.Queries) error {
		rows, err := q.ListAPITokensOfUser(r.Context(), sess.user.ID)
		if err != nil {
			return err
		}
		active := 0
		for _, t := range rows {
			if apiTokenState(t, now) == "active" {
				active++
			}
		}
		if active >= apiTokenMaxActive {
			return errTooManyTokens
		}
		created, err = q.CreateAPIToken(r.Context(), store.CreateAPITokenParams{
			UserID: sess.user.ID, Name: name, TokenHash: hash, Scope: req.Scope,
			CreatedAt: now, ExpiresAt: now + int64(days)*24*60*60,
		})
		if err != nil {
			return err
		}
		return s.audit(r.Context(), q, r, tokenEvent(audit.TokenCreate, created, "")) // #277
	})
	if errors.Is(err, errTooManyTokens) {
		writeError(w, http.StatusConflict, "tokens_too_many", "This account already has 50 active tokens.")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// The secret lives in this answer only: no cache keeps it.
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{"token": apiTokenToJSON(created, now), "secret": secret})
}

func (s *Server) revokeOwnToken(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	id, ok := userID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "No such token.")
		return
	}
	n, err := s.revokeTokenAudited(r, id, func(q *store.Queries) (int64, error) { // #277
		return q.RevokeAPIToken(r.Context(), store.RevokeAPITokenParams{
			RevokedAt: sql.NullInt64{Int64: s.now().Unix(), Valid: true}, ID: id, UserID: sess.user.ID,
		})
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if n == 0 {
		// Already revoked (204, as the first time), or not the caller's (404).
		rows, err := s.q.ListAPITokensOfUser(r.Context(), sess.user.ID)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if !hasToken(rows, id) {
			writeError(w, http.StatusNotFound, "not_found", "No such token.")
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func hasToken(rows []store.ApiToken, id int64) bool {
	for _, t := range rows {
		if t.ID == id {
			return true
		}
	}
	return false
}

func (s *Server) listAllTokens(w http.ResponseWriter, r *http.Request) {
	rows, err := s.q.ListAPITokens(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	now := s.now().Unix()
	out := make([]adminAPITokenJSON, 0, len(rows))
	for _, row := range rows {
		t := store.ApiToken{
			ID: row.ID, UserID: row.UserID, Name: row.Name, Scope: row.Scope, CreatedAt: row.CreatedAt,
			ExpiresAt: row.ExpiresAt, LastUsedAt: row.LastUsedAt, RevokedAt: row.RevokedAt,
		}
		if apiTokenListed(t, now) {
			out = append(out, adminAPITokenJSON{
				apiTokenJSON: apiTokenToJSON(t, now),
				User:         apiTokenUserJSON{ID: row.UserID, Username: row.Username},
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": out})
}

func (s *Server) revokeAnyToken(w http.ResponseWriter, r *http.Request) {
	id, ok := userID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "No such token.")
		return
	}
	n, err := s.revokeTokenAudited(r, id, func(q *store.Queries) (int64, error) { // #277
		return q.RevokeAnyAPIToken(r.Context(), store.RevokeAnyAPITokenParams{
			RevokedAt: sql.NullInt64{Int64: s.now().Unix(), Valid: true}, ID: id,
		})
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if n == 0 {
		rows, err := s.q.ListAPITokens(r.Context())
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		found := false
		for _, row := range rows {
			found = found || row.ID == id
		}
		if !found {
			writeError(w, http.StatusNotFound, "not_found", "No such token.")
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// purgeAPITokens deletes the tokens expired or revoked more than 30 days
// ago (the hourly clean-up, with the sessions).
func (s *Server) purgeAPITokens(ctx context.Context) {
	before := s.now().Add(-apiTokenKeptDead).Unix()
	n, err := s.q.PurgeAPITokens(ctx, before)
	switch {
	case err != nil && ctx.Err() == nil:
		s.logger.Error("purge API tokens", "error", err.Error())
	case n > 0:
		s.logger.Info("purged API tokens", "count", n)
	}
}
