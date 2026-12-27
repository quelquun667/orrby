package serverzone

import "time"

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
