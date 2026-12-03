package api

import (
	"context"
	"errors"
	"net/netip"
	"testing"
)

// TestEndpointAllowed fixes what the form refuses at once (422) and what it
// leaves to the per-connection check: a name that does not resolve is
// allowed (the test reports dns; the S3 transport refuses a blocked address
// on every connection, see netguard.Control).
func TestEndpointAllowed(t *testing.T) {
	t.Parallel()
	s := &Server{lookupIP: func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "minio.lan":
			return []netip.Addr{netip.MustParseAddr("192.168.1.20")}, nil
		case "alibaba.evil":
			return []netip.Addr{netip.MustParseAddr("100.100.100.200")}, nil
		case "nat64.evil":
			return []netip.Addr{netip.MustParseAddr("203.0.113.7"), netip.MustParseAddr("64:ff9b::a9fe:a9fe")}, nil
		}
		return nil, errors.New("no such host")
	}}
	for ep, want := range map[string]bool{
		"http://minio.lan:9000": true, "http://127.0.0.1:9000": true, "http://[::1]:9000": true,
		"http://does-not-resolve.invalid": true, // the dns choice
		"http://100.100.100.200":          false, "http://[64:ff9b::a9fe:a9fe]:9000": false,
		"http://alibaba.evil": false, "http://nat64.evil": false, "http://169.254.169.254": false,
		"http://[64:ff9b::c0a8:114]:9000": true, // NAT64 to a private address
	} {
		if got := s.endpointAllowed(t.Context(), ep); got != want {
			t.Errorf("endpointAllowed(%s) = %v, want %v", ep, got, want)
		}
	}
}
