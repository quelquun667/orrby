package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/accounts"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/directory"
	"github.com/quelquun667/orrby/internal/inflight"
)

// DirectoryAddons is what the core asks the addon registry for the
// directory sign-ins (#303): the added addon granted addon.CapDirectory
// that checks passwords, and the one that signs in at a provider. ok is
// false when none is added; an added one in error answers as unavailable.
type DirectoryAddons interface {
	PasswordVerifier() (v addon.PasswordVerifier, ok bool)
	ExternalLogin() (l addon.ExternalLogin, ok bool)
	// EntraLinker is the added Entra ID addon (addon.TenantLinker); nil
	// with ok while it is in error or stopping.
	EntraLinker() (l addon.TenantLinker, ok bool)
}

// ssoCookie keeps the id of an SSO sign-in in flight, on the SSO routes only.
const (
	ssoCookie     = "orrby_sso"
	ssoCookiePath = "/api/v1/auth/sso/"
	ssoCallback   = "/api/v1/auth/sso/callback"
	// ssoMaxPerIP bounds the SSO starts of one address (an IPv6 one by its
	// /64) per loginWindow, like GET /auth/sso: an office behind one address
	// (a NAT) signs in in the morning (owner's decision, 2026-11-26). The
	// callbacks have their own limiter (ssoCallbackByIP) with the same bound.
	ssoMaxPerIP = 300
	// ssoInfoMaxPerIP bounds GET /auth/sso per address and loginWindow:
	// each opening of the sign-in page asks it once.
	ssoInfoMaxPerIP = 300
)

var (
	errConflictNotFound = &apiError{status: http.StatusNotFound, code: "not_found", message: "No such conflict."}
	errRescueAdmin      = &apiError{status: http.StatusConflict, code: "rescue_admin",
		message: "At least one local administrator with a password must stay: it signs in when the directory does not answer."}
	errConfirmName = &apiError{status: http.StatusBadRequest, code: "confirm_mismatch",
		message: "Type the account's name to link an administrator.", fields: map[string]string{"confirmName": auth.FieldInvalid}}
	errConflictStale = &apiError{status: http.StatusConflict, code: "conflict_stale",
		message: "The account or group changed meanwhile; the next sync lists it again."}
	errLinkFromSettings = &apiError{status: http.StatusConflict, code: "link_from_settings",
		message: "An SSO identity is linked by the person, from Settings, once signed in."}
	// errDirectoryRemoved: the row comes from a kind of directory that is
	// not the one added (owner's decision, 2026-12-15), or a held Entra ID
	// sync from another tenant than the one set.
	errDirectoryRemoved = &apiError{status: http.StatusConflict, code: "conflict_directory_removed",
		message: "This row comes from a directory that is no longer added: link it after adding that directory again, or ignore it."}
	// errGuestAdmin: an administrator's account is never linked to an
	// Entra ID guest's row, whose name the guest chose (its mail).
	errGuestAdmin = &apiError{status: http.StatusConflict, code: "conflict_guest_admin",
		message: "An administrator account cannot be linked to a guest: a guest chooses their own email, hence this name."}
)

// passwordVerifier is the directory that checks passwords, or nil.
func (s *Server) passwordVerifier() addon.PasswordVerifier {
	if s.dirAddons == nil {
		return nil
	}
	if v, ok := s.dirAddons.PasswordVerifier(); ok {
		if v == nil {
			return unavailableDirectory{}
		}
		return v
	}
	return nil
}

// externalLogin is the provider sign-in, or nil.
func (s *Server) externalLogin() addon.ExternalLogin {
	if s.dirAddons == nil {
		return nil
	}
	if l, ok := s.dirAddons.ExternalLogin(); ok {
		if l == nil {
			return unavailableDirectory{}
		}
		return l
	}
	return nil
}

// unavailableDirectory answers for an added directory addon in error.
type unavailableDirectory struct{}

func (unavailableDirectory) VerifyPassword(context.Context, addon.VerifyRequest) (addon.VerifyResult, error) {
	return addon.VerifyResult{Status: addon.VerifyUnavailable}, nil
}

func (unavailableDirectory) Issuer() string { return "" }

func (unavailableDirectory) Begin(context.Context, addon.LoginStart) (string, error) {
	return "", addon.ErrDirectoryUnavailable
}

func (unavailableDirectory) Finish(context.Context, addon.LoginFinish) (addon.Identity, error) {
	return addon.Identity{}, addon.ErrDirectoryUnavailable
}

// directoryDown reports whether the directory v does not answer: its addon
// is in error, or it did not answer the last sign-in it was asked.
func (s *Server) directoryDown(v addon.PasswordVerifier) bool {
	if v == nil {
		return false
	}
	_, inError := v.(unavailableDirectory)
	return inError || s.dirDown.Load()
}

// writeDirectoryUnavailable answers a sign-in the directory could not
// check, or any refused sign-in while it is down (directory.RefusalFor).
func writeDirectoryUnavailable(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "10")
	writeError(w, http.StatusServiceUnavailable, "directory_unavailable",
		"The directory does not answer. Try again in a moment or tell the administrator.")
}

