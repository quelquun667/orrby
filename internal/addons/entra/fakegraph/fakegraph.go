// Package fakegraph is a fake Microsoft Graph and a fake token endpoint of
// Microsoft Entra ID, for the tests of the entra addon and for the trial of
// the real binary without a tenant (cmd/fakeentra, build tag entratest).
// It is never part of a published build: the CI checks that cmd/orrby
// does not depend on it.
//
// The error codes and texts are copied from Microsoft's documentation, not
// from a real tenant: they are as the study found them, not tried.
package fakegraph

import (
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Person is a user of the fake tenant.
type Person struct {
	ID, UPN, DisplayName, Mail, UserType string
	// Enabled is accountEnabled; nil leaves it out of the answers.
	Enabled *bool
}

// Group is a group of the fake tenant. Members are ids of people or of
// other groups (nested groups are expanded, as transitiveMembers does).
type Group struct {
	ID, DisplayName, Visibility string
	GroupTypes                  []string
	// Security is securityEnabled; nil leaves it out of the answers.
	Security *bool
	Members  []string
}

// Options set up the fake tenant.
type Options struct {
	Tenant, ClientID, Secret string
	People                   []Person
	Groups                   []Group
	// PageSize caps $top (999 when 0), to read a group in several pages.
	PageSize int
}

// Request is one request the fake received.
type Request struct {
	Method, Path string
	Query        url.Values
	Header       http.Header
}

// The token faults of SetTokenFault.
const (
	TokenExpired      = "expired"      // invalid_client, AADSTS7000222
	TokenInvalid      = "invalid"      // invalid_client, AADSTS7000215
	TokenUnauthorized = "unauthorized" // unauthorized_client, AADSTS700016
	TokenNoTenant     = "no_tenant"    // invalid_request, AADSTS90002
	TokenBadScope     = "bad_scope"    // invalid_scope, AADSTS70011
	TokenRedirect     = "redirect"     // 302 to another path of the fake
	TokenUnavailable  = "unavailable"  // 503
)

// Server is the fake, on TLS.
type Server struct {
	srv *httptest.Server

	mu          sync.Mutex
	opts        Options
	people      map[string]Person
	groups      map[string]Group
	token       string
	requests    []Request
	inFlight    int
	maxInFlight int
	redirected  int
	tokenFault  string
	marker      string
	throttle    int
	retryAfter  string
	cut         int
	unavailable int
	forbidden   []string
	loop        bool
	otherHost   bool
	truncated   bool
	huge        bool
	latency     time.Duration
}

// New starts the fake for t, closed at its end. t may be nil (the caller
// then calls Close).
func New(t testing.TB, opts Options) *Server {
	f := &Server{opts: opts, token: "fake-access-token-" + strconv.FormatInt(time.Now().UnixNano(), 36)}
	f.setData(opts.People, opts.Groups)
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	if t != nil {
		t.Cleanup(f.srv.Close)
	}
	return f
}

func (f *Server) setData(people []Person, groups []Group) {
	f.people = make(map[string]Person, len(people))
	for _, p := range people {
		f.people[strings.ToLower(p.ID)] = p
	}
	f.groups = make(map[string]Group, len(groups))
	for _, g := range groups {
		f.groups[strings.ToLower(g.ID)] = g
	}
}

// Close stops the fake.
func (f *Server) Close() { f.srv.Close() }

// URL is the fake's address: https://127.0.0.1:<port>, both the login
// and the Graph host.
func (f *Server) URL() string { return f.srv.URL }

// CertPool trusts the fake's certificate only.
func (f *Server) CertPool() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(f.srv.Certificate())
	return pool
}

// Certificate is the fake's certificate (PEM is the caller's business).
func (f *Server) Certificate() *x509.Certificate { return f.srv.Certificate() }

// AccessToken is the token the fake issues.
func (f *Server) AccessToken() string { return f.token }

