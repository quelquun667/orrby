package serverzone

import (
	_ "embed"
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// Zone files as a Debian host has them (tzdata 2026f), the bytes a
// Compose file mounts on /etc/localtime.
var (
	//go:embed testdata/Europe_Paris
	parisFile []byte
	//go:embed testdata/America_New_York
	newYorkFile []byte
	//go:embed testdata/Africa_Nairobi
	nairobiFile []byte
	//go:embed testdata/Etc_UTC
	utcFile []byte
)

func TestMachineOf(t *testing.T) {
	winter := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	const parisLink = "/usr/share/zoneinfo/Europe/Paris"
	for _, c := range []struct {
		name   string
		src    Sources
		want   string // Name
		source string
		label  string
	}{
		// Nothing: UTC (Docker without the mount).
		{"nothing", Sources{}, "UTC", SourceNone, "UTC"},
		{"link without a file", Sources{Link: parisLink}, "UTC", SourceNone, "UTC"},
		{"not a zone file", Sources{File: []byte("Europe/Paris\n")}, "UTC", SourceNone, "UTC"},
		// TZ set wins over the file, as in Go, even when it is empty
		// (UTC) or not a zone (Go falls back to UTC).
		{"TZ empty", Sources{TZSet: true, Link: parisLink, File: parisFile}, "UTC", SourceTZ, "UTC"},
		{"TZ colon", Sources{TZSet: true, TZ: ":", File: parisFile}, "UTC", SourceTZ, "UTC"},
		{"TZ invalid", Sources{TZSet: true, TZ: "Foo/Bar", Link: parisLink, File: parisFile}, "UTC", SourceTZ, "UTC"},
		{"TZ Local", Sources{TZSet: true, TZ: "Local", File: parisFile}, "UTC", SourceTZ, "UTC"},
		{"TZ before the link", Sources{TZSet: true, TZ: "America/New_York", Link: parisLink, File: parisFile},
			"America/New_York", SourceTZ, "America/New_York"},
		{"TZ with a colon", Sources{TZSet: true, TZ: ":Europe/Paris"}, "Europe/Paris", SourceTZ, "Europe/Paris"},
		{"TZ a path", Sources{TZSet: true, TZ: "/usr/share/zoneinfo/America/New_York", File: newYorkFile},
			"America/New_York", SourceTZ, "America/New_York"},
		{"TZ a path Go cannot read", Sources{TZSet: true, TZ: "/nowhere/zone"}, "UTC", SourceTZ, "UTC"},
		// A name Go loads but the list has not: compared.
		{"TZ old name", Sources{TZSet: true, TZ: "US/Eastern"}, "America/New_York", SourceTZ, "America/New_York"},
		// The link of a binary's system.
		{"link", Sources{Link: parisLink, File: parisFile}, "Europe/Paris", SourceLink, "Europe/Paris"},
		{"relative link", Sources{Link: "../usr/share/zoneinfo/Europe/Paris", File: parisFile}, "Europe/Paris", SourceLink, "Europe/Paris"},
		// A link to a name not in the list: the file is compared.
		{"link to an old name", Sources{Link: "/usr/share/zoneinfo/US/Eastern", File: newYorkFile},
			"America/New_York", SourceLocaltime, "America/New_York"},
		// A mounted file (no link), the same as one zone of the list.
		{"file of one zone", Sources{File: newYorkFile}, "America/New_York", SourceLocaltime, "America/New_York"},
		{"file at UTC", Sources{File: utcFile}, "UTC", SourceLocaltime, "UTC"},
		// Several zones of the list are at UTC+3 since before 1970.
		{"file of several zones", Sources{File: nairobiFile}, "", SourceLocaltime, "EAT (UTC+03:00)"},
	} {
		m := MachineOf(c.src, winter)
		if m.Name != c.want || m.Source != c.source || m.Label != c.label {
			t.Errorf("%s: MachineOf = name %q source %q label %q, want %q %q %q",
				c.name, m.Name, m.Source, m.Label, c.want, c.source, c.label)
		}
		if m.Loc == nil {
			t.Errorf("%s: no zone", c.name)
		}
		if c.want != "" && len(m.Candidates) > 0 {
			t.Errorf("%s: candidates %v with a name", c.name, m.Candidates)
		}
	}
}

// TestMachineCandidates: a file several zones of the list match gives
// them all, sorted, and no name; the zone itself is the file's.
func TestMachineCandidates(t *testing.T) {
	m := MachineOf(Sources{File: nairobiFile}, time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC))
	if m.Name != "" || len(m.Candidates) < 2 {
		t.Fatalf("MachineOf(Nairobi's file) = %q, candidates %v; want no name and several", m.Name, m.Candidates)
	}
	for _, want := range []string{"Africa/Nairobi", "Africa/Addis_Ababa"} {
		if !slices.Contains(m.Candidates, want) {
			t.Errorf("candidates %v have no %s", m.Candidates, want)
		}
	}
	if !slices.IsSorted(m.Candidates) {
		t.Errorf("candidates %v not sorted", m.Candidates)
	}
	for _, not := range []string{"Europe/Moscow", "Asia/Dubai", "UTC"} {
		if slices.Contains(m.Candidates, not) {
			t.Errorf("candidates %v have %s", m.Candidates, not)
		}
	}
	if _, off := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).In(m.Loc).Zone(); off != 3*3600 {
		t.Errorf("the zone's offset = %d", off)
	}
	// Paris's file, mounted in Docker on a host at Paris time: Monaco has
	// the same changes from 1970 to 2037, so the name stays unknown.
	p := MachineOf(Sources{File: parisFile}, time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC))
	if p.Name != "" || !slices.Equal(p.Candidates, []string{"Europe/Monaco", "Europe/Paris"}) || p.Label != "CET (UTC+01:00)" {
		t.Errorf("MachineOf(Paris's file) = name %q candidates %v label %q; want none, [Europe/Monaco Europe/Paris], CET (UTC+01:00)",
			p.Name, p.Candidates, p.Label)
	}
}

