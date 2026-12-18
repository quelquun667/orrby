package filecrypt

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
)

var allStates = []State{StateOff, StateEncrypting, StateOn, StateDecrypting}

// The 20 cells of the table.
func TestReadPolicy(t *testing.T) {
	type cell struct {
		r   Read
		err error
	}
	asIs, dec := cell{ReadAsIs, nil}, cell{ReadDecrypt, nil}
	refuse := func(err error) cell { return cell{ReadRefuse, err} }
	mixed := []cell{asIs, dec, refuse(ErrUnknownKey), refuse(ErrKeyLocked), refuse(ErrDamaged)}
	want := map[State][]cell{ // Plain, Ours, UnknownKey, Locked, Damaged
		StateOff:        {asIs, asIs, asIs, asIs, asIs},
		StateEncrypting: mixed,
		StateOn:         {refuse(ErrNotOurs), dec, refuse(ErrUnknownKey), refuse(ErrKeyLocked), refuse(ErrDamaged)},
		StateDecrypting: mixed,
	}
	for _, s := range allStates {
		for c, w := range want[s] {
			r, err := ReadPolicy(s, Class(c))
			if r != w.r || !errors.Is(err, w.err) || (w.err == nil) != (err == nil) {
				t.Errorf("ReadPolicy(%s, %d) = %d, %v; want %d, %v", s, c, r, err, w.r, w.err)
			}
		}
	}
}

func TestWriteMode(t *testing.T) {
	for s, want := range map[State]Write{
		StateOff: WritePlain, StateEncrypting: WriteEncrypt, StateOn: WriteEncrypt, StateDecrypting: WritePlain,
	} {
		if got := WriteMode(s); got != want {
			t.Errorf("WriteMode(%s) = %d, want %d", s, got, want)
		}
	}
	defer func() {
		if recover() == nil {
			t.Error("WriteMode of an unknown state did not panic")
		}
	}()
	WriteMode("other")
}

// The 12 cells of the table of the pass.
func TestPassDecision(t *testing.T) {
	const cur = "aaaaaaaaaaaaaaaa"
	type out struct {
		a Action
		p ProblemKind
	}
	kinds := []Kind{
		{Class: Plain}, {Class: Ours, KeyID: cur}, {Class: Ours, KeyID: "bbbbbbbbbbbbbbbb"},
		{Class: UnknownKey, KeyID: "cccccccccccccccc"}, {Class: Locked, KeyID: cur}, {Class: Damaged},
	}
	want := map[State][]out{
		StateEncrypting: {{ActRewrite, ""}, {ActDone, ""}, {ActRewrite, ""}, {ActProblem, ProblemUnknownKey}, {ActPauseKeyLocked, ""}, {ActProblem, ProblemDamaged}},
		StateDecrypting: {{ActDone, ""}, {ActRewrite, ""}, {ActRewrite, ""}, {ActProblem, ProblemUnknownKey}, {ActPauseKeyLocked, ""}, {ActProblem, ProblemDamaged}},
	}
	for s, row := range want {
		for i, w := range row {
			a, p := PassDecision(s, kinds[i], cur)
			if a != w.a || p != w.p {
				t.Errorf("PassDecision(%s, %+v) = %d, %q; want %d, %q", s, kinds[i], a, p, w.a, w.p)
			}
		}
	}
	for _, s := range []State{StateOff, StateOn} {
		for _, k := range kinds {
			if a, p := PassDecision(s, k, cur); a != ActDone || p != "" {
				t.Errorf("PassDecision(%s, %+v) = %d, %q: outside a pass nothing is touched", s, k, a, p)
			}
		}
	}
}

// The 18 lines: 3 versionings that count × canDelete × 3 version ids, and
// the others never.
func TestVersionAction(t *testing.T) {
	for _, v := range []Versioning{VersioningEnabled, VersioningSuspended, VersioningOff, VersioningUnknown} {
		for _, can := range []bool{true, false} {
			for _, id := range []string{"", "null", "3HL4kqtJlcpXroDTDmJ+rmSpXd3dIbrHY"} {
				want := (v == VersioningEnabled || v == VersioningSuspended) && can && id == "3HL4kqtJlcpXroDTDmJ+rmSpXd3dIbrHY"
				if got := VersionAction(v, id, can); got != want {
					t.Errorf("VersionAction(%s, %q, %v) = %v, want %v", v, id, can, got, want)
				}
			}
		}
	}
}

