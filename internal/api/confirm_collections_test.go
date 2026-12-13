package api

import (
	"net/http"
	"slices"
	"testing"
)

// The import that replaces one calendar's or one list's content (1.9.0,
// issue #119) asks a recent confirmation of anyone, as the import that
// replaced the whole component did: a merge and an export ask none.
func TestConfirmCollectionReplaceTable(t *testing.T) {
	for _, c := range []struct {
		method, id, path string
		want             bool
	}{
		{"POST", "calendar", "/calendars/12/import/replace", true},
		{"POST", "reminders", "/lists/7/import/replace", true},
		{"POST", "calendar", "/calendars/1/x/import/replace", true}, // an escaped slash in {cid}
		{"POST", "calendar", "/import/replace", true},
		{"POST", "reminders", "/import/replace", true},
		{"POST", "calendar", "/calendars/12/import/merge", false},
		{"GET", "calendar", "/calendars/12/export", false},
		{"GET", "reminders", "/lists/7/export", false},
		{"PUT", "calendar", "/calendars/12/import/replace", false},
		{"POST", "calendar", "/lists/7/import/replace", false},
		{"POST", "reminders", "/calendars/7/import/replace", false},
		{"POST", "notes", "/calendars/7/import/replace", false},
		{"POST", "calendar", "/calendars//import/replace", false},
		{"POST", "calendar", "/calendars/12/import/replace/", false},
		{"POST", "calendar", "/calendars", false},
	} {
		if got := addonNeedsConfirm(c.method, c.id, c.path); got != c.want {
			t.Errorf("addonNeedsConfirm(%s %s %s) = %v, want %v", c.method, c.id, c.path, got, c.want)
		}
	}
	for path, want := range map[string]bool{
		"/import/replace":             true,
		"/calendars/3/import/replace": true,
		"/lists/3/import/replace":     true,
		"/calendars/3/import/merge":   false,
		"/lists/3/import/merge":       false,
		"/password":                   false,
		"/secret":                     false,
	} {
		if got := addonConfirmsAnyone(path); got != want {
			t.Errorf("addonConfirmsAnyone(%s) = %v, want %v", path, got, want)
		}
	}
}

// Through the gate, for a person who is no administrator: without a recent
// confirmation the replace never reaches the component; once confirmed, it
// does.
func TestConfirmCollectionReplaceRoutes(t *testing.T) {
	for _, c := range []struct {
		name, path, seen string
		fake             func(*archiveAddons) *fakeCollections
	}{
		{"calendar", "/api/v1/addons/calendar/calendars/123/import/replace", "alex POST /calendars/123/import/replace",
			func(a *archiveAddons) *fakeCollections { return a.cal }},
		{"calendar escaped", "/api/v1/addons/calendar/calendars/123/import/%72eplace", "alex POST /calendars/123/import/replace",
			func(a *archiveAddons) *fakeCollections { return a.cal }},
		{"list", "/api/v1/addons/reminders/lists/88/import/replace", "alex POST /lists/88/import/replace",
			func(a *archiveAddons) *fakeCollections { return a.rem }},
	} {
		t.Run(c.name, func(t *testing.T) {
			addons := newArchiveAddons()
			addons.seedAlex()
			f := newFilesTest(t, func(o *Options) { o.Addons = addons })
			fake := c.fake(addons)
			f.staleBy()
			wantConfirmRequired(t, f.do(http.MethodPost, c.path, nil, withCookie(f.alexC)), confirmByPassword, false)
			if slices.Contains(fake.calls, c.seen) {
				t.Fatal("the component was reached without a confirmation")
			}
			// A merge goes on unconfirmed.
			merge := c.path[:len(c.path)-len("replace")] + "merge"
			if c.name == "calendar escaped" {
				merge = "/api/v1/addons/calendar/calendars/123/import/merge"
			}
			wantStatus(t, f.do(http.MethodPost, merge, nil, withCookie(f.alexC)), http.StatusOK)
			wantStatus(t, f.do(http.MethodPost, "/api/v1/auth/confirm", map[string]any{"password": userPassword},
				withCookie(f.alexC)), http.StatusNoContent)
			wantStatus(t, f.do(http.MethodPost, c.path, nil, withCookie(f.alexC)), http.StatusOK)
			if !slices.Contains(fake.calls, c.seen) {
				t.Errorf("the confirmed replace never reached the component: %q", fake.calls)
			}
		})
	}
}
