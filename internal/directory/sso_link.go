package directory

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// The link of an SSO identity to the account of the person signed in, from
// the account page (plan §1.7.5; owner's decision, 2026-11-27). The danger
// it guards against: someone links their own identity to another person's
// account, then signs in there through the provider. The start asks the
// account's password (and its code when two-step sign-in is on) on a
// session, never a token; the return must come back to that very session,
// within LinkTTL, with the password unchanged and the account enabled, and
// the identity must be nobody else's.

// LinkTTL is how long a link started from the account page waits for its
// return: the password it was started with proves the person for 5 minutes
// at most (plan §1.7.5), less than a sign-in's PendingTTL.
const LinkTTL = 5 * time.Minute

// LinkAuthSkew is how much older than the start of a link the provider's
// auth_time may be: the clocks of the two servers differ a little. An older
// sign-in is not the one the link asked for.
const LinkAuthSkew = 60 * time.Second

// The reasons a link is refused, the short codes of /account?sso=<code>
// (and, prefixed "link_", of the journal's directory.sso_refused).
const (
	// LinkRefusedSession: the session that came back is not the one that
	// started the link, or it has ended meanwhile.
	LinkRefusedSession = "session"
	// LinkRefusedDisabled: the account is disabled, or gone.
	LinkRefusedDisabled = "disabled"
	// LinkRefusedPassword: the account's password changed meanwhile.
	LinkRefusedPassword = "password"
	// LinkRefusedAccess: the access rule (group or domains) refuses the
	// identity, as it would refuse its sign-in.
	LinkRefusedAccess = "refused"
	// LinkRefusedTaken: the identity is linked to another account. It is
	// never moved.
	LinkRefusedTaken = "taken"
	// LinkRefusedIssuer: the account already has an identity of this
	// provider; it is unlinked first.
	LinkRefusedIssuer = "issuer"
	// LinkRefusedStaleLogin: the token says the person signed in at the
	// provider before the link started: the provider did not ask again
	// (owner's decision, 2026-11-27), so it may be someone else's sign-in.
	LinkRefusedStaleLogin = "stale_login"
)

// The answers of the start and of "Unlink", before the password is asked.
const (
	// LinkSSOAccount: an account the SSO created (source oidc) has no
	// password, and its identity is its only way in: it neither links
	// another nor unlinks its own.
	LinkSSOAccount = "sso_account"
	// LinkAlreadyLinked: the account already has an identity of the
	// provider.
	LinkAlreadyLinked = "already_linked"
	// LinkNotLinked: "Unlink" with nothing linked.
	LinkNotLinked = "not_linked"
	// LinkEntraAccount: an Entra ID account has no password to ask, and its
	// identity is linked by itself at its first sign-in (owner's decision,
	// 2026-12-15): it neither links nor unlinks from the account page.
	LinkEntraAccount = "entra_account"
)

// LinkStartRefusal is why the account of source and kind of directory,
// which has (linked) or not an identity of the provider, may not start a
// link; "" when it may.
func LinkStartRefusal(source, kind string, linked bool) string {
	switch {
	case source == SourceOIDC:
		return LinkSSOAccount
	case source == SourceLDAP && kind == KindEntra:
		return LinkEntraAccount
	case linked:
		return LinkAlreadyLinked
	}
	return ""
}

// UnlinkRefusal is why the account of source and kind of directory, which
// has (linked) or not an identity of the provider, may not unlink it; ""
// when it may.
func UnlinkRefusal(source, kind string, linked bool) string {
	switch {
	case source == SourceOIDC:
		return LinkSSOAccount
	case source == SourceLDAP && kind == KindEntra:
		return LinkEntraAccount
	case !linked:
		return LinkNotLinked
	}
	return ""
}

// SessionPrint is what a link keeps of the session that started it: a
// digest of the session's token hash, never the token.
func SessionPrint(tokenHash []byte) string {
	if len(tokenHash) == 0 {
		return ""
	}
	sum := sha256.Sum256(tokenHash)
	return hex.EncodeToString(sum[:])
}

