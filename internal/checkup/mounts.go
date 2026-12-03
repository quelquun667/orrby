package checkup

import (
	"strconv"

	"github.com/quelquun667/orrby/internal/space"
)

// Mounted spaces (phase 3bis). One group of findings per mounted space,
// id mount.<space id>.<check>; params always carry spaceId and name. The web
// message of a finding drops the id: checkup_mount_<check>_<reason>.
//
//	mount.<n>.present   ok | problem missing | problem not_dir | problem offline
//	                    (unmounted disk) | problem suspect_empty (empty folder,
//	                    index kept: confirm in Administration > Storage) |
//	                    problem replaced (suspect_empty: another folder is
//	                    there, index kept until an admin confirms) |
//	                    problem is_data | contains_data | inside_data |
//	                    not_under_mounts | unverified (space.RootReason)
//	mount.<n>.readable  ok | problem denied, params error (errno name)
//	mount.<n>.writable  ok | problem not_writable (writable in Orrby, the file
//	                    system refused: params error, fsReadOnly) |
//	                    unchecked read_only_space (never written to) |
//	                    unchecked not_tried (the probe did not try)
//	mount.<n>.trash     problem taken (the root holds a .trash Orrby did not
//	                    make: another spelling, a link, or one without the
//	                    space's mark; nothing can be trashed there). Only
//	                    given when there is a problem: a writable space
//	                    whose trash is fine has no such finding.
//	mount.<n>.indexed   ok, params files, dirs, bytes | warning skipped, params
//	                    files, skipped (object reason -> count) |
//	                    unchecked scanning, params files (so far) |
//	                    problem error, params error
//	mount.<n>.watch     ok | warning partial (inotify limit: params watches,
//	                    limit, the sysctl to raise) | warning unsupported
//	                    (network or FUSE file system: params fsType; changes
//	                    made elsewhere show at the next rescan, every hour) |
//	                    unchecked off (not started: pending, offline, error)
//	mount.<n>.data_dir  ok (the data folder is not reachable from the root) |
//	                    problem inside (the data folder is reachable below the
//	                    root through an alias; skipped by the scanner)
//
// The checks after present are unchecked skipped when present is a problem.

// MountInput is one mounted space for the checkup.
type MountInput struct {
	SpaceID  int64
	Name     string
	ReadOnly bool
	// Planned is a folder the setup wizard is about to mount: no index nor
	// watch yet, so only present, readable, writable and data_dir are
	// judged; SpaceID is then its place in the request, from 1, and Path
	// goes into the params.
	Planned bool
	Path    string
	Probe   space.Probe
	Status  space.Status
	// WatchLimit is fs.inotify.max_user_watches (0 when unknown).
	WatchLimit int
}

// MountID is the finding id of check for a mounted space.
func MountID(spaceID int64, check string) string {
	return "mount." + strconv.FormatInt(spaceID, 10) + "." + check
}

// MountFindings judges one mounted space, from its probe (what the disk
// says now) and its status (where the manager stands).
func MountFindings(m MountInput) []Finding {
	f := func(check string, st Status, reason string, extra map[string]any) Finding {
		params := map[string]any{"spaceId": m.SpaceID, "name": m.Name}
		if m.Path != "" {
			params["path"] = m.Path
		}
		for k, v := range extra {
			params[k] = v
		}
		return Finding{ID: MountID(m.SpaceID, check), Status: st, Reason: reason, Params: params}
	}
	p, prog := m.Probe, m.Status.Progress
	var present Finding
	switch {
	case p.Root != "":
		present = f("present", Problem, string(p.Root), nil)
	case p.Offline || prog.State == space.StateOffline:
		present = f("present", Problem, "offline", nil)
	case prog.State == space.StateSuspectEmpty && prog.Error == "replaced":
		present = f("present", Problem, "replaced", nil)
	case prog.State == space.StateSuspectEmpty:
		present = f("present", Problem, "suspect_empty", nil)
	default:
		present = f("present", OK, "", nil)
	}
	out := []Finding{present}
	if present.Status == Problem {
		checks := []string{"readable", "writable", "indexed", "watch", "data_dir"}
		if m.Planned {
			checks = []string{"readable", "writable", "data_dir"}
		}
		for _, check := range checks {
			out = append(out, f(check, Unchecked, "skipped", nil))
		}
		return out
	}

	if p.Readable {
		out = append(out, f("readable", OK, "", nil))
	} else {
		out = append(out, f("readable", Problem, "denied", map[string]any{"error": p.ReadErr}))
	}

	switch {
	case m.ReadOnly:
		out = append(out, f("writable", Unchecked, "read_only_space", nil))
	case p.WriteTried && p.Writable:
		out = append(out, f("writable", OK, "", nil))
	case p.WriteTried:
		out = append(out, f("writable", Problem, "not_writable",
			map[string]any{"error": p.WriteErr, "fsReadOnly": p.FSReadOnly}))
	default:
		out = append(out, f("writable", Unchecked, "not_tried", nil))
	}

	if p.TrashTaken {
		out = append(out, f("trash", Problem, "taken", nil))
	}

	if !m.Planned {
		out = append(out, indexAndWatch(m)...)
	}

	if p.DataDirInside {
		out = append(out, f("data_dir", Problem, "inside", nil))
	} else {
		out = append(out, f("data_dir", OK, "", nil))
	}
	return out
}

// indexAndWatch judges the index and the watch of a mounted space.
func indexAndWatch(m MountInput) []Finding {
	f := func(check string, st Status, reason string, extra map[string]any) Finding {
		params := map[string]any{"spaceId": m.SpaceID, "name": m.Name}
		for k, v := range extra {
			params[k] = v
		}
		return Finding{ID: MountID(m.SpaceID, check), Status: st, Reason: reason, Params: params}
	}
	p, prog := m.Probe, m.Status.Progress
	var out []Finding
	skipped := int64(0)
	for _, n := range prog.Skipped {
		skipped += n
	}
	switch prog.State {
	case space.StatePending, space.StateScanning, "":
		out = append(out, f("indexed", Unchecked, "scanning", map[string]any{"files": prog.Files}))
	case space.StateError:
		out = append(out, f("indexed", Problem, "error", map[string]any{"error": prog.Error}))
	default:
		if skipped > 0 {
			reasons := map[string]int64{}
			for r, n := range prog.Skipped {
				reasons[string(r)] = n
			}
			out = append(out, f("indexed", Warning, "skipped", map[string]any{"files": prog.Files, "skipped": reasons}))
		} else {
			out = append(out, f("indexed", OK, "",
				map[string]any{"files": prog.Files, "dirs": prog.Dirs, "bytes": prog.Bytes}))
		}
	}

	switch m.Status.Watch {
	case space.WatchOn:
		out = append(out, f("watch", OK, "", nil))
	case space.WatchPartial:
		out = append(out, f("watch", Warning, "partial", map[string]any{"watches": m.Status.Watches,
			"limit": m.WatchLimit, "sysctl": InotifySysctl}))
	case space.WatchUnsupported:
		out = append(out, f("watch", Warning, "unsupported", map[string]any{"fsType": p.FSType}))
	default:
		out = append(out, f("watch", Unchecked, "off", nil))
	}
	return out
}

// InotifySysctl is the setting to raise when the watch of a mounted space is
// partial.
const InotifySysctl = "fs.inotify.max_user_watches"
