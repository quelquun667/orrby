package sysmem

import "testing"

func TestMaxTriangles(t *testing.T) {
	for _, c := range []struct {
		total int64
		want  int
	}{
		{0, 2_000_000}, {-1, 2_000_000}, {512 * mib, 1_000_000}, {2 * gib, 1_000_000},
		{2*gib + 1, 2_000_000}, {8 * gib, 2_000_000},
	} {
		if got := MaxTriangles(c.total); got != c.want {
			t.Errorf("MaxTriangles(%d) = %d, want %d", c.total, got, c.want)
		}
	}
}
