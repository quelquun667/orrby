package entra

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

func TestCloudEndpoints(t *testing.T) {
	want := map[string][3]string{
		"global":   {"https://login.microsoftonline.com", "https://graph.microsoft.com", "https://login.microsoftonline.com"},
		"usgov":    {"https://login.microsoftonline.us", "https://graph.microsoft.us", "https://login.microsoftonline.us"},
		"usgovdod": {"https://login.microsoftonline.us", "https://dod-graph.microsoft.us", "https://login.microsoftonline.us"},
		"china":    {"https://login.chinacloudapi.cn", "https://microsoftgraph.chinacloudapi.cn", "https://login.partner.microsoftonline.cn"},
	}
	for cloud, w := range want {
		e, ok := CloudEndpoints(cloud)
		if !ok || e.Login != w[0] || e.Graph != w[1] || e.Issuer != w[2] || e.Scope != w[1]+"/.default" {
			t.Errorf("CloudEndpoints(%q) = %+v, %v", cloud, e, ok)
		}
		for _, u := range []string{e.Login, e.Graph, e.Issuer} {
			if !strings.HasPrefix(u, "https://") || strings.HasSuffix(u, "/") {
				t.Errorf("%s: %q is not https without a final slash", cloud, u)
			}
		}
	}
	for _, cloud := range []string{"", "Global", "GLOBAL", "https://graph.microsoft.com", "germany", " global"} {
		if _, ok := CloudEndpoints(cloud); ok {
			t.Errorf("CloudEndpoints(%q) is accepted", cloud)
		}
	}
}

func TestIssuerOf(t *testing.T) {
	e, _ := CloudEndpoints("global")
	if got := e.IssuerOf(tenant); got != "https://login.microsoftonline.com/"+tenant+"/v2.0" {
		t.Errorf("IssuerOf = %q", got)
	}
	c, _ := CloudEndpoints("china")
	if got := c.IssuerOf(tenant); got != "https://login.partner.microsoftonline.cn/"+tenant+"/v2.0" {
		t.Errorf("china IssuerOf = %q", got)
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		status int
		header string
		try    int
		wait   time.Duration
		retry  bool
	}{
		{200, "", 1, 0, false}, {400, "10", 1, 0, false}, {401, "", 1, 0, false}, {403, "", 1, 0, false}, {404, "", 1, 0, false},
		{429, "", 6, 0, false}, {500, "", 6, 0, false}, {502, "", 7, 0, false}, {503, "1", 6, 0, false}, {504, "", 6, 0, false},
		{429, "10", 1, 10 * time.Second, true},
		{429, "0", 1, time.Second, true}, {429, "-3", 1, time.Second, true}, {429, "abc", 1, time.Second, true}, {429, "", 1, time.Second, true},
		{503, "", 3, 4 * time.Second, true}, {503, "", 5, 16 * time.Second, true}, {500, "", 2, 2 * time.Second, true},
		{429, "9999", 2, 300 * time.Second, true},
		{429, now.Add(10 * time.Minute).Format(http.TimeFormat), 1, 300 * time.Second, true},
		{429, now.Add(20 * time.Second).Format(http.TimeFormat), 1, 20 * time.Second, true},
		{429, now.Add(-time.Hour).Format(http.TimeFormat), 1, time.Second, true},
	}
	for _, c := range cases {
		wait, retry := RetryAfter(c.status, c.header, c.try, now)
		if wait != c.wait || retry != c.retry {
			t.Errorf("RetryAfter(%d, %q, %d) = %v, %v; want %v, %v", c.status, c.header, c.try, wait, retry, c.wait, c.retry)
		}
	}
}

