package calobj

import (
	"strings"
	"testing"
)

// TestParseToken: the key of a collection may be "events", "reminders" or
// "e-<id>", "t-<id>" (1.9.0); anything else is refused.
func TestParseToken(t *testing.T) {
	for _, key := range []string{"events", "reminders", "e-123", "t-9", "e-9007199254740991", "a", strings.Repeat("a", 32)} {
		tok := Token(key, "0a1b2c3d", "5e6f7a8b", 41)
		k, gen, epoch, seq, ok := ParseToken(tok)
		if !ok || k != key || gen != "0a1b2c3d" || epoch != "5e6f7a8b" || seq != 41 {
			t.Errorf("ParseToken(%q) = %q %q %q %d %v", tok, k, gen, epoch, seq, ok)
		}
	}
	for _, key := range []string{"E-1", "-e", "e_1", "1e", "", "e.1", "e:1", "é", strings.Repeat("a", 33), "e 1"} {
		tok := Token(key, "0a1b2c3d", "5e6f7a8b", 41)
		if _, _, _, _, ok := ParseToken(tok); ok {
			t.Errorf("ParseToken(%q) accepted", tok)
		}
	}
}
