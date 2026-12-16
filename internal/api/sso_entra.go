package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/directory"
)

// The Entra ID addon at a sign-in (owner's decision, 2026-12-15): the
// automatic link of an SSO identity to the account an Entra ID sync
// created, by the token's oid, and the gate it opens.

// entraOutcome is what entraAutoLink did with an identity no account
// links yet.
type entraOutcome struct {
	// Linked: the identity is now linked to the account returned, which
	// signs in.
	Linked bool
	// Refusal is the directory.EntraLink* code of a refusal without
	// Fallback: the sign-in ends, written to the journal as "entra_" + it.
	Refusal string
}

// entraNone leaves the sign-in to directory.DecideSSO: no Entra ID addon,
// or an identity that is not one of its tenant (Fallback).
var entraNone = entraOutcome{}

// entraAutoLink decides, in the transaction q of ssoAccount (BEGIN
// IMMEDIATE: two sign-ins of one identity never both link), the link of
// id, an identity no account links yet, to an Entra ID account by its oid
// (directory.DecideEntraLink), and writes it: the identity, its use, and
// directory.sso_linked_auto. Never by the name nor the email. With
// [RELINK] (owner's decision, 2026-12-15) the account's one identity of
// the issuer, left by an earlier SSO application, is replaced by id
// (directory.sso_relinked_auto). A refusal without Fallback ends the
// sign-in: the caller journals it and rolls the transaction back.
func (s *Server) entraAutoLink(ctx context.Context, q *store.Queries, r *http.Request, id addon.Identity) (store.User, entraOutcome, error) {
	var tenant, issuer string
	if l := s.entraLinker(); l != nil {
		tenant, issuer = l.LinkTenant()
	}
	var (
		user       store.User
		acct       *directory.Account
		old        store.UserIdentity
		identities int
	)
	// No Entra ID addon set up: no query, the sign-in goes on as in 1.10.0.
	if tenant != "" && issuer != "" && id.ObjectID != "" {
		u, err := q.GetDirectoryUserOfKind(ctx, store.GetDirectoryUserOfKindParams{DirectoryKind: directory.KindEntra,
			ExternalID: sql.NullString{String: strings.ToLower(id.ObjectID), Valid: true}})
		switch {
		case err == nil:
			a := directory.AccountOf(u)
			user, acct = u, &a
		case !errors.Is(err, sql.ErrNoRows):
			return store.User{}, entraNone, err
		}
	}
	if acct != nil {
		i, linked, err := identityOf(ctx, q, user.ID, id.Issuer)
		if err != nil {
			return store.User{}, entraNone, err
		}
		if linked {
			// One at least: more is caught by the count of the rows
			// removed below, which rolls the whole sign-in back.
			old, identities = i, 1
		}
	}
	v := directory.DecideEntraLink(id, acct, tenant, issuer, identities)
	switch {
	case v.Link || v.Relink:
	case v.Fallback:
		return store.User{}, entraNone, nil
	default:
		return store.User{}, entraOutcome{Refusal: v.Refusal}, nil
	}
	name := ssoRefusedName(&id)
	ev := audit.Event{Action: audit.DirectorySSOLinkedAuto, Target: userTarget(user),
		Details: map[string]any{"issuer": boundedText(id.Issuer, 512)}}
	if name != "" {
		ev.Details["name"] = name
	}
	if v.Relink {
		n, err := q.DeleteUserIdentitiesOfIssuer(ctx, store.DeleteUserIdentitiesOfIssuerParams{UserID: user.ID, Issuer: id.Issuer})
		if err != nil {
			return store.User{}, entraNone, err
		}
		if n != 1 {
			// Two identities of the issuer (or none left by a race): in
			// doubt, refused; the caller's rollback keeps them.
			return store.User{}, entraOutcome{Refusal: directory.EntraLinkAccountLinked}, nil
		}
		ev.Action = audit.DirectorySSORelinkedAuto
		if old.Name.String != "" {
			ev.Details["old_name"] = old.Name.String
		}
	}
	now := s.now().Unix()
	if err := q.CreateUserIdentity(ctx, store.CreateUserIdentityParams{UserID: user.ID, Issuer: id.Issuer,
		Subject: id.Subject, CreatedAt: now, Name: nullStr(name)}); err != nil {
		return store.User{}, entraNone, err
	}
	if err := q.TouchUserIdentity(ctx, store.TouchUserIdentityParams{
		LastUsedAt: sql.NullInt64{Int64: now, Valid: true}, Issuer: id.Issuer, Subject: id.Subject}); err != nil {
		return store.User{}, entraNone, err
	}
	if err := s.audit(ctx, q, r, ev); err != nil {
		return store.User{}, entraNone, err
	}
	return user, entraOutcome{Linked: true}, nil
}

// entraLinker is the added Entra ID addon, nil when none is added or while
// it is in error or stopping.
func (s *Server) entraLinker() addon.TenantLinker {
	if s.dirAddons == nil {
		return nil
	}
	l, ok := s.dirAddons.EntraLinker()
	if !ok {
		return nil
	}
	return l
}

// entraLinkTenant is the tenant the running Entra ID addon is set for, ""
// when none.
func (s *Server) entraLinkTenant() string {
	l := s.entraLinker()
	if l == nil {
		return ""
	}
	tenant, issuer := l.LinkTenant()
	if issuer == "" {
		return ""
	}
	return tenant
}

// entraGate is what the core knows of the Entra ID addon at a sign-in, the
// only place that builds a directory.EntraGate: Open when the addon is
// added and running, it gives a tenant and an issuer, and that issuer is
// the SSO addon's. An expired client secret does not close it: the
// accounts linked keep signing in.
func (s *Server) entraGate() directory.EntraGate {
	el := s.externalLogin()
	l := s.entraLinker()
	if el == nil || l == nil {
		return directory.EntraGate{}
	}
	tenant, issuer := l.LinkTenant()
	if tenant == "" || issuer == "" || issuer != el.Issuer() {
		return directory.EntraGate{}
	}
	return directory.EntraGate{Open: true, Tenant: tenant, Issuer: issuer}
}

// ssoPublic is what the sign-in page is told of single sign-on: open with
// the SSO addon's own gate, or with Entra ID ready for its issuer.
func (s *Server) ssoPublic() directory.PublicSSO {
	return directory.PublicSSOOf(s.externalLogin(), s.entraGate().Open)
}

// directoryKindAdded is the kind of directory whose addon is added,
// running or not: "entra" for the Entra ID addon, even in error or stopping
// (one directory at a time: the LDAP rows never become linkable for it),
// "ldap" otherwise (the AD/LDAP directory, or none: the rows of LDAP stay
// linkable as before).
func (s *Server) directoryKindAdded() string {
	if s.dirAddons == nil {
		return directory.KindLDAP
	}
	if _, added := s.dirAddons.EntraLinker(); added {
		return directory.KindEntra
	}
	return directory.KindLDAP
}
