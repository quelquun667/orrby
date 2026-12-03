package auth

import (
	"testing"
	"time"
)

// The directory's password rule and the least number of kinds (#307).

func TestRuleFromDirectory(t *testing.T) {
	for _, c := range []struct {
		name       string
		minLength  int
		complexity bool
		want       PasswordRule
	}{
		{"none at all (AD default 0, no complexity)", 0, false, PasswordRule{MinLength: 8}},
		{"below the bound is raised to 8", 5, false, PasswordRule{MinLength: 8}},
		{"7 is raised to 8", 7, false, PasswordRule{MinLength: 8}},
		{"8 stays", 8, false, PasswordRule{MinLength: 8}},
		{"a usual domain: 7 and complex", 7, true, PasswordRule{MinLength: 8, MinKinds: 3}},
		{"12 and complex", 12, true, PasswordRule{MinLength: 12, MinKinds: 3}},
		{"128 stays", 128, false, PasswordRule{MinLength: 128}},
		{"AD allows up to 255: bounded to 128", 255, true, PasswordRule{MinLength: 128, MinKinds: 3}},
		{"negative reads as the bound", -3, false, PasswordRule{MinLength: 8}},
	} {
		if got := RuleFromDirectory(c.minLength, c.complexity); got != c.want {
			t.Errorf("%s: RuleFromDirectory(%d, %v) = %+v, want %+v", c.name, c.minLength, c.complexity, got, c.want)
		}
	}
}

func TestFollowDirectory(t *testing.T) {
	current := PasswordRule{MinLength: 10, Upper: true}
	// Not following: the reading never touches the rule.
	if next, changed := FollowDirectory(false, current, 14, true); changed || next != current {
		t.Errorf("not following: %+v, %v", next, changed)
	}
	// Following: the rule is the directory's, with no kind required by name.
	next, changed := FollowDirectory(true, current, 14, true)
	if !changed || next != (PasswordRule{MinLength: 14, MinKinds: 3}) {
		t.Errorf("following: %+v, %v", next, changed)
	}
	// The same reading again changes nothing.
	if next2, changed := FollowDirectory(true, next, 14, true); changed || next2 != next {
		t.Errorf("same reading: %+v, %v", next2, changed)
	}
	// The domain relaxes its complexity: back to no kinds.
	if next3, changed := FollowDirectory(true, next, 14, false); !changed || next3.MinKinds != 0 {
		t.Errorf("relaxed: %+v, %v", next3, changed)
	}
}

func TestCheckPasswordMinKinds(t *testing.T) {
	for _, c := range []struct {
		name string
		rule PasswordRule
		pw   string
		want string
	}{
		{"0 kinds: anything", PasswordRule{MinLength: 8}, "aaaaaaaa", ""},
		{"3 of 4 with 3 kinds", PasswordRule{MinLength: 8, MinKinds: 3}, "Abcdefg1", ""},
		{"3 of 4 with 4 kinds", PasswordRule{MinLength: 8, MinKinds: 3}, "Abcdef1!", ""},
		{"3 of 4 with 2 kinds", PasswordRule{MinLength: 8, MinKinds: 3}, "abcdefg1", FieldWeak},
		{"3 of 4 with 1 kind", PasswordRule{MinLength: 8, MinKinds: 3}, "abcdefgh", FieldWeak},
		{"any 3 of 4: lower, digit, special", PasswordRule{MinLength: 8, MinKinds: 3}, "abcdef1!", ""},
		{"4 of 4 with 3 kinds", PasswordRule{MinLength: 8, MinKinds: 4}, "Abcdefg1", FieldWeak},
		{"4 of 4", PasswordRule{MinLength: 8, MinKinds: 4}, "Abcdef1 ", ""},
		{"a space is a special kind", PasswordRule{MinLength: 8, MinKinds: 2}, "abcdefg h", ""},
		// The required kinds add up: 3 kinds are asked, and a digit is one of them.
		{"required kind adds up: missing", PasswordRule{MinLength: 8, MinKinds: 3, Digit: true}, "Abcdefgh", FieldWeak},
		{"required kind adds up: the count is short", PasswordRule{MinLength: 8, MinKinds: 3, Digit: true}, "abcdefg1", FieldWeak},
		{"required kind adds up: both", PasswordRule{MinLength: 8, MinKinds: 3, Digit: true}, "Abcdefg1", ""},
		// The length comes first.
		{"too short before weak", PasswordRule{MinLength: 12, MinKinds: 3}, "abc", FieldTooShort},
	} {
		if got := CheckPassword(c.rule, c.pw); got != c.want {
			t.Errorf("%s: CheckPassword(%+v, %q) = %q, want %q", c.name, c.rule, c.pw, got, c.want)
		}
	}
	if n := KindCount("Ab1!"); n != 4 {
		t.Errorf("KindCount = %d", n)
	}
	if n := KindCount("²ǅ"); n != 0 {
		t.Errorf("a number that is not a digit and a title-case letter are no kind: %d", n)
	}
}

func TestValidRuleMinKinds(t *testing.T) {
	for kinds, want := range map[int]string{-1: FieldInvalid, 0: "", 3: "", 4: "", 5: FieldInvalid} {
		if got := ValidRule(PasswordRule{MinLength: 10, MinKinds: kinds}); got != want {
			t.Errorf("ValidRule(minKinds %d) = %q, want %q", kinds, got, want)
		}
	}
}

func TestRulesSettingsKeepMinKinds(t *testing.T) {
	rules := DefaultRules
	rules.Accounts.MinKinds = 3
	back := RulesFromSettings(rules.Settings())
	if back != rules {
		t.Errorf("round trip = %+v, want %+v", back, rules)
	}
	// A value that does not read keeps the default; so does one out of range.
	for _, v := range []string{"x", "9", "-1"} {
		got := RulesFromSettings(map[string]string{"password_accounts_min_kinds": v})
		if got.Accounts.MinKinds != 0 {
			t.Errorf("min_kinds %q read as %d", v, got.Accounts.MinKinds)
		}
	}
	// AccountsSettings never carries a key of the links.
	for key := range rules.AccountsSettings() {
		if len(key) < len(settingAccounts) || key[:len(settingAccounts)] != settingAccounts {
			t.Errorf("AccountsSettings gave %q", key)
		}
	}
}

func TestDirectoryRuleSettings(t *testing.T) {
	if DirectoryFromSettings(map[string]string{}) != nil {
		t.Error("a reading from nothing")
	}
	at := time.Unix(1_700_000_000, 0).UTC()
	read := DirectoryRule{MinLength: 12, Complex: true, ReadAt: at}
	got := DirectoryFromSettings(read.Settings())
	if got == nil || *got != read {
		t.Errorf("round trip = %+v", got)
	}
	if FollowFromSettings(map[string]string{}) || !FollowFromSettings(map[string]string{SettingFollowDirectory: "1"}) {
		t.Error("FollowFromSettings")
	}
}
