package api

import (
	"encoding/json"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addonaccess"
	"github.com/quelquun667/orrby/internal/audit"
)

// accessRuleFields, without a database: each refusal of PUT and preview
// with its field, in the order of the contract.
func TestAccessRuleFields(t *testing.T) {
	t.Parallel()
	known := func(ids ...int64) func(int64) bool {
		return func(id int64) bool {
			for _, k := range ids {
				if k == id {
					return true
				}
			}
			return false
		}
	}
	many := make([]int64, addonaccess.MaxEntries+1)
	for i := range many {
		many[i] = int64(i + 1)
	}
	for _, c := range []struct {
		name string
		r    addonaccess.Rule
		want map[string]string
	}{
		{"everyone", addonaccess.Rule{Everyone: true}, nil},
		{"nobody", addonaccess.Rule{}, nil},
		{"known entries", addonaccess.Rule{Users: []int64{1}, Groups: []int64{7}}, nil},
		{"everyone with an account", addonaccess.Rule{Everyone: true, Users: []int64{1}}, map[string]string{"everyone": "with_entries"}},
		{"everyone with a group", addonaccess.Rule{Everyone: true, Groups: []int64{99}}, map[string]string{"everyone": "with_entries"}},
		{"201 entries", addonaccess.Rule{Users: many[:100], Groups: many[100:]}, map[string]string{"entries": "too_many"}},
		{"200 entries after duplicates", addonaccess.Normalize(addonaccess.Rule{Users: append(many[:200:200], many[:200]...)}),
			map[string]string{"users": "unknown"}},
		{"an unknown account", addonaccess.Rule{Users: []int64{1, 5}}, map[string]string{"users": "unknown"}},
		{"an id 0", addonaccess.Rule{Users: []int64{0}}, map[string]string{"users": "unknown"}},
		{"a negative group", addonaccess.Rule{Groups: []int64{-7}}, map[string]string{"groups": "unknown"}},
		{"both unknown", addonaccess.Rule{Users: []int64{5}, Groups: []int64{8}}, map[string]string{"users": "unknown", "groups": "unknown"}},
	} {
		if got := accessRuleFields(c.r, known(1), known(7)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	// Without the directory (before the transaction), only the ids <= 0.
	if got := accessRuleFields(addonaccess.Rule{Users: []int64{5}, Groups: []int64{8}}, nil, nil); got != nil {
		t.Errorf("unknown ids without the directory: %v", got)
	}
	if got := accessRuleFields(addonaccess.Rule{Groups: []int64{0}}, nil, nil); !reflect.DeepEqual(got, map[string]string{"groups": "unknown"}) {
		t.Errorf("group 0 without the directory: %v", got)
	}
}

// previewAccessRule reads everyone once, user and group any number of
// times, sorted and without duplicates, and nothing else.
func TestPreviewAccessRule(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		query string
		want  addonaccess.Rule
	}{
		{"everyone=true", addonaccess.Rule{Everyone: true, Users: []int64{}, Groups: []int64{}}},
		{"everyone=false", addonaccess.Rule{Users: []int64{}, Groups: []int64{}}},
		{"everyone=false&user=5&group=2&user=3&user=5", addonaccess.Rule{Users: []int64{3, 5}, Groups: []int64{2}}},
		{"user=-1&everyone=false", addonaccess.Rule{Users: []int64{-1}, Groups: []int64{}}},
	} {
		q, _ := url.ParseQuery(c.query)
		got, err := previewAccessRule(q)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, %v; want %+v", c.query, got, err, c.want)
		}
	}
	for _, query := range []string{"", "user=1", "everyone=", "everyone=yes", "everyone=1", "everyone=TRUE",
		"everyone=true&everyone=true", "everyone=false&user=x", "everyone=false&group=", "everyone=false&user=99999999999999999999",
		"everyone=false&users=1", "everyone=false&q=a"} {
		q, _ := url.ParseQuery(query)
		if got, err := previewAccessRule(q); err == nil {
			t.Errorf("%q: %+v, want an error", query, got)
		}
	}
}

// The lines of addon.access have the exact details of the contract, named
// as aclChanges names a principal, and the journal takes each of them.
func TestAddonAccessDetails(t *testing.T) {
	t.Parallel()
	pn := principalNames{users: map[int64]string{3: "sam", 5: "lee"}, groups: map[int64]string{7: "Compta", 8: strings.Repeat("é", 300)}}
	changes := addonaccess.Changes(
		addonaccess.Rule{Users: []int64{3}, Groups: []int64{8}},
		addonaccess.Rule{Everyone: true},
	)
	changes = append(changes, addonaccess.Changes(addonaccess.Rule{Everyone: true}, addonaccess.Rule{Users: []int64{5}, Groups: []int64{7}})...)
	evs := addonAccessEvents("notes", changes, pn)
	var got []string
	for _, ev := range evs {
		if ev.Action != audit.AddonAccess || ev.Target != (audit.Target{Kind: audit.TargetAddon, ID: "notes", Label: "notes"}) {
			t.Fatalf("line %+v", ev)
		}
		ev.At = time.Unix(1, 0)
		if err := audit.Check(ev); err != nil {
			t.Errorf("the journal refuses %v: %v", ev.Details, err)
		}
		raw, err := json.Marshal(ev.Details)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, string(raw))
	}
	long := strings.Repeat("é", audit.MaxDetailString)
	want := []string{
		`{"kind":"everyone","new":true,"old":false}`,
		`{"group":"` + long + `","kind":"group","new":null,"old":"allowed"}`,
		`{"kind":"user","member":"sam","new":null,"old":"allowed"}`,
		`{"kind":"everyone","new":false,"old":true}`,
		`{"group":"Compta","kind":"group","new":"allowed","old":null}`,
		`{"kind":"user","member":"lee","new":"allowed","old":null}`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("details:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if evs := addonAccessEvents("notes", nil, pn); len(evs) != 0 {
		t.Errorf("no change: %d lines", len(evs))
	}
}

// adminAddonOf tells the audience from the manifest; the access is filled
// later, for the components that serve people only.
func TestAdminAddonOfAudience(t *testing.T) {
	t.Parallel()
	if got := adminAddonOf(AddonInfo{ID: "notes"}, false); got.Audience != "people" || got.Access != nil {
		t.Errorf("notes: %q %v", got.Audience, got.Access)
	}
	if got := adminAddonOf(AddonInfo{ID: "ldap", ForServer: true}, false); got.Audience != "server" || got.Access != nil {
		t.Errorf("ldap: %q %v", got.Audience, got.Access)
	}
	raw, err := json.Marshal(adminAddonOf(AddonInfo{ID: "ldap", ForServer: true}, false))
	if err != nil || !strings.Contains(string(raw), `"audience":"server","access":null`) {
		t.Errorf("ldap as JSON: %s, %v", raw, err)
	}
}
