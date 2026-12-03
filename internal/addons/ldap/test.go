package ldap

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	goldap "github.com/go-ldap/ldap/v3"

	"github.com/quelquun667/orrby/internal/addon"
)

// orrbyNameLimit is the core's per-username limit of failed sign-ins in 15
// minutes (loginMaxPerName in internal/api, which an addon may not
// import): a domain that locks accounts at or under it may see Orrby lock
// one.
const orrbyNameLimit = 30

// CertInfo describes the certificate a server presented, when TLS failed,
// so that the admin imports the right CA.
type CertInfo struct {
	Subject  string    `json:"subject"`
	Issuer   string    `json:"issuer"`
	Names    []string  `json:"names"`
	NotAfter time.Time `json:"notAfter"`
}

// TestReport is the answer of "Test" (LdapTestReport in types.ts): the
// step that failed and why, in a message key, or what was found.
type TestReport struct {
	OK bool `json:"ok"`
	// Step is where it stopped: "settings", "tls", "bind", "search",
	// "groups"; "" when everything worked.
	Step string `json:"step"`
	// Key is the message key of the problem, "" when OK.
	Key string `json:"key"`
	// Certificate is the presented certificate when TLS failed.
	Certificate *CertInfo `json:"certificate,omitempty"`
	// UsersFound counts the people the base and filter give (one page at
	// most).
	UsersFound int `json:"usersFound"`
	// LockoutThreshold is the domain's lockout threshold (AD), 0 for none
	// or unknown; LockoutWarning is true when Orrby's limit per name lets
	// as many attempts through.
	LockoutThreshold int  `json:"lockoutThreshold"`
	LockoutWarning   bool `json:"lockoutWarning"`
	// CAExpired: the CA of the settings is out of its validity.
	CAExpired bool `json:"caExpired"`
}

func certInfo(err error) *CertInfo {
	var te *errTLS
	if !errors.As(err, &te) || te.cert == nil {
		return nil
	}
	c := te.cert
	names := append([]string{}, c.DNSNames...)
	for _, ip := range c.IPAddresses {
		names = append(names, ip.String())
	}
	return &CertInfo{Subject: c.Subject.String(), Issuer: c.Issuer.String(), Names: names, NotAfter: c.NotAfter}
}

// test tries settings for real: TLS, the service account's bind, a search
// of the people, the chosen groups, and the domain's lockout threshold.
// pw is the service password to try ("": the stored one, only for the
// servers, CA and service account it was given for; never for others).
func (a *Addon) test(ctx context.Context, s Settings, pw string) (TestReport, error) {
	rep, err := a.testRun(ctx, s, pw)
	if h, _, herr := a.running(); herr == nil {
		reason := rep.Key
		switch {
		case err != nil:
			reason = "error"
		case rep.OK:
			reason = "ok"
		}
		recordAdmin(ctx, h, addon.DirectoryEvent{Action: addon.DirectoryLDAPTested,
			Target: strings.Join(s.Servers, " "), Reason: reason})
	}
	return rep, err
}