// checkDirectoryPassword checks req's password with the directory, for a
// directory account (exists) or a name Orrby does not know. It returns the
// account to sign in (created on the fly for a member of a synced group)
// and the outcome; OutcomeWrong for anything that must read as a wrong
// name or password.
func (s *Server) checkDirectoryPassword(r *http.Request, v addon.PasswordVerifier, user store.User, exists bool,
	req loginRequest,
) (store.User, directory.Outcome, error) {
	ctx := r.Context()
	// Every directory sign-in, of a known account or of an unknown name,
	// runs a dummy hash with the same parameters as a real one: a name
	// tells nothing by the time it takes (owner's decision, 2026-11-26).
	dummy := req.Password
	if dummy == "" {
		dummy = "-"
	}
	if _, err := s.checkCredentials(r, store.User{}, false, dummy); err != nil {
		return user, directory.OutcomeWrong, err
	}
	if strings.TrimSpace(req.Password) == "" || req.Username == "" {
		// Never sent: an empty password, or one of spaces only, binds
		// anonymously on many servers (or once a proxy trims it).
		return user, directory.OutcomeWrong, nil
	}
	res, err := v.VerifyPassword(ctx, addon.VerifyRequest{Username: req.Username, Password: addon.NewSecret(req.Password)})
	if err != nil && !errors.Is(err, addon.ErrDirectoryUnavailable) {
		s.logger.WarnContext(ctx, "directory sign-in failed", "error", err.Error())
	}
	out := directory.VerifyOutcome(res, err)
	if out != directory.OutcomeOK {
		return user, out, nil
	}
	// "ok" means the right password, an active member whose id is the
	// account's: checked again here (directory.Verified). A name reused in
	// the directory by someone else never opens the account.
	var acct *directory.Account
	if exists {
		a := directory.AccountOf(user)
		acct = &a
	}
	if !directory.Verified(res, acct) {
		return user, directory.OutcomeWrong, nil
	}
	if exists {
		return user, directory.OutcomeOK, nil
	}
	name, ok := directory.NormalizeName(res.User.Username)
	if !ok || !strings.EqualFold(name, req.Username) || !directory.OnTheFly(res, false) {
		return user, directory.OutcomeWrong, nil
	}
	u, ok := directory.OnTheFlyAccount(res)
	if !ok {
		return user, directory.OutcomeWrong, nil
	}
	var created store.User
	err = s.withSQLTx(ctx, func(tx *sql.Tx, q *store.Queries) error {
		// Renamed in the directory and not synced yet: the next sync
		// renames it; meanwhile the new name does not sign in.
		if _, err := q.GetDirectoryUserByExternalID(ctx, store.GetDirectoryUserByExternalIDParams{
			Source: directory.SourceLDAP, ExternalID: sql.NullString{String: res.User.ExternalID, Valid: true},
		}); err == nil {
			return errConflictStale
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := q.GetUserByUsername(ctx, name); err == nil {
			return errConflictStale
		}
		// Never an administrator here (OnTheFlyAccount, #329); a SID
		// another account carries is listed "To link", as by a sync, and
		// the sign-in refused.
		id, conflict, err := directory.CreateAccount(ctx, tx, directory.KindLDAP, u, s.now())
		if err != nil {
			return err
		}
		if conflict != nil {
			return directory.RecordConflict(ctx, q, directory.KindLDAP, *conflict, s.now().Unix())
		}
		if err := accounts.AfterCreate(ctx, q, id, name, s.now()); err != nil {
			return err
		}
		if created, err = q.GetUserByID(ctx, id); err != nil {
			return err
		}
		return s.audit(ctx, q, r, audit.Event{Action: audit.UserCreate, Target: userTarget(created)})
	})
	if errors.Is(err, errConflictStale) {
		return user, directory.OutcomeWrong, nil
	}
	if err != nil {
		return user, directory.OutcomeWrong, err
	}
	if created.ID == 0 {
		return user, directory.OutcomeWrong, nil // its SID is another account's
	}
	return created, directory.OutcomeOK, nil
}

func nullStr(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

// DirectoryLayer is the core's identity layer of the LDAP directory
// (DirectoryLayerFor(directory.KindLDAP)).
func (s *Server) DirectoryLayer() addon.Directory { return s.DirectoryLayerFor(directory.KindLDAP) }

// DirectoryLayerFor is the core's identity layer as Host.Directory gives it
// to an addon granted it, for its kind of directory (addon.DirectoryKindOf
// of its id): a sync only touches the accounts and groups of that kind.
func (s *Server) DirectoryLayerFor(kind string) addon.Directory {
	if kind != directory.KindEntra {
		kind = directory.KindLDAP
	}
	return directoryLayer{s: s, kind: kind}
}

type directoryLayer struct {
	s    *Server
	kind string
}

// SSOStatus is what the sso addon is set to (addon.SSOStatusReader), for
// the entra addon's test.
func (d directoryLayer) SSOStatus(context.Context) (addon.SSOStatus, error) {
	el := d.s.externalLogin()
	if el == nil {
		return addon.SSOStatus{}, nil
	}
	st := addon.SSOStatus{Issuer: el.Issuer()}
	if _, down := el.(unavailableDirectory); !down {
		st.Added = true
	}
	if sr, ok := el.(addon.ScopeReporter); ok {
		st.Profile = sr.HasScope("profile")
	}
	return st, nil
}

// ApplySync runs one sync (directory.Apply). A held one is kept by the core
// (dirHeld) and written to the journal; only an administrator applies it
// anyway (applyHeldSync). A sync that applies forgets the held one.
func (d directoryLayer) ApplySync(ctx context.Context, snap addon.Snapshot) (addon.SyncReport, error) {
	now := d.s.now()
	rep, err := d.s.applySync(ctx, d.kind, snap, now, false)
	if err != nil {
		return addon.SyncReport{}, err
	}
	if !rep.Held {
		d.s.dirHeld.Set(nil)
		return rep, nil
	}
	d.s.dirHeld.Set(&directory.HeldSync{At: now, Report: rep, Snapshot: snap, Kind: d.kind})
	d.s.logger.WarnContext(ctx, "directory sync held", "reasons", strings.Join(rep.HeldFor, ","),
		"would_disable", rep.WouldDisable, "admins_granted", rep.AdminsGranted)
	err = d.s.withTx(ctx, func(q *store.Queries) error {
		return audit.Record(ctx, q, audit.Event{At: now, Action: audit.DirectorySyncHeld,
			Details: map[string]any{"reason": strings.Join(rep.HeldFor, ","), "count": rep.WouldDisable}})
	})
	return rep, err
}

// applySync runs directory.Apply for the kind of directory kind in one
// write transaction.
func (s *Server) applySync(ctx context.Context, kind string, snap addon.Snapshot, now time.Time, force bool) (addon.SyncReport, error) {
	var rep addon.SyncReport
	err := s.withSQLTx(ctx, func(tx *sql.Tx, _ *store.Queries) error {
		var err error
		rep, err = directory.Apply(ctx, s.gate, tx, kind, snap, now, force)
		return err
	})
	return rep, err
}

func (d directoryLayer) ReportPasswordPolicy(ctx context.Context, p addon.PasswordPolicy) error {
	d.s.dirPolicy.Store(&p)
	return d.s.followPasswordPolicy(ctx, p)
}

// directoryActions maps the actions an addon may record to the journal's.
var directoryActions = map[addon.DirectoryAction]audit.Action{
	addon.DirectoryLDAPTested:        audit.DirectoryLDAPTested,
	addon.DirectoryLDAPSecretSet:     audit.DirectoryLDAPSecretSet,
	addon.DirectoryLDAPSecretCleared: audit.DirectoryLDAPSecretCleared,
	addon.DirectorySyncRun:           audit.DirectorySyncRun,
	// The entra addon's (owner's decision, 2026-12-15).
	addon.DirectoryEntraTested:         audit.DirectoryEntraTested,
	addon.DirectoryEntraSecretSet:      audit.DirectoryEntraSecretSet,
	addon.DirectoryEntraSecretCleared:  audit.DirectoryEntraSecretCleared,
	addon.DirectoryEntraSecretExpiring: audit.DirectoryEntraSecretExpiring,
}

// directoryAuditEvent is the journal's line for e, false for an action the
// closed list does not know. Pure.
func directoryAuditEvent(e addon.DirectoryEvent) (audit.Event, bool) {
	act, ok := directoryActions[e.Action]
	if !ok {
		return audit.Event{}, false
	}
	ev := audit.Event{Action: act}
	if e.Target != "" || e.Reason != "" || e.Report != nil {
		ev.Details = map[string]any{}
	}
	if e.Report != nil {
		for k, n := range e.Report.Counts() {
			ev.Details[k] = n
		}
	}
	if e.Target != "" {
		ev.Details["target"] = e.Target
	}
	if e.Reason != "" {
		ev.Details["reason"] = e.Reason
	}
	return ev, true
}

// RecordAdminAction writes a directory addon's line, with the person and
// the address of ctx (audit fills them in).
func (d directoryLayer) RecordAdminAction(ctx context.Context, e addon.DirectoryEvent) error {
	ev, ok := directoryAuditEvent(e)
	if !ok {
		return audit.ErrUnknownAction
	}
	return d.s.withTx(ctx, func(q *store.Queries) error { return d.s.audit(ctx, q, nil, ev) })
}

func (d directoryLayer) ResolveSIDs(ctx context.Context, sids []string) (map[string]addon.Principal, error) {
	return directory.ResolveSIDs(ctx, d.s.q, sids)
}

// ssoCookieFor is the cookie of an SSO sign-in in flight (value "" clears it).
func (s *Server) ssoCookieFor(r *http.Request, value string) *http.Cookie {
	c := s.newCookie(r, ssoCookie, ssoCookiePath, value) //nolint:gosec // Secure depends on the deployment, see secureCookies
	if value == "" {
		c.MaxAge = -1
	} else {
		c.MaxAge = int(directory.PendingTTL / time.Second)
	}
	return c
}

// setSSOCookie sets the cookie of the SSO sign-in in flight id, or clears
// it (id ""), under both names over https (#329).
func (s *Server) setSSOCookie(w http.ResponseWriter, r *http.Request, id string) {
	http.SetCookie(w, s.ssoCookieFor(r, id))
	s.clearLegacy(w, r, ssoCookie, ssoCookiePath)
}

// ssoStart begins an SSO sign-in: GET /auth/sso/start?return=/path. The core
// draws the state, the nonce and the PKCE verifier and keeps them (bounded,
// 10 min, used once); the addon builds the provider's address. The browser
// comes here by a click: every error sends it back to the sign-in page
// with a short code the page explains (ssoFail), never a JSON page
// (owner's decision, 2026-11-27).
func (s *Server) ssoStart(w http.ResponseWriter, r *http.Request) {
	el := s.externalLogin()
	if el == nil {
		ssoFail(w, r, "off")
		return
	}
	client := s.clientIP(r)
	key := limitIP(client)
	if ok, _ := s.ssoByIP.Hit(key); !ok {
		ssoFail(w, r, "busy")
		return
	}
	redirect := s.ssoRedirectURL()
	if redirect == "" {
		s.logger.WarnContext(r.Context(), "sso sign-in start failed", "reason", "sso_needs_base_url")
		ssoFail(w, r, "config")
		return
	}
	// The issuer of the settings, kept with the sign-in: the identity must
	// come back from exactly this one (directory.SameIssuer).
	issuer := el.Issuer()
	if issuer == "" {
		ssoFail(w, r, "unavailable")
		return
	}
	state, err1 := directory.RandomToken()
	nonce, err2 := directory.RandomToken()
	verifier, err3 := directory.RandomToken()
	if err := errors.Join(err1, err2, err3); err != nil {
		s.logger.ErrorContext(r.Context(), "sso sign-in start failed", "error", err.Error())
		ssoFail(w, r, "failed")
		return
	}
	// Begin first: a provider that does not answer leaves nothing in the
	// table of sign-ins in flight.
	sum := sha256.Sum256([]byte(verifier))
	authURL, err := el.Begin(r.Context(), addon.LoginStart{State: state, Nonce: nonce,
		Challenge: base64.RawURLEncoding.EncodeToString(sum[:]), RedirectURL: redirect})
	if err != nil {
		s.logger.WarnContext(r.Context(), "sso sign-in start failed", "reason", addon.SSORefusalOf(err))
		ssoFail(w, r, "unavailable")
		return
	}
	id, err := s.ssoPending.Put(key, limitNet(client), directory.Pending{State: state, Nonce: nonce, Verifier: verifier, Issuer: issuer,
		Return: directory.SafeReturn(r.URL.Query().Get("return")), RedirectURL: redirect})
	if err != nil {
		s.logger.ErrorContext(r.Context(), "sso sign-in start failed", "error", err.Error())
		ssoFail(w, r, "failed")
		return
	}
	s.setSSOCookie(w, r, id)
	http.Redirect(w, r, authURL, http.StatusFound)
}

// ssoInfo answers GET /auth/sso, public: whether the sign-in page shows the
// SSO button, and its text (directory.PublicSSOOf), limited per address like
// the other public sign-in routes.
func (s *Server) ssoInfo(w http.ResponseWriter, r *http.Request) {
	if ok, wait := s.ssoInfoByIP.Hit(limitIP(s.clientIP(r))); !ok {
		writeRateLimited(w, wait)
		return
	}
	// The sign-in page keeps this answer (and asks again at most once a
	// minute): the answer of the last success outlives a 429 or a failure
	// (owner's decision, 2026-11-26).
	w.Header().Set("Cache-Control", "private, max-age=60")
	writeJSON(w, http.StatusOK, s.ssoPublic())
}

// ssoRedirectURL is the address the provider sends the browser back to, from
// Orrby's address in effect (read once), never from Host; "" without an
// http(s) address: single sign-on then cannot start. A sign-in keeps it
// (directory.Pending.RedirectURL) and ends with it, even if the address
// changed meanwhile: the provider asks for the same one (#95).
func (s *Server) ssoRedirectURL() string {
	base := s.baseURL()
	if !strings.HasPrefix(base, "https://") && !strings.HasPrefix(base, "http://") {
		return ""
	}
	return strings.TrimRight(base, "/") + ssoCallback
}

// ssoFail sends the browser back to the sign-in page with a reason the page
// shows: "failed" for every refusal (it tells nothing about the account),
// "unavailable" when the provider did not answer, "busy"; at the start
// also "off" (no single sign-on) and "config" (no address of Orrby, neither
// saved in Administration > Security nor ORRBY_BASE_URL).
func ssoFail(w http.ResponseWriter, r *http.Request, reason string) {
	http.Redirect(w, r, "/login?sso="+reason, http.StatusFound)
}

// ssoCallback ends an SSO sign-in: GET /auth/sso/callback?state=&code=.
func (s *Server) ssoCallback(w http.ResponseWriter, r *http.Request) {
	el := s.externalLogin()
	if el == nil {
		writeError(w, http.StatusNotFound, "not_found", "Single sign-on is not set up.")
		return
	}
	ip := limitIP(s.clientIP(r))
	s.setSSOCookie(w, r, "")
	// The same rule as the start: per address, an IPv6 one by its /64.
	if ok, _ := s.ssoCallbackByIP.Hit(ip); !ok {
		ssoFail(w, r, "busy")
		return
	}
	// Over https the __Host- name only (#329, currentCookieValue).
	pending := currentCookieValue(r, ssoCookie, s.secureCookies(r))
	if pending == "" {
		ssoFail(w, r, "failed")
		return
	}
	qs := r.URL.Query()
	p, ok := s.ssoPending.Take(pending, qs.Get("state"))
	if !ok {
		ssoFail(w, r, "failed")
		return
	}
	// A link started from the account page (finishSSOLink) comes back
	// there, whatever happens; a confirmation (#329) to the page it
	// started from.
	fail := ssoFail
	switch {
	case p.Confirm:
		fail = ssoConfirmBack(p.Return)
	case p.LinkUser != 0:
		fail = ssoLinkBack
	}
	if qs.Get("error") != "" || qs.Get("code") == "" {
		fail(w, r, "failed")
		return
	}
	ctx := r.Context()
	// The address of the start, never the one in effect now (#95).
	id, err := el.Finish(ctx, addon.LoginFinish{Code: qs.Get("code"), Verifier: p.Verifier, Nonce: p.Nonce,
		RedirectURL: p.RedirectURL})
	if err != nil {
		s.ssoRefused(r, addon.SSORefusalOf(err), err, nil)
		if !errors.Is(err, addon.ErrDirectoryUnavailable) {
			fail(w, r, "failed")
			return
		}
		fail(w, r, "unavailable")
		return
	}
	// A refusal by the SSO's gate is written once it is decided (owner's
	// decision, 2026-12-15), an Entra ID account passing the sync's gate
	// instead: a sign-in's by ssoAccount, a confirmation's by
	// finishSSOConfirm. A link writes it here, as before.
	signIn := !p.Confirm && p.LinkUser == 0
	if !id.Allowed && !signIn && !p.Confirm {
		s.ssoRefused(r, cmp.Or(id.Refusal, addon.SSORefusalAccessGroup), nil, &id)
	}
	if !directory.SameNonce(p.Nonce, id.Nonce) || id.Subject == "" ||
		!directory.SameIssuer(p.Issuer, id.Issuer) || !directory.SameIssuer(el.Issuer(), id.Issuer) {
		if !id.Allowed && (signIn || p.Confirm) {
			s.ssoRefused(r, cmp.Or(id.Refusal, addon.SSORefusalAccessGroup), nil, &id)
		}
		fail(w, r, "failed")
		return
	}
	if p.Confirm {
		s.finishSSOConfirm(w, r, p, id)
		return
	}
	if p.LinkUser != 0 {
		s.finishSSOLink(w, r, p, id)
		return
	}
	user, err := s.ssoAccount(r, id)
	if errors.Is(err, errSSOToLink) {
		s.ssoRefused(r, ssoRefusalToLink, nil, &id)
	}
	if errors.Is(err, errSSORefused) {
		ssoFail(w, r, "failed")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// Orrby's two-step sign-in, as for a password, unless the administrator
	// trusts the provider's and the token says it asked for one (off by
	// default; the setting comes with the sso addon).
	on, err := hasTwoFactor(ctx, s.q, user.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if on && !directory.ProviderDidMFA(false, id.AMR) {
		token, err := s.challenges.add(s.now(), &challenge{userID: user.ID, codeKey: codeLimitKey(user.ID, ""), viaSSO: true,
			ssoIssuer: id.Issuer, ssoSubject: id.Subject})
		if errors.Is(err, errChallengesFull) {
			ssoFail(w, r, "busy")
			return
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		// In the fragment: never sent to a server nor written to a log.
		http.Redirect(w, r, "/login#sso2fa="+token, http.StatusFound)
		return
	}
	known, err := s.knownLogins(ctx, s.q, user.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	device := s.knownDevice(known, r, user.ID)
	// Nothing was typed here: the session is confirmed only by a sign-in
	// the provider says it just made (#329, ssoSignInConfirmedAt). The
	// code step above (Orrby's two-step sign-in) confirms through finishLogin.
	confirmedAt := ssoSignInConfirmedAt(id.AuthTime, s.now())
	cookie, device, err := s.openSession(r, user, signInProof{issuer: id.Issuer, subject: id.Subject}, known, ip, device, false,
		confirmedAt, func(ctx context.Context, q *store.Queries) error {
			u, err := q.GetUserByID(ctx, user.ID)
			if err != nil || u.Disabled {
				return errSSORefused
			}
			if on, err := hasTwoFactor(ctx, q, user.ID); err != nil || on {
				return errors.Join(err, errSSORefused)
			}
			return nil
		})
	// errAccountChanged: the identity was unlinked, or the account
	// disabled, during the callback (#329).
	if errors.Is(err, errSSORefused) || errors.Is(err, errAccountChanged) {
		ssoFail(w, r, "failed")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.setSessionCookie(w, r, cookie)
	s.setDeviceCookie(w, r, user.ID, device.token)
	http.Redirect(w, r, p.Return, http.StatusFound)
}

var errSSORefused = errors.New("sso sign-in refused")

// errSSOToLink: the identity's name is taken or reserved; the sign-in is
// refused and left "To link" (ssoAccount).
var errSSOToLink = fmt.Errorf("%w: name to link", errSSORefused)

// ssoRefusalToLink is the journal's reason of errSSOToLink.
const ssoRefusalToLink = "to_link"

// ssoRefused writes the reason an SSO sign-in was refused, a short code
// (addon.SSORefusal*), to the log and the journal (directory.sso_refused),
// for the administrator to see why. Never the token nor the secret: err
// goes to the log only, and the addon's errors carry neither. Only a
// sign-in that came back with a valid state gets here, so the starts'
// limit bounds these lines. id, when the token was valid, names the
// person refused (ssoRefusedName) for the administrator to know who.
func (s *Server) ssoRefused(r *http.Request, reason string, err error, id *addon.Identity) {
	ctx := r.Context()
	details := map[string]any{"reason": reason}
	name := ssoRefusedName(id)
	if name == "" && id != nil {
		// The name as the provider gives it (a guest's UPN, which makes no
		// account name), with the rule of an e-mail below.
		name = printable(id.Claimed)
	}
	if name != "" {
		details["name"] = name
	}
	if err != nil {
		s.logger.WarnContext(ctx, "sso sign-in refused", "reason", reason, "error", err.Error())
	} else {
		s.logger.WarnContext(ctx, "sso sign-in refused", "reason", reason)
	}
	if err := s.withTx(ctx, func(q *store.Queries) error {
		return s.audit(ctx, q, r, audit.Event{Action: audit.DirectorySSORefused, Details: details})
	}); err != nil {
		s.logger.ErrorContext(ctx, "journal the sso refusal", "error", err.Error())
	}
}

// ssoRefusedName is the name a refusal's journal line gives the person, and the name a linked identity shows: the
// token's user name when it makes an account name, else its e-mail when it
// is short and printable; "" otherwise (or without a valid token). A plain,
// bounded value: the token is the provider's word, shown to an
// administrator.
func ssoRefusedName(id *addon.Identity) string {
	if id == nil {
		return ""
	}
	if name, ok := directory.NormalizeName(id.Username); ok {
		return name
	}
	return printable(id.Email)
}

// printable is s when it is at most 128 bytes of visible ASCII, "" otherwise.
// Anything else (invisible fillers, variation selectors, look-alike
// letters) could pass for another name in the journal.
func printable(s string) string {
	if s != "" && len(s) <= 128 && !strings.ContainsFunc(s, func(r rune) bool { return r < 0x21 || r > 0x7e }) {
		return s
	}
	return ""
}

// ssoAccount finds the account of a verified identity, by (issuer,
// subject) only, or creates one (source oidc, never an administrator);
// a taken name is recorded "To link" and refused. An identity no account
// links yet may be linked to an Entra ID account by its oid
// (entraAutoLink, owner's decision, 2026-12-15). A refused sign-in is
// written to the journal once (directory.sso_refused).
func (s *Server) ssoAccount(r *http.Request, id addon.Identity) (store.User, error) {
	ctx := r.Context()
	var user store.User
	conflict := false
	refusal := ""
	gate := s.entraGate()
	err := s.withTx(ctx, func(q *store.Queries) error {
		refusal = ""
		linked, err := q.GetUserByIdentity(ctx, store.GetUserByIdentityParams{Issuer: id.Issuer, Subject: id.Subject})
		var la *directory.Account
		switch {
		case err == nil:
			a := directory.AccountOf(linked)
			la = &a
		case !errors.Is(err, sql.ErrNoRows):
			return err
		default:
			u, out, err := s.entraAutoLink(ctx, q, r, id)
			switch {
			case err != nil:
				return err
			case out.Linked:
				user = u
				return nil
			case out.Refusal != "":
				refusal = "entra_" + out.Refusal
				return errSSORefused
			}
		}
		name, _ := directory.NormalizeName(id.Username)
		holder, err := q.GetUserByUsername(ctx, name)
		taken := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		now := s.now().Unix()
		switch directory.DecideSSO(id, la, taken, gate) {
		case directory.SSOSignIn:
			user = linked
			return q.TouchUserIdentity(ctx, store.TouchUserIdentityParams{
				LastUsedAt: sql.NullInt64{Int64: now, Valid: true}, Issuer: id.Issuer, Subject: id.Subject})
		case directory.SSOCreate:
			user, err = q.CreateSSOUser(ctx, store.CreateSSOUserParams{Username: name,
				ExternalID:  sql.NullString{String: directory.OIDCExternalID(id.Issuer, id.Subject), Valid: true},
				DisplayName: nullStr(boundedText(id.DisplayName, 256)), Email: nullStr(boundedText(id.Email, 320))})
			if err != nil {
				return err
			}
			if err := q.CreateUserIdentity(ctx, store.CreateUserIdentityParams{UserID: user.ID, Issuer: id.Issuer,
				Subject: id.Subject, CreatedAt: now, Name: nullStr(ssoRefusedName(&id))}); err != nil {
				return err
			}
			if err := accounts.AfterCreate(ctx, q, user.ID, user.Username, s.now()); err != nil {
				return err
			}
			return s.audit(ctx, q, r, audit.Event{Action: audit.UserCreate, Target: userTarget(user)})
		case directory.SSOConflict:
			// A reserved name is a conflict without a local account,
			// even when one holds it (the local "admin"): the page only
			// offers "Ignore" (owner's decision, 2026-11-26).
			if err := q.UpsertDirectoryConflict(ctx, store.UpsertDirectoryConflictParams{Kind: "user",
				Source: directory.SourceOIDC, ExternalID: directory.OIDCExternalID(id.Issuer, id.Subject),
				WantedName: name, LocalID: sql.NullInt64{Int64: holder.ID, Valid: taken && !directory.ReservedName(name)}, FoundAt: now,
				// An SSO row's kind reads ldap, with no meaning (migration 43).
				DirectoryKind: directory.KindLDAP}); err != nil {
				return err
			}
			conflict = true // committed, then refused
			return nil
		default:
			if code := directory.EntraSSORefusal(id, la, gate); code != "" {
				refusal = "entra_" + code
			} else if !id.Allowed {
				refusal = cmp.Or(id.Refusal, addon.SSORefusalAccessGroup)
			}
			return errSSORefused
		}
	})
	if errors.Is(err, errSSORefused) && refusal != "" {
		s.ssoRefused(r, refusal, nil, &id)
	}
	if err == nil && conflict {
		return store.User{}, errSSOToLink
	}
	return user, err
}

func boundedText(s string, limit int) string {
	if len(s) > limit || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return ""
	}
	return s
}

// directoryConflictJSON is one row of the "To link" list.
type directoryConflictJSON struct {
	ID         int64  `json:"id"`
	Kind       string `json:"kind"`
	Source     string `json:"source"`
	WantedName string `json:"wantedName"`
	// Local is the account or group that holds the name (null once gone).
	Local   *conflictLocalJSON `json:"local"`
	FoundAt string             `json:"foundAt"`
	Ignored bool               `json:"ignored"`
	// DirectoryKind is the kind of directory of a directory's row ("ldap",
	// "entra"), absent for an SSO row; Guest and Origin an Entra ID
	// guest's row and the mail its name came from.
	DirectoryKind string `json:"directoryKind,omitempty"`
	Guest         bool   `json:"guest,omitempty"`
	Origin        string `json:"origin,omitempty"`
	// SIDTaken: the directory entry was not created because Local, another
	// directory account or group, already carries its SID; Link and Rename
	// cannot help (directory.SIDTaken, #9).
	SIDTaken bool `json:"sidTaken"`
}

type conflictLocalJSON struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	IsAdmin bool   `json:"isAdmin"`
	// Source is the account's: "local", or "oidc" for one the SSO created
	// (linking it erases its SSO identities). Absent for a group.
	Source string `json:"source,omitempty"`
	// Directory: it already is the directory's (a sync made it), so Link
	// always answers 409 conflict_stale (directory.HeldByDirectory, #9).
	Directory bool `json:"directory"`
	// DirectoryKind is the account's kind of directory when its source is
	// ldap.
	DirectoryKind string `json:"directoryKind,omitempty"`
}

func (s *Server) directoryRoutes(r chi.Router) {
	r.Get("/directory/conflicts", s.listDirectoryConflicts)
	r.Post("/directory/conflicts/{id}/link", s.linkDirectoryConflict)
	r.Post("/directory/conflicts/{id}/rename", s.renameDirectoryConflict)
	r.Post("/directory/conflicts/{id}/ignore", s.ignoreDirectoryConflict)
	r.Get("/directory/sync/held", s.getHeldSync)
	r.Post("/directory/sync/held/apply", s.applyHeldSync)
}

// syncReportJSON is addon.SyncReport for the pages (DirectorySyncReport).
type syncReportJSON struct {
	Held           bool     `json:"held"`
	HeldFor        []string `json:"heldFor"`
	WouldDisable   int      `json:"wouldDisable"`
	Rejected       int      `json:"rejected"`
	AdminsGranted  int      `json:"adminsGranted"`
	AdminsRevoked  int      `json:"adminsRevoked"`
	MembersRemoved int      `json:"membersRemoved"`
	Created        int      `json:"created"`
	Updated        int      `json:"updated"`
	Disabled       int      `json:"disabled"`
	Reenabled      int      `json:"reenabled"`
	Missing        int      `json:"missing"`
	Conflicts      int      `json:"conflicts"`
	GroupsCreated  int      `json:"groupsCreated"`
	GroupsUpdated  int      `json:"groupsUpdated"`
}

func syncReportOf(r addon.SyncReport) syncReportJSON {
	j := syncReportJSON(r)
	if j.HeldFor == nil {
		j.HeldFor = []string{}
	}
	return j
}

func heldAt(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// getHeldSync is the sync the brake held: GET /admin/directory/sync/held.
func (s *Server) getHeldSync(w http.ResponseWriter, _ *http.Request) {
	h, ok := s.dirHeld.Get()
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"held": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"held": map[string]any{"heldAt": heldAt(h.At), "report": syncReportOf(h.Report),
		"kind": cmp.Or(h.Kind, directory.KindLDAP)}})
}

type applyHeldRequest struct {
	HeldAt string `json:"heldAt"`
}

// applyHeldSync is "Apply anyway": POST /admin/directory/sync/held/apply
// {heldAt}. The core's decision on an administrator's session (tokens are
// refused on /admin/directory), never the addon's; written to the journal.
// heldAt must be the held sync the administrator saw.
func (s *Server) applyHeldSync(w http.ResponseWriter, r *http.Request) {
	var req applyHeldRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	at, err := time.Parse(time.RFC3339Nano, req.HeldAt)
	if err != nil {
		at = time.Time{}
	}
	h, found, same := s.dirHeld.Take(at)
	switch {
	case !found:
		writeError(w, http.StatusNotFound, "not_found", "No sync is held.")
		return
	case !same:
		s.writeTxError(w, r, errConflictStale)
		return
	}
	ctx := r.Context()
	kind := cmp.Or(h.Kind, directory.KindLDAP)
	// A held sync applies only while its directory is added (owner's
	// decision, 2026-12-15): an Entra ID one only to the tenant set now (the
	// addon removed, in error, or set for another tenant since refuses it);
	// an LDAP one only while the AD/LDAP directory is added, never once
	// Entra ID took its place: no sync would follow the accounts it makes.
	removed := false
	if kind == directory.KindEntra {
		g := s.entraLinkTenant()
		removed = g == "" || !strings.EqualFold(g, h.Snapshot.TenantID)
	} else {
		removed = s.passwordVerifier() == nil || s.directoryKindAdded() != directory.KindLDAP
	}
	if removed {
		s.dirHeld.Restore(h)
		s.writeTxError(w, r, errDirectoryRemoved)
		return
	}
	now := s.now()
	rep, err := s.applySync(ctx, kind, h.Snapshot, now, true)
	if err == nil {
		err = s.withTx(ctx, func(q *store.Queries) error {
			return s.audit(ctx, q, r, audit.Event{Action: audit.DirectorySyncForced,
				Details: map[string]any{"reason": strings.Join(h.Report.HeldFor, ","), "count": rep.Disabled}})
		})
	}
	if err != nil {
		s.dirHeld.Restore(h)
		s.internalError(w, r, err)
		return
	}
	// The addon's history of syncs shows this one too (an addon without a
	// history, or none added, is skipped).
	if v, ok := s.dirAddons.PasswordVerifier(); ok {
		if rec, ok := v.(addon.SyncRecorder); ok {
			rec.RecordAppliedSync(now, rep)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"report": syncReportOf(rep)})
}

// linkedDetails are the details of directory.conflict_linked: the name, and
// (count) how many SSO identities the account lost when it was one the SSO
// created.
func linkedDetails(name string, unlinked int64) map[string]any {
	d := map[string]any{"name": name}
	if unlinked > 0 {
		d["count"] = unlinked
	}
	return d
}

func (s *Server) listDirectoryConflicts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rows, err := s.q.ListDirectoryConflicts(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]directoryConflictJSON, 0, len(rows))
	for _, c := range rows {
		j := directoryConflictJSON{ID: c.ID, Kind: c.Kind, Source: c.Source, WantedName: c.WantedName,
			FoundAt: isoTime(c.FoundAt), Ignored: c.IgnoredAt.Valid, Guest: c.Guest == 1, Origin: c.Origin}
		if c.Source == directory.SourceLDAP {
			j.DirectoryKind = c.DirectoryKind
		}
		if c.LocalID.Valid {
			var h directory.Holder
			if c.Kind == "user" {
				if u, err := s.q.GetUserByID(ctx, c.LocalID.Int64); err == nil {
					j.Local = &conflictLocalJSON{ID: u.ID, Name: u.Username, IsAdmin: u.IsAdmin, Source: u.Source}
					if u.Source == directory.SourceLDAP {
						j.Local.DirectoryKind = u.DirectoryKind
					}
					h = directory.Holder{Name: u.Username, Source: u.Source, HasSID: u.DirectorySid.String != ""}
				}
			} else if g, err := s.q.GetGroup(ctx, c.LocalID.Int64); err == nil {
				j.Local = &conflictLocalJSON{ID: g.ID, Name: g.Name}
				h = directory.Holder{Name: g.Name, Source: g.Source, HasSID: g.DirectorySid.String != ""}
			}
			if j.Local != nil {
				j.Local.Directory = directory.HeldByDirectory(h)
				j.SIDTaken = directory.SIDTaken(c.WantedName, h)
			}
		}
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, map[string]any{"conflicts": out})
}

func conflictID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id, err == nil && id > 0
}

type linkConflictRequest struct {
	ConfirmName string `json:"confirmName"`
}

// linkDirectoryConflict links the local account (or group) that holds the
// name to the directory's (an account the SSO created too, which keeps its
// identity in user_identities): the account becomes a directory account, its
// password is erased (a directory account never has one here), its files
// and rights stay. Never the last rescue administrator; another
// administrator only with its name typed.
func (s *Server) linkDirectoryConflict(w http.ResponseWriter, r *http.Request) {
	id, ok := conflictID(r)
	if !ok {
		s.writeTxError(w, r, errConflictNotFound)
		return
	}
	var req linkConflictRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	actor := currentSession(r).user
	err := s.withSQLTx(ctx, func(tx *sql.Tx, q *store.Queries) error {
		c, err := q.GetDirectoryConflict(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return errConflictNotFound
		}
		if err != nil {
			return err
		}
		if c.Source != directory.SourceLDAP {
			return errLinkFromSettings
		}
		// A row of a kind of directory that is not the one added: linking
		// it would make an account that no sync connects (owner's decision,
		// 2026-12-15). Rename and Ignore stay.
		// Entra ID added but in error or stopping counts as added: its rows
		// wait for it to run again, the LDAP ones stay refused.
		if c.DirectoryKind != s.directoryKindAdded() ||
			(c.DirectoryKind == directory.KindEntra && s.entraLinker() == nil) {
			return errDirectoryRemoved
		}
		if !c.LocalID.Valid {
			return errConflictStale
		}
		ext := sql.NullString{String: c.ExternalID, Valid: true}
		if c.Kind == "group" {
			// The group must still hold the conflict's name (F2).
			if g, err := q.GetGroup(ctx, c.LocalID.Int64); err != nil || !directory.SameName(c.WantedName, g.Name) {
				return errConflictStale
			}
			n, err := q.LinkLocalGroup(ctx, store.LinkLocalGroupParams{DirectoryKind: c.DirectoryKind, ExternalID: ext, ID: c.LocalID.Int64})
			if err != nil {
				return err
			}
			if n == 0 {
				return errConflictStale
			}
		} else {
			// A local account, or one the SSO created: the same person by two
			// ways (plan §1.7.8). Never another directory's account.
			target, err := q.GetUserByID(ctx, c.LocalID.Int64)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && !directory.LinkableToDirectory(target.Source)) {
				return errConflictStale
			}
			if err != nil {
				return err
			}
			// Renamed since the conflict was found: the account is no
			// longer the one that held the name (F2).
			if !directory.SameName(c.WantedName, target.Username) {
				return errConflictStale
			}
			if _, err := q.GetDirectoryUserByExternalID(ctx, store.GetDirectoryUserByExternalIDParams{
				Source: directory.SourceLDAP, ExternalID: ext}); err == nil {
				return errConflictStale
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			// #329: an account being deleted is not linked meanwhile, nor by
			// an account being deleted; the rescue administrators the
			// deletions under way take count as gone (as guardUserChange).
			running := s.deletions.list(nil)
			if deletionBlocks(running, actor.ID, target.ID) {
				return errDeletionRunning
			}
			pending, err := pendingAccounts(ctx, q, running)
			if err != nil {
				return err
			}
			rescue, err := q.CountRescueAdmins(ctx)
			if err != nil {
				return err
			}
			_, rescue = countsLeft(0, rescue, target.ID, pending)
			before := directory.AccountOf(target)
			after := before
			after.Source, after.Kind, after.HasPassword = directory.SourceLDAP, c.DirectoryKind, false
			if !directory.KeepsRescueAdmin(rescue, before, &after) {
				return errRescueAdmin
			}
			// A guest chose the mail its name comes from: never an
			// administrator's account (owner's decision, 2026-12-15).
			if target.IsAdmin && c.Guest == 1 {
				return errGuestAdmin
			}
			if target.IsAdmin && req.ConfirmName != target.Username {
				return errConfirmName
			}
			if _, err := q.LinkLocalUser(ctx, store.LinkLocalUserParams{Source: directory.SourceLDAP,
				DirectoryKind: c.DirectoryKind, ExternalID: ext, ID: target.ID}); err != nil {
				return err
			}
			// An account the SSO created loses its SSO identities: whoever
			// signed in through them is not shown to be the directory's
			// person. The person links theirs from their account, with
			// their directory password (owner's decision, 2026-11-27).
			// No unique (user, issuer) index: the transactions are
			// BEGIN IMMEDIATE and finishSSOLink checks IssuerLinked in its
			// own, which is enough. Linked to an Entra ID row, every SSO identity goes, a local
			// account's too: the sync's own one is linked by its oid at the
			// next sign-in, and nobody else's identity stays on it.
			var unlinked int64
			if target.Source == directory.SourceOIDC || c.DirectoryKind == directory.KindEntra {
				if unlinked, err = q.DeleteUserIdentities(ctx, target.ID); err != nil {
					return err
				}
			}
			// Whoever held the local account before signs in again, as the
			// directory's person (F3): sessions, tokens and known places go.
			if err := s.gate.EndSessions(ctx, tx, inflight.Scope{UserID: target.ID, Tokens: true}); err != nil {
				return err
			}
			if err := revokeUserTokens(ctx, q, target.ID, s.now()); err != nil {
				return err
			}
			if _, err := q.DeleteUserKnownLogins(ctx, store.DeleteUserKnownLoginsParams{UserID: target.ID}); err != nil {
				return err
			}
			if err := s.audit(ctx, q, r, audit.Event{Action: audit.DirectoryConflictLinked, Target: userTarget(target),
				Details: linkedDetails(c.WantedName, unlinked)}); err != nil {
				return err
			}
		}
		_, err = q.DeleteDirectoryConflict(ctx, id)
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type renameConflictRequest struct {
	Name string `json:"name"`
}

// renameDirectoryConflict renames the local account or group that holds the
// name; the next sync creates the directory's under the freed name.
func (s *Server) renameDirectoryConflict(w http.ResponseWriter, r *http.Request) {
	id, ok := conflictID(r)
	if !ok {
		s.writeTxError(w, r, errConflictNotFound)
		return
	}
	var req renameConflictRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	err := s.withTx(ctx, func(q *store.Queries) error {
		c, err := q.GetDirectoryConflict(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return errConflictNotFound
		}
		if err != nil {
			return err
		}
		if !c.LocalID.Valid {
			return errConflictStale
		}
		bad := &apiError{status: http.StatusBadRequest, code: "validation_failed", message: "Choose another name.",
			fields: map[string]string{"name": auth.FieldInvalid}}
		var n int64
		if c.Kind == "user" {
			if code := auth.ValidateUsername(req.Name); code != "" {
				bad.fields["name"] = code
				return bad
			}
			if _, err := q.GetUserByUsername(ctx, req.Name); err == nil {
				return bad
			}
			n, err = q.RenameUser(ctx, store.RenameUserParams{Username: req.Name, ID: c.LocalID.Int64})
			if err == nil && n > 0 {
				err = s.audit(ctx, q, r, audit.Event{Action: audit.UserUpdate,
					Target:  audit.Target{Kind: audit.TargetUser, ID: strconv.FormatInt(c.LocalID.Int64, 10), Label: req.Name},
					Details: map[string]any{"old_name": c.WantedName, "new_name": req.Name}})
			}
		} else {
			name := strings.TrimSpace(req.Name)
			if name == "" || len(name) > 128 || boundedText(name, 128) == "" {
				return bad
			}
			if _, err := q.GetGroupByName(ctx, name); err == nil {
				return bad
			}
			n, err = q.RenameGroupAny(ctx, store.RenameGroupAnyParams{Name: name, ID: c.LocalID.Int64})
			if err == nil && n > 0 {
				err = s.audit(ctx, q, r, audit.Event{Action: audit.GroupRename,
					Target:  audit.Target{Kind: audit.TargetGroup, ID: strconv.FormatInt(c.LocalID.Int64, 10), Label: name},
					Details: map[string]any{"old_name": c.WantedName, "new_name": name}})
			}
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return errConflictStale
		}
		_, err = q.DeleteDirectoryConflict(ctx, id)
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ignoreDirectoryConflict leaves the directory's account out of the syncs.
func (s *Server) ignoreDirectoryConflict(w http.ResponseWriter, r *http.Request) {
	id, ok := conflictID(r)
	if !ok {
		s.writeTxError(w, r, errConflictNotFound)
		return
	}
	ctx := r.Context()
	err := s.withTx(ctx, func(q *store.Queries) error {
		c, err := q.GetDirectoryConflict(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return errConflictNotFound
		}
		if err != nil {
			return err
		}
		n, err := q.IgnoreDirectoryConflict(ctx, store.IgnoreDirectoryConflictParams{
			IgnoredAt: sql.NullInt64{Int64: s.now().Unix(), Valid: true}, ID: id})
		if err != nil {
			return err
		}
		if n == 0 {
			return errConflictNotFound
		}
		return s.audit(ctx, q, r, audit.Event{Action: audit.DirectoryConflictIgnored,
			Details: map[string]any{"name": c.WantedName, "kind": c.Kind}})
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
