package auth

import (
	"strconv"
	"time"
)

// The directory's password rule (#307): what the ldap addon reads from the
// domain, how it maps to the rule of the local accounts, and the settings
// keys that keep the last reading and whether the accounts follow it.
//
// The rule followed is the accounts' one only, and only for the accounts
// that live in Orrby: a directory account's password is judged by the
// directory itself. The links' rule never follows it.
const (
	// SettingFollowDirectory is "1" while the accounts' rule follows the
	// directory's (default "0").
	SettingFollowDirectory = "password_follow_directory"
	// The last reading of the directory's rule, kept whether it is followed
	// or not: the minimum length, "1" when the domain asks for complexity,
	// and when it was read (Unix seconds).
	SettingDirectoryMinLength = "password_directory_min_length"
	SettingDirectoryComplex   = "password_directory_complex"
	SettingDirectoryReadAt    = "password_directory_read_at"
)

// DirectoryComplexKinds is the number of kinds a domain asks for under
// DOMAIN_PASSWORD_COMPLEX: three out of four (upper, lower, digit, special),
// as Windows does.
const DirectoryComplexKinds = 3

// DirectoryRule is the last rule read from the directory, and when.
type DirectoryRule struct {
	MinLength int       `json:"minLength"`
	Complex   bool      `json:"complex"`
	ReadAt    time.Time `json:"readAt"`
}

// RuleFromDirectory maps the directory's rule to a password rule: the minimum
// length of the domain (minPwdLength) bounded to 8 to 128, three kinds out of
// four when the domain asks for complexity (bit 1 of pwdProperties,
// DOMAIN_PASSWORD_COMPLEX) and none otherwise. No kind is required by name.
func RuleFromDirectory(minLength int, complexity bool) PasswordRule {
	rule := PasswordRule{MinLength: min(max(minLength, RuleMinLengthLow), RuleMinLengthHigh)}
	if complexity {
		rule.MinKinds = DirectoryComplexKinds
	}
	return rule
}

// FollowFromSettings reads whether the accounts follow the directory.
func FollowFromSettings(settings map[string]string) bool {
	return settings[SettingFollowDirectory] == "1"
}

// DirectoryFromSettings reads the last rule read from the directory, nil
// when none was read (or the keys do not read).
func DirectoryFromSettings(settings map[string]string) *DirectoryRule {
	length, err := strconv.Atoi(settings[SettingDirectoryMinLength])
	if err != nil {
		return nil
	}
	at, err := strconv.ParseInt(settings[SettingDirectoryReadAt], 10, 64)
	if err != nil {
		return nil
	}
	return &DirectoryRule{MinLength: length, Complex: settings[SettingDirectoryComplex] == "1", ReadAt: time.Unix(at, 0).UTC()}
}

// Settings gives the settings keys and values of the reading.
func (d DirectoryRule) Settings() map[string]string {
	return map[string]string{
		SettingDirectoryMinLength: strconv.Itoa(d.MinLength),
		SettingDirectoryComplex:   boolSetting(d.Complex),
		SettingDirectoryReadAt:    strconv.FormatInt(d.ReadAt.Unix(), 10),
	}
}

// FollowDirectory decides what a reading of the directory's rule does to the
// accounts' rule: next is the rule they have from now on, changed whether it
// differs from current. Not following, next stays current (the reading is
// only kept).
func FollowDirectory(follow bool, current PasswordRule, readMinLength int, readComplexity bool) (next PasswordRule, changed bool) {
	if !follow {
		return current, false
	}
	next = RuleFromDirectory(readMinLength, readComplexity)
	return next, next != current
}
