package entra

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addons/entra/fakegraph"
)

// syncFails runs one sync that must fail with key, hand nothing to the
// core, and count one failure.
func syncFails(t *testing.T, e *env, key string) {
	t.Helper()
	_, err := e.a.Sync(context.Background())
	if got := keyOf(err); got != key {
		t.Fatalf("sync: %v (key %q); want %q", err, got, key)
	}
	if n := len(e.dir.applied()); n != 0 {
		t.Fatalf("a failed read handed %d snapshots to the core", n)
	}
	st, _ := e.a.statusNow(context.Background())
	if st.LastError != key || st.Failures != 1 || st.Running {
		t.Fatalf("status %+v", st)
	}
}

func TestReader429ThenOK(t *testing.T) {
	e := setup(t, tenantData(), baseSettings())
	e.f.Throttle(3)
	if _, err := e.a.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(e.dir.applied()); n != 1 {
		t.Fatalf("%d snapshots", n)
	}
	tens := 0
	for _, w := range e.waited() {
		if w == 10*time.Second {
			tens++
		}
	}
	if tens != 3 {
		t.Errorf("waits %v; want three of 10 s (Retry-After)", e.waited())
	}
	st, _ := e.a.statusNow(context.Background())
	if st.RetryAt != nil || st.LastError != "" || st.Failures != 0 || st.Report == nil {
		t.Errorf("status %+v", st)
	}
}

func TestReader5xxNothingApplied(t *testing.T) {
	e := setup(t, tenantData(), baseSettings())
	e.f.Unavailable(-1)
	tries := 0
	e.a.wait = func(ctx context.Context, d time.Duration) error {
		if tries++; tries > 20 {
			return errors.New("tried forever")
		}
		e.mu.Lock()
		e.waits = append(e.waits, d)
		e.mu.Unlock()
		return nil
	}
	syncFails(t, e, keyUnavailable)
	if w := e.waited(); fmt.Sprint(w) != "[1s 2s 4s 8s 16s]" {
		t.Errorf("waits %v", w)
	}
	e.f.Unavailable(0)
	e.f.Throttle(MaxTries)
	_, err := e.a.Sync(context.Background())
	if keyOf(err) != keyThrottled || len(e.dir.applied()) != 0 {
		t.Errorf("six 429: %v", err)
	}
}

func TestReaderNextLinkLoop(t *testing.T) {
	opts := tenantData()
	opts.PageSize = 2
	e := setup(t, opts, baseSettings())
	e.f.LoopNextLink(true)
	syncFails(t, e, keyTooManyPages)
	pages := 0
	for _, r := range e.f.Requests() {
		if strings.HasSuffix(r.Path, "/microsoft.graph.user") {
			pages++
		}
	}
	if pages > maxPagesPerGroup {
		t.Errorf("%d pages read", pages)
	}
}

func TestReaderNextLinkOtherHost(t *testing.T) {
	opts := tenantData()
	opts.PageSize = 1
	e := setup(t, opts, baseSettings())
	e.f.OtherHostNextLink(true)
	syncFails(t, e, keyBadNextLink)
	r := &reader{host: "graph.microsoft.com"}
	for link, want := range map[string]bool{
		"https://graph.microsoft.com/v1.0/groups/x/members?$skiptoken=a": true,
		"http://graph.microsoft.com/v1.0/groups":                         false,
		"https://graph.microsoft.com.evil.net/v1.0/groups":               false,
		"https://graph.microsoft.com:444/v1.0/groups":                    false,
		"https://user@graph.microsoft.com/v1.0/groups":                   false,
		"https://graph.microsoft.com/beta/groups":                        false,
		"/v1.0/groups": false,
		"https://GRAPH.microsoft.com/v1.0/groups": false,
	} {
		if got := r.checkNext(link); got != want {
			t.Errorf("checkNext(%q) = %v", link, got)
		}
	}
}

func TestReaderTruncatedPage(t *testing.T) {
	e := setup(t, tenantData(), baseSettings())
	e.f.TruncatePages(true)
	syncFails(t, e, keyBadAnswer)
}

func TestReaderPageTooLarge(t *testing.T) {
	e := setup(t, tenantData(), baseSettings())
	e.f.HugePages(true)
	syncFails(t, e, keyPageTooLarge)
}