// The tries of a sync and of what an administrator waits for: a network error
// (counted as a 503) is tried 6 times, then 2; a long Retry-After is followed
// by a sync and refused at once by Test and the search.
func TestRetryPolicies(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	s, i := time.Second, interactiveRetry
	cases := []struct {
		name   string
		policy retryPolicy
		status int
		header string
		try    int
		wait   time.Duration
		retry  bool
	}{
		{"sync, network error, try 1", syncRetry, 503, "", 1, 1 * s, true},
		{"sync, network error, try 5", syncRetry, 503, "", 5, 16 * s, true},
		{"sync, network error, try 6", syncRetry, 503, "", 6, 0, false},
		{"sync, 429 for 10 s", syncRetry, 429, "10", 1, 10 * s, true},
		{"sync, 429 for 5 min", syncRetry, 429, "9999", 1, 300 * s, true},
		{"sync, 429 date in 10 min", syncRetry, 429, now.Add(10 * time.Minute).Format(http.TimeFormat), 1, 300 * s, true},
		{"interactive, network error, try 1", i, 503, "", 1, 1 * s, true},
		{"interactive, network error, try 2", i, 503, "", 2, 0, false},
		{"interactive, 500, try 1", i, 500, "", 1, 1 * s, true},
		{"interactive, 429 for 3 s", i, 429, "3", 1, 3 * s, true},
		{"interactive, 429 for 5 s", i, 429, "5", 1, 5 * s, true},
		{"interactive, 429 for 6 s", i, 429, "6", 1, 0, false},
		{"interactive, 429 for 5 min", i, 429, "9999", 1, 0, false},
		{"interactive, 429 date in 20 s", i, 429, now.Add(20 * s).Format(http.TimeFormat), 1, 0, false},
		{"interactive, 429 date in 2 s", i, 429, now.Add(2 * s).Format(http.TimeFormat), 1, 2 * s, true},
		{"interactive, 429 without Retry-After", i, 429, "", 1, 1 * s, true},
		{"interactive, 429 second answer", i, 429, "1", 2, 0, false},
		{"interactive, 404", i, 404, "", 1, 0, false},
	}
	for _, c := range cases {
		wait, retry := retryAfterWith(c.policy, c.status, c.header, c.try, now)
		if wait != c.wait || retry != c.retry {
			t.Errorf("%s: got %v, %v; want %v, %v", c.name, wait, retry, c.wait, c.retry)
		}
	}
	// RetryAfter is the policy of the syncs, whatever the policy.
	for try := 1; try <= MaxTries; try++ {
		w1, r1 := RetryAfter(503, "", try, now)
		w2, r2 := retryAfterWith(syncRetry, 503, "", try, now)
		if w1 != w2 || r1 != r2 {
			t.Errorf("try %d: RetryAfter %v, %v; sync policy %v, %v", try, w1, r1, w2, r2)
		}
	}
}

func TestSecretExpiry(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct{ on, now, want string }{
		{"", "2027-01-01T00:00:00Z", ""},
		{"2027-03-01", "2027-01-01T00:00:00Z", ""},
		{"2027-03-01", "2027-01-30T00:00:01Z", "soon"},
		{"2027-03-01", "2027-01-30T00:00:00Z", "soon"},
		{"2027-03-01", "2027-01-29T23:59:59Z", ""},
		{"2027-03-01", "2027-02-28T23:59:59Z", "soon"},
		{"2027-03-01", "2027-03-01T00:00:00Z", "expired"},
		{"2027-03-01", "2027-03-01T00:30:00+01:00", "soon"},
		{"2027-02-30", "2027-03-05T00:00:00Z", ""},
	}
	for _, c := range cases {
		if got := SecretExpiry(at(c.now), c.on); got != c.want {
			t.Errorf("SecretExpiry(%s, %q) = %q; want %q", c.now, c.on, got, c.want)
		}
	}
}

func TestAdminGroupClosed(t *testing.T) {
	cases := []struct {
		g    GraphGroupInfo
		want bool
	}{
		{GraphGroupInfo{SecurityEnabled: ptr(true)}, true},
		{GraphGroupInfo{SecurityEnabled: ptr(true), Visibility: "Private"}, true},
		{GraphGroupInfo{SecurityEnabled: ptr(true), GroupTypes: []string{"DynamicMembership"}}, true},
		{GraphGroupInfo{SecurityEnabled: ptr(true), GroupTypes: []string{"Unified"}, Visibility: "Private"}, false},
		{GraphGroupInfo{SecurityEnabled: ptr(true), GroupTypes: []string{"unified"}, Visibility: "Public"}, false},
		{GraphGroupInfo{SecurityEnabled: ptr(true), Visibility: "public"}, false},
		{GraphGroupInfo{SecurityEnabled: ptr(false)}, false},
		{GraphGroupInfo{}, false},
	}
	for i, c := range cases {
		if got := AdminGroupClosed(c.g); got != c.want {
			t.Errorf("%d: AdminGroupClosed(%+v) = %v", i, c.g, got)
		}
	}
}

