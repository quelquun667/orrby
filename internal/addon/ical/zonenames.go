package ical

import "slices"

// ZoneNames lists the IANA zones a server's time zone may be set to
// (internal/serverzone): a copy of canonicalZones, sorted, plus "UTC" when
// the list does not have it. The caller may change the copy.
func ZoneNames() []string {
	out := make([]string, 0, len(canonicalZones)+1)
	out = append(out, canonicalZones...)
	if i, found := slices.BinarySearch(out, "UTC"); !found {
		out = slices.Insert(out, i, "UTC")
	}
	return out
}
