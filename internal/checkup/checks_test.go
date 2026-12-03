package checkup

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

var certNow = time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pool *x509.CertPool
}

func newCA(t *testing.T) testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test CA"},
		NotBefore: certNow.AddDate(-5, 0, 0), NotAfter: certNow.AddDate(5, 0, 0),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return testCA{cert, key, pool}
}

// leaf issues a certificate for names, valid from notBefore to notAfter;
// a nil ca makes it self-signed.
func leaf(t *testing.T, ca *testCA, names []string, notBefore, notAfter time.Time) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: names[0]},
		NotBefore: notBefore, NotAfter: notAfter, DNSNames: names,
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:    x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	parent, signer := tmpl, key
	if ca != nil {
		parent, signer = ca.cert, ca.key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, signer)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return cert, key
}

func TestCertFinding(t *testing.T) {
	ca := newCA(t)
	day := 24 * time.Hour
	good, _ := leaf(t, &ca, []string{"orrby.example"}, certNow.Add(-60*day), certNow.Add(60*day))
	soon, _ := leaf(t, &ca, []string{"orrby.example"}, certNow.Add(-60*day), certNow.Add(10*day))
	verySoon, _ := leaf(t, &ca, []string{"orrby.example"}, certNow.Add(-60*day), certNow.Add(3*day))
	expired, _ := leaf(t, &ca, []string{"orrby.example"}, certNow.Add(-90*day), certNow.Add(-day))
	otherName, _ := leaf(t, &ca, []string{"other.example"}, certNow.Add(-60*day), certNow.Add(60*day))
	selfSigned, _ := leaf(t, nil, []string{"orrby.example"}, certNow.Add(-60*day), certNow.Add(60*day))
	selfExpired, _ := leaf(t, nil, []string{"orrby.example"}, certNow.Add(-90*day), certNow.Add(-day))
	future, _ := leaf(t, &ca, []string{"orrby.example"}, certNow.Add(30*day), certNow.Add(120*day))
	for _, tc := range []struct {
		name   string
		cert   *x509.Certificate
		now    time.Time
		status Status
		reason string
	}{
		{"valid for 60 days", good, certNow, OK, ""},
		{"10 days left", soon, certNow, Warning, "expires_soon"},
		{"3 days left", verySoon, certNow, Problem, "expires_soon"},
		{"expired, from a known authority", expired, certNow, Problem, "expired"},
		{"wrong name", otherName, certNow, Problem, "wrong_name"},
		{"self-signed", selfSigned, certNow, Problem, "untrusted"},
		// Trust is judged before the dates: a self-signed expired
		// certificate reads untrusted, which a renewal would not fix.
		{"self-signed and expired", selfExpired, certNow, Problem, "untrusted"},
		// The clock went back (no clock battery): the certificate does not
		// start yet on our clock, which says nothing about it.
		{"our clock is behind its start", future, certNow, Unchecked, "clock_behind"},
		// The same certificate once the clock is right again.
		{"the clock is right again", future, certNow.Add(31 * day), OK, ""},
		// A clock that goes back between two checkups: judged on the new time
		// (17 days left), nothing kept from the earlier run.
		{"the clock went back a week", soon, certNow.Add(-7 * day), Warning, "expires_soon"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := CertFinding([]*x509.Certificate{tc.cert}, "orrby.example", ca.pool, tc.now)
			if f.ID != "https.certificate" || f.Status != tc.status || f.Reason != tc.reason {
				t.Errorf("finding = %s %q, want %s %q (%v)", f.Status, f.Reason, tc.status, tc.reason, f.Params)
			}
		})
	}
	if f := CertFinding([]*x509.Certificate{soon}, "orrby.example", ca.pool, certNow); f.Params["daysLeft"] != int64(10) ||
		f.Params["issuer"] != "Test CA" || f.Params["names"] != "orrby.example" {
		t.Errorf("params = %v", f.Params)
	}
}