// CredentialStamp is what a link keeps of the account's password: a digest
// of its hash ("" for an account without one, a directory's). For a
// directory account the stamp is always "", so a password changed in the
// directory during the 5 minutes of a link is not seen: accepted (owner's
// decision, 2026-11-27), the window is short and the start asked the
// directory for the password.
func CredentialStamp(passwordHash string) string {
	if passwordHash == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(passwordHash))
	return hex.EncodeToString(sum[:])
}

// LinkDecision is what the return of a link does.
type LinkDecision int

const (
	// LinkRefuse: nothing is written; the reason says why.
	LinkRefuse LinkDecision = iota
	// LinkCreate: the identity is linked to the account.
	LinkCreate
	// LinkAlready: the identity is already this account's; nothing to do.
	LinkAlready
)

// LinkReturn is what the core reads when a link comes back, in the
// transaction that writes it.
type LinkReturn struct {
	// Session is SessionPrint of the session that came back, "" when none
	// did or it has ended; SessionUser its account.
	Session     string
	SessionUser int64
	// Account is the account the link was started for, as it is now (nil:
	// gone), and Stamp its CredentialStamp now.
	Account *Account
	Stamp   string
	// Identity is the one the provider vouched for (token verified, nonce
	// and issuer checked).
	Identity addon.Identity
	// Holder is the account the identity is linked to (0: none), and
	// IssuerLinked whether Account already has an identity of the
	// identity's issuer.
	Holder       int64
	IssuerLinked bool
}

// DecideLink decides the return of the link p (a Pending with LinkUser set)
// given what came back. Pure. The order matters: the person first (the same
// session, an enabled account, the same password), then the identity (the
// access rule, then whose it is).
func DecideLink(p Pending, r LinkReturn) (LinkDecision, string) {
	switch {
	case p.LinkUser == 0 || p.LinkSession == "" || r.Session == "" || r.SessionUser != p.LinkUser ||
		subtle.ConstantTimeCompare([]byte(p.LinkSession), []byte(r.Session)) != 1:
		return LinkRefuse, LinkRefusedSession
	case r.Account == nil || r.Account.ID != p.LinkUser || r.Account.Disabled:
		return LinkRefuse, LinkRefusedDisabled
	case subtle.ConstantTimeCompare([]byte(p.LinkStamp), []byte(r.Stamp)) != 1:
		return LinkRefuse, LinkRefusedPassword
	case !r.Identity.Allowed || r.Identity.Subject == "":
		return LinkRefuse, LinkRefusedAccess
	case StaleLogin(p, r.Identity):
		return LinkRefuse, LinkRefusedStaleLogin
	case r.Holder == p.LinkUser:
		return LinkAlready, ""
	case r.Holder != 0:
		return LinkRefuse, LinkRefusedTaken
	case r.IssuerLinked:
		return LinkRefuse, LinkRefusedIssuer
	}
	return LinkCreate, ""
}

// StaleLogin reports whether the identity's auth_time says the person signed
// in at the provider before the link p started (less LinkAuthSkew). A token
// without auth_time is not stale: some providers ignore max_age and send
// none, and the caller notes it.
func StaleLogin(p Pending, id addon.Identity) bool {
	return !id.AuthTime.IsZero() && !p.LinkStart.IsZero() && id.AuthTime.Before(p.LinkStart.Add(-LinkAuthSkew))
}

// LinkableToDirectory reports whether "Link" on a directory's "To link"
// conflict accepts an account of source: a local one, or one the SSO
// created (the same person by two ways; plan §1.7.8). Linking an SSO account
// erases its SSO identities: the person links theirs again from their
// account (owner's decision, 2026-11-27). Never a directory's own.
func LinkableToDirectory(source string) bool {
	return source == SourceLocal || source == SourceOIDC
}
