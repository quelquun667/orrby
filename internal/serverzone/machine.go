package serverzone

import (
	"encoding/json"
	"io"
	"iter"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/addon/ical"
)

// The sources of the machine's zone (Machine.Source).
const (
	// SourceTZ: the variable TZ is set; Go reads only it (empty, or not a
	// zone, is UTC).
	SourceTZ = "tz"
	// SourceLink: /etc/localtime is a link into a zoneinfo directory that
	// names a zone of ical.ZoneNames (a binary on most systems).
	SourceLink = "link"
	// SourceLocaltime: /etc/localtime is a file (mounted in Docker), its
	// zone found by comparing it with the zones of ical.ZoneNames.
	SourceLocaltime = "localtime"
	// SourceNone: no TZ, and no /etc/localtime Go can read: UTC (Docker
	// without the mount).
	SourceNone = "none"
)

// Machine is the machine's zone, the one Go put in time.Local at start
// (TZ, else /etc/localtime, else UTC), with what the screens show of it.
type Machine struct {
	// Name is the zone's IANA name, a name of ical.ZoneNames; "" when not
	// known (several zones of the list match, or none).
	Name string
	// Label is Name when known, else the abbreviation and the offset at
	// the time asked ("CET (UTC+01:00)").
	Label string
	// Source is SourceTZ, SourceLink, SourceLocaltime or SourceNone.
	Source string
	// Candidates are, when Name is "" and several zones of the list have
	// the same changes of time from 1970 to 2037, those zones, sorted.
	Candidates []string
	// Loc is the zone itself. Nil only in a Machine made by hand: the
	// zone of Name is then used, else UTC.
	Loc *time.Location
}

// MarshalJSON is AdminSettings.timeZoneMachine of web/src/lib/api/types.ts:
// {"name": "Europe/Paris" or null, "label", "source", "candidates": [...]}.
func (m Machine) MarshalJSON() ([]byte, error) {
	var name *string
	if m.Name != "" {
		name = &m.Name
	}
	return json.Marshal(struct {
		Name       *string  `json:"name"`
		Label      string   `json:"label"`
		Source     string   `json:"source"`
		Candidates []string `json:"candidates"`
	}{name, m.Label, m.Source, append([]string{}, m.Candidates...)})
}

// At is m with its Label at now. Candidates is a copy.
func (m Machine) At(now time.Time) Machine {
	m.Candidates = slices.Clone(m.Candidates)
	if m.Name != "" {
		m.Label = m.Name
	} else {
		m.Label = offsetLabel(now.In(m.location()))
	}
	return m
}

// location is the machine's zone: Loc, else the zone of Name, else UTC.
func (m Machine) location() *time.Location {
	if m.Loc != nil {
		return m.Loc
	}
	if m.Name != "" {
		if loc, err := Resolve(m.Name, Machine{}); err == nil {
			return loc
		}
	}
	return time.UTC
}

// Sources is what the machine says of its zone, as Go reads it at start.
type Sources struct {
	// TZSet: the variable TZ is set, even to "".
	TZSet bool
	TZ    string
	// Link is the target of the file Go reads (/etc/localtime, or the path
	// TZ names) when it is a symbolic link, "" otherwise.
	Link string
	// File is the content of that file, nil when it is missing or cannot
	// be read.
	File []byte
}

// MachineOf is the machine's zone the sources give, its Label at now, the
// way Go chooses time.Local: TZ when it is set (empty, "UTC", or a name or
// a file Go cannot read, is UTC); else /etc/localtime: its link when it
// names a zone of the list, else the zone of the list with the same
// changes of time (Candidates when several have them); else UTC. Pure: it
// reads neither the disk nor the environment (only Go's zone database).
func MachineOf(src Sources, now time.Time) Machine {
	return detect(src).At(now)
}

func detect(src Sources) Machine {
	utc := func(source string) Machine { return Machine{Name: "UTC", Source: source, Loc: time.UTC} }
	if src.TZSet {
		tz := strings.TrimPrefix(src.TZ, ":")
		switch {
		case tz == "" || tz == "UTC" || tz == "Local":
			// Go: TZ="" is UTC; "Local" is no file of the database.
			return utc(SourceTZ)
		case strings.HasPrefix(tz, "/"):
			loc, ok := fromFile(src.File)
			if !ok {
				return utc(SourceTZ)
			}
			if name := zoneinfoName(tz); Accepted(name) {
				return Machine{Name: name, Source: SourceTZ, Loc: loc}
			}
			if name := zoneinfoName(src.Link); Accepted(name) {
				return Machine{Name: name, Source: SourceTZ, Loc: loc}
			}
			return compared(SourceTZ, loc)
		default:
			loc, err := time.LoadLocation(tz)
			if err != nil {
				return utc(SourceTZ) // Go falls back to UTC
			}
			if Accepted(tz) {
				return Machine{Name: tz, Source: SourceTZ, Loc: loc}
			}
			return compared(SourceTZ, loc)
		}
	}
	loc, ok := fromFile(src.File)
	if !ok {
		return utc(SourceNone)
	}
	if name := zoneinfoName(src.Link); Accepted(name) {
		return Machine{Name: name, Source: SourceLink, Loc: loc}
	}
	return compared(SourceLocaltime, loc)
}

