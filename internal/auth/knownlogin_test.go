package auth

import (
	"testing"
	"time"
)

func TestNameLimitExemption(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	const age = 30 * 24 * time.Hour
	at := func(ago time.Duration) time.Time { return now.Add(-ago) }
	const net, dev = "net:192.0.2.1", "dev:aa"
	for _, tc := range []struct {
		name    string
		known   []KnownLogin
		network string
		device  string
		want    Exemption
	}{
		{"nothing known", nil, net, dev, NotExempt},
		{"other places only", []KnownLogin{{"net:192.0.2.2", at(time.Hour)}, {"dev:bb", at(time.Hour)}}, net, dev, NotExempt},
		{"known network", []KnownLogin{{net, at(time.Hour)}}, net, "", ExemptNetwork},
		{"known network, 29 days", []KnownLogin{{net, at(29 * 24 * time.Hour)}}, net, "", ExemptNetwork},
		{"network exactly 30 days old", []KnownLogin{{net, at(age)}}, net, "", NotExempt},
		{"network too old", []KnownLogin{{net, at(age + time.Second)}}, net, "", NotExempt},
		{"dated in the future", []KnownLogin{{net, now.Add(time.Hour)}}, net, "", ExemptNetwork},
		{"known device", []KnownLogin{{dev, at(time.Hour)}}, net, dev, ExemptDevice},
		{"device too old", []KnownLogin{{dev, at(age)}}, net, dev, NotExempt},
		{"no token sent", []KnownLogin{{dev, at(time.Hour)}}, net, "", NotExempt},
		{"network wins over device", []KnownLogin{{dev, at(time.Hour)}, {net, at(2 * time.Hour)}}, net, dev, ExemptNetwork},
		{"old network, recent device", []KnownLogin{{net, at(age * 2)}, {dev, at(time.Hour)}}, net, dev, ExemptDevice},
		{"empty keys never match", []KnownLogin{{"", at(time.Hour)}}, "", "", NotExempt},
	} {
		if got := NameLimitExemption(tc.known, tc.network, tc.device, now, age); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}
