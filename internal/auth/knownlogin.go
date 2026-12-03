package auth

import "time"

// KnownLogin is a place a user logged in from with the right password: a
// network or a device, named by an opaque key, and when that last happened.
type KnownLogin struct {
	Key  string
	Last time.Time
}

// Exemption says whether a login attempt skips the per-username limit, and
// why.
type Exemption int

const (
	// NotExempt: the attempt counts in the per-username limit.
	NotExempt Exemption = iota
	// ExemptNetwork: the user logged in from this network recently. The
	// per-(network, username) limit still applies.
	ExemptNetwork
	// ExemptDevice: the attempt carries a device token the user got at a
	// recent login. The caller must count it per (device, username) instead,
	// since the token works from any network.
	ExemptDevice
)

// NameLimitExemption decides whether an attempt on a user skips the
// per-username limit (issue #86). known are the user's known logins; network
// and device are the keys of the attempt ("" for no device token). A known
// login counts while it is younger than maxAge; one dated in the future (the
// clock went back) counts too. A network match wins over a device match, as
// it needs no extra limit.
//
// Without this, failures from many addresses lock a user out everywhere: the
// per-username limit is shared by all addresses and checked before the
// password.
func NameLimitExemption(known []KnownLogin, network, device string, now time.Time, maxAge time.Duration) Exemption {
	oldest := now.Add(-maxAge)
	got := NotExempt
	for _, k := range known {
		if !k.Last.After(oldest) {
			continue
		}
		switch {
		case network != "" && k.Key == network:
			return ExemptNetwork
		case device != "" && k.Key == device:
			got = ExemptDevice
		}
	}
	return got
}
