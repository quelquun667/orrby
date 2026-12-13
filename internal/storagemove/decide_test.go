package storagemove

import (
	"fmt"
	"go/parser"
	"go/token"
	"math"
	"strings"
	"testing"
	"time"
)

// TestNext checks every line of the table of transitions, then that every
// other pair of the 12 states and 17 actions is refused.
func TestNext(t *testing.T) {
	open := []State{Copying, Paused, CatchingUp, Freezing, AwaitingApproval, Failed, Cancelling, Switched, OldDeleting}
	want := map[[2]string]State{}
	add := func(to State, a Action, from ...State) {
		for _, f := range from {
			want[[2]string{string(f), string(a)}] = to
		}
	}
	add(Paused, ActPause, Copying)
	add(CatchingUp, ActCopied, Copying)
	add(Failed, ActFail, Copying, CatchingUp, Freezing)
	add(AwaitingApproval, ActProblems, Copying, CatchingUp)
	add(Copying, ActResume, Paused)
	add(Paused, ActPause, CatchingUp)
	add(Freezing, ActFreeze, CatchingUp)
	add(CatchingUp, ActUnfreeze, Freezing)
	add(Switched, ActSwitch, Freezing)
	add(AwaitingApproval, ActProblems, Freezing)
	add(Paused, ActPause, Freezing)
	add(CatchingUp, ActRestarted, Freezing)
	for _, s := range []State{Copying, CatchingUp, Paused} {
		add(s, ActRestarted, s)
	}
	add(CatchingUp, ActApprove, AwaitingApproval)
	add(Copying, ActRetry, Failed)
	add(Cancelling, ActCancel, Copying, Paused, CatchingUp, Freezing, AwaitingApproval, Failed)
	add(Cancelled, ActCancelled, Cancelling)
	add(Cancelling, ActRestarted, Cancelling)
	add(OldDeleting, ActEraseOld, Switched)
	add(OldDeleted, ActOldErased, OldDeleting)
	add(Switched, ActEraseFailed, OldDeleting)
	add(OldDeleting, ActRestarted, OldDeleting)
	add(OldForgotten, ActForget, open...)

	if len(States) != 12 || len(Actions) != 17 {
		t.Fatalf("%d states and %d actions, want 12 and 17", len(States), len(Actions))
	}
	allowed := 0
	for _, s := range States {
		for _, a := range Actions {
			got, ok := Next(s, a)
			to, listed := want[[2]string{string(s), string(a)}]
			switch {
			case listed && (!ok || got != to):
				t.Errorf("Next(%s, %s) = %s, %v; want %s, true", s, a, got, ok, to)
			case !listed && (ok || got != s):
				t.Errorf("Next(%s, %s) = %s, %v; want %s, false", s, a, got, ok, s)
			}
			if ok {
				allowed++
			}
		}
	}
	if allowed != len(want) {
		t.Errorf("%d pairs allowed, want %d", allowed, len(want))
	}
	// switched is never cancelled; a final state stays final.
	if _, ok := Next(Switched, ActCancel); ok {
		t.Error("switched may be cancelled")
	}
	for _, s := range []State{Cancelled, OldDeleted, OldForgotten, ""} {
		for _, a := range Actions {
			if _, ok := Next(s, a); ok {
				t.Errorf("Next(%q, %s) allowed", s, a)
			}
		}
	}
}

func TestOpenAndBeforeSwitch(t *testing.T) {
	before := map[State]bool{Copying: true, Paused: true, CatchingUp: true, Freezing: true,
		AwaitingApproval: true, Failed: true, Cancelling: true}
	closed := map[State]bool{Cancelled: true, OldDeleted: true, OldForgotten: true}
	for _, s := range States {
		if got := BeforeSwitch(s); got != before[s] {
			t.Errorf("BeforeSwitch(%s) = %v", s, got)
		}
		if got := Open(s); got == closed[s] {
			t.Errorf("Open(%s) = %v", s, got)
		}
	}
	if Open("") || BeforeSwitch("") || Open("unknown") {
		t.Error("no move, or an unknown state, is open")
	}
}

func TestNeedApproval(t *testing.T) {
	for _, c := range []struct {
		count, accepted int64
		want            bool
	}{{0, 0, false}, {1, 0, true}, {5, 5, false}, {15, 5, false}, {16, 5, true}} {
		if got := NeedApproval(c.count, c.accepted); got != c.want {
			t.Errorf("NeedApproval(%d, %d) = %v, want %v", c.count, c.accepted, got, c.want)
		}
	}
}