// TestChanges: the changes compared run from 1970-01-01 to the end of
// 2037, in UTC.
func TestChanges(t *testing.T) {
	got := slices.Collect(changes(load(t, "Europe/Paris")))
	if len(got) == 0 || got[0] != (change{0, 3600}) {
		t.Fatalf("first change = %v, want {0 3600} (1970-01-01, UTC+1)", got[:min(1, len(got))])
	}
	// France's first summer time: 1976-03-28 01:00 CET, 00:00 UTC.
	if !slices.Contains(got, change{196819200, 7200}) {
		t.Errorf("no change on 1976-03-28 00:00 UTC")
	}
	// The last before 2038: 2037-10-25 01:00 UTC back to UTC+1.
	if last := got[len(got)-1]; last != (change{2140045200, 3600}) {
		t.Errorf("last change = %v, want {2140045200 3600} (2037-10-25 01:00 UTC)", last)
	}
	if n := len(got); n != 1+2*(2037-1976+1) {
		t.Errorf("%d changes, want %d", n, 1+2*(2037-1976+1))
	}
	if !isUTC(time.UTC) || isUTC(load(t, "Europe/London")) || isUTC(load(t, "Asia/Tokyo")) {
		t.Error("isUTC is wrong")
	}
	// UTC+0 all along since 1970, under another name.
	if !isUTC(load(t, "Africa/Abidjan")) {
		t.Error("isUTC(Africa/Abidjan) = false")
	}
}

func TestMachineJSON(t *testing.T) {
	for _, c := range []struct {
		m    Machine
		want string
	}{
		{Machine{Name: "Europe/Paris", Label: "Europe/Paris", Source: SourceLocaltime},
			`{"name":"Europe/Paris","label":"Europe/Paris","source":"localtime","candidates":[]}`},
		{Machine{Label: "CET (UTC+01:00)", Source: SourceLocaltime, Candidates: []string{"Europe/Monaco", "Europe/Paris"}},
			`{"name":null,"label":"CET (UTC+01:00)","source":"localtime","candidates":["Europe/Monaco","Europe/Paris"]}`},
	} {
		b, err := json.Marshal(c.m)
		if err != nil || string(b) != c.want {
			t.Errorf("json = %s, %v; want %s", b, err, c.want)
		}
	}
}

// TestThisMachine: the zone read from this machine is the one Go put in
// time.Local.
func TestThisMachine(t *testing.T) {
	now := time.Now()
	m := ThisMachine(now)
	if m.Loc == nil || m.Label == "" {
		t.Fatalf("ThisMachine = %+v", m)
	}
	for _, at := range []time.Time{now, time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC), time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)} {
		_, got := at.In(m.Loc).Zone()
		_, want := at.In(time.Local).Zone()
		if got != want {
			t.Errorf("offset on %v = %d, time.Local's %d (machine %+v)", at, got, want, m)
		}
	}
	t.Logf("this machine: %+v", m)
}

// BenchmarkCompare is the comparison of a mounted file with the list,
// made once per process (ThisMachine).
func BenchmarkCompare(b *testing.B) {
	for b.Loop() {
		_ = detect(Sources{File: parisFile})
	}
}

// Signature is the same for the same zone, whatever the date, and tells zones
// apart: a name, else the candidates, else the January and July offsets.
func TestMachineSignature(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		m    Machine
		want string
	}{
		{"a name", Machine{Name: "Europe/Paris", Label: "CET (UTC+01:00)", Loc: paris}, "Europe/Paris"},
		{"candidates", Machine{Candidates: []string{"Europe/Berlin", "Europe/Paris"}, Loc: paris}, "Europe/Berlin, Europe/Paris"},
		{"offsets", Machine{Label: "CET (UTC+01:00)", Loc: paris}, "UTC+01:00/UTC+02:00"},
		{"no zone at all", Machine{}, "UTC+00:00/UTC+00:00"},
	} {
		if got := c.m.Signature(); got != c.want {
			t.Errorf("%s: Signature() = %q, want %q", c.name, got, c.want)
		}
	}
}
