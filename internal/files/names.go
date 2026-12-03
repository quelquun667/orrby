// Package files holds the rules of files and folders that do not need the
// database: names, conflicts. The API handlers apply them.
package files

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/auth"
)

// NameMaxBytes is the longest name, in UTF-8 bytes, like most file systems.
const NameMaxBytes = 255

// MaxFolderDepth is how many folders deep a folder may be, the one at the
// space root being 1. SQLite stops a cascade of deletes nested about 1,000
// deep; this keeps every tree far from that.
const MaxFolderDepth = 64

// ValidateName returns the field code (auth.Field*) of the first rule a file
// or folder name breaks, or "" when it is acceptable. The frontend's
// validateName (web/src/lib/files/names.ts) applies the same rules in the
// same order: required, too_long, invalid.
//
// A name is refused when it is "." or "..", holds "/", a control character
// or a hidden format character (see IsHiddenFormat), is not valid UTF-8, or
// starts or ends with a space (the UI trims what people type, so such a name
// is a bug or a forged request).
func ValidateName(name string) string {
	if name == "" {
		return auth.FieldRequired
	}
	if len(name) > NameMaxBytes {
		return auth.FieldTooLong
	}
	if name == "." || name == ".." || !utf8.ValidString(name) || strings.TrimSpace(name) != name {
		return auth.FieldInvalid
	}
	for _, r := range name {
		if r == '/' || unicode.IsControl(r) || IsHiddenFormat(r) {
			return auth.FieldInvalid
		}
	}
	return ""
}

// IsHiddenFormat reports an invisible format character (Unicode Cf) that
// can fake a name: bidi controls such as U+202E make "invoice<U+202E>txt.exe" read as
// "invoiceexe.txt", and zero-width characters hide a difference between two
// names. The two joiners U+200C and U+200D are allowed: emoji such as 👨‍👩‍👧
// and scripts such as Persian and Devanagari need them.
func IsHiddenFormat(r rune) bool {
	return r != '\u200C' && r != '\u200D' && unicode.Is(unicode.Cf, r)
}

// UniqueName returns name if it is free, otherwise the first free one of
// "name (2).ext", "name (3).ext"... The extension is what follows the last
// dot, except for a name that starts with its only dot (".env (2)"). A folder
// has no extension. taken reports whether a name is used in the folder (the
// caller compares as the database does).
func UniqueName(name string, isDir bool, taken func(string) bool) string {
	if !taken(name) {
		return name
	}
	base, ext := name, ""
	if !isDir {
		if i := strings.LastIndexByte(name, '.'); i > 0 {
			base, ext = name[:i], name[i:]
		}
	}
	for n := 2; ; n++ {
		suffix := " (" + strconv.Itoa(n) + ")"
		b := base
		// Keep the result within NameMaxBytes: shorten the base, never the
		// suffix or the extension, and never split a character.
		for len(b)+len(suffix)+len(ext) > NameMaxBytes && b != "" {
			_, size := utf8.DecodeLastRuneInString(b)
			b = b[:len(b)-size]
		}
		candidate := strings.TrimRight(b, " ") + suffix + ext
		if !taken(candidate) {
			return candidate
		}
	}
}
