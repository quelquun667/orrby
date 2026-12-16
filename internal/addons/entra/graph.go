package entra

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// The bounds of the reader.
const (
	// maxPage is the most one answer of Graph may weigh.
	maxPage = 16 << 20
	// maxPagesPerGroup bounds the pages of one group's members.
	maxPagesPerGroup = 200
	// maxInFlight is how many Graph requests one sync sends at once.
	maxInFlight = 4
	// requestTimeout bounds one request.
	requestTimeout = 60 * time.Second
	// syncTimeout bounds one sync (as the ldap addon).
	syncTimeout = 10 * time.Minute
	// testTimeout bounds one Test: two requests for each group, one after
	// the other, so twice requestTimeout leaves room for a tenant with a
	// score of groups on a slow Graph, and still ends sooner than a sync.
	testTimeout = 2 * time.Minute
)

// The $select of each request.
const (
	selectGroup   = "id,displayName,visibility,groupTypes,securityEnabled"
	selectMembers = "id,userPrincipalName,displayName,mail,accountEnabled,userType"
	selectSearch  = "id,displayName,groupTypes,securityEnabled,mailEnabled,visibility"
)

// newClient is the addon's own HTTP client: 60 s per request, the
// system's roots (roots only for the test cloud), no redirect ever
// followed (the 3xx answer comes back as it is, and is refused).
func newClient(roots *x509.CertPool) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	return &http.Client{
		Timeout:       requestTimeout,
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// reader reads Graph for one sync or one test.
type reader struct {
	ep     Endpoints
	host   string // the Graph host, the only one a nextLink may name
	client *http.Client
	tok    *tokenSource
	retry  retryPolicy // syncRetry, or interactiveRetry for Test and the search
	wait   func(ctx context.Context, d time.Duration) error
	now    func() time.Time
	sem    chan struct{}
	// onRetry tells the status when a 429 makes the reader wait.
	onRetry func(at time.Time)

	mu      sync.Mutex
	people  map[string]GraphUser
	entries int
}

func newReader(ep Endpoints, client *http.Client, tok *tokenSource,
	wait func(context.Context, time.Duration) error, now func() time.Time) *reader {
	u, _ := url.Parse(ep.Graph)
	return &reader{ep: ep, host: u.Host, client: client, tok: tok, retry: syncRetry, wait: wait, now: now,
		sem: make(chan struct{}, maxInFlight), people: map[string]GraphUser{}}
}

// answer is one answer of Graph, its body read whole.
type answer struct {
	status int
	body   []byte
}

// get sends one GET to Graph, tried again as RetryAfter says. A 429 or a
// 5xx after the tries is entra_throttled or entra_unavailable; a page over
// 16 MiB is entra_page_too_large. Other statuses come back to the caller.
func (r *reader) get(ctx context.Context, rawURL string, eventual bool) (answer, error) {
	for try := 1; ; try++ {
		a, header, err := r.send(ctx, rawURL, eventual)
		if err != nil {
			var p *problemErr
			if errors.As(err, &p) {
				return answer{}, p
			}
			if ctx.Err() != nil {
				return answer{}, ctx.Err()
			}
			a.status = http.StatusServiceUnavailable // a network error counts as a 503
		}
		wait, again := retryAfterWith(r.retry, a.status, header, try, r.now())
		if !again {
			switch {
			case a.status == http.StatusTooManyRequests:
				return answer{}, fail(keyThrottled)
			case a.status >= 500 && err != nil:
				return answer{}, fail(keyUnreachable)
			case a.status >= 500:
				return answer{}, fail(keyUnavailable)
			}
			return a, nil
		}
		if a.status == http.StatusTooManyRequests && r.onRetry != nil {
			r.onRetry(r.now().Add(wait))
		}
		if err := r.wait(ctx, wait); err != nil {
			return answer{}, err
		}
	}
}

// send is one try of get, holding one of the 4 places.
func (r *reader) send(ctx context.Context, rawURL string, eventual bool) (answer, string, error) {
	select {
	case r.sem <- struct{}{}:
	case <-ctx.Done():
		return answer{}, "", ctx.Err()
	}
	defer func() { <-r.sem }()
	tok, err := r.tok.token(ctx)
	if err != nil {
		return answer{}, "", err
	}
	// rawURL is the cloud's Graph address from the closed list, or a
	// nextLink checked by checkNext (https, the Graph host, /v1.0/).
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil) //nolint:gosec // G704: see above
	if err != nil {
		return answer{}, "", fail(keyBadAnswer)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	if eventual {
		req.Header.Set("ConsistencyLevel", "eventual")
	}
	resp, err := r.client.Do(req) //nolint:gosec // G704: the address is checked above
	if err != nil {
		return answer{}, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPage+1))
	if err != nil {
		return answer{}, "", err
	}
	if len(body) > maxPage {
		return answer{}, "", fail(keyPageTooLarge)
	}
	return answer{status: resp.StatusCode, body: body}, resp.Header.Get("Retry-After"), nil
}

