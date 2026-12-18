package filecrypt

// The pure decisions of the encryption of the files: what a read, a write
// and the pass do in each state, and which requests the state allows. No
// input or output: the server and the engine only plug them in.

// State is the state of the files of the managed storage (files_crypt.state).
type State string

// The states.
const (
	StateOff        State = "off"        // nothing encrypted
	StateEncrypting State = "encrypting" // new writes encrypted, the pass encrypts the rest
	StateOn         State = "on"         // every object encrypted
	StateDecrypting State = "decrypting" // new writes in the clear, the pass decrypts the rest
)

// Read is what a read does with an object.
type Read int

// The reads.
const (
	ReadAsIs    Read = iota // the bytes as stored
	ReadDecrypt             // through Open
	ReadRefuse              // an error
)

// ReadPolicy says how to read an object of class c in state s; the error
// for ReadRefuse. In state off the class is never computed (R10): the off
// line only covers a call made anyway.
func ReadPolicy(s State, c Class) (Read, error) {
	if s == StateOff {
		return ReadAsIs, nil
	}
	switch c {
	case Plain:
		if s == StateOn {
			return ReadRefuse, ErrNotOurs
		}
		return ReadAsIs, nil
	case Ours:
		return ReadDecrypt, nil
	case UnknownKey:
		return ReadRefuse, ErrUnknownKey
	case Locked:
		return ReadRefuse, ErrKeyLocked
	default:
		return ReadRefuse, ErrDamaged
	}
}

// Write is the form of a new object.
type Write int

// The forms.
const (
	WritePlain Write = iota
	WriteEncrypt
)

// WriteMode is the form of the objects written in state s (R3). An
// unknown state is a bug: it panics rather than write in the clear.
func WriteMode(s State) Write {
	switch s {
	case StateEncrypting, StateOn:
		return WriteEncrypt
	case StateOff, StateDecrypting:
		return WritePlain
	}
	panic("filecrypt: unknown state " + string(s))
}

// Action is what the pass does with one object.
type Action int

// The actions.
const (
	ActDone           Action = iota // already in the target form: noted done
	ActRewrite                      // rewritten in the target form
	ActProblem                      // noted as a problem, left as it is
	ActPauseKeyLocked               // the pass pauses: the ring is locked
)

// ProblemKind is the kind of a problem of the pass (files_crypt_problems.kind).
type ProblemKind string

// The kinds of problems; ProblemNone with an action other than ActProblem.
const (
	ProblemNone          ProblemKind = ""
	ProblemMissing       ProblemKind = "missing"
	ProblemDamaged       ProblemKind = "damaged"
	ProblemUnknownKey    ProblemKind = "unknown_key"
	ProblemMismatch      ProblemKind = "mismatch"
	ProblemReadFailed    ProblemKind = "read_failed"
	ProblemForeignHeader ProblemKind = "foreign_header"
)

// PassDecision is the table of the pass (step 2) for an object of kind k
// when the ring's current key is currentID. Step 2b (a person's file that
// looks like ours) is decided by the engine after the read. Outside the
// states of a pass, nothing is touched: ActDone.
func PassDecision(s State, k Kind, currentID string) (Action, ProblemKind) {
	if s != StateEncrypting && s != StateDecrypting {
		return ActDone, ProblemNone
	}
	switch k.Class {
	case Locked:
		return ActPauseKeyLocked, ProblemNone
	case UnknownKey:
		return ActProblem, ProblemUnknownKey
	case Damaged:
		return ActProblem, ProblemDamaged
	case Plain:
		if s == StateEncrypting {
			return ActRewrite, ProblemNone
		}
		return ActDone, ProblemNone
	}
	// Ours.
	if s == StateEncrypting && k.KeyID == currentID {
		return ActDone, ProblemNone
	}
	return ActRewrite, ProblemNone
}

// Versioning is the versioning of a bucket.
type Versioning string

// The versionings.
const (
	VersioningEnabled   Versioning = "enabled"
	VersioningSuspended Versioning = "suspended"
	VersioningOff       Versioning = "off"
	VersioningUnknown   Versioning = "unknown" // the service refused to say, or failed
)

// Setting is a bucket setting: object lock, replication.
type Setting string

// The settings.
const (
	SettingOn      Setting = "on"
	SettingOff     Setting = "off"
	SettingUnknown Setting = "unknown"
)

// Guards is what a bucket keeps of the objects it replaces (V1);
// storage.BucketGuards is this type.
type Guards struct {
	Versioning  Versioning
	ObjectLock  Setting
	Replication Setting
	// CanDeleteVersions is only probed when the versioning is enabled or
	// suspended.
	CanDeleteVersions bool
}

func versioned(v Versioning) bool { return v == VersioningEnabled || v == VersioningSuspended }

// VersionAction says whether the pass deletes the version it replaced:
// only in a versioned bucket that lets it, and never the "null" version
// (in suspension the copy has already replaced it) nor no version.
func VersionAction(versioning Versioning, versionID string, canDelete bool) bool {
	return versioned(versioning) && canDelete && versionID != "" && versionID != "null"
}