// testRun is test, without the journal.
func (a *Addon) testRun(ctx context.Context, s Settings, pw string) (TestReport, error) {
	h, _, err := a.running()
	if err != nil {
		return TestReport{}, err
	}
	if !s.Configured() {
		return TestReport{Step: "settings", Key: keyNotConfigured}, nil
	}
	if s.CACert != "" {
		cas, _ := ParseCA(s.CACert)
		for _, c := range cas {
			if h.Now().After(c.NotAfter) || h.Now().Before(c.NotBefore) {
				return TestReport{Step: "settings", Key: keyCAInvalid, CAExpired: true}, nil
			}
		}
	}
	if pw == "" {
		if pw, err = readPassword(ctx, h, s, false); errors.Is(err, errPasswordOther) {
			return TestReport{Step: "bind", Key: keyPasswordAgain}, nil
		} else if errors.Is(err, errNoPassword) {
			return TestReport{Step: "bind", Key: keyNoPassword}, nil
		} else if err != nil {
			return TestReport{}, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	c, done, err := dial(ctx, s)
	if err != nil {
		return TestReport{Step: "tls", Key: problem(err), Certificate: certInfo(err)}, nil
	}
	defer done()
	if err := c.Bind(s.BindDN, pw); err != nil {
		return TestReport{Step: "bind", Key: problem(&errBind{err: err})}, nil
	}
	r := &reader{c: c, s: s, now: h.Now()}
	res, err := c.Search(goldap.NewSearchRequest(s.UserBase, goldap.ScopeWholeSubtree, goldap.NeverDerefAliases,
		pageSize, 10, false, s.UserFilter, []string{"1.1"}, nil))
	if err != nil && !goldap.IsErrorWithCode(err, goldap.LDAPResultSizeLimitExceeded) {
		return TestReport{Step: "search", Key: problem(err)}, nil
	}
	rep := TestReport{OK: true}
	if res != nil {
		rep.UsersFound = len(res.Entries)
	}
	for _, g := range append(append([]string{}, s.Groups...), s.AdminGroup) {
		if g == "" {
			continue
		}
		if _, err := r.readGroup(g); err != nil {
			return TestReport{Step: "groups", Key: problem(err), UsersFound: rep.UsersFound}, nil
		}
	}
	if s.Kind == KindAD {
		if d, err := r.domain(); err == nil {
			rep.LockoutThreshold = d.lockout
			rep.LockoutWarning = d.lockout > 0 && d.lockout <= orrbyNameLimit
		}
	}
	return rep, nil
}

// Test is addon.Configurable.Test: the stored password, a field error
// naming what failed.
func (a *Addon) Test(ctx context.Context, settings json.RawMessage) error {
	s, err := ParseSettings(settings)
	if err != nil {
		return err
	}
	rep, err := a.test(ctx, s, "")
	if err != nil {
		return err
	}
	if rep.OK {
		return nil
	}
	field := map[string]string{"settings": "servers", "tls": "servers", "bind": "bindDn",
		"search": "userFilter", "groups": "groups"}[rep.Step]
	if rep.Key == keyCAInvalid {
		field = "caCert"
	}
	return &addon.FieldError{Field: field, Key: rep.Key}
}

// GroupHit is one group found by GET /groups (LdapGroupHit in types.ts).
type GroupHit struct {
	DN   string `json:"dn"`
	Name string `json:"name"`
}

// searchGroups finds groups whose name starts with q, for the screen's
// choice of groups: 50 at most. q is escaped.
func (a *Addon) searchGroups(ctx context.Context, q string) ([]GroupHit, error) {
	h, s, err := a.running()
	if err != nil {
		return nil, err
	}
	if !s.Configured() {
		return nil, errors.New("ldap: no server set")
	}
	pw, err := password(ctx, h, s)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, done, err := serviceConn(ctx, s, pw)
	if err != nil {
		return nil, err
	}
	defer done()
	class := "(|(objectClass=group)(objectClass=groupOfNames)(objectClass=groupOfUniqueNames))"
	filter := "(&" + class + "(cn=" + goldap.EscapeFilter(q) + "*))"
	base := s.UserBase
	if d, err := (&reader{c: c, s: s}).domainBase(); err == nil {
		base = d
	}
	res, err := c.Search(goldap.NewSearchRequest(base, goldap.ScopeWholeSubtree, goldap.NeverDerefAliases,
		50, 10, false, filter, []string{"cn"}, nil))
	if err != nil && !goldap.IsErrorWithCode(err, goldap.LDAPResultSizeLimitExceeded) {
		return nil, err
	}
	out := []GroupHit{}
	if res != nil {
		for _, e := range res.Entries {
			if len(e.DN) <= maxDNBytes && !hasControl(e.DN) {
				out = append(out, GroupHit{DN: e.DN, Name: strings.TrimSpace(text(e, "cn"))})
			}
		}
	}
	return out, nil
}