// fromFile reads a TZif file as Go reads /etc/localtime.
func fromFile(b []byte) (*time.Location, bool) {
	if b == nil {
		return nil, false
	}
	loc, err := time.LoadLocationFromTZData("Local", b)
	return loc, err == nil
}

// compared names loc by the zones of the list with the same changes of
// time from 1970 to 2037: one gives its name, several are the candidates,
// none leaves the name unknown. A zone at UTC+0 all along is "UTC".
func compared(source string, loc *time.Location) Machine {
	m := Machine{Source: source, Loc: loc}
	if isUTC(loc) {
		m.Name = "UTC"
		return m
	}
	want := slices.Collect(changes(loc))
	var same []string
	for _, name := range ical.ZoneNames() {
		z, err := time.LoadLocation(name)
		if err != nil {
			continue
		}
		if sameChanges(want, z) {
			same = append(same, name)
		}
	}
	switch len(same) {
	case 0:
	case 1:
		m.Name = same[0]
	default:
		m.Candidates = sortedCopy(same)
	}
	return m
}

// The changes of time compared: from 1970-01-01 to 2038-01-01, UTC.
var (
	comparedFrom = time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	comparedTo   = time.Date(2038, 1, 1, 0, 0, 0, 0, time.UTC)
)

// maxChanges bounds the walk: some 140 changes for a zone with summer time.
const maxChanges = 1000

// change is a change of offset: from at (Unix seconds), the zone is offset
// seconds east of UTC. The first is the offset on comparedFrom.
type change struct {
	at     int64
	offset int
}

// changes are the changes of offset of loc from comparedFrom to
// comparedTo; a change of abbreviation alone is none.
func changes(loc *time.Location) iter.Seq[change] {
	return func(yield func(change) bool) {
		t := comparedFrom.In(loc)
		last := 0
		for i := 0; i < maxChanges; i++ {
			_, off := t.Zone()
			if i == 0 || off != last {
				if !yield(change{t.Unix(), off}) {
					return
				}
				last = off
			}
			_, end := t.ZoneBounds()
			if end.IsZero() || !end.After(t) || !end.Before(comparedTo) {
				return
			}
			t = end.In(loc)
		}
	}
}

// sameChanges reports whether loc's changes are want, stopping at the
// first that differs (most zones differ on 1970-01-01).
func sameChanges(want []change, loc *time.Location) bool {
	i := 0
	for c := range changes(loc) {
		if i >= len(want) || c != want[i] {
			return false
		}
		i++
	}
	return i == len(want)
}

// isUTC: loc is at UTC+0 from 1970 to 2037, without a change.
func isUTC(loc *time.Location) bool {
	n := 0
	for c := range changes(loc) {
		if n > 0 || c.offset != 0 {
			return false
		}
		n++
	}
	return n == 1
}

// maxZoneFile bounds the read of a zone file (Go's own bound is 10 MiB; a
// real one is a few KiB).
const maxZoneFile = 1 << 20

// readSources reads the sources of the machine's zone from the
// environment and the disk, as Go did at start.
func readSources() Sources {
	tz, set := os.LookupEnv("TZ")
	src := Sources{TZSet: set, TZ: tz}
	path := "/etc/localtime"
	if set {
		p := strings.TrimPrefix(tz, ":")
		if !strings.HasPrefix(p, "/") {
			return src // a name: Go reads its database, not a file
		}
		path = p
	}
	if target, err := os.Readlink(path); err == nil {
		src.Link = target
	}
	f, err := os.Open(path)
	if err != nil {
		return src
	}
	defer func() { _ = f.Close() }()
	if b, err := io.ReadAll(io.LimitReader(f, maxZoneFile)); err == nil {
		src.File = b
	}
	return src
}

// thisMachine is the machine's zone, read and compared once: the
// comparison loads every zone of the list.
var thisMachine = sync.OnceValue(func() Machine {
	return detect(readSources())
})

// ThisMachine is this machine's zone (MachineOf the environment and the
// disk), its Label at now. Read at the first call, then kept.
func ThisMachine(now time.Time) Machine {
	return thisMachine().At(now)
}

// TZ is the variable TZ, for ForExistingInstall.
func TZ() (tz string, set bool) {
	return os.LookupEnv("TZ")
}
