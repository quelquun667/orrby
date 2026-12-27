package serverzone

import (
	"strings"
	"time"
)

// MachineKey is the key of the settings table that keeps the machine's zone
// as the last start saw it (Machine.Signature), to tell a start that finds
// another one. No admin writes it.
const MachineKey = "server_time_zone_machine"

// SourceSetting is Boot.Source when the setting names the zone.
const SourceSetting = "setting"

// Stored is what the settings table holds at start.
type Stored struct {
	// Value is the key SettingKey; HasValue reports it is there.
	Value    string
	HasValue bool
	// Installed: setup is done (the key setup_done). A key missing on an
	// installed server is noted once, by ForExistingInstall.
	Installed bool
	// TZSet, TZ: the variable TZ (TZ()), for ForExistingInstall.
	TZSet bool
	TZ    string
}

// Boot is the server's zone a start puts in effect (AtStart).
type Boot struct {
	// Value is the setting in effect: the stored one; else, on an
	// installed server, the one ForExistingInstall gives; else
	// FollowMachine.
	Value string
	// Noted: the key was missing on an installed server, so Value is to
	// be written now, once (a server installed before the setting).
	Noted bool
	// Refused is a stored value this version does not accept (a name
	// removed from a later list), run as FollowMachine; "" otherwise.
	Refused string
	// Loc is the zone in effect, for Set.
	Loc *time.Location
	// Label is the zone as the logs show it: its name, else the
	// machine's Label.
	Label string
	// Source is SourceSetting for a name, else the machine's Source.
	Source string
}

// AtStart is the server's zone a start puts in effect, from the settings
// table and the machine's zone m (ThisMachine): the stored value; else, on
// an installed server, ForExistingInstall, to be noted (Noted), so that it
// keeps the time it had even when TZ or the machine's zone change later;
// else FollowMachine, noted by nothing (the setup writes it). A stored
// value Resolve refuses runs as FollowMachine and is reported in Refused: a
// start never fails on it. Pure.
func AtStart(s Stored, m Machine) Boot {
	b := Boot{Value: FollowMachine}
	switch {
	case s.HasValue:
		b.Value = s.Value
	case s.Installed:
		b.Value, b.Noted = ForExistingInstall(s.TZSet, s.TZ, m), true
	}
	loc, err := Resolve(b.Value, m)
	if err != nil {
		b.Refused, b.Value = b.Value, FollowMachine
		loc = m.location()
	}
	b.Loc = loc
	if b.Value == FollowMachine {
		b.Label, b.Source = m.Label, m.Source
	} else {
		b.Label, b.Source = b.Value, SourceSetting
	}
	return b
}

// Signature is a text that is the same for the same zone of the machine and
// does not change at a change of time: its name, else its candidates, else
// its offsets in January and in July 2026.
func (m Machine) Signature() string {
	switch {
	case m.Name != "":
		return m.Name
	case len(m.Candidates) > 0:
		return strings.Join(m.Candidates, ", ")
	}
	loc := m.location()
	off := func(month time.Month) string {
		return time.Date(2026, month, 15, 12, 0, 0, 0, time.UTC).In(loc).Format("-07:00")
	}
	return "UTC" + off(time.January) + "/UTC" + off(time.July)
}
