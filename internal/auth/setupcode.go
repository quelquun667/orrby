package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode"
)

// SetupCodeLifetime is how long a setup code is good for after Orrby printed
// it, or after it was last used (owner's decision, 2026-12-07): a log shared
// to ask for help must not open setup hours later, and a long upload or
// download must not lose its code on the way.
const SetupCodeLifetime = time.Hour

// SetupCodeExpired reports whether a setup code printed at printed is too old
// at now, SetupCodeLifetime or more after it. The wall clock decides, not the
// monotonic one that times read from time.Now also carry (Round(0) drops it):
// on Linux the monotonic clock stops while the machine sleeps, so a laptop or
// a paused VM would keep a code alive for an hour of running time, not of real
// time. The price: a wall clock set back keeps the code a little longer.
func SetupCodeExpired(printed, now time.Time) bool {
	return now.Round(0).Sub(printed.Round(0)) >= SetupCodeLifetime
}

// setupCodeAlphabet leaves out 0, 1, I, L and O, which read alike.
const setupCodeAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"

// SetupCodeLength is the number of characters of a setup code, dashes
// excluded: 31^12, about 2^59.4 codes. The rate limit alone is not enough
// (a client with many addresses can push its own key out of the limiter), so
// the length is what keeps guessing hopeless, even at full server speed.
const SetupCodeLength = 12

// setupCodeGroup is the size of the dash-separated groups.
const setupCodeGroup = 4

// maxTypedSetupCode bounds what SetupCodeMatches normalizes, so a huge header
// costs nothing.
const maxTypedSetupCode = 64

// NewSetupCode returns a random setup code, written "XXXX-XXXX-XXXX". Orrby prints
// it in its logs while setup is not done, and the setup routes require it, so
// only someone who can read the server's logs can make the first admin.
func NewSetupCode() (string, error) {
	size := big.NewInt(int64(len(setupCodeAlphabet)))
	code := make([]byte, 0, SetupCodeLength+SetupCodeLength/setupCodeGroup)
	for i := range SetupCodeLength {
		if i > 0 && i%setupCodeGroup == 0 {
			code = append(code, '-')
		}
		n, err := rand.Int(rand.Reader, size)
		if err != nil {
			return "", fmt.Errorf("auth: read setup code: %w", err)
		}
		code = append(code, setupCodeAlphabet[n.Int64()])
	}
	return string(code), nil
}

// NormalizeSetupCode is a typed code as compared: upper case, without
// spaces or dashes (typographic ones included, as a word processor or a chat
// may turn "-" into one), so "k7qm 4xj2 pr8t" matches "K7QM-4XJ2-PR8T". The
// frontend's normalizeSetupCode (web/src/lib/auth/rules.ts) does the same.
func NormalizeSetupCode(typed string) string {
	return strings.Map(func(r rune) rune {
		if isSetupCodeSeparator(r) {
			return -1
		}
		return r
	}, strings.ToUpper(typed))
}

// isSetupCodeSeparator is any space, "-", the dashes U+2010 to U+2015 and the
// minus sign U+2212.
func isSetupCodeSeparator(r rune) bool {
	return r == '-' || (r >= '\u2010' && r <= '\u2015') || r == '\u2212' || unicode.IsSpace(r)
}

// SetupCodeMatches reports whether typed is code, in constant time. An empty
// code (setup done) matches nothing.
func SetupCodeMatches(code, typed string) bool {
	if code == "" || len(typed) > maxTypedSetupCode {
		return false
	}
	want := []byte(NormalizeSetupCode(code))
	got := []byte(NormalizeSetupCode(typed))
	return subtle.ConstantTimeCompare(want, got) == 1
}
