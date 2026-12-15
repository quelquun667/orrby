//go:build entratest

package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"html"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/addons/entra/fakegraph"
)

// Config sets up the fake Microsoft.
type Config struct {
	// Addr is the listen address (127.0.0.1:0 picks a free port).
	Addr string
	// Tenant, GraphClient and GraphSecret are the tenant and the
	// application whose client credentials read the fake Graph.
	Tenant, GraphClient, GraphSecret string
	// SSOClient and SSOSecret are the application the sign-in goes through.
	SSOClient, SSOSecret string
}

// DefaultConfig is the tenant of the trial.
func DefaultConfig() Config {
	return Config{
		Addr:        "127.0.0.1:0",
		Tenant:      "5b0e7d1c-3a4f-4c2b-9e6d-1f2a3b4c5d6e",
		GraphClient: "a1b2c3d4-0000-4000-8000-00000000a001",
		GraphSecret: "graph-secret-for-the-trial-9f3k2",
		SSOClient:   "a1b2c3d4-0000-4000-8000-00000000a002",
		SSOSecret:   "sso-secret-for-the-trial-7h1q8",
	}
}

// The people and the groups of the tenant, by the short names the
// commands use.
var (
	personKeys = []string{"alex", "sam", "lou", "noa", "mia", "eli"}
	groupKeys  = []string{"orrby", "prestataires", "rh", "admins"}
)

// Fake is a fake Microsoft Graph and a fake Entra ID sign-in in one TLS
// server: the Graph answers are those of fakegraph (reached through a
// reverse proxy), the sign-in is written here.
type Fake struct {
	cfg   Config
	front *httptest.Server
	back  *fakegraph.Server
	key   *rsa.PrivateKey
	proxy *httputil.ReverseProxy

	mu            sync.Mutex
	people        map[string]fakegraph.Person // by short name
	groups        map[string]fakegraph.Group  // by short name
	apps          map[string]string           // OIDC client id -> secret
	grants        map[string]*grant
	forbidden     []string
	allowDisabled bool
	signIns       int
}

type grant struct {
	redirect, challenge, nonce, tenant, oid string
	used                                    bool
}

// NewFake starts the fake and returns it; the caller closes it.
func NewFake(cfg Config) (*Fake, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	f := &Fake{cfg: cfg, key: key, grants: map[string]*grant{},
		apps: map[string]string{cfg.SSOClient: cfg.SSOSecret, cfg.GraphClient: cfg.GraphSecret}}
	f.seed()
	people, groups := f.snapshotLocked()
	f.back = fakegraph.New(nil, fakegraph.Options{Tenant: cfg.Tenant, ClientID: cfg.GraphClient,
		Secret: cfg.GraphSecret, People: people, Groups: groups})
	target, err := url.Parse(f.back.URL())
	if err != nil {
		return nil, err
	}
	f.proxy = httputil.NewSingleHostReverseProxy(target)
	f.proxy.Transport = &http.Transport{TLSClientConfig: f.backTLS()}
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", cfg.Addr)
	if err != nil {
		f.back.Close()
		return nil, err
	}
	f.front = httptest.NewUnstartedServer(http.HandlerFunc(f.serve))
	f.front.Listener = ln
	f.front.StartTLS()
	f.proxy.ModifyResponse = f.rewriteLinks
	return f, nil
}

// Close stops both servers.
func (f *Fake) Close() {
	f.front.Close()
	f.back.Close()
}

// URL is https://127.0.0.1:<port>.
func (f *Fake) URL() string { return f.front.URL }

// CAPEM is the PEM of the certificate Orrby must trust.
func (f *Fake) CAPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.front.Certificate().Raw})
}

// Issuer is the issuer of the ID tokens of a tenant.
func (f *Fake) Issuer(tenant string) string { return f.front.URL + "/" + tenant + "/v2.0" }