func TestReaderGroup404Missing(t *testing.T) {
	s := baseSettings()
	s.Groups = []string{gStaff, gMissing}
	e := setup(t, tenantData(), s)
	if _, err := e.a.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	snaps := e.dir.applied()
	if len(snaps) != 1 || len(snaps[0].Groups) != 1 || snaps[0].Groups[0].ExternalID != gStaff {
		t.Fatalf("snapshots %+v", snaps)
	}
	st, _ := e.a.statusNow(context.Background())
	if len(st.Groups) != 2 || st.Groups[0].Name != "Staff" || st.Groups[0].People != 4 || st.Groups[0].Missing ||
		!st.Groups[1].Missing || st.Groups[1].ID != gMissing {
		t.Errorf("status groups %+v", st.Groups)
	}
	if st.GuestsSkipped != 1 {
		t.Errorf("guests skipped %d", st.GuestsSkipped)
	}
}

func TestReaderAdminGroup404(t *testing.T) {
	s := baseSettings()
	s.AdminGroup = gMissing
	syncFails(t, setup(t, tenantData(), s), keyAdminMissing)
}

// TestStatusAdminGroup: the administrators group comes back with its name,
// apart from the synced groups, so the screen can say which group it is.
func TestStatusAdminGroup(t *testing.T) {
	e := setup(t, tenantData(), baseSettings())
	if st, _ := e.a.statusNow(context.Background()); st.AdminGroup != nil {
		t.Errorf("before any read: %+v", st.AdminGroup)
	}
	if _, err := e.a.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	st, _ := e.a.statusNow(context.Background())
	want := GroupState{ID: gAdmins, Name: "OrrbyAdmins", People: 2}
	if st.AdminGroup == nil || *st.AdminGroup != want {
		t.Errorf("admin group %+v, want %+v", st.AdminGroup, want)
	}
	if len(st.Groups) != 1 || st.Groups[0].ID != gStaff {
		t.Errorf("the admin group leaked into the synced groups: %+v", st.Groups)
	}
	rec := e.call(t, http.MethodGet, "/status", nil)
	if !strings.Contains(rec.Body.String(), `"adminGroup":{"id":"`+gAdmins+`","name":"OrrbyAdmins","people":2,"missing":false}`) {
		t.Errorf("status JSON: %s", rec.Body)
	}

	s := baseSettings()
	s.AdminGroup = ""
	e = setup(t, tenantData(), s)
	if _, err := e.a.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rec := e.call(t, http.MethodGet, "/status", nil); !strings.Contains(rec.Body.String(), `"adminGroup":null`) {
		t.Errorf("without an administrators group: %s", rec.Body)
	}
}

func TestReaderHiddenGroup(t *testing.T) {
	s := baseSettings()
	s.Groups = []string{gStaff, gHidden}
	syncFails(t, setup(t, tenantData(), s), keyGroupHidden)
}

func TestReaderAdminGroupOpen(t *testing.T) {
	s := baseSettings()
	s.AdminGroup = gPublic
	syncFails(t, setup(t, tenantData(), s), keyAdminOpen)
	opts := tenantData()
	opts.Groups = append(opts.Groups, fakegraph.Group{ID: gMissing, DisplayName: "Not security", Security: ptr(false),
		Visibility: "Private", Members: []string{pAlex}})
	s.AdminGroup = gMissing
	syncFails(t, setup(t, opts, s), keyAdminOpen)
}

func TestReaderParallelBound(t *testing.T) {
	people, groups := fakegraph.Generate(40, 21, 0)
	e := setup(t, fakegraph.Options{Tenant: tenant, ClientID: clientID, Secret: secret, People: people, Groups: groups},
		Settings{Cloud: "global", TenantID: tenant, ClientID: clientID, Groups: ids(groups), IntervalMinutes: 60})
	e.f.SetLatency(20 * time.Millisecond)
	if _, err := e.a.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m := e.f.MaxInFlight(); m > maxInFlight || m < 2 {
		t.Errorf("%d requests at once; want 2 to %d", m, maxInFlight)
	}
}

func ids(groups []fakegraph.Group) []string {
	out := make([]string, len(groups))
	for i, g := range groups {
		out[i] = g.ID
	}
	return out
}

