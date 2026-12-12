package addon

import "testing"

func TestSharesAllowed(t *testing.T) {
	m := func(id string, caps ...string) Manifest { return Manifest{ID: id, Capabilities: caps} }
	for _, id := range []string{"calendar", "reminders"} {
		if !SharesAllowed(id, m(id, CapShares)) {
			t.Errorf("%s with the capability is refused", id)
		}
		if SharesAllowed(id, m(id)) {
			t.Errorf("%s without the capability is allowed", id)
		}
		if SharesAllowed(id, m("notes", CapShares)) {
			t.Errorf("%s with the manifest of notes is allowed", id)
		}
	}
	for _, id := range []string{"notes", "caldav", "webdav", "calendarx"} {
		if SharesAllowed(id, m(id, CapShares)) {
			t.Errorf("%s is allowed", id)
		}
	}
}
