package directory

import (
	"strings"

	"github.com/quelquun667/orrby/internal/addon"
)

// Verified reports whether a PasswordVerifier's answer res signs in (owner's
// decision, 2026-11-26): VerifyOK, a User with an ExternalID, Active, a
// Member, not disabled in the directory; and, for an account Orrby knows
// (acct not nil), a directory account enabled in Orrby whose ExternalID is
// res's. The contract asks the addon the same: the core checks it again.
// Pure.
func Verified(res addon.VerifyResult, acct *Account) bool {
	if res.Status != addon.VerifyOK || res.User == nil || res.User.ExternalID == "" ||
		res.User.Disabled || !res.Active || !res.Member {
		return false
	}
	if acct == nil {
		return true
	}
	return acct.Source == SourceLDAP && !acct.Disabled && acct.ExternalID == res.User.ExternalID
}

// SameIssuer reports whether an SSO identity's issuer got is exactly want,
// the issuer of the sso addon's settings (byte for byte, never a prefix);
// an empty want refuses. Pure.
func SameIssuer(want, got string) bool {
	return want != "" && got == want
}

// SameName reports whether a local account or group, named current, still
// holds wanted, the name of a conflict: "Link" never takes one renamed
// since. Pure.
func SameName(wanted, current string) bool {
	return wanted != "" && strings.EqualFold(wanted, current)
}

// AdminTakesOver reports whether an administrator who disables account a
// becomes the one who disabled it: a enabled, or disabled by the directory,
// which would otherwise enable it again (owner's decision, 2026-11-26).
// Pure.
func AdminTakesOver(a Account) bool {
	return !a.Disabled || a.DisabledBy == ByDirectory
}

// Refusal is how a refused sign-in answers.
type Refusal int

// The answers of a refused sign-in.
const (
	// RefuseWrong: 401 invalid_credentials, counted by the limiters.
	RefuseWrong Refusal = iota
	// RefuseUnavailable: 503 directory_unavailable, counted by the limiters.
	RefuseUnavailable
	// RefuseUnavailableFree: 503 directory_unavailable, not counted.
	RefuseUnavailableFree
)

// RefusalFor is how a refused sign-in answers (owner's decision,
// 2026-11-26), so that no one tells a local name from an unknown one while
// the directory is down, nor guesses names for free:
//   - the directory did not answer this sign-in of an account it brought
//     (dirAccount): 503, not counted, so Orrby never locks it out;
//   - the directory is down (it did not answer this sign-in, or the last
//     one): 503 for every other refusal too, an unknown name or a local
//     account's wrong password, counted as a failure;
//   - otherwise 401, counted.
//
// unavailable says the directory did not answer this sign-in, down that it
// is down. Pure.
func RefusalFor(dirAccount, unavailable, down bool) Refusal {
	switch {
	case unavailable && dirAccount:
		return RefuseUnavailableFree
	case unavailable, down:
		return RefuseUnavailable
	default:
		return RefuseWrong
	}
}
