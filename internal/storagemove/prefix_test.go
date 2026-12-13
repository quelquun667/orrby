package storagemove

import (
	"testing"

	"github.com/quelquun667/orrby/internal/storage"
)

// prefixSamples are the prefixes of TestPrefixRuleMatchesStorage: empty,
// slashes, spaces (ASCII and not), nesting, and near misses.
var prefixSamples = []string{
	"", "/", "//", " ", " / ", "a", "a/", "/a", "/a/", " a/", "a/ ", "//a//", "a/b", "a/b/", "/a/b",
	"ab", "ab/", "b/", "orrby", "orrby/", "orrby-old/", "\u00a0a/", "a/\u3000", "\t/a\n", "a b/", " a b ",
}

// TestPrefixRuleMatchesStorage checks that decide.go's copy of the prefix
// rule, written again as that file imports no package of Orrby, gives
// storage.NormalizePrefix's and storage.PrefixesOverlap's answers on every
// pair of the samples, and that CanStart and EraseOldVerdict agree with it.
func TestPrefixRuleMatchesStorage(t *testing.T) {
	if len(prefixSamples) < 15 {
		t.Fatal("too few samples")
	}
	for _, a := range prefixSamples {
		if got, want := normalizePrefix(a), storage.NormalizePrefix(a); got != want {
			t.Errorf("normalizePrefix(%q) = %q, storage.NormalizePrefix = %q", a, got, want)
		}
		for _, b := range prefixSamples {
			got := prefixesOverlap(normalizePrefix(a), normalizePrefix(b))
			if want := storage.PrefixesOverlap(a, b); got != want {
				t.Errorf("overlap of %q and %q = %v, storage.PrefixesOverlap = %v", a, b, got, want)
			}
			if got := sameBucketOverlap(bucket("b", normalizePrefix(a)), bucket("b", normalizePrefix(b))); got != storage.PrefixesOverlap(a, b) {
				t.Errorf("sameBucketOverlap of %q and %q = %v", a, b, got)
			}
			// CanStart: the same prefix is the same storage (checked first), a
			// target without a prefix is refused, and an overlap is refused.
			f := goodFacts()
			f.Source, f.Target = bucket("b", a), bucket("b", b)
			want := RefuseNone
			switch {
			case storage.NormalizePrefix(a) == storage.NormalizePrefix(b):
				want = RefuseSameStorage
			case storage.NormalizePrefix(b) == "":
				want = RefusePrefixMissing
			case storage.PrefixesOverlap(a, b):
				want = RefusePrefixOverlap
			}
			if got := CanStart(f); got != want {
				t.Errorf("CanStart(%q, %q) = %q, want %q", a, b, got, want)
			}
			wantErase := RefuseNone
			if storage.NormalizePrefix(a) == storage.NormalizePrefix(b) {
				wantErase = RefuseOldIsCurrent
			}
			if got := EraseOldVerdict(Switched, bucket("b", a), bucket("b", b), true, false); got != wantErase {
				t.Errorf("EraseOldVerdict(%q, %q) = %q, want %q", a, b, got, wantErase)
			}
		}
	}
}
