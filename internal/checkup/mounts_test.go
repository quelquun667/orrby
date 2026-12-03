package checkup

import (
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

func findingsByCheck(fs []Finding) map[string]Finding {
	out := map[string]Finding{}
	for _, f := range fs {
		out[f.ID[len("mount.7."):]] = f
	}
	return out
}

func TestMountFindings(t *testing.T) {
	ready := space.Status{Progress: space.Progress{State: space.StateReady, Files: 10, Dirs: 2}, Watch: space.WatchOn}
	good := space.Probe{Readable: true, WriteTried: true, Writable: true}

	got := findingsByCheck(MountFindings(MountInput{SpaceID: 7, Name: "Films", Probe: good, Status: ready}))
	for _, check := range []string{"present", "readable", "writable", "indexed", "watch", "data_dir"} {
		if got[check].Status != OK {
			t.Errorf("healthy space: %s = %+v", check, got[check])
		}
	}
	if got["present"].ID != "mount.7.present" || got["present"].Params["name"] != "Films" {
		t.Errorf("present = %+v", got["present"])
	}

	for _, c := range []struct {
		name   string
		in     MountInput
		check  string
		status Status
		reason string
	}{
		{"root is the data dir", MountInput{Probe: space.Probe{Root: space.RootIsData}, Status: ready}, "present", Problem, "is_data"},
		{"unmounted disk", MountInput{Probe: space.Probe{Offline: true}, Status: ready}, "present", Problem, "offline"},
		{"empty folder", MountInput{Probe: good, Status: space.Status{Progress: space.Progress{State: space.StateSuspectEmpty}}}, "present", Problem, "suspect_empty"},
		{"rest skipped when absent", MountInput{Probe: space.Probe{Root: space.RootMissing}}, "watch", Unchecked, "skipped"},
		{"denied", MountInput{Probe: space.Probe{ReadErr: "EACCES"}, Status: ready}, "readable", Problem, "denied"},
		{"read-only space never written", MountInput{ReadOnly: true, Probe: good, Status: ready}, "writable", Unchecked, "read_only_space"},
		{"file system refuses", MountInput{Probe: space.Probe{Readable: true, WriteTried: true, FSReadOnly: true}, Status: ready}, "writable", Problem, "not_writable"},
		{"scanning", MountInput{Probe: good, Status: space.Status{Progress: space.Progress{State: space.StateScanning}}}, "indexed", Unchecked, "scanning"},
		{"scan error", MountInput{Probe: good, Status: space.Status{Progress: space.Progress{State: space.StateError, Error: "x"}}}, "indexed", Problem, "error"},
		{"skipped items", MountInput{Probe: good, Status: space.Status{Progress: space.Progress{State: space.StateReady,
			Skipped: map[space.SkipReason]int64{space.SkipBadName: 3}}}}, "indexed", Warning, "skipped"},
		{"inotify limit", MountInput{Probe: good, WatchLimit: 8192, Status: space.Status{Progress: ready.Progress, Watch: space.WatchPartial, Watches: 8192}}, "watch", Warning, "partial"},
		{"network share", MountInput{Probe: space.Probe{Readable: true, FSType: "cifs"}, Status: space.Status{Progress: ready.Progress, Watch: space.WatchUnsupported}}, "watch", Warning, "unsupported"},
		{"data dir through an alias", MountInput{Probe: space.Probe{Readable: true, DataDirInside: true}, Status: ready}, "data_dir", Problem, "inside"},
		{"trash Orrby did not make", MountInput{Probe: space.Probe{Readable: true, TrashTaken: true}, Status: ready}, "trash", Problem, "taken"},
	} {
		c.in.SpaceID = 7
		f := findingsByCheck(MountFindings(c.in))[c.check]
		if f.Status != c.status || f.Reason != c.reason {
			t.Errorf("%s: %s = %s %s, want %s %s", c.name, c.check, f.Status, f.Reason, c.status, c.reason)
		}
	}
	partial := findingsByCheck(MountFindings(MountInput{SpaceID: 7, Probe: good, WatchLimit: 8192,
		Status: space.Status{Progress: ready.Progress, Watch: space.WatchPartial, Watches: 8192}}))["watch"]
	if partial.Params["sysctl"] != "fs.inotify.max_user_watches" || partial.Params["limit"] != 8192 {
		t.Errorf("partial watch params = %v, want the sysctl to raise and its value", partial.Params)
	}
}
