package ldap

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	ber "github.com/go-asn1-ber/asn1-ber"
	goldap "github.com/go-ldap/ldap/v3"
)

// Deadlines of the directory (plan v0.7 §1.3): 5 s to reach a server, 10 s
// for each operation.
var (
	dialTimeout = 5 * time.Second
	opTimeout   = 10 * time.Second
)

// errTLS wraps a failure of the TLS handshake (an unknown CA, a wrong
// name, an expired certificate): Test shows the presented certificate.
type errTLS struct {
	err  error
	cert *x509.Certificate
}

func (e *errTLS) Error() string { return "ldap: TLS: " + e.err.Error() }
func (e *errTLS) Unwrap() error { return e.err }

// tlsConfig is the TLS of one server: the system's roots plus the
// setting's CA, TLS 1.2 at least, the name taken from the address. It never
// sets InsecureSkipVerify.
func tlsConfig(s Settings, u *url.URL) (*tls.Config, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if s.CACert != "" {
		cas, err := ParseCA(s.CACert)
		if err != nil {
			return nil, err
		}
		for _, c := range cas {
			pool.AddCert(c)
		}
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    pool,
		ServerName: u.Hostname(),
	}, nil
}

// presented returns the certificate of a failed verification, if any.
func presented(err error) *x509.Certificate {
	var ua x509.UnknownAuthorityError
	var ci x509.CertificateInvalidError
	var he x509.HostnameError
	var ve *tls.CertificateVerificationError
	switch {
	case errors.As(err, &ve) && len(ve.UnverifiedCertificates) > 0:
		return ve.UnverifiedCertificates[0]
	case errors.As(err, &ua):
		return ua.Cert
	case errors.As(err, &ci):
		return ci.Cert
	case errors.As(err, &he):
		return he.Certificate
	}
	return nil
}

// dialOne opens a TLS connection to one server: ldaps:// directly, ldap://
// through StartTLS, and nothing goes over the wire in plain text but the
// StartTLS request itself.
func dialOne(ctx context.Context, s Settings, raw string) (*goldap.Conn, error) {
	u, key := ParseServer(raw)
	if key != "" {
		return nil, errors.New("ldap: invalid server address")
	}
	cfg, err := tlsConfig(s, u)
	if err != nil {
		return nil, err
	}
	d := &net.Dialer{Timeout: dialTimeout}
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) < dialTimeout {
		d.Deadline = dl
	}
	var c *goldap.Conn
	switch u.Scheme {
	case "ldaps":
		c, err = goldap.DialURL(u.String(), goldap.DialWithDialer(d), goldap.DialWithTLSConfig(cfg))
		if err != nil {
			if cert := presented(err); cert != nil {
				return nil, &errTLS{err: err, cert: cert}
			}
			return nil, err
		}
	case "ldap":
		c, err = goldap.DialURL(u.String(), goldap.DialWithDialer(d))
		if err != nil {
			return nil, err
		}
		c.SetTimeout(opTimeout)
		if err := c.StartTLS(cfg); err != nil {
			_ = c.Close()
			// go-ldap formats the handshake's error with %v: the presented
			// certificate is lost, only the kind of failure is known.
			if cert := presented(err); cert != nil || strings.Contains(err.Error(), "TLS handshake failed") {
				return nil, &errTLS{err: err, cert: cert}
			}
			return nil, fmt.Errorf("ldap: StartTLS refused: %w", err)
		}
	default:
		return nil, errors.New("ldap: plain LDAP is refused")
	}
	if st, ok := c.TLSConnectionState(); !ok || !st.HandshakeComplete {
		_ = c.Close()
		return nil, errors.New("ldap: the connection is not encrypted")
	}
	c.SetTimeout(opTimeout)
	return c, nil
}

