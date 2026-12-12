package api

import (
	"net/http"
	"slices"
	"testing"
)

// One calendar's or one list's export (1.9.0, issue #119) is an export:
// off with the personal exports, as the whole component's is.
func TestAddonExportPathCollections(t *testing.T) {
	for path, want := range map[string]bool{
		"/export":               true,
		"/export/":              true,
		"/calendars/12/export":  true,
		"/calendars/12/export/": true,
		"/lists/7/export":       true,
		"/calendars/1/x/export": true, // an escaped slash in {cid}
		"/calendars//export":    false,
		"/calendars/12":         false,
		"/calendars/12/events":  false,
		"/lists/7/import/merge": false,
		"/notes/7/export":       false,
		"/exports":              false,
	} {
		if got := addonExportPath(path); got != want {
			t.Errorf("addonExportPath(%s) = %v, want %v", path, got, want)
		}
	}
}

func TestExportDisabledCollectionRoutes(t *testing.T) {
	addons := newArchiveAddons()
	addons.seedAlex()
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	routes := []struct {
		path, seen string
		fake       *fakeCollections
	}{
		{"/api/v1/addons/calendar/calendars/123/export", "alex GET /calendars/123/export", addons.cal},
		{"/api/v1/addons/reminders/lists/88/export", "alex GET /lists/88/export", addons.rem},
	}
	// Exports on: the component answers.
	for _, c := range routes {
		wantStatus(t, f.do(http.MethodGet, c.path, nil, withCookie(f.alexC)), http.StatusOK)
	}
	// Exports off: refused before the component, for every export route.
	f.exec(`UPDATE settings SET value = 'team' WHERE key = 'audience'`)
	wantError(t, f.do(http.MethodGet, "/api/v1/addons/calendar/export", nil, withCookie(f.alexC)),
		http.StatusForbidden, "export_disabled")
	for _, c := range routes {
		c.fake.calls = nil
		wantError(t, f.do(http.MethodGet, c.path, nil, withCookie(f.alexC)), http.StatusForbidden, "export_disabled")
		wantError(t, f.do(http.MethodGet, c.path+"/", nil, withCookie(f.alexC)), http.StatusForbidden, "export_disabled")
		if slices.Contains(c.fake.calls, c.seen) {
			t.Errorf("%s reached the component with the exports off", c.path)
		}
	}
	// An import is no export: it goes on.
	wantStatus(t, f.do(http.MethodPost, "/api/v1/addons/calendar/calendars/123/import/merge", nil, withCookie(f.alexC)),
		http.StatusOK)
}
