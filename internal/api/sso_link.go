package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/directory"
)

// The link of one's SSO identity, from the account page (plan §1.7.5;
// owner's decision, 2026-11-27). The routes sit under /account, which an
// API token never reaches (tokenRefusedPrefixes), and the writes behind
// checkOrigin like every other. The decision itself is the core's
// (directory.DecideLink); these routes only read and write.

// accountSSOPage is where a link comes back: the account page, with
// ?sso=<code> for its message.
const accountSSOPage = "/account"

func (s *Server) accountSSORoutes(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(s.requireUser)
		r.Get("/account/sso", s.accountSSO)
		r.Post("/account/sso/link", s.startSSOLink)
		r.Post("/account/sso/unlink", s.unlinkSSO)
	})
}

// accountSSOJSON answers GET /account/sso.
type accountSSOJSON struct {
	// Enabled: single sign-on is open; the section shows only then.
	Enabled bool   `json:"enabled"`
	Label   string `json:"label"`
	Linked  bool   `json:"linked"`
	// LinkedAt is when the identity was linked (absent when not), and
	// Identity the name the provider gave it then (absent when it gave no
	// usable one): the person checks that it is theirs.
	LinkedAt string `json:"linkedAt,omitempty"`
	Identity string `json:"identity,omitempty"`
	// CanLink, CanUnlink: what the section offers (an account the SSO
	// created does neither).
	CanLink   bool `json:"canLink"`
	CanUnlink bool `json:"canUnlink"`
	// NeedsCode: two-step sign-in is on, the link asks a code.
	NeedsCode bool `json:"needsCode"`
	// PasswordOff: the administrator's option (#325) applies to this
	// account once linked: linked, it signs in through the provider only,
	// and cannot unlink (CanUnlink is then false).
	PasswordOff bool `json:"passwordOff"`
}

// ssoIssuer is the issuer of the open single sign-on, "" when it is off.
func (s *Server) ssoIssuer() string {
	el := s.externalLogin()
	if !directory.PublicSSOOf(el, s.entraGate().Open).Enabled {
		return ""
	}
	return el.Issuer()
}

// identityOf is the account's identity of issuer, if any.
func identityOf(ctx context.Context, q *store.Queries, userID int64, issuer string) (store.UserIdentity, bool, error) {
	i, err := q.GetUserIdentityOfIssuer(ctx, store.GetUserIdentityOfIssuerParams{UserID: userID, Issuer: issuer})
	if errors.Is(err, sql.ErrNoRows) {
		return i, false, nil
	}
	return i, err == nil, err
}

func (s *Server) accountSSO(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := currentSession(r).user
	info := s.ssoPublic()
	out := accountSSOJSON{Enabled: info.Enabled, Label: info.Label}
	if issuer := s.ssoIssuer(); issuer != "" {
		idn, linked, err := identityOf(ctx, s.q, user.ID, issuer)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		on, err := hasTwoFactor(ctx, s.q, user.ID)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		out.Linked, out.NeedsCode = linked, on
		if linked {
			out.LinkedAt = isoTime(idn.CreatedAt)
			out.Identity = idn.Name.String
		}
		out.CanLink = directory.LinkStartRefusal(user.Source, user.DirectoryKind, linked) == ""
		out.PasswordOff = directory.SSORequired(directory.LinkedNoPasswordOf(s.externalLogin(), s.entraGate().Open), true,
			directory.AccountOf(user))
		out.CanUnlink = directory.UnlinkRefusal(user.Source, user.DirectoryKind, linked) == "" &&
			!directory.SSORequired(out.PasswordOff, linked, directory.AccountOf(user))
	}
	writeJSON(w, http.StatusOK, out)
}

type ssoLinkRequest struct {
	Password string `json:"password"`
	Code     string `json:"code"`
}

var (
	errSSOOff     = &apiError{status: http.StatusNotFound, code: "sso_off", message: "Single sign-on is not on."}
	errSSOAccount = &apiError{status: http.StatusConflict, code: directory.LinkSSOAccount,
		message: "This account signs in through single sign-on only: its identity stays linked."}
	errEntraAccount = &apiError{status: http.StatusConflict, code: directory.LinkEntraAccount,
		message: "Your account links itself the first time you sign in through Entra ID."}
	errAlreadyLinked = &apiError{status: http.StatusConflict, code: directory.LinkAlreadyLinked,
		message: "This account is already linked to the provider: unlink it first."}
	errNotLinked = &apiError{status: http.StatusConflict, code: directory.LinkNotLinked,
		message: "This account is not linked to the provider."}
	errSSORequired = &apiError{status: http.StatusForbidden, code: directory.SSORequiredCode,
		message: "This account signs in through single sign-on."}
)

