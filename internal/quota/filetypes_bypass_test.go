package quota

import "testing"

// TestFileTypeBypassAttempts: names a person may try to slip a refused
// extension through (check of #286). The server refuses "exe" and the
// "video/*" family.
func TestFileTypeBypassAttempts(t *testing.T) {
	rules := []Rule{
		{ID: 1, Scope: ScopeServer, Kind: KindExtension, Pattern: "exe", Effect: EffectDeny},
		{ID: 2, Scope: ScopeServer, Kind: KindMime, Pattern: "video/*", Effect: EffectDeny},
	}
	cases := []struct {
		name    string
		allowed bool
	}{
		{"a.exe", false},
		{"a.exe.txt", true},        // the real extension is txt
		{"a.txt.exe", false},       // the real extension is exe
		{"A.EXE", false},           // upper case
		{"a.ExE", false},           // mixed case
		{"\u00c9vil.EXE", false},   // accented upper case in the stem
		{"a.exe\u202e", false},     // right-to-left override at the end
		{"a\u202eexe.txt", true},   // override inside: the real extension is txt, only the display lies
		{"a.\u202eexe", false},     // override between the dot and the extension
		{"a.e\u200bxe", false},     // zero width space inside the extension
		{"a.exe\u2060", false},     // word joiner at the end
		{"a.exe\u00a0", false},     // no-break space at the end
		{"a.exe .", false},         // space then dot
		{"exe", true},              // no extension
		{"a", true},                // no extension
		{"", true},                 // empty
		{".exe", false},            // a dot file named like the extension
		{"a.mov", false},           // video family from the built-in table
		{"a.MKV.", false},          // family, upper case, trailing dot
		{"a.mov.txt", true},        // the real extension is txt
		{"a.txt.mov\u200d", false}, // joiner at the end
		{"a.exe:", false},          // internal/files accepts ":": the file is a.exe
		{"a.exe::$DATA", false},    // NTFS default stream
		{"a.exe:x", false},         // a named stream of a.exe
		{"a.exe::$DATA.", false},   // stream, then a trailing dot
		{"x: y.exe", false},        // a colon inside does not hide the extension
		{"note: a.txt", true},      // a colon in a harmless name
		{"a.mkv:s", false},         // family, with a stream
	}
	for _, c := range cases {
		got, _ := FileTypeAllowed(rules, c.name, MimeFromName(c.name), Place{})
		if got != c.allowed {
			t.Errorf("%q: allowed %v, want %v", c.name, got, c.allowed)
		}
	}
}