func TestToSnapshot(t *testing.T) {
	people := map[string]GraphUser{
		pAlex:    {ID: pAlex, UserPrincipalName: "Alex.Martin@contoso.com", DisplayName: "Alex Martin", Mail: "alex@contoso.com", UserType: "Member", AccountEnabled: ptr(true)},
		pSam:     {ID: pSam, UserPrincipalName: "sam@contoso.com", AccountEnabled: ptr(false)},
		pRobin:   {ID: pRobin, UserPrincipalName: "robin@contoso.com"},
		pGina:    {ID: pGina, UserPrincipalName: "gina_x#EXT#@contoso.com", Mail: "Gina@Example.com", UserType: "guest", AccountEnabled: ptr(true)},
		pOutside: {ID: pOutside, UserPrincipalName: "boss@contoso.com", AccountEnabled: ptr(true)},
		"nomail": {ID: "nomail", UserPrincipalName: "x#EXT#@contoso.com", UserType: "Guest", AccountEnabled: ptr(true)},
		"noat":   {ID: "noat", UserPrincipalName: "noat", AccountEnabled: ptr(true)},
	}
	groups := []GraphGroup{
		{ID: gStaff, DisplayName: "Staff", MemberIDs: []string{pAlex, pSam, pRobin, pGina, "nomail", "noat"}},
		{ID: gTeam, DisplayName: "Team", MemberIDs: []string{strings.ToUpper(pAlex), pRobin}},
		{ID: gPublic, DisplayName: "Public", MemberIDs: []string{pAlex}},
	}
	s := Settings{TenantID: strings.ToUpper(tenant), Groups: []string{gStaff, gTeam, gPublic, gMissing}, AdminGroup: gAdmins}
	snap, st, err := ToSnapshot(people, groups, []string{pAlex, pOutside}, s)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]addon.DirectoryUser{}
	for _, u := range snap.Users {
		if _, dup := byID[u.ExternalID]; dup {
			t.Errorf("%s twice", u.ExternalID)
		}
		byID[u.ExternalID] = u
	}
	if len(snap.Users) != 4 || st.People != 4 || st.GuestsSkipped != 2 || st.Groups != 3 || st.MissingGroups != 1 {
		t.Fatalf("users %d, stats %+v", len(snap.Users), st)
	}
	alex := byID[pAlex]
	if alex.Username != "alex.martin" || !alex.Admin || alex.Disabled || alex.Guest || alex.Origin != "Alex.Martin@contoso.com" ||
		alex.Email != "alex@contoso.com" || alex.DisplayName != "Alex Martin" || alex.SID != "" {
		t.Errorf("alex = %+v", alex)
	}
	if !byID[pSam].Disabled || !byID[pRobin].Disabled || byID[pSam].Admin {
		t.Errorf("sam %+v robin %+v", byID[pSam], byID[pRobin])
	}
	if _, ok := byID[pGina]; ok {
		t.Error("a guest is kept without IncludeGuests")
	}
	if _, ok := byID[pOutside]; ok {
		t.Error("an administrator outside the synced groups is in the snapshot")
	}
	if u := byID["noat"]; u.Username != "" {
		t.Errorf("a UPN without @ gives %q", u.Username)
	}
	if !snap.AdminGroupSet || snap.TenantID != tenant {
		t.Errorf("AdminGroupSet %v, TenantID %q", snap.AdminGroupSet, snap.TenantID)
	}
	if !reflect.DeepEqual(snap.Groups[1].Members, []string{pAlex, pRobin}) || snap.Groups[0].Name != "Staff" || snap.Groups[0].ExternalID != gStaff {
		t.Errorf("groups %+v", snap.Groups)
	}
	if slices.Contains(snap.Groups[0].Members, pGina) {
		t.Error("a skipped guest is a member")
	}

	s.IncludeGuests, s.AdminGroup = true, ""
	snap, st, err = ToSnapshot(people, groups, nil, s)
	if err != nil {
		t.Fatal(err)
	}
	byID = map[string]addon.DirectoryUser{}
	for _, u := range snap.Users {
		byID[u.ExternalID] = u
	}
	if g := byID[pGina]; !g.Guest || g.Username != "gina" || g.Origin != "Gina@Example.com" || st.GuestsSkipped != 0 {
		t.Errorf("gina = %+v", g)
	}
	if g, ok := byID["nomail"]; !ok || g.Username != "" || !g.Guest {
		t.Errorf("a guest without mail = %+v", g)
	}
	if snap.AdminGroupSet || byID[pAlex].Admin {
		t.Error("admins without an administrators group")
	}

	long := strings.Repeat("é", 200) + "@contoso.com"
	snap, _, _ = ToSnapshot(map[string]GraphUser{"l": {ID: "l", UserPrincipalName: long}}, []GraphGroup{{ID: "g", MemberIDs: []string{"l"}}}, nil, s)
	if o := snap.Users[0].Origin; len(o) > maxOrigin || !strings.HasPrefix(long, o) {
		t.Errorf("origin of %d bytes", len(o))
	}

	many := map[string]GraphUser{}
	ids := []string{}
	for i := range MaxPeople + 1 {
		id := fmt.Sprintf("p%d", i)
		many[id] = GraphUser{ID: id, UserPrincipalName: id + "@contoso.com"}
		ids = append(ids, id)
	}
	if _, _, err := ToSnapshot(many, []GraphGroup{{ID: "g", MemberIDs: ids}}, nil, s); !errors.Is(err, ErrTooManyPeople) {
		t.Errorf("50,001 people: %v", err)
	}
}

