package directory

import (
	"strings"

	"github.com/quelquun667/orrby/internal/addon"
)

// The link of an SSO identity to an account the Entra ID sync created, by
// the token's object id (owner's decision, 2026-12-15). It is the one
// exception to "never links two accounts by their name or their email": it
// never reads the name nor the email either, only the oid, and only when
// the issuer is exactly Entra ID's for the tenant set, the tid is that
// tenant, and the account is of kind entra, enabled and not gone.

// The settings of the core that remember the first Entra ID sync applied
// (owner's decision, 2026-12-15): when it was (Unix seconds) and from which
// tenant (lower case). Until then, or when a read comes from another
// tenant, the sync is held as a preview (addon.HoldFirst).
const (
	FirstAppliedSetting       = "directory.entra.first_applied_at"
	FirstAppliedTenantSetting = "directory.entra.first_applied_tenant"
)

// IsFirstEntra reports whether an Entra ID read of tenant is a first sync:
// none applied yet (appliedAt ""), or the last one applied came from
// another tenant (storedTenant != tenant), or from before the tenant was
// kept (storedTenant "": a preview, in doubt). Pure.
func IsFirstEntra(appliedAt, storedTenant, tenant string) bool {
	return appliedAt == "" || storedTenant == "" || storedTenant != tenant
}

// EntraGate is what the core knows of the Entra ID addon at a sign-in
// ((*api.Server).entraGate, the only place that builds it): Open when the
// addon is added and running, LinkTenant gives a tenant and an issuer, and
// that issuer is the SSO's (ExternalLogin.Issuer); an expired secret does
// not close it. Tenant and Issuer are LinkTenant's ("" when not Open).
type EntraGate struct {
	Open           bool
	Tenant, Issuer string
}

// tenantIdentity reports whether id comes from the Entra ID tenant of gate:
// Entra ID is ready, the issuer is its own byte for byte, and the tid is
// its tenant.
func (gate EntraGate) tenantIdentity(id addon.Identity) bool {
	return gate.Open && id.Issuer == gate.Issuer && id.TenantID != "" && strings.EqualFold(id.TenantID, gate.Tenant)
}

// EntraLinkMismatch is EntraSSORefusal's code of a token that is not the
// linked Entra ID account's (journal: entra_oid_mismatch).
const EntraLinkMismatch = "oid_mismatch"

// EntraSSORefusal is why an SSO sign-in of id, linked to linked (nil: no
// account), is refused for Entra ID's sake; "" lets DecideSSO's other rules
// decide. The core writes "entra_" + the code to the journal, once. In
// order:
//   - an Entra ID account linked: the token's oid must be its external id
//     (whether Entra ID is ready or not), and while Entra ID is ready the
//     issuer and tid must be its tenant's (EntraLinkMismatch); it must be
//     enabled (EntraLinkDisabled) and not gone (EntraLinkGone);
//   - no account, or an account the SSO created (oidc), for an identity of
//     the tenant while Entra ID is ready: EntraLinkNotSynced; the sync is
//     the only way in for the tenant's people, never an oidc account.
//
// Pure.
func EntraSSORefusal(id addon.Identity, linked *Account, gate EntraGate) string {
	if linked != nil && linked.OfKind(KindEntra) {
		switch {
		case id.ObjectID == "" || !strings.EqualFold(id.ObjectID, linked.ExternalID):
			return EntraLinkMismatch
		case gate.Open && (id.Issuer != gate.Issuer || id.TenantID == "" || !strings.EqualFold(id.TenantID, gate.Tenant)):
			return EntraLinkMismatch
		case linked.Disabled:
			return EntraLinkDisabled
		case linked.MissingSince != 0:
			return EntraLinkGone
		}
		return ""
	}
	if (linked == nil || linked.Source == SourceOIDC) && gate.tenantIdentity(id) {
		return EntraLinkNotSynced
	}
	return ""
}

// EntraLink is the verdict on linking an SSO identity to a synced Entra
// ID account by the token's oid (owner's decision, 2026-12-15).
type EntraLink struct {
	// Link: link id to the account and sign it in.
	Link bool
	// Refusal is why not, one of the EntraLink* codes ("" with Link).
	Refusal string
	// Fallback: the identity is not an Entra one of this tenant: the SSO's
	// own rule decides (DecideSSO). Without Fallback a refusal ends the
	// sign-in: a person of the tenant never gets an oidc account.
	Fallback bool
	// Relink: the account's one identity of this issuer, which an earlier
	// SSO application left (its sub was that application's), is replaced
	// by id, and the account signs in ([RELINK], owner's decision,
	// 2026-12-15). Link is false with it.
	Relink bool
}

// The refusals of DecideEntraLink. The core writes "entra_" + the code to
// the journal (directory.sso_refused) for those without Fallback.
const (
	// EntraLinkOff: no Entra ID addon set up (tenant or issuer "").
	EntraLinkOff = "entra_off"
	// EntraLinkIssuer: the identity's issuer is not Entra ID's, byte for
	// byte.
	EntraLinkIssuer = "issuer"
	// EntraLinkTenant: the token's tid is "" or another tenant (case
	// folded).
	EntraLinkTenant = "tenant"
	// EntraLinkNoObjectID: the token of the tenant has no oid.
	EntraLinkNoObjectID = "no_oid"
	// EntraLinkNotSynced: no account of kind entra has the oid.
	EntraLinkNotSynced = "not_synced"
	// EntraLinkNotEntra: the account is not of kind entra.
	EntraLinkNotEntra = "not_entra"
	// EntraLinkDisabled: the account is disabled.
	EntraLinkDisabled = "disabled"
	// EntraLinkGone: the last sync no longer found the account.
	EntraLinkGone = "gone"
	// EntraLinkAccountLinked: the account has more than one identity of
	// this issuer already (one alone is replaced: Relink).
	EntraLinkAccountLinked = "account_linked"
)

// DecideEntraLink decides the link of id, an identity the SSO verified and
// that no account links yet, to acct, the account of kind entra whose
// external id is id.ObjectID (nil: none). tenant and issuer are the entra
// addon's (TenantLinker.LinkTenant); issuerIdentities is how many
// identities of id.Issuer acct has already: one is the identity an earlier
// SSO application left, replaced (Relink: the oid and the tid are the
// account's, so the person is the same); more is refused. It never reads
// id.Allowed, the name nor the email. Pure.
func DecideEntraLink(id addon.Identity, acct *Account, tenant, issuer string, issuerIdentities int) EntraLink {
	switch {
	case tenant == "" || issuer == "":
		return EntraLink{Refusal: EntraLinkOff, Fallback: true}
	case id.Issuer != issuer:
		return EntraLink{Refusal: EntraLinkIssuer, Fallback: true}
	case id.TenantID == "" || !strings.EqualFold(id.TenantID, tenant):
		return EntraLink{Refusal: EntraLinkTenant, Fallback: true}
	// From here the identity is the tenant's: a refusal ends the sign-in.
	case id.ObjectID == "":
		return EntraLink{Refusal: EntraLinkNoObjectID}
	case acct == nil:
		return EntraLink{Refusal: EntraLinkNotSynced}
	case !acct.OfKind(KindEntra):
		return EntraLink{Refusal: EntraLinkNotEntra}
	case acct.Disabled:
		return EntraLink{Refusal: EntraLinkDisabled}
	case acct.MissingSince != 0:
		return EntraLink{Refusal: EntraLinkGone}
	case issuerIdentities == 1:
		return EntraLink{Relink: true}
	case issuerIdentities > 1:
		return EntraLink{Refusal: EntraLinkAccountLinked}
	}
	return EntraLink{Link: true}
}
