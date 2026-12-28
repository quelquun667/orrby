package serverzone

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon/ical"
)

func load(t testing.TB, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("load %s: %v", name, err)
	}
	return loc
}

// TestCurrentAndSet: time.Local until Set, the zone Set gave after, and
// time.Local again after Set(nil). Readers and a writer at the same time
// are no race (run with -race).
func TestCurrentAndSet(t *testing.T) {
	t.Cleanup(func() { Set(nil) })
	Set(nil)
	if Current() != time.Local {
		t.Fatalf("Current() before Set = %v, want time.Local", Current())
	}
	newYork := load(t, "America/New_York")
	Set(newYork)
	if got := Current(); got != newYork {
		t.Fatalf("Current() after Set(New York) = %v", got)
	}
	Set(nil)
	if Current() != time.Local {
		t.Fatalf("Current() after Set(nil) = %v, want time.Local", Current())
	}
	paris := load(t, "Europe/Paris")
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 1000 {
				if Current() == nil {
					t.Error("Current() = nil")
					return
				}
				_ = time.Now().In(Current()).Format(time.RFC3339)
			}
		})
	}
	for i := range 1000 {
		if i%2 == 0 {
			Set(paris)
		} else {
			Set(newYork)
		}
	}
	wg.Wait()
}

func TestResolve(t *testing.T) {
	paris := load(t, "Europe/Paris")
	m := Machine{Name: "Europe/Paris", Source: SourceLink, Loc: paris}
	if got, err := Resolve(FollowMachine, m); err != nil || got != paris {
		t.Errorf("Resolve(machine) = %v, %v; want the machine's zone", got, err)
	}
	// A Machine made by hand: its Name, else UTC.
	if got, err := Resolve(FollowMachine, Machine{Name: "Asia/Tokyo"}); err != nil || got.String() != "Asia/Tokyo" {
		t.Errorf("Resolve(machine) of a named Machine = %v, %v", got, err)
	}
	if got, err := Resolve(FollowMachine, Machine{}); err != nil || got != time.UTC {
		t.Errorf("Resolve(machine) of an empty Machine = %v, %v", got, err)
	}
	for _, name := range []string{"Europe/Paris", "America/New_York", "UTC", "Etc/UTC"} {
		got, err := Resolve(name, m)
		if err != nil || got.String() != name {
			t.Errorf("Resolve(%q) = %v, %v", name, got, err)
		}
	}
	for _, bad := range []string{
		"", "Local", "machine ", "Machine", "europe/paris",
		"/usr/share/zoneinfo/Europe/Paris", "../Europe/Paris",
		// Go loads these, but they are not names of the list.
		"US/Eastern", "Europe/Kiev", "EST5EDT", "CET",
		"Mars/Base",
	} {
		if got, err := Resolve(bad, m); !errors.Is(err, ErrUnknownZone) || got != nil {
			t.Errorf("Resolve(%q) = %v, %v; want ErrUnknownZone", bad, got, err)
		}
	}
}