func (f *Fake) seed() {
	on := true
	person := func(i int, name, upn, mail, userType string) fakegraph.Person {
		return fakegraph.Person{ID: fakegraph.PersonID(i), UPN: upn, DisplayName: name, Mail: mail, UserType: userType, Enabled: &on}
	}
	f.people = map[string]fakegraph.Person{
		"alex": person(1, "Alex Martin", "alex@example.org", "alex@example.org", "Member"),
		"sam":  person(2, "Sam Durand", "sam@example.org", "sam@example.org", "Member"),
		"lou":  person(3, "Lou Bernard", "lou@example.org", "lou@example.org", "Member"),
		"noa":  person(4, "Noa Petit", "noa@example.org", "noa@example.org", "Member"),
		"mia":  person(5, "Mia Roux", "mia@example.org", "mia@example.org", "Member"),
		"eli":  person(6, "Eli Moreau", "eli_example.net#EXT#@example.org", "eli@example.net", "Guest"),
	}
	yes, no := true, false
	pid := func(k string) string { return f.people[k].ID }
	f.groups = map[string]fakegraph.Group{
		"orrby": {ID: fakegraph.GroupID(1), DisplayName: "Orrby", Security: &yes,
			Members: []string{pid("alex"), pid("sam"), pid("lou"), pid("eli"), fakegraph.GroupID(2)}},
		"prestataires": {ID: fakegraph.GroupID(2), DisplayName: "Orrby-Prestataires", Security: &yes,
			Members: []string{pid("noa")}},
		"rh": {ID: fakegraph.GroupID(3), DisplayName: "RH", Security: &no, GroupTypes: []string{"Unified"},
			Visibility: "Public", Members: []string{pid("mia"), pid("sam")}},
		"admins": {ID: fakegraph.GroupID(4), DisplayName: "OrrbyAdmins", Security: &yes,
			Members: []string{pid("alex")}},
	}
}

func (f *Fake) snapshotLocked() ([]fakegraph.Person, []fakegraph.Group) {
	var ps []fakegraph.Person
	for _, k := range personKeys {
		if p, ok := f.people[k]; ok {
			ps = append(ps, p)
		}
	}
	var gs []fakegraph.Group
	for _, k := range groupKeys {
		if g, ok := f.groups[k]; ok {
			gs = append(gs, g)
		}
	}
	return ps, gs
}

func (f *Fake) backTLS() *tls.Config {
	return &tls.Config{RootCAs: f.back.CertPool(), MinVersion: tls.VersionTLS12}
}

// rewriteLinks points the nextLink of a Graph page at the front server:
// Orrby only follows links to the host it was given.
func (f *Fake) rewriteLinks(resp *http.Response) error {
	if !strings.Contains(resp.Header.Get("Content-Type"), "json") {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	_ = resp.Body.Close()
	if err != nil {
		return err
	}
	body = bytes.ReplaceAll(body, []byte(f.back.URL()), []byte(f.front.URL))
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
	return nil
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/_ctl/"):
		f.serveCtl(w, r)
	case strings.HasPrefix(p, "/v1.0/"):
		f.serveGraph(w, r)
	case strings.HasSuffix(p, "/oauth2/v2.0/token") && r.Method == http.MethodPost:
		f.serveToken(w, r)
	case strings.HasSuffix(p, "/v2.0/.well-known/openid-configuration") || strings.HasSuffix(p, "/oauth2/v2.0/.well-known/openid-configuration"):
		f.serveDiscovery(w, r)
	case strings.HasSuffix(p, "/discovery/v2.0/keys"):
		f.serveKeys(w)
	case strings.HasSuffix(p, "/oauth2/v2.0/authorize"):
		f.serveAuthorize(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (f *Fake) serveGraph(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	denied := false
	for _, prefix := range f.forbidden {
		if strings.HasPrefix(r.URL.Path, prefix) {
			denied = true
		}
	}
	f.mu.Unlock()
	if denied {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": map[string]any{
			"code": "Authorization_RequestDenied", "message": "Insufficient privileges to complete the operation."}})
		return
	}
	f.proxy.ServeHTTP(w, r)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func tenantOf(path string) string {
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	return parts[0]
}

func (f *Fake) serveDiscovery(w http.ResponseWriter, r *http.Request) {
	t := tenantOf(r.URL.Path)
	base := f.front.URL + "/" + t
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                f.Issuer(t),
		"authorization_endpoint":                base + "/oauth2/v2.0/authorize",
		"token_endpoint":                        base + "/oauth2/v2.0/token",
		"jwks_uri":                              base + "/discovery/v2.0/keys",
		"response_types_supported":              []string{"code", "id_token"},
		"subject_types_supported":               []string{"pairwise"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_post", "client_secret_basic"},
		"claims_supported":                      []string{"sub", "iss", "aud", "exp", "iat", "name", "preferred_username", "email", "tid", "oid"},
	})
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (f *Fake) serveKeys(w http.ResponseWriter) {
	pub := f.key.PublicKey
	writeJSON(w, http.StatusOK, map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "kid": "fake-entra-1", "use": "sig", "alg": "RS256",
		"n": b64(pub.N.Bytes()), "e": b64(big.NewInt(int64(pub.E)).Bytes())}}})
}