// Warning is a warning of the activation window.
type Warning string

// The warnings, in their fixed order.
const (
	WarnVersionsKept       Warning = "versions_kept"
	WarnVersionsHistory    Warning = "versions_history"
	WarnVersionsUnknown    Warning = "versions_unknown"
	WarnObjectLock         Warning = "object_lock"
	WarnReplication        Warning = "replication"
	WarnOldStoragePlain    Warning = "old_storage_plain"
	WarnOffsiteUnprotected Warning = "offsite_unprotected"
)

// Warnings lists what stays in the clear outside Orrby's reach once the
// files are encrypted (V1, V2): oldKind is the old storage's kind
// (storage.SettingOldKind, "" for none). Never nil.
func Warnings(g Guards, oldKind string, offsiteUnprotected bool) []Warning {
	w := []Warning{}
	if versioned(g.Versioning) && !g.CanDeleteVersions {
		w = append(w, WarnVersionsKept)
	}
	if versioned(g.Versioning) {
		w = append(w, WarnVersionsHistory)
	}
	if g.Versioning == VersioningUnknown {
		w = append(w, WarnVersionsUnknown)
	}
	if g.ObjectLock == SettingOn || g.ObjectLock == SettingUnknown {
		w = append(w, WarnObjectLock)
	}
	if g.Replication == SettingOn || g.Replication == SettingUnknown {
		w = append(w, WarnReplication)
	}
	if oldKind == "s3" {
		w = append(w, WarnOldStoragePlain)
	}
	if offsiteUnprotected {
		w = append(w, WarnOffsiteUnprotected)
	}
	return w
}

// PauseReason is why a pass is paused (files_crypt.pause_reason).
type PauseReason string

// The reasons.
const (
	PauseNone        PauseReason = ""
	PauseAdmin       PauseReason = "admin"
	PauseServiceDown PauseReason = "service_down"
	PauseKeyLocked   PauseReason = "key_locked"
	PauseProblems    PauseReason = "problems"
)

// Status is the state Next decides from.
type Status struct {
	State  State
	Paused bool
	Reason PauseReason
	// KeyPending: a key is made (files_crypt.key_id set).
	KeyPending bool
	// KeyShown: the recovery key of that key was given out at least once.
	KeyShown bool
}

// EventKind is a request or an event of the pass.
type EventKind string

// The events.
const (
	EvStart       EventKind = "start"
	EvDisable     EventKind = "disable"
	EvPause       EventKind = "pause"
	EvResume      EventKind = "resume"
	EvAutoPause   EventKind = "auto_pause"
	EvRetry       EventKind = "retry"
	EvPassDone    EventKind = "pass_done"
	EvApprove     EventKind = "approve"
	EvVaultReset  EventKind = "vault_reset"
	EvMoveToLocal EventKind = "move_to_local"
	EvMoveStart   EventKind = "move_start"
	EvBoot        EventKind = "boot"
	EvEraseOld    EventKind = "erase_old"
)

// Event is what happens.
type Event struct {
	Kind EventKind
	// start: the recovery key is stored away from the server (keyStored),
	// and the copies left in the clear are accepted (acceptPlainCopies).
	Stored, AcceptPlain bool
	// Warnings: how many warnings Warnings gives.
	Warnings int
	// Move: a storage move is open; Restore: a restore runs; Local: the
	// managed storage is the local disk.
	Move, Restore, Local bool
	// Blocking: problems mismatch and read_failed; Unapproved: problems
	// damaged, unknown_key and foreign_header not approved (decrypting).
	Blocking, Unapproved int64
	// Reason: the reason of an auto_pause.
	Reason PauseReason
	// RecoveryKey: a vault_reset comes with the recovery key.
	RecoveryKey bool
}

// Refusal is a request Next refuses; its text is the API error code.
type Refusal string

func (r Refusal) Error() string { return string(r) }

// The refusals of Next.
const (
	RefuseFilesKeyNone          Refusal = "files_key_none"
	RefuseRecoveryNotDownloaded Refusal = "recovery_not_downloaded"
	RefuseRecoveryNotStored     Refusal = "recovery_not_stored"
	RefusePlainNotAccepted      Refusal = "plain_copies_not_accepted"
	RefuseLocalStorage          Refusal = "local_storage"
	RefuseStorageMoveRunning    Refusal = "storage_move_running"
	RefuseRestoreRunning        Refusal = "restore_running"
	RefuseFilesCryptRunning     Refusal = "files_crypt_running"
	RefuseFilesCryptOff         Refusal = "files_crypt_off"
	RefuseNotRunning            Refusal = "not_running"
	RefuseNotPaused             Refusal = "not_paused"
	RefuseProblemsLeft          Refusal = "problems_left"
	RefuseNotAllowed            Refusal = "not_allowed"
	RefuseFilesEncrypted        Refusal = "files_encrypted"
)

