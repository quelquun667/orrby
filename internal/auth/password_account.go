package auth

import (
	_ "embed"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The field codes of an account's password that CheckPassword lets through
// (owner's decision, 2026-12-08): it holds the username, it holds fewer than
// MinDistinct different characters, or it is one of the most used passwords.
const (
	FieldHasUsername = "has_username"
	FieldRepetitive  = "repetitive"
	FieldCommon      = "common"
)

// MinDistinct is the least number of different characters (Unicode code
// points, in lower case) an account's password holds.
const MinDistinct = 5

// commonPasswords is the list of the most used passwords (see NOTICE.md):
// printable ASCII in lower case, at least 8 characters, sorted by bytes,
// each once, every line ended by "\n". It is searched in place, so the list
// costs no memory at rest beyond the binary itself: no map, no slice.
//
//go:embed common-passwords.txt
var commonPasswords string

// commonMinLength is the length of the shortest entry of commonPasswords.
const commonMinLength = 8

// CheckAccountPassword is the rule of an account's password: the code of
// CheckPassword first, then, in this order, has_username (the username, in
// lower case and trimmed, is at least UsernameMin characters long and lies in
// the password in lower case), repetitive (fewer than MinDistinct different
// characters) and common (the password in lower case is in the list). It
// returns "" when the password is accepted. The three refusals look at the
// password without its edge spaces and its format characters (Unicode
// category Cf: U+200B, U+200C, U+200D, U+2060, U+FEFF...), so that neither
// hides the username or a common password; the password saved is the one
// typed. Only a password being set goes
// through this rule: one already set keeps working. The browser checks
// has_username and repetitive the same way (web/src/lib/auth/rules.ts).
func CheckAccountPassword(rule PasswordRule, password, username string) string {
	if code := CheckPassword(rule, password); code != "" {
		return code
	}
	lower := strings.ToLower(visibleOf(password))
	if u := strings.ToLower(strings.TrimSpace(username)); utf8.RuneCountInString(u) >= UsernameMin && strings.Contains(lower, u) {
		return FieldHasUsername
	}
	if distinctRunes(lower) < MinDistinct {
		return FieldRepetitive
	}
	if isCommonPassword(lower) {
		return FieldCommon
	}
	return ""
}

// visibleOf is p without its format characters (category Cf, which show
// nothing) and without the spaces at its edges: what a person sees of it.
// The browser does the same (web/src/lib/auth/rules.ts, visibleOf).
func visibleOf(p string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, p))
}

// distinctRunes counts the different code points of s, stopping at
// MinDistinct: no more is needed.
func distinctRunes(s string) int {
	var seen [MinDistinct]rune
	n := 0
next:
	for _, r := range s {
		for _, x := range seen[:n] {
			if x == r {
				continue next
			}
		}
		seen[n] = r
		n++
		if n == MinDistinct {
			break
		}
	}
	return n
}

// isCommonPassword reports whether p, already in lower case, is a line of
// commonPasswords, by a binary search over the bytes of the list: the middle
// byte is walked back to the start of its line, which is then compared.
func isCommonPassword(p string) bool {
	if len(p) < commonMinLength || strings.IndexByte(p, '\n') >= 0 {
		return false
	}
	list := commonPasswords
	lo, hi := 0, len(list) // both are line starts
	for lo < hi {
		start := lo + (hi-lo)/2
		for start > lo && list[start-1] != '\n' {
			start--
		}
		end := start + strings.IndexByte(list[start:], '\n')
		switch line := list[start:end]; {
		case line == p:
			return true
		case line < p:
			lo = end + 1
		default:
			hi = start
		}
	}
	return false
}
