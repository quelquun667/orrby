package netguard

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestBlocked(t *testing.T) {
	t.Parallel()
	for addr, blocked := range map[string]bool{
		// The assertions of the api package's blockedAddr test, kept as they are.
		"169.254.169.254": true, "fe80::1": true, "0.0.0.0": true, "::": true, "224.0.0.1": true,
		"fd00:ec2::254": true, "::ffff:169.254.169.254": true,
		"192.168.1.20": false, "10.0.0.5": false, "127.0.0.1": false, "::1": false, "203.0.113.7": false,
		// Added: Alibaba's metadata, and NAT64 judged by the IPv4 it carries.
		"100.100.100.200": true, "::ffff:100.100.100.200": true, "100.100.100.201": false,
		"64:ff9b::a9fe:a9fe": true, "64:ff9b::6464:64c8": true, "64:ff9b::": true,
		"64:ff9b::c0a8:114": false, "64:ff9b::cb00:7107": false, "64:ff9b:1::a9fe:a9fe": false,
	} {
		if Blocked(netip.MustParseAddr(addr)) != blocked {
			t.Errorf("Blocked(%s) = %v", addr, !blocked)
		}
	}
}

func TestControl(t *testing.T) {
	t.Parallel()
	for addr, blocked := range map[string]bool{
		"169.254.169.254:80": true, "[64:ff9b::a9fe:a9fe]:80": true, "100.100.100.200:80": true,
		"[fe80::1%eth0]:80": true, "not an address": true, "minio.lan:9000": true,
		"127.0.0.1:9000": false, "[::1]:9000": false, "192.168.1.20:9000": false,
	} {
		err := Control("tcp", addr, nil)
		if (err != nil) != blocked || err != nil && !errors.Is(err, ErrBlocked) {
			t.Errorf("Control(%s) = %v, want blocked %v", addr, err, blocked)
		}
	}
}

// TestControlStopsTheDial: a dialer with Control fails before it sends
// anything, whatever name led to the address.
func TestControlStopsTheDial(t *testing.T) {
	t.Parallel()
	d := &net.Dialer{Timeout: 5 * time.Second, Control: Control}
	start := time.Now()
	_, err := d.DialContext(context.Background(), "tcp", "169.254.169.254:80")
	if !errors.Is(err, ErrBlocked) || time.Since(start) > time.Second {
		t.Errorf("dial to the metadata service = %v after %v, want ErrBlocked at once", err, time.Since(start))
	}
}
