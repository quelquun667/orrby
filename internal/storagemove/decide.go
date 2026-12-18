// Package storagemove moves the managed storage to another one after setup
// (1.10.0): local to S3, S3 to local, S3 to another S3. This file holds the
// decisions, pure: no database, no storage, no clock of its own (it imports
// only time, errors and math). The engine and the API only plug them in.
package storagemove

import (
	"math"
	"time"
)

// State is the state of a move (the column storage_move.state).
type State string

// The states of a move. Copying to Cancelling are before the switch: the
// source is the storage in use. Cancelled, OldDeleted and OldForgotten are
// final (the trigger storage_move_closed_final keeps them so).
const (
	Copying          State = "copying"
	Paused           State = "paused"
	CatchingUp       State = "catching_up"
	Freezing         State = "freezing"
	AwaitingApproval State = "awaiting_approval"
	Failed           State = "failed"
	Cancelling       State = "cancelling"
	Cancelled        State = "cancelled"
	Switched         State = "switched"
	OldDeleting      State = "old_deleting"
	OldDeleted       State = "old_deleted"
	OldForgotten     State = "old_forgotten"
)

// States is every state, in the order above.
var States = []State{
	Copying, Paused, CatchingUp, Freezing, AwaitingApproval, Failed, Cancelling,
	Cancelled, Switched, OldDeleting, OldDeleted, OldForgotten,
}

// Action is what moves a move from one state to another.
type Action string

// The actions, and who asks them.
const (
	ActPause       Action = "pause"        // admin
	ActResume      Action = "resume"       // admin, or the engine after a restart
	ActCopied      Action = "copied"       // the engine: the first full pass is over
	ActFreeze      Action = "freeze"       // the engine: ReadyToFreeze said so
	ActUnfreeze    Action = "unfreeze"     // the engine: the freeze gave up
	ActProblems    Action = "problems"     // the engine: source problems to approve
	ActApprove     Action = "approve"      // admin
	ActSwitch      Action = "switch"       // the engine: the switch committed
	ActFail        Action = "fail"         // the engine
	ActRetry       Action = "retry"        // admin
	ActCancel      Action = "cancel"       // admin, or orrby storage cancel
	ActCancelled   Action = "cancelled"    // the engine: the target is cleaned
	ActEraseOld    Action = "erase_old"    // admin
	ActOldErased   Action = "old_erased"   // the engine
	ActEraseFailed Action = "erase_failed" // the engine: the erase stopped (error, or a listing check failed)
	ActForget      Action = "forget"       // a restore (any open state), or admin "forget the old storage" (switched)
	ActRestarted   Action = "restarted"    // the engine at start, for the state read
)

// Actions is every action, in the order above.
var Actions = []Action{
	ActPause, ActResume, ActCopied, ActFreeze, ActUnfreeze, ActProblems, ActApprove, ActSwitch,
	ActFail, ActRetry, ActCancel, ActCancelled, ActEraseOld, ActOldErased, ActEraseFailed,
	ActForget, ActRestarted,
}

type step struct {
	from State
	act  Action
}

// transitions is the table of Next; ActForget is added for every open
// state by Next itself.
var transitions = map[step]State{
	{Copying, ActPause}:     Paused,
	{Copying, ActCopied}:    CatchingUp,
	{Copying, ActFail}:      Failed,
	{Copying, ActProblems}:  AwaitingApproval,
	{Copying, ActRestarted}: Copying,
	{Copying, ActCancel}:    Cancelling,

	{Paused, ActResume}:    Copying,
	{Paused, ActRestarted}: Paused,
	{Paused, ActCancel}:    Cancelling,

	{CatchingUp, ActPause}:     Paused,
	{CatchingUp, ActFreeze}:    Freezing,
	{CatchingUp, ActFail}:      Failed,
	{CatchingUp, ActProblems}:  AwaitingApproval,
	{CatchingUp, ActRestarted}: CatchingUp,
	{CatchingUp, ActCancel}:    Cancelling,

	// Every way out of freezing but restarted thaws the gate and gives the
	// heavy job's place back (the engine's part).
	{Freezing, ActUnfreeze}: CatchingUp,
	{Freezing, ActSwitch}:   Switched,
	{Freezing, ActProblems}: AwaitingApproval,
	{Freezing, ActPause}:    Paused, // the engine only: the vault locked at the switch
	{Freezing, ActFail}:     Failed,
	{Freezing, ActCancel}:   Cancelling,
	// A stop during the freeze: before the commit, the source is in use.
	{Freezing, ActRestarted}: CatchingUp,

	{AwaitingApproval, ActApprove}: CatchingUp,
	{AwaitingApproval, ActCancel}:  Cancelling,

	{Failed, ActRetry}:  Copying,
	{Failed, ActCancel}: Cancelling,

	{Cancelling, ActCancelled}: Cancelled,
	{Cancelling, ActRestarted}: Cancelling,

	// switched is never cancelled: the target is in use, going back is a
	// new move.
	{Switched, ActEraseOld}: OldDeleting,

	{OldDeleting, ActOldErased}:   OldDeleted,
	{OldDeleting, ActEraseFailed}: Switched,
	{OldDeleting, ActRestarted}:   OldDeleting,
}