func TestForExistingInstall(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name  string
		tzSet bool
		tz    string
		src   Sources
		want  string
	}{
		// Docker without the mount: no file, no TZ, UTC.
		{"docker without mount", false, "", Sources{}, "UTC"},
		// Docker with TZ in an override.
		{"docker TZ=Europe/Paris", true, "Europe/Paris", Sources{TZSet: true, TZ: "Europe/Paris"}, "Europe/Paris"},
		{"docker TZ=:Europe/Paris", true, ":Europe/Paris", Sources{TZSet: true, TZ: ":Europe/Paris"}, "Europe/Paris"},
		{"TZ=UTC", true, "UTC", Sources{TZSet: true, TZ: "UTC"}, "UTC"},
		// A binary on a system at Paris time.
		{"binary at Paris", false, "", Sources{Link: "/usr/share/zoneinfo/Europe/Paris", File: parisFile}, FollowMachine},
		// Docker with the mount already (a 1.14 Compose edited by hand).
		{"docker with mount", false, "", Sources{File: parisFile}, FollowMachine},
		// Go reads TZ="" and a TZ it cannot load as UTC.
		{"TZ empty", true, "", Sources{TZSet: true, Link: "/usr/share/zoneinfo/Europe/Paris", File: parisFile}, "UTC"},
		{"TZ not a zone", true, "Foo/Bar", Sources{TZSet: true, TZ: "Foo/Bar"}, "UTC"},
		// An old name Go loads: the zone it is, by its canonical name.
		{"TZ=US/Eastern", true, "US/Eastern", Sources{TZSet: true, TZ: "US/Eastern"}, "America/New_York"},
		// A path into a zoneinfo directory the machine does not have: Go ran
		// in UTC, whatever the text says.
		{"TZ=path without zoneinfo", true, "/usr/share/zoneinfo/Europe/Paris", Sources{TZSet: true, TZ: "/usr/share/zoneinfo/Europe/Paris"}, "UTC"},
		{"TZ=:path without zoneinfo", true, ":/usr/share/zoneinfo/America/New_York", Sources{TZSet: true, TZ: ":/usr/share/zoneinfo/America/New_York"}, "UTC"},
		// Several zones of the list fit what Go loaded: the machine.
		{"TZ=CET", true, "CET", Sources{TZSet: true, TZ: "CET"}, FollowMachine},
		// A machine at UTC by its file.
		{"file UTC", false, "", Sources{File: utcFile}, "UTC"},
	} {
		m := MachineOf(c.src, now)
		if got := ForExistingInstall(c.tzSet, c.tz, m); got != c.want {
			t.Errorf("%s: ForExistingInstall = %q, want %q (machine %+v)", c.name, got, c.want, m)
		}
	}
}

// TestLabelOf: the label GET /admin/backup has shown since 1.4 (moved
// from internal/api, backupZoneName).
func TestLabelOf(t *testing.T) {
	paris, newYork, kolkata := load(t, "Europe/Paris"), load(t, "America/New_York"), load(t, "Asia/Kolkata")
	winter := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	summer := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		now  time.Time
		want string
	}{
		{"Europe/Paris", winter.In(paris), "Europe/Paris"},
		{"UTC", winter, "UTC"},
		{"/usr/share/zoneinfo/Europe/Paris", winter.In(paris), "Europe/Paris"},
		// No TZ: the system's zone, that Go calls "Local".
		{"Local", winter.In(paris), "CET (UTC+01:00)"},
		{"Local", summer.In(paris), "CEST (UTC+02:00)"},
		{"Local", winter.In(newYork), "EST (UTC-05:00)"},
		{"Local", winter.In(kolkata), "IST (UTC+05:30)"},
		{"Local", winter, "UTC (UTC+00:00)"},
	} {
		if got := LabelOf(c.name, c.now); got != c.want {
			t.Errorf("LabelOf(%q, %v) = %q, want %q", c.name, c.now, got, c.want)
		}
	}
	if got := LabelOf(time.Local.String(), time.Now().In(time.Local)); got == "Local" || got == "" {
		t.Errorf("this machine's zone = %q", got)
	}
}

// TestNamesWithoutFixedOffsets: Etc/GMT+12 and its kind, whose sign is the
// reverse of the offset they give, are not zones of the server; UTC and the
// Calendar's list are untouched.
func TestNamesWithoutFixedOffsets(t *testing.T) {
	names := Names()
	if !slices.IsSorted(names) || !slices.Contains(names, "UTC") || !slices.Contains(names, "Europe/Paris") {
		t.Errorf("Names: %d names, sorted %v", len(names), slices.IsSorted(names))
	}
	for _, name := range []string{"Etc/GMT+12", "Etc/GMT-14", "Etc/GMT+1", "Etc/GMT-10"} {
		if !slices.Contains(ical.ZoneNames(), name) {
			t.Errorf("%s left the Calendar's list", name)
		}
		if slices.Contains(names, name) || Accepted(name) {
			t.Errorf("%s is a zone of the server", name)
		}
		if _, err := Resolve(name, Machine{}); !errors.Is(err, ErrUnknownZone) {
			t.Errorf("Resolve(%q) = %v, want ErrUnknownZone", name, err)
		}
	}
	if len(names) < len(ical.ZoneNames())-30 {
		t.Errorf("%d names of %d", len(names), len(ical.ZoneNames()))
	}
}