func inPass(s State) bool { return s == StateEncrypting || s == StateDecrypting }

// Next is the state machine of the encryption (the table of the
// contract, lines 1 to 30): the status after ev, or the refusal.
func Next(st Status, ev Event) (Status, error) {
	switch ev.Kind {
	case EvStart, EvDisable:
		return nextStartDisable(st, ev)
	case EvPause:
		if !inPass(st.State) || st.Paused {
			return st, RefuseNotRunning // 12
		}
		st.Paused, st.Reason = true, PauseAdmin
		return st, nil
	case EvResume:
		if !inPass(st.State) || !st.Paused {
			return st, RefuseNotPaused // 14
		}
		if st.Reason == PauseProblems && ev.Blocking > 0 {
			return st, RefuseProblemsLeft // 13
		}
		st.Paused, st.Reason = false, PauseNone
		return st, nil
	case EvAutoPause:
		switch {
		case !inPass(st.State):
			return st, RefuseNotRunning
		case ev.Reason != PauseServiceDown && ev.Reason != PauseKeyLocked && ev.Reason != PauseProblems:
			return st, RefuseNotAllowed
		}
		st.Paused, st.Reason = true, ev.Reason // 15
		return st, nil
	case EvRetry:
		if !inPass(st.State) || !st.Paused || st.Reason != PauseProblems {
			return st, RefuseNotPaused
		}
		st.Paused, st.Reason = false, PauseNone // 16
		return st, nil
	case EvPassDone:
		return nextPassDone(st, ev)
	case EvApprove:
		if st.State != StateDecrypting || !st.Paused || st.Reason != PauseProblems {
			return st, RefuseNotAllowed // 22
		}
		return st, nil // 21: the engine forgets the unapproved problems
	case EvVaultReset:
		if st.State == StateOff {
			st.KeyPending, st.KeyShown = false, false // 24
			return st, nil
		}
		if !ev.RecoveryKey {
			return st, RefuseFilesEncrypted // 23
		}
		return st, nil
	case EvMoveToLocal, EvMoveStart:
		if inPass(st.State) {
			return st, RefuseFilesCryptRunning // 26
		}
		if ev.Kind == EvMoveToLocal && st.State == StateOn {
			return st, RefuseFilesEncrypted // 25
		}
		return st, nil // 27
	case EvEraseOld:
		if inPass(st.State) {
			return st, RefuseFilesCryptRunning // 29
		}
		return st, nil // 30
	case EvBoot:
		return st, nil // 28
	}
	return st, RefuseNotAllowed
}

func nextStartDisable(st Status, ev Event) (Status, error) {
	start := ev.Kind == EvStart
	if start && st.State == StateOff && ev.Local {
		return st, RefuseLocalStorage // 5
	}
	if ev.Move {
		return st, RefuseStorageMoveRunning // 6
	}
	if ev.Restore {
		return st, RefuseRestoreRunning // 7
	}
	problems := st.Paused && st.Reason == PauseProblems
	switch {
	case st.State == StateOff && start:
		switch {
		case !st.KeyPending:
			return st, RefuseFilesKeyNone // 1
		case !st.KeyShown:
			return st, RefuseRecoveryNotDownloaded // 2
		}
		if err := startChecks(ev); err != nil {
			return st, err // 3, 4
		}
		return Status{State: StateEncrypting, KeyPending: true, KeyShown: true}, nil // 8
	case st.State == StateOff:
		return st, RefuseFilesCryptOff // 11
	case st.State == StateEncrypting && !start && problems:
		st.State, st.Paused, st.Reason = StateDecrypting, false, PauseNone // 9a
		return st, nil
	case st.State == StateDecrypting && start && problems:
		if err := startChecks(ev); err != nil {
			return st, err
		}
		st.State, st.Paused, st.Reason = StateEncrypting, false, PauseNone // 9b
		return st, nil
	case inPass(st.State):
		return st, RefuseFilesCryptRunning // 9
	case !start: // on
		st.State = StateDecrypting // 10
		return st, nil
	}
	return st, RefuseNotAllowed // start in state on
}

// startChecks are lines 3 and 4: the recovery key stored away, the copies
// in the clear accepted.
func startChecks(ev Event) error {
	if !ev.Stored {
		return RefuseRecoveryNotStored
	}
	if ev.Warnings > 0 && !ev.AcceptPlain {
		return RefusePlainNotAccepted
	}
	return nil
}

func nextPassDone(st Status, ev Event) (Status, error) {
	if !inPass(st.State) || st.Paused {
		return st, RefuseNotRunning
	}
	switch {
	case st.State == StateEncrypting && ev.Blocking == 0:
		st.State = StateOn // 17
	case st.State == StateDecrypting && ev.Blocking == 0 && ev.Unapproved == 0:
		return Status{State: StateOff}, nil // 19: the key is forgotten
	default:
		st.Paused, st.Reason = true, PauseProblems // 18, 20
	}
	return st, nil
}