// Requests are the Graph and token requests received, in order.
func (f *Server) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

// Count is how many requests were received.
func (f *Server) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// MaxInFlight is the most Graph requests served at once.
func (f *Server) MaxInFlight() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maxInFlight
}

// RedirectHits counts the requests that followed the token redirect.
func (f *Server) RedirectHits() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.redirected
}

// SetTokenFault makes the token endpoint fail ("" for none); marker is
// added to Microsoft's error_description.
func (f *Server) SetTokenFault(fault, marker string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokenFault, f.marker = fault, marker
}

// Throttle answers 429 with Retry-After: 10 to the next n Graph requests.
func (f *Server) Throttle(n int) { f.ThrottleFor(n, "10") }

// ThrottleFor is Throttle with the given Retry-After header.
func (f *Server) ThrottleFor(n int, retryAfter string) {
	f.mu.Lock()
	f.throttle, f.retryAfter = n, retryAfter
	f.mu.Unlock()
}

// Cut closes the connection, with no answer, of the next n Graph requests
// (the token endpoint keeps answering): a Graph that cannot be reached.
func (f *Server) Cut(n int) { f.mu.Lock(); f.cut = n; f.mu.Unlock() }

// Unavailable answers 503 to the next n Graph requests (-1: always).
func (f *Server) Unavailable(n int) { f.mu.Lock(); f.unavailable = n; f.mu.Unlock() }

// Forbid answers 403 Authorization_RequestDenied to the Graph paths that
// start with prefix (for example "/v1.0/users").
func (f *Server) Forbid(prefix string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forbidden = append(f.forbidden, prefix)
}

// LoopNextLink makes every page of members point to one more page, forever.
func (f *Server) LoopNextLink(on bool) { f.mu.Lock(); f.loop = on; f.mu.Unlock() }

// OtherHostNextLink makes every nextLink point to another host.
func (f *Server) OtherHostNextLink(on bool) { f.mu.Lock(); f.otherHost = on; f.mu.Unlock() }

// TruncatePages cuts the JSON of every page of members.
func (f *Server) TruncatePages(on bool) { f.mu.Lock(); f.truncated = on; f.mu.Unlock() }

// HugePages makes every page of members weigh 17 MiB.
func (f *Server) HugePages(on bool) { f.mu.Lock(); f.huge = on; f.mu.Unlock() }

// SetLatency makes each Graph request wait d.
func (f *Server) SetLatency(d time.Duration) { f.mu.Lock(); f.latency = d; f.mu.Unlock() }

// SetPerson adds or replaces a person (cmd/fakeentra disables people so).
func (f *Server) SetPerson(p Person) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.people[strings.ToLower(p.ID)] = p
}

// RemovePerson takes a person out of the tenant.
func (f *Server) RemovePerson(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.people, strings.ToLower(id))
}

// SetGroup adds or replaces a group.
func (f *Server) SetGroup(g Group) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.groups[strings.ToLower(g.ID)] = g
}

// RemoveGroup takes a group out of the tenant (404 from then on).
func (f *Server) RemoveGroup(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.groups, strings.ToLower(id))
}

// PersonID and GroupID are the ids Generate gives.
func PersonID(i int) string { return fmt.Sprintf("00000001-0000-4000-8000-%012x", i) }

// GroupID is the id of the i-th generated group.
func GroupID(i int) string { return fmt.Sprintf("00000002-0000-4000-8000-%012x", i) }

