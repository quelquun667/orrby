package addon

import (
	"errors"
	"strings"
	"testing"
)

func calsyncManifest(id string, caps ...string) Manifest {
	return Manifest{ID: id, NameKey: "addon_" + id + "_name", DescriptionKey: "addon_" + id + "_description",
		Version: "0.1.0", Capabilities: caps}
}

// Only caldav, declaring the capability, gets the sync sources; a manifest
// that names another id is refused too.
func TestCalendarSyncAllowed(t *testing.T) {
	if !CalendarSyncAllowed("caldav", calsyncManifest("caldav", CapCalendarSync)) {
		t.Error("caldav with the capability is refused")
	}
	if CalendarSyncAllowed("caldav", calsyncManifest("caldav")) {
		t.Error("caldav without the capability is allowed")
	}
	for _, id := range []string{"calendar", "reminders", "webdav", "caldavx"} {
		if CalendarSyncAllowed(id, calsyncManifest(id, CapCalendarSync)) {
			t.Errorf("%s is allowed", id)
		}
	}
	if CalendarSyncAllowed("caldav", calsyncManifest("webdav", CapCalendarSync)) {
		t.Error("a manifest of another id is allowed")
	}
}

// Validate grants the capability to caldav only.
func TestValidateCalendarSyncCapability(t *testing.T) {
	if err := Validate(calsyncManifest("caldav", CapCalendarSync), nil); err != nil {
		t.Fatalf("caldav: %v", err)
	}
	for _, id := range []string{"calendar", "webdav", "ldap"} {
		err := Validate(calsyncManifest(id, CapCalendarSync), nil)
		if err == nil || !strings.Contains(err.Error(), `capability "calendar_sync" is not granted`) {
			t.Errorf("%s: %v", id, err)
		}
	}
}

// RequiresAny names other valid ids, once each, none also in Requires.
func TestValidateRequiresAny(t *testing.T) {
	ok := calsyncManifest("caldav", CapCalendarSync)
	ok.RequiresAny = []string{"calendar", "reminders"}
	ok.Requires = []string{"notes"}
	if err := Validate(ok, nil); err != nil {
		t.Fatalf("a well-formed RequiresAny: %v", err)
	}
	cases := map[string]struct {
		requires, any []string
		want          string
	}{
		"itself":  {nil, []string{"calendar", "caldav"}, `requires itself`},
		"twice":   {nil, []string{"calendar", "calendar"}, `listed twice`},
		"bad id":  {nil, []string{"Calendar"}, `not a valid id`},
		"in both": {[]string{"calendar"}, []string{"calendar", "reminders"}, `in both Requires and RequiresAny`},
	}
	for name, c := range cases {
		m := calsyncManifest("caldav", CapCalendarSync)
		m.Requires, m.RequiresAny = c.requires, c.any
		err := Validate(m, nil)
		if !errors.Is(err, ErrInvalidManifest) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
}

// A SyncError says its code and status, and is found by errors.As.
func TestSyncErrorMessage(t *testing.T) {
	var err error = &SyncError{Status: 403, Code: "caldav_uid_conflict",
		Element: "{urn:ietf:params:xml:ns:caldav}no-uid-conflict", Href: "other.ics"}
	if got := err.Error(); got != "addon: calendar object refused: caldav_uid_conflict (403)" {
		t.Errorf("Error() = %q", got)
	}
	var se *SyncError
	if !errors.As(errors.Join(errors.New("put"), err), &se) || se.Href != "other.ics" {
		t.Errorf("errors.As = %+v", se)
	}
}