// Next is the state a move in s reaches by a, and false when a is not
// allowed in s (s is returned).
func Next(s State, a Action) (State, bool) {
	if to, ok := transitions[step{s, a}]; ok {
		return to, true
	}
	if a == ActForget && Open(s) {
		return OldForgotten, true
	}
	return s, false
}

// Open reports whether a move in s is open: any known state but cancelled,
// old_deleted and old_forgotten ("" is no move, so not open).
func Open(s State) bool {
	switch s {
	case Copying, Paused, CatchingUp, Freezing, AwaitingApproval, Failed, Cancelling,
		Switched, OldDeleting:
		return true
	}
	return false
}

// BeforeSwitch reports whether a move in s is before the switch, so that
// the source is the storage in use: copying to cancelling.
func BeforeSwitch(s State) bool {
	switch s {
	case Copying, Paused, CatchingUp, Freezing, AwaitingApproval, Failed, Cancelling:
		return true
	}
	return false
}

// Refusal is why a move may not start, or why the old storage may not be
// erased; "" is none. Its value is the API's details.refusal.
type Refusal string

// The refusals.
const (
	RefuseNone              Refusal = ""
	RefuseUnavailable       Refusal = "storage_unavailable"
	RefuseVaultLocked       Refusal = "vault_locked"
	RefuseBackupRunning     Refusal = "backup_running"
	RefuseMoveRunning       Refusal = "move_running"
	RefuseOldKept           Refusal = "old_storage_kept"
	RefuseSameStorage       Refusal = "same_storage"
	RefusePrefixOverlap     Refusal = "prefix_overlap"
	RefusePrefixMissing     Refusal = "prefix_required"
	RefuseOffsite           Refusal = "offsite_overlaps"
	RefuseTargetNotEmpty    Refusal = "target_not_empty"
	RefuseTargetUnreachable Refusal = "target_unreachable"
	RefuseNoSpace           Refusal = "no_space"
	RefuseTooLarge          Refusal = "object_too_large"
	// 1.12.0: a pass of the encryption of the files is open (paused
	// included), and the local disk as a target while the files are
	// encrypted (contract, "Les exclusions").
	RefuseFilesCryptRunning Refusal = "files_crypt_running"
	RefuseFilesEncrypted    Refusal = "files_encrypted"

	// The erase of the old storage (EraseOldVerdict, and the engine's checks
	// before the first Delete: the listing of the old storage, its test Stat). RefuseUnavailable and
	// RefuseBackupRunning above serve there too.
	RefuseBadState          Refusal = "move_bad_state"
	RefuseOldIsCurrent      Refusal = "old_is_current"
	RefuseCurrentIncomplete Refusal = "current_incomplete" // a key the database names is missing or short on the current storage
	RefuseOldInUse          Refusal = "old_in_use"         // an object of the old storage changed after switched_at
	RefuseOldUnreachable    Refusal = "old_unreachable"    // the old storage cannot be built or its test Stat failed
)

// Target is a storage as the decisions see it: never a key.
type Target struct {
	Kind     string // "local" or "s3"
	Endpoint string // S3Identity, normalized (storage.S3Config.Identity)
	Bucket   string
	Prefix   string
}

// same reports whether a and b are the same storage: the same kind and, for
// S3, the same endpoint, bucket and prefix (there is one local storage).
func same(a, b Target) bool {
	if a.Kind != b.Kind {
		return false
	}
	return a.Kind != "s3" || (a.Endpoint == b.Endpoint && a.Bucket == b.Bucket && a.Prefix == b.Prefix)
}