// graphURL is {Graph}/v1.0/{path}?{query}, the query built by url.Values,
// never by concatenation.
func (r *reader) graphURL(path string, q url.Values) string {
	u := r.ep.Graph + "/v1.0/" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

// statusProblem names a non-2xx answer of Graph that is not tried again.
func statusProblem(status int) error {
	switch {
	case status == http.StatusForbidden || status == http.StatusUnauthorized:
		return fail(keyPermission)
	case status >= 300:
		return fail(keyBadAnswer)
	}
	return nil
}

// groupInfo reads one group; found is false for a 404.
func (r *reader) groupInfo(ctx context.Context, id string) (info GraphGroupInfo, found bool, err error) {
	a, err := r.get(ctx, r.graphURL("groups/"+url.PathEscape(id), url.Values{"$select": {selectGroup}}), false)
	if err != nil {
		return GraphGroupInfo{}, false, err
	}
	if a.status == http.StatusNotFound {
		return GraphGroupInfo{}, false, nil
	}
	if err := statusProblem(a.status); err != nil {
		return GraphGroupInfo{}, false, err
	}
	if json.Unmarshal(a.body, &info) != nil || !strings.EqualFold(info.ID, id) {
		return GraphGroupInfo{}, false, fail(keyBadAnswer)
	}
	return info, true, nil
}

// membersURL is the first page of a group's transitive user members.
func (r *reader) membersURL(id string) string {
	return r.graphURL("groups/"+url.PathEscape(id)+"/transitiveMembers/microsoft.graph.user", url.Values{
		"$select": {selectMembers}, "$top": {"999"}, "$count": {"true"}})
}

// checkNext reports whether a nextLink may be followed: https, the Graph
// host exactly, a path under /v1.0/.
func (r *reader) checkNext(link string) bool {
	u, err := url.Parse(link)
	return err == nil && u.Scheme == "https" && u.Host == r.host && u.User == nil &&
		strings.HasPrefix(u.Path, "/v1.0/")
}

// page is one page of members.
type page struct {
	Value    []GraphUser `json:"value"`
	NextLink string      `json:"@odata.nextLink"`
}

// members reads the transitive user members of a group, page after page,
// putting each person once in the shared table: it stops at 50,000 people
// or 500,000 entries read, before the end of the read. With onePage, only
// the first page is read and more says whether another follows.
func (r *reader) members(ctx context.Context, id string, onePage bool) (ids []string, more bool, err error) {
	link := r.membersURL(id)
	seen := map[string]bool{}
	for pages := 0; link != ""; pages++ {
		if pages >= maxPagesPerGroup || seen[link] {
			return nil, false, fail(keyTooManyPages)
		}
		seen[link] = true
		a, err := r.get(ctx, link, true)
		if err != nil {
			return nil, false, err
		}
		if err := statusProblem(a.status); err != nil {
			return nil, false, err
		}
		var p page
		if json.Unmarshal(a.body, &p) != nil {
			return nil, false, fail(keyBadAnswer)
		}
		for _, u := range p.Value {
			if u.ID == "" {
				return nil, false, fail(keyBadAnswer)
			}
			u.ID = strings.ToLower(u.ID)
			ids = append(ids, u.ID)
		}
		if err := r.keep(p.Value); err != nil {
			return nil, false, err
		}
		if p.NextLink != "" && !r.checkNext(p.NextLink) {
			return nil, false, fail(keyBadNextLink)
		}
		if onePage {
			return ids, p.NextLink != "", nil
		}
		link = p.NextLink
	}
	return ids, false, nil
}

// keep puts the people of one page in the shared table, counting the
// people and the entries read as they come.
func (r *reader) keep(users []GraphUser) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries += len(users)
	for _, u := range users {
		if _, ok := r.people[u.ID]; !ok {
			r.people[u.ID] = u
		}
	}
	if len(r.people) > MaxPeople || r.entries > MaxEntries {
		return fail(keyTooManyPeople)
	}
	return nil
}

