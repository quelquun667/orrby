package ldap

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	ber "github.com/go-asn1-ber/asn1-ber"
	goldap "github.com/go-ldap/ldap/v3"
)

// fakeLDAP is a small LDAP server in memory, enough for the addon: simple
// bind, StartTLS, search with the filters the addon builds (and, or, not,
// equality, substrings, present, the in-chain rule of AD), base and
// subtree scopes, the size limit and the paging control.
type fakeLDAP struct {
	t     testing.TB
	ln    net.Listener
	cert  tls.Certificate
	caPEM string
	// ldaps: TLS from the first byte; otherwise ldap:// with StartTLS.
	ldaps          bool
	refuseStartTLS bool

	mu        sync.Mutex
	entries   map[string]*fakeEntry // by dnKey
	passwords map[string]string     // by dnKey
	locked    map[string]bool
	// busyBind: a bind of this DN key with the right password answers
	// "busy" (not a refused password).
	busyBind string
	// failFilter: a search whose filter holds it answers "busy".
	failFilter string
	// ignoreSizeLimit: the server sends every hit whatever the limit asked
	// (a hostile one); sizes are the limits the searches asked.
	ignoreSizeLimit bool
	sizes           []int64
	conns           int
	binds           []fakeBind
	filters         []string
	clients         []net.Conn
}

type fakeEntry struct {
	dn    string
	attrs map[string][][]byte // lower-case names
}

type fakeBind struct {
	dn  string
	tls bool
}

func newCA(t testing.TB) (tls.Certificate, string) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Orrby Test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTpl, caTpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(caDER)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "dc1.orrby.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, DNSNames: []string{"dc1.orrby.test"},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	pemCA := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}))
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pemCA
}

func startFake(t testing.TB, ldaps bool) *fakeLDAP {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cert, caPEM := newCA(t)
	f := &fakeLDAP{t: t, ln: ln, cert: cert, caPEM: caPEM, ldaps: ldaps,
		entries: map[string]*fakeEntry{}, passwords: map[string]string{}, locked: map[string]bool{}}
	go f.serve()
	t.Cleanup(f.close)
	return f
}

// url is the server's address for the settings.
func (f *fakeLDAP) url() string {
	if f.ldaps {
		return "ldaps://" + f.ln.Addr().String()
	}
	return "ldap://" + f.ln.Addr().String()
}

// close stops the server and cuts its connections: the directory is down.
func (f *fakeLDAP) close() {
	_ = f.ln.Close()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.clients {
		_ = c.Close()
	}
}

func (f *fakeLDAP) add(dn string, attrs map[string][]string) {
	e := &fakeEntry{dn: dn, attrs: map[string][][]byte{}}
	for k, vs := range attrs {
		for _, v := range vs {
			e.attrs[strings.ToLower(k)] = append(e.attrs[strings.ToLower(k)], []byte(v))
		}
	}
	f.mu.Lock()
	f.entries[dnKey(dn)] = e
	f.mu.Unlock()
}

func (f *fakeLDAP) setPassword(dn, pw string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.passwords[dnKey(dn)] = pw
}

func (f *fakeLDAP) stats() (conns int, binds []fakeBind, filters []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conns, append([]fakeBind{}, f.binds...), append([]string{}, f.filters...)
}

func (f *fakeLDAP) serve() {
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conns++
		f.clients = append(f.clients, c)
		f.mu.Unlock()
		go f.handle(c)
	}
}

func (f *fakeLDAP) tlsConfig() *tls.Config {
	return &tls.Config{Certificates: []tls.Certificate{f.cert}, MinVersion: tls.VersionTLS12}
}

