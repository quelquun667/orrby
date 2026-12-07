package api

import (
	"net/http/httptest"
	"testing"
)

// TestAddonRequestKeepsAuthorizationForTheDriveOnly: the drive's addon
// reads the API token of its Basic Authorization; the caldav addon, whose
// person the core signed in, gets no Authorization, nor does any other
// addon (#68). Depth reaches both.
func TestAddonRequestKeepsAuthorizationForTheDriveOnly(t *testing.T) {
	for p, want := range map[string]bool{
		"/api/v1/addons/webdav/a.txt":                       true,
		"/api/v1/addons/webdav":                             true,
		"/api/v1/addons/caldav/calendars/1/events/":         false,
		"/api/v1/addons/caldav":                             false,
		"/api/v1/addons/calendar/events":                    false,
		"/api/v1/addons/webdav/../caldav/calendars/1/x.ics": false,
	} {
		r := httptest.NewRequestWithContext(t.Context(), "PROPFIND", "/", nil)
		r.URL.Path = p
		r.Header.Set("Authorization", "Basic YWxleDp0b2tlbg==")
		r.Header.Set("Depth", "1")
		got := addonRequest(r)
		if has := got.Header.Get("Authorization") != ""; has != want {
			t.Errorf("%s: Authorization passed = %v, want %v", p, has, want)
		}
		if got.Header.Get("Depth") != "1" {
			t.Errorf("%s: Depth dropped", p)
		}
	}
}