// guest tells whether the person id, read already, is a guest of the
// tenant (userType Guest), as the snapshot tells it.
func (r *reader) guest(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.EqualFold(r.people[id].UserType, "Guest")
}

// read is one full read: the administrators group first (it must exist
// and be closed), then the synced groups, 4 requests at once at most. Any
// failure fails the whole read: nothing of it is returned. admin is the
// administrators group as read (its name and size), nil without one.
func (r *reader) read(ctx context.Context, s Settings) (groups []GraphGroup, adminIDs []string, admin *GroupState, err error) {
	if s.AdminGroup != "" {
		info, found, err := r.groupInfo(ctx, s.AdminGroup)
		switch {
		case err != nil:
			return nil, nil, nil, err
		case !found:
			return nil, nil, nil, fail(keyAdminMissing)
		case info.hidden():
			return nil, nil, nil, &problemErr{key: keyGroupHidden, group: s.AdminGroup}
		case !AdminGroupClosed(info):
			return nil, nil, nil, &problemErr{key: keyAdminOpen, group: s.AdminGroup}
		}
		if adminIDs, _, err = r.members(ctx, s.AdminGroup, false); err != nil {
			return nil, nil, nil, err
		}
		admin = &GroupState{ID: s.AdminGroup, Name: info.DisplayName, People: len(adminIDs)}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := make([]*GraphGroup, len(s.Groups))
	errs := make([]error, len(s.Groups))
	var wg sync.WaitGroup
	for i, id := range s.Groups {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i], errs[i] = r.readGroup(ctx, id)
			if errs[i] != nil {
				cancel()
			}
		}()
	}
	wg.Wait()
	if err := firstError(errs); err != nil {
		return nil, nil, nil, err
	}
	for _, g := range out {
		if g != nil {
			groups = append(groups, *g)
		}
	}
	return groups, adminIDs, admin, nil
}

// readGroup reads one synced group: nil for a 404 (missing in the core).
func (r *reader) readGroup(ctx context.Context, id string) (*GraphGroup, error) {
	info, found, err := r.groupInfo(ctx, id)
	if err != nil || !found {
		return nil, err
	}
	if info.hidden() {
		return nil, &problemErr{key: keyGroupHidden, group: id}
	}
	ids, _, err := r.members(ctx, id, false)
	if err != nil {
		return nil, err
	}
	return &GraphGroup{ID: id, DisplayName: info.DisplayName, MemberIDs: ids}, nil
}

// firstError is the first failure that is not the cancel it caused.
func firstError(errs []error) error {
	var first error
	for _, err := range errs {
		if err == nil {
			continue
		}
		var p *problemErr
		if errors.As(err, &p) {
			return err
		}
		if first == nil {
			first = err
		}
	}
	return first
}