func TestReaderRequests(t *testing.T) {
	e := setup(t, tenantData(), baseSettings())
	if _, err := e.a.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	reqs := e.f.Requests()
	if len(reqs) == 0 || reqs[0].Method != "POST" || reqs[0].Path != "/"+tenant+"/oauth2/v2.0/token" {
		t.Fatalf("first request %+v", reqs)
	}
	tokens, infos, members := 0, map[string]bool{}, map[string]bool{}
	for _, r := range reqs {
		if r.Method == "POST" {
			tokens++
			continue
		}
		if r.Header.Get("Authorization") != "Bearer "+e.f.AccessToken() {
			t.Errorf("%s without the token", r.Path)
		}
		switch {
		case strings.HasSuffix(r.Path, "/transitiveMembers/microsoft.graph.user"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.Path, "/v1.0/groups/"), "/transitiveMembers/microsoft.graph.user")
			members[id] = true
			want := url.Values{"$select": {selectMembers}, "$top": {"999"}, "$count": {"true"}}
			if r.Query.Encode() != want.Encode() || r.Header.Get("ConsistencyLevel") != "eventual" {
				t.Errorf("members of %s: %v %v", id, r.Query, r.Header)
			}
		case strings.HasPrefix(r.Path, "/v1.0/groups/"):
			infos[strings.TrimPrefix(r.Path, "/v1.0/groups/")] = true
			if r.Query.Encode() != (url.Values{"$select": {selectGroup}}).Encode() || r.Header.Get("ConsistencyLevel") != "" {
				t.Errorf("group %s: %v", r.Path, r.Query)
			}
		default:
			t.Errorf("unexpected %s %s", r.Method, r.Path)
		}
	}
	if tokens != 1 || len(infos) != 2 || !infos[gStaff] || !infos[gAdmins] || len(members) != 2 {
		t.Errorf("tokens %d, groups %v, members %v", tokens, infos, members)
	}
	if selectGroup != "id,displayName,visibility,groupTypes,securityEnabled" ||
		selectMembers != "id,userPrincipalName,displayName,mail,accountEnabled,userType" {
		t.Error("$select changed")
	}
}

func TestReaderEntriesBound(t *testing.T) {
	if testing.Short() {
		t.Skip("reads more than 500,000 entries")
	}
	on := true
	// 5,000 people in 101 groups: 505,000 entries.
	people := make([]fakegraph.Person, 5000)
	members := make([]string, len(people))
	for i := range people {
		people[i] = fakegraph.Person{ID: fakegraph.PersonID(i), UPN: fmt.Sprintf("u%d@contoso.com", i), Enabled: &on}
		members[i] = people[i].ID
	}
	groups := make([]fakegraph.Group, 101)
	for j := range groups {
		groups[j] = fakegraph.Group{ID: fakegraph.GroupID(j), DisplayName: fmt.Sprint(j), Security: &on, Members: members}
	}
	s := Settings{Cloud: "global", TenantID: tenant, ClientID: clientID, Groups: ids(groups), IntervalMinutes: 60}
	e := setup(t, fakegraph.Options{Tenant: tenant, ClientID: clientID, Secret: secret, People: people, Groups: groups}, s)
	syncFails(t, e, keyTooManyPeople)
	if total := 1 + len(groups)*(1+6); e.f.Count() >= total {
		t.Errorf("entries: %d requests of %d: the read went to its end", e.f.Count(), total)
	}

	// 60,000 people in three groups: stops once past 50,000.
	people = make([]fakegraph.Person, 60000)
	groups = []fakegraph.Group{{ID: fakegraph.GroupID(0), Security: &on}, {ID: fakegraph.GroupID(1), Security: &on}, {ID: fakegraph.GroupID(2), Security: &on}}
	for i := range people {
		people[i] = fakegraph.Person{ID: fakegraph.PersonID(i), UPN: fmt.Sprintf("u%d@contoso.com", i), Enabled: &on}
		groups[i%3].Members = append(groups[i%3].Members, people[i].ID)
	}
	s.Groups = ids(groups)
	e = setup(t, fakegraph.Options{Tenant: tenant, ClientID: clientID, Secret: secret, People: people, Groups: groups}, s)
	syncFails(t, e, keyTooManyPeople)
	if total := 1 + 3*(1+21); e.f.Count() >= total {
		t.Errorf("people: %d requests of %d: the read went to its end", e.f.Count(), total)
	}
}