// Generate is a tenant of people persons and groups groups: the last
// groups-1 hold each person three times over, the first ("everyone")
// holds them all; the last guests people are guests.
func Generate(people, groups, guests int) ([]Person, []Group) {
	on := true
	ps := make([]Person, people)
	gs := make([]Group, groups)
	sec := true
	for j := range gs {
		gs[j] = Group{ID: GroupID(j), DisplayName: fmt.Sprintf("Group %04d", j), Security: &sec}
	}
	gs[0].DisplayName = "Everyone"
	rest := groups - 1
	for i := range ps {
		ps[i] = Person{ID: PersonID(i), UPN: fmt.Sprintf("user%05d@contoso.test", i),
			DisplayName: fmt.Sprintf("User %05d", i), Mail: fmt.Sprintf("user%05d@contoso.test", i), Enabled: &on}
		if i >= people-guests {
			ps[i].UserType = "Guest"
			ps[i].UPN = fmt.Sprintf("guest%05d_example.com#EXT#@contoso.test", i)
			ps[i].Mail = fmt.Sprintf("guest%05d@example.com", i)
		}
		gs[0].Members = append(gs[0].Members, ps[i].ID)
		if rest > 0 {
			for _, j := range []int{i % rest, (i*7 + 3) % rest, (i*13 + 5) % rest} {
				if !slices.Contains(gs[1+j].Members, ps[i].ID) {
					gs[1+j].Members = append(gs[1+j].Members, ps[i].ID)
				}
			}
		}
	}
	return ps, gs
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func graphError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"code": code, "message": message}})
}

func (f *Server) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests = append(f.requests, Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Header: r.Header.Clone()})
	f.mu.Unlock()
	switch {
	case r.URL.Path == "/redirected":
		f.mu.Lock()
		f.redirected++
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"token_type": "Bearer", "expires_in": 3599, "access_token": f.token})
	case strings.HasSuffix(r.URL.Path, "/oauth2/v2.0/token") && r.Method == http.MethodPost:
		f.serveToken(w, r)
	case strings.HasPrefix(r.URL.Path, "/v1.0/") && r.Method == http.MethodGet:
		f.serveGraph(w, r)
	default:
		graphError(w, http.StatusNotFound, "BadRequest", "Resource not found for the segment.")
	}
}

func tokenError(w http.ResponseWriter, status int, code, description string) {
	writeJSON(w, status, map[string]any{"error": code, "error_description": description,
		"error_codes": []int{}, "timestamp": time.Now().UTC().Format(time.DateTime)})
}

func (f *Server) serveToken(w http.ResponseWriter, r *http.Request) {
	tenant := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), "/oauth2/v2.0/token")
	_ = r.ParseForm()
	f.mu.Lock()
	fault, marker := f.tokenFault, f.marker
	f.mu.Unlock()
	switch {
	case fault == TokenRedirect:
		http.Redirect(w, r, "/redirected", http.StatusFound)
	case fault == TokenUnavailable:
		w.WriteHeader(http.StatusServiceUnavailable)
	case tenant != f.opts.Tenant || fault == TokenNoTenant:
		tokenError(w, http.StatusBadRequest, "invalid_request",
			"AADSTS90002: Tenant '"+tenant+"' not found. Check to make sure you have the correct tenant ID. "+marker)
	case r.PostForm.Get("client_id") != f.opts.ClientID || fault == TokenUnauthorized:
		tokenError(w, http.StatusBadRequest, "unauthorized_client",
			"AADSTS700016: Application with identifier was not found in the directory. "+marker)
	case fault == TokenExpired:
		tokenError(w, http.StatusUnauthorized, "invalid_client",
			"AADSTS7000222: The provided client secret keys for app are expired. "+marker)
	case r.PostForm.Get("client_secret") != f.opts.Secret || fault == TokenInvalid:
		tokenError(w, http.StatusUnauthorized, "invalid_client",
			"AADSTS7000215: Invalid client secret provided. "+marker)
	case fault == TokenBadScope || !strings.HasSuffix(r.PostForm.Get("scope"), "/.default") ||
		r.PostForm.Get("grant_type") != "client_credentials":
		tokenError(w, http.StatusBadRequest, "invalid_scope", "AADSTS70011: The provided value for the input parameter 'scope' is not valid. "+marker)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"token_type": "Bearer", "expires_in": 3599, "ext_expires_in": 3599, "access_token": f.token})
	}
}

