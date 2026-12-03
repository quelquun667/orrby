package directory

import (
	"testing"
	"time"
)

// A link asks the provider for a fresh sign-in: the token's auth_time must
// not be older than the start (less a minute); one without auth_time
// passes (owner's decision, 2026-11-27).
func TestDecideLinkStaleLogin(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	cases := []struct {
		name     string
		authTime time.Time
		want     LinkDecision
		why      string
	}{
		{"just after the start", start.Add(5 * time.Second), LinkCreate, ""},
		{"at the start", start, LinkCreate, ""},
		{"a little before: the clocks differ", start.Add(-time.Minute), LinkCreate, ""},
		{"too old by a second", start.Add(-61 * time.Second), LinkRefuse, LinkRefusedStaleLogin},
		{"an hour ago: the provider did not ask again", start.Add(-time.Hour), LinkRefuse, LinkRefusedStaleLogin},
		{"no auth_time", time.Time{}, LinkCreate, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, r := linkCase()
			p.LinkStart = start
			r.Identity.AuthTime = tc.authTime
			if got, why := DecideLink(p, r); got != tc.want || why != tc.why {
				t.Errorf("DecideLink = %v, %q; want %v, %q", got, why, tc.want, tc.why)
			}
		})
	}
	// The person comes before the identity: a stale login on another
	// session still reads as the session's refusal.
	p, r := linkCase()
	p.LinkStart, r.Identity.AuthTime, r.Session = start, start.Add(-time.Hour), "x"
	if _, why := DecideLink(p, r); why != LinkRefusedSession {
		t.Errorf("reason = %q, want the session's", why)
	}
}

// A link lives LinkTTL and a sign-in PendingTTL: the expiries are not in
// the order of arrival, and a link that has expired behind a sign-in that
// has not is purged all the same.
func TestPendingStorePurgesExpiredLinksBehindSignIns(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := NewPendingStore(func() time.Time { return now })
	if _, err := s.Put("a", "a", Pending{State: "signin"}); err != nil { // lives 10 minutes
		t.Fatal(err)
	}
	for range 3 {
		if _, err := s.Put("b", "b", Pending{State: "link", LinkUser: 7}); err != nil { // lives 5 minutes
			t.Fatal(err)
		}
	}
	now = now.Add(LinkTTL + time.Second)
	if _, err := s.Put("c", "c", Pending{State: "signin2"}); err != nil {
		t.Fatal(err)
	}
	if n := s.Len(); n != 2 {
		t.Errorf("%d entries kept, want the 2 sign-ins (the 3 expired links purged)", n)
	}
	now = now.Add(PendingTTL)
	if _, err := s.Put("c", "c", Pending{State: "signin3"}); err != nil || s.Len() != 1 {
		t.Errorf("after 10 minutes more: %v, %d entries, want the new one only", err, s.Len())
	}
}