func (f *fakeLDAP) handle(c net.Conn) {
	defer func() { _ = c.Close() }()
	var conn = c
	secure := false
	if f.ldaps {
		tc := tls.Server(c, f.tlsConfig())
		if tc.HandshakeContext(context.Background()) != nil {
			return
		}
		conn, secure = tc, true
	}
	bound := ""
	for {
		p, err := ber.ReadPacket(conn)
		if err != nil {
			return
		}
		if len(p.Children) < 2 {
			return
		}
		id := p.Children[0].Value.(int64)
		op := p.Children[1]
		switch op.Tag {
		case goldap.ApplicationBindRequest:
			dn := str(op.Children[1])
			pw := op.Children[2].Data.String()
			f.mu.Lock()
			f.binds = append(f.binds, fakeBind{dn: dn, tls: secure})
			want, ok := f.passwords[dnKey(dn)]
			locked := f.locked[dnKey(dn)]
			busy := f.busyBind != "" && f.busyBind == dnKey(dn)
			f.mu.Unlock()
			code, diag := uint16(goldap.LDAPResultSuccess), ""
			switch {
			case dn == "" && pw == "":
				// Anonymous bind: allowed, as on many servers.
			case locked:
				code, diag = goldap.LDAPResultInvalidCredentials, "80090308: LdapErr: DSID-0C09042A, comment: AcceptSecurityContext error, data 775, v3839"
			case !ok || pw == "" || pw != want:
				code, diag = goldap.LDAPResultInvalidCredentials, "80090308: LdapErr: DSID-0C09042A, comment: AcceptSecurityContext error, data 52e, v3839"
			case busy:
				code, diag = goldap.LDAPResultBusy, "busy"
			default:
				bound = dn
			}
			f.reply(conn, id, result(goldap.ApplicationBindResponse, code, diag), nil)
		case goldap.ApplicationUnbindRequest:
			return
		case goldap.ApplicationExtendedRequest:
			oid := op.Children[0].Data.String()
			if oid != "1.3.6.1.4.1.1466.20037" || f.refuseStartTLS || secure {
				f.reply(conn, id, result(goldap.ApplicationExtendedResponse, goldap.LDAPResultProtocolError, "no"), nil)
				continue
			}
			f.reply(conn, id, result(goldap.ApplicationExtendedResponse, goldap.LDAPResultSuccess, ""), nil)
			tc := tls.Server(conn, f.tlsConfig())
			if tc.HandshakeContext(context.Background()) != nil {
				return
			}
			conn, secure = tc, true
		case goldap.ApplicationSearchRequest:
			f.search(conn, id, op, p, bound)
		default:
			return
		}
	}
}

func str(p *ber.Packet) string {
	if p.Data == nil {
		return ""
	}
	return p.Data.String()
}

func result(tag ber.Tag, code uint16, diag string) *ber.Packet {
	r := ber.Encode(ber.ClassApplication, ber.TypeConstructed, tag, nil, "result")
	r.AppendChild(ber.NewInteger(ber.ClassUniversal, ber.TypePrimitive, ber.TagEnumerated, int64(code), "code"))
	r.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, "", "matched"))
	r.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, diag, "diag"))
	return r
}

func (f *fakeLDAP) reply(w io.Writer, id int64, op *ber.Packet, controls []*ber.Packet) {
	m := ber.NewSequence("message")
	m.AppendChild(ber.NewInteger(ber.ClassUniversal, ber.TypePrimitive, ber.TagInteger, id, "id"))
	m.AppendChild(op)
	if len(controls) > 0 {
		cs := ber.Encode(ber.ClassContext, ber.TypeConstructed, 0, nil, "controls")
		for _, c := range controls {
			cs.AppendChild(c)
		}
		m.AppendChild(cs)
	}
	_, _ = w.Write(m.Bytes())
}