func TestCheckCertificateURLs(t *testing.T) {
	dialed := ""
	c := Checker{DialTLS: func(_ context.Context, addr, _ string) ([]*x509.Certificate, error) {
		dialed = addr
		return nil, errors.New("connection refused")
	}}
	for _, tc := range []struct{ base, reason, dialed string }{
		{"", "no_base_url", ""},
		{"http://orrby.lan", "plain_http", ""},
		{"https://orrby.example", "unreachable", "orrby.example:443"},
		{"https://orrby.example:8443/", "unreachable", "orrby.example:8443"},
	} {
		dialed = ""
		f := c.checkCertificate(t.Context(), Input{BaseURL: tc.base}, certNow)
		if f.Status != Unchecked || f.Reason != tc.reason || dialed != tc.dialed {
			t.Errorf("%q: %s %q dialed %q", tc.base, f.Status, f.Reason, dialed)
		}
	}
}

// A real TLS server, reached through the real dialer.
func TestCheckCertificateRealServer(t *testing.T) {
	ca := newCA(t)
	cert, key := leaf(t, &ca, []string{"localhost"}, time.Now().Add(-time.Hour), time.Now().Add(15*24*time.Hour))
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{cert.Raw}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	c := Checker{Roots: ca.pool}.withDefaults()
	f := c.checkCertificate(t.Context(), Input{BaseURL: "https://localhost:" + itoa(port)}, time.Now())
	if f.Status != Warning || f.Reason != "expires_soon" {
		t.Errorf("finding = %+v", f)
	}
	srv.Close()
	f = c.checkCertificate(t.Context(), Input{BaseURL: "https://localhost:" + itoa(port)}, time.Now())
	if f.Status != Unchecked || f.Reason != "unreachable" {
		t.Errorf("after close: %+v", f)
	}
}

func itoa(n int) string { return big.NewInt(int64(n)).String() }

func TestCheckWritable(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"files", "uploads"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if f := checkWritable(dir); f.Status != OK {
		t.Fatalf("writable dir: %+v", f)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("the probe left files: %v", entries)
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes in read-only directories")
	}
	ro := filepath.Join(dir, "uploads")
	if err := os.Chmod(ro, 0o500); err != nil { //nolint:gosec // a directory needs its x bit
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) }) //nolint:gosec // same
	f := checkWritable(dir)
	if f.Status != Problem || f.Reason != "not_writable" || f.Params["path"] != ro ||
		!strings.Contains(f.Params["error"].(string), "permission denied") {
		t.Errorf("read-only uploads/: %+v", f)
	}
	if f := checkWritable(filepath.Join(dir, "missing")); f.Status != Problem {
		t.Errorf("missing data dir: %+v", f)
	}
}

func TestOwnerFinding(t *testing.T) {
	me := ProcessIDs{UID: 1000, GID: 1000}
	for _, tc := range []struct {
		name   string
		o      FileOwner
		status Status
		reason string
	}{
		{"mine, private", FileOwner{UID: 1000, GID: 1000, Mode: 0o700}, OK, ""},
		{"mine, group can read", FileOwner{UID: 1000, GID: 1000, Mode: 0o750}, OK, ""},
		{"readable by others", FileOwner{UID: 1000, GID: 1000, Mode: 0o755}, Warning, "open_to_others"},
		{"root's volume", FileOwner{UID: 0, GID: 0, Mode: 0o700}, Warning, "other_owner"},
		// Both wrong: the owner comes first, fixing it is what lets Orrby
		// write at all.
		{"root's and open", FileOwner{UID: 0, GID: 0, Mode: 0o755}, Warning, "other_owner"},
	} {
		f := OwnerFinding("/data", tc.o, me)
		if f.Status != tc.status || f.Reason != tc.reason {
			t.Errorf("%s: %s %q", tc.name, f.Status, f.Reason)
		}
	}
	if f := OwnerFinding("/data", FileOwner{UID: 0, Mode: 0o755}, me); f.Params["mode"] != "0755" || f.Params["processUid"] != 1000 {
		t.Errorf("params = %v", f.Params)
	}
}

