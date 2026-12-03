package checkup

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// The data directory's subdirectories data.writable probes when they exist:
// local blobs, unfinished uploads, the database copies.
var dataSubdirs = []string{"files", "uploads", "backups"}

// probePrefix starts the name of the file data.writable writes then deletes.
const probePrefix = ".orrby-checkup-"

// checkDataDir checks that the data directory and its subdirectories can be
// written (data.writable) and are kept to the process user (data.owner).
func checkDataDir(in Input) []Finding {
	if in.DataDir == "" {
		return []Finding{
			{ID: "data.writable", Status: Unchecked, Reason: "measure_failed"},
			{ID: "data.owner", Status: Unchecked, Reason: "measure_failed"},
		}
	}
	return []Finding{checkWritable(in.DataDir), checkOwner(in.DataDir)}
}

// checkWritable writes, flushes and deletes a small file in the data
// directory and in each of its subdirectories that exists (S3 has no files/,
// a new instance no backups/ yet). The first failure is the finding.
func checkWritable(dataDir string) Finding {
	dirs := []string{dataDir}
	for _, sub := range dataSubdirs {
		p := filepath.Join(dataDir, sub)
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			dirs = append(dirs, p)
		}
	}
	for _, d := range dirs {
		if err := probeWrite(d); err != nil {
			return Finding{ID: "data.writable", Status: Problem, Reason: "not_writable",
				Params: map[string]any{"path": d, "error": shortError(err)}}
		}
	}
	return Finding{ID: "data.writable", Status: OK, Params: map[string]any{"path": dataDir}}
}

func probeWrite(dir string) (err error) {
	var b [8]byte
	_, _ = rand.Read(b[:])
	path := filepath.Join(dir, probePrefix+hex.EncodeToString(b[:]))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: a name chosen here, in the data directory
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(path)) }()
	if _, err := f.Write([]byte("orrby")); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// shortError keeps the system's reason ("permission denied", "read-only file
// system"), without the path the finding already gives.
func shortError(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// FileOwner is what data.owner reads of a directory.
type FileOwner struct {
	UID, GID int
	Mode     fs.FileMode
}

// ProcessIDs is the user and group Orrby runs as.
type ProcessIDs struct {
	UID, GID int
}

// OwnerFinding is data.owner for path: a warning other_owner when the
// directory is not owned by the process user (an update run as another user,
// a volume created by root: writes fail later), then open_to_others when
// other users can list it (the files of every user are below).
func OwnerFinding(path string, o FileOwner, p ProcessIDs) Finding {
	f := Finding{ID: "data.owner", Status: OK, Params: map[string]any{
		"path": path, "uid": o.UID, "gid": o.GID, "processUid": p.UID, "processGid": p.GID,
		"mode": fmt.Sprintf("%04o", o.Mode.Perm()),
	}}
	switch {
	case o.UID != p.UID:
		f.Status, f.Reason = Warning, "other_owner"
	case o.Mode.Perm()&0o004 != 0:
		f.Status, f.Reason = Warning, "open_to_others"
	}
	return f
}

func checkOwner(dataDir string) Finding {
	o, err := fileOwner(dataDir)
	if err != nil {
		return Finding{ID: "data.owner", Status: Unchecked, Reason: "measure_failed",
			Params: map[string]any{"path": dataDir, "error": shortError(err)}}
	}
	f := OwnerFinding(dataDir, o, processIDs())
	if f.Status != OK {
		return f
	}
	// The local blobs are what others must not list.
	files := filepath.Join(dataDir, "files")
	if fo, err := fileOwner(files); err == nil {
		if ff := OwnerFinding(files, fo, processIDs()); ff.Status != OK {
			return ff
		}
	}
	return f
}

// SecretKeyFinding is secrets.key. The store locked is a problem. Otherwise
// it is ok "saved", even with secrets stored: the reminder to back
// secret.key up is the param remind ("backup") and not a warning, or the
// checkup of an S3 instance could never be all green. S3 chosen reminds too,
// before its keys are stored: the wizard's checkup runs before setup saves
// them, and that is when the owner wants the reminder.
func SecretKeyFinding(in Input) Finding {
	f := Finding{ID: "secrets.key", Status: OK, Reason: "saved",
		Params: map[string]any{"path": in.SecretKeyPath, "count": in.SecretCount}}
	switch {
	case in.VaultLocked:
		f.Status, f.Reason = Problem, "locked"
		f.Params["reason"] = in.VaultReason
	case in.SecretCount > 0 || in.Storage.Kind == storage.KindS3:
		f.Params["remind"] = "backup"
	}
	return f
}

func checkSecretKey(in Input) Finding { return SecretKeyFinding(in) }

// CertFinding judges the certificate chain a server sent for host at now.
// Trust is checked first, then the name, then the dates; trust and name are
// checked at a time inside the leaf's validity, so that an expired
// certificate from a known authority reads "expired", not "untrusted". A
// clock behind the certificate's start (a Raspberry Pi without a clock
// battery) says nothing about the certificate: unchecked clock_behind.
func CertFinding(chain []*x509.Certificate, host string, roots *x509.CertPool, now time.Time) Finding {
	f := Finding{ID: "https.certificate", Status: OK, Params: map[string]any{"host": host}}
	if len(chain) == 0 {
		f.Status, f.Reason = Unchecked, "unreachable"
		return f
	}
	leaf := chain[0]
	f.Params["notAfter"] = leaf.NotAfter.UTC().Format(time.RFC3339)
	f.Params["issuer"] = leaf.Issuer.CommonName
	f.Params["names"] = strings.Join(leaf.DNSNames, ", ")

	at := now
	if at.Before(leaf.NotBefore) {
		at = leaf.NotBefore
	}
	if at.After(leaf.NotAfter) {
		at = leaf.NotAfter
	}
	inter := x509.NewCertPool()
	for _, c := range chain[1:] {
		inter.AddCert(c)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, CurrentTime: at}); err != nil {
		f.Status, f.Reason = Problem, "untrusted"
		return f
	}
	if err := leaf.VerifyHostname(host); err != nil {
		f.Status, f.Reason = Problem, "wrong_name"
		return f
	}
	if now.Before(leaf.NotBefore) {
		f.Status, f.Reason = Unchecked, "clock_behind"
		f.Params["notBefore"] = leaf.NotBefore.UTC().Format(time.RFC3339)
		return f
	}
	left := leaf.NotAfter.Sub(now)
	days := int64(left / (24 * time.Hour))
	f.Params["daysLeft"] = days
	switch {
	case !now.Before(leaf.NotAfter):
		f.Status, f.Reason = Problem, "expired"
		f.Params["daysLeft"] = int64(0)
	case left < CertProblemDays*24*time.Hour:
		f.Status, f.Reason = Problem, "expires_soon"
	case left < CertWarnDays*24*time.Hour:
		f.Status, f.Reason = Warning, "expires_soon"
	}
	return f
}

