package directory

import "github.com/quelquun667/orrby/internal/addon"

// The option of the SSO addon "the accounts linked to single sign-on no
// longer sign in with a password" (#325; owner's decision, 2026-11-27).

// SSORequiredCode is the error code of a right password refused by the
// option, at sign-in (403) and at unlink (403).
const SSORequiredCode = "sso_required"

// LinkedNoPasswordOf reports whether el, the added SSO addon, asks that the
// accounts linked to it no longer sign in with a password. Never when no
// SSO addon is added (nil), when it is in error or stopped, when it cannot
// sign anyone in (PublicSSOOf: no provider, secret or gate), or when it
// does not say (addon.LinkedPasswordPolicy): the passwords then work again,
// so that nobody is locked out. entraOpen is (*api.Server).entraGate().Open,
// as for PublicSSOOf. Pure.
func LinkedNoPasswordOf(el addon.ExternalLogin, entraOpen bool) bool {
	if !PublicSSOOf(el, entraOpen).Enabled {
		return false
	}
	p, ok := el.(addon.LinkedPasswordPolicy)
	return ok && p.LinkedNoPassword()
}

// SSORequired reports whether a right password of account a is refused:
// the option is on (LinkedNoPasswordOf), a has an identity of the provider
// (linked), and a is not a rescue administrator (IsRescueAdmin), who
// always keeps the password. An account the SSO created has no password
// and is never concerned; a directory account's password is the
// directory's, refused the same way. The same rule refuses an unlink, which
// would give the password back. Pure.
func SSORequired(on, linked bool, a Account) bool {
	return on && linked && a.Source != SourceOIDC && !IsRescueAdmin(a)
}