// fault answers the Graph request with the fault set for it, if any.
func (f *Server) fault(w http.ResponseWriter, path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.forbidden {
		if strings.HasPrefix(path, p) {
			graphError(w, http.StatusForbidden, "Authorization_RequestDenied", "Insufficient privileges to complete the operation.")
			return true
		}
	}
	if f.cut > 0 {
		f.cut--
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			_ = conn.Close()
		}
		return true
	}
	if f.throttle > 0 {
		f.throttle--
		w.Header().Set("Retry-After", f.retryAfter)
		graphError(w, http.StatusTooManyRequests, "TooManyRequests", "Too many requests.")
		return true
	}
	if f.unavailable != 0 {
		if f.unavailable > 0 {
			f.unavailable--
		}
		graphError(w, http.StatusServiceUnavailable, "serviceNotAvailable", "Service unavailable.")
		return true
	}
	return false
}

func (f *Server) serveGraph(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.inFlight++
	f.maxInFlight = max(f.maxInFlight, f.inFlight)
	latency := f.latency
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.inFlight--
		f.mu.Unlock()
	}()
	if latency > 0 {
		time.Sleep(latency)
	}
	if r.Header.Get("Authorization") != "Bearer "+f.token {
		graphError(w, http.StatusUnauthorized, "InvalidAuthenticationToken", "Access token is empty.")
		return
	}
	if f.fault(w, r.URL.Path) {
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1.0/"), "/")
	switch {
	case len(parts) == 1 && parts[0] == "users":
		f.mu.Lock()
		var first []map[string]any
		for _, p := range f.people {
			first = append(first, userJSON(p))
			break
		}
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"value": first})
	case len(parts) == 1 && parts[0] == "groups":
		f.serveGroups(w, r)
	case len(parts) == 2 && parts[0] == "groups":
		f.mu.Lock()
		g, ok := f.groups[strings.ToLower(parts[1])]
		f.mu.Unlock()
		if !ok {
			graphError(w, http.StatusNotFound, "Request_ResourceNotFound",
				"Resource '"+parts[1]+"' does not exist or one of its queried reference-property objects are not present.")
			return
		}
		writeJSON(w, http.StatusOK, groupJSON(g))
	case len(parts) == 4 && parts[0] == "groups" && parts[2] == "transitiveMembers" && parts[3] == "microsoft.graph.user":
		f.serveMembers(w, r, strings.ToLower(parts[1]))
	default:
		graphError(w, http.StatusBadRequest, "BadRequest", "Resource not found for the segment.")
	}
}

func userJSON(p Person) map[string]any {
	m := map[string]any{"id": p.ID, "userPrincipalName": p.UPN, "displayName": p.DisplayName,
		"mail": nilIfEmpty(p.Mail), "userType": p.UserType}
	if p.Enabled != nil {
		m["accountEnabled"] = *p.Enabled
	}
	return m
}