func random() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return b64(b)
}

// serveAuthorize shows the small form that stands for Microsoft's sign-in
// page: one button per person of the tenant; the button signs that person in.
func (f *Fake) serveAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		q = r.PostForm
	}
	f.mu.Lock()
	secret, known := f.apps[q.Get("client_id")]
	f.mu.Unlock()
	if !known || secret == "" || q.Get("response_type") != "code" || q.Get("redirect_uri") == "" ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" {
		http.Error(w, "AADSTS900144: the authorization request is not valid.", http.StatusBadRequest)
		return
	}
	tenant := tenantOf(r.URL.Path)
	if r.Method == http.MethodPost {
		f.signIn(w, r, tenant, q)
		return
	}
	var b strings.Builder
	b.WriteString("<!doctype html><meta charset=utf-8><title>Fake Microsoft sign-in</title>")
	b.WriteString("<body style=\"font-family:sans-serif;max-width:32rem;margin:3rem auto\"><h1>Fake Microsoft sign-in</h1>")
	b.WriteString("<p>Tenant " + html.EscapeString(tenant) + ". Pick who signs in.</p>")
	f.mu.Lock()
	for _, k := range personKeys {
		p, ok := f.people[k]
		if !ok {
			continue
		}
		b.WriteString("<form method=post style=\"margin:.4rem 0\">")
		for _, name := range []string{"client_id", "redirect_uri", "state", "nonce", "code_challenge", "code_challenge_method", "response_type", "scope"} {
			b.WriteString("<input type=hidden name=\"" + name + "\" value=\"" + html.EscapeString(q.Get(name)) + "\">")
		}
		b.WriteString("<button name=who value=\"" + k + "\" style=\"padding:.6rem 1rem;width:100%\">" +
			html.EscapeString(p.DisplayName+" ("+p.UPN+")") + "</button></form>")
	}
	f.mu.Unlock()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}

func (f *Fake) signIn(w http.ResponseWriter, r *http.Request, tenant string, q url.Values) {
	key := strings.ToLower(r.PostForm.Get("who"))
	f.mu.Lock()
	p, ok := f.people[key]
	allow := f.allowDisabled
	f.mu.Unlock()
	if !ok {
		http.Error(w, "AADSTS50034: this username is not in the directory.", http.StatusUnauthorized)
		return
	}
	if tenant == f.cfg.Tenant && p.Enabled != nil && !*p.Enabled && !allow {
		http.Error(w, "AADSTS50057: the user account is disabled.", http.StatusUnauthorized)
		return
	}
	code := random()
	f.mu.Lock()
	f.grants[code] = &grant{redirect: q.Get("redirect_uri"), challenge: q.Get("code_challenge"),
		nonce: q.Get("nonce"), tenant: tenant, oid: key}
	f.signIns++
	f.mu.Unlock()
	back := q.Get("redirect_uri") + "?" + url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
	http.Redirect(w, r, back, http.StatusFound) //nolint:gosec // a fake sign-in of the trial: back to the client's redirect_uri
}

func oauthError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]any{"error": code})
}

