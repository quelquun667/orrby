// Package netguard keeps Orrby's outgoing connections to a service chosen by
// a user (an S3 endpoint) away from the addresses that would expose the host:
// the cloud metadata services above all.
//
// The check runs on every connection (Control), not only when the endpoint
// is entered: a name may resolve to a public address when it is checked and
// to 169.254.169.254 when it is used (DNS rebinding), or change after setup.
package netguard

import (
	"errors"
	"fmt"
	"net/netip"
	"syscall"
)

// ErrBlocked is the error of a connection Control refused.
var ErrBlocked = errors.New("netguard: address blocked")

var (
	// awsMetadataV6 is the IPv6 address of AWS's instance metadata service.
	awsMetadataV6 = netip.MustParseAddr("fd00:ec2::254")
	// alibabaMetadata is Alibaba Cloud's metadata service, outside the
	// link-local range.
	alibabaMetadata = netip.MustParseAddr("100.100.100.200")
	// nat64 is the well-known NAT64 prefix (RFC 6052): 64:ff9b::a9fe:a9fe
	// reaches 169.254.169.254 through a NAT64 gateway.
	nat64 = netip.MustParsePrefix("64:ff9b::/96")
)

// Blocked reports the addresses Orrby never contacts for a user-chosen
// service: link-local addresses (169.254.0.0/16 with the cloud metadata
// services, fe80::/10), AWS's IPv6 and Alibaba's metadata addresses,
// unspecified and multicast addresses, and an address of the NAT64 prefix
// 64:ff9b::/96 whose embedded IPv4 is blocked. Private and loopback
// addresses are allowed: a MinIO on the local network or on the same host is
// a normal setup.
func Blocked(a netip.Addr) bool {
	a = a.Unmap()
	if a.Is6() && nat64.Contains(a) {
		b := a.As16()
		a = netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
	}
	return a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsInterfaceLocalMulticast() ||
		a.IsMulticast() || a.IsUnspecified() || a == awsMetadataV6 || a == alibabaMetadata
}

// Control is a net.Dialer.Control: it runs once the name is resolved, before
// each connection, and refuses a blocked address (and one it cannot read).
func Control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %q is not an address", ErrBlocked, address)
	}
	if Blocked(ap.Addr()) {
		return fmt.Errorf("%w: %s", ErrBlocked, ap.Addr())
	}
	return nil
}
