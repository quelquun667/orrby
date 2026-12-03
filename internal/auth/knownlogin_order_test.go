package auth

import (
	"testing"
	"time"
)

// A known network wins over a known device whatever the order of the user's
// known logins: a device would add a per-(device, username) limit that the
// network does not need.
func TestNameLimitExemptionNetworkWinsInAnyOrder(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	const net, dev = "net:a", "dev:b"
	for name, known := range map[string][]KnownLogin{
		"network first": {{net, now.Add(-time.Hour)}, {dev, now.Add(-2 * time.Hour)}},
		"device first":  {{dev, now.Add(-time.Hour)}, {net, now.Add(-2 * time.Hour)}},
	} {
		if got := NameLimitExemption(known, net, dev, now, 60*24*time.Hour); got != ExemptNetwork {
			t.Errorf("%s: got %v, want ExemptNetwork", name, got)
		}
	}
}
