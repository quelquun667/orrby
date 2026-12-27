package ical

import (
	"slices"
	"testing"
)

func TestZoneNames(t *testing.T) {
	names := ZoneNames()
	for _, want := range []string{"Europe/Paris", "America/New_York", "UTC"} {
		if !slices.Contains(names, want) {
			t.Errorf("ZoneNames() has no %q", want)
		}
	}
	if !slices.IsSorted(names) {
		t.Error("ZoneNames() is not sorted")
	}
	if n := len(names); n != len(canonicalZones)+1 {
		t.Errorf("ZoneNames() has %d names, want the %d canonical zones and UTC", n, len(canonicalZones)+1)
	}
	// A copy: changing it leaves the next call as it was.
	names[0] = "Changed/Zone"
	if got := ZoneNames()[0]; got == "Changed/Zone" {
		t.Error("ZoneNames() shares its array with the caller")
	}
}
