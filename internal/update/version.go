// Package update tells administrators when a newer Orrby is published: once a
// day it asks GitHub for the latest release, keeps the answer in the settings
// table, and decides at read time whether that release is newer than the
// running build. It never downloads nor installs anything (owner's decision,
// 2026-12-04).
//
// This file holds the pure decisions: version parsing and comparison, the
// state the administration shows, and when the next request is due.
package update

import (
	"strconv"
	"strings"
	"time"
)

// Version is a release number X.Y.Z.
type Version struct{ Major, Minor, Patch int }

func (v Version) String() string {
	return strconv.Itoa(v.Major) + "." + strconv.Itoa(v.Minor) + "." + strconv.Itoa(v.Patch)
}

// Compare returns -1, 0 or 1 as v is older than, the same as or newer than w.
func (v Version) Compare(w Version) int {
	for _, d := range [3]int{v.Major - w.Major, v.Minor - w.Minor, v.Patch - w.Patch} {
		if d < 0 {
			return -1
		}
		if d > 0 {
			return 1
		}
	}
	return 0
}

// Parse reads "X.Y.Z" or "vX.Y.Z": three numbers of 1 to 9 digits, without
// a leading zero (0 itself is fine), and nothing else. A build that is not a
// release ("dev", a commit, "1.1.0-3-gabc", "1.1.0-dirty") does not parse.
func Parse(s string) (Version, bool) {
	s = strings.TrimPrefix(s, "v")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Version{}, false
	}
	var n [3]int
	for i, p := range parts {
		if p == "" || len(p) > 9 || (len(p) > 1 && p[0] == '0') {
			return Version{}, false
		}
		for _, c := range p {
			if c < '0' || c > '9' {
				return Version{}, false
			}
		}
		n[i], _ = strconv.Atoi(p)
	}
	return Version{n[0], n[1], n[2]}, true
}

// Display is the running build's version as the pages show it: "1.1.0" for
// "v1.1.0" (a build made by make carries the tag's v) and for "1.1.0"; a
// build that is not a release ("dev", a commit) is shown as it is.
func Display(running string) string {
	if v, ok := Parse(running); ok {
		return v.String()
	}
	return running
}

// ParseTag reads a release tag, which must be "vX.Y.Z".
func ParseTag(tag string) (Version, bool) {
	if !strings.HasPrefix(tag, "v") {
		return Version{}, false
	}
	return Parse(tag)
}

// The states of the check, as Administration > About shows them.
const (
	// StateOff: the check is turned off; nothing is asked, nothing is shown.
	StateOff = "off"
	// StatePending: on, but no request has succeeded yet.
	StatePending = "pending"
	// StateAvailable: the latest release is newer than the running build.
	StateAvailable = "available"
	// StateUpToDate: the running build is the latest release, or newer.
	StateUpToDate = "up_to_date"
	// StateUnreleased: the running build is not a release (dev, a commit):
	// the latest release is shown, never compared.
	StateUnreleased = "unreleased_build"
)

// Status decides what the administration shows, from the switch, the
// running build's version and the latest release kept ("" when none).
func Status(enabled bool, running, latest string) string {
	if !enabled {
		return StateOff
	}
	l, ok := Parse(latest)
	if !ok {
		return StatePending
	}
	r, ok := Parse(running)
	if !ok {
		return StateUnreleased
	}
	if l.Compare(r) > 0 {
		return StateAvailable
	}
	return StateUpToDate
}

// Available reports whether administrators are told about a new version.
func Available(enabled bool, running, latest string) bool {
	return Status(enabled, running, latest) == StateAvailable
}

// releasePage is where a release's notes are; the link is built here from
// the version, never taken from GitHub's answer.
const releasePage = "https://github.com/quelquun667/orrby/releases/tag/v"

// ReleaseURL is the page of the release latest ("" when it does not parse).
func ReleaseURL(latest string) string {
	v, ok := Parse(latest)
	if !ok {
		return ""
	}
	return releasePage + v.String()
}

// The calendar of the requests.
const (
	// FirstDelay: the first request of a start, about a minute after it.
	FirstDelay = time.Minute
	// Interval between two requests after a success.
	Interval = 24 * time.Hour
	// RetryDelay: after a failure, the next request comes this much later.
	RetryDelay = 6 * time.Hour
	// RecheckGap: when the switch is turned back on, the request goes at
	// once, but never sooner than this after the previous one.
	RecheckGap = 15 * time.Second
)

// NextAttempt is when the next request is due, from the kept state and now.
// start is the first planning of this process: never sooner than FirstDelay
// from now, and never before the kept calendar (a restart does not ask
// again before its time). recheck is the switch just turned back on.
//
// A kept request dated later than now (the clock was ahead, then set right)
// counts as made now at the latest: the calendar never waits for a date
// that has not been reached.
func NextAttempt(st State, now time.Time, start, recheck bool) time.Time {
	attemptAt := st.AttemptAt
	if attemptAt.After(now) {
		attemptAt = now
	}
	if recheck {
		return later(now, attemptAt.Add(RecheckGap))
	}
	due := now.Add(FirstDelay)
	if !attemptAt.IsZero() {
		wait := Interval
		if st.Error != "" {
			wait = RetryDelay
		}
		kept := attemptAt.Add(wait)
		if !start {
			return kept
		}
		due = later(due, kept)
	}
	return due
}

// errCanceled marks, in the loop's memory only, a request cut by the switch
// or by the stop: it was sent, so the next one waits as after a failure. It
// is never written to the settings table.
const errCanceled = "canceled"

// PlanState is the state the calendar plans from: the kept one, unless the
// loop's own last request (last) is more recent, for its state may not have
// been written (a full disk, a busy database). Two requests are then always
// RetryDelay apart at least, save a Recheck.
func PlanState(kept, last State) State {
	if last.AttemptAt.After(kept.AttemptAt) {
		kept.AttemptAt, kept.Error, kept.Status = last.AttemptAt, last.Error, last.Status
	}
	return kept
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// The install kinds: InstallDocker is the published image run by Docker (its
// Dockerfile sets ORRBY_INSTALL=docker), InstallPodman the same image run by
// Podman, anything else InstallBinary.
const (
	InstallDocker = "docker"
	InstallPodman = "podman"
	InstallBinary = "binary"
)

// InstallKind reads the kind: docker and podman as they are, anything else
// is InstallBinary.
func InstallKind(env string) string {
	switch env {
	case InstallDocker, InstallPodman:
		return env
	}
	return InstallBinary
}

// DetectInstall is the kind of this run, from ORRBY_INSTALL (env), the
// container variable (`container=podman` under Podman) and whether
// /run/.containerenv exists (Podman writes it in its containers, Docker does
// not). The image sets ORRBY_INSTALL=docker whichever engine runs it: with
// that, either sign of Podman makes it podman.
func DetectInstall(env, container string, containerenvFile bool) string {
	kind := InstallKind(env)
	if kind == InstallDocker && (container == "podman" || containerenvFile) {
		return InstallPodman
	}
	return kind
}

// DetectInstallFrom reads the three signs of DetectInstall from the host:
// getenv gives a variable (os.Getenv), exists tells whether a file is there.
func DetectInstallFrom(getenv func(string) string, exists func(string) bool) string {
	return DetectInstall(getenv("ORRBY_INSTALL"), getenv("container"), exists("/run/.containerenv"))
}