func TestSettingsValidate(t *testing.T) {
	ok := func(raw string) Settings {
		t.Helper()
		s, err := ParseSettings(json.RawMessage(raw))
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		return s
	}
	bad := func(raw, field, key string) {
		t.Helper()
		_, err := ParseSettings(json.RawMessage(raw))
		var fe *addon.FieldError
		for _, e := range unjoin(err) {
			if errors.As(e, &fe) && fe.Field == field && fe.Key == key {
				return
			}
		}
		t.Errorf("%s: %v; want %s %s", raw, err, field, key)
	}
	if s := ok(``); s.Cloud != "global" || s.IntervalMinutes != 60 || s.Configured() || s.Groups == nil {
		t.Errorf("defaults %+v", s)
	}
	s := ok(`{"cloud":"usgov","tenantId":"` + strings.ToUpper(tenant) + `","clientId":"` + clientID + `","secretExpiresOn":"2027-06-30",
		"groups":["` + strings.ToUpper(gStaff) + `"],"adminGroup":"` + strings.ToUpper(gAdmins) + `","includeGuests":true,"intervalMinutes":15}`)
	if s.TenantID != tenant || s.Groups[0] != gStaff || s.AdminGroup != gAdmins || !s.Configured() || s.Interval() != 15*time.Minute {
		t.Errorf("%+v", s)
	}
	for _, tn := range []string{"common", "organizations", "consumers", "contoso.onmicrosoft.com", "1111", tenant + "x"} {
		bad(`{"tenantId":"`+tn+`"}`, "tenantId", keyTenant)
	}
	bad(`{"cloud":"https://graph.microsoft.com"}`, "cloud", keyCloud)
	bad(`{"cloud":"test"}`, "cloud", keyCloud)
	bad(`{"clientId":"app"}`, "clientId", keyClient)
	bad(`{"secretExpiresOn":"2027-02-30"}`, "secretExpiresOn", keyExpiry)
	bad(`{"secretExpiresOn":"30/06/2027"}`, "secretExpiresOn", keyExpiry)
	bad(`{"groups":["x"]}`, "groups", keyGroups)
	bad(`{"groups":["`+gStaff+`","`+strings.ToUpper(gStaff)+`"]}`, "groups", keyGroups)
	bad(`{"groups":"x"}`, "groups", keyGroups)
	bad(`{"adminGroup":"admins"}`, "adminGroup", keyAdminGroup)
	bad(`{"intervalMinutes":14}`, "intervalMinutes", keyInterval)
	bad(`{"intervalMinutes":1441}`, "intervalMinutes", keyInterval)
	bad(`{"servers":[]}`, "servers", keyUnknown)
	bad(`[]`, "settings", keyUnknown)
	many := make([]string, MaxSettingsGroups+1)
	for i := range many {
		many[i] = fmt.Sprintf("33333333-0000-4000-8000-%012x", i)
	}
	raw, _ := json.Marshal(map[string]any{"groups": many})
	bad(string(raw), "groups", keyGroupsTooMany)
	raw, _ = json.Marshal(map[string]any{"groups": many[:MaxSettingsGroups]})
	if len(raw) > 48<<10 {
		t.Errorf("1,000 groups weigh %d bytes", len(raw))
	}
	ok(string(raw))
	norm := (&Addon{}).NormalizeSettings(json.RawMessage(`{}`))
	var keys map[string]any
	_ = json.Unmarshal(norm, &keys)
	if len(keys) != 8 {
		t.Errorf("normalized %s", norm)
	}
}

// TestSettingsKeys: the keys of the settings are the ones the web sends
// (testdata/settings-keys.json, the keys of EntraSettings in types.ts).
func TestSettingsKeys(t *testing.T) {
	b, err := os.ReadFile("testdata/settings-keys.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(defaultSettings())
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	var got []string
	for k := range m {
		got = append(got, k)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("keys %v; want %v", got, want)
	}
}
