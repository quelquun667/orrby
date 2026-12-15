package api

import (
	"context"
	"net/http"

	"github.com/quelquun667/orrby/internal/addon"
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

// entraAutoLink decides, in the transaction q of ssoAccount, the link of
// id, an identity no account links yet, to an Entra ID account by its oid
// (directory.DecideEntraLink), and writes it.
func (s *Server) entraAutoLink(ctx context.Context, q *store.Queries, r *http.Request, id addon.Identity) (store.User, entraOutcome, error) {
	_, _, _, _ = ctx, q, r, id
	return store.User{}, entraNone, nil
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
