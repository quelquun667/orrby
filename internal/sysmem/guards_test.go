package sysmem

import "testing"

// A negative total is unknown too: no limit is set from it.
func TestGoLimitUnknownTotal(t *testing.T) {
	for _, total := range []int64{0, -1, -1 << 40} {
		if got := GoLimit(total); got != 0 {
			t.Errorf("GoLimit(%d) = %d, want 0", total, got)
		}
	}
}

// A cgroup v1 that says "no limit" with a huge number is no limit.
func TestParseCgroupUnlimited(t *testing.T) {
	for _, s := range []string{"9223372036854771712\n", "1152921504606846976", "max", "0", "-1"} {
		if got := parseCgroup([]byte(s)); got != 0 {
			t.Errorf("parseCgroup(%q) = %d, want 0", s, got)
		}
	}
	if got := parseCgroup([]byte("536870912\n")); got != 536870912 {
		t.Errorf("a real limit: %d", got)
	}
}
