package audit

import (
	"errors"
	"slices"
	"testing"
	"time"
)

// The actions of the encryption of the files (1.12.0): each keeps to its
// detail keys and words, and none ever takes a key, a salt or a recovery
// key (R2).
func TestCheckFilesCryptActions(t *testing.T) {
	ev := func(a Action, d map[string]any) Event {
		return Event{At: time.Unix(1, 0), Actor: Actor{ID: 1, Name: "alex"}, Action: a,
			Target: Target{Kind: TargetStorage}, Details: d}
	}
	ten := []Action{StorageFilesEncryptionStarted, StorageFilesDecryptionStarted, StorageFilesCryptPaused,
		StorageFilesCryptResumed, StorageFilesEncryptionFinished, StorageFilesDecryptionFinished,
		StorageFilesCryptProblemsApproved, StorageFilesKeyExported, StorageFilesKeyImported, StorageFilesKeyRefused}
	for _, a := range ten {
		if !slices.Contains(Actions, a) {
			t.Errorf("%s is not in Actions", a)
		}
		if _, ok := filesCryptDetails[a]; !ok {
			t.Errorf("%s has no list of details", a)
		}
	}
	if len(filesCryptDetails) != 10 {
		t.Errorf("%d actions with details, want 10", len(filesCryptDetails))
	}
	const id = "9e4d0b08ef4dbef7"
	good := []Event{
		ev(StorageFilesEncryptionStarted, map[string]any{"objects": 12, "bytes": int64(1 << 40), "versioning": "enabled", "warnings": 2}),
		ev(StorageFilesEncryptionStarted, map[string]any{"objects": 0, "bytes": 0, "versioning": "unknown", "warnings": 0}),
		ev(StorageFilesDecryptionStarted, map[string]any{"objects": 3, "bytes": 30}),
		ev(StorageFilesCryptPaused, map[string]any{"direction": "encrypt", "reason": "service_down"}),
		ev(StorageFilesCryptPaused, map[string]any{"direction": "decrypt", "reason": "problems"}),
		ev(StorageFilesCryptResumed, map[string]any{"direction": "encrypt", "by": "boot"}),
		ev(StorageFilesCryptResumed, map[string]any{"direction": "decrypt", "by": "admin"}),
		ev(StorageFilesEncryptionFinished, map[string]any{"objects": 9, "bytes": 660, "problems": 0, "seconds": 61.5,
			"versionsRemoved": 9, "versionsKept": 0}),
		ev(StorageFilesDecryptionFinished, map[string]any{"objects": 9, "bytes": 660, "problems": 1, "seconds": 2,
			"approved": 1, "reason": ""}),
		ev(StorageFilesDecryptionFinished, map[string]any{"reason": "restored_to_local"}),
		ev(StorageFilesCryptProblemsApproved, map[string]any{"problems": 4}),
		ev(StorageFilesKeyExported, map[string]any{"keyId": id, "by": "admin"}),
		ev(StorageFilesKeyExported, map[string]any{"keyId": id, "by": "command"}),
		ev(StorageFilesKeyExported, map[string]any{"keyId": id, "by": "setup"}),
		ev(StorageFilesKeyImported, map[string]any{"keyId": id}),
		ev(StorageFilesKeyRefused, map[string]any{"reason": "files_encrypted", "by": "command"}),
		ev(StorageFilesKeyRefused, map[string]any{"reason": "recovery_key_mismatch", "by": "admin"}),
		ev(StorageFilesKeyRefused, map[string]any{"reason": "recovery_key_invalid"}),
	}
	for _, e := range good {
		if err := Check(e); err != nil {
			t.Errorf("%s %v: %v", e.Action, e.Details, err)
		}
	}
	const recovery = "ORRBY-FILES-KEY-1-AAAQ-EAYE-AUDA-OCAJ-BIFQ-YDIO-B4IB-CEQT-CQKR-MFYY-DENB-WHA5-DYP2-JCVF-DE"
	bad := []struct {
		e    Event
		want error
	}{
		// Never a key, whatever the action.
		{ev(StorageFilesKeyExported, map[string]any{"keyId": id, "key": "0f8fad5b-d9cb-469f-a165-70867728950e"}), ErrDetailKey},
		{ev(StorageFilesKeyImported, map[string]any{"keyId": id, "recoveryKey": recovery}), ErrDetailKey},
		{ev(StorageFilesKeyRefused, map[string]any{"reason": "files_encrypted", "recoveryKey": recovery}), ErrDetailKey},
		{ev(StorageFilesEncryptionStarted, map[string]any{"key": "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"}), ErrDetailKey},
		// A key's id is a fingerprint, nothing else.
		{ev(StorageFilesKeyExported, map[string]any{"keyId": recovery}), ErrDetailValue},
		{ev(StorageFilesKeyImported, map[string]any{"keyId": "9E4D0B08EF4DBEF7"}), ErrDetailValue},
		{ev(StorageFilesKeyImported, map[string]any{"keyId": id + "00"}), ErrDetailValue},
		// Details of another action, or of the move.
		{ev(StorageFilesDecryptionStarted, map[string]any{"versioning": "off"}), ErrDetailKey},
		{ev(StorageFilesCryptProblemsApproved, map[string]any{"from": "s3"}), ErrDetailKey},
		// Words only.
		{ev(StorageFilesEncryptionStarted, map[string]any{"versioning": "maybe"}), ErrDetailValue},
		{ev(StorageFilesCryptPaused, map[string]any{"direction": "up"}), ErrDetailValue},
		{ev(StorageFilesCryptPaused, map[string]any{"reason": "outage"}), ErrDetailValue},
		{ev(StorageFilesCryptResumed, map[string]any{"by": "command"}), ErrDetailValue},
		{ev(StorageFilesDecryptionFinished, map[string]any{"reason": "report.pdf"}), ErrDetailValue},
		{ev(StorageFilesKeyExported, map[string]any{"keyId": id, "by": "someone"}), ErrDetailValue},
		{ev(StorageFilesKeyRefused, map[string]any{"reason": "a free text"}), ErrDetailValue},
		{ev(StorageFilesEncryptionFinished, map[string]any{"objects": "nine"}), ErrDetailValue},
	}
	for _, c := range bad {
		if err := Check(c.e); !errors.Is(err, c.want) {
			t.Errorf("%s %v: %v, want %v", c.e.Action, c.e.Details, err, c.want)
		}
	}
}