// spaces are the white spaces strings.TrimSpace removes (unicode.IsSpace).
var spaces = []string{" ", "\t", "\n", "\v", "\f", "\r", "\u0085", "\u00a0", "\u1680",
	"\u2000", "\u2001", "\u2002", "\u2003", "\u2004", "\u2005", "\u2006", "\u2007", "\u2008",
	"\u2009", "\u200a", "\u2028", "\u2029", "\u202f", "\u205f", "\u3000"}

// trimBoth removes from both ends of s every leading and trailing string of
// the set.
func trimBoth(s string, set []string) string {
	for again := true; again; {
		again = false
		for _, w := range set {
			for len(s) >= len(w) && s[:len(w)] == w {
				s, again = s[len(w):], true
			}
			for len(s) >= len(w) && s[len(s)-len(w):] == w {
				s, again = s[:len(s)-len(w)], true
			}
		}
	}
	return s
}

// normalizePrefix is storage.NormalizePrefix's rule, written again here as
// this file imports no package of Orrby: the white space and the "/" are
// removed at both ends, then one "/" ends a prefix that is not empty. Two
// prefixes are compared only once normalized: "a" and "/a/" are the same.
func normalizePrefix(p string) string {
	p = trimBoth(trimBoth(p, spaces), []string{"/"})
	if p == "" {
		return ""
	}
	return p + "/"
}

// prefixesOverlap reports whether the objects under the normalized prefixes
// a and b may be the same: one starts the other (an empty prefix overlaps
// every other). storage.PrefixesOverlap's rule, written again here as this
// file imports no package of Orrby.
func prefixesOverlap(a, b string) bool {
	// Normalized here too, with their final "/": "orrby" and "orrby2" are
	// two storages, "a/" and "a/b/" one inside the other (D-6).
	a, b = normalizePrefix(a), normalizePrefix(b)
	return hasPrefix(a, b) || hasPrefix(b, a)
}

func hasPrefix(s, p string) bool { return len(s) >= len(p) && s[:len(p)] == p }

// sameBucketOverlap reports whether two S3 storages share an endpoint and a
// bucket and their prefixes overlap.
func sameBucketOverlap(a, b Target) bool {
	return a.Kind == "s3" && b.Kind == "s3" && a.Endpoint == b.Endpoint && a.Bucket == b.Bucket &&
		prefixesOverlap(a.Prefix, b.Prefix)
}

// Facts is what CanStart judges, read by the API under storageMu.
type Facts struct {
	SourceReady    bool // the current storage's state is ready
	VaultOpen      bool
	BackupRunning  bool
	OpenMove       State // "" when none
	Source, Target Target
	OffsiteOn      bool
	Offsite        Target // the off-site copy's bucket (Kind "s3"), when OffsiteOn
	TargetReached  bool   // local: the folder can be written; S3: the test found no problem
	// TargetEmpty: the target's List found no object (the marker counts);
	// for a target that is the erased old storage of an earlier move of
	// this database: no object the database names, no foreign marker,
	// nothing changed after that move's ended_at.
	TargetEmpty     bool
	FreeBytes       int64 // the target disk's free bytes (local target), -1 otherwise
	NeedBytes       int64 // NeedSpace's answer (local target)
	LargestObject   int64 // the largest size the inventory knows
	TargetMaxObject int64 // storage.S3MaxObjectSize for S3, 0 (none) for local
	// FilesCrypt is the state of the encryption of the files (off,
	// encrypting, on, decrypting; "" counts as off).
	FilesCrypt string
}

