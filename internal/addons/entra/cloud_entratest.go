//go:build entratest

package entra

import (
	"crypto/x509"
	"net/url"
	"os"
	"strings"
)

// This file exists only with the build tag entratest, never in a published
// build (release.yml and the Dockerfile pass no tag): it adds the "test"
// cloud, which points at a fake Graph and a fake OIDC provider on this
// machine, for the trial of the real binary without a tenant.
//
//	ORRBY_ENTRA_TEST_BASE  https://127.0.0.1:<port> or https://localhost:<port>
//	ORRBY_ENTRA_TEST_CA    PEM file of the fake server's CA, the only one trusted
func init() {
	testCloud = func() (Endpoints, *x509.CertPool, bool) {
		base := os.Getenv("ORRBY_ENTRA_TEST_BASE")
		u, err := url.Parse(base)
		if err != nil || u.Scheme != "https" || u.Port() == "" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") ||
			u.Path != "" || u.RawQuery != "" || u.User != nil || u.Fragment != "" || strings.HasSuffix(base, "/") {
			return Endpoints{}, nil, false
		}
		pem, err := os.ReadFile(os.Getenv("ORRBY_ENTRA_TEST_CA")) //nolint:gosec // G703: a file the operator of the trial names, in a test build only
		if err != nil {
			return Endpoints{}, nil, false
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return Endpoints{}, nil, false
		}
		return endpoints(base, base, base), pool, true
	}
}
