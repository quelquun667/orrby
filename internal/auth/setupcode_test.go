package auth

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestSetupCodeExpired(t *testing.T) {
	printed := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		after time.Duration
		want  bool
	}{
		{-time.Minute, false},
		{0, false},
		{59 * time.Minute, false},
		{time.Hour - time.Nanosecond, false},
		{time.Hour, true},
		{61 * time.Minute, true},
		{48 * time.Hour, true},
	} {
		if got := SetupCodeExpired(printed, printed.Add(c.after)); got != c.want {
			t.Errorf("SetupCodeExpired after %v = %v, want %v", c.after, got, c.want)
		}
	}
}

// The wall clock decides. A time from time.Now also carries a monotonic
// reading that stops during a suspend; no test can make the two differ without
// sleeping the machine, so this one pins what can be: a reading that has the
// monotonic clock and one that does not give the same answer, whichever side
// carries it.
func TestSetupCodeExpiredReadsTheWallClock(t *testing.T) {
	printed := time.Now() // has a monotonic reading
	wallOnly := printed.Round(0)
	for _, c := range []struct {
		name         string
		printed, now time.Time
	}{
		{"monotonic then wall", printed, wallOnly.Add(time.Hour)},
		{"wall then monotonic", wallOnly, printed.Add(time.Hour)},
		{"both monotonic", printed, printed.Add(time.Hour)},
	} {
		if !SetupCodeExpired(c.printed, c.now) {
			t.Errorf("%s: SetupCodeExpired after one hour = false, want true", c.name)
		}
		if SetupCodeExpired(c.printed, c.now.Add(-time.Nanosecond)) {
			t.Errorf("%s: SetupCodeExpired just before one hour = true, want false", c.name)
		}
	}
}

func TestNewSetupCode(t *testing.T) {
	group := `[` + setupCodeAlphabet + `]{4}`
	format := regexp.MustCompile(`^` + group + `-` + group + `-` + group + `$`)
	seen := map[string]bool{}
	used := map[rune]bool{}
	for range 500 {
		code, err := NewSetupCode()
		if err != nil {
			t.Fatalf("NewSetupCode() error = %v", err)
		}
		if !format.MatchString(code) {
			t.Fatalf("code %q does not look like XXXX-XXXX-XXXX from the alphabet", code)
		}
		if seen[code] {
			t.Fatalf("code %q came twice in 500 draws", code)
		}
		seen[code] = true
		for _, r := range strings.ReplaceAll(code, "-", "") {
			used[r] = true
		}
	}
	// 6,000 characters drawn: every one of the 31 letters and digits shows up.
	if len(used) != len(setupCodeAlphabet) {
		t.Errorf("%d distinct characters used, want all %d", len(used), len(setupCodeAlphabet))
	}
}

func TestSetupCodeAlphabetHasNoLookAlikes(t *testing.T) {
	for _, r := range "01ILO" {
		if strings.ContainsRune(setupCodeAlphabet, r) {
			t.Errorf("alphabet contains look-alike %q", r)
		}
	}
	if len(setupCodeAlphabet) != 31 {
		t.Errorf("alphabet has %d characters, want 31", len(setupCodeAlphabet))
	}
}

func TestNormalizeSetupCode(t *testing.T) {
	for typed, want := range map[string]string{
		"K7QM-4XJ2-PR8T":           "K7QM4XJ2PR8T",
		"k7qm4xj2pr8t":             "K7QM4XJ2PR8T",
		" k7qm - 4xj2 - pr8t ":     "K7QM4XJ2PR8T",
		"K7QM\t4XJ2\tPR8T":         "K7QM4XJ2PR8T",
		"K7QM\u00a04XJ2PR8T":       "K7QM4XJ2PR8T",
		"K7QM\u00854XJ2PR8T":       "K7QM4XJ2PR8T",
		"K7QM\u20134XJ2\u2014PR8T": "K7QM4XJ2PR8T",
		"K7QM\u22124XJ2\u2010PR8T": "K7QM4XJ2PR8T",
		"":                         "",
	} {
		if got := NormalizeSetupCode(typed); got != want {
			t.Errorf("NormalizeSetupCode(%q) = %q, want %q", typed, got, want)
		}
	}
}

func TestSetupCodeMatches(t *testing.T) {
	const code = "K7QM-4XJ2-PR8T"
	for _, typed := range []string{"K7QM-4XJ2-PR8T", "k7qm4xj2pr8t", " K7QM 4XJ2 PR8T "} {
		if !SetupCodeMatches(code, typed) {
			t.Errorf("SetupCodeMatches(%q) = false, want true", typed)
		}
	}
	for _, typed := range []string{"", "K7QM-4XJ2-PR8U", "K7QM-4XJ2-PR8", "K7QM-4XJ2-PR8TT", "K7QM-4XJ2", "K7QM-4XJ2-PR8T" + strings.Repeat(" ", 60)} {
		if SetupCodeMatches(code, typed) {
			t.Errorf("SetupCodeMatches(%q) = true, want false", typed)
		}
	}
	// Once setup is done the code is empty, and nothing matches it.
	for _, typed := range []string{"", "-", " "} {
		if SetupCodeMatches("", typed) {
			t.Errorf("SetupCodeMatches(\"\", %q) = true, want false", typed)
		}
	}
}
