// Package serverzone is the server's time zone (#168): the zone the logs,
// the automatic backup and the dates the server writes follow. Calendar and
// Reminders never read it: they keep the browser's zone.
//
// Priority: Orrby's setting > TZ > /etc/localtime > UTC. The setting is the
// key server_time_zone (SettingKey) of the settings table, without a
// migration: "machine" (FollowMachine) follows the machine, that is TZ, else
// /etc/localtime, else UTC (Machine, what Go put in time.Local at start);
// any other value is a name of ical.ZoneNames (Resolve). A new installation
// writes "machine"; one installed before writes, at its first start with
// this key, the zone it ran in then (ForExistingInstall), so a server keeps
// the time it had, UTC in Docker, even when the Compose file mounts
// /etc/localtime later, until an administrator picks another zone in Orrby
// (owner's decision, 2026-12-27).
//
// The zone in effect is a pointer read without a lock (Current) and changed
// by Set, without a restart. Never write time.Local, here or anywhere:
// time.Now and every Format read it from all goroutines, so a write while
// they run is a data race. What must follow the server's zone reads Current.
package serverzone

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quelquun667/orrby/internal/addon/ical"
	"github.com/quelquun667/orrby/internal/addon/recur"
)

const (
	// SettingKey is the key of the settings table that keeps the
	// server's zone: FollowMachine or a name of ical.ZoneNames.
	SettingKey = "server_time_zone"
	// ChosenKey is the key of the settings table that says an administrator
	// has chosen the zone in Orrby, even by keeping the one in effect ("1"):
	// the notice of a server at another time than the browser then goes away.
	// Only a successful PATCH of timeZone writes it; neither a start, nor the
	// setup, nor the safety net does.
	ChosenKey = "server_time_zone_chosen"
	// FollowMachine is the value that follows the machine's zone.
	FollowMachine = "machine"
)

// ErrUnknownZone: the value is neither FollowMachine nor a name of
// ical.ZoneNames.
var ErrUnknownZone = errors.New("not a time zone Orrby accepts")

var current atomic.Pointer[time.Location]

// Current is the server's zone in effect: the one Set last gave, else
// time.Local. Never nil. A single atomic load: the log handler calls it on
// every line.
func Current() *time.Location {
	if loc := current.Load(); loc != nil {
		return loc
	}
	return time.Local
}

// Set makes loc the server's zone from now on, for every goroutine; nil
// goes back to time.Local. A *time.Location never changes once made, so it
// is shared without a lock.
func Set(loc *time.Location) {
	current.Store(loc)
}

// accepted is the set of ical.ZoneNames, made at the first call.
var accepted = sync.OnceValue(func() map[string]bool {
	names := Names()
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out
})

// fixedOffset is Etc/GMT+12, Etc/GMT-14...: POSIX names whose sign is the
// reverse of the offset they give (Etc/GMT+12 is UTC-12), so a list shows
// them wrong way round to anyone. The Calendar keeps them (ical.ZoneNames);
// the server's zone does not take them (owner's decision, 2026-12-28).
var fixedOffset = regexp.MustCompile(`^Etc/GMT[+-][0-9]+$`)

// Names is the zones the server's zone may be, sorted: ical.ZoneNames
// without the Etc/GMT+N and Etc/GMT-N names. "UTC" stays. FollowMachine is
// not one.
func Names() []string {
	var out []string
	for _, n := range ical.ZoneNames() {
		if !fixedOffset.MatchString(n) {
			out = append(out, n)
		}
	}
	return out
}

// Accepted reports whether name is a zone the setting may hold (a name of
// Names). FollowMachine is not one.
func Accepted(name string) bool {
	return accepted()[name]
}

// Resolve is the zone a value of the setting gives: FollowMachine gives
// the machine's zone m; a name of ical.ZoneNames gives that zone; anything
// else, "", "Local" and a path included, is ErrUnknownZone. Pure.
func Resolve(value string, m Machine) (*time.Location, error) {
	if value == FollowMachine {
		return m.location(), nil
	}
	if !Accepted(value) {
		return nil, fmt.Errorf("%w: %q", ErrUnknownZone, value)
	}
	loc, ok := recur.LoadZone(value)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownZone, value)
	}
	return loc, nil
}

// ForExistingInstall is the value to write at the first start of a server
// installed before the setting existed, so that it keeps the time it had
// (owner's decision, 2026-12-27). When TZ is set, the zone is the one Go
// loaded, as m tells it, never the text of TZ (a path into a zoneinfo
// directory the image does not have ran in UTC): its name when m knows one
// ("UTC" for a file Go could not read, the canonical name for an old one:
// US/Eastern is America/New_York), else FollowMachine (several zones fit,
// or none). When TZ is not set: "UTC" when the machine's zone is UTC all
// year (Docker without a mount), else FollowMachine (a binary on a system
// with its own zone). A new installation writes FollowMachine. tz is not
// read: m carries what Go loaded from it. Pure.
func ForExistingInstall(tzSet bool, _ string, m Machine) string {
	if tzSet {
		if m.Name != "" {
			return m.Name
		}
		return FollowMachine
	}
	if isUTC(m.location()) {
		return "UTC"
	}
	return FollowMachine
}

// tzName is the zone name a value of TZ gives, as Go reads it: the leading
// ":" dropped, and for a path, what follows "zoneinfo/".
func tzName(tz string) string {
	tz = strings.TrimPrefix(tz, ":")
	if strings.HasPrefix(tz, "/") {
		return zoneinfoName(tz)
	}
	return tz
}

// zoneinfoName is the zone a path into a zoneinfo directory names
// ("/usr/share/zoneinfo/Europe/Paris" is "Europe/Paris"), "" otherwise.
func zoneinfoName(path string) string {
	if _, rest, ok := strings.Cut(path, "zoneinfo/"); ok {
		return rest
	}
	return ""
}

// LabelOf is a zone as the screens show it when it has no IANA name, from
// the zone's name (a *time.Location's String()) and the time now in that
// zone: the IANA name when it is one ("Europe/Paris", "UTC", or the name
// after "zoneinfo/" of a path), else, for the system's own zone that Go only
// calls "Local", its abbreviation now and its offset ("CET (UTC+01:00)").
// Pure.
func LabelOf(name string, now time.Time) string {
	// TZ=/usr/share/zoneinfo/Europe/Paris names the file.
	if rest := zoneinfoName(name); rest != "" {
		return rest
	}
	if name != "Local" && name != "" {
		return name
	}
	return offsetLabel(now)
}

// offsetLabel is "CET (UTC+01:00)": the abbreviation and the offset of now.
func offsetLabel(now time.Time) string {
	abbr, offset := now.Zone()
	sign := '+'
	if offset < 0 {
		sign, offset = '-', -offset
	}
	return fmt.Sprintf("%s (UTC%c%02d:%02d)", abbr, sign, offset/3600, offset%3600/60)
}

// sortedCopy returns a sorted copy of names, never nil.
func sortedCopy(names []string) []string {
	out := append([]string{}, names...)
	slices.Sort(out)
	return out
}
