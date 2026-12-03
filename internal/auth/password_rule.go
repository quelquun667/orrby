package auth

import (
	"strconv"
	"unicode"
	"unicode/utf8"
)

// FieldWeak is the field code of a password that lacks a kind of character
// its rule requires.
const FieldWeak = "weak"

// The bounds of a rule's minimum length (both rules), and the longest
// password whatever the rule.
const (
	RuleMinLengthLow  = 8
	RuleMinLengthHigh = 128
	// RuleMinKindsHigh is the most kinds a rule may ask for: all four.
	RuleMinKindsHigh = 4
)

// PasswordRule is a password rule: a minimum length in characters (Unicode
// code points), the kinds of character it requires one by one, and the least
// number of kinds out of the four it asks for (MinKinds, 0 to 4: the
// complexity rule of a Windows domain is 3). The two add up: a password must
// hold every required kind and at least MinKinds kinds.
type PasswordRule struct {
	MinLength int  `json:"minLength"`
	MinKinds  int  `json:"minKinds"`
	Upper     bool `json:"upper"`
	Lower     bool `json:"lower"`
	Digit     bool `json:"digit"`
	Special   bool `json:"special"`
}

// PasswordRules are the two rules of the server, and whether a person whose
// password no longer follows the accounts' rule is asked to change it.
type PasswordRules struct {
	Accounts        PasswordRule `json:"accounts"`
	Links           PasswordRule `json:"links"`
	FlagOutsideRule bool         `json:"flagOutsideRule"`
}

// The rules of 0.5.0, which a server without settings keeps: accounts at
// least 10 characters of any kind, links at least 8 with the four kinds.
var (
	DefaultAccountRule = PasswordRule{MinLength: PasswordMin}
	DefaultLinkRule    = PasswordRule{MinLength: 8, Upper: true, Lower: true, Digit: true, Special: true}
	DefaultRules       = PasswordRules{Accounts: DefaultAccountRule, Links: DefaultLinkRule, FlagOutsideRule: true}
)

// The kinds of character, in the order of the rule.
const (
	KindUpper   = "upper"
	KindLower   = "lower"
	KindDigit   = "digit"
	KindSpecial = "special"
)

// kindsOf reports which kinds of character p holds: an upper-case letter
// (Lu), a lower-case letter (Ll), a decimal digit (Nd), and a special
// character, anything neither a letter nor a number (a space counts). A
// title-case letter, a letter without case or a number that is not a digit
// (²) is none of them. The browser checks the same classes
// (web/src/lib/auth/rules.ts).
func kindsOf(p string) (upper, lower, digit, special bool) {
	for _, r := range p {
		switch {
		case unicode.IsUpper(r):
			upper = true
		case unicode.IsLower(r):
			lower = true
		case unicode.IsDigit(r):
			digit = true
		case !unicode.IsLetter(r) && !unicode.IsNumber(r):
			special = true
		}
	}
	return upper, lower, digit, special
}

// KindCount is the number of kinds of character, out of four, p holds.
func KindCount(p string) int {
	upper, lower, digit, special := kindsOf(p)
	n := 0
	for _, found := range []bool{upper, lower, digit, special} {
		if found {
			n++
		}
	}
	return n
}

// MissingKinds gives the kinds of character rule requires and p lacks, in
// the order upper, lower, digit, special.
func MissingKinds(rule PasswordRule, p string) []string {
	upper, lower, digit, special := kindsOf(p)
	var missing []string
	for _, k := range []struct {
		name          string
		wanted, found bool
	}{{KindUpper, rule.Upper, upper}, {KindLower, rule.Lower, lower}, {KindDigit, rule.Digit, digit}, {KindSpecial, rule.Special, special}} {
		if k.wanted && !k.found {
			missing = append(missing, k.name)
		}
	}
	return missing
}

