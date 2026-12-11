package auth

import (
	"strings"
	"testing"
)

func TestCheckAccountPassword(t *testing.T) {
	cases := []struct {
		name, pw, user, want string
	}{
		{"good", "Velvet harbor 42", "alex", ""},
		{"too short first", "alex", "alex", FieldTooShort},
		{"empty first", "", "alex", FieldRequired},
		{"username", "my-alex-password", "alex", FieldHasUsername},
		{"username upper case", "My-ALEX-Password", "Alex", FieldHasUsername},
		{"username trimmed", "my-alex-password", "  alex ", FieldHasUsername},
		{"username too short to count", "my-al-password-x", "al", ""},
		{"no username", "Velvet harbor 42", "", ""},
		{"repetitive", "aaaaaaaaaa", "alex", FieldRepetitive},
		{"repetitive four kinds", "abcdabcdabcd", "alex", FieldRepetitive},
		{"repetitive case folded", "AaBbCcDdAaBb", "alex", FieldRepetitive},
		{"five kinds pass", "abcdeabcdeab", "alex", ""},
		{"common", "azertyuiop", "alex", FieldCommon},
		{"common upper case", "AZERTYuiop", "alex", FieldCommon},
		{"common french", "motdepasse", "alex", FieldCommon},
		{"common digits", "1234567890", "alex", FieldCommon},
		{"username before repetitive", "alexalexalex", "alex", FieldHasUsername},
		{"repetitive before common", "1111111111", "alex", FieldRepetitive},
		{"username before common", "azertyuiop", "azerty", FieldHasUsername},
		// Edge spaces and format characters (Cf) do not hide a refusal.
		{"username split by a zero width space", "al\u200bex-velvet-42", "alex", FieldHasUsername},
		{"common with an edge space", "azertyuiop ", "alex", FieldCommon},
		{"common with a leading space", "  motdepasse", "alex", FieldCommon},
		{"common split by a zero width space", "azerty\u200buiop", "alex", FieldCommon},
		{"common split by a joiner and a word joiner", "azer\u200dty\u2060uiop", "alex", FieldCommon},
		{"common with a byte order mark", "\ufeffazertyuiop", "alex", FieldCommon},
		{"repetitive padded with format characters", "aaaaaaaaaa\u200b\u200c\u200d\u2060", "alex", FieldRepetitive},
		{"emojis count as characters", "\U0001F600\U0001F601\U0001F602\U0001F923\U0001F600\U0001F601\U0001F602\U0001F923\U0001F600\U0001F601", "alex", FieldRepetitive},
		{"five emojis pass", "\U0001F600\U0001F601\U0001F602\U0001F923\U0001F973\U0001F600\U0001F601\U0001F602\U0001F923\U0001F973", "alex", ""},
		{"inner space is kept", "azerty uiop", "alex", ""},
		{"a space is not a refusal", "Velvet harbor 42 ", "alex", ""},
	}
	// The rule's own code comes first.
	if got := CheckAccountPassword(PasswordRule{MinLength: 10, Digit: true}, "aaaaaaaaaa", "alex"); got != FieldWeak {
		t.Errorf("rule first: got %q, want %q", got, FieldWeak)
	}
	for _, c := range cases {
		if got := CheckAccountPassword(DefaultAccountRule, c.pw, c.user); got != c.want {
			t.Errorf("%s: CheckAccountPassword(%q, %q) = %q, want %q", c.name, c.pw, c.user, got, c.want)
		}
	}
}

// Every entry of the list is found, and nothing next to one is.
func TestCommonPasswordsSearch(t *testing.T) {
	lines := strings.Split(strings.TrimSuffix(commonPasswords, "\n"), "\n")
	for _, l := range lines {
		if !isCommonPassword(l) {
			t.Fatalf("entry %q not found", l)
		}
		for _, near := range []string{l + "\x7f", l[:len(l)-1] + "\x00" + l[len(l)-1:], l + " "} {
			if isCommonPassword(near) {
				t.Fatalf("%q found, not in the list", near)
			}
		}
	}
	for _, p := range []string{"", "a", "        ", "zzzzzzzzzzzzzzzzzzzzzzzz", "!!!!!!!!", "azertyuiop\nazertyuiop"} {
		if isCommonPassword(p) {
			t.Errorf("%q found", p)
		}
	}
}

// The embedded file: sorted by bytes, each line once, lower case printable
// ASCII, 8 characters or more, every line ended by "\n", 48,540 lines.
func TestCommonPasswordsFile(t *testing.T) {
	if !strings.HasSuffix(commonPasswords, "\n") {
		t.Fatal("the list does not end with a newline")
	}
	lines := strings.Split(strings.TrimSuffix(commonPasswords, "\n"), "\n")
	if len(lines) != 48540 {
		t.Errorf("%d lines, want 48540", len(lines))
	}
	minLen := len(lines[0])
	for i, l := range lines {
		if len(l) < commonMinLength {
			t.Fatalf("line %d %q: shorter than %d", i+1, l, commonMinLength)
		}
		minLen = min(minLen, len(l))
		for _, c := range []byte(l) {
			if c < 0x20 || c > 0x7e || ('A' <= c && c <= 'Z') {
				t.Fatalf("line %d %q: byte %#x", i+1, l, c)
			}
		}
		if i > 0 && lines[i-1] >= l {
			t.Fatalf("line %d %q: not after %q", i+1, l, lines[i-1])
		}
	}
	if minLen != commonMinLength {
		t.Errorf("shortest entry %d, commonMinLength %d", minLen, commonMinLength)
	}
}

func BenchmarkCheckAccountPassword(b *testing.B) {
	for _, pw := range []string{"Velvet harbor 42", "azertyuiop"} {
		b.Run(pw, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				CheckAccountPassword(DefaultAccountRule, pw, "alex")
			}
		})
	}
}
