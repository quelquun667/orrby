package serverzone

import "time"

// SourceSetting is Boot.Source when the setting names the zone.
const SourceSetting = "setting"

// Stored is what the settings table holds at start.
type Stored struct {
	// Value is the key SettingKey; HasValue reports it is there.
	Value    string
	HasValue bool
}

// Boot is the server's zone a start puts in effect (AtStart).
type Boot struct {
	// Value is the setting in effect: the stored one, else FollowMachine.
	Value string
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
// table and the machine's zone m (ThisMachine): the stored value, else
// FollowMachine. A stored value Resolve refuses runs as FollowMachine and
// is reported in Refused: a start never fails on it. Pure.
func AtStart(s Stored, m Machine) Boot {
	b := Boot{Value: FollowMachine}
	if s.HasValue {
		b.Value = s.Value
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
