package auth

import (
	"regexp"
	"unicode/utf8"
)

// Field error codes, shared with the frontend.
const (
	FieldRequired = "required"
	FieldTooShort = "too_short"
	FieldTooLong  = "too_long"
	FieldInvalid  = "invalid"
	FieldTaken    = "taken"
)

// Credential limits, the same as the frontend's. Lengths count Unicode code
// points.
const (
	UsernameMin = 3
	UsernameMax = 32
	PasswordMin = 10
	PasswordMax = 256
)

var usernamePattern = regexp.MustCompile(`^[a-z][a-z0-9._-]*$`)

// ValidateUsername returns "" for a valid username, or the first field error
// code in the order required, too_short, too_long, invalid. A username is 3 to
// 32 characters: lowercase letters, digits, '.', '_' and '-', starting with a
// letter.
func ValidateUsername(s string) string {
	switch n := utf8.RuneCountInString(s); {
	case n == 0:
		return FieldRequired
	case n < UsernameMin:
		return FieldTooShort
	case n > UsernameMax:
		return FieldTooLong
	case !usernamePattern.MatchString(s):
		return FieldInvalid
	}
	return ""
}