// CanStart says whether a move may start: the first refusal of the table
// of refusals (the order of the cases below), or RefuseNone. The prefixes
// are normalized first (normalizePrefix), so that "a/" and "/a/" are the
// same storage.
func CanStart(f Facts) Refusal {
	f.Source.Prefix = normalizePrefix(f.Source.Prefix)
	f.Target.Prefix = normalizePrefix(f.Target.Prefix)
	f.Offsite.Prefix = normalizePrefix(f.Offsite.Prefix)
	switch {
	case Open(f.OpenMove) && BeforeSwitch(f.OpenMove):
		return RefuseMoveRunning
	case f.OpenMove == Switched || f.OpenMove == OldDeleting:
		return RefuseOldKept
	case f.BackupRunning:
		return RefuseBackupRunning
	case f.FilesCrypt == "encrypting" || f.FilesCrypt == "decrypting":
		return RefuseFilesCryptRunning
	case f.FilesCrypt == "on" && f.Target.Kind == "local":
		return RefuseFilesEncrypted
	case !f.SourceReady:
		return RefuseUnavailable
	case !f.VaultOpen:
		return RefuseVaultLocked
	case same(f.Source, f.Target):
		return RefuseSameStorage
	case f.Target.Kind == "s3" && f.Target.Prefix == "":
		return RefusePrefixMissing
	case sameBucketOverlap(f.Source, f.Target):
		return RefusePrefixOverlap
	case f.OffsiteOn && sameBucketOverlap(f.Target, f.Offsite):
		return RefuseOffsite
	case !f.TargetReached:
		return RefuseTargetUnreachable
	case !f.TargetEmpty:
		return RefuseTargetNotEmpty
	case f.Target.Kind == "local" && f.FreeBytes < f.NeedBytes:
		return RefuseNoSpace
	case f.TargetMaxObject > 0 && f.LargestObject > f.TargetMaxObject:
		return RefuseTooLarge
	}
	return RefuseNone
}

// FreezeFacts is what ReadyToFreeze judges.
type FreezeFacts struct {
	MissingObjects int // what the last catch-up pass still found
	MissingBytes   int64
	Passes         int // catch-up passes done since the first full pass
	FreezeTries    int // freezes given up (ErrFreezeTimeout or busy)
}

// FreezeDecision is ReadyToFreeze's answer.
type FreezeDecision int

// The decisions.
const (
	CatchUpAgain FreezeDecision = iota
	FreezeNow
	PauseFreeze // too many freezes given up: paused, reason "freeze_timeout"
)

// The bounds of ReadyToFreeze.
const (
	maxFreezeTries      = 10
	freezeObjects       = 100
	freezeBytes         = 256 << 20
	busyPasses          = 20
	busyFreezeObjects   = 1000
	busyFreezeBytes     = 1 << 30
	spaceMarginOverhead = 1 << 30
)

// ReadyToFreeze says whether the catch-up has left little enough to copy
// under the freeze.
func ReadyToFreeze(f FreezeFacts) FreezeDecision {
	switch {
	case f.FreezeTries >= maxFreezeTries:
		return PauseFreeze
	case f.MissingObjects <= freezeObjects && f.MissingBytes <= freezeBytes:
		return FreezeNow
	case f.Passes >= busyPasses && f.MissingObjects <= busyFreezeObjects && f.MissingBytes <= busyFreezeBytes:
		// A server written to without a pause.
		return FreezeNow
	}
	return CatchUpAgain
}

// NeedSpace is the room a local target needs: the inventory, plus a tenth,
// plus 1 GiB, plus the uploads' reserved bytes. Negative values count as 0;
// the sum stops at math.MaxInt64.
func NeedSpace(inventoryBytes, reservedBytes int64) int64 {
	inventoryBytes, reservedBytes = max(inventoryBytes, 0), max(reservedBytes, 0)
	need := int64(spaceMarginOverhead)
	for _, add := range []int64{inventoryBytes, inventoryBytes / 10, reservedBytes} {
		if need > math.MaxInt64-add {
			return math.MaxInt64
		}
		need += add
	}
	return need
}

// Sample is the progress at one time.
type Sample struct {
	At    time.Time
	Bytes int64 // done_bytes at At
}

// etaWindow is how far back ETA reads the samples; etaMinSpan the least
// span of samples it trusts.
const (
	etaWindow  = time.Minute
	etaMinSpan = 10 * time.Second
)

