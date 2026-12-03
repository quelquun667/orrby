package checkup

import (
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

// A suspect_empty space whose folder was replaced says so; an emptied one
// stays suspect_empty.
func TestMountFindingsReplacedRoot(t *testing.T) {
	good := space.Probe{Readable: true, WriteTried: true, Writable: true}
	for _, c := range []struct{ err, want string }{{"replaced", "replaced"}, {"", "suspect_empty"}} {
		st := space.Status{Progress: space.Progress{State: space.StateSuspectEmpty, Error: c.err}}
		f := findingsByCheck(MountFindings(MountInput{SpaceID: 7, Probe: good, Status: st}))["present"]
		if f.Status != Problem || f.Reason != c.want {
			t.Errorf("suspect_empty %q: present = %s %s, want problem %s", c.err, f.Status, f.Reason, c.want)
		}
	}
}
