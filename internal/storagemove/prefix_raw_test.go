package storagemove

import "testing"

// TestPrefixesOverlapRaw: prefixes given as typed, not normalized: near
// names are two storages, nesting is one inside the other (D-6).
func TestPrefixesOverlapRaw(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"orrby", "orrby2", false},
		{"a", "ab", false},
		{"/a", "ab/", false},
		{"a/", "a/b/", true},
		{"a", "a/b", true},
		{"/a/", "a", true},
		{"", "x", true},
	} {
		if got := prefixesOverlap(c.a, c.b); got != c.want {
			t.Errorf("prefixesOverlap(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
		if got := prefixesOverlap(c.b, c.a); got != c.want {
			t.Errorf("prefixesOverlap(%q, %q) = %v, want %v", c.b, c.a, got, c.want)
		}
	}
}