// serveToken is the token endpoint of both kinds of grant, as Microsoft's:
// client_credentials (Graph) goes to the fake Graph, authorization_code
// (sign-in) is answered here.
func (f *Fake) serveToken(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	grantType := r.PostForm.Get("grant_type")
	r.Body = io.NopCloser(bytes.NewReader(body))
	if grantType == "client_credentials" {
		f.proxy.ServeHTTP(w, r)
		return
	}
	if grantType != "authorization_code" {
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	id, secret, basic := r.BasicAuth()
	if basic {
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
	} else {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	want, known := f.apps[id]
	if !known || subtle.ConstantTimeCompare([]byte(want), []byte(secret)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client",
			"error_description": "AADSTS7000215: Invalid client secret provided."})
		return
	}
	g := f.grants[r.PostForm.Get("code")]
	if g == nil || g.used {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	g.used = true
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if b64(sum[:]) != g.challenge || r.PostForm.Get("redirect_uri") != g.redirect {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	p, ok := f.people[g.oid]
	if !ok {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	now := time.Now()
	// The sub is pairwise: it depends on the application, as Microsoft's
	// does, so another application sees the same person under another sub.
	subSum := sha256.Sum256([]byte(id + "|" + p.ID))
	claims := map[string]any{
		"ver": "2.0", "iss": f.Issuer(g.tenant), "sub": b64(subSum[:16]), "aud": id,
		"exp": now.Add(5 * time.Minute).Unix(), "iat": now.Unix(), "nbf": now.Unix(), "nonce": g.nonce,
		"name": p.DisplayName, "preferred_username": p.UPN, "tid": g.tenant, "oid": p.ID,
	}
	if p.Mail != "" {
		claims["email"] = p.Mail
	}
	// Like an application set to emit groups: the ids of the groups the
	// person is in, nested groups included. Microsoft sends no
	// email_verified, so an accepted-domains rule cannot admit anyone.
	claims["groups"] = f.groupsOfLocked(p.ID)
	writeJSON(w, http.StatusOK, map[string]any{"access_token": random(), "token_type": "Bearer",
		"expires_in": 300, "id_token": f.sign(claims)})
}

// groupsOfLocked is the ids of the groups that hold id, directly or through
// another group.
func (f *Fake) groupsOfLocked(id string) []string {
	out := []string{}
	held := map[string]bool{id: true}
	for changed := true; changed; {
		changed = false
		for _, k := range groupKeys {
			g, ok := f.groups[k]
			if !ok || held[g.ID] {
				continue
			}
			for _, m := range g.Members {
				if held[m] {
					held[g.ID] = true
					out = append(out, g.ID)
					changed = true
					break
				}
			}
		}
	}
	return out
}

func (f *Fake) sign(claims map[string]any) string {
	h, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "fake-entra-1", "typ": "JWT"})
	c, _ := json.Marshal(claims)
	input := b64(h) + "." + b64(c)
	sum := sha256.Sum256([]byte(input))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
	return input + "." + b64(sig)
}

// ---- The commands ----

func (f *Fake) serveCtl(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	args := append([]string{strings.TrimPrefix(r.URL.Path, "/_ctl/")}, r.URL.Query()["a"]...)
	out, err := f.Ctl(args)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(out)) //nolint:gosec // G705: plain text, loopback only, a trial tool
}