// dialTLS connects to addr and returns the chain the server sent, without
// judging it (CertFinding does).
func dialTLS(ctx context.Context, addr, serverName string) ([]*x509.Certificate, error) {
	d := tls.Dialer{Config: &tls.Config{
		ServerName:         serverName,
		InsecureSkipVerify: true, //nolint:gosec // G402: the chain is read here, then verified by CertFinding
		MinVersion:         tls.VersionTLS12,
	}}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	tc, ok := conn.(*tls.Conn)
	if !ok {
		return nil, errors.New("checkup: not a TLS connection")
	}
	return tc.ConnectionState().PeerCertificates, nil
}

// checkCertificate looks at the certificate ORRBY_BASE_URL serves. Orrby does
// not terminate TLS: a proxy in front does, and Orrby often cannot reach its
// own public address (NAT without hairpin, split DNS), so a failed connection
// is unchecked, never a problem.
func (c Checker) checkCertificate(ctx context.Context, in Input, now time.Time) Finding {
	f := Finding{ID: "https.certificate", Status: Unchecked}
	if strings.TrimSpace(in.BaseURL) == "" {
		f.Reason = "no_base_url"
		return f
	}
	u, err := url.Parse(in.BaseURL)
	if err != nil || u.Hostname() == "" {
		f.Reason = "no_base_url"
		return f
	}
	host := u.Hostname()
	f.Params = map[string]any{"host": host}
	if !strings.EqualFold(u.Scheme, "https") {
		f.Reason = "plain_http"
		return f
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	dctx, cancel := context.WithTimeout(ctx, CertDialTimeout)
	defer cancel()
	chain, err := c.DialTLS(dctx, net.JoinHostPort(host, port), host)
	if err != nil || len(chain) == 0 {
		f.Reason = "unreachable"
		return f
	}
	return CertFinding(chain, host, c.Roots, now)
}

// ProxyFinding is proxy.trusted: a warning undeclared when a peer outside
// ORRBY_TRUSTED_PROXIES sent at least ProxyMinRequests requests with proxy
// headers, so that every client shares its address and its rate limits;
// otherwise ok declared (proxies are listed) or direct. Fewer requests say
// nothing: anyone can send the headers, and the admin must not be led to
// trust that client.
func ProxyFinding(trusted []netip.Prefix, peer ProxyPeer) Finding {
	f := Finding{ID: "proxy.trusted", Status: OK, Reason: "direct"}
	switch {
	case peer.Addr != "" && peer.Requests >= ProxyMinRequests:
		f.Status, f.Reason = Warning, "undeclared"
		f.Params = map[string]any{"peer": peer.Addr, "requests": peer.Requests,
			"lastSeen": peer.LastSeen.UTC().Format(time.RFC3339)}
	case len(trusted) > 0:
		f.Reason = "declared"
		names := make([]string, len(trusted))
		for i, p := range trusted {
			names[i] = p.String()
		}
		f.Params = map[string]any{"proxies": strings.Join(names, ", "), "count": len(trusted)}
	}
	return f
}

func checkProxy(in Input) Finding { return ProxyFinding(in.TrustedProxies, in.UntrustedProxy) }
