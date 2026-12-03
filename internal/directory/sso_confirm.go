package directory

import "crypto/subtle"

// The confirmation of a session through the provider (#329; owner's
// decision, 2026-12-02): an account without a password here (one the SSO
// created, or one the SSO addon's option keeps off its password) proves it
// is them before a sensitive action by signing in again at its provider
// (ForceLogin: prompt=login, max_age=0). The start runs on the session,
// never a token, with the account's code when two-step sign-in is on; the
// return must come back to that very session, within LinkTTL, the account
// enabled and its password unchanged, and the identity must be the one
// already linked to it. Nothing is linked: only the session is marked.

// ConfirmRefusedIdentity: the identity that came back is not the one
// linked to the account (another person's, or none).
const ConfirmRefusedIdentity = "identity"

// ConfirmOK is the code a confirmation comes back with when it holds.
const ConfirmOK = "ok"

// DecideConfirm decides the return of the confirmation p (a Pending with
// Confirm and LinkUser set) given what came back: true, or false and the
// reason (a LinkRefused* or ConfirmRefusedIdentity). Pure. The order is
// DecideLink's: the person first (the same session, an enabled account,
// the same password), then the identity (the access rule, a fresh sign-in,
// whose it is).
func DecideConfirm(p Pending, r LinkReturn) (bool, string) {
	switch {
	case !p.Confirm || p.LinkUser == 0 || p.LinkSession == "" || r.Session == "" || r.SessionUser != p.LinkUser ||
		subtle.ConstantTimeCompare([]byte(p.LinkSession), []byte(r.Session)) != 1:
		return false, LinkRefusedSession
	case r.Account == nil || r.Account.ID != p.LinkUser || r.Account.Disabled:
		return false, LinkRefusedDisabled
	case subtle.ConstantTimeCompare([]byte(p.LinkStamp), []byte(r.Stamp)) != 1:
		return false, LinkRefusedPassword
	case !r.Identity.Allowed || r.Identity.Subject == "":
		return false, LinkRefusedAccess
	case StaleLogin(p, r.Identity):
		return false, LinkRefusedStaleLogin
	case r.Holder != p.LinkUser:
		return false, ConfirmRefusedIdentity
	}
	return true, ""
}
