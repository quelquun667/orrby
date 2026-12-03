package sso

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"slices"
	"testing"
)

// The certificate details of a failed test list the IP addresses of the
// certificate (SAN IP) as well as its DNS names: a provider reached by
// address shows the address the administrator typed.
func TestCertificateDetailsListTheIPAddresses(t *testing.T) {
	c := &x509.Certificate{
		DNSNames:    []string{"dex.example.org", "localhost"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	d := classify(&tls.CertificateVerificationError{UnverifiedCertificates: []*x509.Certificate{c}, Err: errors.New("x509: unknown authority")})
	if d.Problem != ProblemCertificate || d.Cert == nil {
		t.Fatalf("classify = %+v, want a certificate problem with details", d)
	}
	want := []string{"dex.example.org", "localhost", "127.0.0.1", "::1"}
	if !slices.Equal(d.Cert.Names, want) {
		t.Errorf("names = %v, want %v", d.Cert.Names, want)
	}
}