func TestCheckOwnerOnDisk(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // a directory needs its x bit
		t.Fatal(err)
	}
	if f := checkOwner(dir); f.Status != OK {
		t.Errorf("0700: %+v", f)
	}
	files := filepath.Join(dir, "files")
	if err := os.Mkdir(files, 0o755); err != nil { //nolint:gosec // the test needs it open
		t.Fatal(err)
	}
	if err := os.Chmod(files, 0o755); err != nil { //nolint:gosec // same
		t.Fatal(err)
	}
	if f := checkOwner(dir); f.Reason != "open_to_others" || f.Params["path"] != files {
		t.Errorf("files/ open: %+v", f)
	}
}

func TestSecretKeyFinding(t *testing.T) {
	f := SecretKeyFinding(Input{SecretKeyPath: "/data/secret.key"})
	if f.Status != OK || f.Reason != "saved" || f.Params["remind"] != nil {
		t.Errorf("nothing stored: %+v", f)
	}
	// Decision of 15/11/2026: secrets stored is still ok, with a reminder,
	// so that an S3 instance can have an all-green checkup.
	f = SecretKeyFinding(Input{SecretKeyPath: "/data/secret.key", SecretCount: 2})
	if f.Status != OK || f.Reason != "saved" || f.Params["remind"] != "backup" || f.Params["count"] != 2 {
		t.Errorf("secrets stored: %+v", f)
	}
	f = SecretKeyFinding(Input{SecretKeyPath: "/data/secret.key", SecretCount: 2, VaultLocked: true, VaultReason: "wrong_key"})
	if f.Status != Problem || f.Reason != "locked" || f.Params["reason"] != "wrong_key" {
		t.Errorf("locked: %+v", f)
	}
}

func TestProxyFinding(t *testing.T) {
	proxies := []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}
	for _, tc := range []struct {
		name    string
		trusted []netip.Prefix
		peer    ProxyPeer
		status  Status
		reason  string
	}{
		{"no proxy", nil, ProxyPeer{}, OK, "direct"},
		{"declared proxy", proxies, ProxyPeer{}, OK, "declared"},
		{"undeclared proxy", nil, ProxyPeer{Addr: "172.19.0.2", Requests: ProxyMinRequests}, Warning, "undeclared"},
		// A second proxy, not listed, in front of a declared one.
		{"declared, and another one not", proxies, ProxyPeer{Addr: "10.0.0.5", Requests: 500}, Warning, "undeclared"},
		// Decision of 15/11/2026: a few forged headers name nobody.
		{"too few requests", nil, ProxyPeer{Addr: "203.0.113.5", Requests: ProxyMinRequests - 1}, OK, "direct"},
	} {
		f := ProxyFinding(tc.trusted, tc.peer)
		if f.Status != tc.status || f.Reason != tc.reason {
			t.Errorf("%s: %s %q", tc.name, f.Status, f.Reason)
		}
		if tc.status == Warning && f.Params["peer"] != tc.peer.Addr {
			t.Errorf("%s: params %v", tc.name, f.Params)
		}
	}
}

func TestRunWithS3(t *testing.T) {
	cfg := storage.S3Config{Endpoint: "http://minio:9000", Bucket: "orrby"}
	var got storage.S3Config
	c := Checker{
		Disk: func(string) (DiskUsage, error) { return DiskUsage{Total: 100 * GiB, Free: 60 * GiB}, nil },
		TestS3: func(_ context.Context, c storage.S3Config) storage.S3TestReport {
			got = c
			return storage.S3TestReport{Steps: []storage.S3StepResult{{Step: storage.S3StepReach, Outcome: storage.S3OK}}}
		},
	}
	dir := t.TempDir()
	rep := c.Run(t.Context(), Input{DataDir: dir, Storage: storage.Status{Kind: storage.KindS3, State: storage.StateReady}, S3: &cfg})
	ids := make([]string, len(rep.Findings))
	for i, f := range rep.Findings {
		ids[i] = f.ID
	}
	want := "disk.free data.writable data.owner s3.reach secrets.key https.certificate proxy.trusted"
	if strings.Join(ids, " ") != want || got.Bucket != "orrby" {
		t.Errorf("ids = %v, tested %+v", ids, got)
	}
}