// ETA is the rate over the samples of the last minute, and the time left
// for totalBytes - doneBytes. ok false with fewer than 10 s of samples or a
// rate of 0; finished (totalBytes <= doneBytes): 0, 0, true.
func ETA(samples []Sample, doneBytes, totalBytes int64, now time.Time) (bytesPerSec float64, left time.Duration, ok bool) {
	if totalBytes <= doneBytes {
		return 0, 0, true
	}
	var first, last Sample
	found := false
	for _, s := range samples {
		if now.Sub(s.At) >= etaWindow {
			continue
		}
		if !found || s.At.Before(first.At) {
			first = s
		}
		if !found || s.At.After(last.At) {
			last = s
		}
		found = true
	}
	span := last.At.Sub(first.At)
	if !found || span < etaMinSpan {
		return 0, 0, false
	}
	rate := float64(last.Bytes-first.Bytes) / span.Seconds()
	if rate <= 0 {
		return 0, 0, false
	}
	secs := float64(totalBytes-doneBytes) / rate
	if secs >= float64(math.MaxInt64)/float64(time.Second) {
		return rate, time.Duration(math.MaxInt64), true
	}
	return rate, time.Duration(secs * float64(time.Second)), true
}

// Side is which storage a problem is on.
type Side int

// The sides.
const (
	SideSource Side = iota
	SideTarget
)

// ProblemKind is what went wrong with one object.
type ProblemKind string

// The kinds of problem.
const (
	ProblemMissing  ProblemKind = "missing"   // not found
	ProblemMismatch ProblemKind = "mismatch"  // sum or size not the database's (source), or short (target)
	ProblemRefused  ProblemKind = "refused"   // the write or read failed (network, 5xx, permission)
	ProblemDiskFull ProblemKind = "disk_full" // ENOSPC on a local target
)

// ProblemFacts is what ProblemVerdict judges.
type ProblemFacts struct {
	Side           Side
	Kind           ProblemKind
	Attempts       int // tries of this object so far, this one included
	FailuresInARow int // objects failed in a row across the workers, this one included
}

// Verdict is ProblemVerdict's answer.
type Verdict int

// The verdicts.
const (
	VerdictRetry Verdict = iota // try the object again (wait 1 s, 4 s, 16 s)
	VerdictList                 // a source problem: list it, go on
	VerdictPause                // general outage or disk full: paused, with the reason
	VerdictFail                 // this object cannot be copied: failed, naming it
)

// The bounds of ProblemVerdict.
const (
	maxAttempts       = 3
	maxFailuresInARow = 20
)

// ProblemVerdict says what to do with an object that could not be copied.
// A source missing or different is never tried again: it will not change.
// A problem of the target is never accepted: the move would lose a file.
func ProblemVerdict(p ProblemFacts) Verdict {
	switch p.Kind {
	case ProblemDiskFull:
		return VerdictPause
	case ProblemRefused:
		switch {
		case p.FailuresInARow > maxFailuresInARow:
			return VerdictPause
		case p.Attempts < maxAttempts:
			return VerdictRetry
		}
		return VerdictFail
	case ProblemMissing, ProblemMismatch:
		switch {
		case p.Side == SideSource:
			return VerdictList
		case p.Attempts < maxAttempts:
			return VerdictRetry
		}
		return VerdictFail
	}
	// A kind this table does not know: stop rather than guess.
	return VerdictFail
}

// approvalMargin is how many source problems may come after an approval
// without asking again.
const approvalMargin = 10

// NeedApproval: the source problems ask for the administrator's approval
// (again): some are listed and none were approved, or more than 10 came
// after the approval.
func NeedApproval(count, accepted int64) bool {
	return count > 0 && (accepted == 0 || count > accepted+approvalMargin)
}

// EraseOldVerdict: may the erase of the old storage start now (before
// old_deleting; the listing checks come after, in the engine). The
// old storage may be the only copy left: nothing is erased while the
// current one is not ready, nor when it is the current one.
func EraseOldVerdict(s State, old, current Target, currentReady, backupRunning bool) Refusal {
	old.Prefix = normalizePrefix(old.Prefix)
	current.Prefix = normalizePrefix(current.Prefix)
	switch {
	case s != Switched:
		return RefuseBadState
	case backupRunning:
		return RefuseBackupRunning
	case !currentReady:
		return RefuseUnavailable
	case same(old, current):
		return RefuseOldIsCurrent
	}
	return RefuseNone
}

// remindEvery is how long an old storage is kept before a reminder, and
// between two reminders.
const remindEvery = 30 * 24 * time.Hour

// RemindOld: the 30 days' reminder of a kept old storage. remindedAt zero
// is "never reminded".
func RemindOld(s State, switchedAt, remindedAt, now time.Time) bool {
	return s == Switched && now.Sub(switchedAt) >= remindEvery &&
		(remindedAt.IsZero() || now.Sub(remindedAt) >= remindEvery)
}
