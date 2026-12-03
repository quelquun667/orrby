package addonhost

import (
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/files"
)

// The host's ValidName is the core's name rule (files.ValidateName), and
// the test host's copy of it (an addon's test may not import the core)
// says the same on every case.
func TestHostValidName(t *testing.T) {
	cases := map[string]bool{
		"notes.txt":                   true,
		"Rapport 2026.pdf":            true,
		"famille 👨\u200d👩\u200d👧.jpg": true,
		"":                            false,
		".":                           false,
		"..":                          false,
		"a/b":                         false,
		" espace.txt":                 false,
		"espace.txt ":                 false,
		"facture\u202etxt.exe":        false,
		"zéro\u200blargeur":           false,
		"ligne\nnouvelle":             false,
		strings.Repeat("a", 255):      true,
		strings.Repeat("a", 256):      false,
		"\xff":                        false,
	}
	h := &host{}
	test := &addontest.Host{}
	for name, want := range cases {
		if got := h.ValidName(name); got != want {
			t.Errorf("host.ValidName(%q) = %v, want %v", name, got, want)
		}
		if got := test.ValidName(name); got != (files.ValidateName(name) == "") {
			t.Errorf("addontest.Host.ValidName(%q) = %v, the core says %v", name, got, files.ValidateName(name) == "")
		}
	}
}