// Ctl runs one command (the first word, then its arguments) on the fake
// tenant and returns what it did.
func (f *Fake) Ctl(args []string) (string, error) {
	if len(args) == 0 {
		return "", fmt.Errorf("no command")
	}
	cmd, rest := strings.ToLower(args[0]), args[1:]
	f.mu.Lock()
	defer f.mu.Unlock()
	need := func(n int) error {
		if len(rest) < n {
			return fmt.Errorf("%s needs %d argument(s)", cmd, n)
		}
		return nil
	}
	person := func() (string, error) {
		if err := need(1); err != nil {
			return "", err
		}
		k := strings.ToLower(rest[0])
		if _, ok := f.people[k]; !ok {
			return "", fmt.Errorf("unknown person %q (%s)", rest[0], strings.Join(personKeys, ", "))
		}
		return k, nil
	}
	group := func(i int) (string, error) {
		if err := need(i + 1); err != nil {
			return "", err
		}
		k := strings.ToLower(rest[i])
		if _, ok := f.groups[k]; !ok {
			return "", fmt.Errorf("unknown group %q (%s)", rest[i], strings.Join(groupKeys, ", "))
		}
		return k, nil
	}
	setEnabled := func(on bool) (string, error) {
		k, err := person()
		if err != nil {
			return "", err
		}
		p := f.people[k]
		p.Enabled = &on
		f.people[k] = p
		f.back.SetPerson(p)
		return fmt.Sprintf("%s accountEnabled=%v", k, on), nil
	}
	setGroup := func(k string, g fakegraph.Group) {
		f.groups[k] = g
		f.back.SetGroup(g)
	}
	switch cmd {
	case "status":
		return f.statusLocked(), nil
	case "disable":
		return setEnabled(false)
	case "enable":
		return setEnabled(true)
	case "delete":
		k, err := person()
		if err != nil {
			return "", err
		}
		f.back.RemovePerson(f.people[k].ID)
		delete(f.people, k)
		return k + " deleted from the tenant", nil
	case "leave", "join":
		k, err := person()
		if err != nil {
			return "", err
		}
		gk, err := group(1)
		if err != nil {
			return "", err
		}
		g := f.groups[gk]
		id := f.people[k].ID
		g.Members = slices.DeleteFunc(slices.Clone(g.Members), func(m string) bool { return m == id })
		if cmd == "join" {
			g.Members = append(g.Members, id)
		}
		setGroup(gk, g)
		return fmt.Sprintf("%s %s %s", k, cmd, gk), nil
	case "rename":
		gk, err := group(0)
		if err != nil {
			return "", err
		}
		if err := need(2); err != nil {
			return "", err
		}
		g := f.groups[gk]
		g.DisplayName = strings.Join(rest[1:], " ")
		setGroup(gk, g)
		return gk + " renamed " + g.DisplayName, nil
	case "visibility":
		gk, err := group(0)
		if err != nil {
			return "", err
		}
		if err := need(2); err != nil {
			return "", err
		}
		g := f.groups[gk]
		g.Visibility = rest[1]
		setGroup(gk, g)
		return gk + " visibility " + g.Visibility, nil
	case "unified", "security":
		gk, err := group(0)
		if err != nil {
			return "", err
		}
		if err := need(2); err != nil {
			return "", err
		}
		on := rest[1] == "on"
		g := f.groups[gk]
		if cmd == "unified" {
			g.GroupTypes = nil
			if on {
				g.GroupTypes = []string{"Unified"}
			}
		} else {
			g.Security = &on
		}
		setGroup(gk, g)
		return fmt.Sprintf("%s %s %v", gk, cmd, on), nil
	case "dropgroup":
		gk, err := group(0)
		if err != nil {
			return "", err
		}
		f.back.RemoveGroup(f.groups[gk].ID)
		delete(f.groups, gk)
		return gk + " deleted from the tenant", nil
	case "throttle", "unavailable":
		if err := need(1); err != nil {
			return "", err
		}
		n, err := strconv.Atoi(rest[0])
		if err != nil {
			return "", err
		}
		if cmd == "throttle" {
			f.back.Throttle(n)
		} else {
			f.back.Unavailable(n)
		}
		return fmt.Sprintf("%s %d", cmd, n), nil
	case "tokenfault":
		fault := ""
		if len(rest) > 0 {
			fault = rest[0]
		}
		f.back.SetTokenFault(fault, "")
		return "token fault " + fault, nil
	case "expire":
		f.back.SetTokenFault(fakegraph.TokenExpired, "")
		return "the Graph client secret is now expired", nil
	case "unexpire":
		f.back.SetTokenFault("", "")
		return "the Graph client secret is valid again", nil
	case "forbid":
		if err := need(1); err != nil {
			return "", err
		}
		f.forbidden = append(f.forbidden, rest[0])
		return "403 on " + rest[0], nil
	case "unforbid":
		f.forbidden = nil
		return "no more 403", nil
	case "newapp":
		if err := need(2); err != nil {
			return "", err
		}
		f.apps[rest[0]] = rest[1]
		return "application " + rest[0] + " registered for the sign-in", nil
	case "allowdisabled":
		f.allowDisabled = len(rest) > 0 && rest[0] == "on"
		return fmt.Sprintf("disabled people may sign in: %v", f.allowDisabled), nil
	case "requests":
		return strconv.Itoa(f.back.Count()), nil
	default:
		return "", fmt.Errorf("unknown command %q", cmd)
	}
}

func (f *Fake) statusLocked() string {
	var b strings.Builder
	for _, k := range personKeys {
		if p, ok := f.people[k]; ok {
			fmt.Fprintf(&b, "person %s id=%s enabled=%v type=%s\n", k, p.ID, p.Enabled != nil && *p.Enabled, p.UserType)
		}
	}
	for _, k := range groupKeys {
		if g, ok := f.groups[k]; ok {
			fmt.Fprintf(&b, "group %s id=%s name=%q members=%d\n", k, g.ID, g.DisplayName, len(g.Members))
		}
	}
	fmt.Fprintf(&b, "tenant %s graph-client %s sign-ins %d graph-requests %d\n", f.cfg.Tenant, f.cfg.GraphClient, f.signIns, f.back.Count())
	return b.String()
}
