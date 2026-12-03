package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6238 TOTP uses HMAC-SHA-1, which authenticator apps expect
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Two-step sign-in (issue #203): a TOTP code (RFC 6238: HMAC-SHA-1, 6
// digits, 30-second steps) from an authenticator app, or one of 10 recovery
// codes. The decision whether a typed code is valid is CheckSecondFactor, a
// pure function: the caller reads what it needs and records the outcome.
const (
	// TOTPDigits and TOTPPeriod are what every authenticator app defaults to.
	TOTPDigits = 6
	TOTPPeriod = 30 * time.Second
	// TOTPSkew is how many steps before and after the current one a code
	// is accepted from: a phone clock a little off, a code typed as it
	// changes.
	TOTPSkew = 1
	// totpSecretLen is 160 bits, the HMAC-SHA-1 block RFC 4226 recommends.
	totpSecretLen = 20
	// RecoveryCodeCount codes are made at once; each works once.
	RecoveryCodeCount = 10
	// maxTypedCode bounds what CheckSecondFactor reads, so a huge field
	// costs nothing.
	maxTypedCode = 64
)

// NewTOTPSecret returns a random secret and its base32 form (no padding),
// which the app reads from the QR code or the person types.
func NewTOTPSecret() ([]byte, string, error) {
	b := make([]byte, totpSecretLen)
	if _, err := rand.Read(b); err != nil {
		return nil, "", fmt.Errorf("auth: read TOTP secret: %w", err)
	}
	return b, EncodeTOTPSecret(b), nil
}

var totpEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// EncodeTOTPSecret is secret in base32 without padding.
func EncodeTOTPSecret(secret []byte) string { return totpEncoding.EncodeToString(secret) }

// DecodeTOTPSecret reads EncodeTOTPSecret's form back.
func DecodeTOTPSecret(s string) ([]byte, error) { return totpEncoding.DecodeString(s) }

// TOTPURI is the otpauth:// link the QR code holds: the issuer and the
// account name show in the app's list.
func TOTPURI(issuer, account, secret string) string {
	label := url.PathEscape(issuer) + ":" + url.PathEscape(account)
	v := url.Values{}
	v.Set("secret", secret)
	v.Set("issuer", issuer)
	v.Set("algorithm", "SHA1")
	v.Set("digits", strconv.Itoa(TOTPDigits))
	v.Set("period", strconv.Itoa(int(TOTPPeriod/time.Second)))
	return "otpauth://totp/" + label + "?" + v.Encode()
}

// TOTPStep is the time step of t (RFC 6238 T, with T0 = 0).
func TOTPStep(t time.Time) int64 { return t.Unix() / int64(TOTPPeriod/time.Second) }

// HOTP is the RFC 4226 one-time password of counter, with digits digits
// (6 to 8), zero-padded.
func HOTP(secret []byte, counter int64, digits int) string {
	mac := hmac.New(sha1.New, secret)
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(counter)) //nolint:gosec // steps are never negative
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	bin := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	mod := uint32(1)
	for range digits {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, bin%mod)
}

// Factor is what CheckSecondFactor needs of an account: its TOTP secret
// (nil when it cannot be read: the vault is locked or lost it), the last
// step a code was accepted for, and the hashes of its unused recovery codes.
type Factor struct {
	UserID   int64
	Secret   []byte
	LastStep int64
	Recovery [][]byte
}

// FactorKind says what a typed code was taken as.
type FactorKind int

// The outcomes of CheckSecondFactor.
const (
	// FactorWrong: no match (a wrong code, a step already used, a recovery
	// code already used or never made).
	FactorWrong FactorKind = iota
	// FactorTOTP: a valid TOTP code for Result.Step.
	FactorTOTP
	// FactorRecovery: the unused recovery code Recovery[Result.Index].
	FactorRecovery
	// FactorUnavailable: a 6-digit code while the secret cannot be read;
	// only a recovery code can be checked.
	FactorUnavailable
)

// FactorResult is CheckSecondFactor's answer.
type FactorResult struct {
	Kind  FactorKind
	Step  int64 // FactorTOTP: the step to record as the last one
	Index int   // FactorRecovery: which hash matched
}

// CheckSecondFactor decides whether typed is a valid second factor of f at
// now. Six digits (spaces allowed) are a TOTP code, valid for a step within
// TOTPSkew of now's that is later than f.LastStep, so no step is ever
// accepted twice; anything else is a recovery code, compared with every
// unused hash in constant time. The caller records the outcome so that it
// holds only once (a step later than the last, a code still unused).
func CheckSecondFactor(f Factor, typed string, now time.Time) FactorResult {
	if len(typed) > maxTypedCode {
		return FactorResult{Kind: FactorWrong}
	}
	if digits, ok := totpDigits(typed); ok {
		if f.Secret == nil {
			return FactorResult{Kind: FactorUnavailable}
		}
		cur := TOTPStep(now)
		// Every step of the window is computed, so the time taken does not
		// say which step matched.
		match := int64(-1)
		for step := cur - TOTPSkew; step <= cur+TOTPSkew; step++ {
			want := HOTP(f.Secret, step, TOTPDigits)
			if subtle.ConstantTimeCompare([]byte(want), []byte(digits)) == 1 && step > f.LastStep && match < 0 {
				match = step
			}
		}
		if match < 0 {
			return FactorResult{Kind: FactorWrong}
		}
		return FactorResult{Kind: FactorTOTP, Step: match}
	}
	code := NormalizeRecoveryCode(typed)
	if len(code) != SetupCodeLength {
		return FactorResult{Kind: FactorWrong}
	}
	h := HashRecoveryCode(f.UserID, code)
	idx := -1
	for i, want := range f.Recovery {
		if subtle.ConstantTimeCompare(want, h) == 1 && idx < 0 {
			idx = i
		}
	}
	if idx < 0 {
		return FactorResult{Kind: FactorWrong}
	}
	return FactorResult{Kind: FactorRecovery, Index: idx}
}

// totpDigits returns typed without spaces when that is TOTPDigits digits.
func totpDigits(typed string) (string, bool) {
	d := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, typed)
	if len(d) != TOTPDigits {
		return "", false
	}
	for _, r := range d {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return d, true
}

// NewRecoveryCodes returns RecoveryCodeCount codes written like setup codes
// ("XXXX-XXXX-XXXX": 12 characters out of 31, about 59 bits each).
func NewRecoveryCodes() ([]string, error) {
	codes := make([]string, 0, RecoveryCodeCount)
	for range RecoveryCodeCount {
		c, err := NewSetupCode()
		if err != nil {
			return nil, err
		}
		codes = append(codes, c)
	}
	return codes, nil
}

// NormalizeRecoveryCode is a typed recovery code as compared: upper case,
// without spaces or dashes (NormalizeSetupCode).
func NormalizeRecoveryCode(typed string) string { return NormalizeSetupCode(typed) }

// HashRecoveryCode is the stored form of a recovery code of user: SHA-256 of
// the normalized code, bound to the user. A plain hash is enough: each code
// is random with about 59 bits, and guessing online is rate limited; a slow
// hash would make every attempt check 10 of them.
func HashRecoveryCode(userID int64, code string) []byte {
	sum := sha256.Sum256([]byte("orrby-recovery:" + strconv.FormatInt(userID, 10) + ":" + NormalizeRecoveryCode(code)))
	return sum[:]
}
