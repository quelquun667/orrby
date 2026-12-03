package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
	"testing"
)

// TestCheckPasswordAccountsDefault keeps the cases of the former
// ValidatePassword: the accounts' rule of 0.5.0, 10 to 256 characters of
// any kind, counted in code points.
func TestCheckPasswordAccountsDefault(t *testing.T) {
	tests := map[string]string{
		"":                       FieldRequired,
		"short":                  FieldTooShort,
		"ééééééééé":              FieldTooShort, // 9 code points, 18 bytes
		"éééééééééé":             "",
		"0123456789":             "",
		"aaaaaaaaaa":             "",
		strings.Repeat("x", 256): "",
		strings.Repeat("x", 257): FieldTooLong,
		strings.Repeat("é", 256): "",
	}
	for in, want := range tests {
		if got := CheckPassword(DefaultAccountRule, in); got != want {
			t.Errorf("CheckPassword(accounts, %q) = %q, want %q", in, got, want)
		}
	}
}

// TestCheckPasswordLinksDefault keeps the cases of the former link rule: 8
// characters with the four kinds, the length told before the kinds.
func TestCheckPasswordLinksDefault(t *testing.T) {
	tests := map[string]string{
		"Abcdé1-x":                        "",
		"Abcé1-x":                         FieldTooShort,
		"abcdefg":                         FieldTooShort, // weak too, but short first
		"Aé1 " + strings.Repeat("é", 252): "",
		"abcdé1-x":                        FieldWeak,
		"ABCDÉ1-X":                        FieldWeak,
		"Abcdé!-x":                        FieldWeak,
		"Abcdé1xy":                        FieldWeak,
		"Abcd é1x":                        "", // a space is special
		strings.Repeat("a", 257):          FieldTooLong,
		"ab\xffcdefgh":                    FieldInvalid,
		"":                                FieldRequired,
	}
	for in, want := range tests {
		if got := CheckPassword(DefaultLinkRule, in); got != want {
			t.Errorf("CheckPassword(links, %q) = %q, want %q", in, got, want)
		}
	}
}

// TestCheckPasswordEachKind checks each kind on its own, with a rule that
// asks for it alone, beyond ASCII (the former TestPasswordStrong, kind by
// kind).
func TestCheckPasswordEachKind(t *testing.T) {
	all := PasswordRule{MinLength: 1, Upper: true, Lower: true, Digit: true, Special: true}
	cases := map[string][]string{
		"Aa1!":       nil,
		"Éé٣·":       nil, // upper and lower beyond ASCII, an Arabic-Indic digit, a middle dot
		"Aa1 ":       nil, // a space is special
		"a1!":        {KindUpper},
		"A1!":        {KindLower},
		"Aa!":        {KindDigit},
		"Aa1":        {KindSpecial},
		"Aa²!":       {KindDigit},   // a superscript two is a number, not a digit
		"Aa1²":       {KindSpecial}, // a number that is not a digit is not special either
		"Aa1中":       {KindSpecial}, // a letter without case is not special
		"ǅa1!":       {KindUpper},   // a title-case letter is neither upper nor lower
		"Aa1 ":       nil,           // a no-break space is special
		"lagon bleu": {KindUpper, KindDigit},
	}
	for p, want := range cases {
		if got := MissingKinds(all, p); !slices.Equal(got, want) {
			t.Errorf("MissingKinds(%q) = %v, want %v", p, got, want)
		}
	}
	// A kind the rule does not ask for is never missing.
	for _, rule := range []PasswordRule{{MinLength: 1, Upper: true}, {MinLength: 1, Lower: true}, {MinLength: 1, Digit: true}, {MinLength: 1, Special: true}} {
		if got := CheckPassword(rule, "x"); (got == "") != rule.Lower {
			t.Errorf("CheckPassword(%+v, x) = %q", rule, got)
		}
	}
	if got := CheckPassword(PasswordRule{MinLength: 12}, "abcdefghijk"); got != FieldTooShort {
		t.Errorf("min 12, 11 characters: %q", got)
	}
}

// kindsFingerprint is the SHA-256 of one byte per code point (surrogates
// skipped), bits upper 1, lower 2, digit 4, special 8. The browser's test
// (web/src/lib/auth/rules.test.ts, "the kinds match the server's on every
// code point") computes the same hash with its regular expressions: both
// hold the same constant, so a change of Unicode tables on one side only
// fails on that side.
const kindsFingerprint = "09e63add65320079ec39ac358ecdbedeb4115a8b3bbae9c22e114bd648edb07c"

func TestKindsFingerprint(t *testing.T) {
	h := sha256.New()
	buf := make([]byte, 0, 0x110000)
	for r := rune(0); r <= 0x10FFFF; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		upper, lower, digit, special := kindsOf(string(r))
		var b byte
		if upper {
			b |= 1
		}
		if lower {
			b |= 2
		}
		if digit {
			b |= 4
		}
		if special {
			b |= 8
		}
		buf = append(buf, b)
	}
	h.Write(buf)
	if got := hex.EncodeToString(h.Sum(nil)); got != kindsFingerprint {
		t.Errorf("kinds fingerprint = %s, want %s", got, kindsFingerprint)
	}
}

func TestValidRule(t *testing.T) {
	for n, want := range map[int]string{7: FieldInvalid, 8: "", 128: "", 129: FieldInvalid, 0: FieldInvalid} {
		if got := ValidRule(PasswordRule{MinLength: n}); got != want {
			t.Errorf("ValidRule(min %d) = %q, want %q", n, got, want)
		}
	}
}

func TestRulesFromSettings(t *testing.T) {
	if got := RulesFromSettings(nil); got != DefaultRules {
		t.Errorf("no settings = %+v, want the defaults", got)
	}
	want := PasswordRules{
		Accounts:        PasswordRule{MinLength: 14, Upper: true, Digit: true},
		Links:           PasswordRule{MinLength: 12, Lower: true},
		FlagOutsideRule: false,
	}
	settings := want.Settings()
	if len(settings) != 13 {
		t.Errorf("Settings gives %d keys, want 13", len(settings))
	}
	if got := RulesFromSettings(settings); got != want {
		t.Errorf("round trip = %+v, want %+v", got, want)
	}
	// A value that does not read keeps the default.
	odd := maps.Clone(settings)
	odd["password_accounts_min_length"] = "7"
	odd["password_links_upper"] = "yes"
	got := RulesFromSettings(odd)
	if got.Accounts.MinLength != PasswordMin || got.Links.Upper != DefaultLinkRule.Upper {
		t.Errorf("odd values = %+v", got)
	}
}

func TestRuleChangeAtSignIn(t *testing.T) {
	rule := PasswordRule{MinLength: 12}
	cases := []struct {
		pw                   string
		flagged, mark, clear bool
	}{
		{"short-one", false, true, false},
		{"short-one", true, false, false},
		{"long-enough-one", true, false, true},
		{"long-enough-one", false, false, false},
	}
	for _, c := range cases {
		mark, clear := RuleChangeAtSignIn(rule, c.pw, c.flagged)
		if mark != c.mark || clear != c.clear {
			t.Errorf("RuleChangeAtSignIn(%q, flagged %v) = %v, %v", c.pw, c.flagged, mark, clear)
		}
	}
	if !ChangeAsked(DefaultRules, true) || ChangeAsked(DefaultRules, false) ||
		ChangeAsked(PasswordRules{FlagOutsideRule: false}, true) {
		t.Error("ChangeAsked")
	}
}