// ssoRequired reports whether the right password of user is refused by
// the SSO addon's option (#325; directory.SSORequired): the identity of the
// running provider is read only when the option holds.
func (s *Server) ssoRequired(ctx context.Context, q *store.Queries, user store.User) (bool, error) {
	el := s.externalLogin()
	on := directory.LinkedNoPasswordOf(el, s.entraGate().Open)
	if !on {
		return false, nil
	}
	_, linked, err := identityOf(ctx, q, user.ID, el.Issuer())
	if err != nil {
		return false, err
	}
	return directory.SSORequired(on, linked, directory.AccountOf(user)), nil
}

func linkRefusalError(code string) error {
	switch code {
	case directory.LinkSSOAccount:
		return errSSOAccount
	case directory.LinkEntraAccount:
		return errEntraAccount
	case directory.LinkAlreadyLinked:
		return errAlreadyLinked
	case directory.LinkNotLinked:
		return errNotLinked
	}
	return nil
}

// startSSOLink answers POST /account/sso/link {password, code}: with the
// account's password (checked as reauth does: locally, or by the directory
// for a directory account) and its code when two-step sign-in is on, it
// keeps a link in flight (LinkTTL) and answers {url} at the provider. The
// same per-address limit as an SSO sign-in's start (ssoByIP).
func (s *Server) startSSOLink(w http.ResponseWriter, r *http.Request) {
	var req ssoLinkRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	sess := currentSession(r)
	if sess.apiToken { // never: /account refuses tokens; kept as a second lock
		writeError(w, http.StatusForbidden, "forbidden", "A session links an identity, never a token.")
		return
	}
	user := sess.user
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
	_, linked, err := identityOf(ctx, s.q, user.ID, issuer)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if e := linkRefusalError(directory.LinkStartRefusal(user.Source, user.DirectoryKind, linked)); e != nil {
		s.writeTxError(w, r, e)
		return
	}
	if !s.reauth(w, r, req.Password) {
		return
	}
	on, err := hasTwoFactor(ctx, s.q, user.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if on && !s.accountCode(w, r, user.ID, req.Code) {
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
	// The provider is asked to sign the person in again: where someone
	// else is signed in (a shared computer), their identity must not be
	// linked silently (owner's decision, 2026-11-27).
	authURL, err := el.Begin(ctx, addon.LoginStart{State: state, Nonce: nonce,
		Challenge: base64.RawURLEncoding.EncodeToString(sum[:]), RedirectURL: redirect, ForceLogin: true})
	if err != nil {
		s.logger.WarnContext(ctx, "sso link start failed", "reason", addon.SSORefusalOf(err))
		writeDirectoryUnavailable(w)
		return
	}
	id, err := s.ssoPending.Put(key, limitNet(client), directory.Pending{State: state, Nonce: nonce, Verifier: verifier, Issuer: issuer,
		Return: accountSSOPage, LinkUser: user.ID, LinkSession: directory.SessionPrint(sess.tokenHash),
		LinkStamp: directory.CredentialStamp(user.PasswordHash.String), LinkStart: s.now(), RedirectURL: redirect})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.setSSOCookie(w, r, id)
	writeJSON(w, http.StatusOK, map[string]string{"url": authURL})
}

// ssoLinkBack sends the browser back to the account page with code.
func ssoLinkBack(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, accountSSOPage+"?sso="+code, http.StatusFound)
}

// finishSSOLink ends a link at /auth/sso/callback, once the token is
// verified (nonce and issuer included) exactly as for a sign-in. It never
// opens a session. The facts are read, decided (directory.DecideLink) and
// written in one transaction; a refusal is journaled (the access rule's
// already is, by the callback).
func (s *Server) finishSSOLink(w http.ResponseWriter, r *http.Request, p directory.Pending, id addon.Identity) {
	ctx := r.Context()
	var back directory.LinkReturn
	back.Identity = id
	sess := currentSession(r)
	decision, why := directory.LinkRefuse, directory.LinkRefusedSession
	if s.linkBeforeTxHook != nil {
		s.linkBeforeTxHook()
	}
	err := s.withTx(ctx, func(q *store.Queries) error {
		if sess != nil && !sess.apiToken {
			// The session must still be there now, not only when the
			// request came in.
			if _, err := q.GetSessionByTokenHash(ctx, store.GetSessionByTokenHashParams{
				TokenHash: sess.tokenHash, Now: s.now().Unix()}); err == nil {
				back.Session, back.SessionUser = directory.SessionPrint(sess.tokenHash), sess.user.ID
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		u, err := q.GetUserByID(ctx, p.LinkUser)
		switch {
		case err == nil:
			a := directory.AccountOf(u)
			back.Account, back.Stamp = &a, directory.CredentialStamp(u.PasswordHash.String)
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		holder, err := q.GetUserByIdentity(ctx, store.GetUserByIdentityParams{Issuer: id.Issuer, Subject: id.Subject})
		switch {
		case err == nil:
			back.Holder = holder.ID
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if _, back.IssuerLinked, err = identityOf(ctx, q, p.LinkUser, id.Issuer); err != nil {
			return err
		}
		decision, why = directory.DecideLink(p, back)
		if decision != directory.LinkCreate {
			return nil
		}
		name := ssoRefusedName(&id)
		if err := q.CreateUserIdentity(ctx, store.CreateUserIdentityParams{UserID: u.ID, Issuer: id.Issuer,
			Subject: id.Subject, CreatedAt: s.now().Unix(), Name: nullStr(name)}); err != nil {
			return err
		}
		// The identity's "To link" conflict, if its sign-in left one, is
		// settled.
		if err := q.DeleteResolvedConflicts(ctx, store.DeleteResolvedConflictsParams{Source: directory.SourceOIDC,
			ExternalID: directory.OIDCExternalID(id.Issuer, id.Subject), DirectoryKind: directory.KindLDAP}); err != nil {
			return err
		}
		ev := audit.Event{Action: audit.DirectorySSOLinked, Target: userTarget(u)}
		if name != "" {
			ev.Details = map[string]any{"name": name}
		}
		return s.audit(ctx, q, r, ev)
	})
	if err != nil {
		s.logger.ErrorContext(ctx, "sso link failed", "error", err.Error())
		ssoLinkBack(w, r, "failed")
		return
	}
	if decision == directory.LinkRefuse {
		if why != directory.LinkRefusedAccess {
			s.ssoRefused(r, "link_"+why, nil, &id)
		}
		ssoLinkBack(w, r, why)
		return
	}
	if id.AuthTime.IsZero() {
		// Some providers ignore max_age and send no auth_time: the link
		// stands on the password just typed and the provider's page.
		s.logger.InfoContext(r.Context(), "sso link: the token has no auth_time, the fresh sign-in is not checked")
	}
	ssoLinkBack(w, r, "linked")
}

// unlinkSSO answers POST /account/sso/unlink {password, code}: with the
// account's password, and its code when two-step sign-in is on, it removes
// the account's identity of the provider. Refused for an account the SSO
// created (its identity is its only way in).
func (s *Server) unlinkSSO(w http.ResponseWriter, r *http.Request) {
	var req ssoLinkRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	sess := currentSession(r)
	if sess.apiToken {
		writeError(w, http.StatusForbidden, "forbidden", "A session unlinks an identity, never a token.")
		return
	}
	user := sess.user
	issuer := s.ssoIssuer()
	if issuer == "" {
		s.writeTxError(w, r, errSSOOff)
		return
	}
	_, linked, err := identityOf(ctx, s.q, user.ID, issuer)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if e := linkRefusalError(directory.UnlinkRefusal(user.Source, user.DirectoryKind, linked)); e != nil {
		s.writeTxError(w, r, e)
		return
	}
	// Unlinking would give the password back: the option refuses it too
	// (#325), never to a rescue administrator.
	if directory.SSORequired(directory.LinkedNoPasswordOf(s.externalLogin(), s.entraGate().Open), linked, directory.AccountOf(user)) {
		s.writeTxError(w, r, errSSORequired)
		return
	}
	if !s.reauth(w, r, req.Password) {
		return
	}
	on, err := hasTwoFactor(ctx, s.q, user.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if on && !s.accountCode(w, r, user.ID, req.Code) {
		return
	}
	err = s.withTx(ctx, func(q *store.Queries) error {
		n, err := q.DeleteUserIdentitiesOfIssuer(ctx, store.DeleteUserIdentitiesOfIssuerParams{UserID: user.ID, Issuer: issuer})
		if err != nil {
			return err
		}
		if n == 0 {
			return errNotLinked
		}
		return s.audit(ctx, q, r, audit.Event{Action: audit.DirectorySSOUnlinked, Target: userTarget(user)})
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