var (
	local  = Target{Kind: "local"}
	bucket = func(b, p string) Target {
		return Target{Kind: "s3", Endpoint: "https://s3.example.test", Bucket: b, Prefix: p}
	}
)

// goodFacts is a local to S3 move that may start.
func goodFacts() Facts {
	return Facts{
		SourceReady: true, VaultOpen: true, Source: local, Target: bucket("orrby-files", "orrby/"),
		TargetReached: true, TargetEmpty: true, FreeBytes: -1, NeedBytes: 0,
		LargestObject: 10, TargetMaxObject: 100,
	}
}

func TestCanStart(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Facts)
		want Refusal
	}{
		{"good", func(*Facts) {}, RefuseNone},
		{"1 copying", func(f *Facts) { f.OpenMove = Copying }, RefuseMoveRunning},
		{"1 cancelling", func(f *Facts) { f.OpenMove = Cancelling }, RefuseMoveRunning},
		{"1 awaiting", func(f *Facts) { f.OpenMove = AwaitingApproval }, RefuseMoveRunning},
		{"2 switched", func(f *Facts) { f.OpenMove = Switched }, RefuseOldKept},
		{"2 old_deleting", func(f *Facts) { f.OpenMove = OldDeleting }, RefuseOldKept},
		{"closed move", func(f *Facts) { f.OpenMove = OldDeleted }, RefuseNone},
		{"3 backup", func(f *Facts) { f.BackupRunning = true }, RefuseBackupRunning},
		{"4 source", func(f *Facts) { f.SourceReady = false }, RefuseUnavailable},
		{"5 vault", func(f *Facts) { f.VaultOpen = false }, RefuseVaultLocked},
		{"5 vault local to local", func(f *Facts) { f.VaultOpen = false; f.Target = local }, RefuseVaultLocked},
		{"6 local to local", func(f *Facts) { f.Target = local }, RefuseSameStorage},
		{"6 same S3", func(f *Facts) { f.Source = bucket("b", "a/"); f.Target = bucket("b", "a/") }, RefuseSameStorage},
		{"7 prefix", func(f *Facts) { f.Target.Prefix = "" }, RefusePrefixMissing},
		{"8 overlap", func(f *Facts) { f.Source = bucket("b", "a/"); f.Target = bucket("b", "a/b/") }, RefusePrefixOverlap},
		{"8 overlap the other way", func(f *Facts) { f.Source = bucket("b", "a/b/"); f.Target = bucket("b", "a/") }, RefusePrefixOverlap},
		{"8 source without prefix", func(f *Facts) { f.Source = bucket("b", ""); f.Target = bucket("b", "a/") }, RefusePrefixOverlap},
		{"9 offsite", func(f *Facts) { f.OffsiteOn = true; f.Offsite = bucket("orrby-files", "") }, RefuseOffsite},
		{"9 offsite under the target", func(f *Facts) { f.OffsiteOn = true; f.Offsite = bucket("orrby-files", "orrby/backups/") }, RefuseOffsite},
		{"9 offsite off", func(f *Facts) { f.Offsite = bucket("orrby-files", "") }, RefuseNone},
		{"9 offsite elsewhere", func(f *Facts) { f.OffsiteOn = true; f.Offsite = bucket("orrby-files", "backups/") }, RefuseNone},
		{"9 offsite other bucket", func(f *Facts) { f.OffsiteOn = true; f.Offsite = bucket("other", "") }, RefuseNone},
		{"10 unreachable", func(f *Facts) { f.TargetReached = false }, RefuseTargetUnreachable},
		{"11 not empty", func(f *Facts) { f.TargetEmpty = false }, RefuseTargetNotEmpty},
		{"12 no space", func(f *Facts) { f.Source = bucket("b", "x/"); f.Target = local; f.FreeBytes = 9; f.NeedBytes = 10 }, RefuseNoSpace},
		{"12 space just enough", func(f *Facts) {
			f.Source = bucket("b", "x/")
			f.Target, f.FreeBytes, f.NeedBytes, f.TargetMaxObject = local, 10, 10, 0
		}, RefuseNone},
		{"12 S3 target ignores the disk", func(f *Facts) { f.FreeBytes = 0; f.NeedBytes = 10 }, RefuseNone},
		{"13 too large", func(f *Facts) { f.LargestObject = 101 }, RefuseTooLarge},
		{"13 just fits", func(f *Facts) { f.LargestObject = 100 }, RefuseNone},
		{"13 local has no limit", func(f *Facts) {
			f.Source = bucket("b", "x/")
			f.Target, f.TargetMaxObject, f.LargestObject, f.FreeBytes = local, 0, math.MaxInt64, 0
		}, RefuseNone},
		// The order.
		{"1 and 3", func(f *Facts) { f.OpenMove = Copying; f.BackupRunning = true }, RefuseMoveRunning},
		{"6 and 11", func(f *Facts) { f.Target = local; f.TargetEmpty = false }, RefuseSameStorage},
		{"7 and 10", func(f *Facts) { f.Target.Prefix = ""; f.TargetReached = false }, RefusePrefixMissing},
		{"S3 to another bucket", func(f *Facts) { f.Source = bucket("one", "a/"); f.Target = bucket("two", "a/") }, RefuseNone},
		{"S3 to another endpoint", func(f *Facts) {
			f.Source = bucket("b", "a/")
			f.Target = Target{Kind: "s3", Endpoint: "https://other.test", Bucket: "b", Prefix: "a/"}
		}, RefuseNone},
		{"S3 same bucket a/ and b/", func(f *Facts) { f.Source = bucket("b", "a/"); f.Target = bucket("b", "b/") }, RefuseNone},
		{"S3 same bucket ab/ and a/", func(f *Facts) { f.Source = bucket("b", "ab/"); f.Target = bucket("b", "a/") }, RefuseNone},
		// The prefixes are compared once normalized.
		{"6 a/ and /a/", func(f *Facts) { f.Source = bucket("b", "a/"); f.Target = bucket("b", "/a/") }, RefuseSameStorage},
		{"6 a/ and a", func(f *Facts) { f.Source = bucket("b", "a/"); f.Target = bucket("b", "a") }, RefuseSameStorage},
		{"6 a/ and ' a/'", func(f *Facts) { f.Source = bucket("b", "a/"); f.Target = bucket("b", " a/") }, RefuseSameStorage},
		{"6 a/ and //a//", func(f *Facts) { f.Source = bucket("b", "a/"); f.Target = bucket("b", "//a//") }, RefuseSameStorage},
		{"7 a lone slash", func(f *Facts) { f.Target.Prefix = "/" }, RefusePrefixMissing},
		{"7 spaces and slashes", func(f *Facts) { f.Target.Prefix = " / " }, RefusePrefixMissing},
		{"8 /a/ over a/b/", func(f *Facts) { f.Source = bucket("b", "a/b/"); f.Target = bucket("b", "/a/") }, RefusePrefixOverlap},
		{"8 source / over a", func(f *Facts) { f.Source = bucket("b", "/"); f.Target = bucket("b", "a") }, RefusePrefixOverlap},
		{"8 a under ' a/b'", func(f *Facts) { f.Source = bucket("b", " a/b"); f.Target = bucket("b", "a") }, RefusePrefixOverlap},
		{"S3 same bucket a and ab", func(f *Facts) { f.Source = bucket("b", "a"); f.Target = bucket("b", "ab") }, RefuseNone},
		{"S3 same bucket orrby and orrby-old/", func(f *Facts) { f.Source = bucket("b", "orrby"); f.Target = bucket("b", "orrby-old/") }, RefuseNone},
		{"9 offsite / over the target", func(f *Facts) { f.OffsiteOn = true; f.Offsite = bucket("orrby-files", "/") }, RefuseOffsite},
		{"9 offsite orrby under the target", func(f *Facts) { f.OffsiteOn = true; f.Offsite = bucket("orrby-files", "/orrby/backups") }, RefuseOffsite},
		{"9 offsite orrby-old/ beside the target", func(f *Facts) { f.OffsiteOn = true; f.Offsite = bucket("orrby-files", "orrby-old") }, RefuseNone},
	}
	for _, c := range cases {
		f := goodFacts()
		c.edit(&f)
		if got := CanStart(f); got != c.want {
			t.Errorf("%s: CanStart = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestReadyToFreeze(t *testing.T) {
	const mib = 1 << 20
	cases := []struct {
		f    FreezeFacts
		want FreezeDecision
	}{
		{FreezeFacts{MissingObjects: 0, MissingBytes: 0, FreezeTries: 10}, PauseFreeze},
		{FreezeFacts{MissingObjects: 0, MissingBytes: 0, FreezeTries: 9}, FreezeNow},
		{FreezeFacts{MissingObjects: 100, MissingBytes: 256 * mib}, FreezeNow},
		{FreezeFacts{MissingObjects: 101, MissingBytes: 0}, CatchUpAgain},
		{FreezeFacts{MissingObjects: 0, MissingBytes: 256*mib + 1}, CatchUpAgain},
		{FreezeFacts{MissingObjects: 1000, MissingBytes: 1024 * mib, Passes: 20}, FreezeNow},
		{FreezeFacts{MissingObjects: 1000, MissingBytes: 1024 * mib, Passes: 19}, CatchUpAgain},
		{FreezeFacts{MissingObjects: 1001, MissingBytes: 0, Passes: 20}, CatchUpAgain},
		{FreezeFacts{MissingObjects: 0, MissingBytes: 1024*mib + 1, Passes: 20}, CatchUpAgain},
		{FreezeFacts{MissingObjects: 5000, MissingBytes: 1 << 40, Passes: 3}, CatchUpAgain},
		{FreezeFacts{MissingObjects: 1000, Passes: 25, FreezeTries: 11}, PauseFreeze},
	}
	for i, c := range cases {
		if got := ReadyToFreeze(c.f); got != c.want {
			t.Errorf("%d: ReadyToFreeze(%+v) = %d, want %d", i, c.f, got, c.want)
		}
	}
}

func TestNeedSpace(t *testing.T) {
	const gib = int64(1 << 30)
	cases := []struct{ inv, res, want int64 }{
		{0, 0, gib},
		{100e9, 0, 110e9 + gib},
		{100e9, 5e9, 115e9 + gib},
		{0, 7, gib + 7},
		{math.MaxInt64, 0, math.MaxInt64},
		{0, math.MaxInt64, math.MaxInt64},
		{math.MaxInt64 / 2, math.MaxInt64 / 2, math.MaxInt64},
		{-5, -7, gib},
	}
	for _, c := range cases {
		if got := NeedSpace(c.inv, c.res); got != c.want {
			t.Errorf("NeedSpace(%d, %d) = %d, want %d", c.inv, c.res, got, c.want)
		}
	}
}

func TestETA(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	const rate = 10_000_000
	var samples []Sample
	for i := 60; i >= 0; i-- {
		samples = append(samples, Sample{At: now.Add(-time.Duration(i) * time.Second), Bytes: int64(60-i) * rate})
	}
	got, left, ok := ETA(samples, 600_000_000, 1_200_000_000, now)
	if !ok || math.Abs(got-rate) > 1 || left != time.Minute {
		t.Errorf("61 samples at 10 MB/s: %v, %v, %v", got, left, ok)
	}
	// A sample two minutes old, far slower, is not read.
	old := append([]Sample{{At: now.Add(-2 * time.Minute), Bytes: -1e12}}, samples...)
	if got, _, ok := ETA(old, 600_000_000, 1_200_000_000, now); !ok || math.Abs(got-rate) > 1 {
		t.Errorf("an old sample is read: %v, %v", got, ok)
	}
	// 9 s of data.
	short := []Sample{{At: now.Add(-9 * time.Second), Bytes: 0}, {At: now, Bytes: 90e6}}
	if _, _, ok := ETA(short, 90e6, 1e9, now); ok {
		t.Error("9 s of samples give a time left")
	}
	// No progress.
	flat := []Sample{{At: now.Add(-30 * time.Second), Bytes: 5}, {At: now, Bytes: 5}}
	if _, _, ok := ETA(flat, 5, 1e9, now); ok {
		t.Error("a rate of 0 gives a time left")
	}
	if _, _, ok := ETA(nil, 5, 1e9, now); ok {
		t.Error("no sample gives a time left")
	}
	// Done.
	if _, left, ok := ETA(nil, 10, 10, now); !ok || left != 0 {
		t.Errorf("done: %v, %v", left, ok)
	}
}

func TestProblemVerdict(t *testing.T) {
	cases := []struct {
		p    ProblemFacts
		want Verdict
	}{
		{ProblemFacts{SideSource, ProblemDiskFull, 1, 1}, VerdictPause},
		{ProblemFacts{SideTarget, ProblemDiskFull, 1, 1}, VerdictPause},
		{ProblemFacts{SideTarget, ProblemRefused, 1, 21}, VerdictPause},
		{ProblemFacts{SideSource, ProblemRefused, 5, 21}, VerdictPause},
		{ProblemFacts{SideTarget, ProblemRefused, 2, 20}, VerdictRetry},
		{ProblemFacts{SideSource, ProblemRefused, 1, 1}, VerdictRetry},
		{ProblemFacts{SideTarget, ProblemRefused, 3, 20}, VerdictFail},
		{ProblemFacts{SideSource, ProblemRefused, 3, 1}, VerdictFail},
		{ProblemFacts{SideSource, ProblemMissing, 1, 1}, VerdictList},
		{ProblemFacts{SideSource, ProblemMismatch, 1, 1}, VerdictList},
		{ProblemFacts{SideSource, ProblemMismatch, 3, 30}, VerdictList},
		{ProblemFacts{SideTarget, ProblemMismatch, 2, 1}, VerdictRetry},
		{ProblemFacts{SideTarget, ProblemMissing, 2, 1}, VerdictRetry},
		{ProblemFacts{SideTarget, ProblemMismatch, 3, 1}, VerdictFail},
		{ProblemFacts{SideTarget, ProblemMissing, 3, 1}, VerdictFail},
		{ProblemFacts{SideTarget, "other", 1, 1}, VerdictFail},
	}
	for _, c := range cases {
		if got := ProblemVerdict(c.p); got != c.want {
			t.Errorf("ProblemVerdict(%+v) = %d, want %d", c.p, got, c.want)
		}
	}
}

func TestEraseOldVerdict(t *testing.T) {
	cur := bucket("orrby-files", "orrby/")
	cases := []struct {
		s             State
		old, current  Target
		ready, backup bool
		want          Refusal
	}{
		{Switched, local, cur, true, false, RefuseNone},
		{Copying, local, cur, true, false, RefuseBadState},
		{OldDeleting, local, cur, true, false, RefuseBadState},
		{Switched, local, cur, true, true, RefuseBackupRunning},
		{Switched, local, cur, false, false, RefuseUnavailable},
		{Switched, cur, cur, true, false, RefuseOldIsCurrent},
		{Switched, local, local, true, false, RefuseOldIsCurrent},
		{Switched, bucket("orrby-files", "old/"), cur, true, false, RefuseNone},
		// The prefixes are compared once normalized.
		{Switched, cur, bucket("orrby-files", "/orrby/"), true, false, RefuseOldIsCurrent},
		{Switched, bucket("orrby-files", " orrby"), cur, true, false, RefuseOldIsCurrent},
		{Switched, bucket("orrby-files", "//orrby//"), bucket("orrby-files", "orrby"), true, false, RefuseOldIsCurrent},
		{Switched, bucket("orrby-files", "orrby"), bucket("orrby-files", "orrby-old/"), true, false, RefuseNone},
		// The order.
		{Switched, cur, cur, false, false, RefuseUnavailable},
		{Paused, cur, cur, false, true, RefuseBadState},
		{Switched, cur, cur, false, true, RefuseBackupRunning},
	}
	for i, c := range cases {
		if got := EraseOldVerdict(c.s, c.old, c.current, c.ready, c.backup); got != c.want {
			t.Errorf("%d: EraseOldVerdict = %q, want %q", i, got, c.want)
		}
	}
}

func TestRemindOld(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	cases := []struct {
		s                  State
		switched, reminded time.Time
		want               bool
	}{
		{Switched, now.Add(-(29*day + 23*time.Hour)), time.Time{}, false},
		{Switched, now.Add(-30 * day), time.Time{}, true},
		{Switched, now.Add(-60 * day), now.Add(-10 * day), false},
		{Switched, now.Add(-60 * day), now.Add(-30 * day), true},
		{OldDeleting, now.Add(-60 * day), time.Time{}, false},
		{Copying, now.Add(-60 * day), time.Time{}, false},
	}
	for i, c := range cases {
		if got := RemindOld(c.s, c.switched, c.reminded, now); got != c.want {
			t.Errorf("%d: RemindOld = %v, want %v", i, got, c.want)
		}
	}
}

// TestDecideImports keeps decide.go pure: time, errors and math only.
func TestDecideImports(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "decide.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, imp := range f.Imports {
		switch p := strings.Trim(imp.Path.Value, `"`); p {
		case "time", "errors", "math":
		default:
			t.Errorf("decide.go imports %s", fmt.Sprint(p))
		}
	}
}
