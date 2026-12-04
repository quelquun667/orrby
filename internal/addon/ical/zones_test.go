package ical

import (
	"strconv"
	"strings"
	"testing"
)

// TestZonesResolveOnce: a TZID is resolved once per file, known or not,
// and a hostile one costs no more than a few loads.
func TestZonesResolveOnce(t *testing.T) {
	var z Zones
	for range 1000 {
		if loc, ok := z.Resolve("/mozilla.org/20050126_1/Europe/Paris"); !ok || loc.String() != "Europe/Paris" {
			t.Fatalf("Resolve = %v %v", loc, ok)
		}
		if _, ok := z.Resolve(strings.Repeat("/", 64)); ok {
			t.Fatal("a TZID of slashes resolved")
		}
	}
	if z.loads != 2 {
		t.Errorf("%d resolutions for 2 TZIDs read 1000 times each", z.loads)
	}
	if loc, ok := z.Resolve("/citadel.org/20190914_1/America/Argentina/Buenos_Aires"); !ok ||
		loc.String() != "America/Argentina/Buenos_Aires" {
		t.Errorf("three parts after a prefix = %v %v", loc, ok)
	}
	if _, ok := z.Resolve(strings.Repeat("a", maxTZID+1)); ok {
		t.Error("an over-long TZID resolved")
	}
}

// TestZonesVTimezoneAfterDate: a VTIMEZONE read after a date of its TZID
// still names the zone of the dates after it.
func TestZonesVTimezoneAfterDate(t *testing.T) {
	var z Zones
	if _, ok := z.Resolve("Custom Zone"); ok {
		t.Fatal("unknown TZID resolved")
	}
	z.Add(&Component{Name: "VTIMEZONE", Props: []Prop{
		{Name: "TZID", Value: "Custom Zone"}, {Name: "X-LIC-LOCATION", Value: "Asia/Tokyo"}}})
	if loc, ok := z.Resolve("Custom Zone"); !ok || loc.String() != "Asia/Tokyo" {
		t.Errorf("after its VTIMEZONE = %v %v", loc, ok)
	}
}

// TestZonesBounded: past MaxZones TZIDs, a new one is not resolved; the
// ones seen still are.
func TestZonesBounded(t *testing.T) {
	var z Zones
	for i := range MaxZones - 1 {
		z.Resolve("Unknown " + strconv.Itoa(i))
	}
	if _, ok := z.Resolve("Europe/Paris"); !ok {
		t.Fatal("the last TZID under the bound")
	}
	loads := z.loads
	if _, ok := z.Resolve("Europe/Berlin"); ok || z.loads != loads {
		t.Errorf("past MaxZones: resolved %v, %d loads more", ok, z.loads-loads)
	}
	if _, ok := z.Resolve("Europe/Paris"); !ok {
		t.Error("a TZID seen is forgotten")
	}
}