// CheckPassword is the one password rule of accounts and links. It returns
// "" when p follows rule, or the first field code in the order required,
// too_short, too_long, weak (a required kind is missing). Lengths count
// Unicode code points; the longest password is PasswordMax whatever the
// rule. A string that is not UTF-8 is invalid. weak also covers a password
// that holds fewer than MinKinds kinds.
func CheckPassword(rule PasswordRule, p string) string {
	switch n := utf8.RuneCountInString(p); {
	case n == 0:
		return FieldRequired
	case !utf8.ValidString(p):
		return FieldInvalid
	case n < rule.MinLength:
		return FieldTooShort
	case n > PasswordMax:
		return FieldTooLong
	case len(MissingKinds(rule, p)) > 0, KindCount(p) < rule.MinKinds:
		return FieldWeak
	}
	return ""
}

// ValidRule gives the field code of a rule an administrator sets: its
// minimum length is 8 to 128 and its number of kinds 0 to 4.
func ValidRule(rule PasswordRule) string {
	if rule.MinLength < RuleMinLengthLow || rule.MinLength > RuleMinLengthHigh ||
		rule.MinKinds < 0 || rule.MinKinds > RuleMinKindsHigh {
		return FieldInvalid
	}
	return ""
}

// The settings keys of the rules (migration 00032): password_accounts_* and
// password_links_*, and password_flag_outside_rule.
const (
	settingAccounts = "password_accounts_"
	settingLinks    = "password_links_"
	SettingFlag     = "password_flag_outside_rule"
)

// RulesFromSettings reads the rules from the settings keys (key to value);
// a key not there, or a value that does not read, keeps its default.
func RulesFromSettings(settings map[string]string) PasswordRules {
	rules := DefaultRules
	readRule(settings, settingAccounts, &rules.Accounts)
	readRule(settings, settingLinks, &rules.Links)
	readBool(settings, SettingFlag, &rules.FlagOutsideRule)
	return rules
}

func readRule(settings map[string]string, prefix string, rule *PasswordRule) {
	if v, ok := settings[prefix+"min_length"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= RuleMinLengthLow && n <= RuleMinLengthHigh {
			rule.MinLength = n
		}
	}
	if v, ok := settings[prefix+"min_kinds"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= RuleMinKindsHigh {
			rule.MinKinds = n
		}
	}
	readBool(settings, prefix+"upper", &rule.Upper)
	readBool(settings, prefix+"lower", &rule.Lower)
	readBool(settings, prefix+"digit", &rule.Digit)
	readBool(settings, prefix+"special", &rule.Special)
}

func readBool(settings map[string]string, key string, b *bool) {
	switch settings[key] {
	case "1":
		*b = true
	case "0":
		*b = false
	}
}

// Settings gives the settings keys and values of rules, all of them.
func (rules PasswordRules) Settings() map[string]string {
	out := map[string]string{SettingFlag: boolSetting(rules.FlagOutsideRule)}
	rules.Accounts.putSettings(settingAccounts, out)
	rules.Links.putSettings(settingLinks, out)
	return out
}

// AccountsSettings gives the settings keys and values of the accounts' rule
// alone (what the directory's rule rewrites; the links' never change).
func (rules PasswordRules) AccountsSettings() map[string]string {
	out := map[string]string{}
	rules.Accounts.putSettings(settingAccounts, out)
	return out
}

func (rule PasswordRule) putSettings(prefix string, out map[string]string) {
	out[prefix+"min_length"] = strconv.Itoa(rule.MinLength)
	out[prefix+"min_kinds"] = strconv.Itoa(rule.MinKinds)
	out[prefix+"upper"] = boolSetting(rule.Upper)
	out[prefix+"lower"] = boolSetting(rule.Lower)
	out[prefix+"digit"] = boolSetting(rule.Digit)
	out[prefix+"special"] = boolSetting(rule.Special)
}

func boolSetting(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// RuleChangeAtSignIn decides, at a sign-in with the right password p, what
// to record: mark when p no longer follows rule and was not flagged yet,
// clear when it follows the rule again but was flagged (the rule was
// relaxed). Never a refusal: an older password is only flagged.
func RuleChangeAtSignIn(rule PasswordRule, p string, flagged bool) (mark, clear bool) {
	outside := CheckPassword(rule, p) != ""
	return outside && !flagged, !outside && flagged
}

// ChangeAsked says whether a person is asked to change their password: it
// was found outside the rule at a sign-in, and the server asks for it.
func ChangeAsked(rules PasswordRules, outsideRule bool) bool {
	return outsideRule && rules.FlagOutsideRule
}