// dial tries the servers in order and returns the first connection; the
// context closes it when done. The error is the last server's.
func dial(ctx context.Context, s Settings) (*goldap.Conn, func(), error) {
	err := errors.New("ldap: no server")
	for _, raw := range s.Servers {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		var c *goldap.Conn
		c, err = dialOne(ctx, s, raw)
		if err != nil {
			continue
		}
		stop := context.AfterFunc(ctx, func() { _ = c.Close() })
		return c, func() { stop(); _ = c.Close() }, nil
	}
	return nil, nil, err
}

// serviceConn is a connection bound as the service account.
func serviceConn(ctx context.Context, s Settings, password string) (*goldap.Conn, func(), error) {
	if password == "" {
		return nil, nil, errNoPassword
	}
	c, done, err := dial(ctx, s)
	if err != nil {
		return nil, nil, err
	}
	if err := c.Bind(s.BindDN, password); err != nil {
		done()
		return nil, nil, &errBind{err: err}
	}
	return c, done, nil
}

// errBind is a refused bind of the service account.
type errBind struct{ err error }

func (e *errBind) Error() string { return "ldap: service account bind: " + e.err.Error() }
func (e *errBind) Unwrap() error { return e.err }

// errNoPassword: the service account has no password in the vault (never
// set, or erased because the address changed).
var errNoPassword = errors.New("ldap: the service account's password is not set")

// unreachable reports whether err means the directory did not answer (a
// network error, a timeout, a closed connection), as opposed to an answer.
func unreachable(err error) bool {
	if err == nil {
		return false
	}
	var le *goldap.Error
	if errors.As(err, &le) {
		return le.ResultCode == goldap.ErrorNetwork || le.ResultCode == goldap.LDAPResultBusy ||
			le.ResultCode == goldap.LDAPResultUnavailable || le.ResultCode == goldap.LDAPResultServerDown ||
			le.ResultCode == goldap.LDAPResultTimeout || le.ResultCode == goldap.LDAPResultTimeLimitExceeded
	}
	return true
}

// maxMessageBytes bounds one LDAP message read from the server (F3 of the
// review): an attribute of 2 GiB from a hostile server is refused while
// read, not kept. go-ldap is the only user of asn1-ber in the binary.
const maxMessageBytes = 16 << 20

func init() { ber.MaxPacketLengthBytes = maxMessageBytes }

// searchAll runs a paged search (500 a page) and stops past limit entries:
// errTooMany, counted at each entry read, so that a server that ignores
// the page size never fills the memory. It asks the server for at most
// limit+1 entries too. Each page has its own deadline.
func searchAll(c *goldap.Conn, req *goldap.SearchRequest, limit int) ([]*goldap.Entry, error) {
	paging := goldap.NewControlPaging(pageSize)
	req.Controls = append(req.Controls, paging)
	req.SizeLimit = limit + 1
	var out []*goldap.Entry
	for {
		ctrls, err := searchPage(c, req, limit, &out)
		if err != nil {
			return nil, err
		}
		ctrl, ok := goldap.FindControl(ctrls, goldap.ControlTypePaging).(*goldap.ControlPaging)
		if !ok || len(ctrl.Cookie) == 0 {
			return out, nil
		}
		paging.SetCookie(ctrl.Cookie)
	}
}

// searchPage reads one page into out, entry by entry, and gives up past
// limit entries in all.
func searchPage(c *goldap.Conn, req *goldap.SearchRequest, limit int, out *[]*goldap.Entry) ([]goldap.Control, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res := c.SearchAsync(ctx, req, 64)
	for res.Next() {
		if e := res.Entry(); e != nil {
			*out = append(*out, e)
			if len(*out) > limit {
				return nil, errTooMany
			}
		}
	}
	if err := res.Err(); err != nil {
		if goldap.IsErrorWithCode(err, goldap.LDAPResultSizeLimitExceeded) {
			return nil, errTooMany
		}
		return nil, err
	}
	return res.Controls(), nil
}

const (
	pageSize = 500
	// maxEntries bounds one sync (plan v0.7 §1.2).
	maxEntries = 50000
	// maxValueBytes bounds a text attribute kept from the directory.
	maxValueBytes = 1024
)

var errTooMany = errors.New("ldap: more than 50,000 entries")