func TestWarnings(t *testing.T) {
	quiet := Guards{Versioning: VersioningOff, ObjectLock: SettingOff, Replication: SettingOff}
	if w := Warnings(quiet, "", false); w == nil || len(w) != 0 {
		t.Fatalf("no warning: %#v", w)
	}
	if w := Warnings(quiet, "local", false); len(w) != 0 {
		t.Fatalf("a local old storage: %v", w)
	}
	for _, c := range []struct {
		g       Guards
		old     string
		offsite bool
		want    []Warning
	}{
		{Guards{Versioning: VersioningEnabled, ObjectLock: SettingOff, Replication: SettingOff, CanDeleteVersions: true}, "", false, []Warning{WarnVersionsHistory}},
		{Guards{Versioning: VersioningSuspended, ObjectLock: SettingOff, Replication: SettingOff}, "", false, []Warning{WarnVersionsKept, WarnVersionsHistory}},
		{Guards{Versioning: VersioningUnknown, ObjectLock: SettingOff, Replication: SettingOff}, "", false, []Warning{WarnVersionsUnknown}},
		{Guards{Versioning: VersioningOff, ObjectLock: SettingOn, Replication: SettingOff}, "", false, []Warning{WarnObjectLock}},
		{Guards{Versioning: VersioningOff, ObjectLock: SettingUnknown, Replication: SettingOff}, "", false, []Warning{WarnObjectLock}},
		{Guards{Versioning: VersioningOff, ObjectLock: SettingOff, Replication: SettingOn}, "", false, []Warning{WarnReplication}},
		{Guards{Versioning: VersioningOff, ObjectLock: SettingOff, Replication: SettingUnknown}, "", false, []Warning{WarnReplication}},
		{quiet, "s3", false, []Warning{WarnOldStoragePlain}},
		{quiet, "", true, []Warning{WarnOffsiteUnprotected}},
		{Guards{Versioning: VersioningEnabled, ObjectLock: SettingOn, Replication: SettingOn}, "s3", true, []Warning{
			"versions_kept", "versions_history", "object_lock", "replication", "old_storage_plain", "offsite_unprotected"}},
		{Guards{Versioning: VersioningUnknown, ObjectLock: SettingUnknown, Replication: SettingUnknown}, "s3", true, []Warning{
			"versions_unknown", "object_lock", "replication", "old_storage_plain", "offsite_unprotected"}},
	} {
		if got := Warnings(c.g, c.old, c.offsite); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Warnings(%+v, %q, %v) = %v, want %v", c.g, c.old, c.offsite, got, c.want)
		}
	}
}

