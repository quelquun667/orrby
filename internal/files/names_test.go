package files

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/auth"
)

func TestValidateName(t *testing.T) {
	for name, want := range map[string]string{
		"rapport.pdf":                       "",
		"Photos de l’été 2026":              "",
		".env":                              "",
		"a..b":                              "",
		"日本語のファイル.txt":                      "",
		strings.Repeat("a", NameMaxBytes):   "",
		"":                                  auth.FieldRequired,
		strings.Repeat("a", NameMaxBytes+1): auth.FieldTooLong,
		strings.Repeat("é", 128):            auth.FieldTooLong, // 256 bytes
		".":                                 auth.FieldInvalid,
		"..":                                auth.FieldInvalid,
		"a/b":                               auth.FieldInvalid,
		"a\x00b":                            auth.FieldInvalid,
		"a\nb":                              auth.FieldInvalid,
		"a\x7fb":                            auth.FieldInvalid,
		"a\u0085b":                          auth.FieldInvalid,
		" lead":                             auth.FieldInvalid,
		"trail ":                            auth.FieldInvalid,
		"\xff\xfe":                          auth.FieldInvalid,
		// Format characters (Unicode Cf) are invisible: they let a name fake
		// its extension or hide a difference.
		"photo 😀.png":          "",
		"invoice\u202Etxt.exe": auth.FieldInvalid, // right-to-left override
		"a\u2066b":             auth.FieldInvalid, // left-to-right isolate
		"a\u200Bb":             auth.FieldInvalid, // zero-width space
		// The joiners stay allowed: emoji and some scripts need them.
		"famille 👨\u200D👩\u200D👧.jpg": "",
		"می\u200Cخواهم.txt":           "",
		"a\u2060b":                    auth.FieldInvalid, // word joiner
		"\uFEFFbom":                   auth.FieldInvalid,
		"a\u00ADb":                    auth.FieldInvalid, // soft hyphen
		"tag\U000E0041":               auth.FieldInvalid,
	} {
		if got := ValidateName(name); got != want {
			t.Errorf("ValidateName(%q) = %q, want %q", name, got, want)
		}
	}
}

func takenIn(names ...string) func(string) bool {
	set := map[string]bool{}
	for _, n := range names {
		set[n] = true
	}
	return func(n string) bool { return set[n] }
}

func TestUniqueName(t *testing.T) {
	cases := []struct {
		name  string
		isDir bool
		taken []string
		want  string
	}{
		{"photo.jpg", false, nil, "photo.jpg"},
		{"photo.jpg", false, []string{"photo.jpg"}, "photo (2).jpg"},
		{"photo.jpg", false, []string{"photo.jpg", "photo (2).jpg"}, "photo (3).jpg"},
		{"archive.tar.gz", false, []string{"archive.tar.gz"}, "archive.tar (2).gz"},
		{".env", false, []string{".env"}, ".env (2)"},
		{"README", false, []string{"README"}, "README (2)"},
		{"v1.2", true, []string{"v1.2"}, "v1.2 (2)"},
		{"Photos", true, []string{"Photos", "Photos (2)"}, "Photos (3)"},
	}
	for _, c := range cases {
		if got := UniqueName(c.name, c.isDir, takenIn(c.taken...)); got != c.want {
			t.Errorf("UniqueName(%q, dir=%v, taken %v) = %q, want %q", c.name, c.isDir, c.taken, got, c.want)
		}
	}
}

// A name at the length limit stays within it, without splitting a character,
// and keeps its extension.
func TestUniqueNameStaysValid(t *testing.T) {
	long := strings.Repeat("é", 125) + ".jpg" // 254 bytes
	got := UniqueName(long, false, takenIn(long))
	if ValidateName(got) != "" || !utf8.ValidString(got) || !strings.HasSuffix(got, " (2).jpg") {
		t.Errorf("UniqueName(long) = %q (%d bytes), want a valid name ending in \" (2).jpg\"", got, len(got))
	}
	spaced := strings.Repeat("a", 247) + " b.jpg" // shortening leaves a trailing space
	got = UniqueName(spaced, false, takenIn(spaced))
	if ValidateName(got) != "" {
		t.Errorf("UniqueName(spaced) = %q, invalid: %s", got, ValidateName(got))
	}
}
