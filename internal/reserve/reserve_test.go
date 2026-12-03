package reserve

import (
	"testing"
	"time"
)

func TestHolds(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	recent, old := now.Add(-ActiveFor+time.Second), now.Add(-ActiveFor)
	cases := []struct {
		name  string
		u     Upload
		holds bool
		owes  int64
	}{
		{"created a moment ago, no byte", Upload{LastWrite: recent, Size: 10}, true, 10},
		{"written at this very instant", Upload{LastWrite: now, Received: 4, Size: 10}, true, 6},
		{"dated ahead of now (the clock went back)", Upload{LastWrite: now.Add(3 * time.Hour), Received: 4, Size: 10}, true, 6},
		{"written a moment ago", Upload{LastWrite: recent, Received: 4, Size: 10}, true, 6},
		{"idle an hour, no byte", Upload{LastWrite: old, Size: 10}, false, 0},
		{"idle an hour, some bytes", Upload{LastWrite: old, Received: 4, Size: 10}, false, 0},
		{"no data file, no byte", Upload{Size: 10}, false, 0},
		{"its creation still runs", Upload{Creating: true, LastWrite: old, Size: 10}, true, 10},
		{"its creation still runs, no data file", Upload{Creating: true, Size: 10}, true, 10},
		{"every byte arrived, idle", Upload{LastWrite: old, Received: 10, Size: 10}, true, 0},
		{"an empty file", Upload{LastWrite: old}, true, 0},
	}
	for _, c := range cases {
		if got := Holds(c.u, now); got != c.holds {
			t.Errorf("%s: Holds = %v, want %v", c.name, got, c.holds)
		}
		if got := Owes(c.u, now); got != c.owes {
			t.Errorf("%s: Owes = %d, want %d", c.name, got, c.owes)
		}
	}
}