// TestNext: one case per line of the table (the number in the name).
func TestNext(t *testing.T) {
	off := Status{State: StateOff}
	ready := Status{State: StateOff, KeyPending: true, KeyShown: true}
	enc := Status{State: StateEncrypting, KeyPending: true, KeyShown: true}
	dec := Status{State: StateDecrypting, KeyPending: true, KeyShown: true}
	on := Status{State: StateOn, KeyPending: true, KeyShown: true}
	paused := func(s Status, r PauseReason) Status { s.Paused, s.Reason = true, r; return s }
	goodStart := Event{Kind: EvStart, Stored: true}
	ev := func(k EventKind) Event { return Event{Kind: k} }
	with := func(e Event, f func(*Event)) Event { f(&e); return e }

	for _, c := range []struct {
		line string
		st   Status
		ev   Event
		want Status
		err  error
	}{
		{"1", Status{State: StateOff, KeyShown: true}, goodStart, Status{}, RefuseFilesKeyNone},
		{"2", Status{State: StateOff, KeyPending: true}, goodStart, Status{}, RefuseRecoveryNotDownloaded},
		{"3", ready, ev(EvStart), Status{}, RefuseRecoveryNotStored},
		{"4", ready, with(goodStart, func(e *Event) { e.Warnings = 2 }), Status{}, RefusePlainNotAccepted},
		{"4 accepted", ready, with(goodStart, func(e *Event) { e.Warnings = 2; e.AcceptPlain = true }), enc, nil},
		{"5", ready, with(goodStart, func(e *Event) { e.Local = true }), Status{}, RefuseLocalStorage},
		{"6 start", ready, with(goodStart, func(e *Event) { e.Move = true }), Status{}, RefuseStorageMoveRunning},
		{"6 disable", on, Event{Kind: EvDisable, Move: true}, Status{}, RefuseStorageMoveRunning},
		{"7 start", ready, with(goodStart, func(e *Event) { e.Restore = true }), Status{}, RefuseRestoreRunning},
		{"7 disable", on, Event{Kind: EvDisable, Restore: true}, Status{}, RefuseRestoreRunning},
		{"8", ready, goodStart, enc, nil},
		{"9 start encrypting", enc, goodStart, Status{}, RefuseFilesCryptRunning},
		{"9 disable decrypting", dec, ev(EvDisable), Status{}, RefuseFilesCryptRunning},
		{"9 disable encrypting paused admin", paused(enc, PauseAdmin), ev(EvDisable), Status{}, RefuseFilesCryptRunning},
		{"9 disable encrypting paused service_down", paused(enc, PauseServiceDown), ev(EvDisable), Status{}, RefuseFilesCryptRunning},
		{"9 start encrypting paused problems", paused(enc, PauseProblems), goodStart, Status{}, RefuseFilesCryptRunning},
		{"9a", paused(enc, PauseProblems), ev(EvDisable), dec, nil},
		{"9b", paused(dec, PauseProblems), goodStart, enc, nil},
		{"9b not stored", paused(dec, PauseProblems), ev(EvStart), Status{}, RefuseRecoveryNotStored},
		{"9b warnings", paused(dec, PauseProblems), with(goodStart, func(e *Event) { e.Warnings = 1 }), Status{}, RefusePlainNotAccepted},
		{"9b not paused", dec, goodStart, Status{}, RefuseFilesCryptRunning},
		{"9b paused admin", paused(dec, PauseAdmin), goodStart, Status{}, RefuseFilesCryptRunning},
		{"9b paused service_down", paused(dec, PauseServiceDown), goodStart, Status{}, RefuseFilesCryptRunning},
		{"9b paused key_locked", paused(dec, PauseKeyLocked), goodStart, Status{}, RefuseFilesCryptRunning},
		{"10", on, ev(EvDisable), dec, nil},
		{"11", off, ev(EvDisable), Status{}, RefuseFilesCryptOff},
		{"start in on", on, goodStart, Status{}, RefuseNotAllowed},
		{"12 encrypting", enc, ev(EvPause), paused(enc, PauseAdmin), nil},
		{"12 decrypting", dec, ev(EvPause), paused(dec, PauseAdmin), nil},
		{"12 already paused", paused(enc, PauseServiceDown), ev(EvPause), Status{}, RefuseNotRunning},
		{"12 on", on, ev(EvPause), Status{}, RefuseNotRunning},
		{"13", paused(enc, PauseAdmin), ev(EvResume), enc, nil},
		{"13 problems cleared", paused(dec, PauseProblems), ev(EvResume), dec, nil},
		{"13 problems left", paused(enc, PauseProblems), Event{Kind: EvResume, Blocking: 1}, Status{}, RefuseProblemsLeft},
		{"14", enc, ev(EvResume), Status{}, RefuseNotPaused},
		{"14 off", off, ev(EvResume), Status{}, RefuseNotPaused},
		{"15 service_down", enc, Event{Kind: EvAutoPause, Reason: PauseServiceDown}, paused(enc, PauseServiceDown), nil},
		{"15 key_locked", dec, Event{Kind: EvAutoPause, Reason: PauseKeyLocked}, paused(dec, PauseKeyLocked), nil},
		{"15 problems", enc, Event{Kind: EvAutoPause, Reason: PauseProblems}, paused(enc, PauseProblems), nil},
		{"15 admin is not automatic", enc, Event{Kind: EvAutoPause, Reason: PauseAdmin}, Status{}, RefuseNotAllowed},
		{"15 on", on, Event{Kind: EvAutoPause, Reason: PauseServiceDown}, Status{}, RefuseNotRunning},
		{"16", paused(enc, PauseProblems), ev(EvRetry), enc, nil},
		{"16 paused admin", paused(enc, PauseAdmin), ev(EvRetry), Status{}, RefuseNotPaused},
		{"16 not paused", enc, ev(EvRetry), Status{}, RefuseNotPaused},
		{"17", enc, ev(EvPassDone), on, nil},
		{"18", enc, Event{Kind: EvPassDone, Blocking: 1}, paused(enc, PauseProblems), nil},
		{"19", dec, ev(EvPassDone), off, nil},
		{"20 blocking", dec, Event{Kind: EvPassDone, Blocking: 2}, paused(dec, PauseProblems), nil},
		{"20 unapproved", dec, Event{Kind: EvPassDone, Unapproved: 1}, paused(dec, PauseProblems), nil},
		{"pass_done while paused", paused(enc, PauseAdmin), ev(EvPassDone), Status{}, RefuseNotRunning},
		{"21", paused(dec, PauseProblems), ev(EvApprove), paused(dec, PauseProblems), nil},
		{"22", paused(enc, PauseProblems), ev(EvApprove), Status{}, RefuseNotAllowed},
		{"22 on", on, ev(EvApprove), Status{}, RefuseNotAllowed},
		{"23 on", on, ev(EvVaultReset), Status{}, RefuseFilesEncrypted},
		{"23 encrypting", enc, ev(EvVaultReset), Status{}, RefuseFilesEncrypted},
		{"23 decrypting", paused(dec, PauseAdmin), ev(EvVaultReset), Status{}, RefuseFilesEncrypted},
		{"23 with the recovery key", on, Event{Kind: EvVaultReset, RecoveryKey: true}, on, nil},
		{"24", ready, ev(EvVaultReset), off, nil},
		{"25", on, ev(EvMoveToLocal), Status{}, RefuseFilesEncrypted},
		{"25 off", ready, ev(EvMoveToLocal), ready, nil},
		{"26 encrypting", enc, ev(EvMoveStart), Status{}, RefuseFilesCryptRunning},
		{"26 decrypting paused", paused(dec, PauseAdmin), ev(EvMoveStart), Status{}, RefuseFilesCryptRunning},
		{"26 to local", enc, ev(EvMoveToLocal), Status{}, RefuseFilesCryptRunning},
		{"27 off", off, ev(EvMoveStart), off, nil},
		{"27 on", on, ev(EvMoveStart), on, nil},
		{"28", paused(enc, PauseServiceDown), ev(EvBoot), paused(enc, PauseServiceDown), nil},
		{"29 encrypting", enc, ev(EvEraseOld), Status{}, RefuseFilesCryptRunning},
		{"29 decrypting paused", paused(dec, PauseProblems), ev(EvEraseOld), Status{}, RefuseFilesCryptRunning},
		{"30 off", off, ev(EvEraseOld), off, nil},
		{"30 on", on, ev(EvEraseOld), on, nil},
	} {
		got, err := Next(c.st, c.ev)
		if !errors.Is(err, c.err) || (c.err == nil && got != c.want) {
			t.Errorf("line %s: Next(%+v, %+v) = %+v, %v; want %+v, %v", c.line, c.st, c.ev, got, err, c.want, c.err)
		}
		if err != nil && got != c.st {
			t.Errorf("line %s: a refusal changed the status: %+v", c.line, got)
		}
	}

	// The order of the refusals of a start that has them all: 5 > 6 > 7 > 1 > 2 > 3 > 4.
	e := Event{Kind: EvStart, Warnings: 1, Move: true, Restore: true, Local: true}
	st := off
	for _, want := range []Refusal{RefuseLocalStorage, RefuseStorageMoveRunning, RefuseRestoreRunning,
		RefuseFilesKeyNone, RefuseRecoveryNotDownloaded, RefuseRecoveryNotStored, RefusePlainNotAccepted} {
		_, err := Next(st, e)
		if !errors.Is(err, want) {
			t.Fatalf("order: %v, want %v", err, want)
		}
		switch want {
		case RefuseLocalStorage:
			e.Local = false
		case RefuseStorageMoveRunning:
			e.Move = false
		case RefuseRestoreRunning:
			e.Restore = false
		case RefuseFilesKeyNone:
			st.KeyPending = true
		case RefuseRecoveryNotDownloaded:
			st.KeyShown = true
		case RefuseRecoveryNotStored:
			e.Stored = true
		}
	}
	if got, err := Next(st, with(e, func(e *Event) { e.AcceptPlain = true })); err != nil || got != enc {
		t.Fatalf("all refusals lifted: %+v, %v", got, err)
	}
	if fmt.Sprint(RefuseFilesKeyNone) != "files_key_none" {
		t.Fatal("a refusal's text is its API code")
	}
}