func groupJSON(g Group) map[string]any {
	types := g.GroupTypes
	if types == nil {
		types = []string{}
	}
	m := map[string]any{"id": g.ID, "displayName": g.DisplayName, "visibility": nilIfEmpty(g.Visibility),
		"groupTypes": types, "mailEnabled": false}
	if g.Security != nil {
		m["securityEnabled"] = *g.Security
	}
	return m
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// transitive lists the people of a group, nested groups expanded, once
// each, in a stable order.
func (f *Server) transitive(id string) []Person {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Person
	seen := map[string]bool{}
	var walk func(gid string)
	walk = func(gid string) {
		if seen["g:"+gid] {
			return
		}
		seen["g:"+gid] = true
		for _, m := range f.groups[gid].Members {
			m = strings.ToLower(m)
			if p, ok := f.people[m]; ok && !seen[m] {
				seen[m] = true
				out = append(out, p)
			} else if _, ok := f.groups[m]; ok {
				walk(m)
			}
		}
	}
	walk(id)
	return out
}

func (f *Server) serveMembers(w http.ResponseWriter, r *http.Request, id string) {
	q := r.URL.Query()
	if r.Header.Get("ConsistencyLevel") != "eventual" || q.Get("$count") != "true" {
		graphError(w, http.StatusBadRequest, "Request_UnsupportedQuery",
			"Request with $count requires the ConsistencyLevel header set to eventual.")
		return
	}
	f.mu.Lock()
	_, ok := f.groups[id]
	loop, other, truncated, huge := f.loop, f.otherHost, f.truncated, f.huge
	f.mu.Unlock()
	if !ok {
		graphError(w, http.StatusNotFound, "Request_ResourceNotFound", "Resource '"+id+"' does not exist.")
		return
	}
	top, err := strconv.Atoi(q.Get("$top"))
	if err != nil || top < 1 || top > 999 {
		top = 100
	}
	if f.opts.PageSize > 0 {
		top = min(top, f.opts.PageSize)
	}
	skip, _ := strconv.Atoi(q.Get("$skiptoken"))
	all := f.transitive(id)
	end := min(skip+top, len(all))
	value := make([]map[string]any, 0, max(end-skip, 0))
	for _, p := range all[min(skip, len(all)):end] {
		value = append(value, userJSON(p))
	}
	out := map[string]any{"@odata.count": len(all), "value": value}
	next := url.Values{"$select": {q.Get("$select")}, "$top": {strconv.Itoa(top)}, "$count": {"true"}}
	switch {
	case loop:
		// A new link each time, never an end: only a bound stops the reader.
		next.Set("$skiptoken", strconv.Itoa(skip+1))
		out["@odata.nextLink"] = f.srv.URL + r.URL.Path + "?" + next.Encode()
	case end < len(all):
		next.Set("$skiptoken", strconv.Itoa(end))
		base := f.srv.URL
		if other {
			base = "https://127.0.0.1:1"
		}
		out["@odata.nextLink"] = base + r.URL.Path + "?" + next.Encode()
	}
	switch {
	case huge:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"value":[],"pad":"`))
		_, _ = w.Write([]byte(strings.Repeat("x", 17<<20)))
		_, _ = w.Write([]byte(`"}`))
	case truncated:
		b, _ := json.Marshal(out)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b[:len(b)/2])
	default:
		writeJSON(w, http.StatusOK, out)
	}
}

// serveGroups answers GET /groups: the first group, or a $search on the
// display name ("displayName:term", '"' and '\' escaped by '\').
func (f *Server) serveGroups(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	search, ok := q["$search"]
	f.mu.Lock()
	defer f.mu.Unlock()
	if !ok {
		var first []map[string]any
		for _, g := range f.groups {
			first = append(first, map[string]any{"id": g.ID})
			break
		}
		writeJSON(w, http.StatusOK, map[string]any{"value": first})
		return
	}
	if r.Header.Get("ConsistencyLevel") != "eventual" || len(search) != 1 {
		graphError(w, http.StatusBadRequest, "Request_UnsupportedQuery", "Search requires the ConsistencyLevel header set to eventual.")
		return
	}
	term, okTerm := strings.CutPrefix(search[0], `"displayName:`)
	term, okEnd := strings.CutSuffix(term, `"`)
	if !okTerm || !okEnd {
		graphError(w, http.StatusBadRequest, "Request_BadRequest", "Invalid $search.")
		return
	}
	term = strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(term)
	top, err := strconv.Atoi(q.Get("$top"))
	if err != nil || top < 1 {
		top = 100
	}
	ids := make([]string, 0, len(f.groups))
	for id := range f.groups {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	value := []map[string]any{}
	for _, id := range ids {
		g := f.groups[id]
		if strings.Contains(strings.ToLower(g.DisplayName), strings.ToLower(term)) && len(value) < top {
			value = append(value, groupJSON(g))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"value": value})
}