func (f *fakeLDAP) search(w io.Writer, id int64, op, msg *ber.Packet, bound string) {
	base := str(op.Children[0])
	scope := op.Children[1].Value.(int64)
	size := op.Children[3].Value.(int64)
	filter := op.Children[6]
	fs, _ := goldap.DecompileFilter(filter)
	var want []string
	for _, a := range op.Children[7].Children {
		want = append(want, strings.ToLower(str(a)))
	}
	f.mu.Lock()
	f.filters = append(f.filters, fs)
	fail := f.failFilter != "" && strings.Contains(fs, f.failFilter)
	f.mu.Unlock()
	var controls []*ber.Packet
	if len(msg.Children) > 2 {
		controls = append(controls, goldap.NewControlPaging(0).Encode())
	}
	done := func(code uint16) {
		f.reply(w, id, result(goldap.ApplicationSearchResultDone, code, ""), controls)
	}
	if fail {
		done(goldap.LDAPResultBusy)
		return
	}
	if bound == "" && base != "" {
		done(goldap.LDAPResultInsufficientAccessRights)
		return
	}
	f.mu.Lock()
	var hits []*fakeEntry
	bk := dnKey(base)
	if scope == int64(goldap.ScopeBaseObject) {
		e := f.entries[bk]
		if e == nil {
			f.mu.Unlock()
			done(goldap.LDAPResultNoSuchObject)
			return
		}
		if f.match(e, filter) {
			hits = append(hits, e)
		}
	} else {
		for k, e := range f.entries {
			if k == bk || strings.HasSuffix(k, ","+bk) {
				if f.match(e, filter) {
					hits = append(hits, e)
				}
			}
		}
	}
	f.mu.Unlock()
	f.mu.Lock()
	f.sizes = append(f.sizes, size)
	ignoreLimit := f.ignoreSizeLimit
	f.mu.Unlock()
	for i, e := range hits {
		if size > 0 && !ignoreLimit && int64(i) >= size {
			done(goldap.LDAPResultSizeLimitExceeded)
			return
		}
		r := ber.Encode(ber.ClassApplication, ber.TypeConstructed, goldap.ApplicationSearchResultEntry, nil, "entry")
		r.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, e.dn, "dn"))
		attrs := ber.NewSequence("attrs")
		for name, vals := range e.attrs {
			if !wanted(want, name) {
				continue
			}
			a := ber.NewSequence("attr")
			a.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, name, "type"))
			set := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSet, nil, "vals")
			for _, v := range vals {
				set.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, string(v), "val"))
			}
			a.AppendChild(set)
			attrs.AppendChild(a)
		}
		r.AppendChild(attrs)
		f.reply(w, id, r, nil)
	}
	done(goldap.LDAPResultSuccess)
}

func wanted(want []string, name string) bool {
	if len(want) == 0 {
		return true
	}
	for _, w := range want {
		if w == name || w == "*" {
			return true
		}
	}
	return false
}

// match evaluates a filter on an entry; f.mu is held.
func (f *fakeLDAP) match(e *fakeEntry, p *ber.Packet) bool {
	switch p.Tag {
	case goldap.FilterAnd:
		for _, c := range p.Children {
			if !f.match(e, c) {
				return false
			}
		}
		return true
	case goldap.FilterOr:
		for _, c := range p.Children {
			if f.match(e, c) {
				return true
			}
		}
		return false
	case goldap.FilterNot:
		return !f.match(e, p.Children[0])
	case goldap.FilterEqualityMatch:
		attr, v := strings.ToLower(str(p.Children[0])), str(p.Children[1])
		for _, x := range e.attrs[attr] {
			if strings.EqualFold(string(x), v) {
				return true
			}
		}
		return false
	case goldap.FilterPresent:
		return len(e.attrs[strings.ToLower(str(p))]) > 0
	case goldap.FilterSubstrings:
		attr := strings.ToLower(str(p.Children[0]))
		for _, x := range e.attrs[attr] {
			if substr(strings.ToLower(string(x)), p.Children[1].Children) {
				return true
			}
		}
		return false
	case goldap.FilterExtensibleMatch:
		var rule, attr, val string
		for _, c := range p.Children {
			switch c.Tag {
			case goldap.MatchingRuleAssertionMatchingRule:
				rule = str(c)
			case goldap.MatchingRuleAssertionType:
				attr = strings.ToLower(str(c))
			case goldap.MatchingRuleAssertionMatchValue:
				val = str(c)
			}
		}
		if rule != inChain || attr != "memberof" {
			return false
		}
		return f.inGroup(dnKey(e.dn), dnKey(val), map[string]bool{})
	}
	return false
}

func substr(v string, parts []*ber.Packet) bool {
	for _, p := range parts {
		s := strings.ToLower(str(p))
		switch p.Tag {
		case goldap.FilterSubstringsInitial:
			if !strings.HasPrefix(v, s) {
				return false
			}
			v = v[len(s):]
		case goldap.FilterSubstringsAny:
			i := strings.Index(v, s)
			if i < 0 {
				return false
			}
			v = v[i+len(s):]
		case goldap.FilterSubstringsFinal:
			if !strings.HasSuffix(v, s) {
				return false
			}
		}
	}
	return true
}

// inGroup is AD's in-chain rule: member of g or of a group nested in it.
func (f *fakeLDAP) inGroup(who, g string, seen map[string]bool) bool {
	if seen[g] {
		return false
	}
	seen[g] = true
	ge := f.entries[g]
	if ge == nil {
		return false
	}
	for _, m := range ge.attrs["member"] {
		k := dnKey(string(m))
		if k == who || f.inGroup(who, k, seen) {
			return true
		}
	}
	return false
}
